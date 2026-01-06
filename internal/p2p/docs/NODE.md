# Tài liệu: internal/p2p/node.go

Tài liệu này mô tả chi tiết file `internal/p2p/node.go` — chức năng, cấu trúc dữ liệu, API công khai, hành vi runtime, lưu ý concurrency và gợi ý cải thiện. Viết bằng tiếng Việt.

## Mục tiêu của `node.go`

`node.go` quản lý thông tin về các node trong mạng P2P của ứng dụng. Nó chịu trách nhiệm:
- Lưu trữ và cập nhật thông tin node (local và remote).
- Theo dõi trạng thái kết nối của peer và ánh xạ peer ID ↔ node ID.
- Cung cấp API tra cứu node, danh sách node online/offline.
- Phát sinh và nhận các sự kiện node (connected / disconnected / updated).
- Quản lý heartbeat / timeout để phát hiện node offline.

File này phù hợp sử dụng như một thành phần trung tâm (NodeManager) để các phần khác của hệ thống tham chiếu trạng thái node.

## Các kiểu dữ liệu chính

- NodeManager
  - host host.Host: tham chiếu tới libp2p Host đang chạy.
  - ctx, cancel: context quản lý vòng đời.
  - localNode *NodeInfo: thông tin node cục bộ.
  - nodes map[string]*NodeInfo: lưu NodeInfo theo nodeID.
  - peerToNode map[peer.ID]string: ánh xạ peer.ID -> nodeID.
  - eventChan chan *NodeEvent: kênh buffer để phát sự kiện node.
  - heartbeatTimeout time.Duration: thời gian chờ để coi node là offline khi không có heartbeat.
  - log *logrus.Entry: logger.

- NodeInfo
  - NodeID string: id tầng ứng dụng (không phải peer id).
  - PeerID peer.ID: libp2p peer id.
  - Addrs []multiaddr.Multiaddr: địa chỉ peer mà node sử dụng.
  - Status string: trạng thái (online/offline/connecting).
  - Version string, Capabilities []string: metadata.
  - LastSeen time.Time: thời điểm cuối cùng node được xác nhận còn sống.
  - Latency time.Duration, ConnectedAt time.Time: thông tin kết nối.

- NodeEvent
  - Type string: "connected" | "disconnected" | "updated".
  - NodeID string, PeerID peer.ID, Time time.Time: dữ liệu sự kiện.

- NodeAnnouncement
  - Được dùng để truyền thông tin node (NodeID, Version, Capabilities, Timestamp) qua network.

## Hàm khởi tạo và lifecycle

- NewNodeManager(ctx, h, nodeID) *NodeManager
  - Tạo context con với cancel.
  - Khởi tạo map `nodes`, `peerToNode`, kênh `eventChan` (buffer 100), đặt `heartbeatTimeout` mặc định 2 phút.
  - Điền `localNode` từ host (peer ID, addrs) và trạng thái online.
  - Đăng ký callback mạng: `h.Network().Notify(&network.NotifyBundle{ConnectedF, DisconnectedF})` để lắng nghe sự kiện peer connect/disconnect.

- Start() error
  - Khởi goroutine `nodeStatusLoop()` để định kỳ kiểm tra heartbeat và đánh dấu node offline nếu quá timeout.

- Stop() error
  - Cancel context, đóng `eventChan` và ghi log.

## API công khai (chức năng sử dụng bởi các phần khác)

- GetLocalNode() *NodeInfo
  - Trả về thông tin node cục bộ.

- GetNode(nodeID string) (*NodeInfo, bool)
  - Tra cứu node theo nodeID.

- GetNodeByPeerID(peerID peer.ID) (*NodeInfo, bool)
  - Tra cứu node theo peer.ID.

- GetAllNodes() []*NodeInfo, GetOnlineNodes() []*NodeInfo, GetOnlineNodeIDs() []string
  - Các hàm tiện ích trả danh sách node theo nhiều tiêu chí.

- RegisterNode(nodeID string, peerID peer.ID)
  - Đăng ký hoặc cập nhật mapping nodeID ↔ peerID. Cập nhật LastSeen, Status.
  - Ghi log sự kiện "Node registered".

- UpdateNodeFromAnnouncement(peerID peer.ID, ann *NodeAnnouncement)
  - Khi nhận announcement từ peer, cập nhật/khởi tạo NodeInfo tương ứng, load addrs từ peerstore.

- UpdateHeartbeat(nodeID string)
  - Cập nhật LastSeen và thay đổi trạng thái thành online nếu trước đó offline.

- EventChan() <-chan *NodeEvent
  - Trả về kênh chỉ đọc để các thành phần khác lắng nghe event node.

- CreateAnnouncement() *NodeAnnouncement, AnnouncementToBytes(), AnnouncementFromBytes()
  - Tạo và (de)serialize thông tin announcement dùng để gửi cho peers.

- IsNodeOnline(nodeID string) bool, GetNodeCount() (total, online int)
  - Truy vấn trạng thái và đếm số node.

## Hành vi nội bộ

- Khi peer kết nối (onPeerConnected):
  - Lấy peerID từ conn.RemotePeer(), ghi log, gửi NodeEvent {Type: "connected"} vào `eventChan` (non-blocking).

- Khi peer ngắt kết nối (onPeerDisconnected):
  - Nếu peer mapping tới một nodeID, đặt node.Status = offline.
  - Gửi NodeEvent {Type: "disconnected"} vào `eventChan` (non-blocking).

- nodeStatusLoop():
  - Ticker mặc định 30s, mỗi tick gọi `checkNodeStatus()`.
  - `checkNodeStatus()` duyệt `nodes` và nếu node.Status == online và now - LastSeen > heartbeatTimeout thì đổi trạng thái sang offline và log cảnh báo.

- eventChan được gửi theo cơ chế non-blocking (select với default) để tránh block nếu không có listener; tuy nhiên điều này có thể drop sự kiện khi kênh đầy.

## Concurrency và thread-safety

- Sử dụng `nodeMu sync.RWMutex` để bảo vệ `nodes` và `peerToNode`:
  - Các hàm đọc (GetNode, GetAllNodes, IsNodeOnline, GetNodeCount) sử dụng RLock.
  - Các hàm ghi (RegisterNode, UpdateNodeFromAnnouncement, UpdateHeartbeat, onPeerDisconnected, checkNodeStatus) sử dụng Lock.

- `eventChan` có buffer (100) giúp giảm khả năng lost events; tuy nhiên vẫn dùng non-blocking send nên khi đầy event sẽ bị drop im lặng.

- `localNode` được khởi tạo một lần; nếu cần cập nhật nhiều field đồng thời, có thể cần bảo vệ bằng mutex nếu thay đổi trong runtime.

## Kịch bản sử dụng (ví dụ)

1) Khởi tạo NodeManager:

```go
nm := p2p.NewNodeManager(ctx, host, "node-1")
nm.Start()

// Lắng nghe event node
go func() {
    for ev := range nm.EventChan() {
        fmt.Printf("Node event: %v %s\n", ev.Type, ev.PeerID.String())
    }
}()
```

2) Khi nhận được announcement từ một peer (ví dụ trong handler message):

```go
ann, _ := p2p.AnnouncementFromBytes(data)
nm.UpdateNodeFromAnnouncement(remotePeerID, ann)
```

3) Cập nhật heartbeat khi nhận ping/application-level keepalive:

```go
nm.UpdateHeartbeat(remoteNodeID)
```

## Edge cases & lưu ý vận hành

- Mapping peer.ID ↔ nodeID phụ thuộc peer gửi đúng NodeAnnouncement; nếu peer không gửi hoặc gửi sai, ánh xạ có thể thiếu.
- `eventChan` gửi non-blocking có thể drop sự kiện; nếu hệ thống cần xử lý mọi event, nên chuyển sang blocking send hoặc tăng buffer và/hoặc có cơ chế backpressure.
- Nếu nhiều node được đăng ký nhưng không bao giờ đóng, map `nodes` có thể lớn — cân nhắc cơ chế TTL/garbage-collect cho node không còn active lâu.
- Trường `Addrs` được cập nhật trong `UpdateNodeFromAnnouncement` bằng `peerstore.Addrs(peerID)` — đảm bảo peerstore của host có thông tin địa chỉ; nếu không, `Addrs` có thể rỗng.
- Thời gian heartbeatTimeout mặc định 2 phút có thể phù hợp cho mạng không ổn định; có thể cấu hình từ file config nếu cần.

## Gợi ý cải tiến

- Expose `heartbeatTimeout` trong `NewNodeManager` hoặc cấu hình để dễ điều chỉnh runtime.
- Thay đổi cơ chế gửi `eventChan` thành blocking với context/timeout để đảm bảo không mất event quan trọng.
- Thêm chức năng garbage-collect node không được cập nhật trong khoảng thời gian dài (ví dụ 24 giờ) để tránh map tăng vô hạn.
- Cung cấp API để đồng bộ hóa `localNode` (cập nhật version/capabilities khi node thay đổi) và phát announcement tự động khi thông tin thay đổi.
- Thêm metric (Prometheus) cho số node online/offline, số event drop, etc.

## Gỡ lỗi (Troubleshooting)

- Không nhận event peer connected/disconnected:
  - Kiểm tra host.Network().Notify registration còn tồn tại (không bị GC).
  - Kiểm tra logs để xem callback `onPeerConnected`/`onPeerDisconnected` có chạy.

- Node không được đánh dấu online mặc dù có kết nối:
  - Kiểm tra `RegisterNode` và `UpdateNodeFromAnnouncement` có được gọi đúng không.
  - Kiểm tra `peerstore` để xem có addresses cho peer không.

- Sự kiện bị mất:
  - Tăng kích thước `eventChan` hoặc đổi cơ chế gửi sang blocking.

---
