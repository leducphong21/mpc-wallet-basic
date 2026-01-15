# Document: wallet/manager.go

This document explains the contents and behavior of `internal/wallet/manager.go` (Wallet Manager). The format and level of detail follow the style of `internal/tss/docs/KEYGEN.md`: an overview, main structs/functions, detailed function descriptions (inputs/outputs/side-effects), main flows for Create/Sign/Reshare, edge cases, and improvement suggestions.

Language: English.

## Table of Contents
- Overview
- Key structs/concepts
- Main flows (CreateWallet, SignMessage/SignTransaction, Reshare)
- Detailed descriptions of important functions (contract: inputs/outputs/side-effects/errors)
- Technical notes and edge cases
- Improvement suggestions
- Quick cheatsheet

## Overview

`wallet/manager.go` provides the `Manager` — a facade for wallet-related operations in the MPC system:
- Create a new wallet (start DKG/keygen session and save WalletInfo)
- Retrieve/list/delete wallets
- Perform distributed signing for messages and transactions
- Reshare or refresh key shares
- Helpers to query key-share information

The `Manager` composes other system components: repositories (`walletRepo`, `keyShareRepo`, `sessionRepo`), TSS managers (`keygenMgr`, `signingMgr`, `resharingMgr`), and an optional `coordinator` (used when running in coordinator mode). Logging uses `logrus`.

The Manager does not itself implement TSS protocols — it delegates to the respective TSS managers, waits synchronously for sessions to complete, and persists results to storage.

## Key structs / concepts
- Manager — the primary struct (constructor: `NewManager(...)`).
  - Important fields: `walletRepo`, `keyShareRepo`, `sessionRepo`, `keygenMgr`, `signingMgr`, `resharingMgr`, `coordinator`, `localNodeID`, `log`.
- mpcTypes (pkg/types) — types used by Manager: `KeygenRequest`, `SignRequest`, `TransactionRequest`, `ResharingRequest`, `WalletInfo`, `SignResult`, `ResharingResult`, etc.

## Main flows
A summary of three important flows:

1) CreateWallet (DKG/keygen)
- Generate a wallet ID and build a `KeygenRequest`.
- If `coordinator` is present: call `coordinator.InitiateKeygen(ctx, req)` to broadcast the initiation; then obtain the session from `keygenMgr.GetSession(sessionID)`.
- If `coordinator` is nil: call `keygenMgr.StartKeygen(ctx, req)` (single-node/test mode).
- Wait for the session to complete synchronously (blocking). The code typically uses a 5-minute timeout.
- Obtain `LocalPartySaveData` from the completed session.
- Recover the public key/address (e.g., via `tss.RecoverPublicKey`) and create a `types.WalletInfo`.
- Persist `WalletInfo` using `walletRepo.SaveWallet`.

Note: Saving the local key share is performed by the keygen session's success handler on the node — the Manager persists wallet metadata only.

2) SignMessage / SignTransaction
- Compute the hash of the message (Keccak256) or the transaction hash (EIP-155 signing hash).
- Build a `SignRequest` (message hash hex, participating party IDs, request ID).
- If `coordinator` exists: call `coordinator.InitiateSign(ctx, req)` and then get the session from `signingMgr.GetSession(sessionID)`; otherwise call `signingMgr.StartSigning` for single-node signing.
- Wait for the session to complete (blocking, timeout commonly 5 minutes).
- For transactions: parse the signature components R, S, V (hex to big.Int), adjust V according to EIP-155, assemble the 65-byte signature (R||S||V) with proper 32-byte padding for R and S, then call `tx.WithSignature(signer, signature)` to produce a signed transaction. RLP-encode the signed tx to produce `rawTxHex`.

3) ReshareWallet / RefreshKeyShares
- Validate the old threshold matches the wallet metadata when applicable.
- Build an internal `tss.ResharingRequest` and call `resharingMgr.StartResharing(ctx, internalReq)`.
- Wait for the session to complete; on success persist updated wallet metadata if applicable.

## Detailed descriptions of important functions
This section lists the public functions (Manager methods) and their contracts.

- `NewManager(walletRepo, keyShareRepo, sessionRepo, keygenMgr, signingMgr, resharingMgr, coordinator, localNodeID) *Manager`
  - Purpose: Construct a `Manager` instance.
  - Inputs: required repositories and managers; `coordinator` may be nil for single-node mode.
  - Outputs: `*Manager` instance.
  - Side-effects: none. Passing nil for required dependencies will cause runtime errors when methods are used.

- `(m *Manager) CreateWallet(ctx context.Context, name string, threshold, totalParts int, partyIDs []string) (*mpcTypes.WalletInfo, error)`
  - Purpose: Start DKG/keygen and save wallet metadata when complete.
  - Inputs: context, wallet name, threshold, totalParts, list of party node IDs.
  - Outputs: `*WalletInfo` persisted in repository, or an error.
  - Side-effects:
    - Calls `coordinator.InitiateKeygen` (if coordinator != nil) or `keygenMgr.StartKeygen` (single-node).
    - Blocks on `session.WaitForCompletion` (timeout typically 5 minutes).
    - Recovers the public key and persists `WalletInfo` via `walletRepo.SaveWallet`.
  - Common errors: session not found after initiation, keygen timeout, public key recovery failed, save failure.

- `(m *Manager) GetWallet(walletID string) (*mpcTypes.WalletInfo, error)`
  - Purpose: Retrieve wallet metadata from storage.
  - Inputs: walletID.
  - Outputs: `WalletInfo` or error.
  - Side-effects: none.

- `(m *Manager) GetWalletByAddress(address string) (*mpcTypes.WalletInfo, error)`
  - Similar to `GetWallet` but queries by address.

- `(m *Manager) ListWallets() ([]*mpcTypes.WalletInfo, error)`
  - Returns a list of wallets.

- `(m *Manager) DeleteWallet(walletID string) error`
  - Purpose: Delete wallet metadata and the local key share.
  - Side-effects:
    - Retrieve the wallet from repository.
    - Call `keyShareRepo.DeleteKeyShare(walletID, m.localNodeID)` (logs a warning if deletion of local share fails).
    - Call `walletRepo.DeleteWallet(walletID)`.
  - Common errors: failure to find wallet, failure to delete wallet metadata.

- `(m *Manager) SignMessage(ctx context.Context, walletID string, message []byte, signerIDs []string) (*mpcTypes.SignResult, error)`
  - Purpose: Perform distributed signing over arbitrary bytes.
  - Inputs: context, walletID, raw message bytes, list of signer IDs (subset of party nodes).
  - Outputs: `SignResult` (signature R/S/V hex) or error.
  - Side-effects:
    - Retrieve wallet and validate that `len(signerIDs) >= wallet.Threshold`.
    - Compute `messageHash = Keccak256(message)`.
    - Build `SignRequest` and initiate signing via `coordinator` or `signingMgr`.
    - Block until session completes (timeout ~5 minutes), then return the result.
  - Errors: wallet not found, insufficient signers, failure to initiate signing, signing timeout.

- `(m *Manager) SignTransaction(ctx context.Context, req *mpcTypes.TransactionRequest) (*mpcTypes.SignResult, string, error)`
  - Purpose: Sign an Ethereum transaction and return the `SignResult` plus the raw signed transaction hex.
  - Inputs: `TransactionRequest` (contains WalletID, To, Value, GasLimit, GasPrice, Data, Nonce, ChainID, PartyIDs).
  - Outputs: `(SignResult, rawTxHex, error)`.
  - Side-effects:
    - Retrieve wallet information.
    - Construct an unsigned transaction and compute its hash using the EIP-155 signer.
    - Create and initiate a signing session for the transaction hash.
    - Wait for signature result and convert R, S, V from hex to big.Int.
    - Adjust V for EIP-155 and assemble a 65-byte signature with proper 32-byte left-padding for R and S before calling `tx.WithSignature(signer, signatureBytes)`.
    - RLP-encode the signed transaction to produce `rawTxHex`.
  - Common problems & caveats:
    - Invalid numeric inputs (value/gasPrice/nonce)
    - Invalid data hex
    - Missing local key share
    - Incorrect V handling or malformed signature bytes causing `WithSignature` to fail

- `(m *Manager) ReshareWallet(ctx context.Context, req *mpcTypes.ResharingRequest) (*mpcTypes.ResharingResult, error)`
  - Purpose: Start a resharing operation (change distribution of shares or parties).
  - Inputs: `ResharingRequest` with old/new thresholds and party lists.
  - Outputs: `ResharingResult` (new parties/threshold) or error.
  - Side-effects: validate the wallet's old threshold, call `resharingMgr.StartResharing`, and block for completion (timeout typically 10 minutes).

- `(m *Manager) RefreshKeyShares(ctx context.Context, walletID string) (*mpcTypes.ResharingResult, error)`
  - A convenience wrapper that performs resharing with the same party set and threshold to refresh shares.

- `(m *Manager) HasKeyShare(walletID string) (bool, error)`
  - Proxy to `keyShareRepo.HasKeyShare(walletID, localNodeID)`.

- `(m *Manager) GetKeyShareInfo(walletID string) (*mpcTypes.KeyShare, error)`
  - Proxy to `keyShareRepo.GetKeyShareMeta(walletID, localNodeID)`.

## Technical notes and edge cases

- Synchronous waiting: The Manager waits on `session.WaitForCompletion` (blocking) with fixed timeouts (e.g., 5 minutes for keygen/signing, 10 minutes for resharing). This can make API handlers block for a long time; consider making the API asynchronous (return a session ID and use notifications or polling for completion).

- Optional coordinator: When `coordinator != nil`, the Manager calls `coordinator.Initiate*` and then retrieves the session from the manager. If the coordinator does not prepare the session immediately, the Manager may see "session not found after initiation". Ensure the coordinator prepares/creates the session locally before returning, or add retries/backoff on session retrieval.

- SignTransaction signature handling: current code has two important points to watch:
  - `tx.WithSignature` expects a fixed-length signature where R and S are each 32 bytes. When constructing the signature make sure to left-pad R and S to 32 bytes.
  - V must be the final EIP-155 adjusted value. Build the 65-byte signature as: 32-byte R | 32-byte S | 1-byte V (adjusted), then call `WithSignature`.

- Error handling: The Manager sometimes returns generic formatted errors. Introduce typed errors or error-wrapping for better programmatic handling.

- Storage consistency: The Manager assumes `walletRepo` and `keyShareRepo` operations succeed. If persisting the wallet fails after a keyshare was stored, the system may become inconsistent (keyshare exists without wallet metadata). Consider transactional semantics or compensating cleanup when possible.

- Security: Manager methods that start sessions do not authenticate callers on their own; ensure upstream callers are authorized.

## Improvement suggestions
- Asynchronous API: Instead of blocking on `WaitForCompletion`, return immediately with a session ID and provide a notification mechanism (webhook, pubsub, or polling endpoint) for completion.
- Improve SignTransaction signature assembly: pad R and S to 32 bytes, compute V correctly for EIP-155, and add unit tests with known vectors.
- Add retries and exponential backoff when coordinator broadcast or session retrieval fails.
- Add metrics and tracing (histograms for completion time, counters for timeouts and errors).
- Add unit/integration tests for both coordinator and single-node modes (use fake managers to rapidly simulate TSS completion).
- Consider idempotency for CreateWallet/InitiateKeygen (accept a client-provided wallet or session ID to avoid duplicate starts).

## Quick cheatsheet
- Create wallet: `CreateWallet(name, threshold, totalParts, partyIDs)` -> blocks up to ~5m -> returns `WalletInfo`
- Sign raw bytes: `SignMessage(walletID, message, signerIDs)` -> blocks up to ~5m -> returns `SignResult` (R,S,V hex)
- Sign transaction: `SignTransaction(txRequest)` -> builds transaction, performs signing, returns `SignResult` and `rawTxHex`
- Reshare: `ReshareWallet(resharingRequest)` -> blocks up to ~10m -> returns `ResharingResult`
- Storage access: `walletRepo` (wallet metadata), `keyShareRepo` (local key share presence / metadata), `sessionRepo` (session states)

---

