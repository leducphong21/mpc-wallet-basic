# DHT và mDNS trong `internal/p2p/discovery.go`

Tài liệu này mô tả chi tiết cách hai cơ chế discovery — Kademlia DHT và mDNS — được triển khai và hành xử trong file `internal/p2p/discovery.go` của dự án. Mục tiêu là cung cấp ngữ cảnh kỹ thuật để bảo trì, cấu hình, gỡ lỗi và mở rộng.

Ngôn ngữ: Tiếng Việt

---

## 1. Tổng quan

Discovery trong dự án sử dụng hai kênh song song để phát hiện peer:
- DHT (Kademlia) cho discovery phân tán trên Internet hoặc mạng rộng, dựa trên `go-libp2p-kad-dht` và module routing discovery.
- mDNS cho discovery trong mạng cục bộ (LAN), dựa trên `go-libp2p` mDNS service.

Ưu điểm:
- DHT: có phạm vi rộng, không phụ thuộc LAN; thích hợp cho node public và bootstrap.
- mDNS: nhanh trong LAN, không cần cấu hình bootstrap.

Hạn chế:
- DHT cần bootstrap peers để kết nối vào lưới; chi phí tài nguyên hơi cao hơn (routing table, RPC).
- mDNS chỉ hoạt động trong mạng cục bộ (LAN) và có thể bị chặn bởi firewall.

---

## 2. Thư viện và API chính được dùng

- github.com/libp2p/go-libp2p-kad-dht — triển khai Kademlia DHT (IpfsDHT)
- github.com/libp2p/go-libp2p/p2p/discovery/routing — `RoutingDiscovery` để tìm peer dựa trên DHT
- github.com/libp2p/go-libp2p/p2p/discovery/util — `dutil.Advertise` để quảng bá service namespace
- github.com/libp2p/go-libp2p/p2p/discovery/mdns — triển khai mDNS local discovery

Logger: `github.com/sirupsen/logrus` (dùng để log các sự kiện discovery, lỗi kết nối, v.v.)

> Lưu ý: tên chính xác của API ở code có thể là alias import (ví dụ `drouting`, `dutil`, `mdns`).

---

## 3. DHT — cách hoạt động trong code

Mục đích: quảng bá node vào một namespace và tìm các peer khác quảng bá cùng namespace.

Luồng khởi tạo:
1. Khi `Discovery` được tạo với `EnableDHT=true`, hàm `initDHT` được gọi.
2. `dht.New(...)` được gọi với các tuỳ chọn:
   - `dht.Mode(dht.ModeAutoServer)` — cho phép node chạy ở chế độ server nếu có đủ điều kiện.
   - `dht.ProtocolPrefix("/mpc-wallet")` — đặt tiền tố protocol để tách namespace DHT (project-specific).
3. Gọi `Bootstrap(ctx)` trên DHT instance để khởi động routing table và background processes.
4. Kết nối tới danh sách `BootstrapPeers` nếu có (mỗi peer được kết nối bất đồng bộ; lỗi mỗi kết nối chỉ được log chứ không fail toàn bộ quá trình).
5. Tạo `RoutingDiscovery` từ instance DHT: `drouting.NewRoutingDiscovery(kademliaDHT)`.

Quảng bá và tìm kiếm:
- Quảng bá: `dutil.Advertise(d.ctx, d.routingDisc, DiscoveryNamespace)` được gọi (thường 1 lần khi khởi chạy) để đăng kí node vào namespace (ký hiệu là service record trong DHT).
- Tìm kiếm (periodic): Có goroutine `dhtDiscoveryLoop` với ticker (mặc định 30s) gọi `routingDisc.FindPeers(ctx, DiscoveryNamespace)`. `FindPeers` trả về channel của `peer.AddrInfo`.

Xử lý peer trả về từ `FindPeers`:
- Bỏ qua chính node (so sánh peer.ID với host.ID()).
- Bỏ qua peer không có địa chỉ (pi.Addrs == 0).
- Với peer hợp lệ, gọi `addPeer(pi)` để lưu vào map `foundPeers`, khởi cố gắng kết nối dạng async `host.Connect` và gửi `pi` vào `peerChan` (kênh buffer, non-blocking send — nếu đầy thì drop).

Ghi chú và edge cases:
- Nếu DHT không khởi tạo được thì `routingDisc` sẽ nil; vòng tìm kiếm sẽ không chạy.
- `FindPeers` có thể trả về peer trùng lặp nhiều lần — `foundPeers` map dùng để dedupe.
- Kết nối đến peer có thể thất bại; code chỉ log lỗi và tiếp tục.
- Quảng bá bằng DHT không đồng nghĩa peer khác sẽ ngay lập tức nhìn thấy node; có thể có độ trễ (propagation) và cần nhiều vòng tìm kiếm.

---

## 4. mDNS — cách hoạt động trong code

Mục đích: phát hiện nhanh các peer trong cùng mạng cục bộ (LAN) mà không cần bootstrap.

Luồng khởi tạo:
1. Khi `EnableMDNS=true`, hàm `initMDNS` được gọi trong `NewDiscovery`.
2. Tạo service mDNS: `mdns.NewMdnsService(d.host, MDNSServiceTag, d)` — `d` ở đây là notifee (cài `HandlePeerFound`), `MDNSServiceTag` mặc định `_mpc-wallet._tcp`.
3. Gọi `service.Start()` để bắt đầu broadcast/listen mDNS.

Callback:
- `Discovery` thực thi interface `mdns.Notifee` (hoặc tương tự) bằng method `HandlePeerFound(pi peer.AddrInfo)`.
- Khi mDNS tìm thấy peer, `HandlePeerFound` được gọi, code sẽ bỏ qua self và gọi `addPeer(pi)` để xử lý tương tự như DHT (lưu, cố gắng kết nối, gửi kênh).

Ghi chú và edge cases:
- mDNS chỉ hoạt động trong mạng cục bộ; nếu node ở nhiều mạng (ví dụ container mạng riêng, VPN) mDNS có thể không thấy peer.
- mDNS phụ thuộc multicast — firewall có thể chặn. Trên Windows, cần đảm bảo firewall cho phép multicast trên interface.
- mDNS là discovery nhanh nhưng không bền: khi peer offline, mDNS sẽ dừng báo; DHT có thể cung cấp tính liên tục hơn (tùy propagation).

---

## 5. Cấu hình liên quan (từ `DiscoveryConfig`)

- EnableDHT (bool): bật/tắt DHT.
- EnableMDNS (bool): bật/tắt mDNS.
- BootstrapPeers ([]peer.AddrInfo): danh sách peer để kết nối khi khởi tạo DHT.
- Namespace (string): hiện tại code dùng hằng `DiscoveryNamespace` mặc định; có thể mở rộng để dùng `cfg.Namespace`.

Ví dụ cấu hình:

```yaml
# node1.yaml (ví dụ)
discovery:
  enableDHT: true
  enableMDNS: true
  bootstrapPeers:
    - "/ip4/1.2.3.4/tcp/4001/p2p/QmBootstrap..."
  namespace: "mpc-wallet"
```

---

## 6. Hành vi runtime và khuyến cáo vận hành

- Khởi chạy: tốt nhất bật cả DHT và mDNS cho node public trong mạng hỗn hợp LAN+Internet.
- Nếu node chỉ chạy trong LAN, có thể tắt DHT để giảm overhead.
- Cân nhắc cung cấp ít nhất 2-3 bootstrap peers ổn định để DHT converges nhanh.
- Tăng `DiscoveryInterval` nếu muốn giảm lượng tra cứu DHT (giảm traffic), hoặc giảm nếu muốn phát hiện nhanh.

---

## 7. Gỡ lỗi (troubleshooting)

DHT không thấy peer hoặc không bootstrap được:
- Kiểm tra `BootstrapPeers` có đúng và reachable không (ping/tcp check).
- Kiểm tra log khi `initDHT` và khi kết nối bootstrap (code sẽ log lỗi từng kết nối).
- Chạy `go mod tidy` để đảm bảo các dependency được tải (nếu build lỗi liên quan import libp2p).

mDNS không tìm thấy peer trong LAN:
- Kiểm tra firewall cho multicast/UDP.
- Kiểm tra interface network mà process sử dụng (container/VM có thể bị isolate).
- Dùng tcpdump/wireshark để kiểm tra gói mDNS (UDP/5353) có gửi/nhận không.

Kết nối tới peer thất bại sau khi discovered:
- Kiểm tra `pi.Addrs` (peer.AddrInfo) có địa chỉ hợp lệ (IP + port).
- Đảm bảo peer remote thực sự đang lắng nghe trên port đó.

---

## 8. Tuning và cải tiến đề xuất

- Đổi `DiscoveryInterval` theo nhu cầu (ví dụ 60s cho production, 10s cho dev).
- Sử dụng `DiscoveryConfig.Namespace` thay vì hằng cứng để hỗ trợ multi-service.
- Thay vì gửi non-blocking vào `peerChan`, có thể sử dụng strategy với timeout hoặc queue có backpressure để tránh mất thông báo quan trọng.
- Thêm metrics (Prometheus) cho: số peer discovered (DHT/mDNS), connect success/failure, latency tìm kiếm.
- Thêm retry/backoff cho `host.Connect` để cải thiện kết nối với peer chập chờn.

---

## 9. Testing

- Unit test: mock `host.Host` để kiểm tra `addPeer` lưu đúng, gửi kênh và gọi `host.Connect`.
- Integration test (local): khởi hai node trong LAN (máy hoặc container trên cùng network) với mDNS bật để xác nhận `HandlePeerFound` gọi và kết nối thành công.
- Integration test (DHT): có thể khởi nhỏ cluster gồm 3 node với một node làm bootstrap và kiểm tra `Advertise` + `FindPeers` hoạt động.

---

## 10. Bảo mật & privacy

- Quảng bá trên DHT làm cho node dễ bị phát hiện công khai nếu namespace chung. Chỉ sử dụng namespace chung cho dịch vụ bạn muốn công khai.
- mDNS tiết lộ node trong LAN — nếu môi trường không an toàn, cân nhắc tắt.

---

## 11. Tài liệu tham khảo nhanh

- go-libp2p-kad-dht: https://github.com/libp2p/go-libp2p-kad-dht
- libp2p discovery (routing/mdns): https://github.com/libp2p/go-libp2p
- mDNS multicast: RFC 6762

---
