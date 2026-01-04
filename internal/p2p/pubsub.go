package p2p

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/pkg/types"
)

// Tên Topic
const (
	TopicKeygen    = "mpc/keygen"
	TopicSign      = "mpc/sign"
	TopicBroadcast = "mpc/broadcast"
	TopicHeartbeat = "mpc/heartbeat"
)

// PubSubManager quản lý tin nhắn PubSub
type PubSubManager struct {
	host   host.Host
	ps     *pubsub.PubSub
	ctx    context.Context
	cancel context.CancelFunc
	nodeID string

	// Các chủ đề đã đăng ký
	topics   map[string]*pubsub.Topic
	subs     map[string]*pubsub.Subscription
	topicsMu sync.RWMutex

	// Trình xử lý tin nhắn
	handlers  map[string][]MessageHandler
	handlerMu sync.RWMutex

	// Kênh tin nhắn đến
	incomingChan chan *types.P2PMessage

	log *logrus.Entry
}

// Cấu hình PubSub
type PubSubConfig struct {
	// Tham số GossipSub
	HeartbeatInterval time.Duration
	HistoryLength     int
	HistoryGossip     int

	// Cấu hình xác thực/đệm
	ValidateQueueSize int
	OutboundQueueSize int
}

// DefaultPubSubConfig cấu hình mặc định
func DefaultPubSubConfig() *PubSubConfig {
	return &PubSubConfig{
		HeartbeatInterval: time.Second * 1,
		HistoryLength:     5,
		HistoryGossip:     3,
		ValidateQueueSize: 128,
		OutboundQueueSize: 128,
	}
}

// NewPubSubManager tạo PubSub manager
func NewPubSubManager(ctx context.Context, h host.Host, nodeID string, cfg *PubSubConfig) (*PubSubManager, error) {
	if cfg == nil {
		cfg = DefaultPubSubConfig()
	}

	ctx, cancel := context.WithCancel(ctx)

	// Tạo GossipSub
	ps, err := pubsub.NewGossipSub(ctx, h,
		pubsub.WithMessageSignaturePolicy(pubsub.StrictSign),
		pubsub.WithPeerOutboundQueueSize(cfg.OutboundQueueSize),
		pubsub.WithValidateQueueSize(cfg.ValidateQueueSize),
	)
	if err != nil {
		cancel()
		return nil, err
	}

	psm := &PubSubManager{
		host:         h,
		ps:           ps,
		ctx:          ctx,
		cancel:       cancel,
		nodeID:       nodeID,
		topics:       make(map[string]*pubsub.Topic),
		subs:         make(map[string]*pubsub.Subscription),
		handlers:     make(map[string][]MessageHandler),
		incomingChan: make(chan *types.P2PMessage, 1000),
		log:          logrus.WithField("component", "pubsub"),
	}

	return psm, nil
}

// Start khởi động PubSub service
func (psm *PubSubManager) Start() error {
	// Đăng ký các chủ đề mặc định
	defaultTopics := []string{TopicKeygen, TopicSign, TopicBroadcast, TopicHeartbeat}
	for _, topic := range defaultTopics {
		if err := psm.Subscribe(topic); err != nil {
			return err
		}
	}

	// Khởi chạy heartbeat
	go psm.heartbeatLoop()

	psm.log.Info("PubSub manager started")
	return nil
}

// Stop dừng PubSub service
func (psm *PubSubManager) Stop() error {
	psm.cancel()

	psm.topicsMu.Lock()
	for name, sub := range psm.subs {
		sub.Cancel()
		psm.log.WithField("topic", name).Debug("Unsubscribed from topic")
	}
	for name, topic := range psm.topics {
		if err := topic.Close(); err != nil {
			psm.log.WithError(err).WithField("topic", name).Debug("Failed to close topic")
		} else {
			psm.log.WithField("topic", name).Debug("Closed topic")
		}
	}
	psm.topicsMu.Unlock()

	close(psm.incomingChan)

	psm.log.Info("PubSub manager stopped")
	return nil
}

// Subscribe đăng ký chủ đề
func (psm *PubSubManager) Subscribe(topicName string) error {
	psm.topicsMu.Lock()
	defer psm.topicsMu.Unlock()

	// Kiểm tra đã đăng ký chưa
	if _, exists := psm.subs[topicName]; exists {
		return nil
	}

	// Tham gia chủ đề
	topic, err := psm.ps.Join(topicName)
	if err != nil {
		return err
	}
	psm.topics[topicName] = topic

	// Đăng ký subscription
	sub, err := topic.Subscribe()
	if err != nil {
		return err
	}
	psm.subs[topicName] = sub

	// Khởi chạy vòng đọc tin nhắn
	go psm.readLoop(topicName, sub)

	psm.log.WithField("topic", topicName).Info("Subscribed to topic")
	return nil
}

// Unsubscribe huỷ đăng ký chủ đề
func (psm *PubSubManager) Unsubscribe(topicName string) error {
	psm.topicsMu.Lock()
	defer psm.topicsMu.Unlock()

	if sub, exists := psm.subs[topicName]; exists {
		sub.Cancel()
		delete(psm.subs, topicName)
	}

	if topic, exists := psm.topics[topicName]; exists {
		if err := topic.Close(); err != nil {
			psm.log.WithError(err).WithField("topic", topicName).Debug("Failed to close topic")
		} else {
			delete(psm.topics, topicName)
		}
	}

	psm.log.WithField("topic", topicName).Info("Unsubscribed from topic")
	return nil
}

// Publish phát tin nhắn đến chủ đề
func (psm *PubSubManager) Publish(topicName string, msg *types.P2PMessage) error {
	psm.topicsMu.RLock()
	topic, exists := psm.topics[topicName]
	psm.topicsMu.RUnlock()

	if !exists {
		// Thử đăng ký chủ đề
		if err := psm.Subscribe(topicName); err != nil {
			return err
		}
		psm.topicsMu.RLock()
		topic = psm.topics[topicName]
		psm.topicsMu.RUnlock()
	}

	// Thiết lập thông tin người gửi
	msg.From = psm.nodeID
	msg.Timestamp = time.Now().UnixNano()

	// Marshal message
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	return topic.Publish(psm.ctx, data)
}

// PublishToSession phát tin tới topic phiên
func (psm *PubSubManager) PublishToSession(sessionID string, msg *types.P2PMessage) error {
	topicName := "mpc/session/" + sessionID
	return psm.Publish(topicName, msg)
}

// SubscribeSession đăng ký topic phiên
func (psm *PubSubManager) SubscribeSession(sessionID string) error {
	topicName := "mpc/session/" + sessionID
	return psm.Subscribe(topicName)
}

// UnsubscribeSession huỷ đăng ký topic phiên
func (psm *PubSubManager) UnsubscribeSession(sessionID string) error {
	topicName := "mpc/session/" + sessionID
	return psm.Unsubscribe(topicName)
}

// RegisterHandler đăng ký handler cho loại tin nhắn
func (psm *PubSubManager) RegisterHandler(msgType string, handler MessageHandler) {
	psm.handlerMu.Lock()
	defer psm.handlerMu.Unlock()
	psm.handlers[msgType] = append(psm.handlers[msgType], handler)
}

// readLoop vòng lặp đọc tin nhắn
func (psm *PubSubManager) readLoop(topicName string, sub *pubsub.Subscription) {
	for {
		msg, err := sub.Next(psm.ctx)
		if err != nil {
			if psm.ctx.Err() != nil {
				return // context đã huỷ
			}
			psm.log.WithError(err).WithField("topic", topicName).Warn("Error reading from subscription")
			continue
		}

		// Bỏ qua tin nhắn do chính mình gửi
		if msg.ReceivedFrom == psm.host.ID() {
			// Log at debug level so you can enable it during troubleshooting
			psm.log.WithFields(logrus.Fields{
				"topic":         topicName,
				"received_from": msg.ReceivedFrom.String(),
				"self":          psm.host.ID().String(),
			}).Debug("Skipping message received from self")
			continue
		}

		// Giải mã message
		var p2pMsg types.P2PMessage
		if err := json.Unmarshal(msg.Data, &p2pMsg); err != nil {
			psm.log.WithError(err).WithFields(logrus.Fields{
				"topic":    topicName,
				"data_len": len(msg.Data),
			}).Warn("Failed to unmarshal message")
			continue
		}

		// Kiểm tra xem tin nhắn có gửi tới mình không
		if p2pMsg.To != "" && p2pMsg.To != psm.nodeID {
			psm.log.WithFields(logrus.Fields{
				"topic":   topicName,
				"to":      p2pMsg.To,
				"node_id": psm.nodeID,
			}).Debug("Message not intended for this node, skipping")
			continue
		}

		psm.log.WithFields(logrus.Fields{
			"topic":    topicName,
			"from":     p2pMsg.From,
			"type":     p2pMsg.Type,
			"session":  p2pMsg.SessionID,
			"round":    p2pMsg.Round,
			"data_len": len(p2pMsg.Data),
		}).Debug("Received message")

		// Gọi handler
		psm.handleMessage(&p2pMsg)

		// Gửi vào kênh
		select {
		case psm.incomingChan <- &p2pMsg:
			psm.log.WithField("topic", topicName).Debug("Enqueued incoming message")
		case <-psm.ctx.Done():
			return
		default:
			psm.log.WithField("topic", topicName).Warn("Incoming message channel full, dropping message")
		}
	}
}

// handleMessage gọi các handler đã đăng ký
func (psm *PubSubManager) handleMessage(msg *types.P2PMessage) {
	psm.handlerMu.RLock()
	handlers := psm.handlers[msg.Type]
	psm.handlerMu.RUnlock()

	for _, handler := range handlers {
		if err := handler(msg); err != nil {
			psm.log.WithError(err).WithField("type", msg.Type).Warn("Handler error")
		}
	}
}

// heartbeatLoop vòng lặp heartbeat
func (psm *PubSubManager) heartbeatLoop() {
	ticker := time.NewTicker(time.Second * 30)
	defer ticker.Stop()

	for {
		select {
		case <-psm.ctx.Done():
			return
		case <-ticker.C:
			msg := &types.P2PMessage{
				Type:      MsgTypePing,
				From:      psm.nodeID,
				Timestamp: time.Now().UnixNano(),
			}
			if err := psm.Publish(TopicHeartbeat, msg); err != nil {
				psm.log.WithError(err).Debug("Failed to send heartbeat")
			}
		}
	}
}

// IncomingChan lấy kênh tin nhắn đến
func (psm *PubSubManager) IncomingChan() <-chan *types.P2PMessage {
	return psm.incomingChan
}

// GetTopicPeers lấy các peer của chủ đề
func (psm *PubSubManager) GetTopicPeers(topicName string) []peer.ID {
	psm.topicsMu.RLock()
	topic, exists := psm.topics[topicName]
	psm.topicsMu.RUnlock()

	if !exists {
		return nil
	}

	return topic.ListPeers()
}

// GetAllPeers lấy tất cả peer PubSub đã biết
func (psm *PubSubManager) GetAllPeers() []peer.ID {
	return psm.ps.ListPeers(TopicBroadcast)
}
