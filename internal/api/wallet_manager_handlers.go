package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	mpcWallet "github.com/leducphong21/mpc-core/internal/wallet"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	// register wallet manager routes if compiled
	registerWalletManagerRoutesFn := func(api *gin.RouterGroup, s *Server) {
		s.registerWalletManagerRoutes(api)
	}
	// attach directly (no global hook used elsewhere)
	_ = registerWalletManagerRoutesFn
}

// registerWalletManagerRoutes - register wallet manager related handlers
func (s *Server) registerWalletManagerRoutes(api *gin.RouterGroup) {
	w := api.Group("/walletmgr")
	{
		w.POST("/create", s.handleWalletCreate)
		w.POST("/sign", s.handleWalletSign)
		w.POST("/sign_tx", s.handleWalletSignTx)
		w.POST("/reshare", s.handleWalletReshare)
		w.POST("/refresh", s.handleWalletRefresh)
	}
}

// helper to get concrete wallet manager from server
func (s *Server) getWalletManager() *mpcWallet.Manager {
	if s.walletMgr == nil {
		return nil
	}
	if m, ok := s.walletMgr.(*mpcWallet.Manager); ok {
		return m
	}
	return nil
}

// POST /api/v1/walletmgr/create
func (s *Server) handleWalletCreate(c *gin.Context) {
	mgr := s.getWalletManager()
	if mgr == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet manager not set")
		return
	}

	var req types.KeygenRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	// Call CreateWallet which expects context.Background or request context
	wallet, err := mgr.CreateWallet(c.Request.Context(), req.WalletName, req.Threshold, req.TotalParts, req.PartyIDs)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, wallet)
}

// POST /api/v1/walletmgr/sign
func (s *Server) handleWalletSign(c *gin.Context) {
	mgr := s.getWalletManager()
	if mgr == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet manager not set")
		return
	}

	var req struct {
		WalletID  string   `json:"wallet_id"`
		Message   string   `json:"message"` // raw hex or plain
		SignerIDs []string `json:"signer_ids"`
	}
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	res, err := mgr.SignMessage(c.Request.Context(), req.WalletID, []byte(req.Message), req.SignerIDs)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, res)
}

// POST /api/v1/walletmgr/sign_tx
func (s *Server) handleWalletSignTx(c *gin.Context) {
	mgr := s.getWalletManager()
	if mgr == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet manager not set")
		return
	}

	var req types.TransactionRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	res, rawTx, err := mgr.SignTransaction(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"sign_result": res, "raw_tx_hex": rawTx})
}

// POST /api/v1/walletmgr/reshare
func (s *Server) handleWalletReshare(c *gin.Context) {
	mgr := s.getWalletManager()
	if mgr == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet manager not set")
		return
	}

	var req types.ResharingRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	res, err := mgr.ReshareWallet(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, res)
}

// POST /api/v1/walletmgr/refresh
func (s *Server) handleWalletRefresh(c *gin.Context) {
	mgr := s.getWalletManager()
	if mgr == nil {
		errorResponse(c, http.StatusServiceUnavailable, "wallet manager not set")
		return
	}

	var req struct {
		WalletID string `json:"wallet_id"`
	}
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	res, err := mgr.RefreshKeyShares(c.Request.Context(), req.WalletID)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, res)
}
