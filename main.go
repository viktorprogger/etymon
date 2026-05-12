package main

import (
	"log"
	"os"

	"github.com/tliron/glsp/server"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/logger"
	internalServer "github.com/viktorprogger/php-etymon/internal/server"
)

const serverName = "php-etymon"

func main() {
	log.SetOutput(os.Stderr)

	// Initialize logger
	logger.Init()

	// Create config (will be properly initialized in HandleInitialize)
	cfg, err := config.New("", nil)
	if err != nil {
		log.Fatalf("Failed to create config: %v", err)
	}

	// Create server instance
	srv := internalServer.New(cfg)

	// Create protocol handler
	handler := srv.CreateHandler()

	// Create and run GLSP server
	glspServer := server.NewServer(&handler, serverName, false)

	// Run server
	if err := glspServer.RunStdio(); err != nil {
		log.Fatal(err)
	}
}
