package main

import (
	"log"

	"github.com/tliron/glsp/server"
	"github.com/viktorprogger/php-lsp-go/internal/config"
	"github.com/viktorprogger/php-lsp-go/internal/logger"
	internalserver "github.com/viktorprogger/php-lsp-go/internal/server"
)

func main() {
	logger.Init()

	cfg := &config.Config{
		ServerName:    "php-lsp-go",
		ServerVersion: "1.0.0",
	}

	srv := internalserver.New(cfg)
	handler := srv.CreateHandler()

	glspServer := server.NewServer(&handler, cfg.ServerName, false)

	logger.Info("starting PHP LSP server")
	if err := glspServer.RunStdio(); err != nil {
		logger.Error("server error", "error", err)
		log.Fatal(err)
	}
}
