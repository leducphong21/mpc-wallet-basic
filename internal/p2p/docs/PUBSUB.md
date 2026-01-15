# Document: internal/p2p/pubsub.go

This document describes `internal/p2p/pubsub.go` — the PubSub (GossipSub) wrapper used by the node. It explains purpose, public API, runtime behavior, concurrency notes, and improvement suggestions. The text is an English translation of the original Vietnamese document.

Goal: provide maintainers and contributors with a clear reference for the PubSubManager behavior, configuration, and common operational issues.

---

Checklist before editing
- [x] Translate the whole document to English.
- [x] Keep the original structure and headings.
- [x] Use safe pseudo-code blocks for examples so they don't get parsed as standalone Go files.
- [x] Validate the edited file for formatting issues.

---

## Overview

`pubsub.go` implements a thin wrapper around libp2p GossipSub (github.com/libp2p/go-libp2p-pubsub). The wrapper (named `PubSubManager`) centralizes topic management, subscription loops, message decoding, handler dispatch, and a periodic heartbeat publication.

Responsibilities:
- Create and manage topics used by the application (keygen, sign, broadcast, heartbeat and dynamic session topics).
- Subscribe/unsubscribe to topics and spawn read loops per subscription.
- Provide publish APIs for topics and session topics.
- Expose an `IncomingChan()` that application code can consume for decoded and filtered messages.
- Publish heartbeat messages periodically on the heartbeat topic.

Design goals: separate decoding and routing from application handling, minimize blocking in read loops, and provide a simple handler registration model.

---

## Topic constants

- `TopicKeygen` = "mpc/keygen"
- `TopicSign` = "mpc/sign"
- `TopicBroadcast` = "mpc/broadcast"
- `TopicHeartbeat` = "mpc/heartbeat"

Dynamic session topics use the pattern: `mpc/session/<sessionID>`.

---

## Key structs

- PubSubManager
  - `host host.Host` — libp2p Host used to create PubSub and query peerstore.
  - `ps *pubsub.PubSub` — GossipSub instance.
  - `ctx, cancel` — lifecycle context and cancel function.
  - `nodeID string` — application-level node ID (used when validating `To`/`From`).
  - `topics map[string]*pubsub.Topic` — joined topics.
  - `subs map[string]*pubsub.Subscription` — subscriptions per topic.
  - `topicsMu sync.RWMutex` — protects `topics` and `subs`.
  - `handlers map[string][]MessageHandler` — mapping from message type to handler list.
  - `handlerMu sync.RWMutex` — protects `handlers`.
  - `incomingChan chan *types.P2PMessage` — buffered channel for decoded messages (default buffer size = 1000).
  - `log *logrus.Entry` — logger.

- PubSubConfig
  - Contains GossipSub tuning parameters: heartbeat interval, history length, queue sizes, etc.
  - `DefaultPubSubConfig()` returns recommended defaults.

Handler type:
- `type MessageHandler func(*types.P2PMessage) error`

---

## Initialization and lifecycle

- `NewPubSubManager(ctx, host, nodeID, cfg) (*PubSubManager, error)`:
  - Creates a child context.
  - Instantiates `pubsub.NewGossipSub` with configuration options (signing policy, queue sizes, etc.).
  - Initializes maps, `incomingChan`, and logger.
  - Returns the manager instance. It does not subscribe to topics automatically — `Start()` will subscribe to the default topics.

- `Start()`:
  - Subscribes to default topics (Keygen, Sign, Broadcast, Heartbeat) using `Subscribe()`.
  - Starts `heartbeatLoop()` goroutine which periodically publishes a ping to the heartbeat topic (default: every 30s).

- `Stop()`:
  - Cancels the context, cancels subscriptions and closes topics, closes `incomingChan`, and logs shutdown.

Note: `Start()` and `Stop()` are idempotent; `Subscribe` is implemented to be idempotent as well.

---

## Subscribe / Unsubscribe

- `Subscribe(topicName string) error`:
  - Locks `topicsMu`, checks if already subscribed; if not: calls `ps.Join(topicName)` and `topic.Subscribe()`.
  - Stores `topic` and `sub` in the maps and starts a `readLoop(topicName, sub)` goroutine to consume messages.
  - Logs subscription events.

- `Unsubscribe(topicName string) error`:
  - Cancels the subscription (`sub.Cancel()`), closes the topic (`topic.Close()`), removes entries from the maps, and logs.

- Utility wrappers:
  - `SubscribeSession(sessionID string)` / `UnsubscribeSession(sessionID string)` create the session topic name `mpc/session/<sessionID>` and call `Subscribe`/`Unsubscribe`.

Implementation notes:
- `Subscribe` is idempotent: if the topic is already joined, the call returns nil.
- Each subscription spawns a dedicated read loop so a slow topic does not block other topics.

---

## Publish

- `Publish(topicName string, msg *types.P2PMessage) error`:
  - If the manager has not joined the topic yet, it attempts to auto-subscribe to the topic.
  - Sets `msg.From = psm.nodeID` and `msg.Timestamp = time.Now().UnixNano()`.
  - Marshals the message to JSON and calls `topic.Publish(ctx, data)`.

- `PublishToSession(sessionID string, msg *types.P2PMessage) error` is a convenience wrapper that publishes to `mpc/session/<sessionID>`.

Notes:
- Messages are published as JSON bytes. `From` and `Timestamp` are overwritten by the sender to ensure consistency.
- Auto-creating topics on demand simplifies usage but may introduce runtime cost when many dynamic topics are created.

---

## Reading incoming messages: `readLoop`

For every subscription `readLoop(topicName, sub)` runs in a goroutine and performs:
1. Call `sub.Next(ctx)` to receive a `*pubsub.Message`.
2. Skip messages from self: if `msg.ReceivedFrom == psm.host.ID()` then continue.
3. Unmarshal `msg.Data` into `types.P2PMessage`.
4. If `p2pMsg.To` is non-empty and not equal to `psm.nodeID`, skip (not addressed to this node).
5. Log debug details and call `handleMessage(&p2pMsg)` to invoke registered handlers.
6. Attempt to enqueue the message into `incomingChan` using a non-blocking send (select with default):
   - If channel is full, log a warning and drop the message.

Read loop details:
- The loop retries on recoverable errors and exits when the context is canceled.
- Self-message skipping avoids processing messages this node published.

---

## Message handling: `handleMessage`

- Retrieves handler list for `msg.Type` under `handlerMu` read lock.
- Invokes handlers sequentially; if a handler returns an error, logs a warning but continues to the next handler.

Important guidance:
- `handleMessage` runs synchronously inside `readLoop`. Handlers must be fast or spawn background work to avoid delaying the read loop.
- If multiple handlers are registered and one is slow, it will delay subsequent handlers. Consider using an async worker pool inside handlers for heavier work.

---

## Heartbeat

- `heartbeatLoop()` periodically publishes a `MsgTypePing` message on `TopicHeartbeat` (default interval: 30s).
- The ping message contains `Type: MsgTypePing`, `From: nodeID`, and `Timestamp`.
- Other nodes can listen for heartbeat pings and use them to update LastSeen or online status.

Make heartbeat interval configurable through `PubSubConfig` for production tuning.

---

## Incoming channel and utility APIs

- `IncomingChan() <-chan *types.P2PMessage` returns the read-only channel that application code can use to consume decoded messages from all subscribed topics.
- `GetTopicPeers(topic string) []peer.ID` returns peers currently in a topic (via `topic.ListPeers()`).
- `GetAllPeers() []peer.ID` returns peers for a default topic (for example `TopicBroadcast`). Adjust as needed when using other topics.

---

## Concurrency and common issues

- Buffering: `incomingChan` default buffer size is large (1000) to reduce drops, but if consumers are much slower than producers the channel can fill and messages will be dropped.
- Non-blocking enqueue: `readLoop` uses a non-blocking send to `incomingChan` to avoid blocking the network read logic; this trades reliability for availability under overload.
- Sequential handlers: `handleMessage` invokes handlers sequentially — a slow handler will delay others. Consider making handlers asynchronous or using a worker pool.
- Topic lifecycle: ensure `Unsubscribe` and topic close are called correctly on shutdown to free resources.

---

## Edge cases & security notes

- Message authenticity: GossipSub supports signing. Use `StrictSign` if you require signed messages. Additionally, application-level validation of `From` and message contents is recommended.
- Topic flood: joining many topics or many peers per topic increases memory and bandwidth use. Restrict topic joins to what is necessary.
- Sensitive payloads: if payloads contain secrets, consider encrypting or using an encrypted transport or KMS approaches.

---

## Short usage example

1) Initialize and start PubSubManager (pseudo-code):

```
# Pseudo-code (illustrative only)
cfg := p2p.DefaultPubSubConfig()
psm, err := p2p.NewPubSubManager(ctx, host, myNodeID, cfg)
if err != nil { /* handle error */ }
psm.Start()

psm.RegisterHandler("keygen_round", func(msg *types.P2PMessage) error {
    // handle keygen message
    return nil
})

// Consume decoded incoming messages
go func() {
    for msg := range psm.IncomingChan() {
        // handle every incoming message
    }
}()

// Publish to broadcast
msg := &types.P2PMessage{Type: "broadcast", Data: payload}
_ = psm.Publish(p2p.TopicBroadcast, msg)
```

2) Subscribe to a session topic and publish there:

```
# Pseudo-code (illustrative only)
sessionID := "session-1"
psm.SubscribeSession(sessionID)
psm.RegisterHandler("session_msg", handler)
_ = psm.PublishToSession(sessionID, msg)
```

---

## Suggested improvements

- Backpressure & retry: instead of dropping messages when `incomingChan` is full, implement a bounded worker queue with retry/backoff or a short blocking send with timeout.
- Async handlers: run handlers inside a controlled worker pool to avoid blocking `readLoop`.
- Metrics: add counters for `messages_received`, `messages_dropped`, `handlers_errors`, and `peers_per_topic`.
- Configurable heartbeat interval via `PubSubConfig`.
- Topic discovery API: enumerate active dynamic session topics so monitoring can display active sessions.
- Rate-limiting: implement per-peer or per-topic rate limits to reduce impact of peers that flood messages.

---

## Troubleshooting

- Not receiving messages even though peer published:
  - Ensure the node is subscribed to the correct topic.
  - If messages are targeted (`To` field) confirm the `To` matches this node's `nodeID`.
  - Check logs for skipped self-messages or for JSON unmarshal errors.

- Messages are dropped (log shows "Incoming message channel full"):
  - Increase `incomingChan` buffer or speed up the consumer.
  - Implement backpressure or a worker pool.

- Publish errors:
  - Verify `Publish` returned an error and inspect logs (network issues, topic creation issues).

---
