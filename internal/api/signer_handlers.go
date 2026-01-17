package api

import "github.com/gin-gonic/gin"

func RegisterSignerRoutes(api *gin.RouterGroup, s *Server) {
	s.registerSignerRoutes(api)
}

func (s *Server) registerSignerRoutes(api *gin.RouterGroup) {
	p2pGroup := api.Group("/sign")
	{
		// Thông tin nút
		p2pGroup.GET("/info", s.handleGetNode)
		p2pGroup.GET("/peers", s.handleGetPeers)
	}
}
