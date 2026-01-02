package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leducphong21/mpc-core/internal/config"
	"github.com/leducphong21/mpc-core/pkg/types"
	"github.com/sirupsen/logrus"
)

// Server - máy chủ API HTTP
type Server struct {
	engine *gin.Engine
	server *http.Server
	cfg    *config.APIConfig
	log    *logrus.Entry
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
