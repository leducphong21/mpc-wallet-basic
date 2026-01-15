# Document: internal/p2p/discovery.go

This document describes the implementation, API, configuration, and usage of `internal/p2p/discovery.go` (the discovery service) in the project.

Language: English (translation of the original Vietnamese document).

## Overview

`discovery.go` implements a peer discovery service for the P2P network using two main mechanisms:
- DHT (Kademlia) via `go-libp2p-kad-dht` and `RoutingDiscovery`.
- mDNS (local network discovery) via libp2p's mDNS service.

Purpose: discover peers, attempt to connect to newly discovered peers, and notify other components about new peers via a channel.

## Constants

- `DiscoveryNamespace` (string): default namespace used to advertise and find peers in the DHT — `"mpc-wallet"`.
- `MDNSServiceTag` (string): mDNS service tag — `"_mpc-wallet._tcp"`.
- `DiscoveryInterval` (time.Duration): interval between periodic DHT peer queries — default 30s.

You can change these values if you want to use a different namespace or adjust discovery frequency.

## Main structs

- `Discovery`
  - Key fields:
    - `host host.Host` — the libp2p host.
    - `ctx context.Context` and `cancel context.CancelFunc` — lifecycle context for the service.
    - `dht *dht.IpfsDHT` — the Kademlia DHT instance (when enabled).
    - `routingDisc *drouting.RoutingDiscovery` — routing discovery from the DHT.
    - `mdnsService mdns.Service` — the mDNS service (when enabled).
    - `foundPeers map[peer.ID]peer.AddrInfo` — map of peers that have been discovered.
    - `peersMu sync.RWMutex` — mutex protecting `foundPeers`.
    - `peerChan chan peer.AddrInfo` — buffered channel (size 100) for notifying newly discovered peers.
    - `enableDHT, enableMDNS bool` — flags enabling each discovery mechanism.
    - `log *logrus.Entry` — logger.

- `DiscoveryConfig`
  - `EnableDHT bool` — whether to initialize the DHT.
  - `EnableMDNS bool` — whether to initialize mDNS.
  - `BootstrapPeers []peer.AddrInfo` — list of bootstrap peers to connect to when initializing the DHT.
  - `Namespace string` — optional namespace (the current code uses the `DiscoveryNamespace` constant; the config field exists for future extension).

## Constructor and lifecycle

- `NewDiscovery(ctx context.Context, h host.Host, cfg *DiscoveryConfig) (*Discovery, error)`
  - Creates the `Discovery` object, initializes fields, and calls `initDHT` if `EnableDHT` is true and `initMDNS` if `EnableMDNS` is true.
  - Note: if `initDHT` returns an error the constructor cancels the context and returns the error.

- `Start() error`
  - If DHT is enabled and `routingDisc` is not nil, starts the `dhtDiscoveryLoop()` goroutine.
  - mDNS is initialized during construction (`initMDNS`) so `Start()` does not start mDNS explicitly.

- `Stop() error`
  - Calls `cancel()` to cancel the service context.
  - Stops the mDNS service (if present) and closes the DHT (if present), logging any errors.
  - Closes `peerChan`.

## Component implementation details

- `initDHT(ctx context.Context, bootstrapPeers []peer.AddrInfo) error`
  - Creates a Kademlia DHT with options such as `dht.Mode(dht.ModeAutoServer)` and `dht.ProtocolPrefix("/mpc-wallet")`.
  - Calls `Bootstrap(ctx)` on the DHT instance to start background tasks and populate routing tables.
  - Attempts asynchronous connections to configured bootstrap peers (each connection runs in its own goroutine and a WaitGroup is used to wait for attempts).
  - Creates a `RoutingDiscovery` from the DHT instance.

- `initMDNS() error`
  - Creates an mDNS service via `mdns.NewMdnsService(d.host, MDNSServiceTag, d)` where `d` implements the mDNS notifee interface.
  - Calls `service.Start()`; on error the function returns the error and the caller (`NewDiscovery`) will log it and continue (this is not considered fatal).
  - `Discovery` implements `HandlePeerFound` to receive mDNS callbacks.

- `dhtDiscoveryLoop()`
  - Calls `dutil.Advertise` to advertise the node in the DHT namespace (once at startup).
  - Creates a ticker with `DiscoveryInterval` and periodically calls `discoverPeers()` on each tick.
  - Calls `discoverPeers()` immediately before entering the ticker loop.

- `discoverPeers()`
  - Calls `routingDisc.FindPeers(d.ctx, DiscoveryNamespace)` which returns a channel of `peer.AddrInfo`.
  - Iterates peers from that channel, skips self (compare `peer.ID` with `host.ID()`), skips peers that have no addresses, and calls `addPeer()` for valid peers.

- `HandlePeerFound(pi peer.AddrInfo)` (mDNS notifee)
  - Skips self, then calls `addPeer(pi)` to handle the peer found via mDNS.

- `addPeer(pi peer.AddrInfo)`
  - Protects `foundPeers` using `peersMu` write lock.
  - If the peer is new (not already in `foundPeers`) it:
    - Logs "New peer discovered".
    - Starts a goroutine that tries to `d.host.Connect(d.ctx, pi)` to connect to the peer.
    - Attempts to send `pi` to `peerChan` using a non-blocking send; if `peerChan` is full the message is dropped.

## Public API (exported methods)

- `GetDiscoveredPeers() []peer.AddrInfo` — returns a snapshot list of discovered peers (a copy of the map entries).
- `PeerChan() <-chan peer.AddrInfo` — returns the read-only channel to listen for newly discovered peers.
- `GetDHT() *dht.IpfsDHT` — returns the DHT instance (may be nil if DHT is disabled).
- `FindPeer(peerID peer.ID) (peer.AddrInfo, error)` — if DHT is enabled calls `d.dht.FindPeer`; otherwise searches in the `foundPeers` map.

## Usage examples

1) Initialize and start discovery with both DHT and mDNS:

```
# Pseudo-code (illustrative only)
cfg = &p2p.DiscoveryConfig{ EnableDHT: true, EnableMDNS: true, BootstrapPeers: [...] }
discovery, err = p2p.NewDiscovery(ctx, host, cfg)
if err != nil { /* handle error */ }
err = discovery.Start()
if err != nil { /* handle error */ }

# Listen for new peers (in a background worker)
for peer := range discovery.PeerChan() {
    # handle new peer
}

# On shutdown
_ = discovery.Stop()
```

2) Find a specific peer:

```
# Pseudo-code (illustrative only)
peerInfo, err = discovery.FindPeer(somePeerID)
if err != nil { /* handle error */ }
# check peerInfo.ID before use
```

## Technical notes & edge cases

- Thread-safety: `foundPeers` is protected by `peersMu` (RWMutex). `peerChan` is a buffered channel of size 100; if the channel is full notifications will be dropped (non-blocking send).
- If DHT is disabled (`EnableDHT=false`) discovery still works via mDNS for local peers.
- `DiscoveryConfig.Namespace` currently exists in the config struct but the code uses the `DiscoveryNamespace` constant. To make namespace configurable change the code to use `cfg.Namespace` when non-empty.
- `FindPeer` returns an empty `peer.AddrInfo{}` and nil error if DHT is nil and the peer was not found — callers should check `pi.ID` before using the returned value.
- When connecting to bootstrap peers in `initDHT` connection errors to individual peers are logged (WARN) but do not cause the whole initialization to fail.
- `Stop()` closes `peerChan` — consumers of `PeerChan()` must handle channel closure (e.g. a `range` will end).

## Suggested improvements / extensions

- Allow dynamic namespace configuration via `DiscoveryConfig.Namespace` instead of a hard-coded `DiscoveryNamespace`.
- Add callback hooks (listener interface) instead of relying solely on a channel for easier mocking in unit tests.
- Change the policy for sending into `peerChan` (e.g., block with a timeout or increase buffer size) to avoid dropping important notifications.
- Add Prometheus metrics for discovered peer counts, successful/failed connection attempts, and discovery latency.
- Add retry/backoff logic around `host.Connect` to improve resilience against transient network failures.

## Troubleshooting

- No peers discovered:
  - Verify `EnableDHT` / `EnableMDNS` are enabled.
  - If using DHT, verify the bootstrap peers are correct and reachable.
  - Check firewall/network settings to ensure mDNS is allowed within the LAN.
  - Enable DEBUG logging to see discovery attempts and connection errors.

- Connection to a discovered peer fails:
  - Verify `pi.Addrs` contains valid multiaddrs with IP and port.
  - Ensure the remote peer is listening on the advertised address/port.

## Summary

`discovery.go` provides a simple but complete implementation for discovering peers in a P2P network using DHT and mDNS, including automatic connection attempts and a channel-based notification mechanism. The file is suitable as the discovery component of a libp2p-based node. This document describes the public APIs, behavior, caveats, and suggested improvements.

---
