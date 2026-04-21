package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/indexer"
)

func TestBuildCodeLens_NilIndexer(t *testing.T) {
	cache := NewCodeLensCache()
	_, err := BuildCodeLens(cache, nil, "/tmp/test.php", []byte("<?php ?>"))
	if err == nil {
		t.Fatalf("expected error when indexer is nil")
	}
}

func TestBuildCodeLens_WithRealIndexer_IncludesLensesAndCaches(t *testing.T) {
	cache := NewCodeLensCache()
	defer cache.Clear()

	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}

	parentPath := filepath.Join(root, "Parent.php")
	childPath := filepath.Join(root, "Child.php")
	ifacePath := filepath.Join(root, "IName.php")

	parent := []byte("<?php\nnamespace App;\nclass ParentClass { public function getName(): string { return 'p'; } }\n")
	iface := []byte("<?php\nnamespace App;\ninterface IName { public function getName(): string; }\n")
	child := []byte("<?php\nnamespace App;\nclass ChildClass extends ParentClass implements IName { public function getName(): string { return 'x'; } }\n")

	if err := os.WriteFile(parentPath, parent, 0o644); err != nil {
		t.Fatalf("write parent: %v", err)
	}
	if err := os.WriteFile(ifacePath, iface, 0o644); err != nil {
		t.Fatalf("write iface: %v", err)
	}
	if err := os.WriteFile(childPath, child, 0o644); err != nil {
		t.Fatalf("write child: %v", err)
	}

	if err := idx.ReindexFile(parentPath); err != nil {
		t.Fatalf("reindex parent: %v", err)
	}
	if err := idx.ReindexFile(ifacePath); err != nil {
		t.Fatalf("reindex iface: %v", err)
	}
	if err := idx.ReindexFile(childPath); err != nil {
		t.Fatalf("reindex child: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	lenses1, err := BuildCodeLens(cache, idx, childPath, child)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses1) == 0 {
		t.Fatalf("expected at least one code lens")
	}

	seen := map[string]bool{"extends": false, "implements": false}
	for _, l := range lenses1 {
		if l.Command == nil {
			continue
		}
		if strings.HasPrefix(l.Command.Title, "extends") {
			seen["extends"] = true
		}
		if l.Command.Title == "implements" {
			seen["implements"] = true
		}
	}
	if !seen["extends"] {
		t.Fatalf("expected an extends code lens")
	}
	if !seen["implements"] {
		t.Fatalf("expected an implements code lens")
	}

	// Ensure we cache by calling again; result should be identical in length.
	lenses2, err := BuildCodeLens(cache, idx, childPath, child)
	if err != nil {
		t.Fatalf("BuildCodeLens(2) error: %v", err)
	}
	if len(lenses2) != len(lenses1) {
		t.Fatalf("expected cached lenses count %d, got %d", len(lenses1), len(lenses2))
	}

	cache.Invalidate(childPath)
	lenses3, err := BuildCodeLens(cache, idx, childPath, child)
	if err != nil {
		t.Fatalf("BuildCodeLens(3) error: %v", err)
	}
	if len(lenses3) == 0 {
		t.Fatalf("expected lenses after invalidation")
	}
}

func TestBuildCodeLens_IgnoresNonSymbolNodes(t *testing.T) {
	cache := NewCodeLensCache()
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}

	// Contains no class/interface/etc; should return nil error and 0 lenses.
	src := []byte("<?php\nnamespace App;\n$x = 1;\n")
	path := filepath.Join(root, "x.php")
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("reindex: %v", err)
	}

	lenses, err := BuildCodeLens(cache, idx, path, src)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses) != 0 {
		t.Fatalf("expected 0 lenses, got %d", len(lenses))
	}
}
