package tss

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/bnb-chain/tss-lib/v2/ecdsa/keygen"
	"github.com/bnb-chain/tss-lib/v2/tss"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/p2p"
	"github.com/leducphong21/mpc-core/internal/storage"
	"github.com/leducphong21/mpc-core/pkg/types"
)

// KeygenSession — phiên tạo khoá
type KeygenSession struct {
	ID          string
	WalletID    string
	WalletName  string
	Threshold   int
	TotalParts  int
	NodeIDs     []string
	LocalNodeID string

	// TSS liên quan
	partyIDs   tss.SortedPartyIDs
	ourPartyID *tss.PartyID
	params     *tss.Parameters
	party      tss.Party

	// Kênh
	outChan   chan tss.Message
	endChan   chan *keygen.LocalPartySaveData
	errChan   chan error
	startChan chan struct{} // kênh tín hiệu khởi động

	// Xử lý tin nhắn
	msgHandler *p2p.SessionMessageHandler
	msgManager *p2p.MessageManager

	// Ngữ cảnh và timeout
	ctx     context.Context
	timeout time.Duration

	// Trạng thái
	status string
	result *keygen.LocalPartySaveData
	error  error
	mu     sync.RWMutex

	// Lưu trữ
	keyShareRepo *storage.KeyShareRepository
	sessionRepo  *storage.SessionRepository
	walletRepo   *storage.WalletRepository

	log *logrus.Entry
}

// KeygenManager — quản lý tạo khoá
type KeygenManager struct {
	msgManager   *p2p.MessageManager
	keyShareRepo *storage.KeyShareRepository
	sessionRepo  *storage.SessionRepository
	walletRepo   *storage.WalletRepository
	localNodeID  string

	sessions  map[string]*KeygenSession
	sessionMu sync.RWMutex

	timeout time.Duration
	log     *logrus.Entry
}

// NewKeygenManager — tạo KeygenManager
func NewKeygenManager(
	msgManager *p2p.MessageManager,
	keyShareRepo *storage.KeyShareRepository,
	sessionRepo *storage.SessionRepository,
	walletRepo *storage.WalletRepository,
	localNodeID string,
	timeout time.Duration,
) *KeygenManager {
	return &KeygenManager{
		msgManager:   msgManager,
		keyShareRepo: keyShareRepo,
		sessionRepo:  sessionRepo,
		walletRepo:   walletRepo,
		localNodeID:  localNodeID,
		sessions:     make(map[string]*KeygenSession),
		timeout:      timeout,
		log:          logrus.WithField("component", "keygen_manager"),
	}
}

// StartKeygen — bắt đầu tạo khoá (tương thích API cũ: PrepareKeygen + Start)
func (km *KeygenManager) StartKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error) {
	session, err := km.PrepareKeygen(ctx, req)
	if err != nil {
		return nil, err
	}
	session.Start()
	return session, nil
}

// PrepareKeygen — chuẩn bị phiên tạo khoá (tạo phiên nhưng chưa khởi chạy TSS)
func (km *KeygenManager) PrepareKeygen(ctx context.Context, req *types.KeygenRequest) (*KeygenSession, error) {
	km.log.WithFields(logrus.Fields{
		"session_id":  req.SessionID,
		"wallet_id":   req.WalletID,
		"threshold":   req.Threshold,
		"total_parts": req.TotalParts,
		"party_ids":   req.PartyIDs,
	}).Info("Preparing keygen session")

	// Sử dụng session ID từ request nếu có, nếu không tạo mới
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = uuid.New().String()
	}

	// Kiểm tra session đã tồn tại
	km.sessionMu.Lock()
	if existingSession, exists := km.sessions[sessionID]; exists {
		km.sessionMu.Unlock()
		return existingSession, nil
	}
	km.sessionMu.Unlock()

	// Kiểm tra tham số
	// threshold: số node tối thiểu cần để ký (ít nhất 2)
	if req.Threshold < 2 {
		return nil, fmt.Errorf("threshold must be at least 2")
	}
	// total parts phải >= threshold
	if req.TotalParts < req.Threshold {
		return nil, fmt.Errorf("total parts must be at least threshold (%d)", req.Threshold)
	}
	if len(req.PartyIDs) != req.TotalParts {
		return nil, fmt.Errorf("party IDs count must match total parts")
	}

	// Kiểm tra local node có trong danh sách tham gia không
	found := false
	for _, pid := range req.PartyIDs {
		if pid == km.localNodeID {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("local node is not in party list")
	}

	// Tạo session
	session := &KeygenSession{
		ID:           sessionID,
		WalletID:     req.WalletID,
		WalletName:   req.WalletName,
		Threshold:    req.Threshold,
		TotalParts:   req.TotalParts,
		NodeIDs:      req.PartyIDs,
		LocalNodeID:  km.localNodeID,
		outChan:      make(chan tss.Message, 100),
		endChan:      make(chan *keygen.LocalPartySaveData, 1),
		errChan:      make(chan error, 1),
		startChan:    make(chan struct{}, 1),
		ctx:          ctx,
		timeout:      km.timeout,
		status:       "pending",
		keyShareRepo: km.keyShareRepo,
		sessionRepo:  km.sessionRepo,
		walletRepo:   km.walletRepo,
		msgManager:   km.msgManager,
		log:          logrus.WithField("session_id", sessionID),
	}

	// Tạo partyIDs
	session.partyIDs = CreatePartyIDs(req.PartyIDs)
	session.ourPartyID = GeneratePartyID(km.localNodeID, GetPartyIndex(session.partyIDs, km.localNodeID))

	// Tạo tham số
	session.params = CreateKeygenParams(session.partyIDs, session.ourPartyID, req.Threshold, req.TotalParts)
	if session.params == nil {
		return nil, fmt.Errorf("failed to create keygen params")
	}

	// Tạo bộ xử lý tin nhắn P2P cho phiên
	session.msgHandler = km.msgManager.CreateSession(sessionID, "keygen")

	// Lưu trạng thái phiên
	sessionState := &types.SessionState{
		ID:        sessionID,
		Type:      "keygen",
		WalletID:  req.WalletID,
		Status:    "pending",
		PartyIDs:  req.PartyIDs,
		Threshold: req.Threshold,
		CreatedAt: time.Now(),
	}
	if err := km.sessionRepo.SaveSession(sessionState); err != nil {
		return nil, fmt.Errorf("failed to save session: %w", err)
	}

	// Đăng ký session
	km.sessionMu.Lock()
	km.sessions[sessionID] = session
	km.sessionMu.Unlock()

	// Khởi chạy vòng xử lý tin nhắn (nhưng không khởi chạy TSS, chờ tín hiệu Start)
	go session.run()

	km.log.WithField("session_id", sessionID).Info("Keygen session prepared, waiting for start signal")

	return session, nil
}

// JoinKeygen — tham gia session tạo khoá (tương thích API cũ)
func (km *KeygenManager) JoinKeygen(ctx context.Context, sessionID string, req *types.KeygenRequest) (*KeygenSession, error) {
	km.log.WithFields(logrus.Fields{
		"session_id": sessionID,
		"wallet_id":  req.WalletID,
	}).Info("Joining keygen session")

	// Đảm bảo sử dụng đúng session ID
	req.SessionID = sessionID
	return km.PrepareKeygen(ctx, req)
}

// GetSession — lấy session
func (km *KeygenManager) GetSession(sessionID string) (*KeygenSession, bool) {
	km.sessionMu.RLock()
	defer km.sessionMu.RUnlock()
	session, ok := km.sessions[sessionID]
	return session, ok
}

// GetSessionState returns the persisted SessionState from the session repository
func (km *KeygenManager) GetSessionState(sessionID string) (*types.SessionState, error) {
	if km.sessionRepo == nil {
		return nil, fmt.Errorf("session repo not set")
	}
	return km.sessionRepo.GetSession(sessionID)
}

// ListSessions returns active (pending/running) sessions from the repository
func (km *KeygenManager) ListSessions() ([]*types.SessionState, error) {
	if km.sessionRepo == nil {
		return nil, fmt.Errorf("session repo not set")
	}
	return km.sessionRepo.ListActiveSessions()
}

// CleanupSession — dọn session
func (km *KeygenManager) CleanupSession(sessionID string) {
	km.sessionMu.Lock()
	defer km.sessionMu.Unlock()

	if session, ok := km.sessions[sessionID]; ok {
		km.msgManager.CloseSession(sessionID)
		close(session.outChan)
		delete(km.sessions, sessionID)
	}
}

// Start — khởi chạy TSS protocol (gọi khi tất cả node đã ready)
func (s *KeygenSession) Start() {
	s.log.Info("Received start signal, launching TSS protocol")
	select {
	case s.startChan <- struct{}{}:
	default:
		// Đã gửi tín hiệu rồi
		s.log.Debug("Start signal already sent")
	}
}

// run — chạy session tạo khoá
func (s *KeygenSession) run() {
	s.log.Info("Keygen session started, waiting for start signal")

	// Tạo context timeout
	ctx, cancel := context.WithTimeout(s.ctx, s.timeout)
	defer cancel()

	// Chờ tín hiệu start hoặc timeout
	select {
	case <-s.startChan:
		s.log.Info("Start signal received, starting TSS protocol")
	case <-ctx.Done():
		s.handleError(fmt.Errorf("timeout waiting for start signal"))
		return
	case <-s.msgHandler.Done:
		s.handleError(fmt.Errorf("session closed before start"))
		return
	}

	// Cập nhật trạng thái
	s.mu.Lock()
	s.status = "running"
	s.mu.Unlock()

	// Tạo party TSS
	s.party = keygen.NewLocalParty(s.params, s.outChan, s.endChan).(*keygen.LocalParty)

	// Khởi chạy TSS protocol
	go func() {
		if err := s.party.Start(); err != nil {
			s.errChan <- err.Cause()
		}
	}()

	// Vòng lặp chính
	for {
		select {
		case <-ctx.Done():
			s.handleError(fmt.Errorf("keygen timeout"))
			return

		case msg := <-s.outChan:
			// Gửi tin nhắn TSS
			if err := s.sendMessage(msg); err != nil {
				s.log.WithError(err).Error("Failed to send message")
			}

		case p2pMsg := <-s.msgHandler.MsgChan:
			// Xử lý tin nhắn nhận được
			if err := s.handleMessage(p2pMsg); err != nil {
				s.log.WithError(err).Error("Failed to handle message")
			}

		case result := <-s.endChan:
			// TSS tạo khoá thành công
			s.handleSuccess(result)
			return

		case err := <-s.errChan:
			s.handleError(err)
			return

		case <-s.msgHandler.Done:
			s.handleError(fmt.Errorf("session closed"))
			return
		}
	}
}

// sendMessage — gửi tin nhắn TSS
func (s *KeygenSession) sendMessage(msg tss.Message) error {
	wrapper, err := SerializeMessage(msg)
	if err != nil {
		return err
	}

	data, err := json.Marshal(wrapper)
	if err != nil {
		return err
	}

	dest := msg.GetTo()

	if msg.IsBroadcast() {
		// Phát tán (broadcast)
		return s.msgManager.BroadcastToParties(s.ID, s.NodeIDs, data, 0)
	} else if len(dest) > 0 {
		// Gửi điểm-điểm
		return s.msgManager.SendToParty(s.ID, dest[0].Id, data, 0)
	}

	return nil
}

// handleMessage — xử lý tin nhắn nhận được
func (s *KeygenSession) handleMessage(p2pMsg *types.P2PMessage) error {
	s.log.WithFields(logrus.Fields{
		"from":  p2pMsg.From,
		"round": p2pMsg.Round,
	}).Debug("Received keygen message")

	// Giải tuần tự hóa message wrapper
	var wrapper MessageWrapper
	if err := json.Unmarshal(p2pMsg.Data, &wrapper); err != nil {
		return fmt.Errorf("failed to unmarshal message wrapper: %w", err)
	}

	// Giải mã tin nhắn TSS
	tssMsg, err := DeserializeMessage(&wrapper, s.partyIDs)
	if err != nil {
		return fmt.Errorf("failed to deserialize tss message: %w", err)
	}

	// Cập nhật trạng thái TSS
	ok, tssErr := s.party.Update(tssMsg)
	if tssErr != nil {
		// TSS library may return error with nil cause for duplicate/already-processed messages
		// Only treat as real error if the cause is non-nil
		if tssErr.Cause() != nil {
			return fmt.Errorf("failed to update party: %w", tssErr.Cause())
		}
		// Log but don't fail for errors with nil cause
		s.log.WithField("tss_error", tssErr.Error()).Debug("TSS update returned error with nil cause (possibly duplicate message)")
	}
	if !ok {
		s.log.Debug("Message not yet ready to be processed")
	}

	return nil
}

// handleSuccess — xử lý khi thành công
func (s *KeygenSession) handleSuccess(result *keygen.LocalPartySaveData) {
	s.mu.Lock()
	s.status = "completed"
	s.result = result
	s.mu.Unlock()

	// Lấy public key và địa chỉ
	pubKey, address, err := RecoverPublicKey(result)
	if err != nil {
		s.log.WithError(err).Error("Failed to recover public key")
		return
	}

	s.log.WithFields(logrus.Fields{
		"address":    address,
		"public_key": PublicKeyToHex(pubKey),
	}).Info("Keygen completed successfully")

	// Lưu phân mảnh khóa
	if err := s.keyShareRepo.SaveKeyShare(s.WalletID, s.LocalNodeID, result); err != nil {
		s.log.WithError(err).Error("Failed to save key share")
	}

	// Lưu thông tin ví (mọi node tham gia đều lưu)
	if s.walletRepo != nil {
		walletName := s.WalletName
		if walletName == "" {
			walletName = s.WalletID // nếu không có tên, dùng ID làm tên
		}
		wallet := &types.WalletInfo{
			ID:         s.WalletID,
			Name:       walletName,
			Address:    address,
			PublicKey:  PublicKeyToHex(pubKey),
			Threshold:  s.Threshold,
			TotalParts: s.TotalParts,
			PartyIDs:   s.NodeIDs,
			CreatedAt:  time.Now(),
			UpdatedAt:  time.Now(),
		}
		if err := s.walletRepo.SaveWallet(wallet); err != nil {
			s.log.WithError(err).Error("Failed to save wallet info")
		} else {
			s.log.WithField("wallet_id", s.WalletID).Info("Wallet info saved")
		}
	}

	// Cập nhật trạng thái session
	if err := s.sessionRepo.UpdateSessionStatus(s.ID, "completed"); err != nil {
		s.log.WithError(err).Error("Failed to update session status")
	}
}

// handleError — xử lý lỗi
func (s *KeygenSession) handleError(err error) {
	s.mu.Lock()
	s.status = "failed"
	s.error = err
	s.mu.Unlock()

	s.log.WithError(err).Error("Keygen failed")

	// Cập nhật trạng thái session
	if updateErr := s.sessionRepo.UpdateSessionError(s.ID, err.Error()); updateErr != nil {
		s.log.WithError(updateErr).Error("Failed to update session error")
	}
}

// GetStatus — lấy trạng thái
func (s *KeygenSession) GetStatus() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

// GetResult — lấy kết quả
func (s *KeygenSession) GetResult() (*keygen.LocalPartySaveData, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.status != "completed" {
		return nil, fmt.Errorf("keygen not completed, status: %s", s.status)
	}
	if s.error != nil {
		return nil, s.error
	}
	return s.result, nil
}

// WaitForCompletion — đợi hoàn thành
func (s *KeygenSession) WaitForCompletion(timeout time.Duration) (*keygen.LocalPartySaveData, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		status := s.GetStatus()
		if status == "completed" {
			return s.GetResult()
		}
		if status == "failed" {
			s.mu.RLock()
			err := s.error
			s.mu.RUnlock()
			return nil, err
		}
		<-ticker.C
	}

	return nil, fmt.Errorf("keygen timeout")
}
