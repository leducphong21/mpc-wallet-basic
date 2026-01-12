# Tài liệu: wallet/manager.go

Tài liệu này giải thích nội dung và hành vi của `internal/wallet/manager.go` (Wallet Manager). Định dạng và mức chi tiết giữ gần giống `internal/tss/docs/KEYGEN.md`: tổng quan, các struct/chức năng chính, mô tả chi tiết từng hàm (inputs/outputs/side-effects), luồng chính cho Create/Sign/Reshare, các edge case và gợi ý cải tiến.

Ngôn ngữ: tiếng Việt.

## Mục lục
- Tổng quan
- Các struct/khái niệm chính
- Luồng chính (CreateWallet, SignMessage/SignTransaction, Reshare)
- Mô tả các hàm quan trọng (contract: inputs/outputs/side-effects/errors)
- Các lưu ý kỹ thuật và edge cases
- Gợi ý cải tiến
- Cheatsheet nhanh

## Tổng quan
`wallet/manager.go` cung cấp lớp `Manager` — một façade để thao tác với ví trong hệ thống MPC:
- Tạo ví mới (tạo DKG/keygen session và lưu WalletInfo)
- Lấy/liệt kê/xóa ví
- Khởi ký message hoặc transaction phân tán (signing)
- Tái chia sẻ khóa (resharing) / làm mới shares
- Các helper để truy vấn keyshare

`Manager` kết hợp các thành phần khác của hệ thống: repositories (`walletRepo`, `keyShareRepo`, `sessionRepo`), các TSS managers (`keygenMgr`, `signingMgr`, `resharingMgr`), và `coordinator` (nếu hoạt động theo chế độ điều phối). Logger tích hợp `logrus`.

Manager không tự thực hiện TSS — nó gọi các manager tương ứng, chờ session hoàn thành (synchronous wait) và persist kết quả vào storage.

## Các struct/khái niệm chính
- Manager — struct chính (constructor: `NewManager(...)`).
  - Các field cần chú ý: `walletRepo`, `keyShareRepo`, `sessionRepo`, `keygenMgr`, `signingMgr`, `resharingMgr`, `coordinator`, `localNodeID`, `log`.
- mpcTypes (pkg/types) — chứa các request/response types: `KeygenRequest`, `SignRequest`, `TransactionRequest`, `ResharingRequest`, `WalletInfo`, `SignResult`, `ResharingResult`,... (dùng bởi Manager).

## Luồng chính
Tóm tắt ba luồng quan trọng:

1) CreateWallet (DKG/keygen)
- Tạo ID ví và tạo `KeygenRequest`.
- Nếu có `coordinator`: gọi `coordinator.InitiateKeygen(ctx, req)` để broadcast init; sau đó lấy session từ `keygenMgr.GetSession(sessionID)`.
- Nếu không có `coordinator`: gọi `keygenMgr.StartKeygen(ctx, req)` (single-node / test mode).
- Chờ `session.WaitForCompletion(timeout)`, lấy `LocalPartySaveData`.
- Recover public key/address (`tss.RecoverPublicKey`) và tạo `types.WalletInfo`.
- Lưu WalletInfo bằng `walletRepo.SaveWallet`.

2) SignMessage / SignTransaction
- Tính hash message (Keccak256) hoặc tx hash (EIP-155 signer.Hash(tx)).
- Tạo `SignRequest` (message hex, partyIDs, RequestID).
- Nếu có `coordinator`: `coordinator.InitiateSign(ctx, req)` và lấy session từ `signingMgr.GetSession(sessionID)`; else call `signingMgr.StartSigning` for single-node.
- Chờ `session.WaitForCompletion(timeout)`.
- Với SignTransaction: parse signature components R,S,V (hex -> big.Int), adjust V for EIP-155 then build signed tx, RLP encode -> rawTxHex.

3) ReshareWallet / RefreshKeyShares
- Validates oldThreshold matches wallet.
- Build internal `tss.ResharingRequest` and call `resharingMgr.StartResharing(ctx, internalReq)`.
- Chờ session completion; on success persist new wallet metadata where appropriate.

## Mô tả các hàm quan trọng
Phần này liệt kê mỗi hàm công khai của `Manager` (các exports) cùng hợp đồng (contract): inputs, outputs, side-effects, lỗi phổ biến.

- `NewManager(walletRepo, keyShareRepo, sessionRepo, keygenMgr, signingMgr, resharingMgr, coordinator, localNodeID) *Manager`
  - Mục đích: Khởi tạo `Manager`.
  - Inputs: các repo và manager cần thiết, `coordinator` có thể nil (single-node mode).
  - Outputs: *Manager
  - Side-effects: không có; nhưng passing nil cho repo/manager sẽ gây lỗi runtime khi sử dụng.

- `(m *Manager) CreateWallet(ctx context.Context, name string, threshold, totalParts int, partyIDs []string) (*mpcTypes.WalletInfo, error)`
  - Mục đích: Khởi tạo DKG/keygen và lưu thông tin ví khi hoàn tất.
  - Inputs: context, wallet name, threshold, totalParts, các party node IDs.
  - Outputs: `*WalletInfo` (lưu trong repository) hoặc error.
  - Side-effects:
    - Gọi `coordinator.InitiateKeygen` (nếu coordinator != nil) hoặc `keygenMgr.StartKeygen` (single-node).
    - Tạo session và chờ `WaitForCompletion` (blocking, timeout 5 phút trong code).
    - Lấy public key (RecoverPublicKey) và `walletRepo.SaveWallet`.
    - Lưu key share được thực hiện bởi `KeygenSession.handleSuccess` (tại node) — Manager chỉ lưu WalletInfo.
  - Lỗi thường gặp: không tìm thấy session sau initiation, keygen timeout, recover public key fail, save wallet fail.

- `(m *Manager) GetWallet(walletID string) (*mpcTypes.WalletInfo, error)`
  - Mục đích: Lấy WalletInfo từ repository.
  - Inputs: walletID
  - Outputs: WalletInfo hoặc error.
  - Side-effects: none.

- `(m *Manager) GetWalletByAddress(address string) (*mpcTypes.WalletInfo, error)`
  - Tương tự `GetWallet` nhưng truy vấn theo address.

- `(m *Manager) ListWallets() ([]*mpcTypes.WalletInfo, error)`
  - Trả danh sách ví.

- `(m *Manager) DeleteWallet(walletID string) error`
  - Mục đích: Xóa wallet metadata và xóa phân mảnh khóa local.
  - Side-effects:
    - Lấy wallet từ repo.
    - Gọi `keyShareRepo.DeleteKeyShare(walletID, m.localNodeID)` (log warning nếu lỗi).
    - Gọi `walletRepo.DeleteWallet(walletID)`.
  - Lỗi: lỗi lấy wallet, lỗi xóa wallet.

- `(m *Manager) SignMessage(ctx context.Context, walletID string, message []byte, signerIDs []string) (*mpcTypes.SignResult, error)`
  - Mục đích: Thực hiện signing phân tán trên `message`.
  - Inputs: context, walletID, message bytes (raw), signerIDs (subset of parties).
  - Outputs: `SignResult` (signature) hoặc error.
  - Side-effects:
    - Lấy wallet, validate signerIDs length >= wallet.Threshold.
    - Compute messageHash = Keccak256(message).
    - Build `SignRequest` and initiate sign via coordinator or start directly.
    - Wait for session completion (timeout 5 phút), then return result.
  - Lỗi: wallet not found, not enough signers, inability to initiate signing (coordinator error), signing timeout.

- `(m *Manager) SignTransaction(ctx context.Context, req *mpcTypes.TransactionRequest) (*mpcTypes.SignResult, string, error)`
  - Mục đích: Ký một giao dịch Ethereum, trả `SignResult` và rawTxHex (RLP-encoded signed tx).
  - Inputs: TransactionRequest (WalletID, To, Value, GasLimit, GasPrice, Data, Nonce, ChainID, PartyIDs).
  - Outputs: (SignResult, rawTxHex, error)
  - Side-effects:
    - Lấy wallet
    - Build `types.Transaction` and compute txHash via EIP-155 signer
    - Create and initiate signing session for txHash
    - Wait for signature result
    - Convert signature components R,S,V from hex to big.Int and adjust V for EIP-155
    - Build signedTx via `tx.WithSignature(signer, signatureBytes)` and RLP-encode
  - Lỗi phổ biến & caveats:
    - Invalid numeric inputs (value/gasPrice)
    - Invalid data hex
    - Missing key share
    - Incorrect V handling / signature format might break `WithSignature`
    - R/S conversion failures

- `(m *Manager) ReshareWallet(ctx context.Context, req *mpcTypes.ResharingRequest) (*mpcTypes.ResharingResult, error)`
  - Mục đích: Khởi chạy resharing trên cùng/different party set.
  - Inputs: ResharingRequest with old/new thresholds and party lists
  - Outputs: ResharingResult (new parties, threshold) or error.
  - Side-effects: validate wallet old threshold, call `resharingMgr.StartResharing`, wait completion (timeout 10 minutes).

- `(m *Manager) RefreshKeyShares(ctx context.Context, walletID string) (*mpcTypes.ResharingResult, error)`
  - Wrapper: dùng cái resharing flow với same parties and threshold.

- `(m *Manager) HasKeyShare(walletID string) (bool, error)`
  - Proxy to `keyShareRepo.HasKeyShare(walletID, localNodeID)`.

- `(m *Manager) GetKeyShareInfo(walletID string) (*mpcTypes.KeyShare, error)`
  - Proxy to `keyShareRepo.GetKeyShareMeta(walletID, localNodeID)`.

## Các lưu ý kỹ thuật và edge cases
- Synchronous wait: Manager chờ `session.WaitForCompletion` (blocking) với timeout cố định (5 phút cho keygen/sign, 10 phút cho resharing). Điều này có thể khiến handler API block lâu; cân nhắc chuyển thành async (fire-and-forget) với callback/notification.
- Coordinator optional: nếu `coordinator != nil` Manager sẽ gọi `coordinator.Initiate*` và sau đó lấy session từ manager. Nếu coordinator không phải lúc nào cũng phản hồi ngay, Manager sẽ báo lỗi "session not found after initiation". Kiểm tra cơ chế đảm bảo session đã prepare trên initiator (coordinator.Start may call Prepare locally) trước khi lấy.
- SignTransaction: hiện code tính `v = v + chainID*2+35` và sau đó gọi `tx.WithSignature(signer, append(append(r.Bytes(), s.Bytes()...), byte(result.V)))`. Hai điểm cần lưu ý:
  - `tx.WithSignature` expects the RLP-encoded signature bytes in the correct format (r, s, v) where v is already adjusted for EIP-155; ensure `v` is the final byte value.
  - Concatenating r.Bytes() and s.Bytes() without padding to 32 bytes can lead to incorrect length; padding to 32 bytes each is necessary for consistent signing format.
  - The code mixes `result.V` (original V from TSS) and adjusted v — double-check which value is appended.
  - Suggestion: build 65-byte signature explicitly with left-padding R/S to 32 bytes and final V as a single byte (adjusted for EIP-155) before calling `WithSignature`.
- Error handling: Manager logs and wraps errors but in several places returns generic fmt.Errorf messages; improve with typed errors for easier programmatic handling.
- Storage invariants: Manager assumes `walletRepo` and `keyShareRepo` operations succeed; failures in storing wallet or saving keyshare may leave system inconsistent (e.g., keyshare saved but wallet not persisted). Consider transactional approach or compensating actions.
- Security: Messages/requests that create sessions are not authenticated at Manager level — upstream should ensure only authorized callers can invoke Create/Reshare/Sign.

## Gợi ý cải tiến
- Asynchronous API: thay vì blocking `WaitForCompletion`, return immediately with sessionID and provide event/notification (webhook, pubsub, polling endpoint) when done.
- Improve SignTransaction signature handling: pad R/S to 32 bytes, compute final V correctly for EIP-155, and test with known vectors.
- Add retries/backoff when coordinator broadcast fails.
- Add metrics/tracing (histograms for time-to-complete, counters for timeouts/errors).
- Add unit/integration tests to simulate coordinator mode and single-node mode (use fake managers that simulate TSS completion quickly).
- Consider idempotency for CreateWallet/InitiateKeygen (use caller-provided session or wallet ID to avoid duplicates).

## Cheatsheet nhanh
- Create wallet: `CreateWallet(name, threshold, totalParts, partyIDs)` -> blocks up to 5m -> returns WalletInfo
- Sign raw bytes: `SignMessage(walletID, message, signerIDs)` -> blocks up to 5m -> returns SignResult (R,S,V hex)
- Sign transaction: `SignTransaction(txRequest)` -> builds tx, signs, returns SignResult + rawTxHex
- Reshare: `ReshareWallet(resharingRequest)` -> blocks up to 10m -> returns ResharingResult
- Storage access: walletRepo (wallet metadata), keyShareRepo (local key share presence/metadata), sessionRepo (session states)

---

