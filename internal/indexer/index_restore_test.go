package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitialIndexingRestoresIndexesBeforePass2(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 505; i++ {
		path := filepath.Join(root, fmt.Sprintf("C%03d.php", i))
		content := fmt.Sprintf("<?php\nclass C%03d { public function value(): int { return %d; } }\n", i, i)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       root,
		WorkspaceRoots: []string{root},
		DBPath:         filepath.Join(t.TempDir(), "index.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Stop()

	if err := idx.Start(); err != nil {
		t.Fatal(err)
	}
	idx.WaitForReady()

	if idx.indexesDropped.Load() {
		t.Fatal("indexes remained dropped after initial indexing")
	}

	var indexCount int
	if err := idx.storage.DB().QueryRow(
		"SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_symbols_kind_parent_lower'",
	).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("expected idx_symbols_kind_parent_lower after initial indexing, got count %d", indexCount)
	}

	rows, err := idx.storage.DB().Query(
		"EXPLAIN QUERY PLAN SELECT name FROM symbols WHERE kind = ? AND lower(parent_name) IN (?, ?)",
		"method", "c001", "c002",
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), "idx_symbols_kind_parent_lower") {
		t.Fatalf("expected lookup to use idx_symbols_kind_parent_lower, plan: %v", plan)
	}
}
