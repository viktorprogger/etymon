// Package app provides the shared PHP Etymon application bootstrap.
package app

import (
	"github.com/tliron/glsp/server"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/logger"
	internalserver "github.com/viktorprogger/php-etymon/internal/server"
)

const serverName = "php-etymon"

// Run initializes and runs the PHP Etymon language server over stdio.
func Run() error {
	logger.Init()

	cfg := &config.Config{
		ServerName:    serverName,
		ServerVersion: config.Version,
	}

	srv := internalserver.New(cfg)
	handler := srv.CreateHandler()
	glspServer := server.NewServer(&handler, cfg.ServerName, false)

	logger.Info("starting PHP Etymon server", "version", config.Version, "commit", config.Commit, "date", config.Date)
	return glspServer.RunStdio()
}
