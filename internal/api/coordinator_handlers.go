package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/tss"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	registerCoordinatorRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerCoordinatorRoutes(api)
	}
}

func (s *Server) registerCoordinatorRoutes(api *gin.RouterGroup) {
	c := api.Group("/coordinator")
	{
		c.POST("/keygen", s.handleInitiateKeygen)
		c.POST("/sign", s.handleInitiateSign)
		c.GET("/pending/:id", s.handleGetPendingSession)
		c.GET("/pending", s.handleListPending)
	}
}

// helper to get concrete Coordinator from adapter
func (s *Server) getCoordinator() *tss.Coordinator {
	if s.coordinator == nil {
		return nil
	}
	if a, ok := s.coordinator.(*tss.Coordinator); ok {
		return a
	}
	return nil
}

// POST /api/v1/coordinator/keygen
func (s *Server) handleInitiateKeygen(c *gin.Context) {
	coord := s.getCoordinator()
	if coord == nil {
		errorResponse(c, http.StatusServiceUnavailable, "coordinator not set")
		return
	}

	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	// Use request context so cancellation propagates
	sid, err := coord.InitiateKeygen(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"session_id": sid})
}

// POST /api/v1/coordinator/sign
func (s *Server) handleInitiateSign(c *gin.Context) {
	coord := s.getCoordinator()
	if coord == nil {
		errorResponse(c, http.StatusServiceUnavailable, "coordinator not set")
		return
	}

	var req types.SignRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	sid, err := coord.InitiateSign(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"session_id": sid})
}

// GET /api/v1/coordinator/pending/:id
func (s *Server) handleGetPendingSession(c *gin.Context) {
	id := c.Param("id")
	coord := s.getCoordinator()
	if coord == nil {
		errorResponse(c, http.StatusServiceUnavailable, "coordinator not set")
		return
	}

	if ss, ok := coord.GetPendingSessionState(id); ok {
		successResponse(c, ss)
		return
	}

	errorResponse(c, http.StatusNotFound, "session not found")
}

func (s *Server) handleListPending(c *gin.Context) {
	coord := s.getCoordinator()
	if coord == nil {
		errorResponse(c, http.StatusServiceUnavailable, "coordinator not set")
		return
	}

	list := coord.ListPendingSessionStates()
	successResponse(c, list)
}
