package test

import (
	"os"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
)

func TestWorkspaceScanWithEmptyRoot(t *testing.T) {
	// Initialize logger
	logger.Init()

	// Test with empty root path (the problematic case)
	cfg, err := config.New("", nil)
	if err != nil {
		t.Fatalf("Failed to create config: %v", err)
	}

	// Create indexer with the config
	idxConfig := indexer.IndexerConfig{
		RootPath:       cfg.RootPath,
		WorkspaceRoots: cfg.WorkspaceRoots,
		DBPath:         "/tmp/test-php-etymon.db",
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
	time.Sleep(2 * time.Second)

	// Stop indexer
	idx.Stop()

	// Clean up
	os.Remove("/tmp/test-php-etymon.db")

	t.Log("Test completed successfully")
}
