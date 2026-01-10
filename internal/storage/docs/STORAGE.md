# Tài liệu module `internal/storage`

Tài liệu này mô tả kiến trúc, API, cách dùng và lưu ý vận hành của module `internal/storage` trong dự án `mpc-core`.
Ngôn ngữ: Tiếng Việt.

Mục lục
- Tổng quan
- Cấu trúc thư mục & file chính
- Storage (LevelDB) — API chi tiết
- Repository (Wallet/Session/KeyShare) — API & hành vi
- Cách sử dụng (ví dụ code)
- Bảo mật & mã hoá (KeyShare)
- Backup, migration và restore
- Concurrency, performance và lỗi thường gặp
- Testing & gợi ý cải tiến

---

1. Tổng quan

Module `internal/storage` cung cấp lớp trừu tượng lưu trữ dựa trên LevelDB (thư viện `github.com/syndtr/goleveldb/leveldb`) và các repository chuyên biệt để thao tác dữ liệu ứng dụng:
- `Storage` — wrapper cho LevelDB, cung cấp thao tác Put/Get/Delete, thao tác JSON, list theo prefix và batch.
- `WalletRepository` — lưu/đọc metadata ví.
- `SessionRepository` — lưu trạng thái phiên (session) của các protocol TSS.
- `KeyShareRepository` — lưu trữ phân mảnh khóa (keyshare) mã hoá và metadata kèm backup file.

Mục tiêu: đơn giản, nhẹ, phù hợp cho node chạy cục bộ; cung cấp API tiện dụng cho tầng ứng dụng.

---

2. Cấu trúc thư mục & file chính

- `internal/storage/leveldb.go` — định nghĩa `Storage` (mở DB, Put/Get/Delete, PutJSON/GetJSON, ListByPrefix, GetAllByPrefix, Batch API).
- `internal/storage/wallet_repo.go` — `WalletRepository` (Save/Get/Delete/List/Exists/GetByAddress).
- `internal/storage/session_repo.go` — `SessionRepository` (Save/Get/Delete, Update status/error, ListActiveSessions, ListSessionsByWallet, CleanupExpiredSessions).
- `internal/storage/keyshare_repo.go` — `KeyShareRepository` (Save/Get/Delete/Has/List metadata) và các hàm mã hoá/decrypt.

Các hằng số tiền tố khóa dùng để lưu trong LevelDB (định nghĩa trong leveldb.go):
- `PrefixWallet = "wallet:"`
- `PrefixKeyShare = "keyshare:"`
- `PrefixSession = "session:"`
- `PrefixNode = "node:"`, `PrefixTx = "tx:"` (dự phòng)

---

3. `Storage` (LevelDB) — API chi tiết

Khởi tạo:
- NewStorage(dataDir string) (*Storage, error)
  - Tạo thư mục `dataDir` nếu chưa có, mở file DB `mpc.db` trong thư mục đó.
  - Trả về `*Storage` hoặc lỗi.

Cơ bản:
- (s *Storage) Close() error
- (s *Storage) Put(key string, value []byte) error
- (s *Storage) Get(key string) ([]byte, error)
- (s *Storage) Delete(key string) error
- (s *Storage) Has(key string) (bool, error)

JSON helper:
- (s *Storage) PutJSON(key string, value interface{}) error — marshal JSON rồi Put.
- (s *Storage) GetJSON(key string, value interface{}) error — Get rồi Unmarshal.

Listing & prefix:
- (s *Storage) ListByPrefix(prefix string) ([]string, error) — trả về danh sách key.
- (s *Storage) GetAllByPrefix(prefix string) (map[string][]byte, error) — trả về map key->value cho prefix.

Batch:
- Batch struct: NewBatch(), (*Batch) Put(), Delete(), Write(), Reset() — hỗ trợ ghi nhiều thao tác atomically.

Concurrency:
- `Storage` sử dụng `sync.RWMutex` để đồng bộ các thao tác; Put/Delete/Write lấy Lock, Get/List/Has lấy RLock.

Lưu ý: methods trả nguyên byte slice; các repo cấp cao dùng PutJSON/GetJSON để thao tác cấu trúc Go.

---

4. Repository (Wallet/Session/KeyShare)

4.1 WalletRepository
- NewWalletRepository(storage *Storage)
- SaveWallet(wallet *types.WalletInfo) error — cập nhật wallet.UpdatedAt và PutJSON với key `wallet:<ID>`.
- GetWallet(walletID string) (*types.WalletInfo, error) — GetJSON, trả lỗi rõ ràng khi not found.
- DeleteWallet(walletID string) error
- ListWallets() ([]*types.WalletInfo, error) — quét tất cả key bắt đầu `wallet:` và unmarshal.
- WalletExists(walletID string) (bool, error)
- GetWalletByAddress(address string) (*types.WalletInfo, error) — duyệt danh sách ví để so sánh address (simple linear scan).

Lưu ý: `GetWalletByAddress` có chi phí O(n); nếu cần truy vấn nhiều, cân nhắc index thêm mapping address->walletID.

4.2 SessionRepository
- NewSessionRepository(storage *Storage)
- SaveSession(session *types.SessionState) error — cập nhật UpdatedAt, lưu key `session:<ID>`.
- GetSession(sessionID string) (*types.SessionState, error)
- DeleteSession(sessionID string) error
- UpdateSessionStatus/UpdateSessionError — helper đọc/ghi trạng thái.
- ListActiveSessions() ([]*types.SessionState, error) — chọn các session có Status == pending/running.
- ListSessionsByWallet(walletID string) ([]*types.SessionState, error)
- CleanupExpiredSessions(maxAge time.Duration) error — dùng Batch để xóa session completed/failed quá tuổi.

4.3 KeyShareRepository
- NewKeyShareRepository(storage *Storage, keyShareDir string, encryptionPassword string) (*KeyShareRepository, error)
  - Tạo thư mục `keyShareDir` với mode 0700.
  - Tạo khóa mã hoá AES-256 từ `sha256(encryptionPassword)` sử dụng toàn bộ 32 byte.
- SaveKeyShare(walletID, partyID string, localData *keygen.LocalPartySaveData) error
  - Marshal localData JSON, encrypt bằng AES-GCM, ghi file `<walletID>_<partyID>.keyshare` (0600).
  - Lưu metadata trong LevelDB với key `keyshare:<walletID>:<partyID>` chứa `types.KeyShare` (WalletID, PartyID, CreatedAt).
- GetKeyShare(walletID, partyID string) (*keygen.LocalPartySaveData, error)
  - Đọc file, decrypt, unmarshal JSON, trả về cấu trúc TSS local save data.
- DeleteKeyShare(walletID, partyID string) error — xóa file và metadata DB.
- HasKeyShare(walletID, partyID string) (bool, error)
- GetKeyShareMeta, ListKeySharesByWallet

Mã hoá: AES-GCM (block cipher AES with GCM), khóa là SHA256(password).
Nonce: tạo ngẫu nhiên theo `gcm.NonceSize()`; ciphertext lưu kèm nonce (nonce + sealed).

Lưu ý quan trọng: mật khẩu mã hoá được truyền khi khởi tạo repo; nếu mật khẩu mất, keyshares không thể giải mã. Không lưu mật khẩu plaintext trong code/config.

---

5. Cách sử dụng (ví dụ ngắn)

Ví dụ khởi tạo Storage và sử dụng WalletRepository:

```go
s, err := storage.NewStorage("./data")
if err != nil { /* xử lý */ }
defer s.Close()

walletRepo := storage.NewWalletRepository(s)
wallet := &types.WalletInfo{ID: "w1", Address: "0xabc"}
if err := walletRepo.SaveWallet(wallet); err != nil { /* xử lý */ }

w, err := walletRepo.GetWallet("w1")
```

Ví dụ KeyShareRepository:

```go
ksr, err := storage.NewKeyShareRepository(s, "./keystores", "strong-password")
if err != nil { /* xử lý */ }

err = ksr.SaveKeyShare("wallet1", "party1", localData)
// đọc
ld, err := ksr.GetKeyShare("wallet1", "party1")
```

---

6. Bảo mật & mã hoá

- `KeyShareRepository` mã hoá file bằng AES-GCM; khóa lấy từ SHA256(password). Đảm bảo:
  - Sử dụng mật khẩu đủ mạnh.
  - Thực hiện quản lý mật khẩu an toàn (env var, secrets manager). Không commit mật khẩu.
  - Thư mục keyShareDir được tạo với mode 0700; file keyshare với mode 0600.
- LevelDB file (`mpc.db`) không được mã hoá mặc định. Nếu dữ liệu nhạy cảm cần mã hoá, xem xét:
  - Mã hoá layer ứng dụng trước khi PutJSON (ví dụ mã hoá trường nhạy cảm) hoặc
  - Sử dụng filesystem encrypted volume / OS keystore.

---

7. Backup, migration và restore

- Backup đơn giản: sao chép thư mục `dataDir` (chứa `mpc.db`) và `keyShareDir`.
- Restore: dừng node, thay thế tệp DB và file keyshare, start lại.
- Migrations: khi thay đổi schema JSON, đảm bảo versioning trong các struct `types.*` và viết tool chuyển đổi; SessionRepository có phương thức CleanupExpiredSessions hữu ích cho housekeeping.

---

8. Concurrency, performance và lỗi thường gặp

- `Storage` dùng `sync.RWMutex` nên đồng bộ tốt cho truy vấn đồng thời; batch write lấy Lock toàn cục.
- `ListByPrefix` và `GetAllByPrefix` sử dụng iterator — copy giá trị trước khi lưu nếu không muốn tham chiếu tới buffer nội bộ.
- `GetWalletByAddress` và các hàm quét khác làm full-scan; không dùng index — giới hạn kích thước DB hoặc tạo index phụ nếu cần.
- Lỗi thường gặp:
  - `leveldb: not found` khi Get không tồn tại — repo chuyển thành lỗi có thông báo rõ ràng.
  - Quyền file khi ghi keyshare hoặc tạo thư mục (kiểm tra quyền và owner).

---

9. Testing & gợi ý cải tiến

- Unit test:
  - Mock `Storage` bằng LevelDB tạm thời (tmp dir) để test Save/Get/Delete/Batch.
  - Test KeyShare encrypt/decrypt với password đúng/sai.
- Cải tiến đề xuất:
  - Thêm index map address->walletID để tra cứu nhanh `GetWalletByAddress`.
  - Hỗ trợ mã hoá toàn bộ LevelDB (optionally) hoặc mã hoá trường nhạy cảm trước khi lưu.
  - Thêm TTL cho keyshares hoặc auto-rotate encrypted backups.
  - Thêm metrics (size of DB, number of keyshares) và health check API cho storage.

---

10. Tài liệu tham khảo

- File nguồn: `internal/storage/leveldb.go`, `wallet_repo.go`, `session_repo.go`, `keyshare_repo.go`.
- Thư viện: `github.com/syndtr/goleveldb/leveldb`, `crypto/aes`, `crypto/cipher`.

---
