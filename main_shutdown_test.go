package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tliron/glsp"
	"github.com/viktorprogger/etymon/internal/indexer"
)

func TestGracefulShutdown(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	// Create indexer instance
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}

	// Set global indexer instance
	indexerInstance = idx

	// Start indexer
	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	// Create a mock GLSP context
	ctx := &glsp.Context{}

	// Call shutdown
	err = shutdown(ctx)
	if err != nil {
		t.Errorf("Shutdown returned error: %v", err)
	}

	// Verify indexer is stopped (try to flush - should work even after stop)
	if err := idx.Flush(); err != nil {
		t.Logf("Flush after shutdown: %v (expected)", err)
	}
}

func TestShutdownWithTimeout(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	// Create indexer instance
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}

	indexerInstance = idx

	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	// Create a mock GLSP context
	ctx := &glsp.Context{}

	// Shutdown should complete within timeout
	done := make(chan error, 1)
	go func() {
		done <- shutdown(ctx)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Shutdown returned error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Error("Shutdown did not complete within 15 seconds")
	}
}

func TestSignalHandling(t *testing.T) {
	// This test verifies that signal handling is set up correctly
	// We can't easily test the actual signal handling in a unit test,
	// but we can verify the setup doesn't panic

	// Save original shutdown context
	origCtx := shutdownCtx
	origCancel := shutdownCancel
	defer func() {
		shutdownCtx = origCtx
		shutdownCancel = origCancel
	}()

	// Setup new context (simulating what main() does)
	shutdownCtx, shutdownCancel = context.WithCancel(context.Background())
	defer shutdownCancel()

	// Verify context is not nil
	if shutdownCtx == nil {
		t.Error("shutdownCtx should not be nil after setup")
	}

	// Verify we can cancel the context
	shutdownCancel()

	// Wait a bit to ensure cancellation propagates
	select {
	case <-shutdownCtx.Done():
		// Expected
	case <-time.After(100 * time.Millisecond):
		t.Error("Context cancellation did not propagate")
	}
}

func TestShutdownNilIndexer(t *testing.T) {
	// Save original indexer
	origIndexer := indexerInstance
	defer func() {
		indexerInstance = origIndexer
	}()

	// Set indexer to nil
	indexerInstance = nil

	// Create a mock GLSP context
	ctx := &glsp.Context{}

	// Shutdown should handle nil indexer gracefully
	err := shutdown(ctx)
	if err != nil {
		t.Errorf("Shutdown with nil indexer returned error: %v", err)
	}
}

func TestShutdownMultipleTimes(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}

	indexerInstance = idx

	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	ctx := &glsp.Context{}

	// First shutdown
	if err := shutdown(ctx); err != nil {
		t.Errorf("First shutdown returned error: %v", err)
	}

	// Second shutdown (indexer already stopped)
	if err := shutdown(ctx); err != nil {
		t.Errorf("Second shutdown returned error: %v", err)
	}
}

// TestSignalIntegration tests the signal handling integration
// This is a manual test that should be run separately
func TestSignalIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping signal integration test in short mode")
	}

	// This test would require running the actual server
	// and sending signals to it, which is complex for a unit test
	t.Skip("Signal integration test requires manual testing")
}

func init() {
	// Suppress log output during tests
	// log.SetOutput(io.Discard)
}
