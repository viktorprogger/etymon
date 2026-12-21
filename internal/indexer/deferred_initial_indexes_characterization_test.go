package indexer

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// freshSecondaryIndexNames returns the full secondary-index set created by the
// current schema on a fresh database. It is the expected contract for the
// indexer lifecycle instead of a hardcoded list that invites blind updates.
func freshSecondaryIndexNames(t *testing.T) map[string]bool {
	t.Helper()
	fresh, err := store.NewStorage(filepath.Join(t.TempDir(), "fresh_schema.db"))
	if err != nil {
		t.Fatalf("NewStorage for fresh schema: %v", err)
	}
	names := indexNames(t, fresh.DB())
	if err := fresh.Close(); err != nil {
		t.Fatalf("close fresh schema storage: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("fresh schema created no secondary indexes")
	}
	return names
}

func indexNames(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query(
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

	expected := freshSecondaryIndexNames(t)
	got := indexNames(t, idx.storage.DB())
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("secondary indexes after WaitForReady:\n got:  %v\n want: %v (fresh schema)",
			sortedIndexNames(got), sortedIndexNames(expected))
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
