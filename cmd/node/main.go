package main

import (
	"flag"
	"os"
	"time"

	"github.com/leducphong21/mpc-core/internal/api"
	"github.com/sirupsen/logrus"

	"github.com/leducphong21/mpc-core/internal/config"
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

	apiServer := api.NewServer(&cfg.API)
	if err := apiServer.Start(); err != nil {
		log.WithError(err).Fatal("Failed to start API server")
	}
	defer apiServer.Stop()
}
