# LevelDB — Tổng quan và lý do chọn

Tài liệu này trình bày tóm tắt về LevelDB: vì sao dự án có thể chọn LevelDB, các đặc tính kỹ thuật chính, những nền tảng/ứng dụng thực tế đang dùng LevelDB trong production, so sánh ngắn với các lưu trữ thay thế, và một số best-practice khi vận hành. Viết bằng tiếng Việt.

Mục lục
- Tổng quan nhanh
- Vì sao chọn LevelDB cho ứng dụng node (lý do kỹ thuật)
- Tính năng chính và giới hạn
- Một số nền tảng/ứng dụng thực tế dùng LevelDB ở production
- So sánh ngắn vs những engine phổ biến khác
- Best practices khi sử dụng LevelDB trong production
- Ví dụ sử dụng LevelDB trong Go
- Kết luận ngắn

---

Tổng quan nhanh

LevelDB là một thư viện kho khóa-giá trị nhúng (embedded key-value store) được phát triển bởi Google. Nó sử dụng cấu trúc dữ liệu LSM-tree, tập trung tối ưu cho throughput ghi cao và đọc tuần tự/phần tử theo key. LevelDB bản gốc viết bằng C++; có nhiều binding/port cho các ngôn ngữ khác (trong Go thường dùng `github.com/syndtr/goleveldb/leveldb`).

---

Vì sao chọn LevelDB cho ứng dụng node

1) Nhẹ, nhúng và dễ tích hợp
- LevelDB là thư viện nhúng hoạt động trong cùng tiến trình (process). Không cần chạy service DB riêng, điều này đơn giản hoá deployment cho node cục bộ.

2) Hiệu năng tốt cho mô hình read/write của node
- LSM-tree mang lại hiệu năng ghi tốt (append-heavy workloads), phù hợp cho các trường hợp ghi liên tục metadata, log, index nhỏ.
- Hỗ trợ iterator/prefix-scan rất thuận tiện khi lưu cấu trúc key có tiền tố (ví dụ `wallet:`, `session:`) — pattern hay gặp trong các node blockchain/MPC.

3) API đơn giản, tính nguyên tử cho batch writes
- LevelDB cung cấp API đơn giản (Put/Get/Delete/Iterator) và hỗ trợ batch write (atomic writes cho nhiều thao tác), phù hợp cho giữ nhất quán nhỏ lẻ trong local DB.

4) Ổn định & phổ biến
- LevelDB có lịch sử phát triển lâu và nhiều dự án lớn đã dùng — giúp tăng độ tin cậy khi triển khai vào production.

5) Có thư viện mature cho Go
- `goleveldb` (github.com/syndtr/goleveldb/leveldb) là implementation phổ biến cho Go, sử dụng API tương tự và được dùng rộng rãi.

---

Tính năng chính và giới hạn

Tính năng chính
- LSM-tree backend — tối ưu cho ghi nhanh.
- Iterators và BytesPrefix scans — thuận tiện cho lưu dữ liệu theo tiền tố.
- Batch atomic writes.
- Nhẹ, nhúng, không cần service daemon.

Giới hạn / lưu ý
- LevelDB là embedded single-process: không hỗ trợ nhiều tiến trình cùng mở cùng một DB (exclusive access). Multi-process access sẽ corrupt DB.
- Không có encryption mặc định; nếu cần mã hoá dữ liệu thì phải mã hoá ở layer ứng dụng hoặc dùng filesystem encrypted volume.
- Không có replication hay clustering built-in — cần tầng mạng/replication riêng nếu muốn phân tán.
- Write amplification và chi phí compaction (LSM compaction) — cần giám sát I/O và cấu hình nếu workload lớn.
- Tùy biến/tuỳ chỉnh thấp so với RocksDB (một fork cải tiến dựa trên LevelDB của Facebook) — RocksDB có nhiều option tuning hơn.

---

Một số nền tảng/ứng dụng thực tế dùng LevelDB trong production

Dưới đây là vài ví dụ nổi bật (dùng LevelDB hoặc bản port) — các dự án này dùng LevelDB để lưu trữ trạng thái, index hoặc metadata:

- Geth (go-ethereum)
  - Geth (client Ethereum viết bằng Go) dùng LevelDB (goleveldb) làm storage mặc định cho blockchain state và dữ liệu chain (chain database). Việc dùng LevelDB giúp geth có footprint nhỏ, không cần DB server riêng.

- Hyperledger Fabric
  - Hyperledger Fabric cung cấp hai lựa chọn state database: LevelDB (mặc định, nhúng) và CouchDB (tùy chọn cho truy vấn rich queries). Nhiều deployment Fabric sử dụng LevelDB để đơn giản và nhẹ.

- Chromium / Google Chrome
  - Chromium/Chrome dùng LevelDB nội bộ cho một số storage components (ví dụ IndexedDB, quota database) trong trình duyệt — minh chứng cho sự ổn định và hiệu năng của LevelDB trong môi trường production lớn.

- Bitcoin Core (một số thành phần)
  - Bitcoin Core đã sử dụng LevelDB cho một số chỉ mục/thu thập metadata (ví dụ chainstate index) trong các phiên bản lịch sử; tùy cấu hình, một số node/ứng dụng tiền mã hoá vẫn vận hành với LevelDB cho dữ liệu cục bộ.

- IPFS / go-datastore-leveldb (một số components)
  - Trong hệ sinh thái IPFS có module `go-datastore-leveldb` (leveldb backend cho datastores) được sử dụng ở một vài thành phần/ứng dụng nơi cần datastore nhúng.

Lưu ý: nhiều dự án lớn có thể cung cấp tùy chọn dùng RocksDB (fork nhiều tính năng) hoặc các backend khác; tuỳ yêu cầu performance và tính năng mà họ chọn backend phù hợp.

---

So sánh ngắn với các engine phổ biến khác

- LevelDB vs RocksDB
  - RocksDB là fork của LevelDB do Facebook phát triển, tối ưu và bổ sung nhiều tuỳ chọn với workload cao (threaded compaction, tunables, column families, thông lượng tốt hơn cho data lớn). Nếu cần throughput cực lớn và tuning sâu, RocksDB thường được chọn.

- LevelDB vs BadgerDB
  - Badger (Dgraph) là storage viết bằng Go, dùng LSM/ValueLog, có trade-off khác về garbage collection, phù hợp cho workloads Go-native; Badger tránh sử dụng cgo, có API thân thiện với Go.

- LevelDB vs BoltDB / bbolt
  - BoltDB (bbolt) là engine B+tree, phù hợp cho truy vấn acđoc-số lượng nhỏ và workloads ổn định; không phù hợp cho write-heavy workloads như LSM.

Kết luận nhanh: LevelDB hợp lý khi cần datastore nhúng, nhẹ, hiệu năng ghi tốt và API đơn giản; RocksDB/Badger phù hợp nếu bạn cần tuning sâu hoặc hiệu năng ở quy mô lớn.

---

Best practices khi sử dụng LevelDB trong production

1) Thiết kế key phù hợp
- Sử dụng tiền tố (prefix) cho các nhóm dữ liệu (ví dụ `wallet:<id>`, `session:<id>`) để dễ dàng scan bằng iterator BytesPrefix.

2) Dùng Batch cho nhiều thao tác
- Nếu cần cập nhật nhiều key cùng lúc (ví dụ lưu metadata + index), dùng batch để đảm bảo atomicity và giảm I/O.

3) Tránh lưu giá trị quá lớn
- LevelDB phù hợp cho giá trị kích thước từ vài bytes tới vài KB; đối với giá trị lớn (MB), nên lưu file ngoài và chỉ lưu reference hoặc dùng object storage.

4) Backup & restore
- Để backup an toàn: dừng tiến trình mở DB trước khi sao chép file DB, hoặc sử dụng snapshot/copy API nếu có wrapper hỗ trợ. Sao chép file DB khi DB đang mở có thể gây corrupt.

5) Mã hoá dữ liệu nhạy cảm
- LevelDB không mã hoá dữ liệu mặc định — nếu lưu dữ liệu nhạy cảm (keyshares, private keys), mã hoá ở layer ứng dụng hoặc lưu keyshare dưới dạng file mã hoá (như `KeyShareRepository`).

6) Giám sát tài nguyên
- LSM compaction có thể tạo spike I/O; cần giám sát disk I/O, latency và thiết lập alert.

7) Tuning & alternatives
- Với workload lớn (TB dữ liệu hoặc write-heavy), cân nhắc RocksDB hoặc đưa thêm cache/partitioning.

8) Quyền file & folder
- Trên production, thư mục DB nên có quyền chặt chẽ (chỉ user ứng dụng), và các file backup cần bảo mật.

---

Ví dụ sử dụng LevelDB trong Go

Dưới đây là ví dụ ngắn dùng `github.com/syndtr/goleveldb/leveldb` (pattern tương tự module `internal/storage` trong repo):

```go
import (
    "fmt"
    "github.com/syndtr/goleveldb/leveldb"
    "github.com/syndtr/goleveldb/leveldb/util"
)

func example() error {
    db, err := leveldb.OpenFile("./data/mpc.db", nil)
    if err != nil {
        return err
    }
    defer db.Close()

    // Put/Get
    if err := db.Put([]byte("wallet:w1"), []byte("{...json...}"), nil); err != nil {
        return err
    }
    data, err := db.Get([]byte("wallet:w1"), nil)
    if err != nil {
        return err
    }
    fmt.Println(string(data))

    // Iterator by prefix
    iter := db.NewIterator(util.BytesPrefix([]byte("wallet:")), nil)
    for iter.Next() {
        key := iter.Key()
        val := iter.Value()
        fmt.Printf("key=%s valLen=%d\n", string(key), len(val))
    }
    iter.Release()

    // Batch
    batch := new(leveldb.Batch)
    batch.Put([]byte("k1"), []byte("v1"))
    batch.Delete([]byte("k2"))
    if err := db.Write(batch, nil); err != nil {
        return err
    }

    return nil
}
```

Gợi ý khi triển khai: trong Go thường build wrapper (như `Storage` trong repo) để thêm locking, JSON helpers và batch abstraction.

---
