# Tài liệu: internal/p2p/discovery.go

Tài liệu này mô tả chi tiết hoạt động, API, cấu hình và cách sử dụng của file `internal/p2p/discovery.go` (dịch vụ discovery) trong dự án.

Ngôn ngữ: Tiếng Việt

## Tổng quan

`discovery.go` triển khai một dịch vụ phát hiện (discovery) các peer trong mạng P2P bằng hai phương pháp chính:
- DHT (Kademlia DHT) thông qua `go-libp2p-kad-dht` và `RoutingDiscovery`.
- mDNS (phát hiện trong mạng cục bộ) thông qua `go-libp2p` mDNS service.

Mục tiêu: phát hiện peer, cố gắng kết nối tới peer mới, và thông báo các peer mới tìm thấy qua một kênh (channel).

## Hằng số (constants)

- `DiscoveryNamespace` (string): namespace mặc định dùng để quảng bá và tìm peer trong DHT — `"mpc-wallet"`.
- `MDNSServiceTag` (string): tag dịch vụ cho mDNS — `"_mpc-wallet._tcp"`.
- `DiscoveryInterval` (time.Duration): khoảng thời gian giữa các lần tìm kiếm peers trên DHT — mặc định 30s.

Bạn có thể thay đổi các giá trị này nếu muốn sử dụng namespace khác hoặc thay đổi tần suất khám phá.

## Struct chính

- `Discovery`
  - Trường dữ liệu chính:
    - `host host.Host` — host libp2p hiện tại.
    - `ctx context.Context` và `cancel context.CancelFunc` — quản lý vòng đời service.
    - `dht *dht.IpfsDHT` — instance Kademlia DHT (nếu bật).
    - `routingDisc *drouting.RoutingDiscovery` — routing discovery dùng DHT.
    - `mdnsService mdns.Service` — dịch vụ mDNS (nếu bật).
    - `foundPeers map[peer.ID]peer.AddrInfo` — bản đồ peer đã phát hiện.
    - `peersMu sync.RWMutex` — mutex bảo vệ `foundPeers`.
    - `peerChan chan peer.AddrInfo` — kênh buffered (kích thước 100) để thông báo peer mới.
    - `enableDHT, enableMDNS bool` — cờ bật/tắt từng cơ chế discovery.
    - `log *logrus.Entry` — logger.

- `DiscoveryConfig`
  - `EnableDHT bool` — có khởi tạo DHT không.
  - `EnableMDNS bool` — có khởi tạo mDNS không.
  - `BootstrapPeers []peer.AddrInfo` — danh sách bootstrap peers để kết nối khi khởi tạo DHT.
  - `Namespace string` — (không được dùng trực tiếp trong code hiện tại, nhưng có trong config struct để mở rộng).

## Hàm khởi tạo và vòng đời

- `NewDiscovery(ctx context.Context, h host.Host, cfg *DiscoveryConfig) (*Discovery, error)`
  - Tạo đối tượng `Discovery`, khởi tạo các trường, và nếu `EnableDHT` thì gọi `initDHT`, nếu `EnableMDNS` thì gọi `initMDNS`.
  - Lưu ý: nếu `initDHT` trả lỗi thì hàm sẽ huỷ context (cancel) và trả về lỗi.

- `Start() error`
  - Nếu DHT được bật và `routingDisc` khác nil thì khởi chạy goroutine `dhtDiscoveryLoop()`.
  - Không khởi động mDNS ở đây vì `initMDNS` đã gọi khi tạo.

- `Stop() error`
  - Gọi `cancel()` để huỷ context.
  - Đóng dịch vụ mDNS (nếu tồn tại) và đóng DHT (nếu tồn tại), log lỗi nếu có.
  - Đóng `peerChan`.

## Chi tiết triển khai các component

- `initDHT(ctx context.Context, bootstrapPeers []peer.AddrInfo) error`
  - Tạo Kademlia DHT với `dht.Mode(dht.ModeAutoServer)` và `dht.ProtocolPrefix("/mpc-wallet")`.
  - Gọi `Bootstrap(ctx)` để khởi tạo DHT.
  - Kết nối không đồng bộ tới các bootstrap peers (mỗi peer dùng một goroutine, rồi chờ `WaitGroup`).
  - Tạo `RoutingDiscovery` từ instance DHT.

- `initMDNS() error`
  - Tạo mDNS service bằng `mdns.NewMdnsService(d.host, MDNSServiceTag, d)`.
  - Gọi `Start()` trên service; nếu lỗi thì trả về và caller (NewDiscovery) sẽ log và tiếp tục (không fatal).
  - `Discovery` cài đặt `HandlePeerFound` để nhận callback mDNS.

- `dhtDiscoveryLoop()`
  - Gọi `dutil.Advertise` để quảng bá bản thân vào namespace DHT (một lần ban đầu).
  - Tạo ticker với `DiscoveryInterval` để định kỳ gọi `discoverPeers()`.
  - Trước khi vào vòng lặp ticker, gọi `discoverPeers()` một lần ngay lập tức.

- `discoverPeers()`
  - Gọi `routingDisc.FindPeers(d.ctx, DiscoveryNamespace)` để nhận một channel trả về peer.
  - Duyệt các peer trong channel, bỏ qua self và peer không có địa chỉ, rồi gọi `addPeer()`.

- `HandlePeerFound(pi peer.AddrInfo)` (implement `mdns.Notifee`)
  - Bỏ qua self. Gọi `addPeer(pi)` để xử lý peer được phát hiện qua mDNS.

- `addPeer(pi peer.AddrInfo)`
  - Bảo vệ `foundPeers` bằng `peersMu` write lock.
  - Nếu peer chưa tồn tại thì:
    - Ghi log "New peer discovered".
    - Bắt goroutine cố gắng `d.host.Connect(d.ctx, pi)` để kết nối tới peer.
    - Gửi `pi` vào `peerChan` (non-blocking, nếu đầy thì drop).

## API công khai (exported methods)

- `GetDiscoveredPeers() []peer.AddrInfo` — trả về danh sách snapshot của các peer đã phát hiện (copy từ map).
- `PeerChan() <-chan peer.AddrInfo` — trả về channel để lắng nghe peer mới (read-only).
- `GetDHT() *dht.IpfsDHT` — trả về instance DHT (có thể nil nếu DHT chưa bật).
- `FindPeer(peerID peer.ID) (peer.AddrInfo, error)` — nếu DHT bật thì gọi `d.dht.FindPeer`, nếu không thì tìm trong `foundPeers` map.

## Mẫu sử dụng (ví dụ)

1) Khởi tạo và khởi động discovery với cả DHT và mDNS:

```go
cfg := &p2p.DiscoveryConfig{
    EnableDHT: true,
    EnableMDNS: true,
    BootstrapPeers: []peer.AddrInfo{ /* ... */ },
}
discovery, err := p2p.NewDiscovery(ctx, host, cfg)
if err != nil {
    // xử lý lỗi
}
if err := discovery.Start(); err != nil {
    // xử lý lỗi
}

// Lắng nghe peer mới
go func() {
    for pi := range discovery.PeerChan() {
        // xử lý peer mới
    }
}()

// Khi tắt
_ = discovery.Stop()
```

2) Tìm peer cụ thể:

```go
pi, err := discovery.FindPeer(somePeerID)
if err != nil {
    // xử lý lỗi
}
// nếu pi.ID != "" thì có peer
```

## Lưu ý kỹ thuật & edge cases

- Thread-safety: `foundPeers` được bảo vệ bởi `peersMu` (RWMutex). `peerChan` là buffered channel có kích thước 100; nếu kênh đầy thì thông báo peer mới sẽ bị drop (non-blocking send).
- Nếu DHT không bật (`EnableDHT=false`) thì discovery vẫn có thể dùng mDNS để tìm peer nội bộ.
- `DiscoveryConfig.Namespace` hiện nằm trong struct nhưng code hiện tại dùng hằng `DiscoveryNamespace` cố định. Nếu muốn tùy biến namespace, bạn có thể chỉnh lại code để dùng `cfg.Namespace` khi không rỗng.
- `FindPeer` khi DHT nil sẽ trả `peer.AddrInfo{}` và nil error nếu không tìm thấy; caller nên kiểm tra `pi.ID` trước khi sử dụng.
- Khi `initDHT` kết nối bootstrap peers, lỗi kết nối với từng peer sẽ chỉ được log (WARN) chứ không fail toàn bộ khởi tạo.
- `Stop()` đóng `peerChan` — lưu ý: goroutine nào đọc `PeerChan()` cần xử lý việc channel đóng (range sẽ kết thúc).

## Gợi ý mở rộng / cải thiện

- Cho phép cấu hình namespace động bằng `DiscoveryConfig.Namespace` và sử dụng giá trị đó thay vì hằng cứng `DiscoveryNamespace`.
- Thêm hook callback (listener) thay vì chỉ dùng channel, để dễ mock trong unit test.
- Thay đổi chính sách gửi vào `peerChan` (ví dụ: block với timeout hoặc tăng kích thước buffer) để tránh drop thông báo quan trọng.
- Thêm chỉ số (metrics) cho số lượng peer được phát hiện, số kết nối thành công/thất bại, để quan sát hoạt động network.

## Gỡ lỗi nhanh (troubleshooting)

- Không thấy peer nào:
  - Kiểm tra `EnableDHT`/`EnableMDNS` đã bật.
  - Nếu dùng DHT, kiểm tra bootstrap peers có đúng và reachable không.
  - Kiểm tra firewall / network để đảm bảo mDNS hoạt động trong LAN.
  - Bật log level DEBUG để xem chi tiết vòng tìm kiếm và các lỗi kết nối.

- Kết nối tới peer thất bại:
  - Kiểm tra `pi.Addrs` có chứa địa chỉ hợp lệ không.
  - Đảm bảo peer đó đang lắng nghe trên địa chỉ tương ứng.

## Tóm tắt

`discovery.go` cung cấp một implementation đơn giản nhưng đầy đủ cho việc phát hiện peer trong mạng P2P bằng DHT và mDNS, kèm theo cơ chế kết nối tự động và kênh thông báo peer mới. File thích hợp để dùng làm thành phần discovery trong một node libp2p. Tài liệu này mô tả các API, hành vi, lưu ý và gợi ý cải tiến.

----
