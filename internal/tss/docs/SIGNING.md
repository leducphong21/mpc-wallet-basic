# Tài liệu: signing.go

Tài liệu này mô tả cấu trúc, luồng và các hàm quan trọng trong `internal/tss/signing.go` (Signing session manager). Nội dung bằng tiếng Việt, theo format giống `KEYGEN.md`: tổng quan, các struct chính, luồng lifecycle, thống kê channel, mô tả hàm chi tiết, edge cases và gợi ý cải tiến.

## Mục lục
- Tổng quan
- Các struct chính
- Luồng hoạt động (lifecycle)
- Danh sách channel và vai trò
- Xử lý tin nhắn (send/receive)
- Mô tả các hàm quan trọng (inputs/outputs/side-effects)
- Đồng bộ hóa, trạng thái và lỗi
- Edge cases & lưu ý an toàn
- Gợi ý cải tiến
- Tóm tắt nhanh (cheat-sheet)

## Tổng quan
`signing.go` quản lý các phiên ký phân tán (threshold ECDSA signing) dùng thư viện `github.com/bnb-chain/tss-lib`. File cung cấp:
- `SigningManager`: khởi tạo, chuẩn bị, join, liệt kê và cleanup các phiên ký;
- `SigningSession`: lưu trạng thái session, kênh nội bộ và vòng lặp chính để kết nối giữa thư viện TSS và P2P layer.

Mục tiêu: tách luồng xử lý TSS (tạo party, emit messages, nhận messages) khỏi cơ chế P2P và lưu trữ, đồng thời persist trạng thái session để giám sát.

## Các struct chính
- SigningSession
  - ID, RequestID, WalletID, Message (big.Int), MessageHex
  - SignerIDs, LocalNodeID, Threshold
  - TSS fields: partyIDs (tss.SortedPartyIDs), ourPartyID, params, party (tss.Party), keyData (LocalPartySaveData)
  - Channels: outChan (chan tss.Message), endChan (chan *common.SignatureData), errChan (chan error), startChan (chan struct{})
  - msgHandler (*p2p.SessionMessageHandler), msgManager (*p2p.MessageManager)
  - ctx, timeout
  - status/result/error + mu
  - sessionRepo
  - logger

- SigningManager
  - msgManager, keyShareRepo, sessionRepo, walletRepo, localNodeID
  - sessions map + sessionMu
  - timeout và logger

## Luồng hoạt động (lifecycle)
1. `PrepareSigning(ctx, req)` được gọi qua API hoặc `StartSigning` (wrapper):
   - Tạo sessionID (dùng req.RequestID nếu có).
   - Kiểm tra wallet tồn tại và threshold.
   - Kiểm tra local node là signer.
   - Lấy local key share từ `keyShareRepo` (bắt buộc để tham gia ký).
   - Decode message hex -> big.Int.
   - Tạo `SigningSession` với các channel, params (CreateSigningParams) và `msgHandler` từ `msgManager`.
   - Persist `SessionState` vào `sessionRepo`.
   - Thêm session vào `sm.sessions` và chạy `go session.run()` (chờ tín hiệu `Start`).

2. Khi mọi peer sẵn sàng gọi `SigningSession.Start()`:
   - `run()` sẽ khởi tạo `signing.NewLocalParty(s.Message, s.params, *s.keyData, s.outChan, s.endChan)` và gọi `party.Start()` trong goroutine.
   - Vòng select chính xử lý:
     - `outChan`: messages từ thư viện -> `sendMessage` -> gửi qua `msgManager` (BroadcastToPartiesWithType / SendToPartyWithType).
     - `msgHandler.MsgChan`: messages mạng -> `handleMessage` -> Deserialize -> `party.Update(...)`.
     - `endChan`: khi nhận signature result -> `handleSuccess` để lưu trạng thái và persist completed.
     - `errChan`: lỗi từ party -> `handleError`.
     - `msgHandler.Done` hoặc ctx.Done(): session bị đóng/timeout -> `handleError`.

3. Sau khi hoàn tất: `handleSuccess` chuyển `common.SignatureData` thành `SignatureData` (R,S,V), lưu vào session.result và cập nhật `sessionRepo`.

## Danh sách channel và vai trò
- `outChan chan tss.Message` — buffer: 100
  - Producer: `signing.LocalParty` (tss-lib) khi emit message.
  - Consumer: `SigningSession.run()` để serialize và gửi ra network.
  - Mục đích: output stream của thư viện TSS.

- `endChan chan *common.SignatureData` — buffer: 1
  - Producer: `signing.LocalParty` khi protocol hoàn tất và trả signature.
  - Consumer: `SigningSession.run()` để gọi `handleSuccess`.

- `errChan chan error` — buffer: 1
  - Producer: goroutine chạy `party.Start()` nếu Start trả lỗi (err.Cause()).
  - Consumer: `SigningSession.run()` để gọi `handleError`.

- `startChan chan struct{}` — buffer: 1
  - Producer: `SigningSession.Start()` (non-blocking)
  - Consumer: `SigningSession.run()` (đợi để bắt đầu protocol)

- `s.msgHandler.MsgChan` (P2P inbound)
  - Producer: P2P layer (khi nhận message cho session)
  - Consumer: `run()` -> `handleMessage` để feed vào TSS

- `s.msgHandler.Done`
  - Producer: P2P layer khi session bị đóng
  - Consumer: `run()` để dừng session an toàn

Ghi chú: buffer sizes được chọn để giảm deadlock và tránh block trực tiếp thư viện tss-lib.

## Xử lý tin nhắn (send/receive)
- Gửi (`sendMessage`):
  - Gọi `SerializeMessage(msg)` để lấy `MessageWrapper`.
  - JSON marshal wrapper.
  - Nếu `msg.IsBroadcast()` -> gọi `msgManager.BroadcastToPartiesWithType(s.ID, s.SignerIDs, data, 0, p2p.MsgTypeSignRound)`.
  - Nếu point-to-point -> `msgManager.SendToPartyWithType(s.ID, destId, data, 0, p2p.MsgTypeSignRound)`.
  - Lưu ý: tại đây `WithType` dùng `MsgTypeSignRound` để phân loại message cho layer P2P.

- Nhận (`handleMessage`):
  - JSON unmarshal vào `MessageWrapper`.
  - Gọi `DeserializeMessage(&wrapper, s.partyIDs)` để parse wire message.
  - Gọi `s.party.Update(parsedMsg)` để feed message vào state machine.
  - Lưu ý: thư viện `tss.Update` có thể trả lỗi mà `Cause()` là nil cho duplicate — code log debug và không fail trường hợp này.

## Mô tả các hàm quan trọng
- `NewSigningManager(msgManager, keyShareRepo, sessionRepo, walletRepo, localNodeID, timeout) *SigningManager`
  - Khởi tạo manager với các repo và message manager.
  - Không trả lỗi; các tham số nil có thể gây lỗi runtime khi sử dụng.

- `(sm *SigningManager) StartSigning(ctx context.Context, req *types.SignRequest) (*SigningSession, error)`
  - Convenience: chuẩn bị session rồi gọi `Start()`.
  - Side-effects: gọi `PrepareSigning` và gửi Start signal.

- `(sm *SigningManager) PrepareSigning(ctx context.Context, req *types.SignRequest) (*SigningSession, error)`
  - Mục đích: Tạo `SigningSession` nhưng không start TSS.
  - Inputs: context, `types.SignRequest` (WalletID, RequestID, PartyIDs, Message hex)
  - Outputs: `*SigningSession` hoặc error.
  - Side-effects:
    - Lấy wallet từ `walletRepo` để xác định threshold.
    - Kiểm tra danh sách signer đủ threshold.
    - Lấy local key share từ `keyShareRepo` (bắt buộc để tham gia ký).
    - Decode message hex -> big.Int.
    - Tạo params bằng `CreateSigningParams` (chuyển threshold người dùng -> tssThreshold = threshold - 1).
    - Tạo P2P session handler và persist `SessionState`.
    - Lưu session vào `sm.sessions` và `go session.run()`.
  - Lỗi phổ biến: wallet not found, not enough signers, local node not in signer list, failed to get key share, invalid message hex, failed to create params, failed to save session.

- `(sm *SigningManager) JoinSigning(ctx, sessionID, req)`
  - Delegate cho `PrepareSigning` sau khi đặt RequestID = sessionID.

- `(sm *SigningManager) GetSession(sessionID) (*SigningSession, bool)`
  - Lấy session đang active trong bộ nhớ manager.

- `(sm *SigningManager) CleanupSession(sessionID)`
  - Đóng P2P handler và xóa session; hiện impl đóng `session.outChan` trực tiếp (cần lưu ý về race với party ghi vào channel).

- `(s *SigningSession) Start()`
  - Gửi tín hiệu non-blocking vào `startChan` để `run()` bắt đầu TSS.

- `(s *SigningSession) run()`
  - Vòng điều khiển chính: đợi start, tạo party signing bằng `signing.NewLocalParty`, gọi `party.Start()` trong goroutine, xử lý outChan/msgHandler/endChan/errChan/Done, cập nhật trạng thái.
  - Lưu ý: `signing.NewLocalParty` được gọi với `s.Message`, `s.params` và `*s.keyData` (local save data). Nếu `keyData` nil hoặc không hợp lệ, Start sẽ fail.

- `(s *SigningSession) sendMessage(msg tss.Message) error`
  - Serialize và gửi message qua `msgManager` với message type `p2p.MsgTypeSignRound`.

- `(s *SigningSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Unmarshal wrapper, deserialize tss message, gọi `party.Update`.
  - Trả lỗi nếu unmarshal/deserialize hoặc `Update` trả lỗi có cause.

- `(s *SigningSession) handleSuccess(result *common.SignatureData)`
  - Chuyển `common.SignatureData` sang `SignatureData` (R,S,V) bằng `GetSignature`.
  - Cập nhật state -> status = "completed", result = sigData.
  - Log kết quả và gọi `s.sessionRepo.UpdateSessionStatus` để persist.

- `(s *SigningSession) handleError(err error)`
  - Đánh dấu session failed, lưu error và persist vào sessionRepo.

- `(s *SigningSession) GetStatus()/GetResult()/WaitForCompletion(timeout)`
  - Helpers để đọc trạng thái/kết quả; `WaitForCompletion` poll bằng ticker 100ms.

## Đồng bộ hóa, trạng thái và lỗi
- `s.mu` (RWMutex) bảo vệ `status/result/error`.
- `sm.sessionMu` bảo vệ map `sm.sessions`.
- `sessionRepo` được dùng để persist `SessionState` khi tạo và update status/error khi hoàn thành/failed.
- `ctx` + `timeout` trong `run()` đảm bảo session bị dừng nếu quá thời hạn.

## Edge cases & lưu ý an toàn
- Closing channels: `CleanupSession` đang đóng `session.outChan` ngay lập tức; nếu party vẫn ghi sẽ gây panic. Nên huỷ context và đợi party dừng trước khi đóng channel.
- `signing.NewLocalParty(...).(*signing.LocalParty)` là cast concrete type: nếu `tss-lib` thay đổi implementation, cast có thể panic. Khuyến nghị giữ `tss.Party` interface hoặc sử dụng type assertion an toàn.
- Invalid message hex: `PrepareSigning` decode message hex; nếu client gửi hex không hợp lệ, sẽ trả lỗi.
- Missing local key share: node phải có phân mảnh khóa (`keyShareRepo.GetKeyShare`) để tham gia ký; nếu không có -> lỗi.
- Duplicate messages: `tss.Update` có thể báo lỗi với nil cause cho duplicate messages; code hiện log debug và không fail.

## Gợi ý cải tiến
- Thêm `Stop()`/`Shutdown()` cho `SigningSession` để cancel context và đợi party kết thúc, sau đó mới đóng channels.
- Tránh cast trực tiếp sang concrete types của `tss-lib`; dùng `tss.Party` interface để giảm rủi ro khi cập nhật thư viện.
- Bổ sung unit tests cho các đường dẫn lỗi: invalid hex, missing keyshare, timeout, duplicate messages, và happy path (dùng fake `p2p.MessageManager` và fake party).
- Cải thiện logging: log trace cho từng round/step để dễ debug distributed protocol.

## Tóm tắt nhanh (cheat-sheet)
- Channels chính:
  - outChan (chan tss.Message, buf=100): TSS -> network
  - endChan (chan *common.SignatureData, buf=1): TSS result -> session
  - errChan (chan error, buf=1): TSS internal error -> session
  - startChan (chan struct{}, buf=1): external start signal -> session
  - s.msgHandler.MsgChan: network inbound -> session
  - s.msgHandler.Done: session closed signal
- Flow: PrepareSigning -> wait Start -> create signing.LocalParty -> party.Start() -> handle out/in/end/err -> handleSuccess/handleError

---
