# Tài liệu: internal/p2p/message.go

Tài liệu này mô tả chi tiết file `internal/p2p/message.go` — trách nhiệm, cấu trúc, API, cách dùng, và những lưu ý vận hành. Viết bằng tiếng Việt.

## Tổng quan

`message.go` chứa bộ quản lý thông điệp P2P cho node. Nhiệm vụ chính:
- Quản lý các phiên (session) cho các protocol TSS (keygen, sign, resharing).
- Định tuyến thông điệp đến handler phiên tương ứng.
- Cung cấp API để gửi thông điệp tới toàn bộ party, hoặc tới một party cụ thể.
- Xử lý một số loại tin nhắn cơ bản như node_info và ping.

File sử dụng `P2PHost` (đại diện host/libp2p trong code) để đăng ký handler và gửi/broadcast message.

## Các hằng số chính

- TopicTSSKeygen, TopicTSSSign, TopicTSSResharing: các topic TSS (không dùng trực tiếp trong MessageManager nhưng là chuẩn chủ đề trong hệ thống).
- MsgType...: các loại message (keygen, sign, node_info, ping, pong, ...).

## Struct chính

- MessageManager
  - host *P2PHost: tham chiếu tới P2P host để gửi/đăng ký handler.
  - ctx context.Context, cancel context.CancelFunc: quản lý vòng đời.
  - sessions map[string]*SessionMessageHandler: map lưu handler cho từng sessionID.
  - sessionMu sync.RWMutex: bảo vệ truy cập sessions.
  - log *logrus.Entry: logger.

- SessionMessageHandler
  - SessionID string
  - Type string: loại session (ví dụ "keygen"/"sign").
  - MsgChan chan *types.P2PMessage: kênh buffered (kích thước 100) để nhận message của session.
  - Done chan struct{}: kênh dùng để báo đóng/thoát cho handler.

## Hàm khởi tạo và lifecycle

- NewMessageManager(host *P2PHost) *MessageManager
  - Tạo context mới, map session, logger.
  - Đăng ký handler cho các MsgType chính trên host (keygen, sign, node_info, ping, ...).
  - Trả về MessageManager đã cấu hình.

- Start() error
  - Hiện tại chỉ khởi 1 goroutine `messageLoop()` (rỗng) và log bắt đầu.

- Stop() error
  - Huỷ context, khóa sessionMu và đóng Done cho tất cả session (để các goroutine chờ thoát), sau đó trả về.

## Quản lý session

- CreateSession(sessionID, sessionType string) *SessionMessageHandler
  - Tạo handler mới với MsgChan buffer 100 và Done channel, lưu vào map.
  - Log sự kiện tạo session.

- CloseSession(sessionID string)
  - Nếu có handler, đóng Done và xóa khỏi map.
  - Ghi log.

- GetSession(sessionID string) (*SessionMessageHandler, bool)
  - Trả về handler nếu tồn tại (thread-safe read lock).

## Gửi thông điệp

- SendToSession(sessionID string, msg *types.P2PMessage) bool
  - Lấy handler (RLock). Nếu không tồn tại trả false.
  - Gửi message vào handler.MsgChan theo kiểu non-blocking với select:
    - Nếu gửi được -> true
    - Nếu handler.Done đóng -> false
    - default -> channel đầy, log cảnh báo và trả false
  - Ghi chú: non-blocking send tránh deadlock nhưng có thể drop thông điệp nếu handler xử lý chậm.

- BroadcastToParties(sessionID string, partyIDs []string, data []byte, round int) error
  - Gọi BroadcastToPartiesWithType với MsgTypeKeygenRound mặc định.

- BroadcastToPartiesWithType(sessionID string, partyIDs []string, data []byte, round int, msgType string) error
  - Tạo `types.P2PMessage` với các trường: Type, SessionID, From (host.GetNodeID()), Round, Data, Timestamp (UnixNano).
  - Gọi `host.BroadcastMessage(msg)` để gửi/broadcast.

- SendToParty(sessionID, targetPartyID string, data []byte, round int) error
  - Gọi SendToPartyWithType với MsgTypeKeygenRound.

- SendToPartyWithType(sessionID, targetPartyID string, data []byte, round int, msgType string) error
  - Tạo message đặt `To: targetPartyID` và gọi `host.BroadcastMessage(msg)` (lưu ý: tên hàm `BroadcastMessage` nhưng vẫn dùng để gửi 1-to-1 — hành vi thực tế phụ thuộc `P2PHost`).

Ghi chú: Việc dùng `BroadcastMessage` cho gửi tới 1 peer có thể là wrapper trong `P2PHost` để route tới peer nếu `To` được đặt; đọc cài đặt `P2PHost` để chắc.

## Xử lý message đến (handlers)

Các handler đăng ký tại `NewMessageManager`:
- handleKeygenMessage, handleSignMessage: chuyển tiếp (`routeToSession`) tới session dựa trên SessionID.
- handleNodeInfoMessage: giải mã JSON sang `types.NodeInfo` và log debug.
- handlePingMessage: tạo message Pong (MsgTypePong) với To=msg.From và gửi lại bằng `host.BroadcastMessage`.

- routeToSession(msg *types.P2PMessage) error
  - Nếu msg.SessionID rỗng: log warn và bỏ qua.
  - Gọi SendToSession; nếu false log debug rằng session không tồn tại hoặc đã đóng.

## Nhận message trong SessionMessageHandler

- WaitForMessages(timeout time.Duration) []*types.P2PMessage
  - Ghi nhận tất cả message từ MsgChan cho đến khi timeout hoặc handler.Done được đóng.
  - Trả về slice các message thu được.

- ReceiveMessage(timeout time.Duration) (*types.P2PMessage, bool)
  - Chờ 1 message với timeout hoặc Done. Trả về (msg, true) nếu nhận được, hoặc (nil, false) nếu timeout/Done.

## Lưu ý concurrency và lifecycle

- `sessions` được bảo vệ bởi `sessionMu` (RWMutex) cho phép đọc nhiều và ghi đơn.
- `MsgChan` của session có buffer 100 — nếu handler xử lý chậm hơn tốc độ nhận message, channel sẽ đầy và các gửi mới sẽ bị drop (với cảnh báo log). Cân nhắc tăng buffer hoặc xử lý backpressure.
- Đóng `Done` được dùng như tín hiệu thoát cho goroutine chờ Receive/Wait; khi đóng Done, các cuộc chờ trên Receive/Wait kết thúc.
- `Stop()` đóng Done cho mọi session nhưng không đóng `MsgChan` — điều này tránh panic nếu có goroutine đang gửi vào kênh sau khi đóng, nhưng yêu cầu client phải xử lý khi không còn session tồn tại.
- `messageLoop()` hiện tại rỗng — có thể dùng để xử lý global tasks, nhưng hiện không làm gì.

## Vấn đề tiềm ẩn / edge cases

- Drop messages: vì SendToSession là non-blocking, thông điệp có thể bị mất nếu handler không đọc kịp.
- Goroutine leak: nếu caller tạo session nhưng không gọi CloseSession, các goroutine chờ trên Done/MsgChan có thể tồn tại lâu.
- Race khi đóng kênh: code đóng `Done` (chứ không đóng `MsgChan`), tránh panic cho người gửi; tuy nhiên nếu bạn muốn đóng MsgChan, cần đồng bộ đóng cẩn thận.
- Thời gian chờ (timeout): ReceiveMessage/WaitForMessages dùng time.NewTimer; đảm bảo timer.Stop() được gọi để tránh leak timer.

## Ví dụ sử dụng (mẫu)

1) Khởi tạo MessageManager và session:

```go
mm := NewMessageManager(host)
mm.Start()

session := mm.CreateSession("session-1", "keygen")

// goroutine xử lý message của session
go func() {
    for {
        msg, ok := session.ReceiveMessage(30 * time.Second)
        if !ok {
            // timeout hoặc session closed
            return
        }
        // xử lý msg
    }
}()

// gửi message tới session từ bên ngoài
p2pMsg := &types.P2PMessage{SessionID: "session-1", Type: MsgTypeKeygenRound, From: "me", Data: []byte("...")}
mm.SendToSession("session-1", p2pMsg)

// đóng session khi xong
mm.CloseSession("session-1")
mm.Stop()
```

2) Broadcast tới các party (từ trong protocol):

```go
err := mm.BroadcastToParties("session-1", []string{"p1", "p2"}, payload, 1)
if err != nil {
    // xử lý lỗi
}
```

## Gợi ý cải tiến

- Backpressure: thay vì non-blocking send và drop message, có thể dùng select với timeout hoặc queue trung gian có retry để tránh mất thông điệp quan trọng.
- messageLoop: tận dụng để xử lý global events, retransmit, garbage collection cho sessions lâu không hoạt động.
- Metrics: thêm counters cho message dropped, message received, sessions active.
- Tests: viết unit test mock `P2PHost` để verify `BroadcastToParties`, `SendToParty`, và `routeToSession`.
- Graceful shutdown: khi Stop() gọi, cân nhắc chờ một thời gian để session xử lý message đang tồn đọng trước khi force-close.
- Validation message: kiểm tra trường `To`/`From`/`SessionID` trước khi gửi/route.

---
