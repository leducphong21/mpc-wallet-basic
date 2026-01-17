package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// CreateWalletRequest Yêu cầu tạo ví
type CreateWalletRequest struct {
	Name       string   `json:"name" binding:"required"`
	Threshold  int      `json:"threshold" binding:"required,min=2"` // Số nút tối thiểu cần để ký, ít nhất là 2
	TotalParts int      `json:"total_parts" binding:"required,min=2"`
	PartyIDs   []string `json:"party_ids" binding:"required"`
}

func init() {
	// register the route hook so server.setupRoutes will call it if present
	registerWalletRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerWalletRoutes(api)
	}
}

// registerWalletRoutes - register wallet-related handlers
func (s *Server) registerWalletRoutes(api *gin.RouterGroup) {
	wallets := api.Group("/wallets")
	{
		wallets.POST("", s.createWallet)
		wallets.GET("", s.listWallets)
		wallets.GET("/:id", s.getWallet)
		wallets.DELETE("/:id", s.deleteWallet)
		wallets.GET("/:id/address", s.getWalletAddress)
	}
}

// Exported registration function used by server.go
func RegisterWalletRoutes(api *gin.RouterGroup, s *Server) {
	s.registerWalletRoutes(api)
}

func (s *Server) createWallet(c *gin.Context) {
	var req CreateWalletRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, err.Error())
		return
	}

	wallet, err := s.getWalletManager().CreateWallet(
		c.Request.Context(),
		req.Name,
		req.Threshold,
		req.TotalParts,
		req.PartyIDs,
	)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, wallet)
}

// Liệt kê tất cả ví
func (s *Server) listWallets(c *gin.Context) {
	wallets, err := s.getWalletManager().ListWallets()
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, wallets)
}

// Lấy ví
func (s *Server) getWallet(c *gin.Context) {
	walletID := c.Param("id")

	wallet, err := s.getWalletManager().GetWallet(walletID)
	if err != nil {
		errorResponse(c, http.StatusNotFound, err.Error())
		return
	}

	successResponse(c, wallet)
}

// Xóa ví
func (s *Server) deleteWallet(c *gin.Context) {
	walletID := c.Param("id")

	if err := s.getWalletManager().DeleteWallet(walletID); err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}

	successResponse(c, gin.H{"deleted": true})
}

// Lấy địa chỉ ví
func (s *Server) getWalletAddress(c *gin.Context) {
	walletID := c.Param("id")

	address, err := s.getWalletManager().GetAddress(walletID)
	if err != nil {
		errorResponse(c, http.StatusNotFound, err.Error())
		return
	}

	successResponse(c, gin.H{"address": address})
}
