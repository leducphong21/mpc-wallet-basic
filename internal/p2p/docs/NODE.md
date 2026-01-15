# Document: internal/p2p/node.go

This document describes `internal/p2p/node.go` in detail: purpose, data structures, public API, runtime behavior, concurrency notes, and suggested improvements. This is an English translation of the original Vietnamese document.

## Purpose of `node.go`

`node.go` manages information about nodes in the application's P2P network. Its responsibilities include:
- Storing and updating node information (local and remote).
- Tracking peer connection status and mapping peer ID ↔ node ID.
- Providing lookup APIs and lists of online/offline nodes.
- Emitting and receiving node events (connected / disconnected / updated).
- Managing heartbeat/timeouts to detect offline nodes.

This file implements a central `NodeManager` component other parts of the system can use to query node state.

## Main data types

- NodeManager
  - `host host.Host` — reference to the running libp2p Host.
  - `ctx, cancel` — lifecycle context and cancel function.
  - `localNode *NodeInfo` — local node information.
  - `nodes map[string]*NodeInfo` — NodeID -> NodeInfo map.
  - `peerToNode map[peer.ID]string` — peer.ID -> nodeID mapping.
  - `eventChan chan *NodeEvent` — buffered channel for node events.
  - `heartbeatTimeout time.Duration` — timeout to mark nodes offline.
  - `log *logrus.Entry` — logger.

- NodeInfo
  - `NodeID string` — application-level node identifier (not peer.ID).
  - `PeerID peer.ID` — libp2p peer id.
  - `Addrs []multiaddr.Multiaddr` — addresses known for the peer.
  - `Status string` — online / offline / connecting.
  - `Version string`, `Capabilities []string` — node metadata.
  - `LastSeen time.Time` — last time node was confirmed alive.
  - `Latency time.Duration`, `ConnectedAt time.Time` — connection metadata.

- NodeEvent
  - `Type string` — "connected" | "disconnected" | "updated".
  - `NodeID string`, `PeerID peer.ID`, `Time time.Time` — event payload.

- NodeAnnouncement
  - A struct used to convey node info over the network (NodeID, Version, Capabilities, Timestamp).

## Constructor and lifecycle

- `NewNodeManager(ctx, h, nodeID) *NodeManager`
  - Creates a child context with cancel.
  - Initializes `nodes`, `peerToNode`, `eventChan` (buffer 100), sets default `heartbeatTimeout` to 2 minutes.
  - Fills `localNode` using host information (peer ID, addrs) and sets status to online.
  - Registers network callbacks: `h.Network().Notify(&network.NotifyBundle{ConnectedF, DisconnectedF})` to listen for peer connect/disconnect events.

- `Start() error`
  - Starts a goroutine `nodeStatusLoop()` that periodically checks heartbeats and marks nodes offline when they exceed `heartbeatTimeout`.

- `Stop() error`
  - Cancels the context, closes `eventChan`, and logs shutdown.

## Public API (used by other components)

- `GetLocalNode() *NodeInfo` — returns local node information.

- `GetNode(nodeID string) (*NodeInfo, bool)` — look up a node by NodeID.

- `GetNodeByPeerID(peerID peer.ID) (*NodeInfo, bool)` — look up a node by peer.ID.

- `GetAllNodes() []*NodeInfo`, `GetOnlineNodes() []*NodeInfo`, `GetOnlineNodeIDs() []string` — convenience helpers returning lists of nodes by various criteria.

- `RegisterNode(nodeID string, peerID peer.ID)`
  - Registers or updates the peer.ID ↔ nodeID mapping. Updates `LastSeen` and `Status`.
  - Logs a "Node registered" event and emits a non-blocking `NodeEvent`.

- `UpdateNodeFromAnnouncement(peerID peer.ID, ann *NodeAnnouncement)`
  - Updates or creates `NodeInfo` from a received announcement; loads addresses from the peerstore and updates metadata.

- `UpdateHeartbeat(nodeID string)`
  - Updates `LastSeen` (and changes Status to online if previously offline).

- `EventChan() <-chan *NodeEvent` — returns a read-only channel other components can listen on for node events.

- `CreateAnnouncement() *NodeAnnouncement`, `AnnouncementToBytes()`, `AnnouncementFromBytes()` — create and (de)serialize announcements to send to peers.

- `IsNodeOnline(nodeID string) bool`, `GetNodeCount() (total, online int)` — state queries.

## Internal behavior

- `onPeerConnected(conn network.Conn)`:
  - Called on libp2p connect events. Retrieves `peerID := conn.RemotePeer()`, logs the connection, and sends a non-blocking `NodeEvent{Type: "connected"}` to `eventChan`.

- `onPeerDisconnected(conn network.Conn)`:
  - Called on libp2p disconnect events. If the peer maps to a nodeID, set `node.Status = "offline"` and emit `NodeEvent{Type: "disconnected"}` (non-blocking).

- `nodeStatusLoop()`:
  - Runs a ticker (default 30s) and calls `checkNodeStatus()` each tick.
  - `checkNodeStatus()` iterates over `nodes`; if `node.Status == "online"` and `now - LastSeen > heartbeatTimeout`, marks as offline and logs a warning.

- `eventChan` is written to with a non-blocking send (select with default) to avoid blocking when there are no listeners; this may drop events if the channel is full.

## Concurrency and thread-safety

- A `nodeMu sync.RWMutex` protects `nodes` and `peerToNode`:
  - Read operations (GetNode, GetAllNodes, IsNodeOnline, GetNodeCount) use `RLock`.
  - Write operations (RegisterNode, UpdateNodeFromAnnouncement, UpdateHeartbeat, onPeerDisconnected, checkNodeStatus) use `Lock`.

- `eventChan` is buffered (100) to reduce the chance of lost events, but sends are non-blocking so events may still be dropped.

- `localNode` is initialized once; if multiple fields must be updated at runtime, protect them with a mutex.

## Usage examples

1) Initialize NodeManager:

```
# Pseudo-code (illustrative)
nm := p2p.NewNodeManager(ctx, host, "node-1")
nm.Start()

# Listen for node events
go func() {
  for ev := range nm.EventChan() {
    fmt.Printf("Node event: %s %s\n", ev.Type, ev.PeerID.String())
  }
}()
```

2) Handle an announcement message from a peer:

```
# Pseudo-code (illustrative)
ann, _ := p2p.AnnouncementFromBytes(data)
nm.UpdateNodeFromAnnouncement(remotePeerID, ann)
```

3) Update heartbeat on receiving a ping or application-level keepalive:

```
# Pseudo-code (illustrative)
nm.UpdateHeartbeat(remoteNodeID)
```

## Edge cases & operational notes

- The peer.ID ↔ nodeID mapping depends on peers sending correct NodeAnnouncements. If peers don't send announcements or send malformed data, the mapping may be incomplete.
- Because `eventChan` sends are non-blocking, events can be dropped; if the system requires processing every event, switch to blocking sends or increase buffer size and add backpressure.
- If many nodes are registered and never removed, `nodes` may grow unbounded. Consider adding a TTL/garbage-collect mechanism for nodes inactive for a long period.
- `Addrs` is populated from the host's peerstore (`peerstore.Addrs(peerID)`); if the peerstore has no addresses, `Addrs` may be empty.
- The default `heartbeatTimeout` of 2 minutes is appropriate for unstable networks but should be configurable via config.

## Suggested improvements

- Expose `heartbeatTimeout` in `NewNodeManager` or configuration so it can be tuned at runtime.
- Change the `eventChan` send policy to blocking with a context/timeout so important events are not silently dropped.
- Add garbage-collection for nodes not updated within a long threshold (e.g., 24 hours) to prevent unbounded map growth.
- Provide an API to update `localNode` (version/capabilities) and broadcast announcements automatically when local info changes.
- Add Prometheus metrics for online/offline node counts, event drop counters, and heartbeat latencies.

## Troubleshooting

- No peer connected/disconnected events:
  - Ensure `host.Network().Notify` registration remains (not GC'd) and callbacks are invoked.
  - Check logs to see whether `onPeerConnected`/`onPeerDisconnected` run.

- Node not marked online despite an active connection:
  - Verify `RegisterNode` and `UpdateNodeFromAnnouncement` were called.
  - Check the peerstore for addresses for the peer.

- Events are missing:
  - Increase `eventChan` buffer or change to blocking sends with timeouts.

---
