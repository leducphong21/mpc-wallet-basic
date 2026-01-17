package api

import "github.com/gin-gonic/gin"

func RegisterNodeRoutes(api *gin.RouterGroup, s *Server) {
	s.registerNodeRoutes(api)
}

func (s *Server) registerNodeRoutes(api *gin.RouterGroup) {
	p2pGroup := api.Group("/node")
	{
		// Thông tin nút
		p2pGroup.GET("/info", s.getNodeInfo)
		p2pGroup.GET("/peers", s.getPeers)
	}
}

// Lấy thông tin nút
func (s *Server) getNodeInfo(c *gin.Context) {
	info := gin.H{
		"node_id": s.getP2P().GetNodeID(),
		"peer_id": s.getP2P().GetPeerID().String(),
		"addrs":   s.getP2P().GetFullAddrs(),
	}
	successResponse(c, info)
}

// Lấy các peer kết nối
func (s *Server) getPeers(c *gin.Context) {
	peers := s.getP2P().GetConnectedPeers()
	successResponse(c, peers)
}
