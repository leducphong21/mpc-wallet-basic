# Tài liệu: internal/p2p/pubsub.go

Tài liệu này mô tả chi tiết file `internal/p2p/pubsub.go` — mục đích, cấu trúc, API công khai, hành vi runtime, lưu ý vận hành và gợi ý cải tiến. Viết bằng tiếng Việt.

Mục tiêu: cung cấp thông tin để bảo trì, mở rộng và debug phần PubSub (GossipSub) của node.

---

Checklist công việc (tôi sẽ thực hiện):
- [x] Mô tả tổng quan và mục đích của `pubsub.go`.
- [x] Giải thích `PubSubManager` và `PubSubConfig` (trường, hành vi).
- [x] Mô tả chi tiết các hàm chính: khởi tạo, Start/Stop, Subscribe/Unsubscribe, Publish, handlers, đọc vòng lặp, heartbeat.
- [x] Nêu các lưu ý concurrency, edge-cases, và gợi ý cải tiến.
- [x] Thêm ví dụ sử dụng ngắn.

---

## Tổng quan

`pubsub.go` triển khai một wrapper quanh `libp2p` GossipSub (go-libp2p-pubsub). Mục đích chính:
- Tạo và quản lý các topic (keygen/sign/broadcast/heartbeat và topic phiên động).
- Đăng ký subscription để đọc tin, gắn handler cho từng loại message.
- Đóng gói publish (gửi message) và broadcast cho session hoặc topic cụ thể.
- Cung cấp kênh `IncomingChan()` để các thành phần khác tiêu thụ message nhận về.
- Gửi heartbeat định kỳ lên topic `TopicHeartbeat`.

Thiết kế nhắm tới: dễ đăng ký handler, tách việc đọc/giải mã message khỏi xử lý nghiệp vụ, và giảm rủi ro blocking bằng buffer/kênh non-blocking.

---

## Các hằng số topic

- `TopicKeygen` = "mpc/keygen"
- `TopicSign` = "mpc/sign"
- `TopicBroadcast` = "mpc/broadcast"
- `TopicHeartbeat` = "mpc/heartbeat"

Ngoài ra code tạo topic phiên động dạng `mpc/session/<sessionID>` khi cần.

---

## Struct chính

- `PubSubManager`
  - host host.Host: libp2p Host để tạo PubSub và truy vấn peerstore.
  - ps *pubsub.PubSub: instance GossipSub.
  - ctx, cancel: quản lý vòng đời.
  - nodeID string: id ứng dụng của node, dùng để so sánh trường `To` và `From` trong `types.P2PMessage`.
  - topics map[string]*pubsub.Topic: topic đã join.
  - subs map[string]*pubsub.Subscription: subscription cho topic.
  - topicsMu sync.RWMutex: bảo vệ `topics`/`subs`.
  - handlers map[string][]MessageHandler: map từ message type tới danh sách handler.
  - handlerMu sync.RWMutex: bảo vệ `handlers`.
  - incomingChan chan *types.P2PMessage: kênh buffer để đưa message tới tầng ứng dụng.
  - log *logrus.Entry: logger.

- `PubSubConfig` chứa các tuỳ chọn GossipSub (heartbeat interval, history, validate queue size, outbound queue size). Có hàm `DefaultPubSubConfig()` để trả về cấu hình mặc định.

---

## Khởi tạo và lifecycle

- `NewPubSubManager(ctx context.Context, h host.Host, nodeID string, cfg *PubSubConfig) (*PubSubManager, error)`
  - Tạo context con với cancel.
  - Tạo `pubsub.NewGossipSub` với một số tuỳ chọn (signature policy, queue sizes).
  - Khởi tạo maps, kênh `incomingChan` (buffer 1000) và logger.
  - Trả về instance; không tự động subscribe topic — `Start()` sẽ subscribe các chủ đề mặc định.

- `Start()`
  - Đăng ký các topic mặc định (Keygen, Sign, Broadcast, Heartbeat) bằng `Subscribe()`.
  - Khởi goroutine `heartbeatLoop()` để publish heartbeat định kỳ (mặc định 30s).

- `Stop()`
  - Huỷ context (cancel).
  - Huỷ subscription, đóng topic, đóng `incomingChan`.
  - Ghi log dừng service.

---

## Subscribe / Unsubscribe

- `Subscribe(topicName string) error`
  - Lock `topicsMu`, kiểm tra đã subscribe chưa, gọi `ps.Join(topicName)` và `topic.Subscribe()`.
  - Lưu `topic` và `sub` vào maps và khởi goroutine `readLoop(topicName, sub)` để nhận message.
  - Log sự kiện.

- `Unsubscribe(topicName string) error`
  - Huỷ `sub.Cancel()` và `topic.Close()` nếu tồn tại, xóa khỏi maps.
  - Log sự kiện.

Notes:
- `Subscribe` đảm bảo idempotence (nếu đã subscribe thì trả về nil).
- `SubscribeSession/UnsubscribeSession` là wrapper tạo topic `mpc/session/<sessionID>`.

---

## Publish

- `Publish(topicName string, msg *types.P2PMessage) error`
  - Nếu chưa join topic, cố subscribe tự động.
  - Gán `msg.From = psm.nodeID` và `msg.Timestamp = time.Now().UnixNano()`.
  - Marshal JSON và `topic.Publish(ctx, data)`.

- `PublishToSession(sessionID string, msg *types.P2PMessage) error` là tiện ích gọi `Publish("mpc/session/"+sessionID, msg)`.

Lưu ý:
- Message được gửi dưới dạng JSON bytes. Trường `From` và `Timestamp` được override bởi sender.
- Nếu topic chưa tồn tại, manager sẽ cố tạo nó; điều này giúp linh hoạt nhưng có thể làm tăng chi phí runtime.

---

## Đọc tin nhắn: `readLoop`

Hàm `readLoop(topicName string, sub *pubsub.Subscription)` chạy trong goroutine cho mỗi subscription:
1. Gọi `sub.Next(ctx)` để lấy *pubsub.Message*.
2. Nếu `msg.ReceivedFrom == psm.host.ID()` thì bỏ qua (skip self).
3. Unmarshal `msg.Data` vào `types.P2PMessage`.
4. Nếu `p2pMsg.To` không rỗng và khác `psm.nodeID` thì bỏ qua (message không dành cho node này).
5. Ghi log debug rồi gọi `handleMessage(&p2pMsg)` để chạy handler đã đăng ký.
6. Cố gắng enqueue message vào `incomingChan` (select với default):
   - Nếu kênh đầy, log cảnh báo và drop message.

Concurrency / robustness:
- `readLoop` tiếp tục khi gặp lỗi đọc, trừ khi context đã huỷ.
- Bỏ qua tin nhắn do chính node gửi để tránh xử lý lặp lại nội bộ.

---

## Xử lý message: `handleMessage`

- Lấy danh sách handler cho `msg.Type` và gọi lần lượt; nếu handler trả lỗi thì log warn.
- Handler có hình thức `type MessageHandler func(*types.P2PMessage) error` (định nghĩa trong code repo).

Gợi ý: handlers nên nhanh (không block lâu) vì `readLoop` đang gọi `handleMessage` đồng bộ; nếu cần xử lý nặng, handler nên spawn goroutine riêng.

---

## Heartbeat

- `heartbeatLoop()` gửi message `MsgTypePing` lên `TopicHeartbeat` mỗi 30s (sử dụng `Publish`).
- Message chứa `Type: MsgTypePing`, `From: nodeID`, `Timestamp`.

Use-case: node khác có thể lắng nghe `TopicHeartbeat` để cập nhật trạng thái node (LastSeen/heartbeat).

---

## Kênh incoming và API tiện ích

- `IncomingChan() <-chan *types.P2PMessage` trả về kênh chỉ đọc để tầng ứng dụng tiêu thụ message đã được lọc và giải mã.
- `GetTopicPeers(topicName string) []peer.ID` trả peers hiện đang trong topic (dùng `topic.ListPeers()`).
- `GetAllPeers() []peer.ID` trả danh sách peers từ `ps.ListPeers(TopicBroadcast)`.

Lưu ý: `GetAllPeers` dùng `TopicBroadcast` làm key; nếu hệ thống dùng topic khác, cần điều chỉnh.

---

## Concurrency & Sự cố thường gặp

- Buffering: `incomingChan` có buffer lớn (1000) để giảm nguy cơ drop; tuy nhiên nếu consumer chậm hơn producer, kênh vẫn có thể đầy và message bị drop.
- Non-blocking enqueue: readLoop dùng select default khi gửi vào `incomingChan`, vì vậy có thể mất message trong tình huống chịu tải cao.
- Handlers đăng ký nhiều: `handleMessage` gọi handlers tuần tự; một handler chậm sẽ trì hoãn handler tiếp theo. Nếu handler chậm, hãy spawn goroutine bên trong handler.
- Topic lifecycle: đóng topic (`topic.Close()`) và huỷ subscription (`sub.Cancel()`) cần được gọi đúng khi dừng để giải phóng tài nguyên.

---

## Edge cases & Lưu ý bảo mật

- Message authenticity/integrity: GossipSub hỗ trợ signature policy (`StrictSign`) trong `NewGossipSub`; tuy nhiên application-level vẫn nên kiểm tra `From` và nội dung message.
- Topic flooding & resource: joining quá nhiều topic hoặc giữ nhiều subscription có thể tiêu tốn memory/bandwidth.
- mpc payloads có thể nhạy cảm; cân nhắc mã hoá payload nếu cần privacy giữa peers.

---

## Ví dụ sử dụng ngắn

1) Khởi tạo và bắt đầu PubSubManager:

```go
cfg := p2p.DefaultPubSubConfig()
psm, err := p2p.NewPubSubManager(ctx, host, myNodeID, cfg)
if err != nil {
    // xử lý lỗi
}
psm.Start()

// Đăng handler cho loại message
psm.RegisterHandler("keygen_round", func(msg *types.P2PMessage) error {
    // xử lý message keygen
    return nil
})

// Đọc message từ incoming channel
go func() {
    for msg := range psm.IncomingChan() {
        // xử lý mọi message tới node
    }
}()

// Publish đến topic
msg := &types.P2PMessage{Type: "broadcast", Data: payload}
_ = psm.Publish(p2p.TopicBroadcast, msg)
```

2) Tạo và subscribe topic phiên

```go
sessionID := "session-abc"
psm.SubscribeSession(sessionID)
psm.RegisterHandler("session_msg", handler)
_ = psm.PublishToSession(sessionID, msg)
```

---

## Gợi ý cải tiến

- Backpressure/Retry: thay vì drop message khi `incomingChan` đầy, có thể dùng strategy: retry có backoff ngắn, hoặc dùng bounded worker pool để xử lý message ngay trong `readLoop`.
- Handler async: gọi handler trong goroutine có control concurrency (worker pool) để tránh block `readLoop`.
- Metrics: thêm counters cho messages received/dropped/handled, latency của handlers, số peers per topic.
- Configurable heartbeat interval: cho phép cấu hình qua `PubSubConfig` (hiện `heartbeatLoop` cứng 30s).
- Topic discovery: thêm API để enumerate dynamic session topics đang active.
- Rate limiting: để tránh message flood, có thể thêm rate limiter per-peer hoặc per-topic.

---

## Troubleshooting

- Không nhận message dù có peer gửi:
  - Kiểm tra node có join cùng topic không (Subscribe). 
  - Kiểm tra rằng publisher không gửi `To` khác với `psm.nodeID` (nếu sử dụng unicast via topic).
  - Bật log debug để xem liệu message có bị skip vì `ReceivedFrom == host.ID()`.

- Message bị drop (log "Incoming message channel full"):
  - Tăng kích thước buffer `incomingChan` hoặc cải tiến consumer để xử lý nhanh hơn.
  - Xem metrics nếu có để xác định throughput.

- Publish lỗi:
  - Kiểm tra lỗi trả về từ `Publish` (topic tồn tại, kết nối libp2p, v.v.).

---

