package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/p2p"
	"github.com/leducphong21/mpc-core/pkg/types"
	"github.com/libp2p/go-libp2p/core/peer"
)

// registerP2PRoutes - called from setupRoutes; separated so tests can compile if this file omitted
func (s *Server) registerP2PRoutes(api *gin.RouterGroup) {
	p2pGroup := api.Group("/p2p")
	{
		p2pGroup.GET("/node", s.handleGetNode)
		p2pGroup.GET("/peers", s.handleGetPeers)
		p2pGroup.GET("/addrs", s.handleGetAddrs)
		p2pGroup.POST("/connect", s.handleConnect)
		p2pGroup.POST("/message", s.handleSendMessage)
		p2pGroup.POST("/publish", s.handlePublish)
	}
}

// Exported registration function used by server.go
func RegisterP2PRoutes(api *gin.RouterGroup, s *Server) {
	s.registerP2PRoutes(api)
}

// helper to get concrete P2PHost from adapter
func (s *Server) getP2P() *p2p.P2PHost {
	if s.p2p == nil || s.p2p.raw == nil {
		return nil
	}
	if h, ok := s.p2p.raw.(*p2p.P2PHost); ok {
		return h
	}
	return nil
}

// GET /api/v1/p2p/node
func (s *Server) handleGetNode(c *gin.Context) {
	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	resp := gin.H{
		"peer_id": h.GetPeerID().String(),
		"node_id": h.GetNodeID(),
		"addrs":   h.GetFullAddrs(),
	}
	successResponse(c, resp)
}

// GET /api/v1/p2p/addrs
func (s *Server) handleGetAddrs(c *gin.Context) {
	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	successResponse(c, gin.H{
		"peer_id": h.GetPeerID().String(),
		"addrs":   h.GetFullAddrs(),
	})
}

// GET /api/v1/p2p/peers
func (s *Server) handleGetPeers(c *gin.Context) {
	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	peers := h.GetConnectedPeers()
	out := make([]gin.H, 0, len(peers))
	for _, p := range peers {
		out = append(out, gin.H{
			"id":        p.ID.String(),
			"node_id":   p.NodeID,
			"addrs":     p.Addrs,
			"status":    p.Status,
			"last_seen": p.LastSeen.Format(time.RFC3339),
		})
	}

	successResponse(c, gin.H{"peers": out})
}

// POST /api/v1/p2p/connect { "addr": "<multiaddr>" }
type connectReq struct {
	Addr string `json:"addr"`
}

func (s *Server) handleConnect(c *gin.Context) {
	var req connectReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.Addr == "" {
		errorResponse(c, http.StatusBadRequest, "addr is required")
		return
	}

	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	if err := h.ConnectToPeer(req.Addr); err != nil {
		errorResponse(c, http.StatusInternalServerError, fmt.Sprintf("connect failed: %v", err))
		return
	}

	successResponse(c, gin.H{"success": true})
}

// POST /api/v1/p2p/message
type sendMessageReq struct {
	ToPeerID string `json:"to_peer_id"`
	Protocol string `json:"protocol"`
	Type     string `json:"type"`
	Session  string `json:"session_id"`
	Round    int    `json:"round"`
	DataB64  string `json:"data_b64"`
}

func (s *Server) handleSendMessage(c *gin.Context) {
	var req sendMessageReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	pid, err := peer.Decode(req.ToPeerID)
	if err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid peer id")
		return
	}

	data := []byte{}
	if req.DataB64 != "" {
		b, err := base64.StdEncoding.DecodeString(req.DataB64)
		if err != nil {
			errorResponse(c, http.StatusBadRequest, "invalid base64 data")
			return
		}
		data = b
	}

	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	msg := &types.P2PMessage{
		Type:      req.Type,
		SessionID: req.Session,
		To:        "",
		Round:     req.Round,
		Data:      data,
		Timestamp: time.Now().UnixNano(),
	}

	// Log only when message has content
	if msg.Type != "" || msg.SessionID != "" || len(msg.Data) > 0 {
		s.log.WithFields(map[string]interface{}{
			"to_peer":    req.ToPeerID,
			"protocol":   req.Protocol,
			"type":       msg.Type,
			"session_id": msg.SessionID,
			"round":      msg.Round,
		}).Info("sending p2p message")
	}

	if err := h.SendMessage(pid, req.Protocol, msg); err != nil {
		errorResponse(c, http.StatusInternalServerError, fmt.Sprintf("send failed: %v", err))
		return
	}

	successResponse(c, gin.H{"success": true})
}

// POST /api/v1/p2p/publish
type publishReq struct {
	Topic   string           `json:"topic"`
	Message types.P2PMessage `json:"message"`
}

func (s *Server) handlePublish(c *gin.Context) {
	var req publishReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}

	// If data is base64 in the incoming message, callers should set it via Data field as base64 string -
	// but since types.P2PMessage.Data is []byte, accept either raw bytes or base64 string in Data, so we assume it's fine.

	h := s.getP2P()
	if h == nil {
		errorResponse(c, http.StatusServiceUnavailable, "p2p host not set")
		return
	}

	// Log only when message has content
	if req.Message.Type != "" || req.Message.SessionID != "" || len(req.Message.Data) > 0 {
		s.log.WithFields(map[string]interface{}{
			"topic":      req.Topic,
			"type":       req.Message.Type,
			"session_id": req.Message.SessionID,
			"round":      req.Message.Round,
		}).Info("publishing p2p message to topic")
	}

	if err := h.PublishToTopic(req.Topic, &req.Message); err != nil {
		errorResponse(c, http.StatusInternalServerError, fmt.Sprintf("publish failed: %v", err))
		return
	}

	successResponse(c, gin.H{"success": true})
}
