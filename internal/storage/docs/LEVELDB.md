# LevelDB — Overview and why we chose it

This document summarizes LevelDB: why this project may choose LevelDB, its main technical characteristics, production projects that use LevelDB, a short comparison with alternative storage engines, and some best practices for operating LevelDB in production. The original document was written in Vietnamese and this file is the English translation.

Table of contents
- Quick overview
- Why choose LevelDB for a node application (technical reasons)
- Key features and limitations
- Production projects using LevelDB
- Short comparison with other popular engines
- Best practices for using LevelDB in production
- Example usage in Go
- Short conclusion

---

Quick overview

LevelDB is an embedded key-value store library developed by Google. It uses an LSM-tree data structure optimized for high write throughput and efficient sequential/key-based reads. The original LevelDB is implemented in C++; for Go the common port is `github.com/syndtr/goleveldb/leveldb`.

---

Why choose LevelDB for a node application

1) Lightweight, embedded and easy to integrate
- LevelDB runs in-process as an embedded library. You don't need a separate DB server process, which simplifies deployment for local node binaries.

2) Good performance for node read/write patterns
- The LSM-tree design provides good write performance for append-heavy workloads, which fits workloads that continuously append metadata, logs, or small indexes.
- Iterators and prefix scans are convenient when storing key namespaces using prefixes (for example `wallet:`, `session:`) — a common pattern in blockchain and MPC nodes.

3) Simple API and atomic batch writes
- LevelDB exposes a simple API (Put/Get/Delete/Iterator) and supports batch writes (atomic multi-operation batches), which helps keep local updates consistent.

4) Stable and widely used
- LevelDB has a long history and many projects use it in production — this increases confidence when deploying it in production systems.

5) Mature Go library
- `goleveldb` (github.com/syndtr/goleveldb/leveldb) is a widely-used Go implementation/port that provides the common LevelDB API.

---

Key features and limitations

Main features
- LSM-tree backend — optimized for fast writes.
- Iterators and BytesPrefix scans — convenient for prefix-based data layouts.
- Batch atomic writes.
- Lightweight, embedded (no daemon needed).

Limitations / caveats
- Single-process access: LevelDB is an embedded, single-process store and does not support multiple processes opening the same DB concurrently (exclusive access is required). Multi-process access can corrupt the DB.
- No built-in encryption: if you need encryption at rest, you must encrypt at the application layer or use an encrypted filesystem/volume.
- No built-in replication or clustering — distributed features must be implemented at a higher layer if desired.
- Write amplification and compaction costs (LSM compaction) — monitor I/O and tune when the workload is heavy.
- Less tuning surface than RocksDB — RocksDB (a production-hardened fork of LevelDB) exposes many more tuning options.

---

Production projects using LevelDB

Here are several notable projects (or components within projects) that use LevelDB or LevelDB-like backends in production to store state, indexes, or metadata:

- Geth (go-ethereum)
  - Geth uses LevelDB (via goleveldb) as the default storage for blockchain state and chain data. Using LevelDB keeps Geth's footprint small and avoids a separate DB service.

- Hyperledger Fabric
  - Fabric offers LevelDB (embedded) as the default state database option (with CouchDB as an alternative for rich queries). Many Fabric deployments choose LevelDB for simplicity and light weight.

- Chromium / Google Chrome
  - Chromium/Chrome use LevelDB internally for some browser storage components (for example IndexedDB backing stores), which demonstrates LevelDB's stability and performance at large scale.

- Bitcoin Core (some components)
  - Historically some Bitcoin Core components used LevelDB for indices or local metadata. Depending on configuration and component, LevelDB has been used in parts of the Bitcoin ecosystem.

- IPFS / go-datastore-leveldb
  - The IPFS ecosystem includes `go-datastore-leveldb` (a LevelDB-backed datastore abstraction) used in some components where an embedded datastore is appropriate.

Note: many large projects provide options for RocksDB or other backends; the choice depends on workload and required features.

---

Short comparison with other popular engines

- LevelDB vs RocksDB
  - RocksDB is a fork of LevelDB developed by Facebook that adds many production features and tuning knobs (threaded compaction, column families, more tunables). RocksDB is a better candidate when you need extreme throughput, fine-grained tuning, or very large datasets.

- LevelDB vs BadgerDB
  - Badger (by Dgraph) is a Go-native key-value store that uses an LSM-like design with a value log. Badger avoids cgo and is designed for Go workloads; it has different trade-offs around GC, compaction, and performance.

- LevelDB vs BoltDB / bbolt
  - BoltDB (and its maintained fork bbolt) is a B+tree-based embedded database. It is suitable for workloads with many small reads and fewer writes; it's not optimized for write-heavy workloads compared to LSM-based engines.

Quick conclusion: LevelDB is a good choice for an embedded, lightweight store with solid write performance and a small operational footprint; RocksDB or Badger may be preferable for heavy workloads or when more tuning options are required.

---

Best practices when using LevelDB in production

1) Design keys with prefixes
- Use prefixes to namespace keys (for example `wallet:<id>`, `session:<id>`) so you can iterate and scan groups with `BytesPrefix` iterators.

2) Use Batch for multi-key updates
- When updating multiple keys together (for example saving metadata and index entries), use batch writes to ensure atomicity and reduce I/O.

3) Avoid storing very large values
- LevelDB is best for values ranging from a few bytes to a few KB. For multi-MB objects, store the object externally (file or object storage) and keep a reference in LevelDB.

4) Backup & restore
- To safely backup a LevelDB instance, stop the process that has the DB open before copying DB files, or use a snapshot/copy API provided by a wrapper. Copying DB files while the DB is open can corrupt the backup.

5) Encrypt sensitive data
- LevelDB does not provide encryption by default — if you store sensitive data (keyshares, private keys), encrypt at the application layer or use encrypted volumes. Consider the repository's `KeyShareRepository` pattern for storing key material securely.

6) Monitor resources
- LSM compaction can cause I/O spikes; monitor disk I/O, latency and set alerts on abnormal behavior.

7) Tuning & alternatives
- For very large datasets (TB) or very write-heavy workloads, consider RocksDB or other alternatives and consider adding caching or partitioning.

8) File and folder permissions
- On production systems, restrict DB folder permissions to the application user and secure any backup files.

---

Example usage in Go

Below is a short pseudo-code example (illustrative only) showing common operations with `github.com/syndtr/goleveldb/leveldb`:

- Open DB:
  - db, err := leveldb.OpenFile("./data/mpc.db", nil)

- Put / Get:
  - db.Put([]byte("wallet:w1"), []byte("{...json...}"), nil)
  - data, err := db.Get([]byte("wallet:w1"), nil)

- Iterator by prefix:
  - iter := db.NewIterator(util.BytesPrefix([]byte("wallet:")), nil)
  - for iter.Next() { key := iter.Key(); val := iter.Value(); /* use key/val */ }
  - iter.Release()

- Batch:
  - batch := new(leveldb.Batch)
  - batch.Put([]byte("k1"), []byte("v1"))
  - batch.Delete([]byte("k2"))
  - db.Write(batch, nil)

Suggestion when implementing: in Go, wrap the LevelDB client (as the repo does) to add locking, JSON helpers, and batch abstractions.

---

Conclusion

LevelDB is a pragmatic choice for embedded node storage when you want a lightweight, high-write-performance local data store with a simple API. For heavier workloads or advanced tuning, consider RocksDB or other alternatives.

---
