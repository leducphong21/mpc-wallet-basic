# Document: signing.go

This document describes the structure, flows, and important functions in `internal/tss/signing.go` (Signing session manager). It is an English translation of the original Vietnamese document and follows the format used in `KEYGEN.md`: overview, main structs, lifecycle flows, channel summary, message handling, detailed function descriptions, synchronization and error handling, edge cases, improvement suggestions, and a quick cheatsheet.

## Table of Contents
- Overview
- Main structs
- Lifecycle (flow)
- Channel list and roles
- Message handling (send/receive)
- Important function descriptions (inputs/outputs/side-effects)
- Synchronization, state and errors
- Edge cases & safety notes
- Improvement suggestions
- Quick cheatsheet

## Overview

`signing.go` manages distributed signing sessions (threshold ECDSA signing) using the `github.com/bnb-chain/tss-lib` library. The file provides:
- `SigningManager`: APIs to create, prepare, join, list and cleanup signing sessions;
- `SigningSession`: per-session state, internal channels, and the main event loop that bridges the TSS library and the P2P layer.

The goal is to isolate TSS protocol handling (create party, emit messages, receive messages) from P2P and storage concerns, and to persist session state for monitoring.

## Main structs

- SigningSession
  - ID, RequestID, WalletID, Message (*big.Int), MessageHex
  - SignerIDs, LocalNodeID, Threshold
  - TSS fields: `partyIDs` (tss.SortedPartyIDs), `ourPartyID`, `params`, `party` (tss.Party), `keyData` (*keygen.LocalPartySaveData)
  - Channels: `outChan` (chan tss.Message), `endChan` (chan *common.SignatureData), `errChan` (chan error), `startChan` (chan struct{})
  - `msgHandler` (*p2p.SessionMessageHandler), `msgManager` (*p2p.MessageManager)
  - `ctx`, `timeout`
  - `status`, `result`, `error` protected by `mu`
  - `sessionRepo`, logger

- SigningManager
  - `msgManager`, `keyShareRepo`, `sessionRepo`, `walletRepo`, `localNodeID`
  - `sessions` map protected by `sessionMu`
  - default `timeout` and logger

## Lifecycle (flow)

1. `PrepareSigning(ctx, req)` is called via API or `StartSigning` (convenience wrapper):
   - Create `sessionID` (use `req.RequestID` if present).
   - Validate the wallet exists and determine the threshold.
   - Validate the local node is among signers.
   - Retrieve local key share from `keyShareRepo` (required to participate in signing).
   - Decode message hex into `*big.Int`.
   - Construct `SigningSession` with channels, `params` (via `CreateSigningParams`) and a P2P `msgHandler` from `msgManager`.
   - Persist `SessionState` via `sessionRepo`.
   - Register the session in `sm.sessions` and start `go session.run()` (it will wait for `Start`).

2. When peers are ready and `SigningSession.Start()` is called:
   - `run()` creates the TSS signing party with `signing.NewLocalParty(s.Message, s.params, *s.keyData, s.outChan, s.endChan)` and runs `party.Start()` in a goroutine.
   - The main select loop handles:
     - `outChan`: messages emitted by the TSS library -> `sendMessage` -> forwarded via `msgManager` (BroadcastToPartiesWithType / SendToPartyWithType).
     - `msgHandler.MsgChan`: incoming network messages -> `handleMessage` -> deserialize -> `party.Update(...)`.
     - `endChan`: signature result received -> `handleSuccess` to persist completed state.
     - `errChan`: errors from the party -> `handleError`.
     - `msgHandler.Done` or `ctx.Done()`: session closed or timeout -> `handleError`.

3. On completion: `handleSuccess` converts `common.SignatureData` into `SignatureData` (R,S,V), stores the result in `session.result` and updates the `sessionRepo` to mark completion.

## Channel list and roles

- `outChan chan tss.Message` — buffer: 100
  - Producer: `signing.LocalParty` (tss-lib) when it emits protocol messages.
  - Consumer: `SigningSession.run()` which serializes messages and sends them to the network.
  - Purpose: outbound stream from the TSS library.

- `endChan chan *common.SignatureData` — buffer: 1
  - Producer: `signing.LocalParty` when the protocol completes and returns a signature.
  - Consumer: `SigningSession.run()` to call `handleSuccess`.

- `errChan chan error` — buffer: 1
  - Producer: the goroutine running `party.Start()` if `Start()` returns an error (err.Cause()).
  - Consumer: `SigningSession.run()` to call `handleError`.

- `startChan chan struct{}` — buffer: 1
  - Producer: `SigningSession.Start()` (non-blocking)
  - Consumer: `SigningSession.run()` waiting to begin the protocol.

- `s.msgHandler.MsgChan` (P2P inbound)
  - Producer: P2P layer when a message for this session arrives.
  - Consumer: `run()` -> `handleMessage` to feed messages into the TSS state machine.

- `s.msgHandler.Done`
  - Producer: P2P layer when the session is closed.
  - Consumer: `run()` to stop the session cleanly.

Notes: buffer sizes are chosen to reduce deadlocks and avoid blocking the tss-lib directly.

## Message handling (send / receive)

- Sending (`sendMessage`):
  - Call `SerializeMessage(msg)` to obtain a `MessageWrapper`.
  - JSON marshal the wrapper.
  - If `msg.IsBroadcast()` -> call `msgManager.BroadcastToPartiesWithType(s.ID, s.SignerIDs, data, 0, p2p.MsgTypeSignRound)`.
  - If point-to-point -> call `msgManager.SendToPartyWithType(s.ID, destId, data, 0, p2p.MsgTypeSignRound)`.
  - Note: `WithType` uses `MsgTypeSignRound` to tag messages for the P2P layer.

- Receiving (`handleMessage`):
  - JSON unmarshal into `MessageWrapper`.
  - Call `DeserializeMessage(&wrapper, s.partyIDs)` to parse the wire message into a `tss.ParsedMessage`.
  - Call `s.party.Update(parsedMsg)` to feed the parsed message into the TSS state machine.
  - Note: `tss.Update` may return errors whose `Cause()` is nil for duplicate messages; the code logs these at debug level and does not treat them as fatal.

## Important function descriptions

- `NewSigningManager(msgManager *p2p.MessageManager, keyShareRepo *storage.KeyShareRepository, sessionRepo *storage.SessionRepository, walletRepo *storage.WalletRepository, localNodeID string, timeout time.Duration) *SigningManager`
  - Purpose: initialize a new `SigningManager`.
  - Inputs: repositories and a `msgManager`, local node ID, default timeout.
  - Outputs: pointer to `SigningManager`.
  - Side-effects: none beyond creating the struct; passing nil dependencies will cause runtime errors when used.

- `(sm *SigningManager) StartSigning(ctx context.Context, req *types.SignRequest) (*SigningSession, error)`
  - Purpose: convenience wrapper that calls `PrepareSigning` then `Start()`.
  - Side-effects: creates and starts the session.

- `(sm *SigningManager) PrepareSigning(ctx context.Context, req *types.SignRequest) (*SigningSession, error)`
  - Purpose: create/register a `SigningSession` but do not start the TSS protocol.
  - Inputs: `SignRequest` (WalletID, RequestID, PartyIDs, MessageHex).
  - Outputs: `*SigningSession` or error.
  - Side-effects:
    - Retrieve wallet from `walletRepo` to determine threshold.
    - Validate the signer list meets the threshold.
    - Retrieve local key share from `keyShareRepo` (required to sign).
    - Decode message hex to `*big.Int`.
    - Create `params` with `CreateSigningParams` (userThreshold -> tssThreshold = threshold - 1).
    - Create P2P session handler and persist `SessionState`.
    - Store session in memory and start `go session.run()`.
  - Common errors: wallet not found, insufficient signers, local node not in signer list, failed to load key share, invalid message hex, params creation failure, session save failure.

- `(sm *SigningManager) JoinSigning(ctx context.Context, sessionID string, req *types.SignRequest)`
  - Purpose: compatibility API to join an existing signing session; delegates to `PrepareSigning` using `sessionID` as RequestID.

- `(sm *SigningManager) GetSession(sessionID string) (*SigningSession, bool)`
  - Purpose: retrieve an in-memory active session.

- `(sm *SigningManager) CleanupSession(sessionID string)`
  - Purpose: close the P2P handler and remove the session from memory.
  - Note: current implementation closes `session.outChan` directly — this may race with `party` writing to the channel. Prefer coordinated shutdown.

- `(s *SigningSession) Start()`
  - Purpose: send a non-blocking signal into `startChan` so `run()` starts the TSS protocol.

- `(s *SigningSession) run()`
  - Purpose: main control loop — wait for start, create signing party via `signing.NewLocalParty`, run `party.Start()` in a goroutine, and handle events (`outChan`, `msgHandler.MsgChan`, `endChan`, `errChan`, `Done`).
  - Note: `signing.NewLocalParty` is called with `s.Message`, `s.params`, and `*s.keyData`. If `keyData` is nil or invalid, `Start()` will fail.

- `(s *SigningSession) sendMessage(msg tss.Message) error`
  - Purpose: serialize and send a TSS message via `msgManager` with type `p2p.MsgTypeSignRound`.

- `(s *SigningSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Purpose: unmarshal wrapper, deserialize to TSS message, call `party.Update`.
  - Returns: error if unmarshal/deserialize fails or if `Update` returns an error with cause.

- `(s *SigningSession) handleSuccess(result *common.SignatureData)`
  - Purpose: convert `common.SignatureData` to `SignatureData` (R,S,V) using `GetSignature` and update session state (`status = "completed"`, `result = sigData`), then persist status through `sessionRepo.UpdateSessionStatus`.

- `(s *SigningSession) handleError(err error)`
  - Purpose: mark the session as failed, store the error and persist via `sessionRepo.UpdateSessionError`.

- `(s *SigningSession) GetStatus()/GetResult()/WaitForCompletion(timeout)`
  - Purpose: helper methods to read session status/result; `WaitForCompletion` polls with a 100ms ticker until completion or timeout.

## Synchronization, state and errors

- `s.mu` (RWMutex) protects `status`, `result`, and `error` fields.
- `sm.sessionMu` protects the `sm.sessions` map.
- `sessionRepo` persists the `SessionState` on creation and updates status/error on completion/failure.
- `ctx` and `timeout` within `run()` ensure sessions stop on timeout.

## Edge cases & safety notes

- Closing channels: `CleanupSession` currently closes `session.outChan` directly; if the party still writes to it this may cause a panic. Prefer canceling the session context and waiting for the party to exit before closing channels.
- Concrete casts: `signing.NewLocalParty(...).(*signing.LocalParty)` casts concrete library types; if the `tss-lib` implementation changes, these casts may panic. Prefer using the `tss.Party` interface or safe assertions.
- Invalid message hex: `PrepareSigning` decodes message hex — invalid hex should return an error.
- Missing local key share: the node must have a local key share (`keyShareRepo.GetKeyShare`) to participate in signing; otherwise the request fails.
- Duplicate messages: `tss.Update` can return errors with nil `Cause()` for duplicate messages; the code currently logs these at debug level and does not consider them fatal.

## Improvement suggestions

- Add `Stop()` / `Shutdown()` to `SigningSession` to cancel the session context, wait for the party to terminate, and only then close channels.
- Avoid direct casts to concrete types from `tss-lib`; return/operate on the `tss.Party` interface to reduce breakage risk when the library changes.
- Add unit tests covering error paths: invalid hex, missing keyshare, timeout, duplicate messages, and a happy path using fake `p2p.MessageManager` and fake party implementations.
- Improve logging: add trace logs per round/step to make debugging the distributed protocol easier.

## Quick cheatsheet

- Key channels:
  - outChan (chan tss.Message, buf=100): TSS -> network
  - endChan (chan *common.SignatureData, buf=1): TSS result -> session
  - errChan (chan error, buf=1): TSS internal error -> session
  - startChan (chan struct{}, buf=1): external start signal -> session
  - s.msgHandler.MsgChan: network inbound -> session
  - s.msgHandler.Done: session closed signal
- Flow: PrepareSigning -> wait Start -> create signing.LocalParty -> party.Start() -> handle out/in/end/err -> handleSuccess/handleError

---
