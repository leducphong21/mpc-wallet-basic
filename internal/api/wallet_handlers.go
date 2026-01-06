package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/storage"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	// register the route hook so server.setupRoutes will call it if present
	registerWalletRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerWalletRoutes(api)
	}
}

// registerWalletRoutes - register wallet-related handlers
func (s *Server) registerWalletRoutes(api *gin.RouterGroup) {
	w := api.Group("/wallets")
	{
		w.POST("", s.handleCreateOrUpdateWallet)
		w.GET("", s.handleListWallets)
		w.GET(":id", s.handleGetWallet)
		w.GET("/address/:address", s.handleGetWalletByAddress)
		w.DELETE(":id", s.handleDeleteWallet)
	}
}

// Exported registration function used by server.go
func RegisterWalletRoutes(api *gin.RouterGroup, s *Server) {
	s.registerWalletRoutes(api)
}

// helper to access wallet repo
func (s *Server) getWalletRepo() *storage.WalletRepository {
	return s.walletRepo
}

// POST /api/v1/wallets - create or update (upsert)
func (s *Server) handleCreateOrUpdateWallet(c *gin.Context) {
	r := s.getWalletRepo()
	if r == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet repo not set")
		return
	}

	var req types.WalletInfo
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.ID == "" || req.Address == "" {
		errorResponse(c, http.StatusBadRequest, "id and address are required")
		return
	}

	// Set timestamps if not present; SaveWallet will update UpdatedAt
	if req.CreatedAt.IsZero() {
		req.CreatedAt = time.Now()
	}

	if err := r.SaveWallet(&req); err != nil {
		s.log.WithField("wallet_id", req.ID).WithField("address", req.Address).Errorf("save wallet failed: %v", err)
		errorResponse(c, http.StatusInternalServerError, fmt.Sprintf("save failed: %v", err))
		return
	}

	// Log info only when wallet saved
	s.log.WithField("wallet_id", req.ID).WithField("address", req.Address).Info("wallet saved")

	successResponse(c, req)
}

// GET /api/v1/wallets
func (s *Server) handleListWallets(c *gin.Context) {
	r := s.getWalletRepo()
	if r == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet repo not set")
		return
	}

	list, err := r.ListWallets()
	if err != nil {
		s.log.Errorf("list wallets failed: %v", err)
		errorResponse(c, http.StatusInternalServerError, "internal error")
		return
	}

	successResponse(c, list)
}

// GET /api/v1/wallets/:id
func (s *Server) handleGetWallet(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	r := s.getWalletRepo()
	if r == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet repo not set")
		return
	}

	w, err := r.GetWallet(id)
	if err != nil {
		s.log.WithField("wallet_id", id).Info("wallet not found")
		errorResponse(c, http.StatusNotFound, "wallet not found")
		return
	}

	successResponse(c, w)
}

// GET /api/v1/wallets/address/:address
func (s *Server) handleGetWalletByAddress(c *gin.Context) {
	address := c.Param("address")
	if address == "" {
		errorResponse(c, http.StatusBadRequest, "address is required")
		return
	}

	r := s.getWalletRepo()
	if r == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet repo not set")
		return
	}

	w, err := r.GetWalletByAddress(address)
	if err != nil {
		s.log.WithField("address", address).Info("wallet not found by address")
		errorResponse(c, http.StatusNotFound, "wallet not found")
		return
	}

	successResponse(c, w)
}

// DELETE /api/v1/wallets/:id
func (s *Server) handleDeleteWallet(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}

	r := s.getWalletRepo()
	if r == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet repo not set")
		return
	}

	exists, err := r.WalletExists(id)
	if err != nil {
		s.log.WithField("wallet_id", id).Errorf("wallet exists check failed: %v", err)
		errorResponse(c, http.StatusInternalServerError, "internal error")
		return
	}
	if !exists {
		s.log.WithField("wallet_id", id).Info("delete attempted for non-existent wallet")
		errorResponse(c, http.StatusNotFound, "wallet not found")
		return
	}

	if err := r.DeleteWallet(id); err != nil {
		s.log.WithField("wallet_id", id).Errorf("delete wallet failed: %v", err)
		errorResponse(c, http.StatusInternalServerError, "internal error")
		return
	}

	s.log.WithField("wallet_id", id).Info("wallet deleted")
	successResponse(c, gin.H{"success": true})
}
