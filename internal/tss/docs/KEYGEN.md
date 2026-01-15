# Document: keygen.go

This document explains the structure, flows, and channels used in `internal/tss/keygen.go` (Key generation session manager). The content is an English translation of the original Vietnamese document and focuses on how the manager and sessions work, the channels used, producers/consumers, and implementation caveats.

## Table of Contents
- Overview
- Main structs
- Lifecycle (flows)
- Channel list and descriptions
- Message send/receive handling
- Synchronization, errors and edge cases
- Improvement suggestions
- Important functions

## Overview

`keygen.go` manages TSS (threshold ECDSA) key generation sessions through two primary entities:
- `KeygenManager`: manages multiple sessions, owns repositories, initializes sessions and provides APIs (Prepare/Start/Join/List/etc.).
- `KeygenSession`: represents a single key generation session containing party information, TSS parameters, internal channels, P2P message handling and the session lifecycle.

The file integrates the `github.com/bnb-chain/tss-lib` library (tss, keygen) and the project's internal P2P layer (`p2p.MessageManager` / `SessionMessageHandler`).

## Main structs

- KeygenSession
  - Session metadata: ID, WalletID, WalletName, Threshold, TotalParts, NodeIDs, LocalNodeID
  - TSS fields: `partyIDs`, `ourPartyID`, `params`, `party` (tss.Party)
  - Channels: `outChan`, `endChan`, `errChan`, `startChan`
  - Message handler / manager: `msgHandler`, `msgManager`
  - Context/timeout, state fields (`status`, `result`, `error`) and a mutex `mu` protecting state
  - Repositories: `keyShareRepo`, `sessionRepo`, `walletRepo`
  - Logger `log`

- KeygenManager
  - `msgManager`, repositories and the local node ID
  - `sessions` map with mutex `sessionMu`
  - Default timeout and `log`

## Lifecycle (flows)

1. Call `PrepareKeygen` on `KeygenManager`:
   - Validate input parameters and create a session ID (if not provided).
   - Construct a `KeygenSession` and TSS parameters.
   - Create `msgHandler := km.msgManager.CreateSession(sessionID, "keygen")` to receive/send P2P messages for the session.
   - Persist a `SessionState` via `sessionRepo`.
   - Register the session in `km.sessions` and run `go session.run()` (this starts the session's event loop but does not begin the TSS protocol yet).

2. Nodes call `Start()` on `KeygenSession` when all parties are ready; `Start()` signals by writing into `startChan`.

3. In `run()`:
   - Create a context with timeout (based on session ctx and s.timeout).
   - Wait for one of: `startChan`, `ctx.Done()` (timeout), or `s.msgHandler.Done` (session closed) before starting.
   - When start signal is received: set `status = "running"`; create the TSS `party` with `keygen.NewLocalParty(s.params, s.outChan, s.endChan)`; call `party.Start()` in a goroutine and enter a select loop that handles:
     - `outChan`: TSS emits messages -> `sendMessage` serializes and forwards via `msgManager`.
     - `s.msgHandler.MsgChan`: incoming P2P messages -> `handleMessage` to deserialize and call `party.Update(...)`.
     - `s.endChan`: TSS completed successfully -> `handleSuccess` to persist keyshare and wallet info.
     - `s.errChan`: internal errors -> `handleError`.
     - `ctx.Done()` or `s.msgHandler.Done`: timeout or session closed -> treat as error and call `handleError`.

## Channel list and roles

Below are channels declared in `KeygenSession` and channels provided by `msgHandler`.

- `outChan chan tss.Message` — buffer: 100
  - Producers: local TSS party (tss-lib) when it wants to send a protocol message to peers.
  - Consumers: the `s.run()` goroutine (case `case msg := <-s.outChan`) which calls `sendMessage` to forward onto the P2P layer.
  - Purpose: TSS library's outbound stream; buffered to avoid blocking the TSS library when many messages are emitted quickly.

- `endChan chan *keygen.LocalPartySaveData` — buffer: 1
  - Producers: local TSS party when the keygen protocol completes and returns `LocalPartySaveData`.
  - Consumers: the `s.run()` goroutine (case `case result := <-s.endChan`).
  - Purpose: deliver the final result (key share data) after protocol completion.

- `errChan chan error` — buffer: 1
  - Producers: the goroutine that runs `party.Start()` (if Start returns error) or other internal parts pushing unexpected errors.
  - Consumers: the `s.run()` goroutine (case `case err := <-s.errChan`).
  - Purpose: communicate unexpected library or session errors to the session control loop for centralized handling.

- `startChan chan struct{}` — buffer: 1
  - Producers: any caller that invokes `s.Start()` (KeygenManager or API handlers).
  - Consumers: `s.run()` waiting to begin the protocol.
  - Purpose: one-shot signal to start the TSS protocol; buffer size 1 ensures `Start()` doesn't block if `run()` hasn't yet selected.

- `s.msgHandler.MsgChan` (from `p2p.SessionMessageHandler`) — size determined by p2p implementation
  - Producers: P2P layer when network messages for this session arrive.
  - Consumers: `s.run()` (case `case p2pMsg := <-s.msgHandler.MsgChan`).
  - Purpose: receive P2P messages (`types.P2PMessage`) for the session. Messages contain a JSON wrapper -> unwrap -> produce tss.Message -> feed into `party.Update`.

- `s.msgHandler.Done` (from `p2p.SessionMessageHandler`) — channel struct{}
  - Producers: p2p layer when the session is closed (e.g. node offline or connection errors).
  - Consumers: `s.run()` to detect session closure and perform cleanup or error reporting.
  - Purpose: indicate that the P2P session has been closed and the TSS session should stop.

Notes about buffer sizes:
- `outChan` uses a buffer of 100 to reduce blocking probability for the TSS library when many messages are emitted rapidly.
- `endChan` and `errChan` use buffer 1 to avoid deadlock if the producer completes before the main loop is ready to receive.
- `startChan` uses buffer 1 so `Start()` is non-blocking when called before `run()` selects.

## Message handling (send / receive)

- Sending (`sendMessage`):
  1. `SerializeMessage(msg)` -> create a `MessageWrapper` (defined in the helpers section).
  2. JSON marshal the wrapper.
  3. If `msg.IsBroadcast()` then call `msgManager.BroadcastToParties(sessionID, NodeIDs, data, 0)`.
  4. If the message is point-to-point, get `dest := msg.GetTo()` and call `msgManager.SendToParty(sessionID, dest[0].Id, data, 0)`.

- Receiving (`handleMessage`):
  1. JSON unmarshal into `MessageWrapper`.
  2. `DeserializeMessage(&wrapper, s.partyIDs)` to obtain a `tss.Message`/`tss.ParsedMessage`.
  3. Call `s.party.Update(tssMsg)` to feed the message into the TSS state machine.
  4. Note: `tss.Update` may return an error with nil `Cause()` (for duplicate messages); current code treats these as non-fatal and only reports errors when `Cause() != nil`.

## Synchronization, state and errors

- `s.mu sync.RWMutex` protects state fields (`status`, `result`, `error`).
- `km.sessionMu sync.RWMutex` protects the `km.sessions` map.
- Session state is persisted during `PrepareKeygen` and updated on completion/failure (`sessionRepo.UpdateSessionStatus`, `UpdateSessionError`).
- Timeout and context: `run()` creates `ctx, cancel := context.WithTimeout(s.ctx, s.timeout)` to stop the session if it exceeds the allowed time.
- TSS error handling:
  - `party.Start()` runs in a goroutine; if `Start()` returns an error the code pushes `s.errChan <- err.Cause()` (current code checks `if err := s.party.Start(); err != nil { s.errChan <- err.Cause() }`).
  - `handleError` sets `status = "failed"` and updates the session repository with the error.

## Edge cases & safety notes

- `Start()` may be called multiple times; it uses a non-blocking select to avoid double-send into `startChan`.
- When cleaning up a session (`CleanupSession`) the code calls `km.msgManager.CloseSession(sessionID)` and closes `session.outChan` then removes the session from `km.sessions`.
  - Risk: closing `outChan` while the party might still write to it can cause a panic. Ensure the party has stopped before closing `outChan`.
  - A coordinated shutdown sequence is recommended: cancel the session context, wait for party to exit, then close channels.
- Handling `tss.Update` errors: the library may return errors without a `Cause()` for duplicate messages — current code logs these at debug level and does not treat them as fatal.

## Improvement suggestions (optional)

- Instead of closing `outChan` directly in `CleanupSession`, call a shutdown method on the party (if available) or cancel the session context first, wait for the party to finish, and then close channels.
- Add unit tests simulating the lifecycle: Prepare -> Start -> receive a result from a fake tss party; verify saving keyshare, wallet creation and session status updates.
- Avoid casting `keygen.NewLocalParty(...).(*keygen.LocalParty)` directly (which might panic if the library changes); keep the typed interface `tss.Party` and call `Start/Update/Stop` on that interface.
- Increase logging for timeouts and network errors for better debugging and observability.

## Important functions

This section lists the primary functions/methods in `internal/tss/keygen.go`, describing purpose, inputs, outputs, side-effects and common errors.

- `NewKeygenManager(msgManager *p2p.MessageManager, keyShareRepo *storage.KeyShareRepository, sessionRepo *storage.SessionRepository, walletRepo *storage.WalletRepository, localNodeID string, timeout time.Duration) *KeygenManager`
  - Purpose: Initialize and configure a new `KeygenManager`.
  - Inputs: repositories and a `msgManager` for P2P, local node id, default timeout for sessions.
  - Outputs: pointer to the initialized `KeygenManager`.
  - Side-effects: none beyond creating the struct and logger. Passing nil dependencies will cause runtime errors when methods are used.

- `(km *KeygenManager) StartKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error)`
  - Purpose: Convenience method that calls `PrepareKeygen` and then immediately `Start` — preparing the session and sending the start signal.
  - Inputs: `ctx` (for cancellation/timeouts) and `KeygenRequest` (contains party IDs, threshold, wallet info).
  - Outputs: the prepared session or an error.
  - Side-effects: creates session, persists state, opens P2P handler, starts `session.run()` goroutine and sends the start signal.
  - Errors: errors from `PrepareKeygen` (invalid params, local node not in party, repo failures, etc.).

- `(km *KeygenManager) PrepareKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error)`
  - Purpose: Create/register a `KeygenSession` but do not run the TSS protocol yet (starts the message/event loop and waits for `Start`).
  - Inputs: `ctx` and `KeygenRequest` (may include `SessionID` to join an existing session).
  - Outputs: `*KeygenSession` or error.
  - Side-effects:
    - Validate and create `sessionID` if needed.
    - Create session with `outChan`, `endChan`, `errChan`, `startChan`.
    - Create `partyIDs`, `ourPartyID`, `params` for TSS.
    - Create P2P `msgHandler` and persist `SessionState` via `sessionRepo`.
    - Register the session in `km.sessions` and start `go session.run()`.
  - Errors: invalid inputs (threshold < 2, total < threshold, mismatched party count), local node not in party list, parameter generation failures, repository persistence errors.

- `(km *KeygenManager) JoinKeygen(ctx context.Context, sessionID string, req *types.KeygenRequest) (*KeygenSession, error)`
  - Purpose: Join an existing session by `sessionID` (compatibility API).
  - Inputs: `ctx`, `sessionID`, `req` (contains wallet & party info).
  - Outputs: session or error (delegates to `PrepareKeygen`).
  - Side-effects: same as `PrepareKeygen`.

- `(km *KeygenManager) GetSession(sessionID string) (*KeygenSession, bool)`
  - Purpose: Retrieve an in-memory session registered within the manager (does not query the repo).
  - Inputs: `sessionID`.
  - Outputs: `(session, true)` if found, `(nil, false)` otherwise.
  - Side-effects: none.

- `(km *KeygenManager) GetSessionState(sessionID string) (*types.SessionState, error)`
  - Purpose: Retrieve the stored session state from `sessionRepo`.
  - Inputs: `sessionID`.
  - Outputs: `SessionState` or error.
  - Side-effects: queries storage; error if `sessionRepo` is nil.

- `(km *KeygenManager) ListSessions() ([]*types.SessionState, error)`
  - Purpose: List active sessions (pending/running) from `sessionRepo`.
  - Inputs: none.
  - Outputs: list of `SessionState` or error if repo is nil.

- `(km *KeygenManager) CleanupSession(sessionID string)`
  - Purpose: Close an in-memory session and release resources.
  - Inputs: `sessionID`.
  - Outputs: none.
  - Side-effects:
    - Call `km.msgManager.CloseSession(sessionID)` to close the P2P handler.
    - Close `session.outChan` and remove the session from `km.sessions`.
  - Caution: closing `outChan` while `party` might still be writing to it can cause a panic; prefer coordinated shutdown (cancel context, wait for party to exit, then close channels).

- `(s *KeygenSession) Start()`
  - Purpose: Send a one-shot signal for `run()` to start the TSS protocol.
  - Inputs: none.
  - Outputs: none.
  - Side-effects: sends `struct{}{}` into `s.startChan` (non-blocking); if already sent, it will not block.

- `(s *KeygenSession) run()`
  - Purpose: Main control loop for the session — wait for start, create TSS party, send/receive messages, handle success or error.
  - Inputs: uses `s.ctx`, `s.timeout`, `s.msgHandler` and internal channels.
  - Outputs: none; updates session state (`s.status`, `s.result`, `s.error`) and persists to repository.
  - Side-effects:
    - Create a `ctx` with timeout, wait on `startChan`/timeout/`msgHandler.Done` before starting.
    - Call `keygen.NewLocalParty` to create `party` and run `party.Start()` in a goroutine.
    - Handle messages from `outChan` (`sendMessage`), `msgHandler.MsgChan` (`handleMessage`), `endChan` (`handleSuccess`) and `errChan` (`handleError`).
  - Errors: timeout, session closed, TSS errors delivered via `errChan`.

- `(s *KeygenSession) sendMessage(msg tss.Message) error`
  - Purpose: Serialize a `tss.Message` and send via `s.msgManager` (broadcast or point-to-point).
  - Inputs: `tss.Message`.
  - Outputs: error if marshal/serialize or P2P send fails.
  - Side-effects: calls `SerializeMessage`, `json.Marshal`, and `s.msgManager.BroadcastToParties` or `s.msgManager.SendToParty`.

- `(s *KeygenSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Purpose: Deserialize network data into a `tss.Message` and call `s.party.Update`.
  - Inputs: `*types.P2PMessage` that contains Data (JSON wrapper).
  - Outputs: error if unmarshal/deserialization fails or if `party.Update` returns an error with cause.
  - Side-effects: may log; `party.Update` changes the party's internal state.
  - Note: `tss.Update` may return errors with nil `Cause()` for duplicate messages; current code treats those as non-fatal (logs at debug level).

- `(s *KeygenSession) handleSuccess(result *keygen.LocalPartySaveData)`
  - Purpose: Handle successful completion — recover public key, persist key share, create and save wallet info, and update session state.
  - Inputs: `*keygen.LocalPartySaveData` (result from tss-lib).
  - Outputs: none.
  - Side-effects:
    - Call `RecoverPublicKey` to obtain the public key and address.
    - Call `s.keyShareRepo.SaveKeyShare` to persist the local share.
    - Create `types.WalletInfo` and call `s.walletRepo.SaveWallet` if `walletRepo` != nil.
    - Call `s.sessionRepo.UpdateSessionStatus` to mark as `completed`.
  - Errors: errors during public key recovery, keyshare save or wallet save will be logged; the function does not return errors to the caller by default.

- `(s *KeygenSession) handleError(err error)`
  - Purpose: Record and persist an error when the session fails.
  - Inputs: `error`.
  - Outputs: none.
  - Side-effects:
    - Set `s.status = "failed"` and `s.error = err`.
    - Log the error and call `s.sessionRepo.UpdateSessionError` to persist the error.

- `(s *KeygenSession) GetStatus() string`
  - Purpose: Return the current status (`pending`/`running`/`completed`/`failed`).
  - Inputs: none.
  - Outputs: status string (reads protected by mutex).

- `(s *KeygenSession) GetResult() (*keygen.LocalPartySaveData, error)`
  - Purpose: Return the saved result if the session completed successfully.
  - Inputs: none.
  - Outputs: `*keygen.LocalPartySaveData` or an error if it hasn't completed or has failed.
  - Side-effects: read protected by mutex.

- `(s *KeygenSession) WaitForCompletion(timeout time.Duration) (*keygen.LocalPartySaveData, error)`
  - Purpose: Simple polling to wait for session completion within a given timeout.
  - Inputs: timeout to wait.
  - Outputs: the result or an error (timeout or session error).
  - Side-effects: none; uses a 100ms ticker to poll the session state.

## Helper functions (from `internal/tss/party.go`)

The following helper functions are important utilities used by `keygen.go`. They live in `internal/tss/party.go` and assist in creating party IDs, TSS parameters, public key handling, and message serialization.

- `GeneratePartyID(nodeID string, index int) *tss.PartyID`
  - Purpose: Create a `tss.PartyID` for a node based on `nodeID`.
  - Inputs: `nodeID` and an `index` (index is reserved and not currently used but kept for future use).
  - Outputs: `*tss.PartyID`.
  - Side-effects: generates a key by Keccak256(nodeID) then calls `tss.NewPartyID`.
  - Note: `PartyID.Id` equals the original `nodeID`, so comparing `PartyID.Id` against nodeID is valid.

- `CreatePartyIDs(nodeIDs []string) tss.SortedPartyIDs`
  - Purpose: Convert an array of nodeIDs into `tss.SortedPartyIDs` (sorted PartyID slice) required by tss-lib.
  - Inputs: list of `nodeIDs`.
  - Outputs: `tss.SortedPartyIDs` (sorted according to PartyID internal key).
  - Side-effects: calls `GeneratePartyID` for each node and `tss.SortPartyIDs`.

- `GetPartyIndex(sortedPartyIDs tss.SortedPartyIDs, nodeID string) int`
  - Purpose: Find the index of the party with `Id == nodeID` in the sorted list.
  - Inputs: the sorted list and `nodeID`.
  - Outputs: index (>=0) if found, or `-1` if not found.

- `CreateKeygenParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold, total int) *tss.Parameters`
  - Purpose: Build `tss.Parameters` for key generation.
  - Inputs:
    - `partyIDs`: the sorted party list,
    - `partyID`: the local node's PartyID,
    - `threshold`: user-facing threshold (e.g. threshold=2 means tssThreshold = 1),
    - `total`: total number of parties.
  - Outputs: `*tss.Parameters` or `nil` if `ourPartyID` is not found.
  - Side-effects: calls `tss.NewPeerContext` and `tss.NewParameters` with `tssThreshold = threshold - 1` (tss-lib expects t = threshold-1).
  - Note: returns `nil` if the local party ID is not contained in `partyIDs`.

- `CreateSigningParams(...)`
  - Purpose: Similar to `CreateKeygenParams` but for signing flows; it converts the user threshold to tss-lib threshold by subtracting 1.

- `PublicKeyToAddress(pubKey *ecdsa.PublicKey) string` and `PublicKeyToHex(pubKey *ecdsa.PublicKey) string`
  - Purpose: Convert an ECDSA public key to an Ethereum-style address (hex prefixed) and to hex string respectively.
  - Inputs: ECDSA public key.
  - Outputs: address or hex string.

- `GetPublicKeyFromLocalData(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, error)`
  - Purpose: Extract an ECDSA public key from `LocalPartySaveData` (result of keygen).
  - Inputs: `LocalPartySaveData`.
  - Outputs: `*ecdsa.PublicKey` or an error.
  - Side-effects: constructs an `ecdsa.PublicKey` from the stored X/Y elliptic curve coordinates.

- `RecoverPublicKey(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, string, error)`
  - Purpose: Wrapper over `GetPublicKeyFromLocalData` that also returns the Ethereum address using `PublicKeyToAddress`.
  - Inputs: `LocalPartySaveData`.
  - Outputs: `(pubKey, address, error)`.

- `MessageWrapper` struct
  - Fields:
    - `From string` — sender nodeID
    - `To string` — recipient nodeID (empty if broadcast)
    - `IsBroadcast bool` — true for broadcast messages
    - `Data []byte` — wire bytes of the TSS message (`tss.WireBytes()`)
    - `Round int` — optional metadata field
  - Purpose: message format for sending over the P2P layer (JSON marshaling).

- `SerializeMessage(msg tss.Message) (*MessageWrapper, error)`
  - Purpose: Get wire bytes from `tss.Message` (msg.WireBytes()) and create a `MessageWrapper`.
  - Inputs: `tss.Message`.
  - Outputs: `*MessageWrapper` or error if `WireBytes()` fails.
  - Side-effects: fills `From` using `msg.GetFrom().Id` and `To` for point-to-point messages.

- `DeserializeMessage(wrapper *MessageWrapper, partyIDs tss.SortedPartyIDs) (tss.ParsedMessage, error)`
  - Purpose: Use `wrapper.Data` and `wrapper.From` to find the corresponding `fromPartyID` in `partyIDs` and parse the wire message using `tss.ParseWireMessage`.
  - Inputs: `MessageWrapper`, `partyIDs`.
  - Outputs: `tss.ParsedMessage` or an error if the sender is not found or parsing fails.

- `SignatureData` + `GetSignature`
  - Purpose: Convert `common.SignatureData` from tss-lib into a `SignatureData` struct with R, S, V fields.

Notes on helpers:
- Most helpers are thin mappings between domain concepts (nodeID) and TSS constructs (PartyID, Parameters, wire bytes).
- Important: user-facing threshold -> tss-lib threshold conversion is `threshold - 1`. This is a common source of confusion and should be documented clearly in APIs.
