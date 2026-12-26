package store

import (
	"fmt"
	"slices"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// batchUsageRows returns the persisted usage rows of one file as sorted,
// human-readable strings so tests can assert exact contents.
func batchUsageRows(t *testing.T, storage *Storage, filePath string) []string {
	t.Helper()
	usages, err := storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile(%s): %v", filePath, err)
	}
	rows := make([]string, 0, len(usages))
	for _, u := range usages {
		rows = append(rows, fmt.Sprintf("%s@%d:%d-%d:%d", u.SymbolName, u.Line, u.Col, u.EndLine, u.EndCol))
	}
	slices.Sort(rows)
	return rows
}

// batchCount runs a scalar aggregate query against the storage.
func batchCount(t *testing.T, storage *Storage, query string) int {
	t.Helper()
	var n int
	if err := storage.DB().QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func assertBatchUsageRows(t *testing.T, storage *Storage, filePath string, want []string) {
	t.Helper()
	got := batchUsageRows(t, storage, filePath)
	if !slices.Equal(got, want) {
		t.Errorf("usages of %s = %v, want %v", filePath, got, want)
	}
}

func seedFileUsages(t *testing.T, storage *Storage, filePath string, symbols ...analysis.Symbol) {
	t.Helper()
	if err := storage.ReplaceFileUsages(filePath, symbols); err != nil {
		t.Fatalf("seed ReplaceFileUsages(%s): %v", filePath, err)
	}
}

func TestReplaceFilesUsagesBatchReplacesInsertsClears(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/batch/replaced.php", usageSymbol("OldReplaced", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/batch/cleared_nil.php", usageSymbol("OldNil", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/batch/cleared_empty.php", usageSymbol("OldEmpty", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/batch/unrelated.php", usageSymbol("Keep", 0, 0, 0, 5))

	batch := []FileUsages{
		{FilePath: "/batch/replaced.php", Symbols: []analysis.Symbol{
			usageSymbol("NewOne", 1, 0, 1, 5),
			usageSymbol("NewOne", 1, 0, 1, 5), // exact duplicate position/name
			usageSymbol("NewTwo", 2, 3, 2, 9),
			testSymbol("IgnoredClass", analysis.SymbolKindClass, "", 3), // non-usage ignored
		}},
		{FilePath: "/batch/cleared_nil.php", Symbols: nil},
		{FilePath: "/batch/cleared_empty.php", Symbols: []analysis.Symbol{}},
		{FilePath: "/batch/inserted.php", Symbols: []analysis.Symbol{
			usageSymbol("Fresh", 0, 1, 0, 4),
		}},
	}
	if err := storage.ReplaceFilesUsages(batch); err != nil {
		t.Fatalf("ReplaceFilesUsages: %v", err)
	}

	assertBatchUsageRows(t, storage, "/batch/replaced.php", []string{
		"NewOne@2:0-2:5",
		"NewTwo@3:3-3:9",
	})
	assertBatchUsageRows(t, storage, "/batch/cleared_nil.php", []string{})
	assertBatchUsageRows(t, storage, "/batch/cleared_empty.php", []string{})
	assertBatchUsageRows(t, storage, "/batch/inserted.php", []string{"Fresh@1:1-1:4"})
	// Files outside the batch must survive untouched.
	assertBatchUsageRows(t, storage, "/batch/unrelated.php", []string{"Keep@1:0-1:5"})
}

func TestReplaceFilesUsagesDuplicatePathLaterWins(t *testing.T) {
	storage := newNavigationStorage(t)
	seedFileUsages(t, storage, "/batch/dup.php", usageSymbol("Old", 0, 0, 0, 1))

	if err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/batch/dup.php", Symbols: []analysis.Symbol{usageSymbol("First", 1, 0, 1, 1)}},
		{FilePath: "/batch/dup.php", Symbols: []analysis.Symbol{
			usageSymbol("Winner", 2, 0, 2, 4),
			usageSymbol("Winner", 2, 0, 2, 4), // dedup applies to the winning entry
		}},
	}); err != nil {
		t.Fatalf("ReplaceFilesUsages (later non-empty wins): %v", err)
	}
	assertBatchUsageRows(t, storage, "/batch/dup.php", []string{"Winner@3:0-3:4"})

	// A later empty entry clears the file, exactly like a sequential call would.
	if err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/batch/dup.php", Symbols: []analysis.Symbol{usageSymbol("FirstAgain", 4, 0, 4, 1)}},
		{FilePath: "/batch/dup.php", Symbols: nil},
	}); err != nil {
		t.Fatalf("ReplaceFilesUsages (later empty wins): %v", err)
	}
	assertBatchUsageRows(t, storage, "/batch/dup.php", []string{})
}

func TestReplaceFilesUsagesAtomicRollbackOnError(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/batch/early.php",
		usageSymbol("EarlyOne", 0, 0, 0, 3),
		usageSymbol("EarlyTwo", 1, 0, 1, 3),
	)
	seedFileUsages(t, storage, "/batch/later.php", usageSymbol("LaterOld", 0, 0, 0, 3))

	const trigger = `
CREATE TRIGGER reject_marker_usage
BEFORE INSERT ON usages
WHEN NEW.file_path = '/batch/later.php' AND NEW.symbol_name = 'Boom'
BEGIN
	SELECT RAISE(ABORT, 'marker usage rejected');
END`
	if _, err := storage.DB().Exec(trigger); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = storage.DB().Exec("DROP TRIGGER IF EXISTS reject_marker_usage")
	})

	err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/batch/early.php", Symbols: []analysis.Symbol{usageSymbol("EarlyNew", 5, 0, 5, 3)}},
		{FilePath: "/batch/new.php", Symbols: []analysis.Symbol{usageSymbol("NewFile", 6, 0, 6, 3)}},
		{FilePath: "/batch/later.php", Symbols: []analysis.Symbol{usageSymbol("Boom", 7, 0, 7, 3)}},
	})
	if err == nil {
		t.Fatal("ReplaceFilesUsages: expected error from reject trigger, got nil")
	}

	// No partial writes may survive: earlier, new, and later files keep their
	// pre-batch state.
	assertBatchUsageRows(t, storage, "/batch/early.php", []string{
		"EarlyOne@1:0-1:3",
		"EarlyTwo@2:0-2:3",
	})
	assertBatchUsageRows(t, storage, "/batch/later.php", []string{"LaterOld@1:0-1:3"})
	assertBatchUsageRows(t, storage, "/batch/new.php", []string{})

	// Positive control: without the rejecting trigger the very same batch must
	// succeed, proving the error above came from the trigger and not from an
	// unimplemented or always-failing path.
	if _, err := storage.DB().Exec("DROP TRIGGER IF EXISTS reject_marker_usage"); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/batch/early.php", Symbols: []analysis.Symbol{usageSymbol("EarlyNew", 5, 0, 5, 3)}},
		{FilePath: "/batch/new.php", Symbols: []analysis.Symbol{usageSymbol("NewFile", 6, 0, 6, 3)}},
		{FilePath: "/batch/later.php", Symbols: []analysis.Symbol{usageSymbol("Boom", 7, 0, 7, 3)}},
	}); err != nil {
		t.Fatalf("ReplaceFilesUsages without trigger: %v", err)
	}
	assertBatchUsageRows(t, storage, "/batch/early.php", []string{"EarlyNew@6:0-6:3"})
	assertBatchUsageRows(t, storage, "/batch/later.php", []string{"Boom@8:0-8:3"})
	assertBatchUsageRows(t, storage, "/batch/new.php", []string{"NewFile@7:0-7:3"})
}

func TestReplaceFilesUsagesEmptyInput(t *testing.T) {
	storage := newNavigationStorage(t)
	seedFileUsages(t, storage, "/batch/keep.php", usageSymbol("Keep", 0, 0, 0, 3))

	if err := storage.ReplaceFilesUsages(nil); err != nil {
		t.Fatalf("ReplaceFilesUsages(nil): %v", err)
	}
	if err := storage.ReplaceFilesUsages([]FileUsages{}); err != nil {
		t.Fatalf("ReplaceFilesUsages(empty): %v", err)
	}

	assertBatchUsageRows(t, storage, "/batch/keep.php", []string{"Keep@1:0-1:3"})
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != 1 {
		t.Errorf("usage row count after empty batches = %d, want 1", got)
	}
}

func TestReplaceFilesUsagesLargeBatchChunking(t *testing.T) {
	storage := newNavigationStorage(t)

	const totalFiles = 1500
	bulkPath := func(i int) string {
		return fmt.Sprintf("/bulk/file_%04d.php", i)
	}

	first := make([]FileUsages, 0, totalFiles)
	for i := 0; i < totalFiles; i++ {
		first = append(first, FileUsages{
			FilePath: bulkPath(i),
			Symbols:  []analysis.Symbol{usageSymbol(fmt.Sprintf("Sym%d", i), i, 0, i, 4)},
		})
	}
	if err := storage.ReplaceFilesUsages(first); err != nil {
		t.Fatalf("ReplaceFilesUsages(first large batch): %v", err)
	}
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != totalFiles {
		t.Fatalf("usage rows after first large batch = %d, want %d", got, totalFiles)
	}
	if got := batchCount(t, storage, "SELECT COUNT(DISTINCT file_path) FROM usages"); got != totalFiles {
		t.Fatalf("distinct files after first large batch = %d, want %d", got, totalFiles)
	}

	const replaced = 1100
	const cleared = 300
	second := make([]FileUsages, 0, replaced+cleared)
	for i := 0; i < replaced; i++ {
		// Same names/positions across files: dedup must be per file, not global.
		second = append(second, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol("ReplacedA", 0, 0, 0, 2),
				usageSymbol("ReplacedB", 0, 3, 0, 5),
			},
		})
	}
	for i := replaced; i < replaced+cleared; i++ {
		second = append(second, FileUsages{FilePath: bulkPath(i), Symbols: nil})
	}
	if err := storage.ReplaceFilesUsages(second); err != nil {
		t.Fatalf("ReplaceFilesUsages(second large batch): %v", err)
	}

	const untouched = totalFiles - replaced - cleared
	wantRows := replaced*2 + untouched
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != wantRows {
		t.Errorf("usage rows after second large batch = %d, want %d", got, wantRows)
	}
	if got := batchCount(t, storage, "SELECT COUNT(DISTINCT file_path) FROM usages"); got != replaced+untouched {
		t.Errorf("distinct files after second large batch = %d, want %d", got, replaced+untouched)
	}

	// Representative rows: first/last replaced, first/last cleared, untouched.
	wantReplaced := []string{"ReplacedA@1:0-1:2", "ReplacedB@1:3-1:5"}
	assertBatchUsageRows(t, storage, bulkPath(0), wantReplaced)
	assertBatchUsageRows(t, storage, bulkPath(replaced-1), wantReplaced)
	assertBatchUsageRows(t, storage, bulkPath(replaced), []string{})
	assertBatchUsageRows(t, storage, bulkPath(replaced+cleared-1), []string{})
	assertBatchUsageRows(t, storage, bulkPath(totalFiles-1), []string{
		fmt.Sprintf("Sym%d@%d:0-%d:4", totalFiles-1, totalFiles, totalFiles),
	})
}
