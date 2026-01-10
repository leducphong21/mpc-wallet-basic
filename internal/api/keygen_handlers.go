package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/tss"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	// register the route hook so server.setupRoutes will call it if present
	registerKeygenRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerKeygenRoutes(api)
	}
}

// registerKeygenRoutes - register keygen-related handlers
func (s *Server) registerKeygenRoutes(api *gin.RouterGroup) {
	k := api.Group("/keygen")
	{
		k.POST("", s.handlePrepareKeygen)
		k.POST(":id/join", s.handleJoinKeygen)
		k.POST(":id/start", s.handleStartKeygen)
		k.GET(":id", s.handleGetSession)
		k.GET("", s.handleListSessions)
		k.DELETE(":id", s.handleDeleteSession)
	}
}

// Exported registration function used by server.go
func RegisterKeygenRoutes(api *gin.RouterGroup, s *Server) {
	s.registerKeygenRoutes(api)
}

// helper to access keygen manager
func (s *Server) getKeygenManager() *tss.KeygenManager {
	if s.keygenMgr == nil {
		return nil
	}
	m, ok := s.keygenMgr.(*tss.KeygenManager)
	if !ok {
		return nil
	}
	return m
}

// POST /api/v1/keygen - prepare (or create) a keygen session
func (s *Server) handlePrepareKeygen(c *gin.Context) {
	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.WalletID == "" || len(req.PartyIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "wallet_id and party_ids are required")
		return
	}

	sess, err := km.PrepareKeygen(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"session_id": sess.ID})
}

// POST /api/v1/keygen/:id/join - join an existing keygen session
func (s *Server) handleJoinKeygen(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	sess, err := km.JoinKeygen(c.Request.Context(), sessID, &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"session_id": sess.ID})
}

// POST /api/v1/keygen/:id/start - start a prepared session
func (s *Server) handleStartKeygen(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	// Try to find session and start it
	sess, ok := km.GetSession(sessID)
	if !ok {
		errorResponse(c, http.StatusNotFound, "session not found")
		return
	}

	// Start is asynchronous; return accepted
	sess.Start()
	successResponse(c, gin.H{"started": true})
}

// GET /api/v1/keygen/:id - get session state and result if completed
func (s *Server) handleGetSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	ss, err := km.GetSessionState(sessID)
	if err != nil {
		errorResponse(c, http.StatusNotFound, "session not found")
		return
	}

	successResponse(c, ss)
}

// GET /api/v1/keygen - list active sessions (pending/running)
func (s *Server) handleListSessions(c *gin.Context) {
	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	list, err := km.ListSessions()
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, "failed to list sessions")
		return
	}

	// convert to slice of SessionState for response
	out := make([]types.SessionState, 0, len(list))
	for _, sst := range list {
		out = append(out, *sst)
	}

	successResponse(c, out)
}

// DELETE /api/v1/keygen/:id - cleanup a session
func (s *Server) handleDeleteSession(c *gin.Context) {
	sessID := c.Param("id")
	if sessID == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	km := s.getKeygenManager()
	if km == nil {
		errorResponse(c, http.StatusServiceUnavailable, "keygen manager not set")
		return
	}

	km.CleanupSession(sessID)
	successResponse(c, gin.H{"deleted": true})
}
