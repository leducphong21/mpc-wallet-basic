package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func RegisterReshareRoutes(api *gin.RouterGroup, s *Server) {
	s.registerReshareRoutes(api)
}

func (s *Server) registerReshareRoutes(api *gin.RouterGroup) {
	reshare := api.Group("/reshare")
	{
		reshare.POST("", s.reshareWallet)
		reshare.POST("/refresh", s.refreshKeyShares)
	}
}

// ReshareRequest Yêu cầu tái chia sẻ
type ReshareRequest struct {
	WalletID     string   `json:"wallet_id" binding:"required"`
	OldThreshold int      `json:"old_threshold" binding:"required,min=1"`
	OldPartyIDs  []string `json:"old_party_ids" binding:"required"`
	NewThreshold int      `json:"new_threshold" binding:"required,min=1"`
	NewPartyIDs  []string `json:"new_party_ids" binding:"required"`
}

// Tái chia sẻ ví
func (s *Server) reshareWallet(c *gin.Context) {
	var req ReshareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, err.Error())
		return
	}

	result, err := s.getWalletManager().ReshareWallet(
		c.Request.Context(),
		&types.ResharingRequest{
			WalletID:     req.WalletID,
			OldThreshold: req.OldThreshold,
			OldPartyIDs:  req.OldPartyIDs,
			NewThreshold: req.NewThreshold,
			NewPartyIDs:  req.NewPartyIDs,
		},
	)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, result)
}

// RefreshRequest Yêu cầu làm mới keyshares
type RefreshRequest struct {
	WalletID string `json:"wallet_id" binding:"required"`
}

// Làm mới keyshares
func (s *Server) refreshKeyShares(c *gin.Context) {
	var req RefreshRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, err.Error())
		return
	}

	result, err := s.getWalletManager().RefreshKeyShares(c.Request.Context(), req.WalletID)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, result)
}
