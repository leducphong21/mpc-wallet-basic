package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	// register the route hook so server.setupRoutes will call it if present
	registerFakeKeygenRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerFakeKeygenRoutes(api)
	}
}

// registerFakeKeygenRoutes - register fake keygen-related handlers
func (s *Server) registerFakeKeygenRoutes(api *gin.RouterGroup) {
	k := api.Group("/fake_keygen")
	{
		k.POST("", s.handlePrepareFakeKeygen)
		k.POST(":id/join", s.handleJoinFakeKeygen)
		k.POST(":id/start", s.handleStartFakeKeygen)
		k.GET(":id", s.handleGetFakeSession)
		k.GET("", s.handleListFakeSessions)
		k.DELETE(":id", s.handleDeleteFakeSession)
	}
}

// fakeKeygenManager - manager đơn giản để test
type fakeKeygenManager struct {
	mu       sync.RWMutex
	sessions map[string]*types.SessionState
}

func newFakeKeygenManager() *fakeKeygenManager {
	return &fakeKeygenManager{
		sessions: make(map[string]*types.SessionState),
	}
}

// prepare: tạo session (pending)
func (m *fakeKeygenManager) Prepare(req *types.KeygenRequest) *types.SessionState {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := req.SessionID
	if id == "" {
		id = time.Now().Format("20060102150405.000000")
	}

	ss := &types.SessionState{
		ID:        id,
		Type:      "keygen",
		WalletID:  req.WalletID,
		Status:    "pending",
		PartyIDs:  req.PartyIDs,
		Threshold: req.Threshold,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	m.sessions[id] = ss
	return ss
}

func (m *fakeKeygenManager) Join(sessionID string, req *types.KeygenRequest) (*types.SessionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.sessions[sessionID]; ok {
		// add party ids if missing
		for _, pid := range req.PartyIDs {
			found := false
			for _, ex := range sess.PartyIDs {
				if ex == pid {
					found = true
					break
				}
			}
			if !found {
				sess.PartyIDs = append(sess.PartyIDs, pid)
			}
		}
		sess.UpdatedAt = time.Now()
		return sess, nil
	}
	return nil, nil
}

func (m *fakeKeygenManager) Start(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.sessions[sessionID]; ok {
		sess.Status = "completed"
		sess.UpdatedAt = time.Now()
		return true
	}
	return false
}

func (m *fakeKeygenManager) Get(sessionID string) (*types.SessionState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ss, ok := m.sessions[sessionID]
	return ss, ok
}

func (m *fakeKeygenManager) List() []*types.SessionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*types.SessionState
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

func (m *fakeKeygenManager) Cleanup(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
}

// helper to return injected fake manager (type-asserted) — placed here to avoid referencing fake type in server.go
func (s *Server) getFakeKeygenManager() *fakeKeygenManager {
	if s.keygenMgr == nil {
		return nil
	}
	m, ok := s.keygenMgr.(*fakeKeygenManager)
	if !ok {
		return nil
	}
	return m
}

// handlers using fake manager
func (s *Server) ensureFakeManager() *fakeKeygenManager {
	m := s.getFakeKeygenManager()
	if m == nil {
		// inject a default fake manager so tests can hit endpoints without setting server.SetKeygenManager
		fm := newFakeKeygenManager()
		s.SetKeygenManager(fm)
		return fm
	}
	return m
}

// POST /api/v1/fake_keygen - prepare
func (s *Server) handlePrepareFakeKeygen(c *gin.Context) {
	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.PartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id and party_ids required")
		return
	}

	m := s.ensureFakeManager()
	sess := m.Prepare(&req)
	successResponse(c, gin.H{"session_id": sess.ID})
}

// POST /api/v1/fake_keygen/:id/join
func (s *Server) handleJoinFakeKeygen(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	m := s.ensureFakeManager()
	if _, err := m.Join(sessID, &req); err != nil {
		errorResponse(c, http.StatusInternalServerError, "join failed")
		return
	}
	successResponse(c, gin.H{"session_id": sessID})
}

// POST /api/v1/fake_keygen/:id/start
func (s *Server) handleStartFakeKeygen(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeManager()
	if !m.Start(sessID) {
		errorResponse(c, http.StatusNotFound, "session not found")
		return
	}
	successResponse(c, gin.H{"started": true})
}

// GET /api/v1/fake_keygen/:id
func (s *Server) handleGetFakeSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeManager()
	if ss, ok := m.Get(sessID); ok {
		successResponse(c, ss)
		return
	}
	errorResponse(c, http.StatusNotFound, "session not found")
}

// GET /api/v1/fake_keygen
func (s *Server) handleListFakeSessions(c *gin.Context) {
	m := s.ensureFakeManager()
	list := m.List()
	successResponse(c, list)
}

// DELETE /api/v1/fake_keygen/:id
func (s *Server) handleDeleteFakeSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeManager()
	m.Cleanup(sessID)
	successResponse(c, gin.H{"deleted": true})
}
