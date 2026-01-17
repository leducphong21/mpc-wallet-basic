# Module documentation: internal/storage

This document describes the architecture, APIs, usage patterns, and operational notes for the `internal/storage` module in the `mpc-core` project.

Language: English (translation of the original Vietnamese document).

Table of contents
- Overview
- Directory structure & main files
- Storage (LevelDB) — detailed API
- Repositories (Wallet / Session / KeyShare) — API & behavior
- Usage examples
- Security & encryption (KeyShare)
- Backup, migration and restore
- Concurrency, performance and common errors
- Testing & improvement suggestions

---

1. Overview

The `internal/storage` module provides an abstraction layer over LevelDB (via `github.com/syndtr/goleveldb/leveldb`) and several domain-specific repositories to handle application data:

- `Storage` — a wrapper around LevelDB that exposes Put/Get/Delete operations, JSON helpers, prefix-based listing, and a batch API.
- `WalletRepository` — store/read wallet metadata.
- `SessionRepository` — persist TSS protocol session state.
- `KeyShareRepository` — store encrypted keyshare files and their metadata.

Intent: keep storage lightweight and easy to use for a local node, while providing convenient APIs for higher-level application code.

---

2. Directory structure & main files

- `internal/storage/leveldb.go` — defines `Storage` (open DB, Put/Get/Delete, PutJSON/GetJSON, ListByPrefix, GetAllByPrefix, Batch API).
- `internal/storage/wallet_repo.go` — `WalletRepository` implementation (Save/Get/Delete/List/Exists/GetByAddress).
- `internal/storage/session_repo.go` — `SessionRepository` (Save/Get/Delete, Update status/error, ListActiveSessions, ListSessionsByWallet, CleanupExpiredSessions).
- `internal/storage/keyshare_repo.go` — `KeyShareRepository` (Save/Get/Delete/Has/List metadata) and encryption/decryption helpers.

Common key prefixes used in LevelDB (defined in leveldb.go):
- `PrefixWallet = "wallet:"`
- `PrefixKeyShare = "keyshare:"`
- `PrefixSession = "session:"`
- `PrefixNode = "node:"`, `PrefixTx = "tx:"` (reserved)

---

3. `Storage` (LevelDB) — detailed API

Initialization:
- `NewStorage(dataDir string) (*Storage, error)`
  - Ensures the `dataDir` exists, opens a DB file (e.g. `mpc.db`) in that directory, and returns `*Storage` or an error.

Basic operations:
- `(s *Storage) Close() error`
- `(s *Storage) Put(key string, value []byte) error`
- `(s *Storage) Get(key string) ([]byte, error)`
- `(s *Storage) Delete(key string) error`
- `(s *Storage) Has(key string) (bool, error)`

JSON helpers:
- `(s *Storage) PutJSON(key string, value interface{}) error` — marshal JSON then Put.
- `(s *Storage) GetJSON(key string, value interface{}) error` — Get then unmarshal JSON into `value`.

Listing & prefix operations:
- `(s *Storage) ListByPrefix(prefix string) ([]string, error)` — returns a list of keys matching the prefix.
- `(s *Storage) GetAllByPrefix(prefix string) (map[string][]byte, error)` — returns a map key->value for the prefix.

Batch API:
- Batch struct: `NewBatch()`, `(*Batch) Put()`, `Delete()`, `Write()`, `Reset()` — supports atomic multi-operation writes.

Concurrency:
- `Storage` uses a `sync.RWMutex` to synchronize operations: Put/Delete/Write take the write lock; Get/List/Has take the read lock.

Note: methods operate on raw byte slices; higher-level repositories typically use `PutJSON`/`GetJSON` with Go structs.

---

4. Repositories (Wallet / Session / KeyShare)

4.1 WalletRepository
- `NewWalletRepository(storage *Storage)`
- `SaveWallet(wallet *types.WalletInfo) error` — updates `wallet.UpdatedAt` and stores JSON under `wallet:<ID>`.
- `GetWallet(walletID string) (*types.WalletInfo, error)` — returns a clear "not found" error when missing.
- `DeleteWallet(walletID string) error`
- `ListWallets() ([]*types.WalletInfo, error)` — iterates all keys with prefix `wallet:` and unmarshals each entry.
- `WalletExists(walletID string) (bool, error)`
- `GetWalletByAddress(address string) (*types.WalletInfo, error)` — simple linear scan comparing addresses.

Note: `GetWalletByAddress` is O(n). If address lookups are frequent, add an index mapping address -> walletID.

4.2 SessionRepository
- `NewSessionRepository(storage *Storage)`
- `SaveSession(session *types.SessionState) error` — updates `UpdatedAt` and stores under `session:<ID>`.
- `GetSession(sessionID string) (*types.SessionState, error)`
- `DeleteSession(sessionID string) error`
- `UpdateSessionStatus(sessionID, status string) error` and `UpdateSessionError(sessionID, err error) error` — helpers to update session state.
- `ListActiveSessions() ([]*types.SessionState, error)` — returns sessions with Status in pending/running.
- `ListSessionsByWallet(walletID string) ([]*types.SessionState, error)`
- `CleanupExpiredSessions(maxAge time.Duration) error` — uses a Batch to remove completed/failed sessions older than `maxAge`.

4.3 KeyShareRepository
- `NewKeyShareRepository(storage *Storage, keyShareDir string, encryptionPassword string) (*KeyShareRepository, error)`
  - Creates `keyShareDir` with `0700` mode if not present.
  - Derives an AES-256 key from `sha256(encryptionPassword)` (use the full 32 bytes).

- `SaveKeyShare(walletID, partyID string, localData *keygen.LocalPartySaveData) error`:
  - Marshal `localData` to JSON, encrypt with AES-GCM, and write a file named `<walletID>_<partyID>.keyshare` with mode `0600`.
  - Save metadata in LevelDB under `keyshare:<walletID>:<partyID>` containing a `types.KeyShare` struct (WalletID, PartyID, CreatedAt).

- `GetKeyShare(walletID, partyID string) (*keygen.LocalPartySaveData, error)`:
  - Read the file, decrypt, unmarshal JSON and return the TSS `LocalPartySaveData`.

- `DeleteKeyShare(walletID, partyID string) error` — removes the file and DB metadata.
- `HasKeyShare(walletID, partyID string) (bool, error)`
- `GetKeyShareMeta(walletID, partyID string) (*types.KeyShare, error)` and `ListKeySharesByWallet(walletID string)`.

Encryption details:
- AES-GCM is used for encryption; the key is derived as `SHA256(password)` (32 bytes).
- The nonce should be randomly generated with `gcm.NonceSize()` and stored together with the ciphertext (e.g. `nonce || ciphertext`).

Important note: the encryption password is required to decrypt keyshares. If the password is lost, stored keyshares become unreadable. Do not store the password in plaintext in code or a public repository.

---

5. Usage examples

Short example showing how to initialize `Storage` and use `WalletRepository`:

```
# pseudo-code (illustrative only)
s, err := storage.NewStorage("./data")
if err != nil { /* handle error */ }
defer s.Close()

walletRepo := storage.NewWalletRepository(s)
wallet := &types.WalletInfo{ID: "w1", Address: "0xabc"}
if err := walletRepo.SaveWallet(wallet); err != nil { /* handle error */ }

w, err := walletRepo.GetWallet("w1")
```

Example for `KeyShareRepository`:

```
# pseudo-code (illustrative only)
ksr, err := storage.NewKeyShareRepository(s, "./keystores", "strong-password")
if err != nil { /* handle error */ }

err = ksr.SaveKeyShare("wallet1", "party1", localData)
// read back
ld, err := ksr.GetKeyShare("wallet1", "party1")
```

---

6. Security & encryption

- `KeyShareRepository` encrypts keyshare files using AES-GCM; the encryption key is derived from `SHA256(password)`.
  - Use a strong password and manage it securely (environment variables, secret manager). Do not commit passwords.
  - Ensure `keyShareDir` is created with mode `0700` and keyshare files set to `0600`.
- LevelDB (`mpc.db`) is not encrypted by default. For sensitive data consider:
  - Encrypting sensitive fields at the application layer before storing via `PutJSON`, or
  - Running the DB on an encrypted filesystem / volume.

---

7. Backup, migration and restore

- Backup: copy the `dataDir` (contains `mpc.db`) and the `keyShareDir`.
  - To create a safe backup, stop the process that holds the DB open before copying files or use a snapshot mechanism provided by a wrapper.
- Restore: stop the node, replace the DB and keyshare files with the backup copies, then start the node.
- Migrations: when the JSON schema changes, version your structs (in `types.*`) and provide migration tools to transform stored records. `SessionRepository.CleanupExpiredSessions` is useful for housekeeping.

---

8. Concurrency, performance and common errors

- `Storage` uses `sync.RWMutex` and is safe for concurrent access from multiple goroutines inside the same process. Batch writes acquire the global write lock.
- `ListByPrefix` and `GetAllByPrefix` use iterators — copy values before storing them in long-lived structures to avoid referencing internal buffers.
- Scans such as `GetWalletByAddress` are full table scans and may be slow for large datasets — add indexes if necessary.

Common errors and their causes:
- `leveldb: not found` when Get fails — repositories should convert this to a clear "not found" error.
- File permission errors when writing keyshare files or creating directories — check owner and mode.
- Corruption from multiple processes opening the same DB — LevelDB requires exclusive access from a single process.

---

9. Testing & improvement suggestions

Testing suggestions:
- Use a temporary directory-backed LevelDB instance in unit tests to validate Save/Get/Delete/Batch semantics.
- Test KeyShare encryption/decryption with correct and incorrect passwords.

Suggested improvements:
- Add an index mapping address -> walletID for fast `GetWalletByAddress` queries.
- Optionally support full DB encryption or encrypt sensitive fields before storage.
- Add TTL/expiry for keyshares or automated encrypted backups/rotation.
- Expose storage metrics (DB size, keyshare count) and provide a health-check endpoint.

---

10. References

- Source files: `internal/storage/leveldb.go`, `wallet_repo.go`, `session_repo.go`, `keyshare_repo.go`.
- Libraries: `github.com/syndtr/goleveldb/leveldb`, `crypto/aes`, `crypto/cipher`.

---
