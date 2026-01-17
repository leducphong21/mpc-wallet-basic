package p2p

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	libp2ptls "github.com/libp2p/go-libp2p/p2p/security/tls"
	"github.com/multiformats/go-multiaddr"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/config"
	"github.com/leducphong21/mpc-core/pkg/types"
)

const (
	// ID giao thức
	ProtocolTSS    = "/mpc-wallet/tss/1.0.0"
	ProtocolKeygen = "/mpc-wallet/keygen/1.0.0"
	ProtocolSign   = "/mpc-wallet/sign/1.0.0"
)

// P2PHost — máy chủ P2P (core): tích hợp Discovery, PubSub và quản lý Node
// giữ nguyên phần tiếng Anh ban đầu
// -> P2PHost: máy chủ P2P - thành phần lõi, tích hợp Discovery, PubSub và quản lý Node
type P2PHost struct {
	host   host.Host
	ctx    context.Context
	cancel context.CancelFunc
	cfg    *config.P2PConfig
	nodeID string

	// Thành phần con
	discovery   *Discovery     // Phát hiện node
	pubsub      *PubSubManager // Quản lý PubSub
	nodeManager *NodeManager   // Quản lý Node

	// Xử lý tin nhắn
	msgHandlers map[string]MessageHandler
	msgChan     chan *types.P2PMessage

	// Các peer đã kết nối (giữ để tra cứu nhanh)
	peers   map[peer.ID]*PeerInfo
	peersMu sync.RWMutex

	log *logrus.Entry
}

// PeerInfo — thông tin peer
// -> PeerInfo: thông tin peer
type PeerInfo struct {
	ID       peer.ID
	NodeID   string
	Addrs    []multiaddr.Multiaddr
	Status   string
	LastSeen time.Time
}

// MessageHandler — hàm xử lý message
// -> MessageHandler: hàm xử lý message
type MessageHandler func(msg *types.P2PMessage) error

// P2PHostConfig — cấu hình P2P host
// -> P2PHostConfig: cấu hình P2P host
type P2PHostConfig struct {
	*config.P2PConfig
	NodeID     string
	KeyFile    string
	EnableDHT  bool
	EnableMDNS bool
}

// NewP2PHost — tạo P2P host
// -> NewP2PHost: tạo P2P host
func NewP2PHost(ctx context.Context, cfg *config.P2PConfig, nodeID string, keyFile string) (*P2PHost, error) {
	log := logrus.WithField("component", "p2p")

	// Tải hoặc sinh khoá
	priv, err := loadOrGenerateKey(keyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load/generate key: %w", err)
	}

	// Tạo multiaddr để lắng nghe
	listenAddr, err := multiaddr.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", cfg.ListenAddr, cfg.Port))
	if err != nil {
		return nil, fmt.Errorf("failed to create multiaddr: %w", err)
	}

	// Tạo libp2p host
	h, err := libp2p.New(
		libp2p.Identity(priv),
		libp2p.ListenAddrs(listenAddr),
		libp2p.Security(libp2ptls.ID, libp2ptls.New),
		libp2p.Security(noise.ID, noise.New),
		libp2p.EnableRelay(),
		libp2p.NATPortMap(),
		libp2p.EnableHolePunching(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create libp2p host: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)

	p2pHost := &P2PHost{
		host:        h,
		ctx:         ctx,
		cancel:      cancel,
		cfg:         cfg,
		nodeID:      nodeID,
		msgHandlers: make(map[string]MessageHandler),
		msgChan:     make(chan *types.P2PMessage, 1000),
		peers:       make(map[peer.ID]*PeerInfo),
		log:         log,
	}

	// Đăng ký handler cho các stream giao thức
	h.SetStreamHandler(protocol.ID(ProtocolTSS), p2pHost.handleTSSStream)
	h.SetStreamHandler(protocol.ID(ProtocolKeygen), p2pHost.handleKeygenStream)
	h.SetStreamHandler(protocol.ID(ProtocolSign), p2pHost.handleSignStream)

	// Đăng ký callback khi kết nối/đóng kết nối
	h.Network().Notify(&network.NotifyBundle{
		ConnectedF: func(n network.Network, conn network.Conn) {
			p2pHost.onPeerConnected(conn.RemotePeer())
		},
		DisconnectedF: func(n network.Network, conn network.Conn) {
			p2pHost.onPeerDisconnected(conn.RemotePeer())
		},
	})

	// Tạo NodeManager
	p2pHost.nodeManager = NewNodeManager(ctx, h, nodeID)

	// Tạo PubSub manager
	pubsubMgr, err := NewPubSubManager(ctx, h, nodeID, DefaultPubSubConfig())
	if err != nil {
		// nếu tạo PubSub thất bại thì đóng host và huỷ context
		if cerr := h.Close(); cerr != nil {
			log.WithError(cerr).Warn("Failed to close host after pubsub init failure")
		}
		cancel()
		return nil, fmt.Errorf("failed to create pubsub manager: %w", err)
	}
	p2pHost.pubsub = pubsubMgr

	// Phân tích và thêm bootstrap peers
	var bootstrapPeers []peer.AddrInfo
	for _, addrStr := range cfg.BootstrapPeers {
		addr, err := multiaddr.NewMultiaddr(addrStr)
		if err != nil {
			log.WithError(err).WithField("addr", addrStr).Warn("Invalid bootstrap peer address")
			continue
		}
		peerInfo, err := peer.AddrInfoFromP2pAddr(addr)
		if err != nil {
			log.WithError(err).WithField("addr", addrStr).Warn("Failed to parse bootstrap peer")
			continue
		}
		bootstrapPeers = append(bootstrapPeers, *peerInfo)
	}

	// Tạo discovery service
	discoveryCfg := &DiscoveryConfig{
		EnableDHT:      true,
		EnableMDNS:     true,
		BootstrapPeers: bootstrapPeers,
		Namespace:      DiscoveryNamespace,
	}
	discovery, err := NewDiscovery(ctx, h, discoveryCfg)
	if err != nil {
		log.WithError(err).Warn("Failed to create discovery service, continuing without it")
	} else {
		p2pHost.discovery = discovery
	}

	log.WithFields(logrus.Fields{
		"peer_id": h.ID().String(),
		"addrs":   h.Addrs(),
		"node_id": nodeID,
	}).Info("P2P host created")

	return p2pHost, nil
}

// Start — khởi động dịch vụ P2P
// -> Start: khởi động dịch vụ P2P
func (p *P2PHost) Start() error {
	// Kết nối tới bootstrap peers
	for _, addr := range p.cfg.BootstrapPeers {
		if err := p.ConnectToPeer(addr); err != nil {
			p.log.WithError(err).WithField("addr", addr).Warn("Failed to connect to bootstrap peer")
		}
	}

	// Bắt đầu NodeManager
	if err := p.nodeManager.Start(); err != nil {
		return fmt.Errorf("failed to start node manager: %w", err)
	}

	// Bắt đầu PubSub
	if err := p.pubsub.Start(); err != nil {
		return fmt.Errorf("failed to start pubsub: %w", err)
	}

	// Bắt đầu discovery nếu có
	if p.discovery != nil {
		if err := p.discovery.Start(); err != nil {
			p.log.WithError(err).Warn("Failed to start discovery service")
		}
	}

	// Khởi chạy xử lý message
	go p.handleMessages()
	go p.handlePubSubMessages()

	// Xử lý peer được phát hiện
	if p.discovery != nil {
		go p.handleDiscoveredPeers()
	}

	p.log.Info("P2P host started")
	return nil
}

// Stop — dừng dịch vụ P2P
// -> Stop: dừng dịch vụ P2P
func (p *P2PHost) Stop() error {
	p.cancel()

	// Dừng discovery nếu có
	if p.discovery != nil {
		if err := p.discovery.Stop(); err != nil {
			p.log.WithError(err).Warn("Failed to stop discovery service")
		}
	}

	// Dừng PubSub nếu có
	if p.pubsub != nil {
		if err := p.pubsub.Stop(); err != nil {
			p.log.WithError(err).Warn("Failed to stop pubsub")
		}
	}

	// Dừng NodeManager nếu có
	if p.nodeManager != nil {
		if err := p.nodeManager.Stop(); err != nil {
			p.log.WithError(err).Warn("Failed to stop node manager")
		}
	}

	close(p.msgChan)
	if err := p.host.Close(); err != nil {
		p.log.WithError(err).Warn("Failed to close libp2p host")
		return err
	}
	return nil
}

// ConnectToPeer — kết nối tới peer
// -> ConnectToPeer: kết nối tới peer
func (p *P2PHost) ConnectToPeer(addrStr string) error {
	addr, err := multiaddr.NewMultiaddr(addrStr)
	if err != nil {
		return fmt.Errorf("invalid multiaddr: %w", err)
	}

	peerInfo, err := peer.AddrInfoFromP2pAddr(addr)
	if err != nil {
		return fmt.Errorf("failed to get peer info: %w", err)
	}

	if err := p.host.Connect(p.ctx, *peerInfo); err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}

	p.log.WithField("peer", peerInfo.ID.String()).Info("Connected to peer")
	return nil
}

// SendMessage — gửi message P2P
// -> SendMessage: gửi message P2P
func (p *P2PHost) SendMessage(peerID peer.ID, protocolID string, msg *types.P2PMessage) error {
	stream, err := p.host.NewStream(p.ctx, peerID, protocol.ID(protocolID))
	if err != nil {
		return fmt.Errorf("failed to create stream: %w", err)
	}
	defer func() {
		if cerr := stream.Close(); cerr != nil {
			p.log.WithError(cerr).WithField("peer", peerID.String()).Warn("failed to close stream")
		}
	}()

	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("failed to marshal message: %w", err)
	}

	// Ghi độ dài và dữ liệu message
	length := uint32(len(data))
	if err := writeUint32(stream, length); err != nil {
		return fmt.Errorf("failed to write length: %w", err)
	}
	if _, err := stream.Write(data); err != nil {
		return fmt.Errorf("failed to write data: %w", err)
	}

	return nil
}

// BroadcastMessage — phát tán tin nhắn
// -> BroadcastMessage: broadcast message
func (p *P2PHost) BroadcastMessage(msg *types.P2PMessage) error {
	return p.pubsub.Publish(TopicBroadcast, msg)
}

// PublishToTopic — gửi message đến chủ đề
// -> PublishToTopic: publish message to topic
func (p *P2PHost) PublishToTopic(topic string, msg *types.P2PMessage) error {
	return p.pubsub.Publish(topic, msg)
}

// RegisterHandler — đăng ký handler message (chỉ đăng ký vào msgHandlers để tránh xử lý đôi)
// -> RegisterHandler: đăng ký handler message (chỉ đăng ký vào msgHandlers để tránh xử lý đôi)
func (p *P2PHost) RegisterHandler(msgType string, handler MessageHandler) {
	p.msgHandlers[msgType] = handler
}

// GetPeerID — lấy Peer ID của node này
// -> GetPeerID: lấy Peer ID của node này
func (p *P2PHost) GetPeerID() peer.ID {
	return p.host.ID()
}

// GetNodeID — lấy node ID
// -> GetNodeID: lấy node ID
func (p *P2PHost) GetNodeID() string {
	return p.nodeID
}

// GetAddrs — lấy addr đang lắng nghe
// -> GetAddrs: lấy addr đang lắng nghe
func (p *P2PHost) GetAddrs() []multiaddr.Multiaddr {
	return p.host.Addrs()
}

// GetFullAddrs — lấy địa chỉ P2P đầy đủ
// -> GetFullAddrs: lấy địa chỉ P2P đầy đủ
func (p *P2PHost) GetFullAddrs() []string {
	hostAddr, _ := multiaddr.NewMultiaddr(fmt.Sprintf("/p2p/%s", p.host.ID().String()))
	var addrs []string
	for _, addr := range p.host.Addrs() {
		addrs = append(addrs, addr.Encapsulate(hostAddr).String())
	}
	return addrs
}

// GetConnectedPeers — lấy các peer đã kết nối
// -> GetConnectedPeers: lấy các peer đã kết nối
func (p *P2PHost) GetConnectedPeers() []*PeerInfo {
	p.peersMu.RLock()
	defer p.peersMu.RUnlock()

	var peers []*PeerInfo
	for _, info := range p.peers {
		peers = append(peers, info)
	}
	return peers
}

// GetPeerByNodeID — lấy peer theo NodeID
// -> GetPeerByNodeID: lấy peer theo NodeID
func (p *P2PHost) GetPeerByNodeID(nodeID string) (peer.ID, bool) {
	p.peersMu.RLock()
	defer p.peersMu.RUnlock()

	for peerID, info := range p.peers {
		if info.NodeID == nodeID {
			return peerID, true
		}
	}
	return "", false
}

// MessageChan — lấy kênh message
// -> MessageChan: lấy kênh message
func (p *P2PHost) MessageChan() <-chan *types.P2PMessage {
	return p.msgChan
}

// GetHost — lấy host libp2p
// -> GetHost: lấy host libp2p
func (p *P2PHost) GetHost() host.Host {
	return p.host
}

// GetDiscovery — lấy discovery service
// -> GetDiscovery: lấy discovery service
func (p *P2PHost) GetDiscovery() *Discovery {
	return p.discovery
}

// GetPubSub — lấy PubSub manager
// -> GetPubSub: lấy PubSub manager
func (p *P2PHost) GetPubSub() *PubSubManager {
	return p.pubsub
}

// GetNodeManager — lấy NodeManager
// -> GetNodeManager: lấy NodeManager
func (p *P2PHost) GetNodeManager() *NodeManager {
	return p.nodeManager
}

// handleTSSStream — xử lý stream TSS
// -> handleTSSStream: xử lý stream TSS
func (p *P2PHost) handleTSSStream(stream network.Stream) {
	p.handleStream(stream, "tss")
}

// handleKeygenStream — xử lý stream keygen
// -> handleKeygenStream: xử lý stream keygen
func (p *P2PHost) handleKeygenStream(stream network.Stream) {
	p.handleStream(stream, "keygen")
}

// handleSignStream — xử lý stream sign
// -> handleSignStream: xử lý stream sign
func (p *P2PHost) handleSignStream(stream network.Stream) {
	p.handleStream(stream, "sign")
}

// handleStream — xử lý chung cho các stream
// -> handleStream: xử lý chung cho các stream
func (p *P2PHost) handleStream(stream network.Stream, protocolType string) {
	defer func() {
		if err := stream.Close(); err != nil {
			p.log.WithError(err).WithField("protocol", protocolType).Warn("failed to close stream")
		}
	}()

	// Đọc độ dài message
	length, err := readUint32(stream)
	if err != nil {
		p.log.WithError(err).WithField("protocol", protocolType).Error("Failed to read message length")
		return
	}

	// Đọc dữ liệu message
	data := make([]byte, length)
	if _, err := io.ReadFull(stream, data); err != nil {
		p.log.WithError(err).WithField("protocol", protocolType).Error("Failed to read message data")
		return
	}

	// Giải mã message
	var msg types.P2PMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		p.log.WithError(err).WithField("protocol", protocolType).Error("Failed to unmarshal message")
		return
	}

	// Log thông tin message ở mức Info
	p.log.WithFields(logrus.Fields{
		"protocol": protocolType,
		"type":     msg.Type,
		"from":     msg.From,
		"to":       msg.To,
		"session":  msg.SessionID,
		"round":    msg.Round,
		"data_len": len(msg.Data),
	}).Info("handleStream: received message")

	// Gửi vào kênh message
	select {
	case p.msgChan <- &msg:
	case <-p.ctx.Done():
	}
}

// handleMessages — xử lý message từ kênh
// -> handleMessages: xử lý message từ kênh
func (p *P2PHost) handleMessages() {
	for msg := range p.msgChan {
		// Log trước khi dispatch
		p.log.WithFields(logrus.Fields{
			"type":     msg.Type,
			"from":     msg.From,
			"to":       msg.To,
			"session":  msg.SessionID,
			"round":    msg.Round,
			"data_len": len(msg.Data),
		}).Debug("handleMessages: dispatching message")

		if handler, ok := p.msgHandlers[msg.Type]; ok {
			if err := handler(msg); err != nil {
				p.log.WithError(err).WithField("type", msg.Type).Error("Failed to handle message")
			}
		} else {
			p.log.WithField("type", msg.Type).Debug("No handler registered for message type")
		}
	}
}

// handlePubSubMessages — xử lý message từ PubSub
// -> handlePubSubMessages: xử lý message từ PubSub
func (p *P2PHost) handlePubSubMessages() {
	if p.pubsub == nil {
		return
	}

	for {
		select {
		case <-p.ctx.Done():
			return
		case msg := <-p.pubsub.IncomingChan():
			if msg == nil {
				continue
			}
			// Log ở mức Info để dễ thấy tại runtime
			p.log.WithFields(logrus.Fields{
				"from":     msg.From,
				"type":     msg.Type,
				"session":  msg.SessionID,
				"round":    msg.Round,
				"data_len": len(msg.Data),
			}).Debug("handlePubSubMessages: received message from PubSub manager")

			select {
			case p.msgChan <- msg:
				p.log.WithField("type", msg.Type).Debug("Forwarded pubsub message to host message channel")
			case <-p.ctx.Done():
				return
			}
		}
	}
}

// handleDiscoveredPeers — xử lý các peer được phát hiện
// -> handleDiscoveredPeers: xử lý các peer được phát hiện
func (p *P2PHost) handleDiscoveredPeers() {
	if p.discovery == nil {
		return
	}

	for {
		select {
		case <-p.ctx.Done():
			return
		case pi := <-p.discovery.PeerChan():
			p.log.WithFields(logrus.Fields{
				"peer_id": pi.ID.String(),
				"addrs":   pi.Addrs,
			}).Debug("Processing discovered peer")
		}
	}
}

// onPeerConnected — xử lý khi peer kết nối
// -> onPeerConnected: xử lý khi peer kết nối
func (p *P2PHost) onPeerConnected(peerID peer.ID) {
	p.peersMu.Lock()
	defer p.peersMu.Unlock()

	p.peers[peerID] = &PeerInfo{
		ID:       peerID,
		Addrs:    p.host.Network().Peerstore().Addrs(peerID),
		Status:   "connected",
		LastSeen: time.Now(),
	}

	p.log.WithField("peer", peerID.String()).Info("Peer connected")
}

// onPeerDisconnected — xử lý khi peer ngắt kết nối
// -> onPeerDisconnected: xử lý khi peer ngắt kết nối
func (p *P2PHost) onPeerDisconnected(peerID peer.ID) {
	p.peersMu.Lock()
	defer p.peersMu.Unlock()

	delete(p.peers, peerID)

	p.log.WithField("peer", peerID.String()).Info("Peer disconnected")
}

// loadOrGenerateKey — tải hoặc tạo khoá
// -> loadOrGenerateKey: tải hoặc tạo khoá
func loadOrGenerateKey(keyFile string) (crypto.PrivKey, error) {
	// Thử tải khoá nếu tồn tại
	if _, err := os.Stat(keyFile); err == nil {
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		return crypto.UnmarshalPrivateKey(data)
	}

	// Tạo khoá mới
	priv, _, err := crypto.GenerateKeyPairWithReader(crypto.Ed25519, 2048, rand.Reader)
	if err != nil {
		return nil, err
	}

	// Lưu khoá
	data, err := crypto.MarshalPrivateKey(priv)
	if err != nil {
		return nil, err
	}

	if err := os.WriteFile(keyFile, data, 0600); err != nil {
		return nil, err
	}

	return priv, nil
}

// writeUint32 — ghi uint32
// -> writeUint32: ghi uint32
func writeUint32(w io.Writer, n uint32) error {
	buf := make([]byte, 4)
	buf[0] = byte(n >> 24)
	buf[1] = byte(n >> 16)
	buf[2] = byte(n >> 8)
	buf[3] = byte(n)
	_, err := w.Write(buf)
	return err
}

// readUint32 — đọc uint32
// -> readUint32: đọc uint32
func readUint32(r io.Reader) (uint32, error) {
	buf := make([]byte, 4)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, err
	}
	return uint32(buf[0])<<24 | uint32(buf[1])<<16 | uint32(buf[2])<<8 | uint32(buf[3]), nil
}
