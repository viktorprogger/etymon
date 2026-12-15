package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

func TestParseMaxFileSizeBytes(t *testing.T) {
	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "300000")
	if got := parseMaxFileSizeBytes(); got != 300000 {
		t.Fatalf("expected 300000, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "-1")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0 for negative, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "not-a-number")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0 for invalid, got %d", got)
	}
}

func TestParseSkipPathSubstrings(t *testing.T) {
	t.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", "")
	if got := parseSkipPathSubstrings(); got != nil {
		t.Fatalf("expected nil, got %#v", got)
	}

	t.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", " tcpdf/fonts ,  custom_data , ")
	got := parseSkipPathSubstrings()
	if len(got) != 2 {
		t.Fatalf("expected 2 entries, got %#v", got)
	}
	if got[0] != "tcpdf/fonts" || got[1] != "custom_data" {
		t.Fatalf("unexpected parsed values: %#v", got)
	}
}

func TestShouldIgnoreFilePath(t *testing.T) {
	skips := []string{"tcpdf/fonts", "custom_data"}
	if !shouldIgnoreFilePath("/a/b/TCPDF/FONTS/cid0cs.php", skips) {
		t.Fatalf("expected path to be ignored")
	}
	if !shouldIgnoreFilePath("/x/custom_data/dev/file.php", skips) {
		t.Fatalf("expected path to be ignored")
	}
	if shouldIgnoreFilePath("/x/app/src/Controller.php", skips) {
		t.Fatalf("expected path to not be ignored")
	}
}

func TestParseBatchSize(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected int
	}{
		{"default", "", 100},
		{"valid value", "200", 200},
		{"invalid negative", "-1", 100},
		{"invalid zero", "0", 100},
		{"invalid string", "abc", 100},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_BATCH_SIZE", tt.envValue)
			defer os.Unsetenv("PHP_LSP_BATCH_SIZE")

			got := parseBatchSize()
			if got != tt.expected {
				t.Errorf("parseBatchSize() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParsePerFileIndexLogEnabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected bool
	}{
		{"default false", "", false},
		{"true", "true", true},
		{"1", "1", true},
		{"yes", "yes", true},
		{"false", "false", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_INDEX_LOG", tt.envValue)
			defer os.Unsetenv("PHP_LSP_INDEX_LOG")

			got := parsePerFileIndexLogEnabled()
			if got != tt.expected {
				t.Errorf("parsePerFileIndexLogEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseProfileEnabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected bool
	}{
		{"default false", "", false},
		{"true", "true", true},
		{"1", "1", true},
		{"yes", "yes", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_PROFILE", tt.envValue)
			defer os.Unsetenv("PHP_LSP_PROFILE")

			got := parseProfileEnabled()
			if got != tt.expected {
				t.Errorf("parseProfileEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestMaxProcsFromRuntime(t *testing.T) {
	got := maxProcsFromRuntime()
	if got < 1 {
		t.Errorf("maxProcsFromRuntime() = %v, want >= 1", got)
	}
}

func TestWorkersFromMaxProcs(t *testing.T) {
	tests := []struct {
		name     string
		maxProcs int
		expected int
	}{
		{"zero or negative", 0, 1},
		{"one", 1, 1},
		{"two", 2, 2},
		{"four", 4, 4},
		{"eight", 8, 7},
		{"sixteen", 16, 15},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := workersFromMaxProcs(tt.maxProcs)
			if got != tt.expected {
				t.Errorf("workersFromMaxProcs(%v) = %v, want %v", tt.maxProcs, got, tt.expected)
			}
		})
	}
}

func TestNewIndexer(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	indexer, err := NewIndexer(IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}

	if indexer == nil {
		t.Fatal("NewIndexer() returned nil")
	}

	if indexer.rootPath != tmpDir {
		t.Errorf("rootPath = %v, want %v", indexer.rootPath, tmpDir)
	}

	if indexer.workers < 1 {
		t.Errorf("workers = %v, want >= 1", indexer.workers)
	}

	if indexer.storage == nil {
		t.Error("storage is nil")
	}

	indexer.Stop()
}

func TestNewIndexer_WithCustomStorageFactory(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	called := false
	customFactory := func(path string) (*store.Storage, error) {
		called = true
		return store.NewStorage(path)
	}

	indexer, err := NewIndexer(IndexerConfig{
		RootPath:       tmpDir,
		DBPath:         dbPath,
		StorageFactory: customFactory,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}

	if !called {
		t.Error("custom storage factory was not called")
	}

	indexer.Stop()
}

func TestIndexer_StartStop(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	indexer, err := NewIndexer(IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}

	indexer.Start()
	time.Sleep(50 * time.Millisecond)
	indexer.Stop()
}

func TestIndexer_StartStopConcurrent(t *testing.T) {
	tmpDir := t.TempDir()

	for iter := 0; iter < 10; iter++ {
		dbPath := filepath.Join(tmpDir, fmt.Sprintf("concurrent-%d.db", iter))
		idx, err := NewIndexer(IndexerConfig{
			RootPath: tmpDir,
			DBPath:   dbPath,
		})
		if err != nil {
			t.Fatalf("iteration %d: NewIndexer() error = %v", iter, err)
		}

		startDone := make(chan error, 1)
		go func() {
			startDone <- idx.Start()
		}()

		idx.Stop()

		if err := <-startDone; err != nil {
			// A clear error is acceptable when Stop wins the race; the lifecycle
			// contract only requires that the indexer ends up stopped.
			t.Logf("iteration %d: concurrent Start() error = %v", iter, err)
		}

		// Let any goroutines launched by the concurrent Start finish before probing
		// Start-after-Stop, so a buggy implementation fails an assertion instead of
		// panicking when two scans close the same channel.
		idx.WaitForReady()

		// Once Stop has completed, Start must refuse to relaunch indexing. The
		// stopped indexer has already closed its storage, so a successful Start
		// here would run workers against closed storage.
		if err := idx.Start(); err == nil {
			t.Errorf("iteration %d: Start() after Stop() = nil, want non-nil error", iter)
			// Cleanup only after the contract violation above: the current buggy
			// implementation relaunched workers, so cancel and wait for them.
			idx.cancel()
			idx.WaitForReady()
		}
	}
}

func TestIndexer_ReindexFile(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	phpFile := filepath.Join(tmpDir, "test.php")
	phpContent := []byte("<?php\nnamespace App;\nclass TestClass {}")
	if err := os.WriteFile(phpFile, phpContent, 0644); err != nil {
		t.Fatal(err)
	}

	indexer, err := NewIndexer(IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}
	defer indexer.Stop()

	indexer.Start()

	err = indexer.ReindexFile(phpFile)
	if err != nil {
		t.Errorf("ReindexFile() error = %v", err)
	}
}

func TestIndexer_FlushBatch(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	indexer, err := NewIndexer(IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}
	defer indexer.Stop()

	err = indexer.flushBatch()
	if err != nil {
		t.Errorf("flushBatch() error = %v", err)
	}
}

func TestIndexer_ResetProfile(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	indexer, err := NewIndexer(IndexerConfig{
		RootPath: tmpDir,
		DBPath:   dbPath,
	})

	if err != nil {
		t.Fatalf("NewIndexer() error = %v", err)
	}
	defer indexer.Stop()

	indexer.profileStats.filesIndexed = 10
	indexer.resetProfile()

	if indexer.profileStats.filesIndexed != 0 {
		t.Error("resetProfile() did not reset stats")
	}
}
