# internal/p2p module documentation

This document describes the `internal/p2p` module in detail, focusing on concepts, data structures, message flows, main APIs, and notes for use or extension.

---

## Table of Contents

- Overview
- Main constants and data types
- Initialization and lifecycle (Start / Stop)
- Sending/receiving (stream, pubsub)
- Peer management
- Message processing flow
- Concurrency and safety notes
- Common issues and recommended handling
- Usage examples (pseudo-code)
- Suggested improvements
- Quick mapping to functions in `host.go`

---

## 1. Overview

The `internal/p2p` package implements the peer-to-peer networking layer of the node. The file `host.go` defines `P2PHost`, the primary networking component responsible for:

- Creating and configuring the libp2p host (identity, listen addresses, security);
- Registering stream handlers for TSS protocols and other protocol IDs;
- Integrating helper components: Discovery, PubSubManager, NodeManager;
- Centralizing incoming messages into a single `msgChan` for application handlers to dispatch.

The design separates I/O (reading/writing streams, pubsub) from application logic (handlers registered by `msg.Type`) to make testing and extension simpler.

---

## 2. Main constants and data types

Protocol constants (example):

- `ProtocolTSS = "/mpc-wallet/tss/1.0.0"`
- `ProtocolKeygen = "/mpc-wallet/keygen/1.0.0"`
- `ProtocolSign = "/mpc-wallet/sign/1.0.0"`

Important fields in `P2PHost`:

- `host host.Host` — the libp2p host instance
- `ctx, cancel` — context used to coordinate lifecycle and cancellation
- `cfg *config.P2PConfig` — P2P configuration
- `nodeID string` — logical node identifier used by the application
- `discovery *Discovery`, `pubsub *PubSubManager`, `nodeManager *NodeManager` — auxiliary components
- `msgHandlers map[string]MessageHandler` — registry of handlers keyed by `msg.Type`
- `msgChan chan *types.P2PMessage` — central message channel (buffered, recommended size 1000)
- `peers map[peer.ID]*PeerInfo` and `peersMu sync.RWMutex` — tracked peer state

`PeerInfo` example fields:
- `ID peer.ID`, `NodeID string`, `Addrs []multiaddr.Multiaddr`, `Status string`, `LastSeen time.Time`.

`MessageHandler` type:
- `type MessageHandler func(msg *types.P2PMessage) error` — a handler invoked for a message type.

---

## 3. Initializing `P2PHost` (`NewP2PHost`)

Typical initialization steps:

1. Load or generate the private key: `loadOrGenerateKey(keyFile)`.
2. Build listen multiaddrs from configuration (`ListenAddr`, `Port`).
3. Create the libp2p host via `libp2p.New` with options for identity, listen addresses, security (TLS/Noise), relay/NAT and hole-punch support.
4. Initialize `P2PHost` fields, create `msgChan`, handler maps and peer maps.
5. Register stream handlers (using a common `handleStream` with protocol ID param).
6. Register network notify callbacks (`onPeerConnected`, `onPeerDisconnected`) for peer lifecycle events.
7. Initialize `NodeManager`, `PubSubManager` and `Discovery` according to configuration.
8. Convert `cfg.BootstrapPeers` (strings) to `peer.AddrInfo` for bootstrapping/discovery.

Note: If PubSub initialization fails, host creation should be aborted and an error returned.

---

## 4. Lifecycle: Start / Stop

Start:
- Connect to configured bootstrap peers (`ConnectToPeer`).
- Start `NodeManager`, `PubSubManager` and `Discovery` if enabled.
- Launch goroutines for `handleMessages()`, `handlePubSubMessages()` and `handleDiscoveredPeers()`.

Stop:
- Call `cancel()` to cancel the host context and notify goroutines to exit.
- Stop discovery, pubsub and nodeManager if present.
- Close `msgChan` and call `host.Close()` to release network resources.

Important: calling `cancel()` before `close(msgChan)` reduces the risk of panics due to sends to a closed channel.

---

## 5. Sending and receiving messages

Stream (1:1) sending:
- `SendMessage(peerID, protocolID, msg)` opens a stream (`host.NewStream`), marshals the message to JSON, writes a 4-byte big-endian length prefix, then writes the payload and closes the stream.

Stream receiving:
- `handleStream` reads the 4-byte length prefix (`readUint32`), reads the exact payload (`io.ReadFull`), unmarshals JSON into `types.P2PMessage`, then sends the message to `msgChan` for dispatch.

PubSub (topic-based) sending/receiving:
- `PublishToTopic(topic, msg)` and `BroadcastMessage(msg)` use `PubSubManager` to publish JSON-encoded messages to a GossipSub topic.
- `handlePubSubMessages()` reads from `pubsub.IncomingChan()` and forwards messages into `msgChan`.

Note: stream framing with length prefix ensures clear message boundaries over libp2p streams.

---

## 6. Peer management

- On connect: `onPeerConnected(peerID)` adds or updates `PeerInfo` in `peers`, reads addresses from the peerstore, sets `Status = "connected"` and updates `LastSeen`.
- On disconnect: `onPeerDisconnected(peerID)` updates or removes the peer entry accordingly.
- Useful lookup APIs: `GetFullAddrs()`, `GetConnectedPeers()`, `GetPeerByNodeID(nodeID)`.

---

## 7. Message processing flow

1. Message sources:
   - libp2p streams (point-to-point)
   - PubSub subscriptions (gossip)
2. Both sources produce `*types.P2PMessage` and send them into `msgChan`.
3. `handleMessages()` reads from `msgChan`, looks up the appropriate handler by `msg.Type` and executes the handler.

This layering separates I/O from application logic and simplifies testing and extension.

---

## 8. Concurrency and safety notes

- Protect `peers` with `peersMu` (`sync.RWMutex`).
- `msgChan` is buffered (recommended size = 1000). If producers are faster than consumers, the channel may fill and producers will block.
- `msgHandlers` is currently a plain `map`. If handlers need to be registered dynamically at runtime, protect this map with a mutex or use `sync.Map`.
- `Stop()` should cancel the context before closing channels so goroutines can exit cleanly.

---

## 9. Common issues and recommended handling

- Port/address bind errors: check port availability and firewall rules.
- Key file read/write errors (especially on Windows): ensure the key file path and permissions are correct.
- `msgChan` backlog: increase buffer, speed up processing, or implement drop/backpressure policies.
- Race conditions when registering handlers dynamically: register all handlers before `Start()` or use proper synchronization.
- Long `SendMessage` wait times if peers are unresponsive: use context with timeout on network operations.

---

## 10. Usage example (pseudo-code)

```
cfg := &config.P2PConfig{ ListenAddr: "0.0.0.0", Port: 12000, BootstrapPeers: []string{} }
h, err := NewP2PHost(context.Background(), cfg, "my-node-id", "node.key")
if err != nil {
    // handle error
}

h.RegisterHandler("tss:init", func(msg *types.P2PMessage) error {
    // handle TSS init
    return nil
})

if err := h.Start(); err != nil {
    // handle Start error
}

if peerID, ok := h.GetPeerByNodeID("other-node"); ok {
    msg := &types.P2PMessage{ Type: "tss:init", /* ... */ }
    // Use a context with timeout when sending
    h.SendMessage(peerID, ProtocolTSS, msg)
}

h.BroadcastMessage(&types.P2PMessage{ Type: "status:update", /* ... */ })

// Shutdown
h.Stop()
```

---

## 11. Suggested improvements

- Protect `msgHandlers` with a mutex or `sync.Map` if dynamic registration is required.
- Add context timeouts for `SendMessage` and other network calls to avoid indefinite blocking.
- Decide on a policy for `msgChan` saturation (drop, drop-oldest, increase buffer, or worker pool).
- Add metrics for message rates, drops, and peer counts for observability.
- Add tests for `writeUint32` / `readUint32` and the message framing/encode-decode flow.

---

## 12. Quick mapping to functions in `host.go`

- Initialization: `NewP2PHost`
- Start/Stop: `Start`, `Stop`
- Send: `SendMessage`
- Broadcast/Publish: `BroadcastMessage`, `PublishToTopic`
- Stream handlers: `handleTSSStream`, `handleKeygenStream`, `handleSignStream` (all use `handleStream`)
- Peer callbacks: `onPeerConnected`, `onPeerDisconnected`
- Helpers: `loadOrGenerateKey`, `writeUint32`, `readUint32`

---

Version: Technical documentation for the `internal/p2p` module
