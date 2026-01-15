# P2P module architecture (mpc-core)

This document describes the overall architecture of the `internal/p2p` module in the `mpc-core` project. Purpose: give developers an architectural view of the module, how components interact, data flows, public interfaces, main configuration, operational requirements and extension points.

Language: English (translation of original Vietnamese document).

---

Table of contents
- Overview and scope
- Main components
- Initialization / lifecycle flow
- Data flows and interaction scenarios (streams & pubsub)
- Important public interfaces (APIs)
- Configuration and operational parameters
- Interactions with other repository modules
- Security, privacy and operational notes
- Testing & observability
- Extension points and architectural suggestions

---

1) Overview and scope

The `internal/p2p` module is responsible for everything related to the node's P2P networking:
- Creating and configuring the libp2p host, managing identity keys and listen addresses.
- Discovery (DHT + mDNS) to find peers.
- PubSub (GossipSub) for publish/subscribe messaging by topic.
- Stream protocol handlers for framed messages used by TSS protocols.
- Node metadata management (`NodeManager`) and message coordination (`MessageManager` / host dispatch).

Primary focus: reliability, scalability, and debuggability for both LAN and wide-area environments.

2) Main components (high-level)

- P2P Host (`host.go`)
  - Creates the libp2p host, configures security (Noise/TLS), NAT/relay/hole-punching, stream handlers and network notifications.
  - Connects to bootstrap peers.
  - Exposes APIs: SendMessage (stream), BroadcastMessage (pubsub), ConnectToPeer, RegisterHandler, etc.

- Discovery (`discovery.go`)
  - DHT (Kademlia) + routing discovery: advertise / find peers within a namespace.
  - mDNS: local LAN discovery.
  - Emits discovered peers on a channel (`peerChan`) for the host to consume or connect to.

- PubSub Manager (`pubsub.go`)
  - Wrapper around GossipSub, manages topics, subscriptions and read loops.
  - Publish / Subscribe APIs; exposes an incoming channel to forward messages to the host / message manager.
  - Supports heartbeat topic and dynamic session topics.

- Message Manager (`message.go`)
  - Manages session-local message handlers (session queues and `MsgChan`).
  - Provides APIs to send / broadcast messages to parties or to a single party.
  - Routes messages to corresponding sessions.

- Node Manager (`node.go`)
  - Stores node metadata (`NodeInfo`), maps `peer.ID` ↔ `nodeID`, manages heartbeats and emits node events on connect/disconnect/updates.

- Types (`pkg/types/types.go`)
  - Shared data types: `P2PMessage`, node announcements, `MsgType` constants; used across components.

- CLI / entry (`cmd/node/main.go`)
  - Example bootstrap code that loads configuration, creates the host and starts services.

3) Initialization / lifecycle flow

- Host creation (`NewP2PHost`):
  - Load or generate the local identity key (Ed25519). Parse listen addresses and call `libp2p.New` with selected options.
  - Register stream handlers for TSS protocols (e.g. `ProtocolKeygen`, `ProtocolSign`, or `/mpc/tss/1.0.0`).
  - Create the PubSub manager; depending on configuration, PubSub initialization failure may cause host creation to fail.
  - Parse bootstrap peers and initialize the Discovery service (start DHT if enabled and connect to bootstrap peers).
  - Initialize `NodeManager` and `MessageManager`.

- `Start()`:
  - Connect to configured bootstrap peers.
  - Start NodeManager, PubSub, Discovery (if available).
  - Launch goroutines for `handleMessages` (dispatch), `handlePubSubMessages` (forwarding), `handleDiscoveredPeers` (optional connect or logging).

- `Stop()`:
  - Cancel the global context, stop discovery/pubsub/node manager, close the libp2p host and internal channels, and wait for goroutines to finish if needed.

4) Data flows and interaction scenarios

There are two primary message transport paths:

- Stream-based (point-to-point):
  - Used for direct, framed communication (suitable for TSS rounds where message ordering and peer identity matter).
  - Sender opens a libp2p stream to the target peer for a protocol ID and sends a framed payload: `[len:uint32][payload:JSON]`.
  - Receiver reads the frame, unmarshals into `types.P2PMessage`, and pushes into `p.msgChan` for dispatch.

- PubSub-based (topic/gossip):
  - Sender marshals a `types.P2PMessage` to JSON, sets `From` and `Timestamp`, and publishes to a topic (e.g. `mpc/broadcast` or `mpc/session/<id>`).
  - Subscribers receive messages via GossipSub; PubSub manager `readLoop` unmarshals and enqueues messages into `incomingChan`, which the host forwards into `p.msgChan`.

Common scenarios:
- Keygen / signing protocols may use streams for round-to-round messages (lower-level, point-to-point), or per-session pubsub topics for group messaging.
- Discovery uses DHT advertise / find and mDNS to obtain peer addresses that the host can connect to.

5) Important public interfaces (APIs)

- P2PHost
  - `NewP2PHost(ctx, cfg, nodeID, keyFile) (*P2PHost, error)`
  - `Start() error`, `Stop() error`
  - `ConnectToPeer(addr string) error`
  - `SendMessage(peerID, protocolID, *types.P2PMessage) error`
  - `BroadcastMessage(msg *types.P2PMessage) error`
  - `PublishToTopic(topic string, msg *types.P2PMessage) error`
  - `RegisterHandler(msgType string, handler MessageHandler)`
  - `GetConnectedPeers()`, `GetFullAddrs()`, `GetPeerByNodeID(nodeID)`

- Discovery
  - `PeerChan() <-chan peer.AddrInfo`
  - `GetDHT() *dht.IpfsDHT`
  - `FindPeer(peer.ID) (peer.AddrInfo, error)`

- PubSubManager
  - `Subscribe(topic string) error`, `Unsubscribe(topic string) error`
  - `Publish(topic string, msg *types.P2PMessage) error`
  - `IncomingChan() <-chan *types.P2PMessage`
  - `GetTopicPeers(topic string) []peer.ID`

- MessageManager
  - `CreateSession(sessionID, type) *SessionMessageHandler`
  - `SendToSession(sessionID string, msg *types.P2PMessage) bool`
  - `BroadcastToParties(sessionID string, partyIDs []string, data []byte, round int) error`

- NodeManager
  - `GetLocalNode()`, `GetNode(nodeID)`, `UpdateNodeFromAnnouncement(peerID, ann)`, `EventChan()`

6) Configuration and operational parameters

Important config values (found in `configs/*.yaml` and `internal/config`):
- Network:
  - `ListenAddr`, `Port`
  - `KeyFile`
  - `BootstrapPeers` (list of multiaddrs)
- Discovery:
  - `EnableDHT` (bool), `EnableMDNS` (bool)
  - `Namespace` (string; may be hard-coded in the codebase)
  - `DiscoveryInterval` (seconds)
- PubSub:
  - `HeartbeatInterval`, `historyLength`, gossip parameters, queue sizes
- Runtime:
  - `msgChan` buffer sizes (host, session), `heartbeatTimeout` (node manager), send/receive timeouts

Operational recommendations:
- Public nodes: enable DHT + PubSub and provide stable bootstrap peers.
- LAN-only nodes: enable mDNS and PubSub; DHT may be disabled to save resources.
- Tune `DiscoveryInterval` and PubSub queue sizes in production to balance latency and load.

7) Interactions with other repo modules

- `pkg/types`: shared message shapes, announcements and `MsgType` constants used across components.
- `internal/api/server.go`: may expose HTTP endpoints to retrieve p2p status (peers, addrs, discovery state).
- `cmd/node/main.go`: example node bootstrap script that reads `configs/node1.yaml` and starts the host and services.

8) Security, privacy and operations notes

- Message authenticity & integrity:
  - GossipSub supports signing policies; in addition, application-level checks (validate `From` and message structure) are recommended.
- Key storage:
  - The Ed25519 private key is stored on disk by default. For production, consider keystores or external KMS.
- DHT exposure:
  - Advertising on DHT makes the node discoverable; choose namespace carefully for public services.
- mDNS leakage:
  - mDNS broadcasts presence on LAN; avoid enabling it in untrusted networks.

9) Testing & observability

- Unit tests:
  - Mock `host.Host` and pubsub subscriptions to test `handleStream`, `SendMessage`, and session routing.
- Integration tests:
  - Spin up multiple nodes in containers or VMs to validate mDNS/pubsub behaviour.
  - Create a small cluster (3 nodes) with bootstrap peers to exercise DHT advertise/find.
- Observability:
  - Structured logs (logrus) for connect/disconnect, message drop, discovery errors.
  - Metrics: counters for `messages_received`, `messages_dropped`, `peers_discovered`, `connect_success/fail`, and `pubsub_topic_peers`.

10) Extensions & architectural suggestions

- Make `Namespace` configurable using `DiscoveryConfig.Namespace` instead of a hard-coded constant.
- Backpressure & reliability:
  - Replace non-blocking enqueues with a bounded worker pool or retry/backoff to reduce message loss.
  - Provide a circuit-breaker for overloaded queues/handlers.
- Pluggable transports:
  - Decouple transport layer to support QUIC/TCP/relay transports via runtime configuration.
- Permissioning & ACLs:
  - Add optional allowlist/denylist for peer ids and per-peer rate limiting.
- Metrics & tracing:
  - Add OpenTelemetry traces for message flows and PubSub events.

---

11) Architectural diagram (textual)

P2P Host
  ├─ Discovery (DHT + mDNS)
  ├─ PubSubManager (GossipSub)
  ├─ NodeManager
  ├─ MessageManager / Session handlers
  └─ libp2p host (stream handlers)

Message flows:
- Stream: libp2p stream -> host.handleStream -> p.msgChan -> dispatch -> MessageManager/handlers
- PubSub: gossipsub -> pubsub.readLoop -> pubsub.incomingChan -> host.forward -> p.msgChan -> dispatch
- Discovery: DHT/mdns -> discovery.peerChan -> host.handleDiscoveredPeers (optional connect)

---

12) Source references (file locations)

- internal/p2p/host.go
- internal/p2p/discovery.go
- internal/p2p/pubsub.go
- internal/p2p/message.go
- internal/p2p/node.go
- internal/p2p/README.md
- pkg/types/types.go
- cmd/node/main.go

---
