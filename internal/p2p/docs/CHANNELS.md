# Channels trong module `internal/p2p`

Tài liệu này mô tả các channel (kênh) được sử dụng trong package `internal/p2p` — mục đích, kiểu dữ liệu, ai là người ghi/đọc, hành vi đóng kênh, và một vài lưu ý vận hành.

Checklist ngắn:
- Liệt kê tất cả channel nội bộ trong `internal/p2p`
- Ghi rõ buffer size, writer/reader, và ai đóng
- Ghi các lưu ý thread-safety và cách xử lý khi channel đầy / đóng


## Tóm tắt nhanh
- `Discovery.peerChan` — thông báo peer mới (buffered 100)
- `routingDisc.FindPeers(...)` — (external) trả về channel `peer.AddrInfo` từ libp2p routing discovery
- `P2PHost.msgChan` — kênh message core (buffered 1000)
- `PubSubManager.incomingChan` — kênh message đến từ PubSub (buffered 1000)
- `SessionMessageHandler.MsgChan` — kênh message cho mỗi phiên (buffered 100)
- `SessionMessageHandler.Done` — kênh đóng (signal) cho việc dừng phiên (unbuffered)


## Chi tiết từng channel

### 1) `Discovery.peerChan` — `chan peer.AddrInfo`
- File: `internal/p2p/discovery.go`
- Khởi tạo: `peerChan: make(chan peer.AddrInfo, 100)`
- Owner (writer): `Discovery.addPeer()` — khi phát hiện peer mới, `addPeer` sẽ cố gắng gửi `pi` vào kênh bằng `select { case d.peerChan <- pi: default: }`.
- Consumers (reader): thường là `P2PHost.handleDiscoveredPeers()` đọc từ `Discovery.PeerChan()` (read-only `<-chan peer.AddrInfo`).
- Đóng: `Discovery.Stop()` đóng kênh (`close(d.peerChan)`).
- Hành vi đặc biệt:
  - Gửi là non-blocking: nếu kênh đầy, giá trị sẽ bị drop (do có `default` trong select). Do đó discovery không bị block bởi người xử lý chậm.
  - Người đọc cần xử lý khi kênh đóng (ví dụ `for pi := range discovery.PeerChan() { ... }`), vì `Stop()` sẽ đóng kênh.


### 2) `routingDisc.FindPeers(...)` — `(<-chan peer.AddrInfo)`
- Thư viện: libp2p routing discovery (được gọi trong `d.routingDisc.FindPeers(d.ctx, DiscoveryNamespace)`).
- Đây là một channel do thư viện trả về (không do code mình tạo trực tiếp).
- Consumer: `Discovery.discoverPeers()` lặp `for peer := range peerChan { ... }`.
- Hành vi: channel do libp2p quản lý; có thể đóng khi hoàn tất tìm kiếm hoặc khi context bị huỷ. Luôn xử lý `range`/đóng đúng cách.


### 3) `P2PHost.msgChan` — `chan *types.P2PMessage`
- File: `internal/p2p/host.go`
- Khởi tạo: `msgChan: make(chan *types.P2PMessage, 1000)`
- Owner (writers):
  - `P2PHost.handleStream()` — đọc stream và `select { case p.msgChan <- &msg: case <-p.ctx.Done(): }`.
  - `P2PHost.handlePubSubMessages()` — nhận từ `pubsub.IncomingChan()` và `select { case p.msgChan <- msg: case <-p.ctx.Done(): }`.
- Consumers (reader): `P2PHost.handleMessages()` goroutine range trên `p.msgChan` và dispatch tới handler tương ứng.
- Đóng: `P2PHost.Stop()` gọi `close(p.msgChan)` (sau khi `p.cancel()` được gọi).
- Lưu ý:
  - Gửi vào `msgChan` ở `handleStream`/`handlePubSubMessages` uses `select` with `p.ctx.Done()` but không dùng `default` — điều này có nghĩa là nếu channel đầy, goroutine sẽ block cho tới khi có chỗ (trừ khi context bị huỷ). Buffer lớn (1000) giúp giảm xác suất block.
  - Việc đóng `p.msgChan` trong `Stop()` có thể gây race nếu một goroutine vẫn đang cố gửi vào kênh mà không kiểm tra `ctx.Done()` — trong code hiện tại, senders kiểm tra `p.ctx.Done()` trong select, và `Stop()` gọi `p.cancel()` trước khi `close(p.msgChan)`, giúp giảm rủi ro gửi vào kênh đã đóng. Tuy nhiên vẫn cần cẩn trọng với thứ tự hủy/đóng nếu thay đổi code.


### 4) `PubSubManager.incomingChan` — `chan *types.P2PMessage`
- File: `internal/p2p/pubsub.go`
- Khởi tạo: `incomingChan: make(chan *types.P2PMessage, 1000)`
- Owner (writer): `PubSubManager.readLoop()` — khi nhận message từ subscription, thực hiện `select { case psm.incomingChan <- &p2pMsg: case <-psm.ctx.Done(): default: ... }`.
- Consumers (reader): `P2PHost.handlePubSubMessages()` đọc `case msg := <-p.pubsub.IncomingChan():` và forward vào `p.msgChan`.
- Đóng: `PubSubManager.Stop()` đóng kênh (`close(psm.incomingChan)`).
- Hành vi đặc biệt:
  - Gửi dùng non-blocking send với `default` để drop message khi kênh đầy, kèm cảnh báo log.
  - Người đọc nên xử lý khi kênh đóng (ví dụ `for msg := range psm.IncomingChan() { ... }`) hoặc bằng select trên context.


### 5) `SessionMessageHandler.MsgChan` — `chan *types.P2PMessage`
- File: `internal/p2p/message.go`
- Khởi tạo: `MsgChan: make(chan *types.P2PMessage, 100)` trong `CreateSession()`.
- Owner (writer): `MessageManager.SendToSession()` (gọi `handler.MsgChan <- msg` trong select) — cũng có kiểm tra `handler.Done` để tránh gửi khi session đã đóng.
- Consumers (reader): code sử dụng session (ví dụ `WaitForMessages()` hoặc `ReceiveMessage()`) đọc từ `h.MsgChan`.
- Đóng: *MsgChan không bị đóng* trong `CloseSession()` — thay vào đó `CloseSession()` đóng `handler.Done` và xóa session khỏi map.
- Lưu ý quan trọng:
  - `Done` được dùng như signal dừng; các sender/receiver kiểm tra `Done` để ngừng gửi/nhận.
  - Vì `MsgChan` không bị đóng, consumer nên lắng nghe `Done` để biết khi kết thúc thay vì chờ `MsgChan` đóng.
  - `SendToSession` có `default` case: nếu kênh đầy thì sẽ log và trả false — tức hệ thống hiện tại chọn drop khi session quá chậm.


### 6) `SessionMessageHandler.Done` — `chan struct{}`
- File: `internal/p2p/message.go`
- Khởi tạo: `Done: make(chan struct{})` trong `CreateSession()`.
- Mục đích: signal đóng/thoát cho session. `CloseSession()` làm `close(handler.Done)`.
- Người dùng: sender sẽ chọn `case <-handler.Done:` để biết session đã đóng; receiver cũng check `case <-h.Done:`.


## Các quy tắc/luu ý chung khi làm việc với các channel trong `internal/p2p`
1. Phân rõ người "sở hữu" channel (owner) chịu trách nhiệm đóng channel. Trong code hiện tại:
   - `Discovery` đóng `peerChan` trong `Stop()`.
   - `PubSubManager` đóng `incomingChan` trong `Stop()`.
   - `P2PHost` đóng `msgChan` trong `Stop()`.
   - `SessionMessageHandler` sử dụng `Done` để signal, nhưng không đóng `MsgChan`.

2. Nếu kênh được gửi theo kiểu non-blocking (sử dụng `select { case ch <- v: default: }`), message có thể bị drop — đây là lựa chọn thiết kế để tránh block trên đường luồng discovery/pubsub.

3. Nếu kênh dùng send blocking (không có `default`), phải đảm bảo có consumer đang đọc hoặc có `ctx.Done()` để tránh leak/block lâu.

4. Khi đóng kênh, tất cả goroutine đọc bằng `for v := range ch` sẽ kết thúc; goroutine cố gửi vào kênh đã đóng sẽ panic. Vì vậy các sender nên kiểm tra context/Done trước khi gửi, hoặc owner nên đóng kênh sau khi đảm bảo không còn sender nào có thể gửi nữa.

5. Kích thước buffer đã được chọn (100 / 1000 / 100) để cân bằng giữa throughput và độ trễ; nếu thấy drop nhiều (log cảnh báo), cân nhắc tăng buffer hoặc thêm backpressure.


## Gợi ý cải tiến (tùy chọn)
- Thêm callback listener (observer) cho discovery thay vì chỉ dựa vào channel — giúp dễ mock và test hơn (đã được đề cập trong `DISCOVERY.md`).
- Chuẩn hoá kiểu shutdown: hiện tại Stop() thường gọi `cancel()` trước rồi `close(chan)` — tuân thủ thứ tự này để giảm race.
- Xem xét đóng `SessionMessageHandler.MsgChan` khi session thực sự kết thúc (đảm bảo không còn sender), hoặc chỉ dùng `Done` như hiện tại và tránh giả định kênh sẽ đóng.