package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	mpcTypes "github.com/leducphong21/mpc-core/pkg/types"
)

func init() {
	registerFakeWalletManagerRoutesFn = func(api *gin.RouterGroup, s *Server) {
		s.registerFakeWalletManagerRoutes(api)
	}
}

func (s *Server) registerFakeWalletManagerRoutes(api *gin.RouterGroup) {
	w := api.Group("/fake_walletmgr")
	{
		w.POST("/create", s.handleFakeWalletCreate)
		w.POST("/sign", s.handleFakeWalletSign)
		w.POST("/sign_tx", s.handleFakeWalletSignTx)
		w.GET("/wallets", s.handleFakeListWallets)
		w.DELETE("/wallets/:id", s.handleFakeDeleteWallet)
	}
}

// very simple in-memory fake wallet manager storing wallets
type fakeWalletManager struct {
	mu      sync.RWMutex
	wallets map[string]*mpcTypes.WalletInfo
}

func newFakeWalletManager() *fakeWalletManager {
	return &fakeWalletManager{wallets: make(map[string]*mpcTypes.WalletInfo)}
}

func (f *fakeWalletManager) CreateWallet(name string, threshold, total int, partyIDs []string) *mpcTypes.WalletInfo {
	id := time.Now().Format("20060102150405.000000")
	w := &mpcTypes.WalletInfo{
		ID:         id,
		Name:       name,
		Address:    "0xfake" + id,
		PublicKey:  "FAKEPUB" + id,
		Threshold:  threshold,
		TotalParts: total,
		PartyIDs:   partyIDs,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}
	f.mu.Lock()
	f.wallets[id] = w
	f.mu.Unlock()
	return w
}

func (f *fakeWalletManager) ListWallets() []*mpcTypes.WalletInfo {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]*mpcTypes.WalletInfo, 0, len(f.wallets))
	for _, w := range f.wallets {
		out = append(out, w)
	}
	return out
}

func (f *fakeWalletManager) DeleteWallet(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.wallets[id]; !ok {
		return false
	}
	delete(f.wallets, id)
	return true
}

// handlers that map to manager methods
func (s *Server) getOrCreateFakeWalletManager() *fakeWalletManager {
	// reuse walletRepo slot to avoid new injection API; it's fine for fake tests
	if s.walletMgr == nil {
		fw := newFakeWalletManager()
		s.SetWalletManager(fw)
		return fw
	}
	if fw, ok := s.walletMgr.(*fakeWalletManager); ok {
		return fw
	}
	fw := newFakeWalletManager()
	s.SetWalletManager(fw)
	return fw
}

func (s *Server) handleFakeWalletCreate(c *gin.Context) {
	var req struct {
		Name      string   `json:"name"`
		Threshold int      `json:"threshold"`
		Total     int      `json:"total_parts"`
		PartyIDs  []string `json:"party_ids"`
	}
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	fw := s.getOrCreateFakeWalletManager()
	w := fw.CreateWallet(req.Name, req.Threshold, req.Total, req.PartyIDs)
	successResponse(c, w)
}

func (s *Server) handleFakeWalletSign(c *gin.Context) {
	var req struct {
		WalletID  string   `json:"wallet_id"`
		Message   string   `json:"message"`
		SignerIDs []string `json:"signer_ids"`
	}
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	// Return fake sign result
	res := &mpcTypes.SignResult{
		RequestID: "fake-req",
		Signature: "0xfakesig",
		R:         "00",
		S:         "00",
		V:         27,
	}
	successResponse(c, res)
}

func (s *Server) handleFakeWalletSignTx(c *gin.Context) {
	var req mpcTypes.TransactionRequest
	if err := c.BindJSON(&req); err != nil {
		errorResponse(c, http.StatusBadRequest, "invalid request")
		return
	}
	// Return fake raw tx hex
	successResponse(c, gin.H{"sign_result": mpcTypes.SignResult{RequestID: "fake-req", Signature: "0xfakesig", R: "00", S: "00", V: 27}, "raw_tx_hex": "deadbeef"})
}

func (s *Server) handleFakeListWallets(c *gin.Context) {
	fw := s.getOrCreateFakeWalletManager()
	list := fw.ListWallets()
	successResponse(c, list)
}

func (s *Server) handleFakeDeleteWallet(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		errorResponse(c, http.StatusBadRequest, "id is required")
		return
	}
	fw := s.getOrCreateFakeWalletManager()
	ok := fw.DeleteWallet(id)
	if !ok {
		errorResponse(c, http.StatusNotFound, "wallet not found")
		return
	}
	successResponse(c, gin.H{"deleted": true})
}
