# Tài liệu module internal/p2p

Tài liệu này mô tả chi tiết module `internal/p2p`, tập trung vào các khái niệm, cấu trúc dữ liệu, luồng tin, API chính và các lưu ý khi sử dụng hoặc mở rộng.

---

## Mục lục

- Tổng quan
- Các hằng và kiểu dữ liệu chính
- Khởi tạo và vòng đời (Start / Stop)
- Gửi/nhận tin (stream, pubsub)
- Quản lý peer
- Luồng xử lý message
- Concurrency và các lưu ý an toàn
- Vấn đề thường gặp và khuyến nghị xử lý
- Ví dụ sử dụng (pseudo-code)
- Gợi ý cải tiến
- Mapping nhanh tới các hàm trong `host.go`

---

## 1. Tổng quan

`internal/p2p` triển khai phần giao tiếp ngang hàng (P2P) của node. File `host.go` định nghĩa `P2PHost`, chịu trách nhiệm chính cho các chức năng sau:

- Tạo và cấu hình libp2p host (identity, listen addresses, security);
- Đăng ký stream handler cho các protocol TSS, Keygen, Sign;
- Tích hợp các thành phần phụ trợ: Discovery, PubSubManager, NodeManager;
- Tập trung mọi message đến một kênh trung tâm (`msgChan`) để dispatch bởi handler ứng dụng.

Thiết kế tách biệt rõ ràng phần I/O (nhận/ghi stream, pubsub) và phần xử lý logic (handler theo `msg.Type`).

## 2. Các hằng và kiểu dữ liệu chính

- Hằng protocol (định danh protocol):
  - `ProtocolTSS = "/mpc-wallet/tss/1.0.0"`
  - `ProtocolKeygen = "/mpc-wallet/keygen/1.0.0"`
  - `ProtocolSign = "/mpc-wallet/sign/1.0.0"`

- `P2PHost` (các trường quan trọng):
  - `host host.Host` — đối tượng libp2p.
  - `ctx, cancel` — context dùng để điều phối vòng đời và hủy bỏ.
  - `cfg *config.P2PConfig` — cấu hình P2P.
  - `nodeID string` — ID logic của node.
  - `discovery *Discovery`, `pubsub *PubSubManager`, `nodeManager *NodeManager` — các thành phần phụ trợ.
  - `msgHandlers map[string]MessageHandler` — registry handlers theo `msg.Type`.
  - `msgChan chan *types.P2PMessage` — kênh trung tâm nhận message (buffered, kích thước 1000).
  - `peers map[peer.ID]*PeerInfo` + `peersMu sync.RWMutex` — trạng thái peers.

- `PeerInfo`:
  - `ID peer.ID`, `NodeID string`, `Addrs []multiaddr.Multiaddr`, `Status string`, `LastSeen time.Time`.

- `MessageHandler`:
  - Kiểu: `func(msg *types.P2PMessage) error` — xử lý message theo `msg.Type`.

## 3. Khởi tạo `P2PHost` (NewP2PHost)

Các bước khởi tạo chính:

1. Tải hoặc sinh khóa private (`loadOrGenerateKey(keyFile)`).
2. Tạo multiaddr lắng nghe từ cấu hình (`ListenAddr`, `Port`).
3. Tạo libp2p host với các tuỳ chọn (identity, listen addrs, security TLS/Noise, relay, NAT, hole punching).
4. Khởi tạo cấu trúc `P2PHost`, kênh message, map handler và map peers.
5. Đăng ký stream handler cho các protocol (gọi chung `handleStream`).
6. Đăng ký notify callbacks để cập nhật trạng thái peers (`onPeerConnected`, `onPeerDisconnected`).
7. Khởi tạo `NodeManager`, `PubSubManager` và `Discovery` theo cấu hình.
8. Chuyển `cfg.BootstrapPeers` thành `peer.AddrInfo` để sử dụng cho bootstrap/discovery.

Nếu PubSub khởi tạo thất bại, khởi tạo host phải được hủy bỏ và trả về lỗi.

## 4. Vòng đời: Start / Stop

- Start:
  - Kết nối tới bootstrap peers bằng `ConnectToPeer`.
  - Start `NodeManager`, `PubSubManager` và `Discovery` (nếu bật).
  - Khởi chạy goroutine xử lý chính: `handleMessages()`, `handlePubSubMessages()`, `handleDiscoveredPeers()`.

- Stop:
  - Gọi `cancel()` để hủy context và báo cho các goroutine dừng.
  - Dừng `discovery`, `pubsub`, `nodeManager` (nếu tồn tại).
  - Đóng `msgChan` và gọi `host.Close()` để giải phóng tài nguyên mạng.

Thứ tự gọi `cancel()` trước `close(msgChan)` giúp giảm nguy cơ panic do send vào channel đã đóng.

## 5. Gửi và nhận tin

- Gửi 1:1 qua stream:
  - `SendMessage(peerID, protocolID, msg)` thực hiện `host.NewStream`, marshal JSON, ghi 4-byte length (big-endian), ghi payload, đóng stream.

- Nhận stream:
  - `handleStream` thực hiện đọc 4-byte length (`readUint32`), đọc payload (`io.ReadFull`), unmarshal JSON thành `types.P2PMessage`, sau đó gửi vào `msgChan` để dispatch.

- PubSub (broadcast / topic):
  - `PublishToTopic(topic, msg)` và `BroadcastMessage(msg)` sử dụng `PubSubManager` để publish vào topic.
  - `handlePubSubMessages()` đọc từ `pubsub.IncomingChan()` và chuyển message vào `msgChan`.

Giao thức stream sử dụng cơ chế length-prefixed để phân tách message.

## 6. Quản lý peers

- Khi peer kết nối: `onPeerConnected(peerID)` thêm hoặc cập nhật `PeerInfo` trong `peers` map, lấy addrs từ peerstore và đặt `Status = "connected"` cùng `LastSeen`.
- Khi peer ngắt kết nối: `onPeerDisconnected(peerID)` loại bỏ hoặc cập nhật trạng thái tương ứng.
- API tra cứu phổ biến: `GetFullAddrs()`, `GetConnectedPeers()`, `GetPeerByNodeID(nodeID)`.

## 7. Luồng xử lý message

1. Nguồn message:
   - libp2p stream handler (1:1),
   - PubSub subscription (broad/many-to-many).
2. Các nguồn gửi `*types.P2PMessage` vào `msgChan`.
3. `handleMessages()` đọc từ `msgChan`, tra cứu handler theo `msg.Type` trong `msgHandlers` và gọi handler để xử lý.

Phân tầng này tách biệt I/O và xử lý ứng dụng giúp dễ kiểm thử và mở rộng.

## 8. Concurrency và các lưu ý an toàn

- `peers` được bảo vệ bằng `peersMu sync.RWMutex`.
- `msgChan` có buffer kích thước 1000. Khi producers (nhận message) nhanh hơn consumers (xử lý), kênh có thể đầy dẫn đến producers bị block.
- `msgHandlers` hiện là `map` không được bảo vệ; nếu cần đăng ký handler động trong khi hệ thống chạy, phải bảo vệ bằng mutex hoặc dùng `sync.Map`.
- `Stop()` hủy context trước, sau đó đóng `msgChan` để các producers có cơ hội thoát theo context.

## 9. Vấn đề thường gặp và khuyến nghị xử lý

- Lỗi bind port/địa chỉ: kiểm tra port đã bị chiếm hay firewall.
- Lỗi đọc/ghi file key trên Windows: đảm bảo đường dẫn và quyền ghi hợp lệ.
- Channel `msgChan` đầy: tăng buffer, xử lý message nhanh hơn, hoặc triển khai chính sách drop/buffer pool.
- Race khi thêm handler động: đăng ký handler trước khi Start hoặc bảo vệ `msgHandlers` bằng mutex.
- `SendMessage` chờ lâu khi peer không đáp: sử dụng context với timeout cho các thao tác mạng để tránh block vô hạn.

## 10. Ví dụ sử dụng (pseudo-code)

```go
cfg := &config.P2PConfig{ ListenAddr: "0.0.0.0", Port: 12000, BootstrapPeers: []string{} }
h, err := NewP2PHost(context.Background(), cfg, "my-node-id", "node.key")
if err != nil {
    // xử lý lỗi
}

h.RegisterHandler("tss:init", func(msg *types.P2PMessage) error {
    // xử lý logic TSS init
    return nil
})

if err := h.Start(); err != nil {
    // xử lý lỗi khi Start
}

peerID, ok := h.GetPeerByNodeID("other-node")
if ok {
    msg := &types.P2PMessage{ Type: "tss:init", /* ... */ }
    // Sử dụng context với timeout khi gửi
    h.SendMessage(peerID, ProtocolTSS, msg)
}

h.BroadcastMessage(&types.P2PMessage{ Type: "status:update", /* ... */ })

// Khi shutdown
h.Stop()
```

## 11. Gợi ý cải tiến

- Bảo vệ `msgHandlers` bằng mutex hoặc `sync.Map` nếu cần đăng ký handler khi runtime.
- Thêm timeout context cho `SendMessage` và các thao tác mạng.
- Xem xét chính sách khi `msgChan` đầy (drop, drop-oldest, tăng buffer hoặc worker pool).
- Thêm metrics (message in/out, peer counts) để phục vụ giám sát.
- Viết unit test cho `writeUint32`/`readUint32` và cơ chế encode/decode message.

## 12. Mapping nhanh tới các hàm trong `host.go`

- Khởi tạo: `NewP2PHost`
- Start/Stop: `Start`, `Stop`
- Gửi: `SendMessage`
- Broadcast/Publish: `BroadcastMessage`, `PublishToTopic`
- Stream handlers: `handleTSSStream`, `handleKeygenStream`, `handleSignStream` (dùng chung `handleStream`)
- Peer callbacks: `onPeerConnected`, `onPeerDisconnected`
- Helpers: `loadOrGenerateKey`, `writeUint32`, `readUint32`

---

Phiên bản: Tài liệu kỹ thuật cho module `internal/p2p`.
