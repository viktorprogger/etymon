package server

import (
	"path/filepath"
	"slices"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestA9SharedWorkspaceFolderRemovalCleansIndexedRows(t *testing.T) {
	removedRoot := t.TempDir()
	remainingRoot := t.TempDir()
	removedFile := filepath.Join(removedRoot, "HandlerRemoved.php")
	remainingFile := filepath.Join(remainingRoot, "HandlerRemaining.php")
	writeFile(t, removedFile, "<?php\nclass A9HandlerRemoved {}\n")
	writeFile(t, remainingFile, "<?php\nclass A9HandlerRemaining {}\n")

	ts := newTestServerForRoot(t, removedRoot)
	ts.GetConfig().RootPath = removedRoot
	ts.GetConfig().WorkspaceRoots = []string{removedRoot, remainingRoot}
	ts.GetConfig().MultiRootMode = "shared"
	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { ts.GetIndexerManager().Stop() })

	waitForIndexedSymbols(t, idx, `A9HandlerRemoved`, `A9HandlerRemaining`)
	removedRows, err := idx.FindSymbolsByFile(removedFile)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(removed): %v", err)
	}
	if len(removedRows) == 0 {
		t.Fatal("setup: removed root file was not indexed")
	}

	if err := ts.HandleDidChangeWorkspaceFolders(newNoopGLSPContext(), &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Removed: []protocol.WorkspaceFolder{{URI: util.PathToURI(removedRoot), Name: "removed"}},
		},
	}); err != nil {
		t.Fatalf("HandleDidChangeWorkspaceFolders: %v", err)
	}

	roots := ts.GetIndexerManager().GetRoots()
	if slices.Contains(roots, removedRoot) {
		t.Errorf("removed root is still registered: %v", roots)
	}
	if !slices.Contains(roots, remainingRoot) {
		t.Errorf("remaining root was unregistered: %v", roots)
	}
	removedRows, err = idx.FindSymbolsByFile(removedFile)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(removed) after removal: %v", err)
	}
	if len(removedRows) != 0 {
		t.Fatalf("workspace-folder removal left %d indexed rows", len(removedRows))
	}
	remainingRows, err := idx.FindSymbolsByFile(remainingFile)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(remaining): %v", err)
	}
	if len(remainingRows) == 0 {
		t.Fatal("workspace-folder removal lost remaining root rows")
	}
}
