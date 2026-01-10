package wallet

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/storage"
	"github.com/leducphong21/mpc-core/internal/tss"
	mpcTypes "github.com/leducphong21/mpc-core/pkg/types"
)

// Manager — quản lý ví
type Manager struct {
	walletRepo   *storage.WalletRepository
	keyShareRepo *storage.KeyShareRepository
	sessionRepo  *storage.SessionRepository
	keygenMgr    *tss.KeygenManager
	signingMgr   *tss.SigningManager
	resharingMgr *tss.ResharingManager
	coordinator  *tss.Coordinator
	localNodeID  string

	log *logrus.Entry
}

// NewManager — tạo bộ quản lý ví
func NewManager(
	walletRepo *storage.WalletRepository,
	keyShareRepo *storage.KeyShareRepository,
	sessionRepo *storage.SessionRepository,
	keygenMgr *tss.KeygenManager,
	signingMgr *tss.SigningManager,
	resharingMgr *tss.ResharingManager,
	coordinator *tss.Coordinator,
	localNodeID string,
) *Manager {
	return &Manager{
		walletRepo:   walletRepo,
		keyShareRepo: keyShareRepo,
		sessionRepo:  sessionRepo,
		keygenMgr:    keygenMgr,
		signingMgr:   signingMgr,
		resharingMgr: resharingMgr,
		coordinator:  coordinator,
		localNodeID:  localNodeID,
		log:          logrus.WithField("component", "wallet_manager"),
	}
}

// CreateWallet — tạo ví mới (khởi tạo DKG)
func (m *Manager) CreateWallet(ctx context.Context, name string, threshold, totalParts int, partyIDs []string) (*mpcTypes.WalletInfo, error) {
	m.log.WithFields(logrus.Fields{
		"name":            name,
		"threshold":       threshold,
		"total_parts":     totalParts,
		"party_ids":       partyIDs,
		"has_coordinator": m.coordinator != nil,
	}).Info("Creating new wallet")

	// Tạo ID ví
	walletID := uuid.New().String()

	// Tạo yêu cầu tạo khóa
	req := &mpcTypes.KeygenRequest{
		WalletID:   walletID,
		WalletName: name,
		Threshold:  threshold,
		TotalParts: totalParts,
		PartyIDs:   partyIDs,
	}

	var sessionID string
	var session *tss.KeygenSession
	var err error

	// Nếu có coordinator, sử dụng coordinator để khởi tạo keygen (chế độ điều phối đa nút)
	if m.coordinator != nil {
		sessionID, err = m.coordinator.InitiateKeygen(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("failed to initiate keygen: %w", err)
		}

		// Lấy phiên
		session, _ = m.keygenMgr.GetSession(sessionID)
		if session == nil {
			return nil, fmt.Errorf("keygen session not found after initiation")
		}
	} else {
		// Chế độ một nút (dùng cho test)
		session, err = m.keygenMgr.StartKeygen(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("failed to start keygen: %w", err)
		}
	}

	// Chờ hoàn thành
	result, err := session.WaitForCompletion(5 * time.Minute)
	if err != nil {
		return nil, fmt.Errorf("keygen failed: %w", err)
	}

	// Lấy public key và địa chỉ
	pubKey, address, err := tss.RecoverPublicKey(result)
	if err != nil {
		return nil, fmt.Errorf("failed to recover public key: %w", err)
	}

	// Tạo thông tin ví
	wallet := &mpcTypes.WalletInfo{
		ID:         walletID,
		Name:       name,
		Address:    address,
		PublicKey:  tss.PublicKeyToHex(pubKey),
		Threshold:  threshold,
		TotalParts: totalParts,
		PartyIDs:   partyIDs,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}

	// Lưu thông tin ví
	if err := m.walletRepo.SaveWallet(wallet); err != nil {
		return nil, fmt.Errorf("failed to save wallet: %w", err)
	}

	m.log.WithFields(logrus.Fields{
		"wallet_id": walletID,
		"address":   address,
	}).Info("Wallet created successfully")

	return wallet, nil
}

// GetWallet — lấy thông tin ví
func (m *Manager) GetWallet(walletID string) (*mpcTypes.WalletInfo, error) {
	return m.walletRepo.GetWallet(walletID)
}

// GetWalletByAddress — lấy ví theo địa chỉ
func (m *Manager) GetWalletByAddress(address string) (*mpcTypes.WalletInfo, error) {
	return m.walletRepo.GetWalletByAddress(address)
}

// ListWallets — liệt kê tất cả ví
func (m *Manager) ListWallets() ([]*mpcTypes.WalletInfo, error) {
	return m.walletRepo.ListWallets()
}

// DeleteWallet — xóa ví
func (m *Manager) DeleteWallet(walletID string) error {
	// Lấy thông tin ví
	wallet, err := m.walletRepo.GetWallet(walletID)
	if err != nil {
		return err
	}

	// Xóa phân mảnh khóa
	if err := m.keyShareRepo.DeleteKeyShare(walletID, m.localNodeID); err != nil {
		m.log.WithError(err).Warn("Failed to delete key share")
	}

	// Xóa ví
	if err := m.walletRepo.DeleteWallet(walletID); err != nil {
		return err
	}

	m.log.WithFields(logrus.Fields{
		"wallet_id": walletID,
		"address":   wallet.Address,
	}).Info("Wallet deleted")

	return nil
}

// SignMessage — ký message
func (m *Manager) SignMessage(ctx context.Context, walletID string, message []byte, signerIDs []string) (*mpcTypes.SignResult, error) {
	m.log.WithFields(logrus.Fields{
		"wallet_id":  walletID,
		"signer_ids": signerIDs,
	}).Info("Signing message")

	// Lấy thông tin ví
	wallet, err := m.walletRepo.GetWallet(walletID)
	if err != nil {
		return nil, fmt.Errorf("failed to get wallet: %w", err)
	}

	// Xác thực số signer - threshold là số nút tối thiểu cần thiết để ký
	if len(signerIDs) < wallet.Threshold {
		return nil, fmt.Errorf("not enough signers, need at least %d, got %d", wallet.Threshold, len(signerIDs))
	}

	// Tính hash của message
	messageHash := crypto.Keccak256(message)

	// Tạo yêu cầu ký
	req := &mpcTypes.SignRequest{
		WalletID:  walletID,
		Message:   hex.EncodeToString(messageHash),
		PartyIDs:  signerIDs,
		RequestID: uuid.New().String(),
	}

	var sessionID string
	var session *tss.SigningSession

	// Nếu có coordinator, sử dụng coordinator để khởi ký (chế độ điều phối đa nút)
	if m.coordinator != nil {
		sessionID, err = m.coordinator.InitiateSign(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("failed to initiate signing: %w", err)
		}

		// Lấy phiên
		session, _ = m.signingMgr.GetSession(sessionID)
		if session == nil {
			return nil, fmt.Errorf("signing session not found after initiation")
		}
	} else {
		// Chế độ một nút (dùng cho test)
		session, err = m.signingMgr.StartSigning(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("failed to start signing: %w", err)
		}
	}

	// Chờ hoàn thành (sử dụng timeout giống tạo ví)
	result, err := session.WaitForCompletion(5 * time.Minute)
	if err != nil {
		return nil, fmt.Errorf("signing failed: %w", err)
	}

	m.log.WithFields(logrus.Fields{
		"wallet_id": walletID,
		"signature": result.Signature,
	}).Info("Message signed successfully")

	return result, nil
}

// SignTransaction — ký transaction
func (m *Manager) SignTransaction(ctx context.Context, req *mpcTypes.TransactionRequest) (*mpcTypes.SignResult, string, error) {
	m.log.WithFields(logrus.Fields{
		"wallet_id": req.WalletID,
		"to":        req.To,
		"value":     req.Value,
	}).Info("Signing transaction")

	// Lấy thông tin ví
	wallet, err := m.walletRepo.GetWallet(req.WalletID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get wallet: %w", err)
	}

	// Xây dựng transaction
	to := common.HexToAddress(req.To)
	value, ok := new(big.Int).SetString(req.Value, 10)
	if !ok {
		return nil, "", fmt.Errorf("invalid value")
	}

	gasPrice, ok := new(big.Int).SetString(req.GasPrice, 10)
	if !ok {
		return nil, "", fmt.Errorf("invalid gas price")
	}

	var data []byte
	if req.Data != "" {
		data, err = hex.DecodeString(req.Data)
		if err != nil {
			return nil, "", fmt.Errorf("invalid data: %w", err)
		}
	}

	// Tạo đối tượng transaction
	tx := types.NewTransaction(
		req.Nonce,
		to,
		value,
		req.GasLimit,
		gasPrice,
		data,
	)

	// Lấy hash của transaction (dùng để ký)
	chainID := big.NewInt(req.ChainID)
	signer := types.NewEIP155Signer(chainID)
	txHash := signer.Hash(tx)

	// Tạo yêu cầu ký
	signReq := &mpcTypes.SignRequest{
		WalletID:  req.WalletID,
		Message:   hex.EncodeToString(txHash[:]),
		PartyIDs:  req.PartyIDs,
		RequestID: uuid.New().String(),
	}

	var sessionID string
	var session *tss.SigningSession

	// Nếu có coordinator, sử dụng coordinator để khởi ký (chế độ điều phối đa nút)
	if m.coordinator != nil {
		sessionID, err = m.coordinator.InitiateSign(ctx, signReq)
		if err != nil {
			return nil, "", fmt.Errorf("failed to initiate signing: %w", err)
		}

		// Lấy phiên
		session, _ = m.signingMgr.GetSession(sessionID)
		if session == nil {
			return nil, "", fmt.Errorf("signing session not found after initiation")
		}
	} else {
		// Chế độ một nút (dùng cho test)
		session, err = m.signingMgr.StartSigning(ctx, signReq)
		if err != nil {
			return nil, "", fmt.Errorf("failed to start signing: %w", err)
		}
	}

	// Chờ hoàn thành (sử dụng timeout giống tạo ví)
	result, err := session.WaitForCompletion(5 * time.Minute)
	if err != nil {
		return nil, "", fmt.Errorf("signing failed: %w", err)
	}

	// Phân tích chữ ký
	r, ok := new(big.Int).SetString(result.R, 16)
	if !ok {
		return nil, "", fmt.Errorf("invalid signature R")
	}
	s, ok := new(big.Int).SetString(result.S, 16)
	if !ok {
		return nil, "", fmt.Errorf("invalid signature S")
	}
	v := big.NewInt(int64(result.V))

	// Điều chỉnh V (EIP-155)
	v = v.Add(v, big.NewInt(int64(chainID.Uint64()*2+35)))

	// Tạo transaction đã ký
	signedTx, err := tx.WithSignature(signer, append(append(r.Bytes(), s.Bytes()...), byte(result.V)))
	if err != nil {
		return nil, "", fmt.Errorf("failed to create signed transaction: %w", err)
	}

	// Serialize transaction đã ký
	rawTx, err := rlp.EncodeToBytes(signedTx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to encode transaction: %w", err)
	}

	rawTxHex := hex.EncodeToString(rawTx)

	m.log.WithFields(logrus.Fields{
		"wallet_id": req.WalletID,
		"tx_hash":   signedTx.Hash().Hex(),
		"address":   wallet.Address,
	}).Info("Transaction signed successfully")

	return result, rawTxHex, nil
}

// GetAddress — lấy địa chỉ ví
func (m *Manager) GetAddress(walletID string) (string, error) {
	wallet, err := m.walletRepo.GetWallet(walletID)
	if err != nil {
		return "", err
	}
	return wallet.Address, nil
}

// ReshareWallet — tái chia sẻ khóa ví
// Dùng cho: 1. thay đổi parties  2. chỉnh threshold  3. làm mới phân mảnh khóa định kỳ
func (m *Manager) ReshareWallet(ctx context.Context, req *mpcTypes.ResharingRequest) (*mpcTypes.ResharingResult, error) {
	m.log.WithFields(logrus.Fields{
		"wallet_id":     req.WalletID,
		"old_threshold": req.OldThreshold,
		"new_threshold": req.NewThreshold,
		"old_parties":   req.OldPartyIDs,
		"new_parties":   req.NewPartyIDs,
	}).Info("Resharing wallet")

	// Lấy thông tin ví hiện tại
	wallet, err := m.walletRepo.GetWallet(req.WalletID)
	if err != nil {
		return nil, fmt.Errorf("failed to get wallet: %w", err)
	}

	// Xác thực cấu hình cũ khớp với ví hiện tại
	if req.OldThreshold != wallet.Threshold {
		return nil, fmt.Errorf("old threshold mismatch: expected %d, got %d", wallet.Threshold, req.OldThreshold)
	}

	// Tạo request nội bộ
	internalReq := &tss.ResharingRequest{
		WalletID:     req.WalletID,
		OldThreshold: req.OldThreshold,
		OldPartyIDs:  req.OldPartyIDs,
		NewThreshold: req.NewThreshold,
		NewPartyIDs:  req.NewPartyIDs,
	}

	// Khởi chạy resharing
	session, err := m.resharingMgr.StartResharing(ctx, internalReq)
	if err != nil {
		return nil, fmt.Errorf("failed to start resharing: %w", err)
	}

	// Chờ hoàn thành
	_, err = session.WaitForCompletion(10 * time.Minute)
	if err != nil {
		return nil, fmt.Errorf("resharing failed: %w", err)
	}

	m.log.WithFields(logrus.Fields{
		"wallet_id":     req.WalletID,
		"new_threshold": req.NewThreshold,
		"new_parties":   req.NewPartyIDs,
	}).Info("Wallet reshared successfully")

	return &mpcTypes.ResharingResult{
		WalletID:     req.WalletID,
		NewThreshold: req.NewThreshold,
		NewPartyIDs:  req.NewPartyIDs,
		Address:      wallet.Address,
		CompletedAt:  time.Now(),
	}, nil
}

// RefreshKeyShares — làm mới phân mảnh khóa (không thay parties và threshold)
func (m *Manager) RefreshKeyShares(ctx context.Context, walletID string) (*mpcTypes.ResharingResult, error) {
	wallet, err := m.walletRepo.GetWallet(walletID)
	if err != nil {
		return nil, fmt.Errorf("failed to get wallet: %w", err)
	}

	// Sử dụng cùng parties và threshold để resharing (làm mới phân mảnh)
	req := &mpcTypes.ResharingRequest{
		WalletID:     walletID,
		OldThreshold: wallet.Threshold,
		OldPartyIDs:  wallet.PartyIDs,
		NewThreshold: wallet.Threshold,
		NewPartyIDs:  wallet.PartyIDs,
	}

	return m.ReshareWallet(ctx, req)
}

// HasKeyShare — kiểm tra có phân mảnh khóa không
func (m *Manager) HasKeyShare(walletID string) (bool, error) {
	return m.keyShareRepo.HasKeyShare(walletID, m.localNodeID)
}

// GetKeyShareInfo — lấy thông tin phân mảnh khóa
func (m *Manager) GetKeyShareInfo(walletID string) (*mpcTypes.KeyShare, error) {
	return m.keyShareRepo.GetKeyShareMeta(walletID, m.localNodeID)
}
