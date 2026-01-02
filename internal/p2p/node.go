package p2p

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/sirupsen/logrus"
)

// Trạng thái node
const (
	NodeStatusOnline     = "online"
	NodeStatusOffline    = "offline"
	NodeStatusConnecting = "connecting"
)

// NodeManager — bộ quản lý node
type NodeManager struct {
	host      host.Host
	ctx       context.Context
	cancel    context.CancelFunc
	localNode *NodeInfo

	// Các node đã biết
	nodes      map[string]*NodeInfo // nodeID -> NodeInfo
	peerToNode map[peer.ID]string   // peerID -> nodeID
	nodeMu     sync.RWMutex

	// Kênh thông báo sự kiện node
	eventChan chan *NodeEvent

	// Thời gian chờ heartbeat
	heartbeatTimeout time.Duration

	log *logrus.Entry
}

// NodeInfo — thông tin chi tiết node
type NodeInfo struct {
	NodeID       string                `json:"node_id"`
	PeerID       peer.ID               `json:"peer_id"`
	Addrs        []multiaddr.Multiaddr `json:"addrs"`
	Status       string                `json:"status"`
	Version      string                `json:"version"`
	Capabilities []string              `json:"capabilities"`
	LastSeen     time.Time             `json:"last_seen"`
	Latency      time.Duration         `json:"latency"`
	ConnectedAt  time.Time             `json:"connected_at"`
}

// NodeEvent — sự kiện node
type NodeEvent struct {
	Type   string    `json:"type"` // connected, disconnected, updated
	NodeID string    `json:"node_id"`
	PeerID peer.ID   `json:"peer_id"`
	Time   time.Time `json:"time"`
}

// NodeAnnouncement — thông báo node
type NodeAnnouncement struct {
	NodeID       string   `json:"node_id"`
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities"`
	Timestamp    int64    `json:"timestamp"`
}

// NewNodeManager — tạo bộ quản lý node
func NewNodeManager(ctx context.Context, h host.Host, nodeID string) *NodeManager {
	ctx, cancel := context.WithCancel(ctx)

	nm := &NodeManager{
		host:             h,
		ctx:              ctx,
		cancel:           cancel,
		nodes:            make(map[string]*NodeInfo),
		peerToNode:       make(map[peer.ID]string),
		eventChan:        make(chan *NodeEvent, 100),
		heartbeatTimeout: time.Minute * 2,
		log:              logrus.WithField("component", "node_manager"),
	}

	// Khởi tạo thông tin node cục bộ
	nm.localNode = &NodeInfo{
		NodeID:       nodeID,
		PeerID:       h.ID(),
		Addrs:        h.Addrs(),
		Status:       NodeStatusOnline,
		Version:      "1.0.0",
		Capabilities: []string{"keygen", "sign"},
		LastSeen:     time.Now(),
		ConnectedAt:  time.Now(),
	}

	// Đăng ký thông báo sự kiện mạng
	h.Network().Notify(&network.NotifyBundle{
		ConnectedF:    nm.onPeerConnected,
		DisconnectedF: nm.onPeerDisconnected,
	})

	return nm
}

// Start — khởi động NodeManager
func (nm *NodeManager) Start() error {
	// Khởi chạy vòng lặp kiểm tra trạng thái node
	go nm.nodeStatusLoop()

	nm.log.Info("Node manager started")
	return nil
}

// Stop — dừng NodeManager
func (nm *NodeManager) Stop() error {
	nm.cancel()
	close(nm.eventChan)
	nm.log.Info("Node manager stopped")
	return nil
}

// GetLocalNode — lấy thông tin node cục bộ
func (nm *NodeManager) GetLocalNode() *NodeInfo {
	return nm.localNode
}

// GetNode — lấy thông tin node
func (nm *NodeManager) GetNode(nodeID string) (*NodeInfo, bool) {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()
	node, ok := nm.nodes[nodeID]
	return node, ok
}

// GetNodeByPeerID — lấy node bằng PeerID
func (nm *NodeManager) GetNodeByPeerID(peerID peer.ID) (*NodeInfo, bool) {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()

	nodeID, ok := nm.peerToNode[peerID]
	if !ok {
		return nil, false
	}
	node, ok := nm.nodes[nodeID]
	return node, ok
}

// GetAllNodes — lấy tất cả node
func (nm *NodeManager) GetAllNodes() []*NodeInfo {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()

	nodes := make([]*NodeInfo, 0, len(nm.nodes))
	for _, node := range nm.nodes {
		nodes = append(nodes, node)
	}
	return nodes
}

// GetOnlineNodes — lấy các node đang online
func (nm *NodeManager) GetOnlineNodes() []*NodeInfo {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()

	var nodes []*NodeInfo
	for _, node := range nm.nodes {
		if node.Status == NodeStatusOnline {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// GetOnlineNodeIDs — lấy danh sách node ID đang online
func (nm *NodeManager) GetOnlineNodeIDs() []string {
	nodes := nm.GetOnlineNodes()
	ids := make([]string, len(nodes))
	for i, node := range nodes {
		ids[i] = node.NodeID
	}
	return ids
}

// RegisterNode — đăng ký node
func (nm *NodeManager) RegisterNode(nodeID string, peerID peer.ID) {
	nm.nodeMu.Lock()
	defer nm.nodeMu.Unlock()

	if _, exists := nm.nodes[nodeID]; exists {
		// Cập nhật node hiện có
		nm.nodes[nodeID].PeerID = peerID
		nm.nodes[nodeID].LastSeen = time.Now()
		nm.nodes[nodeID].Status = NodeStatusOnline
	} else {
		// Thêm node mới
		nm.nodes[nodeID] = &NodeInfo{
			NodeID:      nodeID,
			PeerID:      peerID,
			Status:      NodeStatusOnline,
			LastSeen:    time.Now(),
			ConnectedAt: time.Now(),
		}
	}
	nm.peerToNode[peerID] = nodeID

	nm.log.WithFields(logrus.Fields{
		"node_id": nodeID,
		"peer_id": peerID.String(),
	}).Info("Node registered")
}

// UpdateNodeFromAnnouncement — cập nhật node từ thông báo
func (nm *NodeManager) UpdateNodeFromAnnouncement(peerID peer.ID, ann *NodeAnnouncement) {
	nm.nodeMu.Lock()
	defer nm.nodeMu.Unlock()

	node, exists := nm.nodes[ann.NodeID]
	if !exists {
		node = &NodeInfo{
			NodeID:      ann.NodeID,
			PeerID:      peerID,
			ConnectedAt: time.Now(),
		}
		nm.nodes[ann.NodeID] = node
	}

	node.PeerID = peerID
	node.Version = ann.Version
	node.Capabilities = ann.Capabilities
	node.Status = NodeStatusOnline
	node.LastSeen = time.Now()
	node.Addrs = nm.host.Network().Peerstore().Addrs(peerID)

	nm.peerToNode[peerID] = ann.NodeID

	nm.log.WithField("node_id", ann.NodeID).Debug("Node updated from announcement")
}

// onPeerConnected — sự kiện peer kết nối
func (nm *NodeManager) onPeerConnected(net network.Network, conn network.Conn) {
	peerID := conn.RemotePeer()

	nm.log.WithField("peer_id", peerID.String()).Info("Peer connected")

	// Gửi sự kiện
	select {
	case nm.eventChan <- &NodeEvent{
		Type:   "connected",
		PeerID: peerID,
		Time:   time.Now(),
	}:
	default:
	}
}

// onPeerDisconnected — sự kiện peer ngắt kết nối
func (nm *NodeManager) onPeerDisconnected(net network.Network, conn network.Conn) {
	peerID := conn.RemotePeer()

	nm.nodeMu.Lock()
	if nodeID, ok := nm.peerToNode[peerID]; ok {
		if node, exists := nm.nodes[nodeID]; exists {
			node.Status = NodeStatusOffline
		}
	}
	nm.nodeMu.Unlock()

	nm.log.WithField("peer_id", peerID.String()).Info("Peer disconnected")

	// Gửi sự kiện
	select {
	case nm.eventChan <- &NodeEvent{
		Type:   "disconnected",
		PeerID: peerID,
		Time:   time.Now(),
	}:
	default:
	}
}

// nodeStatusLoop — vòng lặp kiểm tra trạng thái node
func (nm *NodeManager) nodeStatusLoop() {
	ticker := time.NewTicker(time.Second * 30)
	defer ticker.Stop()

	for {
		select {
		case <-nm.ctx.Done():
			return
		case <-ticker.C:
			nm.checkNodeStatus()
		}
	}
}

// checkNodeStatus — kiểm tra trạng thái node
func (nm *NodeManager) checkNodeStatus() {
	nm.nodeMu.Lock()
	defer nm.nodeMu.Unlock()

	now := time.Now()
	for nodeID, node := range nm.nodes {
		if node.Status == NodeStatusOnline && now.Sub(node.LastSeen) > nm.heartbeatTimeout {
			node.Status = NodeStatusOffline
			nm.log.WithField("node_id", nodeID).Warn("Node marked as offline (heartbeat timeout)")
		}
	}
}

// UpdateHeartbeat — cập nhật heartbeat node
func (nm *NodeManager) UpdateHeartbeat(nodeID string) {
	nm.nodeMu.Lock()
	defer nm.nodeMu.Unlock()

	if node, exists := nm.nodes[nodeID]; exists {
		node.LastSeen = time.Now()
		if node.Status != NodeStatusOnline {
			node.Status = NodeStatusOnline
			nm.log.WithField("node_id", nodeID).Info("Node back online")
		}
	}
}

// EventChan — lấy kênh sự kiện
func (nm *NodeManager) EventChan() <-chan *NodeEvent {
	return nm.eventChan
}

// CreateAnnouncement — tạo thông báo node
func (nm *NodeManager) CreateAnnouncement() *NodeAnnouncement {
	return &NodeAnnouncement{
		NodeID:       nm.localNode.NodeID,
		Version:      nm.localNode.Version,
		Capabilities: nm.localNode.Capabilities,
		Timestamp:    time.Now().UnixNano(),
	}
}

// AnnouncementToBytes — serialize thông báo
func (ann *NodeAnnouncement) ToBytes() ([]byte, error) {
	return json.Marshal(ann)
}

// AnnouncementFromBytes — deserialize thông báo
func AnnouncementFromBytes(data []byte) (*NodeAnnouncement, error) {
	var ann NodeAnnouncement
	err := json.Unmarshal(data, &ann)
	return &ann, err
}

// IsNodeOnline — kiểm tra node có online không
func (nm *NodeManager) IsNodeOnline(nodeID string) bool {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()

	if node, exists := nm.nodes[nodeID]; exists {
		return node.Status == NodeStatusOnline
	}
	return false
}

// GetNodeCount — lấy số lượng node
func (nm *NodeManager) GetNodeCount() (total, online int) {
	nm.nodeMu.RLock()
	defer nm.nodeMu.RUnlock()

	total = len(nm.nodes)
	for _, node := range nm.nodes {
		if node.Status == NodeStatusOnline {
			online++
		}
	}
	return
}
