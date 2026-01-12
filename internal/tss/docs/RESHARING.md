# Tài liệu: resharing.go

Tài liệu này mô tả cấu trúc, luồng và các hàm quan trọng trong `internal/tss/resharing.go` (Resharing session manager). Nội dung bằng tiếng Việt, theo format giống `KEYGEN.md`: tổng quan, các struct chính, luồng lifecycle, thống kê channel, mô tả hàm chi tiết, edge cases và gợi ý cải tiến.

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
`resharing.go` quản lý các phiên tái chia sẻ khóa (resharing) giữa một tập các party cũ sang một tập các party mới, sử dụng `github.com/bnb-chain/tss-lib` package (resharing). File cung cấp:
- `ResharingManager` để khởi tạo/đăng ký/điều phối các phiên resharing.
- `ResharingSession` cho từng phiên: chứa tham số TSS, party IDs (cũ/mới), kênh nội bộ, xử lý tin nhắn P2P, lưu trữ và lifecycle của phiên.

Resharing hỗ trợ cả node là thành viên cũ (có phân mảnh khóa cũ) và thành viên mới (nhận phân mảnh mới). Phiên sẽ dùng `resharing.NewLocalParty` với local save data phù hợp.

## Các struct chính
- ResharingSession
  - ID, WalletID
  - OldThreshold, OldPartyIDs
  - NewThreshold, NewPartyIDs
  - LocalNodeID, IsOldMember, IsNewMember
  - oldPartyIDs/newPartyIDs (tss.SortedPartyIDs), ourOldPartyID/ourNewPartyID
  - params (*tss.ReSharingParameters), party (tss.Party), oldKeyData
  - Kênh: outChan (chan tss.Message), endChan (chan *keygen.LocalPartySaveData), errChan (chan error)
  - msgHandler (*p2p.SessionMessageHandler), msgManager (*p2p.MessageManager)
  - trạng thái: status/result/error + mu sync.RWMutex
  - repos: keyShareRepo, sessionRepo, walletRepo
  - log *logrus.Entry

- ResharingManager
  - msgManager và các repo, localNodeID
  - sessions map và sessionMu
  - timeout mặc định và logger

## Luồng hoạt động (lifecycle)
1. Gọi `StartResharing(ctx, req)` hoặc `JoinResharing(ctx, sessionID, req)` trên `ResharingManager`.
   - Xác thực yêu cầu (threshold >=2, số party >= threshold).
   - Kiểm tra vai trò node (isOldMember/isNewMember).
   - Nếu là thành viên cũ: đọc phân mảnh khóa cũ từ `keyShareRepo`.
   - Tạo session ID và `ResharingSession` (khởi tạo channel outChan/endChan/errChan, params, msgHandler).
   - Lưu `SessionState` vào `sessionRepo`.
   - Đăng ký session và chạy `go session.run(ctx, timeout)`.

2. Trong `ResharingSession.run(ctx, timeout)`:
   - Set status = "running".
   - Tạo `party` bằng `resharing.NewLocalParty`:
     - Nếu là thành viên cũ: truyền `*s.oldKeyData`.
     - Nếu là thành viên mới: truyền `keygen.LocalPartySaveData{}` (empty).
   - Gọi `party.Start()` trong goroutine, catch lỗi qua `errChan`.
   - Tạo context với timeout và vào vòng select:
     - `outChan`: quando TSS emit message -> `sendMessage` để serialize + gửi P2P.
     - `msgHandler.MsgChan`: nhận message P2P -> `handleMessage` -> Deserialize và `party.Update`.
     - `endChan`: khi hoàn tất -> `handleSuccess`.
     - `errChan`: lỗi từ party -> `handleError`.
     - `msgHandler.Done` hoặc ctx.Done() -> `handleError`/timeout.

3. Khi thành công: `handleSuccess` lưu phân mảnh mới (chỉ cho thành viên mới), cập nhật wallet info nếu cần, mark session completed.

## Danh sách channel và vai trò
- `outChan chan tss.Message` — buffer: 100
  - Producer: TSS local party (resharing).
  - Consumer: vòng `run()` -> `sendMessage` để forward ra P2P.
  - Mục đích: kênh output từ thư viện TSS.

- `endChan chan *keygen.LocalPartySaveData` — buffer: 1
  - Producer: TSS local party khi hoàn tất.
  - Consumer: `run()` -> `handleSuccess`.
  - Mục đích: nhận kết quả resharing (local save data mới).

- `errChan chan error` — buffer: 1
  - Producer: goroutine `party.Start()` hoặc các lỗi nội bộ.
  - Consumer: `run()` -> `handleError`.

- `s.msgHandler.MsgChan` (P2P inbound)
  - Producer: P2P layer khi nhận message cho session.
  - Consumer: `run()` -> `handleMessage`.

- `s.msgHandler.Done`
  - Producer: P2P layer khi session bị đóng.
  - Consumer: `run()` để dừng session.

Ghi chú buffer sizes: outChan 100 để tránh block thư viện TSS; endChan/errChan buffer 1 để giảm deadlock khi producer gửi sớm.

## Xử lý tin nhắn (send/receive)
- Gửi (`sendMessage`):
  - Serialize message bằng `SerializeMessage` -> JSON marshal -> gửi qua `msgManager`.
  - Trong resharing, danh sách đích (`allParties`) là union của OldPartyIDs và NewPartyIDs (loại trừ trùng lặp) vì resharing message có thể cần phát tới cả hai tập.
  - Nếu điểm-điểm thì dùng `SendToParty`.

- Nhận (`handleMessage`):
  - JSON unmarshal vào `MessageWrapper`.
  - Gộp `oldPartyIDs` và `newPartyIDs` thành `allPartyIDs` (kiểm tra và tránh trùng lặp) rồi gọi `DeserializeMessage(&wrapper, allPartyIDs)`.
  - Gọi `s.party.Update(parsedMsg)`.
  - Lưu ý: `tss.Update` có thể trả lỗi với nil cause (duplicate) — log debug và không fail trường hợp đó.

## Mô tả các hàm quan trọng
(Dưới đây mô tả inputs/outputs/side-effects và lỗi thường gặp)

- `NewResharingManager(msgManager, keyShareRepo, sessionRepo, walletRepo, localNodeID, timeout) *ResharingManager`
  - Mục đích: khởi tạo manager. Không trả lỗi; các repo nil có thể gây lỗi runtime sau này.

- `(rm *ResharingManager) StartResharing(ctx context.Context, req *ResharingRequest) (*ResharingSession, error)`
  - Mục đích: Tạo và bắt đầu session resharing mới.
  - Inputs: context, `ResharingRequest` (Old/New thresholds & party lists, wallet id).
  - Outputs: session hoặc error.
  - Side-effects: validate request, đọc oldKeyData từ repo nếu cần, persist SessionState, start goroutine `session.run`.
  - Lỗi: thiếu quyền tham gia (local node not in old or new), keyShareRepo.GetKeyShare lỗi, sessionRepo.SaveSession lỗi, params creation failure.

- `(rm *ResharingManager) JoinResharing(ctx, sessionID, req)`
  - Mục đích: Tham gia session đã tồn tại; nếu session đã đăng ký trả existing.
  - Side-effects: tương tự StartResharing, chú ý khóa sessionMu, lưu session.

- `(rm *ResharingManager) validateResharingRequest(req)`
  - Mục đích: Kiểm tra threshold và kích thước party list.
  - Lỗi: thiếu điều kiện (threshold < 2, số parties < threshold).

- `(rm *ResharingManager) createResharingParams(session *ResharingSession) *tss.ReSharingParameters`
  - Mục đích: Tạo `tss.ReSharingParameters` dùng cho resharing. Chuyển threshold người dùng -> tssThreshold = threshold - 1.
  - Side effects: sử dụng `tss.NewPeerContext` cho old/new party lists và chọn ourPartyID phù hợp (old hoặc new tùy role).

- `(rm *ResharingManager) GetSession(sessionID) (*ResharingSession, bool)`
  - Mục đích: Lấy session in-memory.

- `(rm *ResharingManager) CleanupSession(sessionID)`
  - Mục đích: Đóng P2P handler và xóa session; hiện tại đóng trực tiếp `session.outChan` — có rủi ro nếu party vẫn ghi vào channel.

- `(s *ResharingSession) run(ctx context.Context, timeout time.Duration)`
  - Mục đích: Vòng điều khiển chính của phiên resharing.
  - Side-effects: tạo party bằng `resharing.NewLocalParty`, start party, loop xử lý outChan/msgHandler/endChan/errChan/Done, set status và result.
  - Lưu ý: nếu s.IsOldMember thì truyền `*s.oldKeyData` vào NewLocalParty; nếu không, truyền empty `keygen.LocalPartySaveData{}`.

- `(s *ResharingSession) sendMessage(msg tss.Message) error`
  - Mục đích: Serialize và gửi message; tính `allParties` union old+new và broadcast đến toàn bộ allParties khi message.IsBroadcast().

- `(s *ResharingSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Mục đích: Unmarshal wrapper, xây `allPartyIDs` (union tss.SortedPartyIDs), DeserializeMessage rồi `s.party.Update`.
  - Lỗi: unmarshal fail, Deserialize fail, party.Update trả lỗi with cause -> báo lỗi.

- `(s *ResharingSession) handleSuccess(result *keygen.LocalPartySaveData)`
  - Mục đích: Khi resharing thành công, cập nhật trạng thái session; nếu node là thành viên mới thì lưu phân mảnh mới và cập nhật wallet info (threshold, totalParts, partyIDs).
  - Side-effects: s.keyShareRepo.SaveKeyShare, s.walletRepo.SaveWallet, s.sessionRepo.UpdateSessionStatus.
  - Lưu ý: thành viên cũ thường sẽ có phân mảnh cũ bị invalidated ngoài luồng (hiện code chỉ log khác biệt).

- `(s *ResharingSession) handleError(err error)`
  - Mục đích: Đánh dấu session failed, persist lỗi.

- `(s *ResharingSession) GetStatus(), GetResult(), WaitForCompletion(timeout)`
  - Mục đích: helper đọc trạng thái/kết quả giống các session khác (polling với ticker trong WaitForCompletion).

- `contains(slice []string, item string) bool` — helper nhỏ để kiểm tra phần tử trong slice.

## Đồng bộ hóa, trạng thái và lỗi
- `s.mu` bảo vệ status/result/error; `rm.sessionMu` bảo vệ map session.
- Phiên được persist initial state khi tạo; trạng thái cập nhật khi hoàn thành hoặc lỗi.
- Timeout: `run` tạo `ctx` với timeout và sẽ fail nếu quá thời hạn.

## Edge cases & lưu ý an toàn
- Closing channels: `CleanupSession` đóng `outChan` trực tiếp; nếu party vẫn ghi -> panic. Nên huỷ context/stop party trước khi đóng channel.
- Duplicate party IDs: `sendMessage` và `handleMessage` hợp nhất old/new lists để tránh gửi lặp, nhưng cần kiểm tra trùng lặp kỹ (hiện dùng `contains` logic khi build string slice và khi build tss.SortedPartyIDs tránh duplicates bằng so sánh Id).
- Member roles: node có thể là cả old và new — code hiện hỗ trợ hai flag IsOldMember/IsNewMember; cần đảm bảo ourOldPartyID/ourNewPartyID đều thiết lập nếu node ở cả hai tập.
- Persist/invalidate old share: khi resharing hoàn tất, phân mảnh cũ có thể cần mark invalid; hiện code lưu phân mảnh mới cho thành viên mới và log cho thành viên cũ.
- Casting: `resharing.NewLocalParty(...).(*resharing.LocalParty)` có thể panic nếu thư viện đổi kiểu trả về; cân nhắc dùng tss.Party interface.

## Gợi ý cải tiến
- Thêm method `Stop()`/`Shutdown()` cho `ResharingSession` để cancel context, đợi party dừng rồi mới đóng channels.
- Khi resharing hoàn tất, explícit invalidate phân mảnh cũ (ví dụ xóa hoặc mark revoked) để tránh accidental reuse.
- Thêm unit tests cho các kịch bản: chỉ old members, chỉ new members, overlap (node in both), timeout path, message duplicate handling.
- Kiểm tra và log rõ ràng khi node là cả old và new (xác định ourOldPartyID và ourNewPartyID phải chính xác).
- Thay casts concrete types bằng interface `tss.Party` hoặc safe type assertions with fallback and logging.

## Tóm tắt nhanh (cheat-sheet)
- Channels chính:
  - outChan (chan tss.Message, buf=100): TSS -> network
  - endChan (chan *keygen.LocalPartySaveData, buf=1): TSS result -> session
  - errChan (chan error, buf=1): thư viện -> session
  - s.msgHandler.MsgChan: network inbound -> session
  - s.msgHandler.Done: session closed signal
- Gọi flow: StartResharing/JoinResharing -> run() -> create party -> party.Start() -> outChan/msgHandler/endChan handling -> handleSuccess/handleError.

---
