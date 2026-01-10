package api

import (
	"math/big"
	"net/http"

	exttss "github.com/bnb-chain/tss-lib/v2/tss"
	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/tss"
	"github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	registerPartyRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerPartyRoutes(api)
	}
}

func (s *Server) registerPartyRoutes(api *gin.RouterGroup) {
	p := api.Group("/party")
	{
		p.POST("/generate", s.handleGeneratePartyID)
		p.POST("/create_ids", s.handleCreatePartyIDs)
		p.POST("/get_index", s.handleGetPartyIndex)
		p.POST("/build_signing", s.handleBuildSigningPartyIDs)
	}
}

// helper to convert external tss.PartyID to pkg/types.PartyID
func toTypesPartyID(pid *exttss.PartyID, index int) types.PartyID {
	var keyInt *big.Int
	if len(pid.Key) > 0 {
		keyInt = new(big.Int).SetBytes(pid.Key)
	} else {
		keyInt = big.NewInt(0)
	}

	return types.PartyID{
		ID:      pid.Id,
		Moniker: pid.Moniker,
		Key:     keyInt,
		Index:   index,
	}
}

// POST /api/v1/party/generate { node_id, index }
type genReq struct {
	NodeID string `json:"node_id"`
	Index  int    `json:"index"`
}

func (s *Server) handleGeneratePartyID(c *gin.Context) {
	var req genReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if req.NodeID == "" {
		errorResponse(c, http.StatusBadRequest, "node_id required")
		return
	}

	pid := tss.GeneratePartyID(req.NodeID, req.Index)
	succ := toTypesPartyID(pid, req.Index)
	successResponse(c, succ)
}

// POST /api/v1/party/create_ids { node_ids: []string }
type createIDsReq struct {
	NodeIDs []string `json:"node_ids"`
}

func (s *Server) handleCreatePartyIDs(c *gin.Context) {
	var req createIDsReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if len(req.NodeIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "node_ids required")
		return
	}

	pids := tss.CreatePartyIDs(req.NodeIDs)
	out := make([]types.PartyID, 0, len(pids))
	for i, pid := range pids {
		out = append(out, toTypesPartyID(pid, i))
	}
	successResponse(c, out)
}

// POST /api/v1/party/get_index { node_ids: [], node_id }
type getIndexReq struct {
	NodeIDs []string `json:"node_ids"`
	NodeID  string   `json:"node_id"`
}

func (s *Server) handleGetPartyIndex(c *gin.Context) {
	var req getIndexReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if len(req.NodeIDs) == 0 || req.NodeID == "" {
		errorResponse(c, http.StatusBadRequest, "node_ids and node_id required")
		return
	}

	pids := tss.CreatePartyIDs(req.NodeIDs)
	idx := tss.GetPartyIndex(pids, req.NodeID)
	successResponse(c, gin.H{"index": idx})
}

// POST /api/v1/party/build_signing { signer_node_ids: []string }
type buildSigningReq struct {
	SignerNodeIDs []string `json:"signer_node_ids"`
}

func (s *Server) handleBuildSigningPartyIDs(c *gin.Context) {
	var req buildSigningReq
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	if len(req.SignerNodeIDs) == 0 {
		errorResponse(c, http.StatusBadRequest, "signer_node_ids required")
		return
	}

	pids, err := tss.BuildSigningPartyIDs(nil, req.SignerNodeIDs)
	if err != nil {
		errorResponse(c, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]types.PartyID, 0, len(pids))
	for i, pid := range pids {
		out = append(out, toTypesPartyID(pid, i))
	}
	successResponse(c, out)
}
