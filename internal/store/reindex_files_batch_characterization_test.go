package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

const (
	batchReindexFileCount     = 5
	batchReindexUsagesPerFile = 300
)

func batchReindexFilePath(i int) string {
	return fmt.Sprintf("/batch/file%d.php", i)
}

func batchReindexClassName(i int) string {
	return fmt.Sprintf("App\\Batch\\C%d", i)
}

func batchReindexMethodName(i int) string {
	return fmt.Sprintf("App\\Batch\\C%d::m%d", i, i)
}

// batchReindexSymbolRows returns the persisted symbol rows of one file as
// ordered human-readable strings.
func batchReindexSymbolRows(t *testing.T, storage *Storage, filePath string) []string {
	t.Helper()
	symbols, err := storage.GetSymbolsByFile(filePath)
	if err != nil {
		t.Fatalf("GetSymbolsByFile(%s): %v", filePath, err)
	}
	rows := make([]string, 0, len(symbols))
	for _, s := range symbols {
		rows = append(rows, fmt.Sprintf("%s|%s|%s|%d:%d-%d:%d",
			s.Name, s.Kind, s.ParentName, s.Line, s.Col, s.EndLine, s.EndCol))
	}
	return rows
}

// batchReindexUsageStats aggregates the persisted usage rows of one file:
// total rows, distinct lines, min/max line, and rows matching the expected
// symbol name and column shape.
func batchReindexUsageStats(t *testing.T, storage *Storage, filePath, symbolName string) (count, distinctLines, minLine, maxLine, matching int) {
	t.Helper()
	row := storage.DB().QueryRow(
		`SELECT COUNT(*),
		        COUNT(DISTINCT line),
		        COALESCE(MIN(line), 0),
		        COALESCE(MAX(line), 0),
		        COALESCE(SUM(CASE WHEN symbol_name = ? AND col = 0 AND end_line = line AND end_col = 6 THEN 1 ELSE 0 END), 0)
		 FROM usages WHERE file_path = ?`,
		symbolName, filePath,
	)
	if err := row.Scan(&count, &distinctLines, &minLine, &maxLine, &matching); err != nil {
		t.Fatalf("query usage stats for %s: %v", filePath, err)
	}
	return count, distinctLines, minLine, maxLine, matching
}

// batchReindexPairs returns two-column rows of query in deterministic order.
func batchReindexPairs(t *testing.T, storage *Storage, query string) [][2]string {
	t.Helper()
	rows, err := storage.DB().Query(query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()

	var out [][2]string
	for rows.Next() {
		var first, second string
		if err := rows.Scan(&first, &second); err != nil {
			t.Fatalf("scan pair for %q: %v", query, err)
		}
		out = append(out, [2]string{first, second})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate pairs for %q: %v", query, err)
	}
	return out
}

// batchReindexTraitAliasRows returns all trait_aliases rows in deterministic
// order as human-readable strings.
func batchReindexTraitAliasRows(t *testing.T, storage *Storage) []string {
	t.Helper()
	rows, err := storage.DB().Query(
		`SELECT class_name, trait_name, method_name, alias_name, visibility, excluded
		 FROM trait_aliases
		 ORDER BY class_name, trait_name, method_name, alias_name, visibility, excluded`,
	)
	if err != nil {
		t.Fatalf("query trait_aliases: %v", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var class, trait, method, alias, visibility string
		var excluded int
		if err := rows.Scan(&class, &trait, &method, &alias, &visibility, &excluded); err != nil {
			t.Fatalf("scan trait_aliases: %v", err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%d", class, trait, method, alias, visibility, excluded))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate trait_aliases: %v", err)
	}
	return out
}

// batchReindexFileStateRow returns one persisted file_state row formatted as
// "mtime_ns|size|origin|origin_root".
func batchReindexFileStateRow(t *testing.T, storage *Storage, filePath string) string {
	t.Helper()
	var mtimeNs, size int64
	var origin, originRoot string
	if err := storage.DB().QueryRow(
		`SELECT mtime_ns, size, origin, origin_root FROM file_state WHERE file_path = ?`,
		filePath,
	).Scan(&mtimeNs, &size, &origin, &originRoot); err != nil {
		t.Fatalf("query file_state for %s: %v", filePath, err)
	}
	return fmt.Sprintf("%d|%d|%s|%s", mtimeNs, size, origin, originRoot)
}

func assertBatchReindexRowsEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got:  %v\n want: %v", label, got, want)
	}
}

func assertBatchReindexPairsEqual(t *testing.T, label string, got, want [][2]string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got:  %v\n want: %v", label, got, want)
	}
}

// assertBatchReindexUnchangedFile verifies the exact persisted state of one
// file that the second reindex pass does not touch.
func assertBatchReindexUnchangedFile(t *testing.T, storage *Storage, i int) {
	t.Helper()
	filePath := batchReindexFilePath(i)
	wantSymbols := []string{
		fmt.Sprintf("%s|class|App\\Batch\\Base%d|1:0-3:1", batchReindexClassName(i), i%2),
		fmt.Sprintf("%s|method|%s|6:4-8:5", batchReindexMethodName(i), batchReindexClassName(i)),
	}
	assertBatchReindexRowsEqual(t, fmt.Sprintf("symbols of %s", filePath),
		batchReindexSymbolRows(t, storage, filePath), wantSymbols)

	classLike, err := storage.FindSymbolsByFile(filePath)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(%s): %v", filePath, err)
	}
	if len(classLike) != 1 || classLike[0].Name != batchReindexClassName(i) {
		t.Errorf("FindSymbolsByFile(%s) = %+v, want only class %s", filePath, classLike, batchReindexClassName(i))
	}

	count, distinctLines, minLine, maxLine, matching := batchReindexUsageStats(t, storage, filePath, batchReindexMethodName(i))
	if count != batchReindexUsagesPerFile || distinctLines != batchReindexUsagesPerFile ||
		minLine != 11 || maxLine != 310 || matching != batchReindexUsagesPerFile {
		t.Errorf("usage stats of %s = count %d, distinct lines %d, lines %d..%d, matching %d; want %d/%d/11..310/%d",
			filePath, count, distinctLines, minLine, maxLine, matching,
			batchReindexUsagesPerFile, batchReindexUsagesPerFile, batchReindexUsagesPerFile)
	}

	wantDeps := []string{
		fmt.Sprintf("App\\Batch\\Base%d", i%2),
		batchReindexClassName(i),
		fmt.Sprintf("App\\Batch\\Dep%d", i),
		"App\\Batch\\DepShared",
		fmt.Sprintf("App\\Batch\\I%d", i%3),
		fmt.Sprintf("App\\Batch\\T%d", i%2),
	}
	deps, err := storage.FileDependencies(filePath)
	if err != nil {
		t.Fatalf("FileDependencies(%s): %v", filePath, err)
	}
	assertBatchReindexRowsEqual(t, fmt.Sprintf("deps of %s", filePath), deps, wantDeps)

	origin := string(OriginWorkspace)
	originRoot := ""
	if i == batchReindexFileCount-1 {
		origin = string(OriginStub)
		originRoot = "/vendor/stub"
	}
	wantState := fmt.Sprintf("%d|%d|%s|%s", 1000+int64(i)*100, 2000+int64(i)*10, origin, originRoot)
	if got := batchReindexFileStateRow(t, storage, filePath); got != wantState {
		t.Errorf("file_state of %s = %q, want %q", filePath, got, wantState)
	}
}

// TestReindexFilesLargeBatchPreservesExactRows characterizes the bulk
// ReindexFiles path with a batch large enough to exercise multi-file input,
// usage-batch flushing, duplicate-usage deduplication across a flush boundary,
// dependency deduplication, and preallocated allSymbols handling:
//   - five files x 300 unique usages (1500 unique usage rows, two insert chunks)
//     plus within-chunk and cross-chunk duplicate usages;
//   - exact symbols, usages, inheritance, implementations, trait_uses,
//     trait_aliases, file_deps, and file_state rows/counts;
//   - CreateIndexes still succeeds after the bulk pass, proving duplicates were
//     deduplicated before unique idx_usages_position is built;
//   - a second large pass replacing one existing file removes all stale rows
//     and leaves untouched files byte-for-byte equivalent.
func TestReindexFilesLargeBatchPreservesExactRows(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "reindex_batch.db"))
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes: %v", err)
	}

	batch := make([]FileSymbols, 0, batchReindexFileCount)
	for i := 0; i < batchReindexFileCount; i++ {
		filePath := batchReindexFilePath(i)
		traitName := fmt.Sprintf("App\\Batch\\T%d", i%2)

		classSym := testSymbol(batchReindexClassName(i), analysis.SymbolKindClass, fmt.Sprintf("App\\Batch\\Base%d", i%2), 0)
		classSym.FilePath = filePath
		classSym.Interfaces = []string{fmt.Sprintf("App\\Batch\\I%d", i%3)}
		classSym.Range = analysis.Range{
			StartPoint: analysis.Point{Row: 0, Column: 0},
			EndPoint:   analysis.Point{Row: 2, Column: 1},
		}

		methodSym := testSymbol(batchReindexMethodName(i), analysis.SymbolKindMethod, batchReindexClassName(i), 5)
		methodSym.FilePath = filePath
		methodSym.Range = analysis.Range{
			StartPoint: analysis.Point{Row: 5, Column: 4},
			EndPoint:   analysis.Point{Row: 7, Column: 5},
		}

		traitUse := testSymbol(batchReindexClassName(i), analysis.SymbolKindTraitUse, traitName, 10)
		traitUse.FilePath = filePath

		symbols := []analysis.Symbol{classSym, methodSym, traitUse}
		if i == 0 {
			alias := analysis.Symbol{
				Name:       batchReindexClassName(0),
				Kind:       analysis.SymbolKindTraitAlias,
				ParentName: traitName,
				MethodName: "m0",
				AliasName:  "aliasedM0",
				Visibility: "public",
				FilePath:   filePath,
			}
			excludedAlias := alias
			excludedAlias.AliasName = ""
			excludedAlias.Visibility = "protected"
			excludedAlias.Excluded = true
			symbols = append(symbols, alias, excludedAlias)
		}

		usageName := batchReindexMethodName(i)
		for j := 0; j < batchReindexUsagesPerFile; j++ {
			usage := usageSymbol(usageName, j+10, 0, j+10, 6)
			usage.FilePath = filePath
			symbols = append(symbols, usage)
			if j == 0 {
				// Within-chunk exact duplicate of the first usage.
				symbols = append(symbols, usage, usage)
			}
			if j == batchReindexUsagesPerFile-1 {
				// Within-chunk exact duplicate of the last usage.
				symbols = append(symbols, usage)
			}
		}

		origin := ""
		originRoot := ""
		if i == batchReindexFileCount-1 {
			origin = string(OriginStub)
			originRoot = "/vendor/stub"
		}

		batch = append(batch, FileSymbols{
			FilePath: filePath,
			MtimeNs:  1000 + int64(i)*100,
			Size:     2000 + int64(i)*10,
			Symbols:  symbols,
			Deps: []string{
				fmt.Sprintf("App\\Batch\\Dep%d", i),
				fmt.Sprintf("\\App\\Batch\\Dep%d", i), // leading-backslash duplicate
				"  App\\Batch\\DepShared  ",           // whitespace duplicate
				"App\\Batch\\DepShared",
				"",    // empty dependency must be skipped
				"   ", // whitespace-only dependency must be skipped
			},
			Origin:     origin,
			OriginRoot: originRoot,
		})
	}

	// Cross-chunk duplicate: repeat the first usage of file 3 (created in the
	// first usage insert chunk) after all 1500 unique usages (second chunk). It
	// must still be deduplicated before CreateIndexes builds the unique index.
	crossChunkDup := usageSymbol(batchReindexMethodName(3), 10, 0, 10, 6)
	crossChunkDup.FilePath = batchReindexFilePath(3)
	batch[batchReindexFileCount-1].Symbols = append(batch[batchReindexFileCount-1].Symbols, crossChunkDup)

	if err := storage.ReindexFiles(batch); err != nil {
		t.Fatalf("ReindexFiles large batch: %v", err)
	}

	for i := 0; i < batchReindexFileCount; i++ {
		assertBatchReindexUnchangedFile(t, storage, i)
	}

	assertBatchReindexPairsEqual(t, "inheritance rows",
		batchReindexPairs(t, storage, `SELECT child_name, parent_name FROM inheritance ORDER BY child_name, parent_name`),
		[][2]string{
			{"App\\Batch\\C0", "App\\Batch\\Base0"},
			{"App\\Batch\\C1", "App\\Batch\\Base1"},
			{"App\\Batch\\C2", "App\\Batch\\Base0"},
			{"App\\Batch\\C3", "App\\Batch\\Base1"},
			{"App\\Batch\\C4", "App\\Batch\\Base0"},
		})

	assertBatchReindexPairsEqual(t, "implementations rows",
		batchReindexPairs(t, storage, `SELECT class_name, interface_name FROM implementations ORDER BY class_name, interface_name`),
		[][2]string{
			{"App\\Batch\\C0", "App\\Batch\\I0"},
			{"App\\Batch\\C1", "App\\Batch\\I1"},
			{"App\\Batch\\C2", "App\\Batch\\I2"},
			{"App\\Batch\\C3", "App\\Batch\\I0"},
			{"App\\Batch\\C4", "App\\Batch\\I1"},
		})

	assertBatchReindexPairsEqual(t, "trait_uses rows",
		batchReindexPairs(t, storage, `SELECT class_name, trait_name FROM trait_uses ORDER BY class_name, trait_name`),
		[][2]string{
			{"App\\Batch\\C0", "App\\Batch\\T0"},
			{"App\\Batch\\C1", "App\\Batch\\T1"},
			{"App\\Batch\\C2", "App\\Batch\\T0"},
			{"App\\Batch\\C3", "App\\Batch\\T1"},
			{"App\\Batch\\C4", "App\\Batch\\T0"},
		})

	assertBatchReindexRowsEqual(t, "trait_aliases rows",
		batchReindexTraitAliasRows(t, storage),
		[]string{
			"App\\Batch\\C0|App\\Batch\\T0|m0||protected|1",
			"App\\Batch\\C0|App\\Batch\\T0|m0|aliasedM0|public|0",
		})

	wantCounts := map[string]int{
		"symbols":         10,
		"usages":          1500,
		"inheritance":     5,
		"implementations": 5,
		"trait_uses":      5,
		"trait_aliases":   2,
		"file_state":      5,
		"file_deps":       30,
	}
	for table, want := range wantCounts {
		if got := batchCount(t, storage, "SELECT COUNT(*) FROM "+table); got != want {
			t.Errorf("first pass %s row count = %d, want %d", table, got, want)
		}
	}

	// Duplicates were deduplicated, so building the unique usage-position index
	// must succeed.
	if err := storage.CreateIndexes(); err != nil {
		t.Fatalf("CreateIndexes after large batch: %v", err)
	}
	if got := batchCount(t, storage, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%'`); got != 28 {
		t.Fatalf("secondary index count after large batch CreateIndexes = %d, want 28", got)
	}

	// Second pass: replace one existing file in the bulk (index-dropped) path.
	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes before replacement pass: %v", err)
	}

	oldFilePath := batchReindexFilePath(0)
	newClass := testSymbol("App\\Batch\\C0New", analysis.SymbolKindClass, "App\\Batch\\BaseNew", 0)
	newClass.FilePath = oldFilePath
	newClass.Interfaces = []string{"App\\Batch\\I0"}
	newClass.Range = analysis.Range{
		StartPoint: analysis.Point{Row: 0, Column: 0},
		EndPoint:   analysis.Point{Row: 2, Column: 1},
	}
	newMethod := testSymbol("App\\Batch\\C0New::mNew", analysis.SymbolKindMethod, "App\\Batch\\C0New", 5)
	newMethod.FilePath = oldFilePath
	newMethod.Range = analysis.Range{
		StartPoint: analysis.Point{Row: 5, Column: 4},
		EndPoint:   analysis.Point{Row: 7, Column: 5},
	}
	newSymbols := []analysis.Symbol{newClass, newMethod}
	for j := 0; j < 5; j++ {
		usage := usageSymbol("App\\Batch\\C0New::mNew", 20+j, 0, 20+j, 6)
		usage.FilePath = oldFilePath
		newSymbols = append(newSymbols, usage)
		if j == 0 {
			newSymbols = append(newSymbols, usage)
		}
	}

	if err := storage.ReindexFiles([]FileSymbols{{
		FilePath: oldFilePath,
		MtimeNs:  5000,
		Size:     6000,
		Symbols:  newSymbols,
		Deps:     []string{"App\\Batch\\DepNew", "\\App\\Batch\\DepNew", "   "},
	}}); err != nil {
		t.Fatalf("ReindexFiles replacement pass: %v", err)
	}

	assertBatchReindexRowsEqual(t, "replacement symbols",
		batchReindexSymbolRows(t, storage, oldFilePath),
		[]string{
			"App\\Batch\\C0New|class|App\\Batch\\BaseNew|1:0-3:1",
			"App\\Batch\\C0New::mNew|method|App\\Batch\\C0New|6:4-8:5",
		})
	if got := batchReindexFileStateRow(t, storage, oldFilePath); got != "5000|6000|workspace|" {
		t.Errorf("replacement file_state = %q, want %q", got, "5000|6000|workspace|")
	}
	count, distinctLines, minLine, maxLine, matching := batchReindexUsageStats(t, storage, oldFilePath, "App\\Batch\\C0New::mNew")
	if count != 5 || distinctLines != 5 || minLine != 21 || maxLine != 25 || matching != 5 {
		t.Errorf("replacement usage stats = count %d, distinct lines %d, lines %d..%d, matching %d; want 5/5/21..25/5",
			count, distinctLines, minLine, maxLine, matching)
	}
	if stale := batchCount(t, storage, `SELECT COUNT(*) FROM usages WHERE file_path = '/batch/file0.php' AND symbol_name != 'App\Batch\C0New::mNew'`); stale != 0 {
		t.Errorf("stale usage rows for %s = %d, want 0", oldFilePath, stale)
	}
	if stale := batchCount(t, storage, `SELECT COUNT(*) FROM symbols WHERE file_path = '/batch/file0.php' AND name NOT IN ('App\Batch\C0New', 'App\Batch\C0New::mNew')`); stale != 0 {
		t.Errorf("stale symbol rows for %s = %d, want 0", oldFilePath, stale)
	}

	replacementDeps, err := storage.FileDependencies(oldFilePath)
	if err != nil {
		t.Fatalf("FileDependencies(%s): %v", oldFilePath, err)
	}
	assertBatchReindexRowsEqual(t, "replacement deps", replacementDeps,
		[]string{"App\\Batch\\BaseNew", "App\\Batch\\C0New", "App\\Batch\\DepNew", "App\\Batch\\I0"})

	assertBatchReindexPairsEqual(t, "replacement inheritance rows",
		batchReindexPairs(t, storage, `SELECT child_name, parent_name FROM inheritance ORDER BY child_name, parent_name`),
		[][2]string{
			{"App\\Batch\\C0New", "App\\Batch\\BaseNew"},
			{"App\\Batch\\C1", "App\\Batch\\Base1"},
			{"App\\Batch\\C2", "App\\Batch\\Base0"},
			{"App\\Batch\\C3", "App\\Batch\\Base1"},
			{"App\\Batch\\C4", "App\\Batch\\Base0"},
		})

	assertBatchReindexPairsEqual(t, "replacement implementations rows",
		batchReindexPairs(t, storage, `SELECT class_name, interface_name FROM implementations ORDER BY class_name, interface_name`),
		[][2]string{
			{"App\\Batch\\C0New", "App\\Batch\\I0"},
			{"App\\Batch\\C1", "App\\Batch\\I1"},
			{"App\\Batch\\C2", "App\\Batch\\I2"},
			{"App\\Batch\\C3", "App\\Batch\\I0"},
			{"App\\Batch\\C4", "App\\Batch\\I1"},
		})

	assertBatchReindexPairsEqual(t, "replacement trait_uses rows",
		batchReindexPairs(t, storage, `SELECT class_name, trait_name FROM trait_uses ORDER BY class_name, trait_name`),
		[][2]string{
			{"App\\Batch\\C1", "App\\Batch\\T1"},
			{"App\\Batch\\C2", "App\\Batch\\T0"},
			{"App\\Batch\\C3", "App\\Batch\\T1"},
			{"App\\Batch\\C4", "App\\Batch\\T0"},
		})

	if rows := batchReindexTraitAliasRows(t, storage); len(rows) != 0 {
		t.Errorf("trait_aliases rows after replacement = %v, want none", rows)
	}

	for i := 1; i < batchReindexFileCount; i++ {
		assertBatchReindexUnchangedFile(t, storage, i)
	}

	wantCountsAfterReplacement := map[string]int{
		"symbols":         10,
		"usages":          (batchReindexFileCount-1)*batchReindexUsagesPerFile + 5,
		"inheritance":     5,
		"implementations": 5,
		"trait_uses":      4,
		"trait_aliases":   0,
		"file_state":      5,
		"file_deps":       (batchReindexFileCount-1)*6 + 4,
	}
	for table, want := range wantCountsAfterReplacement {
		if got := batchCount(t, storage, "SELECT COUNT(*) FROM "+table); got != want {
			t.Errorf("replacement pass %s row count = %d, want %d", table, got, want)
		}
	}

	if err := storage.CreateIndexes(); err != nil {
		t.Fatalf("CreateIndexes after replacement pass: %v", err)
	}
	if got := batchCount(t, storage, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%'`); got != 28 {
		t.Fatalf("secondary index count after replacement CreateIndexes = %d, want 28", got)
	}
}
