package tss

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/p2p"
	"github.com/leducphong21/mpc-core/pkg/types"
)

// Loại tin nhắn điều phối
const (
	MsgTypeKeygenInit  = "keygen_init"
	MsgTypeKeygenJoin  = "keygen_join"
	MsgTypeKeygenReady = "keygen_ready"
	MsgTypeKeygenStart = "keygen_start"
	MsgTypeSignInit    = "sign_init"
	MsgTypeSignJoin    = "sign_join"
	MsgTypeSignReady   = "sign_ready"
	MsgTypeSignStart   = "sign_start"
	MsgTypeReshareInit = "reshare_init"
	MsgTypeReshareJoin = "reshare_join"
	MsgTypeTSSRound    = "tss_round"
)

// KeygenInitMessage — thông điệp khởi tạo tạo khoá
type KeygenInitMessage struct {
	SessionID  string   `json:"session_id"`
	WalletID   string   `json:"wallet_id"`
	WalletName string   `json:"wallet_name"`
	Threshold  int      `json:"threshold"`
	TotalParts int      `json:"total_parts"`
	PartyIDs   []string `json:"party_ids"`
	Initiator  string   `json:"initiator"`
}

// SignInitMessage — thông điệp khởi tạo ký
type SignInitMessage struct {
	SessionID string   `json:"session_id"`
	WalletID  string   `json:"wallet_id"`
	Message   string   `json:"message"`
	PartyIDs  []string `json:"party_ids"`
	Initiator string   `json:"initiator"`
}

// JoinMessage — thông điệp tham gia phiên
type JoinMessage struct {
	SessionID string `json:"session_id"`
	PartyID   string `json:"party_id"`
}

// ReadyMessage — thông điệp sẵn sàng
type ReadyMessage struct {
	SessionID string   `json:"session_id"`
	PartyID   string   `json:"party_id"`
	ReadyList []string `json:"ready_list"`
}

// StartMessage — thông điệp khởi động (do người phát起 broadcast khi tất cả node sẵn sàng)
type StartMessage struct {
	SessionID string `json:"session_id"`
}

// Coordinator — điều phối viên phiên TSS
type Coordinator struct {
	p2pHost      *p2p.P2PHost
	msgManager   *p2p.MessageManager
	keygenMgr    *KeygenManager
	signingMgr   *SigningManager
	resharingMgr *ResharingManager
	localNodeID  string

	// Các phiên đang chờ xử lý
	pendingSessions map[string]*PendingSession
	sessionsMu      sync.RWMutex

	ctx    context.Context
	cancel context.CancelFunc
	log    *logrus.Entry
}

// PendingSession — phiên chờ xử lý
type PendingSession struct {
	ID         string
	Type       string // keygen, sign, reshare
	InitMsg    interface{}
	ReadyNodes map[string]bool
	StartTime  time.Time
}

// NewCoordinator — tạo coordinator
func NewCoordinator(
	p2pHost *p2p.P2PHost,
	msgManager *p2p.MessageManager,
	keygenMgr *KeygenManager,
	signingMgr *SigningManager,
	resharingMgr *ResharingManager,
	localNodeID string,
) *Coordinator {
	ctx, cancel := context.WithCancel(context.Background())

	c := &Coordinator{
		p2pHost:         p2pHost,
		msgManager:      msgManager,
		keygenMgr:       keygenMgr,
		signingMgr:      signingMgr,
		resharingMgr:    resharingMgr,
		localNodeID:     localNodeID,
		pendingSessions: make(map[string]*PendingSession),
		ctx:             ctx,
		cancel:          cancel,
		log:             logrus.WithField("component", "coordinator"),
	}

	return c
}

// Start — khởi động coordinator
func (c *Coordinator) Start() error {
	// Đăng ký bộ xử lý tin nhắn
	c.p2pHost.RegisterHandler(MsgTypeKeygenInit, c.handleKeygenInit)
	c.p2pHost.RegisterHandler(MsgTypeKeygenJoin, c.handleKeygenJoin)
	c.p2pHost.RegisterHandler(MsgTypeKeygenReady, c.handleKeygenReady)
	c.p2pHost.RegisterHandler(MsgTypeKeygenStart, c.handleKeygenStart)
	c.p2pHost.RegisterHandler(MsgTypeSignInit, c.handleSignInit)
	c.p2pHost.RegisterHandler(MsgTypeSignJoin, c.handleSignJoin)
	c.p2pHost.RegisterHandler(MsgTypeSignReady, c.handleSignReady)
	c.p2pHost.RegisterHandler(MsgTypeSignStart, c.handleSignStart)
	c.p2pHost.RegisterHandler(MsgTypeTSSRound, c.handleTSSRound)

	// Đăng ký chủ đề TSS trên PubSub nếu có
	if ps := c.p2pHost.GetPubSub(); ps != nil {
		ps.Subscribe("tss/coordinate")
	}

	c.log.Info("Coordinator started")
	return nil
}

// Stop — dừng coordinator
func (c *Coordinator) Stop() error {
	c.cancel()
	c.log.Info("Coordinator stopped")
	return nil
}

// InitiateKeygen — phát起 quá trình tạo khoá
func (c *Coordinator) InitiateKeygen(ctx context.Context, req *types.KeygenRequest) (string, error) {
	sessionID := uuid.New().String()

	c.log.WithFields(logrus.Fields{
		"session_id": sessionID,
		"wallet_id":  req.WalletID,
		"threshold":  req.Threshold,
		"parties":    req.PartyIDs,
	}).Info("Initiating keygen")

	// Tạo thông điệp khởi tạo
	initMsg := &KeygenInitMessage{
		SessionID:  sessionID,
		WalletID:   req.WalletID,
		WalletName: req.WalletName,
		Threshold:  req.Threshold,
		TotalParts: req.TotalParts,
		PartyIDs:   req.PartyIDs,
		Initiator:  c.localNodeID,
	}

	// Tạo phiên chờ xử lý
	pending := &PendingSession{
		ID:         sessionID,
		Type:       "keygen",
		InitMsg:    initMsg,
		ReadyNodes: make(map[string]bool),
		StartTime:  time.Now(),
	}

	c.sessionsMu.Lock()
	c.pendingSessions[sessionID] = pending
	c.sessionsMu.Unlock()

	// Broadcast thông điệp khởi tạo
	data, _ := json.Marshal(initMsg)
	p2pMsg := &types.P2PMessage{
		Type:      MsgTypeKeygenInit,
		SessionID: sessionID,
		From:      c.localNodeID,
		Data:      data,
		Timestamp: time.Now().UnixNano(),
	}

	if err := c.p2pHost.BroadcastMessage(p2pMsg); err != nil {
		return "", fmt.Errorf("failed to broadcast keygen init: %w", err)
	}

	// Gắn SessionID vào request
	req.SessionID = sessionID

	// Người phát tạo phiên cục bộ (sẵn sàng nhận tin nhắn nhưng chưa khởi chạy TSS)
	session, err := c.keygenMgr.PrepareKeygen(ctx, req)
	if err != nil {
		return "", fmt.Errorf("failed to prepare keygen: %w", err)
	}

	// Đánh dấu bản thân đã sẵn sàng
	c.sessionsMu.Lock()
	pending.ReadyNodes[c.localNodeID] = true
	c.sessionsMu.Unlock()

	// Chờ tất cả node sẵn sàng (nhận đủ Ready)
	if err := c.waitForReady(ctx, sessionID, req.PartyIDs); err != nil {
		return "", err
	}

	c.log.WithField("session_id", sessionID).Info("All parties ready, broadcasting start signal")

	// Broadcast tín hiệu khởi động
	startMsg := &StartMessage{SessionID: sessionID}
	startData, _ := json.Marshal(startMsg)
	startP2PMsg := &types.P2PMessage{
		Type:      MsgTypeKeygenStart,
		SessionID: sessionID,
		From:      c.localNodeID,
		Data:      startData,
		Timestamp: time.Now().UnixNano(),
	}
	if err := c.p2pHost.BroadcastMessage(startP2PMsg); err != nil {
		return "", fmt.Errorf("failed to broadcast keygen start: %w", err)
	}

	// Khởi chạy TSS cục bộ
	session.Start()

	return sessionID, nil
}

// InitiateSign — phát quá trình ký
func (c *Coordinator) InitiateSign(ctx context.Context, req *types.SignRequest) (string, error) {
	sessionID := req.RequestID
	if sessionID == "" {
		sessionID = uuid.New().String()
		req.RequestID = sessionID
	}

	c.log.WithFields(logrus.Fields{
		"session_id": sessionID,
		"wallet_id":  req.WalletID,
		"parties":    req.PartyIDs,
	}).Info("Initiating signing")

	// Tạo thông điệp khởi tạo
	initMsg := &SignInitMessage{
		SessionID: sessionID,
		WalletID:  req.WalletID,
		Message:   req.Message,
		PartyIDs:  req.PartyIDs,
		Initiator: c.localNodeID,
	}

	// Tạo phiên chờ xử lý
	pending := &PendingSession{
		ID:         sessionID,
		Type:       "sign",
		InitMsg:    initMsg,
		ReadyNodes: make(map[string]bool),
		StartTime:  time.Now(),
	}

	c.sessionsMu.Lock()
	c.pendingSessions[sessionID] = pending
	c.sessionsMu.Unlock()

	// Broadcast thông điệp khởi tạo
	data, _ := json.Marshal(initMsg)
	p2pMsg := &types.P2PMessage{
		Type:      MsgTypeSignInit,
		SessionID: sessionID,
		From:      c.localNodeID,
		Data:      data,
		Timestamp: time.Now().UnixNano(),
	}

	if err := c.p2pHost.BroadcastMessage(p2pMsg); err != nil {
		return "", fmt.Errorf("failed to broadcast sign init: %w", err)
	}

	// Người phát tạo phiên cục bộ (sẵn sàng nhận tin nhắn nhưng chưa khởi chạy TSS)
	session, err := c.signingMgr.PrepareSigning(ctx, req)
	if err != nil {
		return "", fmt.Errorf("failed to prepare signing: %w", err)
	}

	// Đánh dấu bản thân đã sẵn sàng
	c.sessionsMu.Lock()
	pending.ReadyNodes[c.localNodeID] = true
	c.sessionsMu.Unlock()

	// Chờ tất cả node sẵn sàng
	if err := c.waitForReady(ctx, sessionID, req.PartyIDs); err != nil {
		return "", err
	}

	c.log.WithField("session_id", sessionID).Info("All parties ready, broadcasting start signal")

	// Broadcast tín hiệu khởi động
	startMsg := &StartMessage{SessionID: sessionID}
	startData, _ := json.Marshal(startMsg)
	startP2PMsg := &types.P2PMessage{
		Type:      MsgTypeSignStart,
		SessionID: sessionID,
		From:      c.localNodeID,
		Data:      startData,
		Timestamp: time.Now().UnixNano(),
	}
	if err := c.p2pHost.BroadcastMessage(startP2PMsg); err != nil {
		return "", fmt.Errorf("failed to broadcast sign start: %w", err)
	}

	// Khởi chạy TSS cục bộ
	session.Start()

	return sessionID, nil
}

// waitForReady — chờ tất cả node sẵn sàng
func (c *Coordinator) waitForReady(ctx context.Context, sessionID string, partyIDs []string) error {
	timeout := time.After(30 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return fmt.Errorf("timeout waiting for parties to be ready")
		case <-ticker.C:
			c.sessionsMu.RLock()
			pending, ok := c.pendingSessions[sessionID]
			c.sessionsMu.RUnlock()

			if !ok {
				return fmt.Errorf("session not found")
			}

			allReady := true
			for _, pid := range partyIDs {
				if !pending.ReadyNodes[pid] {
					allReady = false
					break
				}
			}

			if allReady {
				c.log.WithField("session_id", sessionID).Info("All parties ready")
				return nil
			}
		}
	}
}

// handleKeygenInit — xử lý thông điệp khởi tạo keygen
func (c *Coordinator) handleKeygenInit(msg *types.P2PMessage) error {
	var initMsg KeygenInitMessage
	if err := json.Unmarshal(msg.Data, &initMsg); err != nil {
		return err
	}

	c.log.WithFields(logrus.Fields{
		"session_id": initMsg.SessionID,
		"wallet_id":  initMsg.WalletID,
		"initiator":  initMsg.Initiator,
	}).Info("Received keygen init")

	// Kiểm tra xem có phải là thành viên tham gia không
	isParty := false
	for _, pid := range initMsg.PartyIDs {
		if pid == c.localNodeID {
			isParty = true
			break
		}
	}

	if !isParty {
		c.log.Debug("Not a party member, ignoring")
		return nil
	}

	// Tạo phiên chờ xử lý
	pending := &PendingSession{
		ID:         initMsg.SessionID,
		Type:       "keygen",
		InitMsg:    &initMsg,
		ReadyNodes: make(map[string]bool),
		StartTime:  time.Now(),
	}

	c.sessionsMu.Lock()
	c.pendingSessions[initMsg.SessionID] = pending
	c.sessionsMu.Unlock()

	// Chuẩn bị phiên keygen (tạo phiên nhưng không khởi chạy TSS)
	req := &types.KeygenRequest{
		WalletID:   initMsg.WalletID,
		WalletName: initMsg.WalletName,
		Threshold:  initMsg.Threshold,
		TotalParts: initMsg.TotalParts,
		PartyIDs:   initMsg.PartyIDs,
		SessionID:  initMsg.SessionID,
	}

	// Tạo phiên để đảm bảo nhận được các tin nhắn TSS sau này
	_, err := c.keygenMgr.PrepareKeygen(c.ctx, req)
	if err != nil {
		c.log.WithError(err).Error("Failed to prepare keygen")
		return err
	}

	// Khi phiên đã sẵn sàng, gửi thông điệp Ready
	readyMsg := &ReadyMessage{
		SessionID: initMsg.SessionID,
		PartyID:   c.localNodeID,
	}
	data, _ := json.Marshal(readyMsg)
	p2pMsg := &types.P2PMessage{
		Type:      MsgTypeKeygenReady,
		SessionID: initMsg.SessionID,
		From:      c.localNodeID,
		Data:      data,
		Timestamp: time.Now().UnixNano(),
	}

	if err := c.p2pHost.BroadcastMessage(p2pMsg); err != nil {
		c.log.WithError(err).Error("Failed to send ready message")
	}

	return nil
}

// handleKeygenJoin — xử lý thông điệp tham gia keygen
func (c *Coordinator) handleKeygenJoin(msg *types.P2PMessage) error {
	var joinMsg JoinMessage
	if err := json.Unmarshal(msg.Data, &joinMsg); err != nil {
		return err
	}

	c.log.WithFields(logrus.Fields{
		"session_id": joinMsg.SessionID,
		"party_id":   joinMsg.PartyID,
	}).Debug("Received keygen join")

	c.sessionsMu.Lock()
	if pending, ok := c.pendingSessions[joinMsg.SessionID]; ok {
		pending.ReadyNodes[joinMsg.PartyID] = true
	}
	c.sessionsMu.Unlock()

	return nil
}

// handleKeygenReady — xử lý thông điệp Ready của keygen
func (c *Coordinator) handleKeygenReady(msg *types.P2PMessage) error {
	var readyMsg ReadyMessage
	if err := json.Unmarshal(msg.Data, &readyMsg); err != nil {
		return err
	}

	c.log.WithFields(logrus.Fields{
		"session_id": readyMsg.SessionID,
		"party_id":   readyMsg.PartyID,
	}).Debug("Received keygen ready")

	c.sessionsMu.Lock()
	if pending, ok := c.pendingSessions[readyMsg.SessionID]; ok {
		pending.ReadyNodes[readyMsg.PartyID] = true
	}
	c.sessionsMu.Unlock()

	return nil
}

// handleKeygenStart — xử lý thông điệp khởi động keygen
func (c *Coordinator) handleKeygenStart(msg *types.P2PMessage) error {
	var startMsg StartMessage
	if err := json.Unmarshal(msg.Data, &startMsg); err != nil {
		return err
	}

	c.log.WithField("session_id", startMsg.SessionID).Info("Received keygen start signal")

	// Lấy phiên và khởi chạy TSS
	session, ok := c.keygenMgr.GetSession(startMsg.SessionID)
	if !ok {
		c.log.WithField("session_id", startMsg.SessionID).Warn("Keygen session not found")
		return nil
	}

	session.Start()
	return nil
}

// handleSignInit — xử lý thông điệp khởi tạo ký
func (c *Coordinator) handleSignInit(msg *types.P2PMessage) error {
	var initMsg SignInitMessage
	if err := json.Unmarshal(msg.Data, &initMsg); err != nil {
		return err
	}

	c.log.WithFields(logrus.Fields{
		"session_id": initMsg.SessionID,
		"wallet_id":  initMsg.WalletID,
		"initiator":  initMsg.Initiator,
	}).Info("Received sign init")

	// Kiểm tra xem có phải là thành viên tham gia không
	isParty := false
	for _, pid := range initMsg.PartyIDs {
		if pid == c.localNodeID {
			isParty = true
			break
		}
	}

	if !isParty {
		return nil
	}

	// Tạo phiên chờ xử lý
	pending := &PendingSession{
		ID:         initMsg.SessionID,
		Type:       "sign",
		InitMsg:    &initMsg,
		ReadyNodes: make(map[string]bool),
		StartTime:  time.Now(),
	}

	c.sessionsMu.Lock()
	c.pendingSessions[initMsg.SessionID] = pending
	c.sessionsMu.Unlock()

	// Chuẩn bị phiên ký (tạo phiên nhưng không khởi chạy TSS)
	req := &types.SignRequest{
		WalletID:  initMsg.WalletID,
		Message:   initMsg.Message,
		PartyIDs:  initMsg.PartyIDs,
		RequestID: initMsg.SessionID,
	}

	// Tạo phiên để đảm bảo nhận được các tin nhắn TSS sau này
	_, err := c.signingMgr.PrepareSigning(c.ctx, req)
	if err != nil {
		c.log.WithError(err).Error("Failed to prepare signing")
		return err
	}

	// Khi phiên đã sẵn sàng, gửi thông điệp Ready
	readyMsg := &ReadyMessage{
		SessionID: initMsg.SessionID,
		PartyID:   c.localNodeID,
	}
	data, _ := json.Marshal(readyMsg)
	p2pMsg := &types.P2PMessage{
		Type:      MsgTypeSignReady,
		SessionID: initMsg.SessionID,
		From:      c.localNodeID,
		Data:      data,
		Timestamp: time.Now().UnixNano(),
	}

	c.p2pHost.BroadcastMessage(p2pMsg)

	return nil
}

// handleSignJoin — xử lý thông điệp tham gia ký (dành cho tương thích)
func (c *Coordinator) handleSignJoin(msg *types.P2PMessage) error {
	var joinMsg JoinMessage
	if err := json.Unmarshal(msg.Data, &joinMsg); err != nil {
		return err
	}

	c.sessionsMu.Lock()
	if pending, ok := c.pendingSessions[joinMsg.SessionID]; ok {
		pending.ReadyNodes[joinMsg.PartyID] = true
	}
	c.sessionsMu.Unlock()

	return nil
}

// handleSignReady — xử lý thông điệp Ready của ký
func (c *Coordinator) handleSignReady(msg *types.P2PMessage) error {
	var readyMsg ReadyMessage
	if err := json.Unmarshal(msg.Data, &readyMsg); err != nil {
		return err
	}

	c.log.WithFields(logrus.Fields{
		"session_id": readyMsg.SessionID,
		"party_id":   readyMsg.PartyID,
	}).Debug("Received sign ready")

	c.sessionsMu.Lock()
	if pending, ok := c.pendingSessions[readyMsg.SessionID]; ok {
		pending.ReadyNodes[readyMsg.PartyID] = true
	}
	c.sessionsMu.Unlock()

	return nil
}

// handleSignStart — xử lý thông điệp khởi động ký
func (c *Coordinator) handleSignStart(msg *types.P2PMessage) error {
	var startMsg StartMessage
	if err := json.Unmarshal(msg.Data, &startMsg); err != nil {
		return err
	}

	c.log.WithField("session_id", startMsg.SessionID).Info("Received sign start signal")

	// Lấy phiên và khởi chạy TSS
	session, ok := c.signingMgr.GetSession(startMsg.SessionID)
	if !ok {
		c.log.WithField("session_id", startMsg.SessionID).Warn("Sign session not found")
		return nil
	}

	session.Start()
	return nil
}

// handleTSSRound — xử lý tin nhắn vòng TSS (định tuyến tới phiên tương ứng)
func (c *Coordinator) handleTSSRound(msg *types.P2PMessage) error {
	// Định tuyến tới phiên tương ứng
	if !c.msgManager.SendToSession(msg.SessionID, msg) {
		c.log.WithField("session_id", msg.SessionID).Debug("Session not found or closed")
	}
	return nil
}

// GetPendingSessionState - return a types.SessionState for a pending session (safe exported accessor)
func (c *Coordinator) GetPendingSessionState(sessionID string) (*types.SessionState, bool) {
	c.sessionsMu.RLock()
	pending, ok := c.pendingSessions[sessionID]
	c.sessionsMu.RUnlock()
	if !ok {
		return nil, false
	}

	ss := &types.SessionState{
		ID:        pending.ID,
		Type:      pending.Type,
		Status:    "pending",
		PartyIDs:  []string{},
		CreatedAt: pending.StartTime,
		UpdatedAt: pending.StartTime,
	}

	// extract wallet id / party ids / threshold if possible
	switch v := pending.InitMsg.(type) {
	case *KeygenInitMessage:
		ss.WalletID = v.WalletID
		ss.PartyIDs = v.PartyIDs
		ss.Threshold = v.Threshold
	case *SignInitMessage:
		ss.WalletID = v.WalletID
		ss.PartyIDs = v.PartyIDs
	default:
		// unknown init type; leave minimal fields
	}

	return ss, true
}

// ListPendingSessionStates - return list of pending session states
func (c *Coordinator) ListPendingSessionStates() []*types.SessionState {
	c.sessionsMu.RLock()
	defer c.sessionsMu.RUnlock()

	out := make([]*types.SessionState, 0, len(c.pendingSessions))
	for _, pending := range c.pendingSessions {
		ss := &types.SessionState{
			ID:        pending.ID,
			Type:      pending.Type,
			Status:    "pending",
			PartyIDs:  []string{},
			CreatedAt: pending.StartTime,
			UpdatedAt: pending.StartTime,
		}
		switch v := pending.InitMsg.(type) {
		case *KeygenInitMessage:
			ss.WalletID = v.WalletID
			ss.PartyIDs = v.PartyIDs
			ss.Threshold = v.Threshold
		case *SignInitMessage:
			ss.WalletID = v.WalletID
			ss.PartyIDs = v.PartyIDs
		}
		out = append(out, ss)
	}

	return out
}
