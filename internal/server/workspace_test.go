package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestIsPathWithinWorkspace(t *testing.T) {
	tests := []struct {
		name          string
		path          string
		workspaceRoot string
		want          bool
	}{
		{
			name:          "exact root match",
			path:          "/workspace/src/Foo.php",
			workspaceRoot: "/workspace",
			want:          true,
		},
		{
			name:          "path equal to root",
			path:          "/workspace",
			workspaceRoot: "/workspace",
			want:          true,
		},
		{
			name:          "false prefix match (evil dir)",
			path:          "/workspace-evil/src/Foo.php",
			workspaceRoot: "/workspace",
			want:          false,
		},
		{
			name:          "sibling directory",
			path:          "/other/Foo.php",
			workspaceRoot: "/workspace",
			want:          false,
		},
		{
			name:          "empty workspace root",
			path:          "/workspace/src/Foo.php",
			workspaceRoot: "",
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isPathWithinWorkspace(tt.path, tt.workspaceRoot)
			if got != tt.want {
				t.Errorf("isPathWithinWorkspace(%q, %q) = %v, want %v", tt.path, tt.workspaceRoot, got, tt.want)
			}
		})
	}
}

func TestHandleDidChangeWorkspaceFolders_SharedModeIndexesAddedRoot(t *testing.T) {
	root := t.TempDir()
	addedRoot := t.TempDir()
	addedFile := filepath.Join(addedRoot, "PreExisting.php")
	writeFile(t, addedFile, "<?php\nnamespace Added;\nclass PreExisting {}\n")

	ts := newTestServerForRoot(t, root)
	ts.GetConfig().RootPath = root
	ts.GetConfig().WorkspaceRoots = []string{root}
	ts.GetConfig().MultiRootMode = "shared"

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	t.Cleanup(func() { idx.Stop() })
	idx.WaitForReady()

	err := ts.HandleDidChangeWorkspaceFolders(newNoopGLSPContext(), &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Added: []protocol.WorkspaceFolder{{URI: util.PathToURI(addedRoot), Name: "added"}},
		},
	})
	if err != nil {
		t.Fatalf("HandleDidChangeWorkspaceFolders error: %v", err)
	}

	if roots := ts.GetIndexerManager().GetRoots(); !slices.Contains(roots, addedRoot) {
		t.Fatalf("added root not registered in shared indexer, roots = %v", roots)
	}
	waitForIndexedSymbols(t, idx, `Added\PreExisting`)
}

func TestEnqueueDirectoryFiles_ShortFilename(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a short-named file (less than 4 chars) that should not cause panic.
	shortFile := filepath.Join(tmpDir, "a")
	if err := os.WriteFile(shortFile, []byte("content"), 0o644); err != nil {
		t.Fatalf("failed to write short file: %v", err)
	}

	// Create a PHP file alongside it.
	phpFile := filepath.Join(tmpDir, "Test.php")
	if err := os.WriteFile(phpFile, []byte("<?php class Test {}"), 0o644); err != nil {
		t.Fatalf("failed to write php file: %v", err)
	}

	srv := newTestServerForRoot(t, tmpDir)
	idx := startServerIndexer(t, srv)

	// This must not panic.
	srv.enqueueDirectoryFiles(tmpDir)
	srv.changeThrottle.FlushNow()
	srv.reindexQueue.Wait()

	if !fileHasSymbol(idx, phpFile, "Test") {
		t.Fatalf("queued directory file %s was not indexed", phpFile)
	}
}
