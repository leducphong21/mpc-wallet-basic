# Tài liệu: internal/p2p/host.go

Tài liệu này mô tả chi tiết file `internal/p2p/host.go` trong dự án (bằng tiếng Việt). Nội dung bao gồm: mục đích, cấu trúc, API công khai, luồng hoạt động chính, ví dụ sử dụng, lưu ý concurrency, một số tình huống gỡ lỗi và đề xuất cải tiến.

## Tổng quan

`host.go` triển khai `P2PHost` — thành phần lõi của tầng mạng P2P trong dự án. `P2PHost` tích hợp các phần sau:
- Libp2p `host.Host` (node P2P thực tế)
- Discovery (DHT + mDNS)
- PubSub manager (GossipSub wrapper)
- NodeManager (quản lý metadata node)

Nhiệm vụ chính của `P2PHost`:
- Khởi tạo libp2p host với các tuỳ chọn bảo mật/relay/NAT.
- Tạo/khởi động các thành phần con (Discovery, PubSub, NodeManager).
- Cung cấp API gửi/nhận message (stream-based & pubsub), connect tới bootstrap peers.
- Đăng ký handler và điều phối message đến các handler tương ứng.
- Quản lý danh sách peer kết nối nội bộ và phản hồi các sự kiện kết nối/đứt kết nối.

File này cũng chứa một số hàm tiện ích: nạp/sinh khoá (Ed25519), đọc/ghi độ dài message (uint32), và helpers để build địa chỉ P2P đầy đủ.

## Hằng số

- `ProtocolTSS`, `ProtocolKeygen`, `ProtocolSign` — ID các protocol stream được host lắng nghe.

## Struct chính: `P2PHost`

Các trường quan trọng:
- `host host.Host` — instance libp2p.
- `ctx context.Context`, `cancel context.CancelFunc` — quản lý vòng đời và huỷ các goroutine.
- `cfg *config.P2PConfig` — cấu hình P2P (listen address, port, bootstrap peers, ...).
- `nodeID string` — id tầng ứng dụng (không phải peer.ID).

Thành phần con:
- `discovery *Discovery` — service discovery (có thể nil nếu khởi tạo thất bại).
- `pubsub *PubSubManager` — quản lý pubsub (GossipSub).
- `nodeManager *NodeManager` — quản lý metadata node.

Xử lý message:
- `msgHandlers map[string]MessageHandler` — map từ message type đến handler.
- `msgChan chan *types.P2PMessage` — kênh trung tâm để nhận message từ stream và pubsub.

Peer cache:
- `peers map[peer.ID]*PeerInfo` — cache các peer đã kết nối (cập nhật ở onPeerConnected / onPeerDisconnected).
- `peersMu sync.RWMutex` — bảo vệ `peers`.

Logger: `log *logrus.Entry`.

## Khởi tạo: `NewP2PHost(ctx, cfg, nodeID, keyFile)`

Luồng chính:
1. Tải hoặc sinh private key bằng `loadOrGenerateKey(keyFile)` (Ed25519) và lưu vào file nếu mới tạo.
2. Tạo multiaddr lắng nghe từ `cfg.ListenAddr`/`cfg.Port`.
3. Tạo libp2p host bằng `libp2p.New(...)` với các option: Identity, ListenAddrs, Security (TLS + Noise), relay, NATPortMap, HolePunching.
4. Tạo `P2PHost` object và khởi tạo kênh/structs (msgHandlers, msgChan buffer 1000, peers map).
5. Đăng ký stream handlers cho các protocol: `ProtocolTSS`, `ProtocolKeygen`, `ProtocolSign`.
6. Đăng ký network notify callbacks (ConnectedF, DisconnectedF) trỏ đến onPeerConnected/onPeerDisconnected.
7. Khởi tạo `NodeManager`.
8. Khởi tạo `PubSubManager` (và nếu thất bại, đóng host và trả lỗi).
9. Parse bootstrap peers từ cấu hình và tạo `Discovery` service (DHT/mDNS). Nếu discovery khởi tạo thất bại, `P2PHost` vẫn trả về instance nhưng discovery có thể nil.

Kết quả: trả về `*P2PHost` đã sẵn sàng để Start.

## Start / Stop

- `Start()`:
  - Kết nối tới bootstrap peers (gọi `ConnectToPeer` theo danh sách cfg).
  - Khởi `NodeManager.Start()`.
  - Khởi `pubsub.Start()`.
  - Nếu discovery không nil thì khởi discovery.
  - Khởi 3 goroutine chính:
    - `handleMessages()` — đọc message từ `msgChan` và dispatch tới handler tương ứng.
    - `handlePubSubMessages()` — đọc message từ `pubsub.IncomingChan()` và chuyển sang `msgChan`.
    - `handleDiscoveredPeers()` — đọc peer từ discovery.PeerChan() (nếu discovery bật).

- `Stop()`:
  - Gọi `p.cancel()` để huỷ context.
  - Dừng discovery/pubsub/nodeManager nếu tồn tại (gọi Stop() và log lỗi nếu có).
  - Đóng `msgChan`.
  - Đóng libp2p host (`p.host.Close()`).

Lưu ý: `Stop()` cố gắng dọn dẹp các thành phần con; caller nên chờ hoàn tất nếu cần đảm bảo teardown sạch.

## API gửi/kết nối

- `ConnectToPeer(addrStr string) error`:
  - Parse multiaddr, chuyển thành `peer.AddrInfo` và gọi `p.host.Connect(p.ctx, peerInfo)`.
  - Log kết quả.

- `SendMessage(peerID peer.ID, protocolID string, msg *types.P2PMessage) error`:
  - Tạo stream tới peer với `p.host.NewStream` cho `protocolID`.
  - Marshal message JSON.
  - Ghi length (uint32 big-endian) rồi write payload — sử dụng `writeUint32`/`readUint32` để thực hiện framing.
  - Đóng stream và trả lỗi nếu có.

- `BroadcastMessage(msg *types.P2PMessage) error`:
  - Wrapper gọi `p.pubsub.Publish(TopicBroadcast, msg)` (sử dụng PubSub manager).

- `PublishToTopic(topic string, msg *types.P2PMessage) error`:
  - Gọi `p.pubsub.Publish(topic, msg)`.

- `RegisterHandler(msgType string, handler MessageHandler)`:
  - Ghi handler vào `p.msgHandlers` để xử lý trong `handleMessages()`.

- Các getters: `GetPeerID()`, `GetNodeID()`, `GetAddrs()`, `GetFullAddrs()`, `GetConnectedPeers()`, `GetPeerByNodeID()`.

## Xử lý stream đến: `handleStream` và `handleTSS/Keygen/Sign`

- `handleStream(stream, protocolType)` làm:
  - Đọc uint32 length, sau đó đọc payload đúng length.
  - Unmarshal payload JSON thành `types.P2PMessage`.
  - Log thông tin message (protocol, type, from, to, session, round, data_len).
  - Gửi message vào `p.msgChan` (non-blocking send với select cho case `<-p.ctx.Done()` để trả về khi context huỷ).

- `handleTSSStream`, `handleKeygenStream`, `handleSignStream` chỉ gọi `handleStream` với `protocolType` tương ứng.

Ghi chú: framing bằng length trước payload cho phép đọc chính xác dữ liệu qua stream TCP-like.

## Vòng dispatch message: `handleMessages` và `handlePubSubMessages`

- `handleMessages()` lắng nghe `p.msgChan` và cho mỗi message thực hiện:
  - Log level Info với thông tin message.
  - Tra map `p.msgHandlers[msg.Type]` và gọi handler nếu tồn tại; log lỗi nếu handler trả về lỗi.
  - Nếu handler không đăng ký, log thông tin.

- `handlePubSubMessages()` đọc từ `p.pubsub.IncomingChan()` (nếu pubsub không nil) và forward message vào `p.msgChan`.
  - Nếu `p.msgChan` nhận được message, ghi log "Forwarded pubsub message"; nếu context huỷ thì return.

Lưu ý: cả hai vòng đều chạy liên tục và rely vào context để dừng.

## Xử lý peer discovered: `handleDiscoveredPeers` và peer events

- `handleDiscoveredPeers()` đọc từ `p.discovery.PeerChan()` và log peer discovered (peer.ID, addrs). Hiện tại không tự động connect — chỉ log.

- Mạng libp2p gọi callback ConnectedF/DisconnectedF đã đăng ký tại khởi tạo:
  - `onPeerConnected(peerID)` cập nhật `p.peers` (lock), lấy addrs từ peerstore, set Status và LastSeen, log.
  - `onPeerDisconnected(peerID)` xóa entry khỏi `p.peers` và log.

## Utils: key management + framing

- `loadOrGenerateKey(keyFile string) (crypto.PrivKey, error)`:
  - Nếu `keyFile` tồn tại: đọc bytes và `crypto.UnmarshalPrivateKey`.
  - Nếu không tồn tại: `crypto.GenerateKeyPairWithReader(crypto.Ed25519, 2048, rand.Reader)`, `crypto.MarshalPrivateKey` và lưu file với mode 0600.
  - Trả về private key để dùng làm Identity cho host.

- `writeUint32(w io.Writer, n uint32) error` và `readUint32(r io.Reader) (uint32, error)`
  - Hai hàm hỗ trợ framing: ghi/đọc 4 byte big-endian cho chiều dài payload.

## Concurrency và resource considerations

- Context: `p.ctx` và `p.cancel` dùng để huỷ mọi goroutine do host khởi tạo. Đảm bảo `Stop()` gọi `p.cancel()` trước khi đóng host.
- Channels: `msgChan` có buffer 1000; tùy workload, buffer này có thể cần tăng/giảm để tránh drop hoặc OOM.
- Peers map protected bằng `peersMu` (RWMutex) để truy cập an toàn từ nhiều goroutine.
- Khi tạo PubSub/Discovery/NodeManager: nếu một component khởi tạo thất bại, `NewP2PHost` cố gắng đóng host và trả lỗi (với PubSub), hoặc log và tiếp tục (với Discovery) — caller cần biết trạng thái từng component.
- `SendMessage` mở stream, ghi dữ liệu rồi đóng stream. Đảm bảo stream được đóng trong defer để tránh leak socket.

## Edge cases / Lỗi thường gặp

- Key file: nếu quyền file không đúng (không thể ghi) thì sinh khoá sẽ fail khi ghi file. Kiểm tra quyền trước khi khởi động.
- Port/Listen errors: nếu `cfg.ListenAddr`/`cfg.Port` bị chiếm dụng hoặc sai định dạng, host creation sẽ fail.
- PubSub khởi tạo thất bại: `NewP2PHost` sẽ đóng host và trả lỗi — kiểm tra logger để xác định nguyên nhân (ví dụ dependency libp2p thiếu, hoặc cấu hình pubsub không hợp lệ).
- Discovery nil: nếu discovery khởi tạo thất bại, `handleDiscoveredPeers` và các behavior dựa vào discovery không chạy; code log cảnh báo nhưng host vẫn hoạt động.
- Channel blocking: nếu consumer `msgChan` quá chậm, kênh có thể đầy và producer (handleStream) sẽ block tại select (chọn case msgChan <- &msg hoặc <-ctx.Done()). Hiện select chỉ có hai case; trường hợp kênh đầy thì select block cho đến khi ctx.Done() hoặc chỗ nhận rảnh. Để tránh block dài, có thể sửa thành non-blocking send kèm retry/queue.

## Ví dụ sử dụng (ngắn)

Khởi tạo và chạy host:

```go
cfg := config.LoadP2PConfigFromFile("configs/node1.yaml")
host, err := p2p.NewP2PHost(context.Background(), cfg, "node-1", "./p2pkey")
if err != nil {
    log.Fatal(err)
}

if err := host.Start(); err != nil {
    log.Fatal(err)
}

defer host.Stop()

// Đăng handler cho message type
host.RegisterHandler("keygen_round", func(msg *types.P2PMessage) error {
    // xử lý message
    return nil
})

// Kết nối tới peer cụ thể
_ = host.ConnectToPeer("/ip4/1.2.3.4/tcp/4001/p2p/Qm...")

// Gửi message qua stream
_ = host.SendMessage(remotePeerID, p2p.ProtocolKeygen, &types.P2PMessage{Type: MsgTypeKeygenRound, Data: payload})

// Publish broadcast
_ = host.BroadcastMessage(&types.P2PMessage{Type: "broadcast", Data: payload})
```

## Gỡ lỗi (Troubleshooting)

- Nếu host không khởi động:
  - Kiểm tra lỗi trả về từ `NewP2PHost` (thường chứa nguyên nhân: key load, multiaddr parse, libp2p.New error, pubsub init error).
- Nếu không thấy peer mặc dù bootstrap có trong cấu hình:
  - Kiểm tra `ConnectToPeer` lỗi kết nối (firewall, NAT, port closed).
  - Kiểm tra full addrs (`GetFullAddrs()`) để xác thực node đang lắng nghe trên địa chỉ mong muốn.
- Nếu message không tới tay handler:
  - Kiểm tra `msgHandlers` đã Register đúng type chưa.
  - Kiểm tra `msgChan` có bị block hay không (consumer xử lý kịp không?).
- Nếu discovery không trả peer:
  - Kiểm tra bootstrap peers trong cấu hình và log của Discovery (DHT bootstrap, mDNS availability).

## Gợi ý cải tiến

- Tách rõ ràng lifecycle quản lý các component: nếu một component (như Discovery) khởi tạo thất bại, có thể expose trạng thái component qua `P2PHost` để caller xử lý.
- Xử lý backpressure: thay vì block khi gửi vào `msgChan`, gửi non-blocking với retry/backoff hoặc cung cấp metrics + circuit-breaker.
- Thêm cấu hình cho kích thước `msgChan` và các timeout stream.
- Bảo mật key file: hỗ trợ lưu khoá trong keystore hoặc env var thay vì file plaintext nếu môi trường yêu cầu.

---