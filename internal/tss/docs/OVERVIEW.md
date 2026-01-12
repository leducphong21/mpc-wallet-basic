# Tổng quan module TSS

Tài liệu này mô tả tổng quan về module `tss` trong dự án — mục tiêu, kiến trúc chính, luồng xử lý, giao diện quan trọng và hướng dẫn vận hành cơ bản. Mục đích là giúp người phát triển mới nhanh chóng nắm được cách module tổ chức và tích hợp với các phần khác của hệ thống.

## Mục tiêu

Module `tss` (Threshold Signature Scheme) cung cấp các thành phần để thực hiện các giao thức chữ ký phân tán: tạo khóa (key generation), tái phân chia khóa (resharing), ký (signing) và điều phối (coordinator). Các mục tiêu chính:

- Thực hiện các giao thức TSS an toàn giữa nhiều bên (parties).
- Tách rõ trách nhiệm giữa điều phối, logic giao thức và lớp mạng/P2P.
- Cung cấp API nội bộ để các component khác (ví dụ `wallet`, `api`) sử dụng.

## Kiến trúc chính

Các file chính trong `internal/tss` và vai trò của chúng:

- `coordinator.go`: logic điều phối cho các phiên TSS (ví dụ gom các node, khởi tạo phiên, quản lý trạng thái phiên). Coordinator thường chịu trách nhiệm thu thập các thông tin meta, khởi động protocol run và xử lý lỗi chung.
- `keygen.go`: cài đặt luồng tạo khóa phân tán (key generation). Chứa các hàm để khởi tạo protocol tạo khóa mới giữa các parties.
- `resharing.go`: cài đặt luồng resharing (tái phân chia khóa) khi cần thay đổi tập parties hoặc tham số threshold.
- `signing.go`: cài đặt luồng ký phân tán — phối hợp giữa nhiều bên để sinh chữ ký cho một thông điệp.
- `party.go`: biểu diễn các đối tượng `party` (một node tham gia protocol) — quản lý trạng thái cục bộ, tham số, và interface để nhận/gửi message của protocol.

Lưu ý: Module không trực tiếp làm việc với mạng P2P; thay vào đó nó được tích hợp với `internal/p2p` thông qua các handlers (xem `internal/api` và `internal/p2p`) để gửi/nhận message giữa parties.

## Luồng xử lý (overview)

1. Khởi tạo node: thành phần `node` (ở `internal/p2p`) khởi tạo host P2P và đăng ký handlers.
2. Khởi tạo phiên TSS: một client (ví dụ wallet hoặc API) gửi request tạo khóa / ký tới module API.
3. Coordinator: tạo `session`/`round` mới, xác định danh sách parties tham gia và phân phối thông tin khởi tạo.
4. Parties: mỗi party khởi tạo trạng thái cục bộ (`party.go`), thực hiện các bước giao thức (chia sẻ giá trị, tính toán cục bộ) và gửi message qua P2P.
5. Kết thúc: sau khi đạt điều kiện kết thúc giao thức (ví dụ đủ shares hoặc đạt threshold), parties hợp nhất kết quả (private shares / signature) và trả về kết quả cho caller.

## Giao diện quan trọng và entry points

- Các handler trong `internal/api` (ví dụ `keygen_handlers.go`, `signing_handlers.go`) là điểm kết nối giữa API/HTTP/CLI với logic TSS. Những handler này khởi tạo hoặc điều hướng các cuộc gọi tới `tss` layer.
- `coordinator.go` cung cấp API cho việc tạo và quản lý phiên (sessions). Các component bên ngoài hiếm khi gọi trực tiếp `party` mà thay vào đó thông qua coordinator hoặc các handler chuyên dụng.

## Dữ liệu & Lưu trữ

- Module TSS cần lưu trữ thông tin khóa cục bộ (keyshares), trạng thái session và thông tin phiên. Trong dự án, phần lưu trữ cụ thể nằm ở `internal/storage` (ví dụ `keyshare_repo.go`, `session_repo.go`).
- Lưu trữ phải được bảo mật (phân quyền truy cập, mã hóa khi cần). Kiểm tra `internal/storage/LEVELDB.md` để biết thiết lập LevelDB mặc định.

## Cấu hình

- Các tham số node (peer addresses, host config) nằm trong thư mục `configs/` (ví dụ `node1.yaml`, `node2.yaml`).
- Tham số chuyên biệt cho TSS thường được cấu hình qua code hoặc tập tin cấu hình cấp cao hơn; kiểm tra `internal/config/config.go` để xem cách cấu hình được load vào các thành phần.

## Testing & Debug

- Unit tests và mock handlers: thư mục `internal/api` có các file `fake_*_handlers.go` dùng để viết test và giả lập môi trường coordinator/party.
- Khi debug protocol, bật log chi tiết (verbose) ở tầng P2P và TSS để theo dõi message giữa parties.
- Một chiến lược tốt: tạo test end-to-end nhỏ (ví dụ 3 parties) chạy trên localhost với các config `node*.yaml` và quan sát log để xác minh các bước keygen/resharing/signing.

## Các vấn đề thường gặp

- Không đủ parties online: protocol dừng ở giữa chừng — cần retry hoặc reconfigure participants.
- Phiên bị treo do message mất thứ tự hoặc timeout — tăng timeout hoặc thêm cơ chế tái truyền.
- Lỗi lưu trữ/corrupt keyshare — cung cấp backup/đồng bộ hóa an toàn.

---
