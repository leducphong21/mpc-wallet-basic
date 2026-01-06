# Kiến trúc module `p2p` (mpc-core)

Tài liệu này mô tả kiến trúc tổng thể của module `internal/p2p` trong dự án `mpc-core`. Mục tiêu: cung cấp cái nhìn kiến trúc cho nhà phát triển, cách các thành phần tương tác, luồng dữ liệu, các giao diện công cộng, cấu hình chính, yêu cầu vận hành và hướng mở rộng.

Ngôn ngữ: Tiếng Việt

---

Mục lục
- Tổng quan và phạm vi
- Thành phần chính
- Luồng khởi tạo / lifecycle
- Luồng dữ liệu và kịch bản tương tác (stream & pubsub)
- Giao diện công khai quan trọng (APIs)
- Cấu hình và các tham số vận hành
- Tương tác với các module khác trong repo
- Lưu ý bảo mật, privacy và vận hành
- Testing & observability
- Mở rộng và gợi ý kiến trúc

---

1) Tổng quan và phạm vi

Module `internal/p2p` chịu trách nhiệm mọi thứ liên quan tới mạng P2P của node:
- Khởi tạo libp2p host, quản lý keys và listen addresses.
- Discovery (DHT + mDNS) để phát hiện peer.
- PubSub (GossipSub) để publish/subscribe message theo topic.
- Stream protocol handlers để trao đổi message phân mảnh/định khung (framing) cho các protocol TSS.
- Quản lý metadata node (NodeManager) và điều phối message (MessageManager / host message dispatch).

Tập trung chính: đáng tin cậy, có thể mở rộng, dễ gỡ lỗi trong môi trường LAN và mạng rộng.

2) Thành phần chính (high-level)

- P2P Host (`host.go`)
  - Tạo libp2p host, cấu hình security (Noise/TLS), NAT/relay/hole-punching, stream handlers và network notify.
  - Kết nối tới bootstrap peers.
  - Cung cấp API: SendMessage (stream), BroadcastMessage (pubsub), ConnectToPeer, RegisterHandler...

- Discovery (`discovery.go`)
  - DHT (Kademlia) + RoutingDiscovery: advertise / find peers trong namespace.
  - mDNS: discovery trong LAN.
  - Kênh xuất peers mới (peerChan) để host xử lý hoặc connect.

- PubSub Manager (`pubsub.go`)
  - Wrapper cho GossipSub, quản lý topics, subscriptions và read-loops.
  - Publish/Subscribe API; incoming channel để chuyển message đến host/message manager.
  - Heartbeat topic và session topic dynamic.

- Message Manager (`message.go`)
  - Quản lý session-local message handlers (session queue, MsgChan).
  - API để gửi/broadcast message cho parties hoặc tới một party cụ thể.
  - Route message đến session tương ứng.

- Node Manager (`node.go`)
  - Lưu trữ metadata node (NodeInfo), ánh xạ peer.ID ↔ nodeID, heartbeat, phát event khi node connect/disconnect/updated.

- Types (`pkg/types/types.go`)
  - Kiểu dữ liệu message, node announcement, các MsgType và cấu trúc dữ liệu dùng chung giữa các thành phần.

- CLI/entry (`cmd/node/main.go`)
  - Ví dụ khởi tạo node, tải cấu hình, khởi host, bắt đầu services.

3) Luồng khởi tạo / lifecycle

- Khởi tạo host (NewP2PHost):
  - Load hoặc generate key (Ed25519), parse listen addresses, gọi libp2p.New với các option.
  - Đăng ký stream handlers cho protocol TSS (ví dụ: `/mpc/tss/1.0.0` hoặc `ProtocolKeygen/ProtocolSign`).
  - Tạo PubSub manager; nếu thất bại, host có thể fail (tùy cài đặt).
  - Parse bootstrap peers và tạo Discovery service (khởi DHT nếu bật, kết nối tới bootstrap peers).
  - Tạo NodeManager và MessageManager.

- Start():
  - Connect tới bootstrap peers.
  - Start nodeManager, pubsub, discovery (nếu có).
  - Khởi goroutine: handleMessages (dispatch), handlePubSubMessages (forward), handleDiscoveredPeers (logging/optional connect).

- Stop():
  - Cancel context chung, dừng discovery/pubsub/node manager, đóng host và các kênh, đợi goroutine kết thúc nếu cần.

4) Luồng dữ liệu và kịch bản tương tác

Luồng chính có hai con đường vận chuyển message:
- Stream-based (point-to-point):
  - Khi node A muốn gửi message dạng stream tới node B (ví dụ trong round TSS), A mở stream tới B cho một protocol ID cụ thể, gửi một frame: [len:uint32][payload:JSON].
  - B đọc frame, unmarshal thành `types.P2PMessage`, đẩy vào `p.msgChan` để host dispatch theo `msg.Type`.

- PubSub-based (topic-based, gossip):
  - Publish: sender marshal `types.P2PMessage` JSON, đặt `From` và `Timestamp`, publish lên topic (ví dụ `mpc/broadcast` hoặc `mpc/session/<id>`).
  - Receive: gossipsub deliver message tới subscribers; PubSub manager `readLoop` unmarshal và enqueue vào `incomingChan` (của pubsub), host forward vào `p.msgChan`.

Kịch bản thường gặp:
- Keygen/sign protocol: peer dùng stream cho messages chu kỳ cao-latency hoặc sensitive; hoặc dùng session topic công khai cho group.
- Discovery: DHT quảng bá namespace, tìm peers, pubsub/stream/host decide kết nối.

5) Giao diện công khai quan trọng (APIs)

- P2PHost
  - NewP2PHost(ctx, cfg, nodeID, keyFile) (*P2PHost, error)
  - Start() error, Stop() error
  - ConnectToPeer(addr string) error
  - SendMessage(peerID, protocolID, *types.P2PMessage) error
  - BroadcastMessage(msg *types.P2PMessage) error
  - PublishToTopic(topic string, msg *types.P2PMessage) error
  - RegisterHandler(msgType string, handler MessageHandler)
  - GetConnectedPeers(), GetFullAddrs(), GetPeerByNodeID(nodeID)

- Discovery
  - PeerChan() <-chan peer.AddrInfo
  - GetDHT() *dht.IpfsDHT
  - FindPeer(peer.ID) (peer.AddrInfo, error)

- PubSubManager
  - Subscribe(topic string) error, Unsubscribe(topic string) error
  - Publish(topic string, msg *types.P2PMessage) error
  - IncomingChan() <-chan *types.P2PMessage
  - GetTopicPeers(topic string) []peer.ID

- MessageManager
  - CreateSession(sessionID, type) *SessionMessageHandler
  - SendToSession(sessionID string, msg *types.P2PMessage) bool
  - BroadcastToParties(sessionID string, partyIDs []string, data []byte, round int) error

- NodeManager
  - GetLocalNode(), GetNode(nodeID), UpdateNodeFromAnnouncement(peerID, ann), EventChan()

6) Cấu hình và tham số vận hành (config)

Các tham số quan trọng nằm trong `configs/*.yaml` và `internal/config`:
- Network:
  - ListenAddr, Port
  - KeyFile
  - BootstrapPeers (list of multiaddrs)
- Discovery:
  - EnableDHT (bool), EnableMDNS (bool)
  - Namespace (string, hiện có thể hardcoded)
  - DiscoveryInterval (seconds)
- PubSub:
  - HeartbeatInterval, historyLength, gossip params, queue sizes
- Runtime:
  - msgChan buffer sizes (host, session), heartbeatTimeout (node manager), timeouts for send/receive

Khuyến nghị vận hành:
- Node public: bật DHT + pubsub; cung cấp bootstrap peers ổn định.
- Node trong LAN: bật mDNS, pubsub suffices for discovery.
- Điều chỉnh DiscoveryInterval và PubSub queue sizes cho môi trường production để cân bằng latency vs load.

7) Tương tác với các module khác trong repo

- pkg/types: định nghĩa message shapes, node announcement, các MsgType — mọi thành phần p2p dùng chung.
- internal/api/server.go: có thể expose endpoints để lấy trạng thái p2p (peers, addrs, discovery status).
- cmd/node/main.go: ví dụ khởi tạo node từ config files (configs/node1.yaml ...).

8) Lưu ý bảo mật, privacy và vận hành

- Message authenticity & integrity:
  - GossipSub hỗ trợ message signature policy; vẫn nên xác thực `From` value ứng dụng-level (nodeID) và kiểm tra tính hợp lệ payload.
- Key storage:
  - Private key (Ed25519) hiện lưu file trên disk; môi trường production nên cân nhắc keystore hoặc KMS.
- Exposure via DHT:
  - Quảng bá namespace trên DHT làm node có thể bị phát hiện; chọn namespace phù hợp cho dịch vụ công khai.
- mDNS leaking:
  - mDNS tiết lộ node trong LAN; tránh bật trong môi trường không an toàn.

9) Testing & observability

- Unit tests:
  - Mock `host.Host`, `pubsub.Subscription` để test `handleStream`, `SendMessage`, session routing.
- Integration tests:
  - Khởi nhiều nodes (container/VM) trong cùng mạng để kiểm tra mDNS/pubsub interactions.
  - Khởi cluster nhỏ (3 nodes) với bootstrap peers để thử DHT advertise/find.
- Observability:
  - Logs: structured logs (logrus) cho các event connect/disconnect, message dropped, discovery errors.
  - Metrics: counters for messages_received/dropped, peers_discovered, connect_success/fail, pubsub/topic_peers.

10) Mở rộng & gợi ý kiến trúc

- Make Namespace configurable: dùng DiscoveryConfig.Namespace thay vì hằng cứng.
- Backpressure & reliability:
  - Đổi non-blocking enqueue thành bounded worker pool hoặc retry với backoff.
  - Expose circuit-breaker cho các queues/handlers nếu hệ thống bị overload.
- Pluggable transports:
  - Tách transport layer để hỗ trợ quic/tcp/relayed transports cấu hình runtime.
- Permissioning & ACLs:
  - Thêm optional allowlist/denylist cho peer ids hoặc rate-limit per-peer.
- Metrics & tracing:
  - Thêm OpenTelemetry traces for message flows and PubSub events.

---

11) Sơ đồ kiến trúc (textual)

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

12) Tài liệu tham khảo mã nguồn (vị trí files)

- internal/p2p/host.go
- internal/p2p/discovery.go
- internal/p2p/pubsub.go
- internal/p2p/message.go
- internal/p2p/node.go
- internal/p2p/README.md
- pkg/types/types.go
- cmd/node/main.go

---
