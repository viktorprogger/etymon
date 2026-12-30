package indexer

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestA9SharedManagerRemoveRootDuringInitialScanDoesNotRepopulateRows(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "A9InitialRemovalUnique.php")
	content := []byte("<?php\nclass A9InitialRemovalUnique {}\n")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var releaseOnce sync.Once
	reader := func(string) ([]byte, error) {
		enteredOnce.Do(func() { close(entered) })
		<-release
		return content, nil
	}

	manager, err := NewManager(ManagerConfig{
		Mode:              ModeShared,
		WorkspaceRoots:    []string{root},
		RootPath:          root,
		DBPath:            filepath.Join(t.TempDir(), "a9-initial-removal.db"),
		FileContentReader: reader,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(manager.Stop)
	// This cleanup is registered after manager.Stop, so it runs first and can
	// always unblock an in-flight initial scan before shutdown.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	if err := manager.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("initial indexing did not enter content reading")
	}

	removeDone := make(chan struct{})
	go func() {
		manager.RemoveRoot(root)
		close(removeDone)
	}()
	releaseOnce.Do(func() { close(release) })

	idx := manager.GetIndexerForRoot(root)
	if idx == nil {
		t.Fatal("shared manager returned no indexer")
	}
	readyDone := make(chan struct{})
	go func() {
		idx.WaitForReady()
		close(readyDone)
	}()

	select {
	case <-removeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("RemoveRoot did not finish")
	}
	select {
	case <-readyDone:
	case <-time.After(5 * time.Second):
		t.Fatal("initial indexing did not finish")
	}

	if roots := manager.GetRoots(); slices.Contains(roots, root) {
		t.Fatalf("removed root is still registered: %v", roots)
	}
	if got := a9SymbolsByFile(t, idx, file); got != 0 {
		t.Fatalf("removed root was repopulated with %d symbol rows", got)
	}
}
