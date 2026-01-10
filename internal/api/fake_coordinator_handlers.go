package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	// Register fake coordinator routes using the fake hook
	registerFakeCoordinatorRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerFakeCoordinatorRoutes(api)
	}
}

func (s *Server) registerFakeCoordinatorRoutes(api *gin.RouterGroup) {
	k := api.Group("/fake_coordinator")
	{
		k.POST("/keygen", s.handleFakeInitiateKeygen)
		k.POST("/sign", s.handleFakeInitiateSign)
		k.GET("/pending", s.handleFakeListPending)
		k.DELETE("/pending/:id", s.handleFakeDeletePending)
	}
}

// simple fake coordinator which records pending sessions
type fakeCoordinator struct {
	mu       sync.RWMutex
	sessions map[string]*types.SessionState
}

func newFakeCoordinator() *fakeCoordinator {
	return &fakeCoordinator{sessions: make(map[string]*types.SessionState)}
}

func (f *fakeCoordinator) PrepareKeygen(req *types.KeygenRequest) string {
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
	f.mu.Lock()
	f.sessions[id] = ss
	f.mu.Unlock()
	return id
}

func (f *fakeCoordinator) PrepareSign(req *types.SignRequest) string {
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
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	f.mu.Lock()
	f.sessions[id] = ss
	f.mu.Unlock()
	return id
}

func (f *fakeCoordinator) List() []*types.SessionState {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]*types.SessionState, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out
}

func (f *fakeCoordinator) Delete(id string) {
	f.mu.Lock()
	delete(f.sessions, id)
	f.mu.Unlock()
}

// helper to get or create fake coordinator instance from server.keygenMgr (reusing existing injection slot)
func (s *Server) getOrCreateFakeCoordinator() *fakeCoordinator {
	m := s.keygenMgr
	if m == nil {
		fc := newFakeCoordinator()
		s.SetKeygenManager(fc)
		return fc
	}
	if fc, ok := m.(*fakeCoordinator); ok {
		return fc
	}
	// if not matching type, replace
	fc := newFakeCoordinator()
	s.SetKeygenManager(fc)
	return fc
}

// POST /api/v1/fake_coordinator/keygen
func (s *Server) handleFakeInitiateKeygen(c *gin.Context) {
	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.PartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id and party_ids required")
		return
	}

	fc := s.getOrCreateFakeCoordinator()
	id := fc.PrepareKeygen(&req)
	successResponse(c, gin.H{"session_id": id})
}

// POST /api/v1/fake_coordinator/sign
func (s *Server) handleFakeInitiateSign(c *gin.Context) {
	var req types.SignRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.PartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id and party_ids required")
		return
	}

	fc := s.getOrCreateFakeCoordinator()
	id := fc.PrepareSign(&req)
	successResponse(c, gin.H{"session_id": id})
}

func (s *Server) handleFakeListPending(c *gin.Context) {
	fc := s.getOrCreateFakeCoordinator()
	list := fc.List()
	successResponse(c, list)
}

func (s *Server) handleFakeDeletePending(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	fc := s.getOrCreateFakeCoordinator()
	fc.Delete(id)
	successResponse(c, gin.H{"deleted": true})
}
