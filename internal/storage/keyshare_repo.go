package storage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/leducphong21/mpc-core/pkg/types"

	"github.com/bnb-chain/tss-lib/v2/ecdsa/keygen"
	"github.com/syndtr/goleveldb/leveldb"
)

// KeyShareRepository kho lưu trữ phân mảnh khóa
type KeyShareRepository struct {
	storage     *Storage
	keyShareDir string
	encryptKey  []byte
}

// NewKeyShareRepository tạo kho lưu trữ phân mảnh khóa
func NewKeyShareRepository(storage *Storage, keyShareDir string, encryptionPassword string) (*KeyShareRepository, error) {
	// Đảm bảo thư mục tồn tại
	if err := os.MkdirAll(keyShareDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create keyshare directory: %w", err)
	}

	// Tạo khóa mã hóa từ mật khẩu
	hash := sha256.Sum256([]byte(encryptionPassword))

	return &KeyShareRepository{
		storage:     storage,
		keyShareDir: keyShareDir,
		encryptKey:  hash[:],
	}, nil
}

// SaveKeyShare lưu phân mảnh khóa (lưu trữ mã hóa)
func (r *KeyShareRepository) SaveKeyShare(walletID, partyID string, localData *keygen.LocalPartySaveData) error {
	// Chuyển dữ liệu sang JSON
	data, err := json.Marshal(localData)
	if err != nil {
		return fmt.Errorf("failed to marshal key share: %w", err)
	}

	// Mã hóa dữ liệu
	encryptedData, err := r.encrypt(data)
	if err != nil {
		return fmt.Errorf("failed to encrypt key share: %w", err)
	}

	// Lưu vào file (sao lưu kép)
	filename := fmt.Sprintf("%s_%s.keyshare", walletID, partyID)
	filePath := filepath.Join(r.keyShareDir, filename)
	if err := os.WriteFile(filePath, encryptedData, 0600); err != nil {
		return fmt.Errorf("failed to write key share file: %w", err)
	}

	// Lưu metadata vào LevelDB
	meta := &types.KeyShare{
		WalletID:  walletID,
		PartyID:   partyID,
		CreatedAt: time.Now(),
	}
	key := PrefixKeyShare + walletID + ":" + partyID
	return r.storage.PutJSON(key, meta)
}

// GetKeyShare lấy phân mảnh khóa
func (r *KeyShareRepository) GetKeyShare(walletID, partyID string) (*keygen.LocalPartySaveData, error) {
	// Đọc từ file
	filename := fmt.Sprintf("%s_%s.keyshare", walletID, partyID)
	filePath := filepath.Join(r.keyShareDir, filename)

	encryptedData, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read key share file: %w", err)
	}

	// Giải mã dữ liệu
	data, err := r.decrypt(encryptedData)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt key share: %w", err)
	}

	// Chuyển ngược từ JSON
	var localData keygen.LocalPartySaveData
	if err := json.Unmarshal(data, &localData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal key share: %w", err)
	}

	return &localData, nil
}

// DeleteKeyShare xóa phân mảnh khóa
func (r *KeyShareRepository) DeleteKeyShare(walletID, partyID string) error {
	// Xóa file
	filename := fmt.Sprintf("%s_%s.keyshare", walletID, partyID)
	filePath := filepath.Join(r.keyShareDir, filename)
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete key share file: %w", err)
	}

	// Xóa metadata
	key := PrefixKeyShare + walletID + ":" + partyID
	return r.storage.Delete(key)
}

// HasKeyShare kiểm tra phân mảnh khóa có tồn tại không
func (r *KeyShareRepository) HasKeyShare(walletID, partyID string) (bool, error) {
	key := PrefixKeyShare + walletID + ":" + partyID
	return r.storage.Has(key)
}

// GetKeyShareMeta lấy metadata phân mảnh khóa
func (r *KeyShareRepository) GetKeyShareMeta(walletID, partyID string) (*types.KeyShare, error) {
	key := PrefixKeyShare + walletID + ":" + partyID
	var meta types.KeyShare
	err := r.storage.GetJSON(key, &meta)
	if err != nil {
		if err == leveldb.ErrNotFound {
			return nil, fmt.Errorf("key share not found")
		}
		return nil, err
	}
	return &meta, nil
}

// ListKeySharesByWallet liệt kê tất cả phân mảnh khóa của một ví
func (r *KeyShareRepository) ListKeySharesByWallet(walletID string) ([]*types.KeyShare, error) {
	prefix := PrefixKeyShare + walletID + ":"
	data, err := r.storage.GetAllByPrefix(prefix)
	if err != nil {
		return nil, err
	}

	var shares []*types.KeyShare
	for _, v := range data {
		var share types.KeyShare
		if err := json.Unmarshal(v, &share); err != nil {
			continue
		}
		shares = append(shares, &share)
	}
	return shares, nil
}

// encrypt mã hóa dữ liệu
func (r *KeyShareRepository) encrypt(plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(r.encryptKey)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// decrypt giải mã dữ liệu
func (r *KeyShareRepository) decrypt(ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(r.encryptKey)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertext := ciphertext[:nonceSize], ciphertext[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}
