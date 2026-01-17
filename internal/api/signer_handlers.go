package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/pkg/types"
)

// SignMessageRequest Yêu cầu ký thông điệp
type SignMessageRequest struct {
	WalletID  string   `json:"wallet_id" binding:"required"`
	Message   string   `json:"message" binding:"required"`
	SignerIDs []string `json:"signer_ids" binding:"required"`
}

func RegisterSignerRoutes(api *gin.RouterGroup, s *Server) {
	s.registerSignerRoutes(api)
}

func (s *Server) registerSignerRoutes(api *gin.RouterGroup) {
	sign := api.Group("/sign")
	{
		sign.POST("/message", s.signMessage)
		sign.POST("/transaction", s.signTransaction)
	}
}

// Ký thông điệp
func (s *Server) signMessage(c *gin.Context) {
	var req SignMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, err.Error())
		return
	}

	result, err := s.getWalletManager().SignMessage(
		c.Request.Context(),
		req.WalletID,
		[]byte(req.Message),
		req.SignerIDs,
	)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, result)
}

// Ký giao dịch
func (s *Server) signTransaction(c *gin.Context) {
	var req types.TransactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, err.Error())
		return
	}

	result, rawTx, err := s.getWalletManager().SignTransaction(c.Request.Context(), &req)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{
		"signature": result,
		"raw_tx":    rawTx,
	})
}
