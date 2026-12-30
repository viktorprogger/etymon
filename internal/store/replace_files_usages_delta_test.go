package store

import (
	"fmt"
	"slices"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

type deltaUsageRowRecord struct {
	RowID   int64
	Symbol  string
	Line    int
	Col     int
	EndLine int
	EndCol  int
}

func (r deltaUsageRowRecord) key() string {
	return fmt.Sprintf("%s@%d:%d-%d:%d", r.Symbol, r.Line, r.Col, r.EndLine, r.EndCol)
}

// deltaUsageRowsWithRowID returns every stored usage row of filePath together
// with its SQLite rowid, ordered by rowid. Duplicate rows are preserved so
// tests can model the state that exists while idx_usages_position is absent.
func deltaUsageRowsWithRowID(t *testing.T, storage *Storage, filePath string) []deltaUsageRowRecord {
	t.Helper()
	rows, err := storage.DB().Query(
		`SELECT rowid, symbol_name, line, col, end_line, end_col
		 FROM usages WHERE file_path = ? ORDER BY rowid`, filePath)
	if err != nil {
		t.Fatalf("query usage rows with rowid for %s: %v", filePath, err)
	}
	defer rows.Close()

	var out []deltaUsageRowRecord
	for rows.Next() {
		var rec deltaUsageRowRecord
		if err := rows.Scan(&rec.RowID, &rec.Symbol, &rec.Line, &rec.Col, &rec.EndLine, &rec.EndCol); err != nil {
			t.Fatalf("scan usage row with rowid for %s: %v", filePath, err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate usage rows with rowid for %s: %v", filePath, err)
	}
	return out
}

// deltaUsageRowIDsByKey groups the rowids of filePath by the canonical
// human-readable row key used by batchUsageRows.
func deltaUsageRowIDsByKey(t *testing.T, storage *Storage, filePath string) map[string][]int64 {
	t.Helper()
	out := make(map[string][]int64)
	for _, rec := range deltaUsageRowsWithRowID(t, storage, filePath) {
		key := rec.key()
		out[key] = append(out[key], rec.RowID)
	}
	return out
}

func deltaIntersectIDs(a, b []int64) []int64 {
	var out []int64
	for _, id := range a {
		if slices.Contains(b, id) {
			out = append(out, id)
		}
	}
	return out
}

type deltaAuditEvent struct {
	Op         string
	Symbol     string
	FilePath   string
	Line       int
	Col        int
	EndLine    int
	EndCol     int
	UsageRowID int64
}

// deltaInstallUsageWriteAudit installs triggers that record every usage row
// insert/delete/update into a test-local audit table. Callers install the
// audit after seeding, then inspect which rows the batch actually rewrote.
func deltaInstallUsageWriteAudit(t *testing.T, storage *Storage) {
	t.Helper()
	statements := []string{
		`CREATE TABLE usage_write_audit (
			op TEXT NOT NULL,
			symbol_name TEXT NOT NULL,
			file_path TEXT NOT NULL,
			line INTEGER NOT NULL,
			col INTEGER NOT NULL,
			end_line INTEGER NOT NULL,
			end_col INTEGER NOT NULL,
			usage_rowid INTEGER NOT NULL
		)`,
		`CREATE TRIGGER delta_audit_usages_insert AFTER INSERT ON usages BEGIN
			INSERT INTO usage_write_audit (op, symbol_name, file_path, line, col, end_line, end_col, usage_rowid)
			VALUES ('INSERT', NEW.symbol_name, NEW.file_path, NEW.line, NEW.col, NEW.end_line, NEW.end_col, NEW.rowid);
		END`,
		`CREATE TRIGGER delta_audit_usages_delete AFTER DELETE ON usages BEGIN
			INSERT INTO usage_write_audit (op, symbol_name, file_path, line, col, end_line, end_col, usage_rowid)
			VALUES ('DELETE', OLD.symbol_name, OLD.file_path, OLD.line, OLD.col, OLD.end_line, OLD.end_col, OLD.rowid);
		END`,
		`CREATE TRIGGER delta_audit_usages_update AFTER UPDATE ON usages BEGIN
			INSERT INTO usage_write_audit (op, symbol_name, file_path, line, col, end_line, end_col, usage_rowid)
			VALUES ('UPDATE', NEW.symbol_name, NEW.file_path, NEW.line, NEW.col, NEW.end_line, NEW.end_col, NEW.rowid);
		END`,
	}
	for _, stmt := range statements {
		if _, err := storage.DB().Exec(stmt); err != nil {
			t.Fatalf("install usage write audit: %v\n%s", err, stmt)
		}
	}
	t.Cleanup(func() {
		for _, name := range []string{
			"delta_audit_usages_insert",
			"delta_audit_usages_delete",
			"delta_audit_usages_update",
		} {
			_, _ = storage.DB().Exec("DROP TRIGGER IF EXISTS " + name)
		}
		_, _ = storage.DB().Exec("DROP TABLE IF EXISTS usage_write_audit")
	})
}

func deltaReadAuditEvents(t *testing.T, storage *Storage) []deltaAuditEvent {
	t.Helper()
	rows, err := storage.DB().Query(
		`SELECT op, symbol_name, file_path, line, col, end_line, end_col, usage_rowid
		 FROM usage_write_audit ORDER BY rowid`)
	if err != nil {
		t.Fatalf("query usage write audit: %v", err)
	}
	defer rows.Close()

	var out []deltaAuditEvent
	for rows.Next() {
		var ev deltaAuditEvent
		if err := rows.Scan(
			&ev.Op, &ev.Symbol, &ev.FilePath,
			&ev.Line, &ev.Col, &ev.EndLine, &ev.EndCol, &ev.UsageRowID,
		); err != nil {
			t.Fatalf("scan usage write audit: %v", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate usage write audit: %v", err)
	}
	return out
}

func deltaInsertUsageRowRaw(t *testing.T, storage *Storage, filePath, symbol string, line, col, endLine, endCol int) int64 {
	t.Helper()
	res, err := storage.DB().Exec(
		`INSERT INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES (?, ?, ?, ?, ?, ?)`,
		symbol, filePath, line, col, endLine, endCol)
	if err != nil {
		t.Fatalf("insert raw usage row %q in %s: %v", symbol, filePath, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id for raw usage row %q in %s: %v", symbol, filePath, err)
	}
	return id
}

// TestReplaceFilesUsagesDeltaWriteAuditSkipsUnchangedRows characterizes the
// core delta write contract: unchanged usage rows must survive a mixed batch
// without being deleted, inserted, or updated, and their rowids must stay
// stable. Changed/removed/added rows must still be rewritten and the final
// rows must match exactly.
func TestReplaceFilesUsagesDeltaWriteAuditSkipsUnchangedRows(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/delta/mixed.php",
		usageSymbol("UnchangedA", 0, 0, 0, 5),
		usageSymbol("UnchangedB", 1, 0, 1, 5),
		usageSymbol("Removed", 2, 0, 2, 5),
		usageSymbol("RenamedOld", 3, 0, 3, 5),
	)
	seedFileUsages(t, storage, "/delta/second.php", usageSymbol("SecondUnchanged", 0, 0, 0, 4))
	seedFileUsages(t, storage, "/delta/unrelated.php", usageSymbol("Unrelated", 0, 0, 0, 3))

	beforeMixed := deltaUsageRowIDsByKey(t, storage, "/delta/mixed.php")
	beforeSecond := deltaUsageRowIDsByKey(t, storage, "/delta/second.php")
	beforeUnrelated := deltaUsageRowIDsByKey(t, storage, "/delta/unrelated.php")

	deltaInstallUsageWriteAudit(t, storage)

	err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/delta/mixed.php", Symbols: []analysis.Symbol{
			usageSymbol("UnchangedA", 0, 0, 0, 5),
			usageSymbol("UnchangedB", 1, 0, 1, 5),
			usageSymbol("RenamedNew", 3, 0, 3, 5),
			usageSymbol("Added", 4, 0, 4, 5),
			usageSymbol("Added", 4, 0, 4, 5), // exact duplicate final row
			testSymbol("IgnoredClass", analysis.SymbolKindClass, "", 5),
		}},
		{FilePath: "/delta/second.php", Symbols: []analysis.Symbol{
			usageSymbol("SecondUnchanged", 0, 0, 0, 4),
		}},
	})
	if err != nil {
		t.Fatalf("ReplaceFilesUsages: %v", err)
	}

	unchangedKeys := []string{
		"UnchangedA@1:0-1:5",
		"UnchangedB@2:0-2:5",
	}
	unchangedSymbols := map[string]bool{"UnchangedA": true, "UnchangedB": true}
	unchangedRowIDs := make(map[int64]bool)
	for _, key := range unchangedKeys {
		for _, id := range beforeMixed[key] {
			unchangedRowIDs[id] = true
		}
	}

	events := deltaReadAuditEvents(t, storage)
	var sawRemovedDelete, sawAddedInsert, sawChangedWrite bool
	for _, ev := range events {
		if ev.FilePath == "/delta/second.php" {
			t.Errorf("unchanged file /delta/second.php was rewritten: %s %q rowid=%d", ev.Op, ev.Symbol, ev.UsageRowID)
		}
		if ev.FilePath == "/delta/unrelated.php" {
			t.Errorf("unrelated file /delta/unrelated.php was rewritten: %s %q rowid=%d", ev.Op, ev.Symbol, ev.UsageRowID)
		}
		if ev.FilePath != "/delta/mixed.php" {
			continue
		}
		if unchangedSymbols[ev.Symbol] || unchangedRowIDs[ev.UsageRowID] {
			t.Errorf("unchanged row in /delta/mixed.php was rewritten: %s %q rowid=%d", ev.Op, ev.Symbol, ev.UsageRowID)
		}
		switch {
		case ev.Op == "DELETE" && ev.Symbol == "Removed":
			sawRemovedDelete = true
		case ev.Op == "INSERT" && ev.Symbol == "Added":
			sawAddedInsert = true
		}
		if ev.Symbol == "RenamedOld" || ev.Symbol == "RenamedNew" {
			sawChangedWrite = true
		}
	}
	if !sawRemovedDelete {
		t.Errorf("removed usage row did not produce a DELETE audit event: %+v", events)
	}
	if !sawAddedInsert {
		t.Errorf("added usage row did not produce an INSERT audit event: %+v", events)
	}
	if !sawChangedWrite {
		t.Errorf("renamed usage row did not produce a write audit event: %+v", events)
	}

	assertBatchUsageRows(t, storage, "/delta/mixed.php", []string{
		"Added@5:0-5:5",
		"RenamedNew@4:0-4:5",
		"UnchangedA@1:0-1:5",
		"UnchangedB@2:0-2:5",
	})
	assertBatchUsageRows(t, storage, "/delta/second.php", []string{"SecondUnchanged@1:0-1:4"})
	assertBatchUsageRows(t, storage, "/delta/unrelated.php", []string{"Unrelated@1:0-1:3"})

	// Unchanged rows must keep their original rowids.
	afterMixed := deltaUsageRowIDsByKey(t, storage, "/delta/mixed.php")
	for _, key := range unchangedKeys {
		if !slices.Equal(beforeMixed[key], afterMixed[key]) {
			t.Errorf("rowid for unchanged %s in /delta/mixed.php changed: before=%v after=%v",
				key, beforeMixed[key], afterMixed[key])
		}
	}
	afterSecond := deltaUsageRowIDsByKey(t, storage, "/delta/second.php")
	if !slices.Equal(beforeSecond["SecondUnchanged@1:0-1:4"], afterSecond["SecondUnchanged@1:0-1:4"]) {
		t.Errorf("rowid for unchanged /delta/second.php changed: before=%v after=%v",
			beforeSecond["SecondUnchanged@1:0-1:4"], afterSecond["SecondUnchanged@1:0-1:4"])
	}
	afterUnrelated := deltaUsageRowIDsByKey(t, storage, "/delta/unrelated.php")
	if !slices.Equal(beforeUnrelated["Unrelated@1:0-1:3"], afterUnrelated["Unrelated@1:0-1:3"]) {
		t.Errorf("rowid for unrelated /delta/unrelated.php changed: before=%v after=%v",
			beforeUnrelated["Unrelated@1:0-1:3"], afterUnrelated["Unrelated@1:0-1:3"])
	}
}

// TestReplaceFilesUsagesDeltaMixedBatch exercises the replacement semantics
// across unchanged, renamed-at-same-position, removed, added, brand new,
// cleared, duplicate-path, duplicate-symbol, non-usage, and unrelated files.
func TestReplaceFilesUsagesDeltaMixedBatch(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/mixed/unchanged.php",
		usageSymbol("StableA", 0, 0, 0, 4),
		usageSymbol("StableB", 1, 0, 1, 4),
	)
	seedFileUsages(t, storage, "/mixed/renamed.php", usageSymbol("RenamedOld", 0, 0, 0, 7))
	seedFileUsages(t, storage, "/mixed/removed.php",
		usageSymbol("KeepRemoved", 0, 0, 0, 3),
		usageSymbol("DropMe", 1, 0, 1, 6),
	)
	seedFileUsages(t, storage, "/mixed/added.php", usageSymbol("Existing", 0, 0, 0, 8))
	seedFileUsages(t, storage, "/mixed/cleared_nil.php", usageSymbol("GoneNil", 0, 0, 0, 3))
	seedFileUsages(t, storage, "/mixed/cleared_empty.php", usageSymbol("GoneEmpty", 0, 0, 0, 3))
	seedFileUsages(t, storage, "/mixed/dup_path.php", usageSymbol("OldDupPath", 0, 0, 0, 3))
	seedFileUsages(t, storage, "/mixed/cleared_by_nonusage.php", usageSymbol("OldUsage", 0, 0, 0, 3))
	seedFileUsages(t, storage, "/mixed/unrelated.php", usageSymbol("Unrelated", 0, 0, 0, 3))

	unrelatedBefore := deltaUsageRowIDsByKey(t, storage, "/mixed/unrelated.php")

	err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/mixed/unchanged.php", Symbols: []analysis.Symbol{
			// Input order is reversed: the stored multiset is unchanged.
			usageSymbol("StableB", 1, 0, 1, 4),
			usageSymbol("StableA", 0, 0, 0, 4),
		}},
		{FilePath: "/mixed/renamed.php", Symbols: []analysis.Symbol{
			usageSymbol("RenamedNew", 0, 0, 0, 7),
		}},
		{FilePath: "/mixed/removed.php", Symbols: []analysis.Symbol{
			usageSymbol("KeepRemoved", 0, 0, 0, 3),
		}},
		{FilePath: "/mixed/added.php", Symbols: []analysis.Symbol{
			usageSymbol("Existing", 0, 0, 0, 8),
			usageSymbol("Added", 1, 2, 1, 9),
		}},
		{FilePath: "/mixed/newfile.php", Symbols: []analysis.Symbol{
			usageSymbol("FreshA", 0, 0, 0, 4),
			usageSymbol("FreshB", 2, 1, 2, 5),
			testSymbol("IgnoredNewClass", analysis.SymbolKindClass, "", 3),
		}},
		{FilePath: "/mixed/cleared_nil.php", Symbols: nil},
		{FilePath: "/mixed/cleared_empty.php", Symbols: []analysis.Symbol{}},
		{FilePath: "/mixed/dup_path.php", Symbols: []analysis.Symbol{
			usageSymbol("FirstEntry", 2, 0, 2, 3),
		}},
		{FilePath: "/mixed/dup_path.php", Symbols: []analysis.Symbol{
			usageSymbol("LastEntry", 5, 0, 5, 3),
			usageSymbol("LastEntry", 5, 0, 5, 3),
		}},
		{FilePath: "/mixed/dup_symbols.php", Symbols: []analysis.Symbol{
			usageSymbol("DupFinal", 0, 0, 0, 5),
			usageSymbol("DupFinal", 0, 0, 0, 5),
			usageSymbol("DupFinal", 1, 0, 1, 5),
			testSymbol("IgnoredDupMethod", analysis.SymbolKindMethod, "SomeClass", 2),
		}},
		{FilePath: "/mixed/cleared_by_nonusage.php", Symbols: []analysis.Symbol{
			testSymbol("IgnoredOnlyClass", analysis.SymbolKindClass, "", 0),
		}},
	})
	if err != nil {
		t.Fatalf("ReplaceFilesUsages: %v", err)
	}

	assertBatchUsageRows(t, storage, "/mixed/unchanged.php", []string{
		"StableA@1:0-1:4",
		"StableB@2:0-2:4",
	})
	assertBatchUsageRows(t, storage, "/mixed/renamed.php", []string{"RenamedNew@1:0-1:7"})
	assertBatchUsageRows(t, storage, "/mixed/removed.php", []string{"KeepRemoved@1:0-1:3"})
	assertBatchUsageRows(t, storage, "/mixed/added.php", []string{
		"Added@2:2-2:9",
		"Existing@1:0-1:8",
	})
	assertBatchUsageRows(t, storage, "/mixed/newfile.php", []string{
		"FreshA@1:0-1:4",
		"FreshB@3:1-3:5",
	})
	assertBatchUsageRows(t, storage, "/mixed/cleared_nil.php", []string{})
	assertBatchUsageRows(t, storage, "/mixed/cleared_empty.php", []string{})
	assertBatchUsageRows(t, storage, "/mixed/dup_path.php", []string{"LastEntry@6:0-6:3"})
	assertBatchUsageRows(t, storage, "/mixed/dup_symbols.php", []string{
		"DupFinal@1:0-1:5",
		"DupFinal@2:0-2:5",
	})
	assertBatchUsageRows(t, storage, "/mixed/cleared_by_nonusage.php", []string{})
	assertBatchUsageRows(t, storage, "/mixed/unrelated.php", []string{"Unrelated@1:0-1:3"})

	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != 12 {
		t.Errorf("total usage rows = %d, want 12", got)
	}
	unrelatedAfter := deltaUsageRowIDsByKey(t, storage, "/mixed/unrelated.php")
	if !slices.Equal(unrelatedBefore["Unrelated@1:0-1:3"], unrelatedAfter["Unrelated@1:0-1:3"]) {
		t.Errorf("unrelated rowid changed: before=%v after=%v",
			unrelatedBefore["Unrelated@1:0-1:3"], unrelatedAfter["Unrelated@1:0-1:3"])
	}
}

// TestReplaceFilesUsagesDeltaNormalizesDuplicateExistingRows models the bulk
// indexing state where idx_usages_position is absent and duplicate existing
// rows are possible. The call must leave exactly the deduped final multiset
// with no duplicates, and must retain one existing rowid where the final
// multiset matches an existing duplicate.
func TestReplaceFilesUsagesDeltaNormalizesDuplicateExistingRows(t *testing.T) {
	storage := newNavigationStorage(t)

	if _, err := storage.DB().Exec("DROP INDEX idx_usages_position"); err != nil {
		t.Fatalf("drop idx_usages_position: %v", err)
	}
	t.Cleanup(func() {
		_, _ = storage.DB().Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_usages_position ON usages(file_path, line, col, end_line, end_col, symbol_name)")
	})

	deltaInsertUsageRowRaw(t, storage, "/dup/existing.php", "Keep", 1, 0, 1, 2)
	deltaInsertUsageRowRaw(t, storage, "/dup/existing.php", "Keep", 1, 0, 1, 2)
	deltaInsertUsageRowRaw(t, storage, "/dup/existing.php", "Removed", 2, 0, 2, 4)
	deltaInsertUsageRowRaw(t, storage, "/dup/existing.php", "Removed", 2, 0, 2, 4)
	deltaInsertUsageRowRaw(t, storage, "/dup/existing.php", "OldUnique", 3, 0, 3, 5)
	deltaInsertUsageRowRaw(t, storage, "/dup/second.php", "SecondKeep", 1, 0, 1, 3)
	deltaInsertUsageRowRaw(t, storage, "/dup/second.php", "SecondKeep", 1, 0, 1, 3)
	deltaInsertUsageRowRaw(t, storage, "/dup/cleared.php", "Gone", 1, 0, 1, 3)
	deltaInsertUsageRowRaw(t, storage, "/dup/cleared.php", "Gone", 1, 0, 1, 3)
	// Anchor row with the highest pre-batch rowid. The table never becomes
	// empty, so a full delete+reinsert cannot accidentally reuse old rowids.
	deltaInsertUsageRowRaw(t, storage, "/dup/anchor.php", "Anchor", 1, 0, 1, 3)

	beforeExisting := deltaUsageRowIDsByKey(t, storage, "/dup/existing.php")
	beforeSecond := deltaUsageRowIDsByKey(t, storage, "/dup/second.php")
	if got := len(beforeExisting["Keep@1:0-1:2"]); got != 2 {
		t.Fatalf("seeded duplicate Keep row count = %d, want 2", got)
	}
	if got := len(beforeSecond["SecondKeep@1:0-1:3"]); got != 2 {
		t.Fatalf("seeded duplicate SecondKeep row count = %d, want 2", got)
	}

	err := storage.ReplaceFilesUsages([]FileUsages{
		{FilePath: "/dup/existing.php", Symbols: []analysis.Symbol{
			usageSymbol("Keep", 0, 0, 0, 2),
			usageSymbol("New", 3, 0, 3, 2),
			usageSymbol("New", 3, 0, 3, 2),
		}},
		{FilePath: "/dup/second.php", Symbols: []analysis.Symbol{
			usageSymbol("SecondKeep", 0, 0, 0, 3),
		}},
		{FilePath: "/dup/cleared.php", Symbols: nil},
	})
	if err != nil {
		t.Fatalf("ReplaceFilesUsages: %v", err)
	}

	assertBatchUsageRows(t, storage, "/dup/existing.php", []string{
		"Keep@1:0-1:2",
		"New@4:0-4:2",
	})
	assertBatchUsageRows(t, storage, "/dup/second.php", []string{"SecondKeep@1:0-1:3"})
	assertBatchUsageRows(t, storage, "/dup/cleared.php", []string{})
	assertBatchUsageRows(t, storage, "/dup/anchor.php", []string{"Anchor@1:0-1:3"})

	if got := batchCount(t, storage, `SELECT COUNT(*) FROM (
		SELECT 1 FROM usages
		GROUP BY file_path, line, col, end_line, end_col, symbol_name
		HAVING COUNT(*) > 1
	)`); got != 0 {
		t.Errorf("duplicate usage groups remaining after normalization = %d, want 0", got)
	}
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != 4 {
		t.Errorf("total usage rows after normalization = %d, want 4", got)
	}

	afterExisting := deltaUsageRowIDsByKey(t, storage, "/dup/existing.php")
	if kept := deltaIntersectIDs(beforeExisting["Keep@1:0-1:2"], afterExisting["Keep@1:0-1:2"]); len(kept) != 1 {
		t.Errorf("duplicate normalization must retain one unchanged Keep rowid: before=%v after=%v",
			beforeExisting["Keep@1:0-1:2"], afterExisting["Keep@1:0-1:2"])
	}
	afterSecond := deltaUsageRowIDsByKey(t, storage, "/dup/second.php")
	if kept := deltaIntersectIDs(beforeSecond["SecondKeep@1:0-1:3"], afterSecond["SecondKeep@1:0-1:3"]); len(kept) != 1 {
		t.Errorf("duplicate normalization must retain one unchanged SecondKeep rowid: before=%v after=%v",
			beforeSecond["SecondKeep@1:0-1:3"], afterSecond["SecondKeep@1:0-1:3"])
	}

	if _, err := storage.DB().Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_usages_position ON usages(file_path, line, col, end_line, end_col, symbol_name)",
	); err != nil {
		t.Fatalf("recreate unique idx_usages_position after normalization: %v", err)
	}
}

// TestReplaceFilesUsagesDeltaRollbackPreservesPreBatchRows verifies atomic
// rollback when a rejecting insert trigger fires after mixed deletes and
// inserts have already been attempted in the transaction.
func TestReplaceFilesUsagesDeltaRollbackPreservesPreBatchRows(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/rollback/unchanged.php", usageSymbol("Stable", 0, 0, 0, 4))
	seedFileUsages(t, storage, "/rollback/changed.php", usageSymbol("ChangedOld", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/rollback/cleared.php", usageSymbol("ClearedOld", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/rollback/grown.php", usageSymbol("GrownOld", 0, 0, 0, 5))
	seedFileUsages(t, storage, "/rollback/reject.php", usageSymbol("RejectOld", 0, 0, 0, 5))

	tracked := []string{
		"/rollback/unchanged.php",
		"/rollback/changed.php",
		"/rollback/cleared.php",
		"/rollback/grown.php",
		"/rollback/newfile.php",
		"/rollback/reject.php",
	}
	before := make(map[string][]deltaUsageRowRecord, len(tracked))
	for _, path := range tracked {
		before[path] = deltaUsageRowsWithRowID(t, storage, path)
	}
	beforeCount := batchCount(t, storage, "SELECT COUNT(*) FROM usages")

	const trigger = `
CREATE TRIGGER delta_reject_usage_insert
BEFORE INSERT ON usages
WHEN NEW.file_path = '/rollback/reject.php' AND NEW.symbol_name = 'RejectMe'
BEGIN
	SELECT RAISE(ABORT, 'delta mixed rollback rejection');
END`
	if _, err := storage.DB().Exec(trigger); err != nil {
		t.Fatalf("create rejection trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = storage.DB().Exec("DROP TRIGGER IF EXISTS delta_reject_usage_insert")
	})

	batch := []FileUsages{
		{FilePath: "/rollback/unchanged.php", Symbols: []analysis.Symbol{
			usageSymbol("Stable", 0, 0, 0, 4),
		}},
		{FilePath: "/rollback/changed.php", Symbols: []analysis.Symbol{
			usageSymbol("ChangedNew", 1, 0, 1, 5),
			usageSymbol("ChangedExtra", 2, 0, 2, 5),
		}},
		{FilePath: "/rollback/cleared.php", Symbols: nil},
		{FilePath: "/rollback/grown.php", Symbols: []analysis.Symbol{
			usageSymbol("GrownOld", 0, 0, 0, 5),
			usageSymbol("GrownNew", 1, 0, 1, 5),
		}},
		{FilePath: "/rollback/newfile.php", Symbols: []analysis.Symbol{
			usageSymbol("NewFileSym", 0, 0, 0, 5),
		}},
		{FilePath: "/rollback/reject.php", Symbols: []analysis.Symbol{
			usageSymbol("RejectOk", 1, 0, 1, 5),
			usageSymbol("RejectMe", 2, 0, 2, 5),
		}},
	}

	if err := storage.ReplaceFilesUsages(batch); err == nil {
		t.Fatal("ReplaceFilesUsages: expected rejection trigger error, got nil")
	}

	// All pre-batch rows, including rowids, must be exactly restored.
	for _, path := range tracked {
		after := deltaUsageRowsWithRowID(t, storage, path)
		if !slices.Equal(before[path], after) {
			t.Errorf("rows of %s changed after rolled-back batch: before=%+v after=%+v", path, before[path], after)
		}
	}
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != beforeCount {
		t.Errorf("usage row count after rolled-back batch = %d, want %d", got, beforeCount)
	}

	// Positive control: without the rejecting trigger the same mixed batch
	// succeeds and produces the expected final rows.
	if _, err := storage.DB().Exec("DROP TRIGGER delta_reject_usage_insert"); err != nil {
		t.Fatalf("drop rejection trigger: %v", err)
	}
	if err := storage.ReplaceFilesUsages(batch); err != nil {
		t.Fatalf("ReplaceFilesUsages after dropping rejection trigger: %v", err)
	}
	assertBatchUsageRows(t, storage, "/rollback/unchanged.php", []string{"Stable@1:0-1:4"})
	assertBatchUsageRows(t, storage, "/rollback/changed.php", []string{
		"ChangedExtra@3:0-3:5",
		"ChangedNew@2:0-2:5",
	})
	assertBatchUsageRows(t, storage, "/rollback/cleared.php", []string{})
	assertBatchUsageRows(t, storage, "/rollback/grown.php", []string{
		"GrownNew@2:0-2:5",
		"GrownOld@1:0-1:5",
	})
	assertBatchUsageRows(t, storage, "/rollback/newfile.php", []string{"NewFileSym@1:0-1:5"})
	assertBatchUsageRows(t, storage, "/rollback/reject.php", []string{
		"RejectMe@3:0-3:5",
		"RejectOk@2:0-2:5",
	})
}

// TestReplaceFilesUsagesDeltaLargeBatchChunking crosses the SQLite 999-variable
// chunking boundary across the 999th file and covers unchanged, changed,
// cleared, grown, and brand new files in one delta batch.
func TestReplaceFilesUsagesDeltaLargeBatchChunking(t *testing.T) {
	storage := newNavigationStorage(t)

	const (
		totalFiles   = 1200
		unchangedEnd = 300
		changedEnd   = 600
		clearedEnd   = 800
		grownEnd     = 1000
	)
	bulkPath := func(i int) string {
		return fmt.Sprintf("/delta/bulk/file_%04d.php", i)
	}

	// Seed files 0..999, crossing the 999-file delete boundary and the
	// 999-variable insert chunk boundary on the initial write as well.
	first := make([]FileUsages, 0, grownEnd)
	for i := 0; i < grownEnd; i++ {
		first = append(first, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol(fmt.Sprintf("OldSym%d", i), i, 0, i, 3),
			},
		})
	}
	if err := storage.ReplaceFilesUsages(first); err != nil {
		t.Fatalf("ReplaceFilesUsages(initial large batch): %v", err)
	}
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != grownEnd {
		t.Fatalf("usage rows after initial large batch = %d, want %d", got, grownEnd)
	}

	second := make([]FileUsages, 0, totalFiles)
	for i := 0; i < unchangedEnd; i++ {
		second = append(second, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol(fmt.Sprintf("OldSym%d", i), i, 0, i, 3),
			},
		})
	}
	for i := unchangedEnd; i < changedEnd; i++ {
		second = append(second, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol(fmt.Sprintf("NewSym%d", i), i, 0, i, 5),
			},
		})
	}
	for i := changedEnd; i < clearedEnd; i++ {
		second = append(second, FileUsages{FilePath: bulkPath(i), Symbols: nil})
	}
	for i := clearedEnd; i < grownEnd; i++ {
		second = append(second, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol(fmt.Sprintf("OldSym%d", i), i, 0, i, 3), // unchanged
				usageSymbol(fmt.Sprintf("AddedSym%d", i), i+1, 1, i+1, 4),
			},
		})
	}
	for i := grownEnd; i < totalFiles; i++ {
		second = append(second, FileUsages{
			FilePath: bulkPath(i),
			Symbols: []analysis.Symbol{
				usageSymbol(fmt.Sprintf("FreshSym%d", i), 0, 0, 0, 6),
			},
		})
	}
	if err := storage.ReplaceFilesUsages(second); err != nil {
		t.Fatalf("ReplaceFilesUsages(second large batch): %v", err)
	}

	const (
		wantRows     = unchangedEnd + (changedEnd - unchangedEnd) + 0 + 2*(grownEnd-clearedEnd) + (totalFiles - grownEnd)
		wantDistinct = unchangedEnd + (changedEnd - unchangedEnd) + 0 + (grownEnd - clearedEnd) + (totalFiles - grownEnd)
	)
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != wantRows {
		t.Errorf("usage rows after large delta batch = %d, want %d", got, wantRows)
	}
	if got := batchCount(t, storage, "SELECT COUNT(DISTINCT file_path) FROM usages"); got != wantDistinct {
		t.Errorf("distinct files after large delta batch = %d, want %d", got, wantDistinct)
	}

	rangeCount := func(from, to int) int {
		query := fmt.Sprintf(
			"SELECT COUNT(*) FROM usages WHERE file_path >= '%s' AND file_path < '%s'",
			bulkPath(from), bulkPath(to),
		)
		return batchCount(t, storage, query)
	}
	if got := rangeCount(0, unchangedEnd); got != unchangedEnd {
		t.Errorf("unchanged range row count = %d, want %d", got, unchangedEnd)
	}
	if got := rangeCount(unchangedEnd, changedEnd); got != changedEnd-unchangedEnd {
		t.Errorf("changed range row count = %d, want %d", got, changedEnd-unchangedEnd)
	}
	if got := rangeCount(changedEnd, clearedEnd); got != 0 {
		t.Errorf("cleared range row count = %d, want 0", got)
	}
	if got := rangeCount(clearedEnd, grownEnd); got != 2*(grownEnd-clearedEnd) {
		t.Errorf("grown range row count = %d, want %d", got, 2*(grownEnd-clearedEnd))
	}
	if got := rangeCount(grownEnd, totalFiles); got != totalFiles-grownEnd {
		t.Errorf("new-file range row count = %d, want %d", got, totalFiles-grownEnd)
	}

	// Representative rows at category and chunk boundaries.
	assertBatchUsageRows(t, storage, bulkPath(0), []string{
		"OldSym0@1:0-1:3",
	})
	assertBatchUsageRows(t, storage, bulkPath(unchangedEnd-1), []string{
		fmt.Sprintf("OldSym%d@%d:0-%d:3", unchangedEnd-1, unchangedEnd, unchangedEnd),
	})
	assertBatchUsageRows(t, storage, bulkPath(unchangedEnd), []string{
		fmt.Sprintf("NewSym%d@%d:0-%d:5", unchangedEnd, unchangedEnd+1, unchangedEnd+1),
	})
	assertBatchUsageRows(t, storage, bulkPath(changedEnd-1), []string{
		fmt.Sprintf("NewSym%d@%d:0-%d:5", changedEnd-1, changedEnd, changedEnd),
	})
	assertBatchUsageRows(t, storage, bulkPath(changedEnd), []string{})
	assertBatchUsageRows(t, storage, bulkPath(clearedEnd-1), []string{})
	assertBatchUsageRows(t, storage, bulkPath(clearedEnd), []string{
		fmt.Sprintf("AddedSym%d@%d:1-%d:4", clearedEnd, clearedEnd+2, clearedEnd+2),
		fmt.Sprintf("OldSym%d@%d:0-%d:3", clearedEnd, clearedEnd+1, clearedEnd+1),
	})
	assertBatchUsageRows(t, storage, bulkPath(998), []string{
		"AddedSym998@1000:1-1000:4",
		"OldSym998@999:0-999:3",
	})
	assertBatchUsageRows(t, storage, bulkPath(999), []string{
		"AddedSym999@1001:1-1001:4",
		"OldSym999@1000:0-1000:3",
	})
	assertBatchUsageRows(t, storage, bulkPath(grownEnd), []string{
		fmt.Sprintf("FreshSym%d@1:0-1:6", grownEnd),
	})
	assertBatchUsageRows(t, storage, bulkPath(totalFiles-1), []string{
		fmt.Sprintf("FreshSym%d@1:0-1:6", totalFiles-1),
	})
}

// TestReplaceFilesUsagesDeltaEmptyInputNoOp verifies nil and empty batches are
// complete no-ops: no audit events, no row changes, and no rowid changes.
func TestReplaceFilesUsagesDeltaEmptyInputNoOp(t *testing.T) {
	storage := newNavigationStorage(t)

	seedFileUsages(t, storage, "/empty/keep_a.php", usageSymbol("KeepA", 0, 0, 0, 3))
	seedFileUsages(t, storage, "/empty/keep_b.php",
		usageSymbol("KeepB1", 0, 0, 0, 3),
		usageSymbol("KeepB2", 1, 0, 1, 3),
	)

	files := []string{"/empty/keep_a.php", "/empty/keep_b.php"}
	before := make(map[string][]deltaUsageRowRecord, len(files))
	for _, path := range files {
		before[path] = deltaUsageRowsWithRowID(t, storage, path)
	}
	beforeCount := batchCount(t, storage, "SELECT COUNT(*) FROM usages")

	deltaInstallUsageWriteAudit(t, storage)

	if err := storage.ReplaceFilesUsages(nil); err != nil {
		t.Fatalf("ReplaceFilesUsages(nil): %v", err)
	}
	if err := storage.ReplaceFilesUsages([]FileUsages{}); err != nil {
		t.Fatalf("ReplaceFilesUsages(empty slice): %v", err)
	}

	if events := deltaReadAuditEvents(t, storage); len(events) != 0 {
		t.Errorf("empty input batches triggered usage writes: %+v", events)
	}
	for _, path := range files {
		after := deltaUsageRowsWithRowID(t, storage, path)
		if !slices.Equal(before[path], after) {
			t.Errorf("rows or rowids of %s changed after empty input batches: before=%+v after=%+v",
				path, before[path], after)
		}
	}
	if got := batchCount(t, storage, "SELECT COUNT(*) FROM usages"); got != beforeCount {
		t.Errorf("usage row count after empty input batches = %d, want %d", got, beforeCount)
	}
	assertBatchUsageRows(t, storage, "/empty/keep_a.php", []string{"KeepA@1:0-1:3"})
	assertBatchUsageRows(t, storage, "/empty/keep_b.php", []string{
		"KeepB1@1:0-1:3",
		"KeepB2@2:0-2:3",
	})
}
