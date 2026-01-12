# Tài liệu: keygen.go

Tài liệu này giải thích cấu trúc, luồng và các channel được sử dụng trong `internal/tss/keygen.go` (Key generation session manager). Nội dung bằng tiếng Việt, tập trung vào cách hoạt động, các channel, producers/consumers và những lưu ý khi triển khai.

## Mục lục
- Tổng quan
- Các struct chính
- Luồng hoạt động (lifecycle)
- Danh sách channel và mô tả (thống kê)
- Xử lý tin nhắn (send/receive)
- Đồng bộ hoá, lỗi và edge cases
- Gợi ý cải tiến
- Mô tả các hàm quan trọng

## Tổng quan
`keygen.go` quản lý các phiên tạo khóa TSS (threshold ECDSA key generation) thông qua hai thực thể chính:
- `KeygenManager`: quản lý nhiều phiên, lưu repository, khởi tạo session và cung cấp API (Prepare/Start/Join/List/etc.).
- `KeygenSession`: đại diện cho một phiên tạo khoá, chứa thông tin party, tham số TSS, kênh liên lạc nội bộ, xử lý tin nhắn P2P và vòng đời TSS.

File tích hợp thư viện `github.com/bnb-chain/tss-lib` (tss, keygen) và cơ chế P2P nội bộ (p2p.MessageManager / SessionMessageHandler).

## Các struct chính
- KeygenSession
  - Thông tin phiến: ID, WalletID, WalletName, Threshold, TotalParts, NodeIDs, LocalNodeID
  - TSS fields: `partyIDs`, `ourPartyID`, `params`, `party` (tss.Party)
  - Channel: `outChan`, `endChan`, `errChan`, `startChan`
  - Message handler / manager: `msgHandler`, `msgManager`
  - Context/timeout, trạng thái (status, result, error) và mutex `mu` để bảo vệ các trường trạng thái
  - Repositories: keyShareRepo, sessionRepo, walletRepo
  - Logger `log`

- KeygenManager
  - msgManager, repos và nodeID cục bộ
  - map session (sessions) với mutex `sessionMu`
  - timeout mặc định và logger

## Luồng hoạt động (lifecycle)
1. Gọi `PrepareKeygen` trong `KeygenManager`:
   - Kiểm tra tham số, tạo session ID (nếu chưa có), tạo `KeygenSession` và các tham số TSS.
   - Tạo `msgHandler := km.msgManager.CreateSession(sessionID, "keygen")` để nhận/gửi tin nhắn P2P cho phiên.
   - Lưu `SessionState` vào session repo.
   - Ghi session vào `km.sessions` và chạy `go session.run()` (khởi động vòng chờ sự kiện nhưng chưa bắt đầu TSS protocol).

2. Các node có thể gọi `Start()` trên `KeygenSession` khi tất cả node đã ready. `Start()` gửi tín hiệu vào `startChan`.

3. Trong `run()`:
   - Tạo context với timeout (từ s.ctx và s.timeout).
   - Chờ `startChan`, `ctx.Done()` (timeout), hoặc `s.msgHandler.Done` (session closed) trước khi bắt đầu.
   - Khi nhận tín hiệu bắt đầu: set status = "running"; tạo `party` bằng `keygen.NewLocalParty(s.params, s.outChan, s.endChan)`; gọi `party.Start()` trong goroutine và tiếp tục vòng chọn (select):
     - `outChan`: message TSS được emit bởi thư viện -> gọi `sendMessage` để serialize và gửi qua `msgManager`.
     - `s.msgHandler.MsgChan`: nhận message P2P -> `handleMessage` giải mã và gọi `party.Update(...)`.
     - `s.endChan`: khi TSS hoàn tất thành công -> `handleSuccess` (lưu keyshare, lưu wallet, cập nhật session status).
     - `s.errChan`: khi có lỗi nội bộ -> `handleError`.
     - `ctx.Done()` hoặc `s.msgHandler.Done` -> lỗi/timeouts -> `handleError`.

## Danh sách channel (thống kê) và vai trò
Dưới đây liệt kê các channel được khai báo trong `KeygenSession` và các channel liên quan từ `msgHandler`.

- `outChan chan tss.Message` — buffer: 100
  - Producer(s): TSS local party (thư viện `tss-lib`) khi muốn gửi message ra network.
  - Consumer(s): goroutine `s.run()` (case `case msg := <-s.outChan`), sau đó `sendMessage` để forward ra P2P.
  - Mục đích: kênh luồng ra của thư viện TSS; cho phép party xuất ra các message cần gửi tới các party khác. Buffer để tránh block trực tiếp thư viện TSS.

- `endChan chan *keygen.LocalPartySaveData` — buffer: 1
  - Producer(s): TSS local party (khi quá trình keygen hoàn thành và trả về LocalPartySaveData).
  - Consumer(s): goroutine `s.run()` (case `case result := <-s.endChan`).
  - Mục đích: nhận kết quả cuối cùng (key share data) sau khi protocol keygen hoàn tất.

- `errChan chan error` — buffer: 1
  - Producer(s): goroutine khởi chạy `party.Start()` (nếu lỗi xảy ra khi Start gọi) hoặc các phần khác có thể push lỗi nội bộ.
  - Consumer(s): goroutine `s.run()` (case `case err := <-s.errChan`).
  - Mục đích: truyền lỗi bất ngờ từ thư viện/process TSS đến vòng điều khiển session để xử lý chung (logging, cập nhật trạng thái, persist error).

- `startChan chan struct{}` — buffer: 1
  - Producer(s): bất kỳ ai gọi `s.Start()` (KeygenManager hoặc API).
  - Consumer(s): `s.run()` chờ để bắt đầu protocol.
  - Mục đích: tín hiệu 1-lần để bắt đầu TSS protocol; buffer size 1 để `Start()` không block nếu `run()` chưa chờ.

- `s.msgHandler.MsgChan` (từ `p2p.SessionMessageHandler`) — (kích thước do p2p implementation)
  - Producer(s): P2P layer (khi nhận message mạng cho session này).
  - Consumer(s): goroutine `s.run()` (case `case p2pMsg := <-s.msgHandler.MsgChan`).
  - Mục đích: channel nhận tất cả P2P messages (dưới dạng `types.P2PMessage`) cho session. Dữ liệu chứa wrapper JSON -> giải unwrap -> thành tss.Message -> feed vào `party.Update`.

- `s.msgHandler.Done` (từ `p2p.SessionMessageHandler`) — (chan struct{} hoặc tương tự)
  - Producer(s): p2p layer khi đóng/lỗi session.
  - Consumer(s): `s.run()` để nhận thông báo đóng session và làm cleanup / báo lỗi.
  - Mục đích: báo rằng session đã bị đóng từ phía P2P (ví dụ node offline, connection error, cleanup) và cần dừng phiên TSS.

Ghi chú về buffer sizes:
- `outChan` có buffer 100 để giảm khả năng block cho thư viện TSS; đây là thiết kế để thư viện không bị chặn khi gửi nhiều message nhanh.
- `endChan` và `errChan` buffer 1 để tránh tình huống deadlock nếu producer gửi trước khi consumer đã sẵn sàng.
- `startChan` buffer 1 để Start() không block nếu run chưa đọc.

## Xử lý tin nhắn (send/receive)
- Gửi (sendMessage):
  1. `SerializeMessage(msg)` -> wrapper (loại tự định nghĩa trong code).
  2. JSON marshal wrapper.
  3. Nếu `msg.IsBroadcast()` thì gọi `msgManager.BroadcastToParties(sessionID, NodeIDs, data, 0)`.
  4. Nếu là point-to-point, lấy `dest := msg.GetTo()` và gọi `msgManager.SendToParty(sessionID, dest[0].Id, data, 0)`.

- Nhận (handleMessage):
  1. JSON unmarshal vào `MessageWrapper`.
  2. `DeserializeMessage(&wrapper, s.partyIDs)` để chuyển thành `tss.Message`.
  3. Gọi `s.party.Update(tssMsg)` để feed message vào state machine TSS.
  4. Lưu ý: `tss.Update` có thể trả về error với nil cause (ví dụ duplicate message) — code hiện tại coi điều này là non-fatal: chỉ báo lỗi nếu `Cause() != nil`.

## Đồng bộ hóa, trạng thái và lỗi
- `s.mu sync.RWMutex` bảo vệ các trường trạng thái: `status`, `result`, `error`.
- `km.sessionMu sync.RWMutex` bảo vệ bản đồ `km.sessions`.
- Trạng thái session được persist tại PrepareKeygen và cập nhật khi complete/fail (`sessionRepo.UpdateSessionStatus`, `UpdateSessionError`).
- Timeout/ctx: `run()` tạo `ctx, cancel := context.WithTimeout(s.ctx, s.timeout)` để dừng phiên nếu quá thời gian cho phép.
- Xử lý lỗi TSS:
  - `party.Start()` được chạy trong goroutine; nếu `Start()` trả lỗi thì `s.errChan <- err.Cause()` (thực tế: code hiện tại kiểm tra `if err := s.party.Start(); err != nil { s.errChan <- err.Cause() }`).
  - `handleError` set status = "failed" và update vào sessionRepo.

## Edge cases & lưu ý an toàn
- Start tín hiệu có thể được gọi nhiều lần nhưng `Start()` sử dụng select với default để tránh block double-send vào `startChan`.
- Nếu session bị cleanup (`CleanupSession`) thì `km.msgManager.CloseSession(sessionID)`; code đóng `session.outChan` rồi xóa session khỏi map. Tuy nhiên:
  - Cần chú ý: nếu `outChan` bị đóng trong khi `party` vẫn ghi vào nó thì có thể gây panic. Đảm bảo shutdown party trước khi đóng outChan (hiện code đóng outChan trực tiếp trong `CleanupSession`).
  - Tốt hơn nên có cơ chế shutdown phối hợp: yêu cầu party thoát trước (ví dụ send cancel qua context) rồi mới đóng channels.
- Ghi nhận lỗi từ `tss.Update`: thư viện có thể trả lỗi "không có cause" cho message trùng lặp — hiện code xử lý hợp lý bằng cách log ở mức Debug và không fail.

## Gợi ý cải tiến (tùy chọn)
- Thay vì đóng `outChan` trực tiếp trong `CleanupSession`, gọi một phương thức shutdown lên party (nếu có) hoặc huỷ context session trước, đợi party kết thúc rồi mới đóng channel.
- Bổ sung unit tests mô phỏng lifecycle: Prepare -> Start -> nhận kết quả từ fake tss party, test lưu keyshare + wallet + cập nhật session.
- Xác minh rằng cast `keygen.NewLocalParty(...).(*keygen.LocalParty)` không gây panic khi thư viện thay đổi — có thể giữ kiểu `tss.Party` và chỉ gọi Start/Update/Stop trên interface.
- Tăng logging cho các trường hợp timeout và lỗi mạng để dễ chẩn đoán.

## Mô tả các hàm quan trọng

Phần này liệt kê các hàm/ phương thức chính trong `internal/tss/keygen.go`, mô tả ngắn gọn về mục đích, tham số (inputs), giá trị trả về (outputs), các side-effect chính và các lỗi thường gặp.

- `NewKeygenManager(msgManager *p2p.MessageManager, keyShareRepo *storage.KeyShareRepository, sessionRepo *storage.SessionRepository, walletRepo *storage.WalletRepository, localNodeID string, timeout time.Duration) *KeygenManager`
  - Mục đích: Khởi tạo và cấu hình một `KeygenManager` mới.
  - Inputs: các repository và `msgManager` để quản lý P2P, id của node cục bộ, timeout mặc định cho các session.
  - Outputs: con trỏ tới `KeygenManager` đã khởi tạo.
  - Side effects: không có side-effect ngoài việc tạo struct và ghi logger.
  - Lỗi: không trả lỗi; các tham số nil có thể dẫn đến lỗi tại runtime khi dùng manager.

- `(km *KeygenManager) StartKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error)`
  - Mục đích: Tiện ích kết hợp `PrepareKeygen` rồi `Start` — chuẩn bị session và ngay lập tức gửi tín hiệu bắt đầu.
  - Inputs: context (để huỷ/timeout) và `KeygenRequest` (chứa party IDs, threshold, wallet info...)
  - Outputs: session đã chuẩn bị và khởi chạy TSS (nếu thành công) hoặc lỗi.
  - Side effects: tạo session lưu vào repository, mở handler P2P, khởi chạy goroutine `session.run()` và gửi tín hiệu bắt đầu.
  - Lỗi: Các lỗi từ `PrepareKeygen` (tham số không hợp lệ, local node không trong party, lưu session thất bại, v.v.).

- `(km *KeygenManager) PrepareKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error)`
  - Mục đích: Tạo/đăng ký một `KeygenSession` nhưng chưa chạy TSS protocol (chỉ khởi chạy vòng xử lý tin nhắn và chờ `Start`).
  - Inputs: context và `KeygenRequest` (có thể chứa `SessionID` để join một session tồn tại).
  - Outputs: con trỏ `KeygenSession` hoặc lỗi.
  - Side effects:
    - Kiểm tra và tạo session ID (nếu cần).
    - Tạo `KeygenSession` với các channel (`outChan`, `endChan`, `errChan`, `startChan`).
    - Tạo `partyIDs`, `ourPartyID`, `params` cho TSS.
    - Tạo `msgHandler` (P2P) và lưu `SessionState` vào sessionRepo.
    - Đăng ký session vào `km.sessions` và khởi chạy `go session.run()`.
  - Lỗi: tham số không hợp lệ (threshold < 2, total < threshold, số party IDs không khớp), local node không nằm trong danh sách, lỗi khi tạo params, lỗi khi lưu session vào repo.

- `(km *KeygenManager) JoinKeygen(ctx context.Context, sessionID string, req *types.KeygenRequest) (*KeygenSession, error)`
  - Mục đích: Tham gia vào session tồn tại bằng `sessionID` (tương thích API cũ).
  - Inputs: context, sessionID, request (chứa wallet + party info).
  - Outputs: session hoặc lỗi (delegate tới `PrepareKeygen`).
  - Side effects: tương tự `PrepareKeygen`.

- `(km *KeygenManager) GetSession(sessionID string) (*KeygenSession, bool)`
  - Mục đích: Lấy session đã đăng ký trong bộ nhớ của manager (không truy vấn repo).
  - Inputs: sessionID
  - Outputs: (session, true) nếu tồn tại, (nil, false) nếu không.
  - Side effects: không có.

- `(km *KeygenManager) GetSessionState(sessionID string) (*types.SessionState, error)`
  - Mục đích: Lấy trạng thái phiên đã lưu từ `sessionRepo`.
  - Inputs: sessionID
  - Outputs: `SessionState` hoặc lỗi.
  - Side effects: truy vấn storage; lỗi nếu `sessionRepo` nil.

- `(km *KeygenManager) ListSessions() ([]*types.SessionState, error)`
  - Mục đích: Liệt kê các session active (pending/running) từ `sessionRepo`.
  - Inputs: none
  - Outputs: danh sách `SessionState` hoặc lỗi nếu repo nil.

- `(km *KeygenManager) CleanupSession(sessionID string)`
  - Mục đích: Đóng session trong bộ nhớ manager và giải phóng resource liên quan.
  - Inputs: sessionID
  - Outputs: none
  - Side effects:
    - Gọi `km.msgManager.CloseSession(sessionID)` để đóng handler P2P.
    - Đóng `session.outChan` và xóa session khỏi `km.sessions`.
  - Lưu ý rủi ro: đóng `outChan` khi party vẫn có thể ghi vào đó có thể gây panic; nên sử dụng shutdown phối hợp (xem phần gợi ý cải tiến).

- `(s *KeygenSession) Start()`
  - Mục đích: Gửi tín hiệu 1-lần để `run()` bắt đầu TSS protocol.
  - Inputs: none
  - Outputs: none
  - Side effects: gửi `struct{}{}` vào `s.startChan` (non-blocking). Nếu đã gửi trước đó, sẽ không block.

- `(s *KeygenSession) run()`
  - Mục đích: Vòng điều khiển chính của session — chờ start, khởi tạo TSS party, gửi/nhận message, xử lý kết quả hoặc lỗi.
  - Inputs: sử dụng `s.ctx`, `s.timeout`, `s.msgHandler` và các channel nội bộ.
  - Outputs: không trả về giá trị; cập nhật trạng thái session (`s.status`, `s.result`, `s.error`) và gọi repository để persist.
  - Side effects:
    - Tạo `ctx` với timeout, chờ `startChan`/timeout/`msgHandler.Done` trước khi bắt đầu.
    - Gọi `keygen.NewLocalParty` để tạo `party` và `party.Start()` trong goroutine.
    - Xử lý message từ `outChan` (gọi `sendMessage`), từ `msgHandler.MsgChan` (gọi `handleMessage`), từ `endChan` (gọi `handleSuccess`) và `errChan` (gọi `handleError`).
  - Lỗi: timeout, session closed, lỗi TSS (được gửi qua `errChan`).

- `(s *KeygenSession) sendMessage(msg tss.Message) error`
  - Mục đích: Serialize một `tss.Message` và gửi qua `s.msgManager` (broadcast hoặc point-to-point).
  - Inputs: `tss.Message`
  - Outputs: error nếu marshal/serialize hoặc gửi P2P thất bại.
  - Side effects: gọi `SerializeMessage`, `json.Marshal`, và `s.msgManager.BroadcastToParties` hoặc `s.msgManager.SendToParty`.

- `(s *KeygenSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Mục đích: Giải tuần tự hoá dữ liệu nhận từ mạng, chuyển thành `tss.Message` và cập nhật party (`s.party.Update`).
  - Inputs: `*types.P2PMessage` chứa trường Data (JSON wrapper).
  - Outputs: error nếu unmarshal/deserialization hoặc `party.Update` trả lỗi có cause.
  - Side effects: có thể log, không ghi persist; `party.Update` thay đổi trạng thái nội bộ của party.
  - Lưu ý: `tss.Update` có thể trả lỗi mà `Cause()` là nil cho các thông điệp trùng lặp — ở đây coi đó là non-fatal và chỉ log debug.

- `(s *KeygenSession) handleSuccess(result *keygen.LocalPartySaveData)`
  - Mục đích: Xử lý khi TSS hoàn tất thành công — recover public key, lưu key share, tạo/ lưu wallet info và cập nhật trạng thái session.
  - Inputs: `*keygen.LocalPartySaveData` (kết quả từ library tss)
  - Outputs: none
  - Side effects:
    - Gọi `RecoverPublicKey` để lấy public key và address.
    - Gọi `s.keyShareRepo.SaveKeyShare` để lưu phân mảnh khóa.
    - Tạo `types.WalletInfo` và gọi `s.walletRepo.SaveWallet` nếu `walletRepo` != nil.
    - Gọi `s.sessionRepo.UpdateSessionStatus` để đánh dấu `completed`.
  - Lỗi: lỗi khi recover public key, lưu keyshare hoặc lưu wallet sẽ được log; mặc định hàm không trả lỗi lên caller.

- `(s *KeygenSession) handleError(err error)`
  - Mục đích: Ghi nhận và persist lỗi khi session thất bại.
  - Inputs: `error`
  - Outputs: none
  - Side effects:
    - Cập nhật `s.status = "failed"` và `s.error = err`.
    - Log lỗi và gọi `s.sessionRepo.UpdateSessionError` để persist error.

- `(s *KeygenSession) GetStatus() string`
  - Mục đích: Lấy trạng thái hiện tại (`pending`/`running`/`completed`/`failed`).
  - Inputs: none
  - Outputs: string trạng thái
  - Side effects: không có (chỉ đọc protected bởi mutex)

- `(s *KeygenSession) GetResult() (*keygen.LocalPartySaveData, error)`
  - Mục đích: Trả kết quả đã lưu nếu session đã hoàn tất thành công.
  - Inputs: none
  - Outputs: kết quả `*keygen.LocalPartySaveData` hoặc lỗi nếu chưa hoàn tất hoặc có lỗi.
  - Side effects: đọc protected bởi mutex.

- `(s *KeygenSession) WaitForCompletion(timeout time.Duration) (*keygen.LocalPartySaveData, error)`
  - Mục đích: Polling đơn giản để chờ session hoàn tất trong một khoảng thời gian.
  - Inputs: timeout để chờ tối đa.
  - Outputs: kết quả hoặc lỗi (timeout hoặc lỗi nội bộ session).
  - Side effects: không có; sử dụng ticker 100ms để kiểm tra trạng thái.

## Các hàm helper (từ `internal/tss/party.go`)

Dưới đây là mô tả các hàm tiện ích quan trọng được sử dụng bởi `keygen.go`. Chúng nằm trong `internal/tss/party.go` và giúp tạo party IDs, tham số TSS, xử lý public key và tuần tự hoá message.

- `GeneratePartyID(nodeID string, index int) *tss.PartyID`
  - Mục đích: Tạo một `tss.PartyID` cho node cụ thể dựa trên `nodeID`.
  - Inputs: `nodeID` (chuỗi định danh node), `index` (chỉ số dùng nội bộ, hiện không trực tiếp sử dụng trong hàm nhưng giữ dấu chỗ).
  - Outputs: `*tss.PartyID`.
  - Side effects: tạo key bằng Keccak256(nodeID) rồi gọi `tss.NewPartyID`.
  - Lưu ý: PartyID.Id sẽ bằng `nodeID`, nên việc so sánh party bằng Id dùng nodeID trực tiếp.

- `CreatePartyIDs(nodeIDs []string) tss.SortedPartyIDs`
  - Mục đích: Chuyển mảng nodeID thành `tss.SortedPartyIDs` (mảng PartyID đã sắp xếp) dùng cho thư viện TSS.
  - Inputs: danh sách `nodeIDs`.
  - Outputs: `tss.SortedPartyIDs` (đã sắp xếp theo key nội bộ của PartyID).
  - Side effects: gọi `GeneratePartyID` cho từng node và `tss.SortPartyIDs` để sắp xếp.

- `GetPartyIndex(sortedPartyIDs tss.SortedPartyIDs, nodeID string) int`
  - Mục đích: Tìm chỉ số (index) của party có `Id == nodeID` trong danh sách đã sắp xếp.
  - Inputs: danh sách đã sắp xếp và `nodeID`.
  - Outputs: chỉ số (>=0) nếu tìm thấy hoặc `-1` nếu không tìm thấy.

- `CreateKeygenParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold, total int) *tss.Parameters`
  - Mục đích: Tạo `tss.Parameters` cho phiên keygen.
  - Inputs:
    - `partyIDs`: danh sách party đã sắp xếp,
    - `partyID`: PartyID tương ứng với local node,
    - `threshold`: số node tối thiểu người dùng cung cấp (ví dụ threshold 2 nghĩa là tssThreshold = 1),
    - `total`: tổng số party.
  - Outputs: `*tss.Parameters` hoặc `nil` nếu không tìm thấy `ourPartyID`.
  - Side effects: Gọi `tss.NewPeerContext` và `tss.NewParameters` với `tssThreshold = threshold - 1` (vì `tss-lib` nội bộ dùng t = threshold-1).
  - Lưu ý: Hàm trả `nil` nếu `ourPartyID` (local) không nằm trong `partyIDs`.

- `CreateSigningParams(...)`
  - Mục đích: Tương tự `CreateKeygenParams` nhưng dành cho signing flow; chuyển ngưỡng người dùng -> ngưỡng TSS bằng cách trừ 1.

- `PublicKeyToAddress(pubKey *ecdsa.PublicKey) string` và `PublicKeyToHex(pubKey *ecdsa.PublicKey) string`
  - Mục đích: Chuyển public key sang địa chỉ Ethereum (hex prefixed) và sang hex chuỗi.
  - Inputs: public key ECDSA
  - Outputs: chuỗi address hoặc hex.

- `GetPublicKeyFromLocalData(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, error)`
  - Mục đích: Lấy public key ECDSA từ `LocalPartySaveData` (kết quả keygen của tss-lib).
  - Inputs: `LocalPartySaveData`
  - Outputs: `*ecdsa.PublicKey` hoặc lỗi.
  - Side effects: tạo struct `ecdsa.PublicKey` từ X/Y điểm elliptic curve mà `localData` lưu.

- `RecoverPublicKey(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, string, error)`
  - Mục đích: Wrapper trên `GetPublicKeyFromLocalData` để trả thêm `address` bằng `PublicKeyToAddress`.
  - Inputs: `LocalPartySaveData`
  - Outputs: `(pubKey, address, error)`.

- `MessageWrapper` struct
  - Fields:
    - `From string` — nodeID người gửi
    - `To string` — nodeID người nhận (leave empty nếu broadcast)
    - `IsBroadcast bool` — true nếu broadcast
    - `Data []byte` — wire bytes của TSS message (tss.WireBytes())
    - `Round int` — trường dùng cho metadata (không bắt buộc)
  - Mục đích: định dạng message để gửi qua P2P layer (JSON marshaling).

- `SerializeMessage(msg tss.Message) (*MessageWrapper, error)`
  - Mục đích: Lấy wire bytes từ `tss.Message` (msg.WireBytes()) và tạo `MessageWrapper`.
  - Inputs: `tss.Message`.
  - Outputs: `*MessageWrapper` hoặc error nếu `WireBytes()` lỗi.
  - Side effects: điền `From` bằng `msg.GetFrom().Id` và `To` nếu message point-to-point.

- `DeserializeMessage(wrapper *MessageWrapper, partyIDs tss.SortedPartyIDs) (tss.ParsedMessage, error)`
  - Mục đích: Từ `MessageWrapper.Data` và `wrapper.From` tìm `fromPartyID` trong `partyIDs` rồi parse wire message bằng `tss.ParseWireMessage`.
  - Inputs: `MessageWrapper`, `partyIDs`.
  - Outputs: `tss.ParsedMessage` hoặc error nếu không tìm được sender hoặc parse thất bại.

- `SignatureData` + `GetSignature`
  - Mục đích: Chuyển đổi từ `common.SignatureData` của `tss-lib` sang struct `SignatureData` chứa R, S, V.

Ghi chú chung về các helper:
- Phần lớn helper tối giản và tập trung vào mapping giữa domain (nodeID) và các đối tượng TSS (PartyID, Parameters, wire bytes).
- Quan trọng: conversion threshold người dùng -> threshold cho `tss-lib` là `threshold - 1`. Đây là điểm hay bị nhầm lẫn khi thiết kế API: tài liệu và API nên luôn làm rõ quy ước này.
