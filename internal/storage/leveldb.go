package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/util"
)

// Storage LevelDB giao diện lưu trữ
type Storage struct {
	db     *leveldb.DB
	dbPath string
	mu     sync.RWMutex
}

// Tiền tố khóa lưu trữ
const (
	PrefixWallet   = "wallet:"
	PrefixKeyShare = "keyshare:"
	PrefixSession  = "session:"
	PrefixNode     = "node:"
	PrefixTx       = "tx:"
)

// NewStorage tạo instance lưu trữ mới
func NewStorage(dataDir string) (*Storage, error) {
	// Đảm bảo thư mục tồn tại
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create data directory: %w", err)
	}

	dbPath := filepath.Join(dataDir, "mpc.db")
	db, err := leveldb.OpenFile(dbPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to open leveldb: %w", err)
	}

	return &Storage{
		db:     db,
		dbPath: dbPath,
	}, nil
}

// Close đóng cơ sở dữ liệu
func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// Put lưu cặp key-value
func (s *Storage) Put(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Put([]byte(key), value, nil)
}

// Get lấy giá trị
func (s *Storage) Get(key string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db.Get([]byte(key), nil)
}

// Delete xóa cặp key-value
func (s *Storage) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Delete([]byte(key), nil)
}

// Has kiểm tra key có tồn tại không
func (s *Storage) Has(key string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db.Has([]byte(key), nil)
}

// PutJSON lưu đối tượng JSON
func (s *Storage) PutJSON(key string, value interface{}) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("failed to marshal json: %w", err)
	}
	return s.Put(key, data)
}

// GetJSON lấy đối tượng JSON
func (s *Storage) GetJSON(key string, value interface{}) error {
	data, err := s.Get(key)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// ListByPrefix liệt kê tất cả key khớp với tiền tố
func (s *Storage) ListByPrefix(prefix string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var keys []string
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefix)), nil)
	defer iter.Release()

	for iter.Next() {
		keys = append(keys, string(iter.Key()))
	}

	return keys, iter.Error()
}

// GetAllByPrefix lấy tất cả cặp key-value khớp tiền tố
func (s *Storage) GetAllByPrefix(prefix string) (map[string][]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[string][]byte)
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefix)), nil)
	defer iter.Release()

	for iter.Next() {
		key := string(iter.Key())
		value := make([]byte, len(iter.Value()))
		copy(value, iter.Value())
		result[key] = value
	}

	return result, iter.Error()
}

// Batch thao tác hàng loạt
type Batch struct {
	batch *leveldb.Batch
	s     *Storage
}

// NewBatch tạo batch
func (s *Storage) NewBatch() *Batch {
	return &Batch{
		batch: new(leveldb.Batch),
		s:     s,
	}
}

// Put thêm vào batch
func (b *Batch) Put(key string, value []byte) {
	b.batch.Put([]byte(key), value)
}

// Delete xóa trong batch
func (b *Batch) Delete(key string) {
	b.batch.Delete([]byte(key))
}

// Write thực thi batch
func (b *Batch) Write() error {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return b.s.db.Write(b.batch, nil)
}

// Reset đặt lại batch
func (b *Batch) Reset() {
	b.batch.Reset()
}
