package test

import (
	"os"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
)

func TestWorkspaceScanWithInitOptions(t *testing.T) {
	// Initialize logger
	logger.Init()

	// Test with initialization options containing workspace roots
	cfg, err := config.New("", nil)
	if err != nil {
		t.Fatalf("Failed to create config: %v", err)
	}

	// Simulate initialization options with workspace roots
	initOpts := map[string]interface{}{
		"workspaceRoots": []interface{}{"/home/viktor/projects/viktorprogger/php-etymon"},
		"dbPath":         "/tmp/test-php-etymon-init.db",
	}

	// Update config with init options like the server would
	if wsRoots, ok := initOpts["workspaceRoots"].([]interface{}); ok {
		roots := make([]string, 0, len(wsRoots))
		for _, root := range wsRoots {
			if rootStr, ok := root.(string); ok && rootStr != "" {
				roots = append(roots, rootStr)
			}
		}
		if len(roots) > 0 {
			cfg.WorkspaceRoots = roots
		}
	}
	if dbPath, ok := initOpts["dbPath"].(string); ok && dbPath != "" {
		cfg.DBPath = dbPath
	}

	// Create indexer with the updated config
	idxConfig := indexer.IndexerConfig{
		RootPath:       cfg.RootPath,
		WorkspaceRoots: cfg.WorkspaceRoots,
		DBPath:         cfg.DBPath,
	}

	idx, err := indexer.NewIndexer(idxConfig)
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}

	t.Logf("Workspace roots: %v", cfg.WorkspaceRoots)

	// Start indexer in a goroutine
	go func() {
		if err := idx.Start(); err != nil {
			t.Logf("Indexer start error: %v", err)
		}
	}()

	// Wait a bit for scanning to complete
	time.Sleep(3 * time.Second)

	// Stop indexer
	idx.Stop()

	// Clean up
	os.Remove("/tmp/test-php-etymon-init.db")

	t.Log("Test completed successfully")
}
