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
	registerFakeSigningRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerFakeSigningRoutes(api)
	}
}

// registerFakeSigningRoutes - register fake signing-related handlers
func (s *Server) registerFakeSigningRoutes(api *gin.RouterGroup) {
	k := api.Group("/fake_sign")
	{
		k.POST("", s.handlePrepareFakeSigning)
		k.POST(":id/join", s.handleJoinFakeSigning)
		k.POST(":id/start", s.handleStartFakeSigning)
		k.GET(":id", s.handleGetFakeSigningSession)
		k.GET("", s.handleListFakeSigningSessions)
		k.DELETE(":id", s.handleDeleteFakeSigningSession)
	}
}

// fakeSigningManager - simple manager for tests
type fakeSigningManager struct {
	mu       sync.RWMutex
	sessions map[string]*types.SessionState
}

func newFakeSigningManager() *fakeSigningManager {
	return &fakeSigningManager{
		sessions: make(map[string]*types.SessionState),
	}
}

// prepare: create session (pending)
func (m *fakeSigningManager) Prepare(req *types.SignRequest) *types.SessionState {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := req.RequestID
	if id == "" {
		id = time.Now().Format("20060102150405.000000")
	}

	ss := &types.SessionState{
		ID:        id,
		Type:      "sign",
		WalletID:  req.WalletID,
		Status:    "pending",
		PartyIDs:  req.PartyIDs,
		Threshold: 0,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	m.sessions[id] = ss
	return ss
}

func (m *fakeSigningManager) Join(sessionID string, req *types.SignRequest) (*types.SessionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.sessions[sessionID]; ok {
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

func (m *fakeSigningManager) Start(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.sessions[sessionID]; ok {
		sess.Status = "completed"
		sess.UpdatedAt = time.Now()
		return true
	}
	return false
}

func (m *fakeSigningManager) Get(sessionID string) (*types.SessionState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ss, ok := m.sessions[sessionID]
	return ss, ok
}

func (m *fakeSigningManager) List() []*types.SessionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*types.SessionState
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

func (m *fakeSigningManager) Cleanup(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
}

// helper to return injected fake manager (type-asserted) — placed here to avoid referencing fake type in server.go
func (s *Server) getFakeSigningManager() *fakeSigningManager {
	if s.keygenMgr == nil {
		return nil
	}
	m, ok := s.keygenMgr.(*fakeSigningManager)
	if !ok {
		return nil
	}
	return m
}

// ensureFakeSigningManager - injects a default fake manager for tests
func (s *Server) ensureFakeSigningManager() *fakeSigningManager {
	m := s.getFakeSigningManager()
	if m == nil {
		fm := newFakeSigningManager()
		s.SetKeygenManager(fm) // reuse SetKeygenManager to inject the fake manager
		return fm
	}
	return m
}

// POST /api/v1/fake_sign - prepare
func (s *Server) handlePrepareFakeSigning(c *gin.Context) {
	var req types.SignRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.PartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id and party_ids required")
		return
	}

	m := s.ensureFakeSigningManager()
	sess := m.Prepare(&req)
	successResponse(c, gin.H{"session_id": sess.ID})
}

// POST /api/v1/fake_sign/:id/join
func (s *Server) handleJoinFakeSigning(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	var req types.SignRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	m := s.ensureFakeSigningManager()
	if _, err := m.Join(sessID, &req); err != nil {
		errorResponse(c, http.StatusInternalServerError, "join failed")
		return
	}
	successResponse(c, gin.H{"session_id": sessID})
}

// POST /api/v1/fake_sign/:id/start
func (s *Server) handleStartFakeSigning(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeSigningManager()
	if !m.Start(sessID) {
		errorResponse(c, http.StatusNotFound, "session not found")
		return
	}
	successResponse(c, gin.H{"started": true})
}

// GET /api/v1/fake_sign/:id
func (s *Server) handleGetFakeSigningSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeSigningManager()
	if ss, ok := m.Get(sessID); ok {
		successResponse(c, ss)
		return
	}
	errorResponse(c, http.StatusNotFound, "session not found")
}

// GET /api/v1/fake_sign
func (s *Server) handleListFakeSigningSessions(c *gin.Context) {
	m := s.ensureFakeSigningManager()
	list := m.List()
	successResponse(c, list)
}

// DELETE /api/v1/fake_sign/:id
func (s *Server) handleDeleteFakeSigningSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeSigningManager()
	m.Cleanup(sessID)
	successResponse(c, gin.H{"deleted": true})
}
