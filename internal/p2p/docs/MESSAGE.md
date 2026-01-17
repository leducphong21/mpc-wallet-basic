# Document: internal/p2p/message.go

This document describes `internal/p2p/message.go` in detail — responsibilities, structure, API, usage patterns, and operational notes. It is an English translation of the original Vietnamese file.

## Overview

`message.go` contains the P2P message manager used by the node. Its main responsibilities are:
- Manage per-session message handlers for TSS protocols (keygen, sign, resharing).
- Route incoming messages to the correct session handler.
- Provide APIs to send messages to all parties or to a specific party.
- Handle a few basic utility message types (node_info, ping/pong).

The file integrates with `P2PHost` to register handlers and to perform sending/broadcasting.

## Key constants

- `TopicTSSKeygen`, `TopicTSSSign`, `TopicTSSResharing`: TSS topics (used as conventions across the system).
- `MsgType...`: message type constants (keygen rounds, sign rounds, node_info, ping, pong, etc.).

## Main structs

- MessageManager
  - `host *P2PHost` — reference to the host used to send and register handlers.
  - `ctx context.Context`, `cancel context.CancelFunc` — lifecycle context.
  - `sessions map[string]*SessionMessageHandler` — map of session handlers keyed by sessionID.
  - `sessionMu sync.RWMutex` — protects access to `sessions`.
  - `log *logrus.Entry` — logger.

- SessionMessageHandler
  - `SessionID string`
  - `Type string` — session type (e.g., "keygen" or "sign").
  - `MsgChan chan *types.P2PMessage` — buffered channel (size 100) to receive session messages.
  - `Done chan struct{}` — channel used to signal session shutdown.

## Constructor and lifecycle

- `NewMessageManager(host *P2PHost) *MessageManager`
  - Creates the manager, initializes context, the session map, and logger.
  - Registers top-level handlers on the host (keygen/sign messages, node_info, ping, etc.).
  - Returns the configured `MessageManager`.

- `Start() error`
  - Currently starts an optional `messageLoop()` goroutine (currently empty) and logs startup.

- `Stop() error`
  - Cancels the context, locks `sessionMu`, closes each session's `Done` channel (so any goroutines waiting exit), and returns.

## Session management

- `CreateSession(sessionID, sessionType string) *SessionMessageHandler`
  - Creates a `SessionMessageHandler` with a `MsgChan` buffer of 100 and a `Done` channel, stores it in the `sessions` map, and logs the creation.

- `CloseSession(sessionID string)`
  - If a handler exists, closes `Done` and removes the handler from the map, then logs the event.

- `GetSession(sessionID string) (*SessionMessageHandler, bool)`
  - Returns the handler if present (thread-safe read lock used).

## Sending messages to sessions and peers

- `SendToSession(sessionID string, msg *types.P2PMessage) bool`
  - Looks up the session handler under a read lock; if not found returns false.
  - Attempts a non-blocking send into `handler.MsgChan` using a `select`:
    - If send succeeds, returns true.
    - If `handler.Done` is closed, returns false.
    - `default`: channel is full, the message is dropped, a warning is logged, and the function returns false.
  - Note: non-blocking send avoids deadlocks but may drop messages if the session's consumer is slow.

- `BroadcastToParties(sessionID string, partyIDs []string, data []byte, round int) error`
  - Wrapper that calls `BroadcastToPartiesWithType` with a default message type (e.g., keygen round type).

- `BroadcastToPartiesWithType(sessionID string, partyIDs []string, data []byte, round int, msgType string) error`
  - Builds a `types.P2PMessage` with fields: `Type`, `SessionID`, `From` (host.GetNodeID()), `Round`, `Data`, `Timestamp` (UnixNano).
  - Calls `host.BroadcastMessage(msg)` to send/broadcast the message.

- `SendToParty(sessionID, targetPartyID string, data []byte, round int) error`
  - Wrapper that calls `SendToPartyWithType` using the default message type.

- `SendToPartyWithType(sessionID, targetPartyID string, data []byte, round int, msgType string) error`
  - Builds a message with `To: targetPartyID` and calls `host.BroadcastMessage(msg)`.
  - Note: `BroadcastMessage` may internally route one-to-one when `To` is set — check `P2PHost` implementation.

Notes: Some host implementations use the `To` field to route a message to a single peer even when using the broadcast API; confirm the host behavior before relying on it.

## Incoming message handlers (registered on the host)

Handlers are registered during `NewMessageManager` and include:
- `handleKeygenMessage`, `handleSignMessage`: forward the message to a session using `routeToSession`.
- `handleNodeInfoMessage`: unmarshal JSON into `types.NodeInfo` and log at debug level.
- `handlePingMessage`: respond with a `MsgTypePong` message addressed to the original sender using `host.BroadcastMessage`.

- `routeToSession(msg *types.P2PMessage) error`
  - If `msg.SessionID` is empty: logs a warning and ignores the message.
  - Calls `SendToSession`; if it returns false, logs a debug message indicating the session does not exist or is closed.

## Receiving messages in a SessionMessageHandler

- `WaitForMessages(timeout time.Duration) []*types.P2PMessage`
  - Collects all messages available on `MsgChan` until the timeout expires or `Done` is closed. Returns a slice with the collected messages.

- `ReceiveMessage(timeout time.Duration) (*types.P2PMessage, bool)`
  - Waits for a single message until timeout or `Done`. Returns `(msg, true)` if a message was received, or `(nil, false)` on timeout or when the session is closed.

Both functions use `time.NewTimer` and ensure the timer is stopped to avoid leaks.

## Concurrency and lifecycle notes

- `sessions` is protected by `sessionMu` (an RWMutex) to permit concurrent readers and single-writer updates.
- `MsgChan` is buffered (100). If session handlers process messages slower than arrival rate, the buffer fills and further `SendToSession` calls will drop messages with a logged warning. Consider increasing the buffer or implementing backpressure.
- `Done` is used as the canonical shutdown signal for a session. When `Done` is closed, `ReceiveMessage` and `WaitForMessages` return promptly.
- `Stop()` closes each session's `Done` but does not close `MsgChan` to avoid panics from concurrent senders. This pattern requires senders to respect `Done` and avoid sending after observing session closure.
- `messageLoop()` is a placeholder for global message management (retransmits, cleanup), currently unused.

## Potential issues and edge cases

- Dropped messages: because `SendToSession` is non-blocking, handlers may lose messages if they cannot consume quickly enough.
- Goroutine leaks: if a client creates sessions but never calls `CloseSession`, goroutines waiting on `Done` or `MsgChan` may live longer than intended.
- Channel close races: the code uses `Done` as the shutdown signal and avoids closing `MsgChan` directly to prevent send-to-closed-channel panics. If you need to close `MsgChan`, ensure no concurrent senders remain and synchronize closures carefully.
- Timer cleanup: ensure `timer.Stop()` is called in `ReceiveMessage` / `WaitForMessages` to avoid timer resource leaks.

## Examples

1) Initialize MessageManager and a session:

```
# Pseudo-code (illustrative only)
mm = NewMessageManager(host)
mm.Start()

session = mm.CreateSession("session-1", "keygen")

# Goroutine that processes messages for the session
go {
    for {
        msg, ok = session.ReceiveMessage(30 * time.Second)
        if !ok {
            # timeout or session closed
            return
        }
        # process msg
    }
}

# Send a message to the session
p2pMsg = &types.P2PMessage{SessionID: "session-1", Type: MsgTypeKeygenRound, From: "me", Data: []byte("...")}
mm.SendToSession("session-1", p2pMsg)

# Close session and stop manager
mm.CloseSession("session-1")
mm.Stop()
```

2) Broadcast to parties (from within a protocol):

```
# Pseudo-code (illustrative only)
err = mm.BroadcastToParties("session-1", ["p1", "p2"], payload, 1)
if err != nil {
    # handle error
}
```

## Suggested improvements

- Backpressure: instead of dropping messages on a full channel, consider using a `select` with a short timeout or an intermediate bounded queue with retry attempts to reduce message loss.
- Use `messageLoop()` to implement global tasks such as retransmit, garbage collection for inactive sessions, or periodic health checks.
- Metrics: add counters for dropped messages, received messages, and active sessions.
- Tests: add unit tests that mock `P2PHost` to verify `BroadcastToParties`, `SendToParty`, and `routeToSession` behavior.
- Graceful shutdown: when `Stop()` is called, consider waiting a short grace period for sessions to process incoming messages before force-closing.
- Message validation: validate `To`/`From`/`SessionID` fields before sending or routing messages.

---
