package main

import (
	"log"

	"github.com/tliron/glsp/server"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/logger"
	internalserver "github.com/viktorprogger/php-etymon/internal/server"
)

func main() {
	logger.Init()

	cfg := &config.Config{
		ServerName:    "php-etymon",
		ServerVersion: "0.3.0",
	}

	srv := internalserver.New(cfg)
	handler := srv.CreateHandler()

	glspServer := server.NewServer(&handler, cfg.ServerName, false)

	logger.Info("starting PHP Etymon server")
	if err := glspServer.RunStdio(); err != nil {
		logger.Error("server error", "error", err)
		log.Fatal(err)
	}
}
