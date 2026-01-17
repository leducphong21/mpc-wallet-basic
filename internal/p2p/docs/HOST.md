# Document: internal/p2p/host.go

This document describes `internal/p2p/host.go` in detail (English translation). It covers purpose, structure, public API, main flows, usage examples, concurrency notes, common troubleshooting scenarios, and suggested improvements.

## Overview

`host.go` implements `P2PHost` — the core networking component of the project's P2P layer. `P2PHost` integrates the following subsystems:
- A libp2p `host.Host` instance (the actual P2P node)
- Discovery (DHT + mDNS)
- PubSub manager (GossipSub wrapper)
- NodeManager (node metadata manager)

Primary responsibilities of `P2PHost`:
- Initialize the libp2p host with security/relay/NAT options.
- Create and manage child components (Discovery, PubSub, NodeManager).
- Provide APIs for sending/receiving messages (stream-based and pubsub), and connecting to bootstrap peers.
- Register handlers and route incoming messages to the appropriate handlers.
- Maintain an internal connection peer cache and respond to connect/disconnect events.

This file also includes helper functions: key loading/generation (Ed25519), writing/reading framed message lengths (uint32), and helpers for building full libp2p addresses.

## Constants

- `ProtocolTSS`, `ProtocolKeygen`, `ProtocolSign` — protocol IDs the host listens on for streams.

## Main struct: `P2PHost`

Important fields:
- `host host.Host` — libp2p host instance.
- `ctx context.Context`, `cancel context.CancelFunc` — lifecycle context for goroutines.
- `cfg *config.P2PConfig` — P2P configuration (listen address, port, bootstrap peers, etc.).
- `nodeID string` — application-level node id (not `peer.ID`).

Child components:
- `discovery *Discovery` — discovery service (may be nil if initialization failed).
- `pubsub *PubSubManager` — pubsub manager (GossipSub wrapper).
- `nodeManager *NodeManager` — node metadata manager.

Message handling:
- `msgHandlers map[string]MessageHandler` — mapping from message type to handler.
- `msgChan chan *types.P2PMessage` — central channel for messages from streams and pubsub.

Peer cache:
- `peers map[peer.ID]*PeerInfo` — cache of connected peers (updated by onPeerConnected / onPeerDisconnected).
- `peersMu sync.RWMutex` — protects the `peers` map.

Logger: `log *logrus.Entry`.

## Initialization: `NewP2PHost(ctx, cfg, nodeID, keyFile)`

Main steps:
1. Load or generate the private key using `loadOrGenerateKey(keyFile)` (Ed25519). If a new key was created, it is saved to `keyFile`.
2. Build listen multiaddrs from `cfg.ListenAddr` / `cfg.Port`.
3. Create the libp2p host using `libp2p.New(...)` with options: Identity, ListenAddrs, Security (TLS + Noise), relay support, NAT port mapping, and Hole Punching.
4. Construct the `P2PHost` object and initialize channels/structures (msgHandlers, msgChan with buffer 1000, peers map).
5. Register stream handlers for the protocols: `ProtocolTSS`, `ProtocolKeygen`, `ProtocolSign`.
6. Register network notify callbacks (ConnectedF, DisconnectedF) to call onPeerConnected/onPeerDisconnected.
7. Initialize `NodeManager`.
8. Initialize `PubSubManager`. If PubSub initialization fails, the host is closed and the error is returned.
9. Parse bootstrap peers from configuration and create the `Discovery` service (DHT/mDNS). If discovery fails to initialize, `NewP2PHost` still returns a host instance but the discovery field may be nil.

Result: returns a ready `*P2PHost` instance.

## Start / Stop

- `Start()`:
  - Connect to configured bootstrap peers (calls `ConnectToPeer` for each address in cfg).
  - Start `NodeManager`.
  - Start `pubsub.Start()`.
  - Start discovery if available.
  - Launch three main goroutines:
    - `handleMessages()` — reads from `msgChan` and dispatches messages to the registered handlers.
    - `handlePubSubMessages()` — reads from `pubsub.IncomingChan()` and forwards messages to `msgChan`.
    - `handleDiscoveredPeers()` — reads peers from `discovery.PeerChan()` (if discovery is enabled).

- `Stop()`:
  - Call `p.cancel()` to cancel the host context.
  - Stop discovery/pubsub/nodeManager if present (call their `Stop()` methods and log errors if any).
  - Close `msgChan`.
  - Close the libp2p host (`p.host.Close()`).

Note: `Stop()` attempts to gracefully shut down child components; callers should wait for teardown to complete if a clean shutdown is required.

## Connection and send APIs

- `ConnectToPeer(addrStr string) error`:
  - Parse the multiaddr string, obtain `peer.AddrInfo`, then call `p.host.Connect(p.ctx, peerInfo)`.
  - Log the outcome.

- `SendMessage(peerID peer.ID, protocolID string, msg *types.P2PMessage) error`:
  - Create a stream to the peer via `p.host.NewStream` for the given `protocolID`.
  - Marshal the message to JSON.
  - Write a uint32 length prefix (big-endian) followed by the payload using helper functions `writeUint32`/`readUint32` for framing.
  - Close the stream and return any error.

- `BroadcastMessage(msg *types.P2PMessage) error`:
  - Wrapper that publishes to the broadcast topic using `p.pubsub.Publish(TopicBroadcast, msg)`.

- `PublishToTopic(topic string, msg *types.P2PMessage) error`:
  - Calls `p.pubsub.Publish(topic, msg)`.

- `RegisterHandler(msgType string, handler MessageHandler)`:
  - Registers a handler in `p.msgHandlers` to be invoked by `handleMessages()`.

- Getters: `GetPeerID()`, `GetNodeID()`, `GetAddrs()`, `GetFullAddrs()`, `GetConnectedPeers()`, `GetPeerByNodeID()`.

## Incoming stream handling: `handleStream` and protocol-specific wrappers

- `handleStream(stream, protocolType)` performs the following:
  - Read a uint32 payload length, then read exactly that many bytes for the payload.
  - Unmarshal the payload JSON into `types.P2PMessage`.
  - Log message metadata (protocol, type, from, to, session, round, data length).
  - Send the message into `p.msgChan` (the send is in a select that also listens for `<-p.ctx.Done()` to return when the context is canceled).

- `handleTSSStream`, `handleKeygenStream`, `handleSignStream` call `handleStream` with the respective protocol type.

Note: framing with a length prefix allows precise message reads over stream-oriented transports.

## Message dispatch loops: `handleMessages` and `handlePubSubMessages`

- `handleMessages()` reads from `p.msgChan` and for each message:
  - Logs (Info level) message details.
  - Looks up a handler in `p.msgHandlers[msg.Type]` and calls it if found; logs any handler error.
  - If no handler is registered, logs that fact.

- `handlePubSubMessages()` reads from `p.pubsub.IncomingChan()` (if pubsub is enabled) and forwards messages into `p.msgChan`.
  - If forwarded successfully, logs "Forwarded pubsub message"; if the context is canceled, returns.

Both loops run until the context is canceled and rely on the context to terminate.

## Discovered peer handling and peer events

- `handleDiscoveredPeers()` reads from `p.discovery.PeerChan()` and logs discovered peers (peer.ID and addresses). Currently it does not automatically connect — it only logs.

- libp2p network notify callbacks (ConnectedF/DisconnectedF) registered at initialization call:
  - `onPeerConnected(peerID)` — updates `p.peers` under lock, reads addresses from the peerstore, sets status and LastSeen, and logs the event.
  - `onPeerDisconnected(peerID)` — removes the entry from `p.peers` and logs the event.

## Helpers: key management & framing

- `loadOrGenerateKey(keyFile string) (crypto.PrivKey, error)`:
  - If `keyFile` exists: read bytes and `crypto.UnmarshalPrivateKey` to get the private key.
  - If not present: generate a new key with `crypto.GenerateKeyPairWithReader(crypto.Ed25519, 2048, rand.Reader)`, marshal the key with `crypto.MarshalPrivateKey`, and save to `keyFile` with mode `0600`.
  - Returns the private key to be used as the host identity.

- `writeUint32(w io.Writer, n uint32) error` and `readUint32(r io.Reader) (uint32, error)`:
  - Two helpers for framing: write/read 4-byte big-endian payload lengths.

## Concurrency and resource notes

- Context: `p.ctx` and `p.cancel` are used to cancel all goroutines spawned by the host. Ensure `Stop()` calls `p.cancel()` prior to closing the host in order to avoid races.
- Channels: `msgChan` is buffered with capacity 1000. Depending on workload, this buffer may need tuning to avoid drops or excessive memory usage.
- Peer map: `peers` is guarded by `peersMu` (RWMutex) to allow safe concurrent access from multiple goroutines.
- Component initialization: when creating PubSub/Discovery/NodeManager, failures are handled differently: PubSub error causes `NewP2PHost` to close the host and return an error; Discovery initialization failure is logged and the host continues without discovery. Callers should be aware which subsystems are active.
- `SendMessage` opens and closes a stream for each send; ensure streams are closed (deferred) to avoid leaking sockets.

## Edge cases and common errors

- Key file permission issues: if the file cannot be written due to permissions, key generation will fail. Check file permissions before startup.
- Port/listen errors: if `cfg.ListenAddr` or `cfg.Port` are invalid or already in use, host creation fails.
- PubSub initialization failure: `NewP2PHost` will close the host and return an error — check logs for root cause (missing dependencies, misconfiguration).
- Discovery nil: if discovery fails to initialize, `handleDiscoveredPeers` and discovery-dependent behavior will not run; the host logs the condition and remains operational for other features.
- Channel blocking: if consumers of `msgChan` are too slow, producers (e.g., `handleStream`) may block in the select (which has two cases: send to msgChan or `<-p.ctx.Done()`). To avoid long blocking periods, consider switching to non-blocking sends with retries or using an intermediate bounded queue with backoff.

## Short usage example

A minimal example to create and run the host (simplified):

```
# Pseudo-code (illustrative only)
cfg = config.LoadP2PConfigFromFile("configs/node1.yaml")
host, err = p2p.NewP2PHost(context.Background(), cfg, "node-1", "./p2pkey")
if err != nil { log.Fatal(err) }
if err := host.Start(); err != nil { log.Fatal(err) }
defer host.Stop()

# Register a handler for keygen messages
host.RegisterHandler("keygen_round", func(msg *types.P2PMessage) error {
    # handle message
    return nil
})

# Connect to a peer and send a message
_ = host.ConnectToPeer("/ip4/1.2.3.4/tcp/4001/p2p/Qm...")
_ = host.SendMessage(remotePeerID, p2p.ProtocolKeygen, &types.P2PMessage{Type: MsgTypeKeygenRound, Data: payload})
_ = host.BroadcastMessage(&types.P2PMessage{Type: "broadcast", Data: payload})
```

## Troubleshooting

- Host fails to start:
  - Check the error returned by `NewP2PHost` (common causes: key file load/generation failure, multiaddr parsing errors, libp2p.New error, pubsub initialization failure).

- Bootstrap peers configured but no peers discovered:
  - Check `ConnectToPeer` connection errors (firewall, NAT, closed port).
  - Verify the listening addresses returned by `GetFullAddrs()` to ensure the node is listening on expected addresses.

- Messages not reaching handlers:
  - Verify `msgHandlers` has the correct message type registered.
  - Check whether `msgChan` is blocked (consumer slow) and consider increasing its capacity or improving consumer throughput.

- Discovery yields no peers:
  - Check bootstrap peers configuration and Discovery logs (DHT bootstrap, mDNS availability).

## Suggested improvements

- Expose the initialization state of child components: if a component (e.g., Discovery) fails to initialize, expose that status through `P2PHost` so callers can make informed decisions.
- Backpressure handling: instead of blocking when sending into `msgChan`, use non-blocking sends with retry/backoff, or provide metrics and a circuit-breaker to handle overload.
- Make `msgChan` size and stream timeouts configurable.
- Secure key storage: support storing the private key in a keystore or environment variable instead of a plaintext file when the deployment requires it.

---

