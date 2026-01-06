package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"time"

	"github.com/leducphong21/mpc-core/internal/api"
	"github.com/leducphong21/mpc-core/internal/p2p"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/config"
	"github.com/leducphong21/mpc-core/internal/storage"
)

var (
	configFile = flag.String("config", "config.yaml", "Path to config file")
	nodeID     = flag.String("node-id", "", "Node ID (overrides config)")
	p2pPort    = flag.Int("p2p-port", 0, "P2P port (overrides config)")
	apiPort    = flag.Int("api-port", 0, "API port (overrides config)")
	dataDir    = flag.String("data-dir", "", "Data directory (overrides config)")
	logLevel   = flag.String("log-level", "", "Log level (overrides config)")
)

func main() {
	flag.Parse()

	// Thiết lập logger
	log := logrus.New()
	log.SetFormatter(&logrus.JSONFormatter{
		TimestampFormat: time.RFC3339,
	})

	// Tải cấu hình
	cfg := config.DefaultConfig()
	if _, err := os.Stat(*configFile); err == nil {
		loadedCfg, err := config.LoadConfig(*configFile)
		if err != nil {
			log.WithError(err).Fatal("Failed to load config")
		}
		cfg = loadedCfg
	}

	// Tham số dòng lệnh ghi đè cấu hình
	if *nodeID != "" {
		cfg.Node.ID = *nodeID
	}
	if *p2pPort != 0 {
		cfg.P2P.Port = *p2pPort
	}
	if *apiPort != 0 {
		cfg.API.Port = *apiPort
	}
	if *dataDir != "" {
		cfg.Storage.DataDir = *dataDir
	}
	if *logLevel != "" {
		cfg.Log.Level = *logLevel
	}

	// Thiết lập mức log
	level, err := logrus.ParseLevel(cfg.Log.Level)
	if err != nil {
		level = logrus.InfoLevel
	}
	log.SetLevel(level)

	log.WithFields(logrus.Fields{
		"node_id":  cfg.Node.ID,
		"p2p_port": cfg.P2P.Port,
		"api_port": cfg.API.Port,
		"data_dir": cfg.Storage.DataDir,
	}).Info("Starting MPC Wallet Node")

	// Tạo context
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Khởi tạo lưu trữ
	storageDir := cfg.Storage.DataDir
	st, err := storage.NewStorage(storageDir)
	if err != nil {
		log.WithError(err).Fatal("Failed to initialize storage")
	}
	defer st.Close()

	// Tạo repository wallet
	walletRepo := storage.NewWalletRepository(st)

	// Khởi tạo mạng P2P
	keyFile := filepath.Join(cfg.Storage.DataDir, cfg.Node.KeyFile)
	p2pHost, err := p2p.NewP2PHost(ctx, &cfg.P2P, cfg.Node.ID, keyFile)
	if err != nil {
		log.WithError(err).Fatal("Failed to initialize P2P host")
	}
	defer p2pHost.Stop()

	// Khởi động dịch vụ P2P
	if err := p2pHost.Start(); err != nil {
		log.WithError(err).Fatal("Failed to start P2P host")
	}

	// Tạo trình quản lý tin nhắn
	msgManager := p2p.NewMessageManager(p2pHost)
	if err := msgManager.Start(); err != nil {
		log.WithError(err).Fatal("Failed to start message manager")
	}
	defer msgManager.Stop()

	//Khơi động máy chủ API
	apiServer := api.NewServer(&cfg.API)
	// Inject the running P2P host so API handlers can use it
	apiServer.SetP2PHost(p2pHost)
	// Inject wallet repository so wallet endpoints work
	apiServer.SetWalletRepo(walletRepo)
	if err := apiServer.Start(); err != nil {
		log.WithError(err).Fatal("Failed to start API server")
	}
	defer apiServer.Stop()
}
