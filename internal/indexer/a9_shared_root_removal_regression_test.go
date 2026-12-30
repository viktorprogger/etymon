package indexer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func a9WritePHPFile(t *testing.T, path, className string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("<?php\nclass "+className+" {}\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func a9SharedManager(t *testing.T, roots ...string) (*Manager, *Indexer) {
	t.Helper()
	manager, err := NewManager(ManagerConfig{
		Mode:           ModeShared,
		WorkspaceRoots: roots,
		RootPath:       roots[0],
		DBPath:         filepath.Join(t.TempDir(), "a9.db"),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(manager.Stop)
	if err := manager.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx := manager.GetIndexerForRoot(roots[0])
	idx.WaitForReady()
	return manager, idx
}

func a9SymbolsByFile(t *testing.T, idx *Indexer, path string) int {
	t.Helper()
	symbols, err := idx.FindSymbolsByFile(path)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(%s): %v", path, err)
	}
	return len(symbols)
}

func TestA9SharedManagerRemoveRootUnregistersAndClearsOnlyRemovedRoot(t *testing.T) {
	removedRoot := t.TempDir()
	remainingRoot := t.TempDir()
	removedFile := filepath.Join(removedRoot, "Removed.php")
	remainingFile := filepath.Join(remainingRoot, "Remaining.php")
	a9WritePHPFile(t, removedFile, "A9RemovedRootClass")
	a9WritePHPFile(t, remainingFile, "A9RemainingRootClass")

	manager, idx := a9SharedManager(t, removedRoot, remainingRoot)
	if a9SymbolsByFile(t, idx, removedFile) == 0 || a9SymbolsByFile(t, idx, remainingFile) == 0 {
		t.Fatal("setup: both roots must be indexed")
	}

	manager.RemoveRoot(removedRoot)

	roots := manager.GetRoots()
	if slices.Contains(roots, removedRoot) {
		t.Errorf("removed root is still registered: %v", roots)
	}
	if !slices.Contains(roots, remainingRoot) {
		t.Errorf("remaining root was unregistered: %v", roots)
	}
	if got := a9SymbolsByFile(t, idx, removedFile); got != 0 {
		t.Fatalf("removed root retained %d symbol rows", got)
	}
	if got := a9SymbolsByFile(t, idx, remainingFile); got == 0 {
		t.Fatal("remaining root lost its indexed rows")
	}
}

func TestA9SharedManagerRemoveRootClearsRowsForDeletedFiles(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "DeletedBeforeRemoval.php")
	a9WritePHPFile(t, file, "A9DeletedBeforeRemovalClass")

	manager, idx := a9SharedManager(t, root)
	if got := a9SymbolsByFile(t, idx, file); got == 0 {
		t.Fatal("setup: file was not indexed")
	}
	if err := os.Remove(file); err != nil {
		t.Fatalf("remove indexed file: %v", err)
	}

	manager.RemoveRoot(root)

	roots := manager.GetRoots()
	if slices.Contains(roots, root) {
		t.Errorf("removed root is still registered: %v", roots)
	}
	if got := a9SymbolsByFile(t, idx, file); got != 0 {
		t.Fatalf("rows for deleted file remain after root removal: %d", got)
	}
}

func TestA9SharedManagerRemoveOuterRootPreservesNestedRoot(t *testing.T) {
	outerRoot := t.TempDir()
	nestedRoot := filepath.Join(outerRoot, "nested")
	if err := os.MkdirAll(nestedRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	outerFile := filepath.Join(outerRoot, "Outer.php")
	nestedFile := filepath.Join(nestedRoot, "Nested.php")
	a9WritePHPFile(t, outerFile, "A9OuterClass")
	a9WritePHPFile(t, nestedFile, "A9NestedClass")

	manager, idx := a9SharedManager(t, outerRoot, nestedRoot)
	if a9SymbolsByFile(t, idx, outerFile) == 0 || a9SymbolsByFile(t, idx, nestedFile) == 0 {
		t.Fatal("setup: nested and outer roots must be indexed")
	}

	manager.RemoveRoot(outerRoot)

	roots := manager.GetRoots()
	if slices.Contains(roots, outerRoot) {
		t.Errorf("outer root is still registered: %v", roots)
	}
	if !slices.Contains(roots, nestedRoot) {
		t.Errorf("nested root was unregistered: %v", roots)
	}
	if got := a9SymbolsByFile(t, idx, outerFile); got != 0 {
		t.Fatalf("outer root retained %d symbol rows", got)
	}
	if got := a9SymbolsByFile(t, idx, nestedFile); got == 0 {
		t.Fatal("nested root lost its indexed rows")
	}
}
