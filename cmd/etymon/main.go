package main

import (
	"log"

	"github.com/tliron/glsp/server"
	"github.com/viktorprogger/etymon/internal/config"
	"github.com/viktorprogger/etymon/internal/logger"
	internalserver "github.com/viktorprogger/etymon/internal/server"
)

func main() {
	logger.Init()

	cfg := &config.Config{
		ServerName:    "etymon",
		ServerVersion: "1.0.0",
	}

	srv := internalserver.New(cfg)
	handler := srv.CreateHandler()

	glspServer := server.NewServer(&handler, cfg.ServerName, false)

	logger.Info("starting Etymon server")
	if err := glspServer.RunStdio(); err != nil {
		logger.Error("server error", "error", err)
		log.Fatal(err)
	}
}
