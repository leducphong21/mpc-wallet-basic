package types

import (
	"math/big"
	"time"

	"github.com/bnb-chain/tss-lib/v2/ecdsa/keygen"
)

// PartyID Định danh duy nhất của thành viên TSS
type PartyID struct {
	ID      string   `json:"id"`
	Moniker string   `json:"moniker"`
	Key     *big.Int `json:"key"`
	Index   int      `json:"index"`
}

// KeygenRequest Yêu cầu tạo khóa
type KeygenRequest struct {
	SessionID  string   `json:"session_id,omitempty"` // ID phiên (tùy chọn, do điều phối viên đặt)
	WalletID   string   `json:"wallet_id"`
	WalletName string   `json:"wallet_name,omitempty"` // Tên ví
	Threshold  int      `json:"threshold"`             // Số nút tối thiểu cần cho chữ ký
	TotalParts int      `json:"total_parts"`           // Tổng số thành viên tham gia
	PartyIDs   []string `json:"party_ids"`             // Danh sách ID thành viên
}

// KeygenResult Kết quả tạo khóa
type KeygenResult struct {
	WalletID   string    `json:"wallet_id"`
	PublicKey  string    `json:"public_key"`
	Address    string    `json:"address"`
	Threshold  int       `json:"threshold"`
	TotalParts int       `json:"total_parts"`
	CreatedAt  time.Time `json:"created_at"`
}

// SignRequest Yêu cầu ký
type SignRequest struct {
	WalletID  string   `json:"wallet_id"`
	Message   string   `json:"message"`   // hex mã hóa của hash nội dung (hex-encoded message hash)
	PartyIDs  []string `json:"party_ids"` // Danh sách ID các nút tham gia ký
	RequestID string   `json:"request_id"`
}

// SignResult Kết quả chữ ký
type SignResult struct {
	RequestID string `json:"request_id"`
	Signature string `json:"signature"` // Chữ ký mã hex
	R         string `json:"r"`
	S         string `json:"s"`
	V         int    `json:"v"`
}

// ResharingRequest Yêu cầu chia sẻ lại khóa
type ResharingRequest struct {
	WalletID     string   `json:"wallet_id"`
	OldThreshold int      `json:"old_threshold"`
	OldPartyIDs  []string `json:"old_party_ids"`
	NewThreshold int      `json:"new_threshold"`
	NewPartyIDs  []string `json:"new_party_ids"`
}

// ResharingResult Kết quả chia sẻ lại
type ResharingResult struct {
	WalletID     string    `json:"wallet_id"`
	NewThreshold int       `json:"new_threshold"`
	NewPartyIDs  []string  `json:"new_party_ids"`
	Address      string    `json:"address"`
	CompletedAt  time.Time `json:"completed_at"`
}

// WalletInfo Thông tin ví
type WalletInfo struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Address    string    `json:"address"`
	PublicKey  string    `json:"public_key"`
	Threshold  int       `json:"threshold"`
	TotalParts int       `json:"total_parts"`
	PartyIDs   []string  `json:"party_ids"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// KeyShare Mảnh khóa (lưu cục bộ)
type KeyShare struct {
	WalletID  string                     `json:"wallet_id"`
	PartyID   string                     `json:"party_id"`
	LocalData *keygen.LocalPartySaveData `json:"local_data"`
	CreatedAt time.Time                  `json:"created_at"`
}

// TransactionRequest Yêu cầu giao dịch
type TransactionRequest struct {
	WalletID string   `json:"wallet_id"`
	To       string   `json:"to"`
	Value    string   `json:"value"` // Đơn vị wei
	Data     string   `json:"data"`  // mã hex
	Nonce    uint64   `json:"nonce"`
	GasPrice string   `json:"gas_price"`
	GasLimit uint64   `json:"gas_limit"`
	ChainID  int64    `json:"chain_id"`
	PartyIDs []string `json:"party_ids"`
}

// P2PMessage Cấu trúc thông điệp P2P
type P2PMessage struct {
	Type      string `json:"type"` // keygen, sign, broadcast
	SessionID string `json:"session_id"`
	From      string `json:"from"`
	To        string `json:"to"` // Rỗng = phát tán (broadcast)
	Round     int    `json:"round"`
	Data      []byte `json:"data"`
	Timestamp int64  `json:"timestamp"`
}

// NodeInfo Thông tin nút
type NodeInfo struct {
	ID        string    `json:"id"`
	Address   string    `json:"address"` // Địa chỉ P2P
	PublicKey string    `json:"public_key"`
	Status    string    `json:"status"` // online, offline
	LastSeen  time.Time `json:"last_seen"`
}

// SessionState Trạng thái phiên
type SessionState struct {
	ID           string            `json:"id"`
	Type         string            `json:"type"` // keygen, sign
	WalletID     string            `json:"wallet_id"`
	Status       string            `json:"status"` // pending, running, completed, failed
	PartyIDs     []string          `json:"party_ids"`
	Threshold    int               `json:"threshold"`
	CurrentRound int               `json:"current_round"`
	Messages     map[string][]byte `json:"messages"`
	Error        string            `json:"error"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// APIResponse Phản hồi API chung
type APIResponse struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   string      `json:"error,omitempty"`
}
