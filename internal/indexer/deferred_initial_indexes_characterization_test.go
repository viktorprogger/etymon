package indexer

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"
)

// exp13SecondaryIndexes is the exact set of secondary indexes created by
// store.Storage.CreateIndexes and dropped by store.Storage.DropIndexes.
var exp13SecondaryIndexes = []string{
	"idx_symbols_name",
	"idx_symbols_kind",
	"idx_symbols_file",
	"idx_parent",
	"idx_child",
	"idx_implementations_interface",
	"idx_implementations_class",
	"idx_usages_symbol",
	"idx_usages_file",
	"idx_usages_position",
	"idx_file_state_path",
	"idx_file_state_origin",
	"idx_file_deps_fqcn",
	"idx_trait_uses_trait",
	"idx_trait_aliases_method",
	"idx_symbols_kind_parent_lower",
	"idx_symbols_kind_name_lower",
	"idx_usages_symbol_lower",
	"idx_inheritance_child_lower",
	"idx_inheritance_parent_lower",
	"idx_implementations_class_lower",
	"idx_implementations_interface_lower",
	"idx_trait_uses_class_lower",
	"idx_trait_uses_trait_lower",
	"idx_trait_aliases_class_lower",
	"idx_file_deps_fqcn_lower",
}

func exp13IndexNames(t *testing.T, idx *Indexer) map[string]bool {
	t.Helper()
	rows, err := idx.storage.DB().Query(
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%' ORDER BY name`,
	)
	if err != nil {
		t.Fatalf("query index names: %v", err)
	}
	defer rows.Close()

	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate index names: %v", err)
	}
	return names
}

// TestDeferredInitialIndexesFullyRestoredAtReady characterizes the initial
// indexing lifecycle with more than the 500-file DropIndexes threshold: by the
// time WaitForReady returns, every secondary index must be back (including the
// UNIQUE usages position index) and bulk Pass 2 usages must be durable.
//
// This test passes on the old lifecycle and must keep passing when index
// recreation is deferred during eager initial Pass 2.
func TestDeferredInitialIndexesFullyRestoredAtReady(t *testing.T) {
	dir := t.TempDir()

	// 1 declaration file + 504 caller files = 505 files, crossing the
	// 500-file threshold that drops the secondary indexes.
	writePHPFile(t, dir, "Target.php", `<?php
namespace App;
class Target {
    public static function make(): void {}
    public function hit(): void {}
}
`)

	const callerCount = 504
	callerPaths := make([]string, 0, callerCount)
	for i := 0; i < callerCount; i++ {
		source := fmt.Sprintf(`<?php
namespace App;
function run%d(Target $t): void {
    $t->hit();
    Target::make();
}
`, i)
		callerPaths = append(callerPaths, writePHPFile(t, dir, fmt.Sprintf("caller%03d.php", i), source))
	}
	if total := 1 + len(callerPaths); total <= 500 {
		t.Fatalf("test setup indexes %d files, want more than 500", total)
	}

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       dir,
		WorkspaceRoots: []string{dir},
		DBPath:         filepath.Join(t.TempDir(), "index.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(idx.Stop)

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	if idx.indexesDropped.Load() {
		t.Fatal("indexes remained dropped after WaitForReady returned")
	}

	got := exp13IndexNames(t, idx)
	for _, name := range exp13SecondaryIndexes {
		if !got[name] {
			t.Errorf("secondary index %s missing after WaitForReady; present indexes: %v", name, sortedIndexNames(got))
		}
	}
	if len(got) != len(exp13SecondaryIndexes) {
		t.Errorf("found %d secondary indexes after WaitForReady, want %d: %v",
			len(got), len(exp13SecondaryIndexes), sortedIndexNames(got))
	}

	// A representative caller must have its Pass 2 usage rows persisted.
	representative := callerPaths[0]
	usageRows, err := idx.storage.DB().Query(
		`SELECT symbol_name FROM usages WHERE file_path = ? ORDER BY symbol_name`, representative,
	)
	if err != nil {
		t.Fatalf("query usages of %s: %v", representative, err)
	}
	var usageSymbols []string
	for usageRows.Next() {
		var symbol string
		if err := usageRows.Scan(&symbol); err != nil {
			usageRows.Close()
			t.Fatalf("scan usage of %s: %v", representative, err)
		}
		usageSymbols = append(usageSymbols, symbol)
	}
	usageRows.Close()
	if err := usageRows.Err(); err != nil {
		t.Fatalf("iterate usages of %s: %v", representative, err)
	}
	if len(usageSymbols) == 0 {
		t.Fatalf("no usage rows stored for representative caller %s", representative)
	}
	for _, want := range []string{"App\\Target::hit", "App\\Target::make"} {
		found := false
		for _, symbol := range usageSymbols {
			if symbol == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("representative caller %s usages %v are missing %s", representative, usageSymbols, want)
		}
	}

	// The final state must include the UNIQUE usages position index, not just
	// an index with that name: inserting an exact duplicate row must fail.
	var symbol, filePath string
	var line, col, endLine, endCol int
	if err := idx.storage.DB().QueryRow(
		`SELECT symbol_name, file_path, line, col, end_line, end_col FROM usages LIMIT 1`,
	).Scan(&symbol, &filePath, &line, &col, &endLine, &endCol); err != nil {
		t.Fatalf("read one usage row: %v", err)
	}
	if _, err := idx.storage.DB().Exec(
		`INSERT INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES (?, ?, ?, ?, ?, ?)`,
		symbol, filePath, line, col, endLine, endCol,
	); err == nil {
		t.Fatalf("duplicate usage insert succeeded: idx_usages_position is not UNIQUE (row %s@%s:%d:%d-%d:%d)",
			symbol, filePath, line, col, endLine, endCol)
	}
}

func sortedIndexNames(names map[string]bool) []string {
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
