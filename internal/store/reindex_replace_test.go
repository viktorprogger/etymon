package store

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func reindexClass(name, parent, path string, line int) analysis.Symbol {
	sym := testSymbol(name, analysis.SymbolKindClass, parent, line)
	sym.FilePath = path
	return sym
}

func reindexMethod(name, parent, path string, line int) analysis.Symbol {
	sym := testSymbol(name, analysis.SymbolKindMethod, parent, line)
	sym.FilePath = path
	return sym
}

func reindexUsage(name, path string, startLine, startCol, endLine, endCol int) analysis.Symbol {
	sym := usageSymbol(name, startLine, startCol, endLine, endCol)
	sym.FilePath = path
	return sym
}

func inheritanceParents(t *testing.T, storage *Storage, child string) []string {
	t.Helper()
	rows, err := storage.DB().Query("SELECT parent_name FROM inheritance WHERE child_name = ? ORDER BY parent_name", child)
	if err != nil {
		t.Fatalf("query inheritance for %s: %v", child, err)
	}
	defer rows.Close()

	var parents []string
	for rows.Next() {
		var parent string
		if err := rows.Scan(&parent); err != nil {
			t.Fatalf("scan inheritance for %s: %v", child, err)
		}
		parents = append(parents, parent)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate inheritance for %s: %v", child, err)
	}
	return parents
}

func symbolNames(symbols []SymbolInfo) map[string]bool {
	out := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		out[sym.Name] = true
	}
	return out
}

// TestReindexFilesReplacesExistingAndInsertsNewWhenIndexesDropped exercises the
// bulk-insert fast path: indexes are dropped first, then one ReindexFiles call
// replaces an existing file and inserts a new one. It protects the usage
// deduplication that keeps CreateIndexes from failing on duplicate positions.
func TestReindexFilesReplacesExistingAndInsertsNewWhenIndexesDropped(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "reindex_replace.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes failed: %v", err)
	}

	if err := storage.ReindexFiles([]FileSymbols{{
		FilePath: "/old.php",
		MtimeNs:  1,
		Size:     10,
		Symbols: []analysis.Symbol{
			reindexClass("App\\OldA", "App\\OldBase", "/old.php", 1),
			reindexMethod("App\\OldA::m", "App\\OldA", "/old.php", 2),
			reindexUsage("App\\OldA::m", "/old.php", 3, 0, 3, 5),
		},
		Deps: []string{"App\\OldDep"},
	}}); err != nil {
		t.Fatalf("initial ReindexFiles failed: %v", err)
	}

	if err := storage.ReindexFiles([]FileSymbols{
		{
			FilePath: "/old.php",
			MtimeNs:  2,
			Size:     20,
			Symbols: []analysis.Symbol{
				reindexClass("App\\NewA", "App\\NewBase", "/old.php", 1),
				reindexMethod("App\\NewA::m", "App\\NewA", "/old.php", 2),
				reindexUsage("App\\NewA::m", "/old.php", 3, 0, 3, 5),
				// Identical position: must be deduplicated before CreateIndexes.
				reindexUsage("App\\NewA::m", "/old.php", 3, 0, 3, 5),
				reindexUsage("App\\NewA::m", "/old.php", 4, 0, 4, 5),
			},
			Deps: []string{"App\\NewDep"},
		},
		{
			FilePath: "/new.php",
			MtimeNs:  3,
			Size:     30,
			Symbols: []analysis.Symbol{
				reindexClass("App\\NewB", "", "/new.php", 1),
				reindexMethod("App\\NewB::run", "App\\NewB", "/new.php", 2),
				reindexUsage("App\\NewB::run", "/new.php", 3, 0, 3, 5),
				reindexUsage("App\\NewB::run", "/new.php", 3, 0, 3, 5),
			},
			Deps: []string{"App\\NewDep2"},
		},
	}); err != nil {
		t.Fatalf("replacement ReindexFiles failed: %v", err)
	}

	oldSymbols, err := storage.GetSymbolsByFile("/old.php")
	if err != nil {
		t.Fatalf("GetSymbolsByFile(/old.php) failed: %v", err)
	}
	wantOldSymbols := map[string]bool{"App\\NewA": true, "App\\NewA::m": true}
	if got := symbolNames(oldSymbols); len(got) != len(wantOldSymbols) || !reflect.DeepEqual(got, wantOldSymbols) {
		t.Fatalf("/old.php symbols = %v, want %v", got, wantOldSymbols)
	}

	oldUsages, err := storage.FindUsagesByFile("/old.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile(/old.php) failed: %v", err)
	}
	if len(oldUsages) != 2 {
		t.Fatalf("/old.php usages = %+v, want 2 deduplicated rows", oldUsages)
	}
	for _, usage := range oldUsages {
		if usage.SymbolName != "App\\NewA::m" {
			t.Fatalf("/old.php kept stale usage %+v", usage)
		}
	}

	if parents := inheritanceParents(t, storage, "App\\OldA"); len(parents) != 0 {
		t.Fatalf("stale inheritance row for App\\OldA: %v", parents)
	}
	if parents := inheritanceParents(t, storage, "App\\NewA"); !reflect.DeepEqual(parents, []string{"App\\NewBase"}) {
		t.Fatalf("App\\NewA parents = %v, want [App\\NewBase]", parents)
	}
	if parents := inheritanceParents(t, storage, "App\\NewB"); len(parents) != 0 {
		t.Fatalf("unexpected inheritance rows for App\\NewB: %v", parents)
	}

	oldDeps, err := storage.FileDependencies("/old.php")
	if err != nil {
		t.Fatalf("FileDependencies(/old.php) failed: %v", err)
	}
	if want := []string{"App\\NewA", "App\\NewBase", "App\\NewDep"}; !reflect.DeepEqual(oldDeps, want) {
		t.Fatalf("/old.php deps = %v, want %v", oldDeps, want)
	}

	newSymbols, err := storage.GetSymbolsByFile("/new.php")
	if err != nil {
		t.Fatalf("GetSymbolsByFile(/new.php) failed: %v", err)
	}
	wantNewSymbols := map[string]bool{"App\\NewB": true, "App\\NewB::run": true}
	if got := symbolNames(newSymbols); len(got) != len(wantNewSymbols) || !reflect.DeepEqual(got, wantNewSymbols) {
		t.Fatalf("/new.php symbols = %v, want %v", got, wantNewSymbols)
	}

	newUsages, err := storage.FindUsagesByFile("/new.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile(/new.php) failed: %v", err)
	}
	if len(newUsages) != 1 || newUsages[0].SymbolName != "App\\NewB::run" {
		t.Fatalf("/new.php usages = %+v, want one App\\NewB::run row", newUsages)
	}

	newDeps, err := storage.FileDependencies("/new.php")
	if err != nil {
		t.Fatalf("FileDependencies(/new.php) failed: %v", err)
	}
	if want := []string{"App\\NewB", "App\\NewDep2"}; !reflect.DeepEqual(newDeps, want) {
		t.Fatalf("/new.php deps = %v, want %v", newDeps, want)
	}

	if err := storage.CreateIndexes(); err != nil {
		t.Fatalf("CreateIndexes after reindex failed: %v", err)
	}
}
