package server

import (
	"testing"
	"time"
)

func TestGracefulShutdown(t *testing.T) {
	ts := NewTestServer(t)
	idx := ts.InitIndexer()

	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	err := ts.Shutdown()
	if err != nil {
		t.Errorf("Shutdown returned error: %v", err)
	}

	if err := idx.Flush(); err != nil {
		t.Logf("Flush after shutdown: %v (expected)", err)
	}
}

func TestShutdownWithTimeout(t *testing.T) {
	ts := NewTestServer(t)
	idx := ts.InitIndexer()

	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- ts.Shutdown()
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Logf("Shutdown completed with error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Error("Shutdown did not complete within timeout")
	}
}

func TestShutdownNilIndexer(t *testing.T) {
	ts := NewTestServer(t)

	err := ts.Shutdown()
	if err != nil {
		t.Errorf("Shutdown with nil indexer returned error: %v", err)
	}
}

func TestShutdownMultipleTimes(t *testing.T) {
	ts := NewTestServer(t)
	idx := ts.InitIndexer()

	if err := idx.Start(); err != nil {
		t.Fatalf("Failed to start indexer: %v", err)
	}

	if err := ts.Shutdown(); err != nil {
		t.Errorf("First shutdown returned error: %v", err)
	}

	if err := ts.Shutdown(); err != nil {
		t.Errorf("Second shutdown returned error: %v", err)
	}

	if err := ts.Shutdown(); err != nil {
		t.Errorf("Third shutdown returned error: %v", err)
	}
}
