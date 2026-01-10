package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	registerFakeResharingRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerFakeResharingRoutes(api)
	}
}

func (s *Server) registerFakeResharingRoutes(api *gin.RouterGroup) {
	r := api.Group("/fake_reshare")
	{
		r.POST("", s.handlePrepareFakeResharing)
		r.POST(":id/join", s.handleJoinFakeResharing)
		r.POST(":id/start", s.handleStartFakeResharing)
		r.GET(":id", s.handleGetFakeResharingSession)
		r.GET("", s.handleListFakeResharingSessions)
		r.DELETE(":id", s.handleDeleteFakeResharingSession)
	}
}

// fakeResharingManager - simple manager for tests
type fakeResharingManager struct {
	mu       sync.RWMutex
	sessions map[string]*types.SessionState
}

func newFakeResharingManager() *fakeResharingManager {
	return &fakeResharingManager{
		sessions: make(map[string]*types.SessionState),
	}
}

func (m *fakeResharingManager) Prepare(req *types.ResharingRequest) *types.SessionState {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := time.Now().Format("20060102150405.000000")
	ss := &types.SessionState{
		ID:        id,
		Type:      "resharing",
		WalletID:  req.WalletID,
		Status:    "pending",
		PartyIDs:  append(req.OldPartyIDs, req.NewPartyIDs...),
		Threshold: req.NewThreshold,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	m.sessions[id] = ss
	return ss
}

func (m *fakeResharingManager) Join(sessionID string, req *types.ResharingRequest) (*types.SessionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess, ok := m.sessions[sessionID]; ok {
		// add parties if missing
		for _, pid := range append(req.OldPartyIDs, req.NewPartyIDs...) {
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

func (m *fakeResharingManager) Start(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess, ok := m.sessions[sessionID]; ok {
		sess.Status = "completed"
		sess.UpdatedAt = time.Now()
		return true
	}
	return false
}

func (m *fakeResharingManager) Get(sessionID string) (*types.SessionState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ss, ok := m.sessions[sessionID]
	return ss, ok
}

func (m *fakeResharingManager) List() []*types.SessionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*types.SessionState
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

func (m *fakeResharingManager) Cleanup(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
}

// helper to return injected fake manager
func (s *Server) getFakeResharingManager() *fakeResharingManager {
	if s.keygenMgr == nil {
		return nil
	}
	m, ok := s.keygenMgr.(*fakeResharingManager)
	if !ok {
		return nil
	}
	return m
}

func (s *Server) ensureFakeResharingManager() *fakeResharingManager {
	m := s.getFakeResharingManager()
	if m == nil {
		fm := newFakeResharingManager()
		s.SetKeygenManager(fm) // reuse setter
		return fm
	}
	return m
}

// POST /api/v1/fake_reshare - prepare
func (s *Server) handlePrepareFakeResharing(c *gin.Context) {
	var req types.ResharingRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.NewPartyIDs) == 0 || len(req.OldPartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id, old_party_ids and new_party_ids required")
		return
	}
	m := s.ensureFakeResharingManager()
	sess := m.Prepare(&req)
	successResponse(c, gin.H{"session_id": sess.ID})
}

func (s *Server) handleJoinFakeResharing(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	var req types.ResharingRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	m := s.ensureFakeResharingManager()
	if _, err := m.Join(sessID, &req); err != nil {
		errorResponse(c, http.StatusInternalServerError, "join failed")
		return
	}
	successResponse(c, gin.H{"session_id": sessID})
}

func (s *Server) handleStartFakeResharing(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeResharingManager()
	if !m.Start(sessID) {
		errorResponse(c, http.StatusNotFound, "session not found")
		return
	}
	successResponse(c, gin.H{"started": true})
}

func (s *Server) handleGetFakeResharingSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeResharingManager()
	if ss, ok := m.Get(sessID); ok {
		successResponse(c, ss)
		return
	}
	errorResponse(c, http.StatusNotFound, "session not found")
}

func (s *Server) handleListFakeResharingSessions(c *gin.Context) {
	m := s.ensureFakeResharingManager()
	list := m.List()
	successResponse(c, list)
}

func (s *Server) handleDeleteFakeResharingSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	m := s.ensureFakeResharingManager()
	m.Cleanup(sessID)
	successResponse(c, gin.H{"deleted": true})
}
