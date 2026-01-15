# Document: resharing.go

This document describes the structure, flows, and key functions in `internal/tss/resharing.go` (Resharing session manager). It is an English translation of the original Vietnamese document and follows the same format as `KEYGEN.md`: overview, main structs, lifecycle flows, channel summary, message handling, detailed function descriptions, synchronization and error handling, edge cases, and improvement suggestions.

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

`resharing.go` manages resharing sessions that re-distribute key shares from a set of old parties to a set of new parties using the `github.com/bnb-chain/tss-lib` resharing primitives. The file provides:
- `ResharingManager` to create/register/coordinate resharing sessions.
- `ResharingSession` for each session: holds TSS parameters, old/new party IDs, internal channels, P2P message handling, storage access and the session lifecycle.

Resharing supports nodes that are old members (holding an old key share) and nodes that are new members (receiving a new share). The session will call `resharing.NewLocalParty` with appropriate local save data depending on the node's role.

## Main structs

- ResharingSession
  - ID, WalletID
  - OldThreshold, OldPartyIDs
  - NewThreshold, NewPartyIDs
  - LocalNodeID, IsOldMember, IsNewMember
  - oldPartyIDs/newPartyIDs (tss.SortedPartyIDs), ourOldPartyID/ourNewPartyID
  - params (*tss.ReSharingParameters), party (tss.Party), oldKeyData
  - Channels: outChan (chan tss.Message), endChan (chan *keygen.LocalPartySaveData), errChan (chan error)
  - msgHandler (*p2p.SessionMessageHandler), msgManager (*p2p.MessageManager)
  - state: status/result/error + mu sync.RWMutex
  - repositories: keyShareRepo, sessionRepo, walletRepo
  - log *logrus.Entry

- ResharingManager
  - msgManager and repositories, localNodeID
  - sessions map and sessionMu
  - default timeout and logger

## Lifecycle (flow)

1. Call `StartResharing(ctx, req)` or `JoinResharing(ctx, sessionID, req)` on `ResharingManager`.
   - Validate the request (threshold >= 2, number of parties >= threshold).
   - Determine node role flags (IsOldMember / IsNewMember).
   - If an old member: read the old key share from `keyShareRepo`.
   - Create a session ID and construct a `ResharingSession` (initialize outChan/endChan/errChan, params, msgHandler).
   - Persist a `SessionState` via `sessionRepo`.
   - Register the session in the manager and run `go session.run(ctx, timeout)`.

2. Inside `ResharingSession.run(ctx, timeout)`:
   - Set `status = "running"`.
   - Create the `party` with `resharing.NewLocalParty`:
     - If an old member: pass `*s.oldKeyData`.
     - If a new member: pass an empty `keygen.LocalPartySaveData{}`.
   - Call `party.Start()` in a goroutine and capture errors via `errChan`.
   - Create a context with timeout and enter a select loop handling:
     - `outChan`: when TSS emits messages -> `sendMessage` serializes them and sends via P2P.
     - `msgHandler.MsgChan`: inbound P2P messages -> `handleMessage` -> Deserialize and call `party.Update`.
     - `endChan`: when complete -> `handleSuccess`.
     - `errChan`: errors from the party -> `handleError`.
     - `msgHandler.Done` or `ctx.Done()`: session closed or timeout -> `handleError`/timeout handling.

3. On success: `handleSuccess` persists the new share (for new members), updates wallet info if necessary, and marks the session as completed.

## Channel list and roles

- `outChan chan tss.Message` — buffer: 100
  - Producers: local TSS party (resharing).
  - Consumers: `run()` -> `sendMessage` to forward to the P2P layer.
  - Purpose: TSS library outbound channel.

- `endChan chan *keygen.LocalPartySaveData` — buffer: 1
  - Producers: local TSS party when resharing completes.
  - Consumers: `run()` -> `handleSuccess`.
  - Purpose: receive resharing result (local save data).

- `errChan chan error` — buffer: 1
  - Producers: the goroutine running `party.Start()` or other internal components on error.
  - Consumers: `run()` -> `handleError`.

- `s.msgHandler.MsgChan` (P2P inbound)
  - Producers: P2P layer when receiving messages for this session.
  - Consumers: `run()` -> `handleMessage`.

- `s.msgHandler.Done`
  - Producers: P2P layer when the session is closed.
  - Consumers: `run()` to stop the session.

Notes about buffer sizes: `outChan` uses buffer 100 to reduce blocking on the TSS library; `endChan` and `errChan` use buffer 1 to avoid deadlock when the producer completes before the main loop is ready to receive.

## Message handling (send / receive)

- Sending (`sendMessage`):
  - Serialize the message using `SerializeMessage` -> JSON marshal -> send via `msgManager`.
  - For resharing the destination list `allParties` is the union of OldPartyIDs and NewPartyIDs (duplicates removed) because resharing messages may need to be delivered to both sets.
  - If point-to-point, use `SendToParty` to send to the specific destination.

- Receiving (`handleMessage`):
  - JSON unmarshal into `MessageWrapper`.
  - Build `allPartyIDs` by merging `oldPartyIDs` and `newPartyIDs` (avoid duplicates) and call `DeserializeMessage(&wrapper, allPartyIDs)`.
  - Call `s.party.Update(parsedMsg)`.
  - Note: `tss.Update` can return errors with a nil Cause (duplicate messages) — these are logged at debug level and are not considered fatal.

## Important function descriptions

Below are descriptions of the important functions, their inputs/outputs/side-effects, and common error conditions.

- `NewResharingManager(msgManager, keyShareRepo, sessionRepo, walletRepo, localNodeID, timeout) *ResharingManager`
  - Purpose: initialize the manager. It does not return an error; nil repositories will cause runtime errors later.

- `(rm *ResharingManager) StartResharing(ctx context.Context, req *ResharingRequest) (*ResharingSession, error)`
  - Purpose: create and start a new resharing session.
  - Inputs: context and `ResharingRequest` (old/new thresholds, old/new party lists, wallet id).
  - Outputs: the session or error.
  - Side-effects: validate request, read old key data from repo if needed, persist `SessionState`, and start the `session.run` goroutine.
  - Errors: insufficient privileges (local node not in old or new lists), `keyShareRepo.GetKeyShare` error, `sessionRepo.SaveSession` error, params creation failure.

- `(rm *ResharingManager) JoinResharing(ctx context.Context, sessionID string, req *ResharingRequest)`
  - Purpose: join an existing session by `sessionID`; if the session is already registered, return the existing session.
  - Side-effects: similar to `StartResharing`; be mindful of `sessionMu` when registering the session.

- `(rm *ResharingManager) validateResharingRequest(req)`
  - Purpose: validate thresholds and party counts.
  - Errors: invalid conditions (threshold < 2, number of parties < threshold).

- `(rm *ResharingManager) createResharingParams(session *ResharingSession) *tss.ReSharingParameters`
  - Purpose: create `tss.ReSharingParameters` for the resharing run. Convert user-facing threshold -> `tssThreshold = threshold - 1`.
  - Side-effects: use `tss.NewPeerContext` for old/new party lists and select `ourPartyID` depending on the node role (old or new).

- `(rm *ResharingManager) GetSession(sessionID) (*ResharingSession, bool)`
  - Purpose: retrieve an in-memory session registered with the manager.

- `(rm *ResharingManager) CleanupSession(sessionID)`
  - Purpose: close the P2P handler and remove the session. Currently the implementation closes `session.outChan` directly — this can be risky if the party still writes to the channel.

- `(s *ResharingSession) run(ctx context.Context, timeout time.Duration)`
  - Purpose: main control loop for the session.
  - Side-effects: create the party via `resharing.NewLocalParty`, start the party, handle `outChan`/`msgHandler`/`endChan`/`errChan`/`Done` events, update session status and result.
  - Note: if `s.IsOldMember` pass `*s.oldKeyData` into `NewLocalParty`; otherwise pass an empty `keygen.LocalPartySaveData{}`.

- `(s *ResharingSession) sendMessage(msg tss.Message) error`
  - Purpose: serialize and send messages. Compute `allParties` as the union of old+new party lists and broadcast to `allParties` when `msg.IsBroadcast()`.

- `(s *ResharingSession) handleMessage(p2pMsg *types.P2PMessage) error`
  - Purpose: unmarshal the wrapper, build `allPartyIDs` (union of tss.SortedPartyIDs), call `DeserializeMessage` and then `s.party.Update`.
  - Errors: unmarshal failure, deserialization failure, or `party.Update` returning an error with a cause.

- `(s *ResharingSession) handleSuccess(result *keygen.LocalPartySaveData)`
  - Purpose: on successful completion, update the session state; if this node is a new member, save the new key share and update wallet metadata (threshold, totalParts, partyIDs).
  - Side-effects: `s.keyShareRepo.SaveKeyShare`, `s.walletRepo.SaveWallet`, `s.sessionRepo.UpdateSessionStatus`.
  - Note: old members may have their old shares invalidated out-of-band. Current code logs differences for old members.

- `(s *ResharingSession) handleError(err error)`
  - Purpose: mark the session as failed and persist the error.

- `(s *ResharingSession) GetStatus(), GetResult(), WaitForCompletion(timeout)`
  - Purpose: helper methods to read status/result similarly to other session types (WaitForCompletion polls with a short ticker).

- `contains(slice []string, item string) bool` — small helper to check membership in a slice.

## Synchronization, state and errors

- `s.mu` protects status/result/error; `rm.sessionMu` protects the manager's sessions map.
- Sessions persist initial state on creation and update state on completion or failure via `sessionRepo`.
- Timeout: `run` creates its own `ctx` with timeout and will fail if the session exceeds the allowed time.

## Edge cases & safety notes

- Closing channels: `CleanupSession` currently closes `outChan` directly; if the party still writes to it this may panic. Prefer canceling the session context / stopping the party first, then closing channels.
- Duplicate party IDs: `sendMessage` and `handleMessage` merge old/new lists to avoid duplicate sends, but duplicate detection must be robust (current code uses `contains` checks when building string lists and compares `PartyID.Id` when building `tss.SortedPartyIDs`).
- Member roles: a node may be both an old and a new member — code uses `IsOldMember` and `IsNewMember` flags; ensure both `ourOldPartyID` and `ourNewPartyID` are set correctly in that case.
- Persist/invalidate old share: when resharing completes, old shares may need to be invalidated; current behavior saves the new share for new members and logs for old members.
- Casting: `resharing.NewLocalParty(...).(*resharing.LocalParty)` may panic if the library changes return types; prefer using the `tss.Party` interface or safe type assertions.

## Improvement suggestions

- Add a `Stop()`/`Shutdown()` method to `ResharingSession` to cancel the session context, wait for the party to stop, and then close channels.
- When resharing completes, explicitly invalidate or remove old shares (for example delete or mark revoked) to avoid accidental reuse.
- Add unit tests for scenarios: only old members, only new members, overlap (node in both), timeout path, and message duplicate handling.
- Validate and log clearly when a node is both old and new (ensure `ourOldPartyID` and `ourNewPartyID` are correct).
- Replace concrete type casts with the `tss.Party` interface or perform safe assertions with fallback and logging.

## Quick cheatsheet

- Key channels:
  - outChan (chan tss.Message, buf=100): TSS -> network
  - endChan (chan *keygen.LocalPartySaveData, buf=1): TSS result -> session
  - errChan (chan error, buf=1): library -> session
  - s.msgHandler.MsgChan: network inbound -> session
  - s.msgHandler.Done: session closed signal
- Call flow: StartResharing/JoinResharing -> run() -> create party -> party.Start() -> outChan/msgHandler/endChan handling -> handleSuccess/handleError.

---
