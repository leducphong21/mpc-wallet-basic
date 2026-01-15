# Channels in the `internal/p2p` module

This document describes the channels used inside the `internal/p2p` package: their purpose, types, who writes and reads them, closing behavior, and operational notes.

Short checklist:
- List all internal channels in `internal/p2p`
- Record buffer sizes, writers/readers, and who closes each channel
- Note thread-safety, and how the system handles full/closed channels

## Quick summary
- `Discovery.peerChan` — peer discovery notifications (buffered 100)
- `routingDisc.FindPeers(...)` — (external lib) returns a `<-chan peer.AddrInfo` from libp2p discovery
- `P2PHost.msgChan` — core incoming message channel (buffered 1000)
- `PubSubManager.incomingChan` — messages arriving from PubSub (buffered 1000)
- `SessionMessageHandler.MsgChan` — per-session inbound message channel (buffered 100)
- `SessionMessageHandler.Done` — session stop signal (unbuffered)

## Detailed channel descriptions

### 1) `Discovery.peerChan` — `chan peer.AddrInfo`
- File: `internal/p2p/discovery.go`
- Created as: `peerChan: make(chan peer.AddrInfo, 100)`
- Owner (writer): `Discovery.addPeer()` — when a peer is discovered `addPeer` attempts to send `pi` to the channel using a non-blocking send like `select { case d.peerChan <- pi: default: }`.
- Consumers (reader): typically `P2PHost.handleDiscoveredPeers()` reads from `Discovery.PeerChan()` (exposed as `<-chan peer.AddrInfo`).
- Closing: `Discovery.Stop()` closes the channel (`close(d.peerChan)`).
- Special behavior:
  - Sends are non-blocking: if the channel is full the value is dropped (because the send uses a `default` case). This prevents discovery from blocking when downstream processing is slow.
  - Readers must handle the channel close (for example `for pi := range discovery.PeerChan() { ... }`) since `Stop()` closes the channel.

### 2) `routingDisc.FindPeers(...)` — `(<-chan peer.AddrInfo)`
- Source: libp2p routing discovery (called like `d.routingDisc.FindPeers(d.ctx, DiscoveryNamespace)`).
- This channel is returned and managed by the libp2p library (not created by our code).
- Consumer in our code: `Discovery.discoverPeers()` iterates `for peer := range peerChan { ... }`.
- Behavior: libp2p controls the lifetime; the returned channel may be closed by the library when discovery completes or when the provided context is canceled. Always use `range` or otherwise handle close correctly.

### 3) `P2PHost.msgChan` — `chan *types.P2PMessage`
- File: `internal/p2p/host.go`
- Created as: `msgChan: make(chan *types.P2PMessage, 1000)`
- Owners (writers):
  - `P2PHost.handleStream()` — reads a network stream and uses `select { case p.msgChan <- &msg: case <-p.ctx.Done(): }` to forward messages.
  - `P2PHost.handlePubSubMessages()` — reads from `pubsub.IncomingChan()` and forwards to `p.msgChan` using a select that checks `p.ctx.Done()`.
- Consumer (reader): `P2PHost.handleMessages()` ranges over `p.msgChan` and dispatches messages to the appropriate handler.
- Closing: `P2PHost.Stop()` calls `close(p.msgChan)` (after calling `p.cancel()`).
- Notes:
  - Writers use a `select` that waits either to send into `msgChan` or for `p.ctx.Done()` — there is no `default` case. Therefore, if the channel is full the sending goroutine blocks until space is available or the context is canceled. The large buffer (1000) reduces the chance of blocking but does not eliminate it.
  - `Stop()` calls `p.cancel()` before `close(p.msgChan)`, and senders check `p.ctx.Done()` in their select. This reduces the risk of sending to a closed channel, but changing shutdown order or adding other senders could introduce races — be careful to preserve this shutdown ordering.

### 4) `PubSubManager.incomingChan` — `chan *types.P2PMessage`
- File: `internal/p2p/pubsub.go`
- Created as: `incomingChan: make(chan *types.P2PMessage, 1000)`
- Owner (writer): `PubSubManager.readLoop()` — when messages arrive from the subscription it attempts a non-blocking send like `select { case psm.incomingChan <- &p2pMsg: case <-psm.ctx.Done(): default: /* drop + log */ }`.
- Consumer (reader): `P2PHost.handlePubSubMessages()` reads `case msg := <-p.pubsub.IncomingChan():` and forwards into `p.msgChan`.
- Closing: `PubSubManager.Stop()` closes the channel (`close(psm.incomingChan)`).
- Special behavior:
  - The send from `readLoop()` is non-blocking (has a `default`), so when `incomingChan` is full the message is dropped and a warning is logged. This prevents the pubsub reading goroutine from blocking indefinitely.
  - Readers should handle channel closure properly (for example by ranging over the channel or selecting on context).

### 5) `SessionMessageHandler.MsgChan` — `chan *types.P2PMessage`
- File: `internal/p2p/message.go`
- Created as: `MsgChan: make(chan *types.P2PMessage, 100)` inside `CreateSession()`.
- Owner (writer): `MessageManager.SendToSession()` writes into the handler's channel (usually using a select that also checks `handler.Done` to avoid sends if the session is closed).
- Consumers (reader): the session consumer code (for example `WaitForMessages()` or `ReceiveMessage()`) reads from `h.MsgChan`.
- Closing: `MsgChan` is not closed by `CloseSession()`. Instead `CloseSession()` closes `handler.Done` and removes the session from the manager's map.
- Important notes:
  - `Done` is the official stop signal for the session; senders should check `Done` to avoid writing after the session is closed.
  - Because `MsgChan` is not closed, consumers should listen for `Done` rather than relying on the channel to close. Typical patterns: `select { case msg := <-h.MsgChan: ... case <-h.Done: return }` or `for { select { case m := <-h.MsgChan: ... case <-h.Done: return } }`.
  - `SendToSession` has a non-blocking `default` case: if the session's `MsgChan` is full the send will be dropped and the function returns false; this is an explicit design choice to drop messages for slow sessions rather than block the sender.

### 6) `SessionMessageHandler.Done` — `chan struct{}`
- File: `internal/p2p/message.go`
- Created as: `Done: make(chan struct{})` inside `CreateSession()`.
- Purpose: signal to stop/exit a session. `CloseSession()` does `close(handler.Done)`.
- Users: senders use `case <-handler.Done:` in their select to detect when the session has been closed; receivers also check `Done` to end processing.

## General rules / operational notes for channels in `internal/p2p`
1. The channel "owner" should be responsible for closing the channel. In the current code:
   - `Discovery` closes `peerChan` in `Stop()`.
   - `PubSubManager` closes `incomingChan` in `Stop()`.
   - `P2PHost` closes `msgChan` in `Stop()`.
   - `SessionMessageHandler` uses `Done` as a signal, but does not close `MsgChan`.

2. If a channel uses non-blocking sends (`select { case ch <- v: default: }`), messages can be dropped — this is an intentional design to avoid blocking discovery/pubsub.

3. If a channel uses blocking sends (no `default`), ensure there is a consumer reading or use `ctx.Done()` to avoid indefinite blocking.

4. When a channel is closed, goroutines iterating `for v := range ch` will terminate; goroutines attempting to send to a closed channel will panic. Therefore senders should check context/Done before sending, or the owner should close the channel only when it is guaranteed no more sends will occur.

5. Buffer sizes were chosen (100 / 1000 / 100) to balance throughput and latency. If you see many drops (warning logs), consider increasing buffer sizes or adding backpressure.

## Suggested improvements (optional)
- Add a discovery listener (observer) callback mechanism instead of relying solely on channels — this makes testing and mocking easier (see `DISCOVERY.md`).
- Standardize shutdown ordering: current pattern calls `cancel()` and then `close(chan)` — keep that order to reduce races.
- Consider closing `SessionMessageHandler.MsgChan` when a session truly ends (ensure no senders remain), or keep using `Done` and avoid relying on channel close semantics.
