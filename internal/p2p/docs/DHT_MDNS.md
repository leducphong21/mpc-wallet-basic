# DHT and mDNS in `internal/p2p/discovery.go`

This document describes how two discovery mechanisms — Kademlia DHT and mDNS — are implemented and behave in `internal/p2p/discovery.go`. The goal is to provide technical context for maintenance, configuration, debugging, and extension.

Language: English (translation of the original Vietnamese document).

---

## 1. Overview

The project's discovery subsystem uses two concurrent mechanisms to find peers:

- DHT (Kademlia) for wide-area, distributed discovery using `go-libp2p-kad-dht` and the routing discovery helper.
- mDNS for local network (LAN) discovery using libp2p's mDNS implementation.

Advantages:
- DHT: wide reach, not limited to LAN; suitable for public nodes and bootstrap discovery.
- mDNS: fast in LAN environments and requires no bootstrap configuration.

Limitations:
- DHT requires bootstrap peers to join the DHT routing mesh and has higher resource cost (routing table maintenance, RPCs).
- mDNS only works on the local network and can be blocked by firewalls or network isolation.

---

## 2. Libraries and primary APIs used

- github.com/libp2p/go-libp2p-kad-dht — Kademlia DHT (IpfsDHT)
- github.com/libp2p/go-libp2p/p2p/discovery/routing — `RoutingDiscovery` to find peers via DHT
- github.com/libp2p/go-libp2p/p2p/discovery/util — `dutil.Advertise` for advertising a service namespace
- github.com/libp2p/go-libp2p/p2p/discovery/mdns — mDNS local discovery implementation

Logging: `github.com/sirupsen/logrus` is typically used to record discovery events and connection errors.

> Note: actual import aliases in code may use short names (for example `drouting`, `dutil`, `mdns`).

---

## 3. DHT — how it works in the code

Purpose: advertise the node under a namespace and discover other peers advertising the same namespace.

Initialization flow:
1. When `Discovery` is created with `EnableDHT=true`, `initDHT` is invoked.
2. The code calls `dht.New(...)` with options such as:
   - `dht.Mode(dht.ModeAutoServer)` — allow the node to run as a server if appropriate.
   - `dht.ProtocolPrefix("/mpc-wallet")` — set a protocol prefix to isolate DHT entries for this project.
3. `Bootstrap(ctx)` is called on the DHT instance to populate routing tables and start background tasks.
4. The code attempts to connect to any configured `BootstrapPeers` asynchronously; errors on individual connections are logged but don't abort initialization.
5. A `RoutingDiscovery` is created from the DHT instance: `drouting.NewRoutingDiscovery(kademliaDHT)`.

Advertising and finding peers:
- Advertising: the code calls `dutil.Advertise(d.ctx, d.routingDisc, DiscoveryNamespace)` (typically once at startup) to register the node in the namespace.
- Finding (periodic): a goroutine (`dhtDiscoveryLoop`) runs on a ticker (default 30s) and calls `routingDisc.FindPeers(ctx, DiscoveryNamespace)`. `FindPeers` returns a channel of `peer.AddrInfo`.

Handling peers returned by `FindPeers`:
- The code ignores self (compare `peer.ID` with `host.ID()`).
- Peers without addresses (empty `pi.Addrs`) are skipped.
- For a valid peer, `addPeer(pi)` is called which deduplicates via `foundPeers`, launches an async `host.Connect`, and attempts to send `pi` on `peerChan` (a buffered, non-blocking send — dropped if the buffer is full).

Notes and edge cases:
- If DHT cannot be initialized, `routingDisc` will be `nil` and the discovery loop will not run.
- `FindPeers` may return duplicate peers repeatedly — `foundPeers` is used to dedupe.
- Connections to discovered peers can fail; the code logs connection errors and continues.
- Advertising in the DHT does not guarantee immediate visibility to other nodes; propagation and multiple query rounds may be required.

---

## 4. mDNS — how it works in the code

Purpose: quickly discover peers on the same local network without bootstrap configuration.

Initialization flow:
1. When `EnableMDNS=true`, `initMDNS` is called from `NewDiscovery`.
2. An mDNS service is created: `mdns.NewMdnsService(d.host, MDNSServiceTag, d)` where `d` is a notifee implementing `HandlePeerFound`, and `MDNSServiceTag` is typically `_mpc-wallet._tcp`.
3. The code calls `service.Start()` to begin advertising and listening for mDNS records.

Callback mechanics:
- `Discovery` implements the mDNS notifee interface with a method `HandlePeerFound(pi peer.AddrInfo)`.
- When mDNS detects a peer, `HandlePeerFound` is called; the implementation ignores self and calls `addPeer(pi)` to dedupe, attempt connection, and send the peer to `peerChan` similarly to DHT handling.

Notes and edge cases:
- mDNS only works in a local broadcast domain; nodes on different subnets, container networks, or VPNs may not see each other.
- mDNS uses multicast and can be blocked by firewall rules. On Windows, ensure multicast is allowed for the interface used by the process.
- mDNS is fast but ephemeral: it announces presence quickly, but absence is also detected quickly. DHT can provide a more durable presence (depending on propagation and bootstrap behavior).

---

## 5. Relevant configuration (`DiscoveryConfig`)

- EnableDHT (bool): enable or disable DHT
- EnableMDNS (bool): enable or disable mDNS
- BootstrapPeers ([]peer.AddrInfo): list of peers to connect to when initializing the DHT
- Namespace (string): the discovery namespace (code uses `DiscoveryNamespace` constant by default; this could be configurable)

Example configuration (YAML):

```yaml
# node1.yaml (example)
discovery:
  enableDHT: true
  enableMDNS: true
  bootstrapPeers:
    - "/ip4/1.2.3.4/tcp/4001/p2p/QmBootstrap..."
  namespace: "mpc-wallet"
```

---

## 6. Runtime behavior and operational recommendations

- For public-facing nodes in mixed LAN+Internet environments, it's usually beneficial to enable both DHT and mDNS.
- For nodes that only operate within a LAN, you can disable DHT to reduce resource usage.
- Provide at least 2–3 stable bootstrap peers to speed DHT convergence.
- Tune `DiscoveryInterval` according to your needs (increase to reduce DHT traffic in production, decrease for faster discovery in dev).

---

## 7. Troubleshooting

DHT cannot find peers or fails to bootstrap:
- Verify that `BootstrapPeers` are correct and reachable (ping or TCP/connect test).
- Check the logs from `initDHT` and bootstrap connection attempts — individual connection failures are logged.
- Ensure dependencies are present (`go mod tidy`) if build errors mention missing libp2p imports.

mDNS does not find peers on LAN:
- Verify firewall rules allow multicast/UDP.
- Verify the machine's network interface used by the process is on the same broadcast domain as peers (container/VM isolation can prevent discovery).
- Use packet capture tools (tcpdump/wireshark) to check mDNS packets (UDP/5353) are being sent/received.

Connection to discovered peer fails after discovery:
- Validate `pi.Addrs` contains valid multiaddrs with IP and port.
- Ensure the remote peer is actually listening on the advertised address and port.

---

## 8. Tuning and suggested improvements

- Adjust `DiscoveryInterval` to match production needs (for example 60s in production, 10s in development).
- Make the discovery namespace configurable (`DiscoveryConfig.Namespace`) to support multi-service scenarios instead of a hard-coded constant.
- Instead of outright dropping messages when doing non-blocking sends into `peerChan`, consider a strategy with a short timeout or a small bounded queue with backpressure to avoid losing important notifications.
- Add Prometheus metrics for: DHT/mDNS discovered peer counts, connect success/failure rates, and discovery latency.
- Implement retry/backoff for `host.Connect` to improve resilience to flaky peers.

---

## 9. Testing

- Unit tests: mock `host.Host` to verify `addPeer` stores found peers, sends to the channel, and calls `host.Connect`.
- Integration (local): run two nodes on the same host or container network with mDNS enabled to validate `HandlePeerFound` is invoked and a connection is established.
- Integration (DHT): start a small cluster of 3 nodes (one acting as a bootstrap) and verify `Advertise` + `FindPeers` behavior.

---

## 10. Security & privacy

- Advertising on a public DHT makes the node discoverable by others if the namespace is shared publicly. Only advertise publicly for services you intend to expose.
- mDNS announces presence on the LAN — if the environment is not trusted, consider disabling mDNS.

---

## 11. Quick references

- go-libp2p-kad-dht: https://github.com/libp2p/go-libp2p-kad-dht
- libp2p discovery (routing/mdns): https://github.com/libp2p/go-libp2p
- mDNS multicast: RFC 6762

---
