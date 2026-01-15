# Document: coordinator.go

This document describes `internal/tss/coordinator.go` — the Coordinator component that is responsible for initiating, collecting "ready" states, and issuing start signals for TSS sessions (keygen, signing, resharing). The format follows the style of `KEYGEN.md` and adds an extended section explaining the meanings of coordinator message types.

## Table of Contents
- Overview
- Message types (constants) and their meanings
- Main structs
- Lifecycle flows for Keygen / Signing
- Handlers (message processing) — behavior and side-effects
- PendingSession state and persistence
- Synchronization, timeouts and errors
- Edge cases & improvement suggestions
- Quick cheatsheet

## Overview

The `Coordinator` is the component that sits between the P2P network layer and the TSS managers (KeygenManager, SigningManager, ResharingManager). Its responsibilities are:
- Accept initiation requests for sessions (InitiateKeygen / InitiateSign) and broadcast the corresponding init messages on the network.
- Listen for join/ready/start messages from peers and wait until all parties are ready.
- When all parties are ready, broadcast a Start message so nodes begin the TSS protocol.
- Route TSS round messages (data-plane messages) to the appropriate session handlers.

The Coordinator keeps an in-memory map of `PendingSession` entries to track the state before a session actually begins running.

## Message types (constants) and meanings

This section explains each Message Type defined in `coordinator.go`. For each type we describe its meaning, who produces it, who consumes it, and when it's used.

- `MsgTypeKeygenInit = "keygen_init"
  - Meaning: Initiates a distributed key generation session.
  - Producer: the initiator node calling `InitiateKeygen`.
  - Consumers: all nodes listed in `PartyIDs` (non-parties may ignore the message).
  - Payload: `KeygenInitMessage` (SessionID, WalletID, WalletName, Threshold, TotalParts, PartyIDs, Initiator).
  - When used: to trigger preparation steps on all participating nodes (they will call `keygenMgr.PrepareKeygen` to create a session and register handlers).

- `MsgTypeKeygenJoin = "keygen_join"
  - Meaning: (legacy/compatibility) indicates a node wants to join the keygen session.
  - Producer: client or coordinator (legacy flows).
  - Consumer: Coordinator (to mark node as joined) / peers if broadcast.
  - Payload: `JoinMessage` (SessionID, PartyID).
  - When used: rarely used in current code; coordinator still listens for backwards compatibility.

- `MsgTypeKeygenReady = "keygen_ready"
  - Meaning: A node announces it has prepared and is ready to participate in keygen.
  - Producer: each node after successful `PrepareKeygen` broadcasts a `ReadyMessage`.
  - Consumer: Coordinator (to update `PendingSession.ReadyNodes`) and optionally peers.
  - Payload: `ReadyMessage` (SessionID, PartyID, ReadyList optional).
  - When used: to implement a barrier — the coordinator waits until all party IDs in the Init message are marked as ready before sending Start.

- `MsgTypeKeygenStart = "keygen_start"
  - Meaning: Signal to start the keygen protocol once all parties are ready.
  - Producer: Coordinator (often the initiator or a designated node) after all Ready messages are collected.
  - Consumers: all parties in the session; upon receiving this message nodes will fetch the session from the manager and call `session.Start()`.
  - Payload: `StartMessage` (SessionID).
  - When used: this transitions a session from "prepared" to "running" (i.e., calling `party.Start()`).

- `MsgTypeSignInit = "sign_init"
  - Meaning: Initiates a distributed signing session.
  - Producer: the initiating node calling `InitiateSign`.
  - Consumers: nodes listed in `PartyIDs` (participants in the signing).
  - Payload: `SignInitMessage` (SessionID, WalletID, Message, PartyIDs, Initiator).
  - When used: for peers to prepare signing sessions (`signingMgr.PrepareSigning`) and then send Ready.

- `MsgTypeSignJoin = "sign_join"
  - Meaning: (legacy/compatibility) join notification for signing.
  - Producer: client / older nodes.
  - Consumer: Coordinator / peers.
  - When used: seldom used in modern flows but kept for compatibility.

- `MsgTypeSignReady = "sign_ready"
  - Meaning: Node announces it is ready for a signing session.
  - Producer: node after successful `PrepareSigning`.
  - Consumer: Coordinator (counts ready nodes).
  - Payload: `ReadyMessage`.
  - When used: coordinator waits for enough Ready messages and then emits `MsgTypeSignStart`.

- `MsgTypeSignStart = "sign_start"
  - Meaning: Signal to start the signing protocol.
  - Producer: Coordinator (or initiator after enough Ready messages).
  - Consumer: signing parties — on receipt they call `SigningSession.Start()`.
  - Payload: `StartMessage`.

- `MsgTypeReshareInit = "reshare_init"` and `MsgTypeReshareJoin = "reshare_join"
  - Meaning: Declared message types for resharing (redistributing key shares). In the current code the constants exist; handlers may be added following the same patterns as keygen/sign.
  - Producers/Consumers: similar to Keygen/Sign init/join but with resharing payloads (old/new party lists, thresholds).

- `MsgTypeTSSRound = "tss_round"
  - Meaning: A TSS protocol round message — contains wire bytes from `tss-lib` wrapped in a `MessageWrapper`.
  - Producer: local `party` when emitting a message (via outChan and serialization), or the P2P broker when forwarding.
  - Consumer: Coordinator -> `msgManager.SendToSession` to deliver the message to the appropriate session handler created during Prepare.
  - Payload: `types.P2PMessage` with `Type = MsgTypeTSSRound`, `SessionID`, `Data` (JSON bytes of MessageWrapper).
  - When used: all round-to-round traffic between parties uses this message type for routing to sessions.

> Note: Init/Ready/Start messages form the control-plane (coordinator-level). `MsgTypeTSSRound` is the data-plane (protocol execution). The Coordinator processes control-plane messages to manage lifecycle; TSS messages are routed through the message manager to sessions.

## Main structs

- `Coordinator`
  - Key fields: `p2pHost *p2p.P2PHost`, `msgManager *p2p.MessageManager`, `keygenMgr *KeygenManager`, `signingMgr *SigningManager`, `resharingMgr *ResharingManager`, `localNodeID string`.
  - `pendingSessions map[string]*PendingSession` to track sessions that have been prepared but not started.
  - `ctx` and `cancel` for coordinator lifecycle cancellation.
  - `log *logrus.Entry` for logging.

- `PendingSession`
  - Fields: ID, Type ("keygen"/"sign"/"reshare"), `InitMsg` (interface{} holding either `KeygenInitMessage` or `SignInitMessage`), `ReadyNodes map[string]bool`, `StartTime`.
  - Purpose: store temporary state before the session transitions to running.

## Lifecycle flows (Keygen / Signing)

Below is the typical flow for Keygen and Signing — resharing follows the same pattern.

1) Initiator calls API `InitiateKeygen` / `InitiateSign`:
   - Coordinator creates a `SessionID` and an `InitMessage` and stores a `PendingSession` entry.
   - Coordinator broadcasts the `InitMessage` (MsgTypeKeygenInit / MsgTypeSignInit) over the P2P network.
   - Coordinator calls `PrepareKeygen` / `PrepareSigning` locally for the initiator node to create the local session handler (so it can receive TSS messages later).
   - The initiator marks itself ready (e.g., `pending.ReadyNodes[localNodeID] = true`) and waits for Ready messages from peers.

2) Peers receive the `InitMessage`:
   - Each peer checks whether it is included in `PartyIDs`. If yes, the peer calls `PrepareKeygen` / `PrepareSigning` to create its session handler and then broadcasts a `ReadyMessage` (MsgTypeKeygenReady / MsgTypeSignReady).
   - The Coordinator listens for `ReadyMessage` messages and updates `PendingSession.ReadyNodes` accordingly.

3) Once the Coordinator sees that all `PartyIDs` are ready (by checking `pending.ReadyNodes`), it broadcasts a `StartMessage` (MsgTypeKeygenStart / MsgTypeSignStart).
   - On receiving Start, each peer retrieves its session (via manager.GetSession) and calls `session.Start()` — transitioning the session from prepared to running (which creates the party and calls `party.Start()`).

4) The TSS protocol runs — all TSS round messages (MsgTypeTSSRound) are sent and received via the message manager and session handlers. The Coordinator acts only as control-plane manager and router for TSS messages; it does not interpret the wire bytes of the protocol.

## Handlers (message processing) — behavior and side-effects

The Coordinator registers handlers for the message types when it `Start()`s. Typical handlers include:

- `handleKeygenInit` / `handleSignInit`:
  - Unmarshal the init message.
  - If the local node is in `PartyIDs` then create a `PendingSession`, call manager.Prepare* to create the session handler.
  - After successful Prepare, broadcast a `ReadyMessage` to announce readiness.
  - Side-effects: create or update an in-memory `PendingSession`; call manager.Prepare* which registers the session and message handlers.

- `handleKeygenReady` / `handleSignReady`:
  - Unmarshal `ReadyMessage` and set `pending.ReadyNodes[PartyID] = true`.
  - Side-effects: update in-memory `pendingSessions`. No persistent storage changes.

- `handleKeygenStart` / `handleSignStart`:
  - Unmarshal `StartMessage`, fetch the session via manager.GetSession and call `session.Start()` if the session exists.
  - Side-effects: starts local TSS execution (`session.Start()`).

- `handleTSSRound`:
  - Receive a `types.P2PMessage` with Type = `MsgTypeTSSRound` and route it to the session via `msgManager.SendToSession(msg.SessionID, msg)`.
  - If the session does not exist, log and drop the message.
  - Side-effects: none (routing only).

## PendingSession and persistence

- `PendingSession` is kept in-memory in `Coordinator.pendingSessions` only.
- When a user calls `Initiate*`, the actual session object is created and stored by the manager in its session repo during the Prepare* step — the Coordinator does not directly persist session state beyond creating the PendingSession in-memory.
- The Coordinator exposes helpers like `GetPendingSessionState` and `ListPendingSessionStates` which map `PendingSession` entries into `types.SessionState` for APIs and monitoring.

## Synchronization, timeouts and errors

- The Coordinator protects `pendingSessions` with a `sessionsMu` (RWMutex) for concurrent access.
- A helper `waitForReady(ctx, sessionID, partyIDs)` blocks the initiator until all parties report ready, or until a timeout (default 30s) or context cancellation occurs.
- When `waitForReady` times out or the context is cancelled, the function returns an error; currently the Coordinator does not automatically remove the `PendingSession` on timeout — callers are expected to handle cleanup if needed.

Common error scenarios:
- Some nodes do not respond -> `waitForReady` times out.
- `Prepare*` fails (manager.Prepare* returns an error) -> Coordinator logs and returns an error to the initiator.
- Broadcast fails -> Initiate* returns an error immediately.

## Edge cases & improvement suggestions

- Duplicate or reentrant Init: if an initiator sends the same Init message twice or uses a duplicate `SessionID`, the Coordinator currently overwrites `pendingSessions[sessionID]` without checking for existence. Consider rejecting duplicates or returning an error.
- Cleanup on timeout: when `waitForReady` times out the Coordinator should optionally remove or mark the `PendingSession` as failed; current behavior leaves it in-memory.
- Authentication: Init messages are currently trusted by node ID only — consider adding signatures or message-level authentication to prevent spoofing of initiators.
- Backpressure & scale: broadcasting Ready/Start on the pubsub layer under heavy load can be slow; consider tuning timeouts and adding retries/backoff.
- Resharing support: constants for `reshare` messages exist but flows/handlers for resharing are not implemented; add analogous handlers to keygen/sign flows.
- Observability: add metrics (counters and histograms) to measure sessions initiated, time-to-start, and timeout rates.

## Quick cheatsheet

- Control-plane messages: `keygen_init`, `keygen_ready`, `keygen_start`, `sign_init`, `sign_ready`, `sign_start` — used to synchronize lifecycle (prepare -> ready -> start).
- Data-plane message: `tss_round` — contains the TSS wire bytes and is routed to session handlers.
- Flow: Initiate -> Broadcast Init -> Peers Prepare -> Broadcast Ready -> Coordinator waits -> Broadcast Start -> Sessions Start (session.Start -> party.Start)
- Session lifecycle tracked in: `Coordinator.pendingSessions` (pre-start) and Manager sessions (prepared/running).

---

## Sequence diagram (Mermaid)

The following sequence diagram shows a typical flow: initiator broadcasts Init, peers call Prepare, broadcast Ready, coordinator emits Start, then sessions start and exchange TSS round messages.

```mermaid
sequenceDiagram
    autonumber
    participant Initiator
    participant Coordinator
    participant P2P as PubSub
    participant Peer1 as Peer
    participant Peer2 as Peer
    participant Session as SessionHandler

    Initiator->>Coordinator: InitiateKeygen(SignInit) (sessionID, partyIDs, ...)
    Coordinator->>P2P: Broadcast keygen_init / sign_init (to partyIDs)
    P2P->>Peer1: keygen_init
    P2P->>Peer2: keygen_init

    alt peer is in partyIDs
        Peer1->>Peer1: PrepareKeygen()/PrepareSigning() (create session handler)
        Peer1->>P2P: keygen_ready / sign_ready
        Peer2->>Peer2: PrepareKeygen()/PrepareSigning()
        Peer2->>P2P: keygen_ready / sign_ready
    end

    P2P->>Coordinator: keygen_ready / sign_ready (collected)
    Coordinator->>Coordinator: check all ReadyNodes
    alt all ready
        Coordinator->>P2P: Broadcast keygen_start / sign_start
        P2P->>Peer1: keygen_start
        P2P->>Peer2: keygen_start

        Peer1->>Peer1: session.Start() -> party.Start()
        Peer2->>Peer2: session.Start() -> party.Start()

        Peer1->>P2P: tss_round (MessageWrapper JSON)
        P2P->>Coordinator: tss_round (routed)
        Coordinator->>Session: msgManager.SendToSession(sessionID, p2pMsg)
        Session->>Peer2: deliver to local session handler -> party.Update(parsedMsg)
    else not all ready
        Coordinator->>Coordinator: wait / timeout
    end

    Note right of Session: TSS protocol proceeds with many rounds
```
