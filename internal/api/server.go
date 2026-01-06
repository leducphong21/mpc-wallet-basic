package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/config"
	"github.com/leducphong21/mpc-core/internal/storage"
	"github.com/leducphong21/mpc-core/pkg/types"
	"github.com/sirupsen/logrus"
)

// optional hook to register wallet routes (set by wallet handlers file)
var registerWalletRoutesFn func(api *gin.RouterGroup, s *Server)

// Server - máy chủ API HTTP
type Server struct {
	engine     *gin.Engine
	server     *http.Server
	cfg        *config.APIConfig
	log        *logrus.Entry
	p2p        *p2pHostAdapter // optional P2P host adapter (set via SetP2PHost)
	walletRepo *storage.WalletRepository
}

// NewServer - tạo máy chủ API
func NewServer(cfg *config.APIConfig) *Server {
	if cfg.EnableCORS {
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.Use(gin.Logger())

	s := &Server{
		engine: engine,
		cfg:    cfg,
		log:    logrus.WithField("component", "api_server"),
	}

	// Thiết lập route
	s.setupRoutes()

	return s
}

// setupRoutes - thiết lập route
func (s *Server) setupRoutes() {
	// Middleware CORS
	if s.cfg.EnableCORS {
		s.engine.Use(corsMiddleware())
	}

	// Middleware xác thực
	if s.cfg.EnableAuth {
		s.engine.Use(authMiddleware(s.cfg.AuthToken))
	}

	// Nhóm route API
	api := s.engine.Group("/api/v1")
	{
		// Kiểm tra trạng thái (health check)
		api.GET("/health", s.healthCheck)
	}

	// Register P2P routes (will be no-op if handlers not compiled in)
	RegisterP2PRoutes(api, s)
	// Register wallet routes the same way as p2p
	RegisterWalletRoutes(api, s)
}

// Start - khởi động máy chủ
func (s *Server) Start() error {
	addr := fmt.Sprintf("%s:%d", s.cfg.Host, s.cfg.Port)

	s.server = &http.Server{
		Addr:    addr,
		Handler: s.engine,
	}

	s.log.WithField("addr", addr).Info("Starting API server")

	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Stop - dừng máy chủ
func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return s.server.Shutdown(ctx)
}

// SetP2PHost - inject P2P host into server so handlers can use it
func (s *Server) SetP2PHost(h interface{}) {
	// store a minimal adapter to avoid direct dependency cycle in types; actual type asserted in handlers file
	if h == nil {
		s.p2p = nil
		return
	}
	// we keep it as interface{} here and will wrap/assert in handlers file to concrete type
	s.p2p = &p2pHostAdapter{raw: h}
}

// SetWalletRepo - inject WalletRepository into server so handlers can use it
func (s *Server) SetWalletRepo(r *storage.WalletRepository) {
	if r == nil {
		s.walletRepo = nil
		return
	}
	s.walletRepo = r
}

// Hàm phản hồi
func successResponse(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, types.APIResponse{
		Success: true,
		Data:    data,
	})
}

func errorResponse(c *gin.Context, status int, err string) {
	c.JSON(status, types.APIResponse{
		Success: false,
		Error:   err,
	})
}

// Middleware CORS
func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

// Middleware xác thực
func authMiddleware(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader != "Bearer "+token {
			errorResponse(c, http.StatusUnauthorized, "unauthorized")
			c.Abort()
			return
		}
		c.Next()
	}
}

// Kiểm tra trạng thái (health check)
func (s *Server) healthCheck(c *gin.Context) {
	successResponse(c, gin.H{
		"status": "ok",
		"time":   time.Now().Unix(),
	})
}

// minimal adapter stored in Server to carry the raw P2P host
type p2pHostAdapter struct {
	raw interface{}
}
