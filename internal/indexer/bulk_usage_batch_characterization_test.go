package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exp11 characterization: initial bulk Pass 2 may batch usage writes across
// files, but WaitForReady must still observe exactly the same durable usages
// rows as the current synchronous write path. Incremental ReindexFile after
// startup must keep replacing one file's rows directly and immediately.

const exp11DeclarationsPHP = `<?php
namespace App;
class Target {
    public function hit(): void {}
    public static function make(): void {}
    public $value;
}
class Other {
    public function ping(): void {}
}
`

const exp11QuietPHP = `<?php
namespace App;
class Quiet {
    public function idle(): void {}
}
`

// exp11WantUsage describes one stored usage row: the final symbol name and the
// source token (occurrence is 0-based within the file) whose range is stored.
type exp11WantUsage struct {
	name       string
	token      string
	occurrence int
}

// exp11CallerFixture returns a deterministic caller source and the exact usage
// rows it must produce. Variants cycle through the usage kinds Pass 2 writes:
// type hints, instance method calls, static calls, property access, object
// creation, and calls on another class.
func exp11CallerFixture(i int) (string, []exp11WantUsage) {
	switch i % 4 {
	case 0:
		source := fmt.Sprintf(`<?php
namespace App;
function run%d(Target $t): void {
    $t->hit();
}
`, i)
		want := []exp11WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		}
		return source, want
	case 1:
		source := fmt.Sprintf(`<?php
namespace App;
function run%d(Target $t): void {
    Target::make();
    $t->value;
}
`, i)
		want := []exp11WantUsage{
			{name: "App\\Target", token: "Target", occurrence: 0},
			{name: "App\\Target", token: "Target", occurrence: 1},
			{name: "App\\Target::make", token: "make"},
			{name: "App\\Target::$value", token: "value"},
		}
		return source, want
	case 2:
		source := fmt.Sprintf(`<?php
namespace App;
function run%d(Other $o): void {
    $x = new Target();
    $o->ping();
}
`, i)
		want := []exp11WantUsage{
			{name: "App\\Other", token: "Other"},
			{name: "App\\Target", token: "Target"},
			{name: "App\\Other::ping", token: "ping"},
		}
		return source, want
	default:
		source := fmt.Sprintf(`<?php
namespace App;
function run%d(Target $t, Other $o): void {
    $t->hit();
    Target::make();
    $t->value;
    $o->ping();
    $fresh = new Target();
}
`, i)
		want := []exp11WantUsage{
			{name: "App\\Target", token: "Target", occurrence: 0},
			{name: "App\\Other", token: "Other"},
			{name: "App\\Target::hit", token: "hit"},
			{name: "App\\Target::make", token: "make"},
			{name: "App\\Target::$value", token: "value"},
			{name: "App\\Other::ping", token: "ping"},
			{name: "App\\Target", token: "Target", occurrence: 1},
			{name: "App\\Target", token: "Target", occurrence: 2},
		}
		return source, want
	}
}

// exp11TokenRange converts a token occurrence into the 1-based line and
// 0-based/exclusive columns stored in the usages table.
func exp11TokenRange(t *testing.T, source, token string, occurrence int) (line, col, endLine, endCol int) {
	t.Helper()
	offset := -1
	from := 0
	for k := 0; k <= occurrence; k++ {
		rel := strings.Index(source[from:], token)
		if rel < 0 {
			t.Fatalf("token %q occurrence %d not found in source:\n%s", token, occurrence, source)
		}
		offset = from + rel
		from = offset + len(token)
	}
	lineStart := strings.LastIndex(source[:offset], "\n") + 1
	row := strings.Count(source[:offset], "\n") + 1
	column := offset - lineStart
	return row, column, row, column + len(token)
}

func exp11ExpectedRows(t *testing.T, source string, usages []exp11WantUsage) []string {
	t.Helper()
	rows := make([]string, 0, len(usages))
	for _, usage := range usages {
		line, col, endLine, endCol := exp11TokenRange(t, source, usage.token, usage.occurrence)
		rows = append(rows, fmt.Sprintf("%s@%d:%d-%d:%d", usage.name, line, col, endLine, endCol))
	}
	slices.Sort(rows)
	return rows
}

// exp11WriteProject writes the shared declarations, a file with no usages, and
// the requested number of caller files. It returns the exact expected usage
// table (paths with no rows map to nil) and the caller paths.
func exp11WriteProject(t *testing.T, dir string, callerCount int) (map[string][]string, []string) {
	t.Helper()
	want := map[string][]string{
		writePHPFile(t, dir, "Declarations.php", exp11DeclarationsPHP): nil,
		writePHPFile(t, dir, "quiet.php", exp11QuietPHP):               nil,
	}
	callers := make([]string, 0, callerCount)
	for i := 0; i < callerCount; i++ {
		source, usages := exp11CallerFixture(i)
		path := writePHPFile(t, dir, fmt.Sprintf("caller%02d.php", i), source)
		callers = append(callers, path)
		want[path] = exp11ExpectedRows(t, source, usages)
	}
	return want, callers
}

func exp11NewIndexer(t *testing.T, dir string) *Indexer {
	t.Helper()
	idx, err := NewIndexer(IndexerConfig{
		RootPath:       dir,
		WorkspaceRoots: []string{dir},
		DBPath:         filepath.Join(dir, "index.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	return idx
}

// exp11UsageTable reads every usage row directly from SQLite, grouped by file
// and sorted, so missing, stale, or extra rows are all visible in one compare.
func exp11UsageTable(t *testing.T, idx *Indexer) map[string][]string {
	t.Helper()
	rows, err := idx.storage.DB().Query(
		`SELECT file_path, symbol_name, line, col, end_line, end_col FROM usages`,
	)
	if err != nil {
		t.Fatalf("query usages: %v", err)
	}
	defer rows.Close()

	table := make(map[string][]string)
	for rows.Next() {
		var filePath, symbolName string
		var line, col, endLine, endCol int
		if err := rows.Scan(&filePath, &symbolName, &line, &col, &endLine, &endCol); err != nil {
			t.Fatalf("scan usage row: %v", err)
		}
		table[filePath] = append(table[filePath], fmt.Sprintf("%s@%d:%d-%d:%d", symbolName, line, col, endLine, endCol))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate usages: %v", err)
	}
	for filePath := range table {
		slices.Sort(table[filePath])
	}
	return table
}

func exp11AssertUsageTable(t *testing.T, idx *Indexer, want map[string][]string) {
	t.Helper()
	got := exp11UsageTable(t, idx)
	for filePath, wantRows := range want {
		if !slices.Equal(got[filePath], wantRows) {
			t.Errorf("usage rows of %s = %v, want %v", filePath, got[filePath], wantRows)
		}
	}
	for filePath, gotRows := range got {
		if _, ok := want[filePath]; !ok {
			t.Errorf("unexpected usage rows for %s: %v", filePath, gotRows)
		}
	}
}

// TestExp11InitialBulkPass2UsageRowsDurableAtReady indexes enough files to keep
// multiple Pass 2 workers busy and then compares the complete usages table
// immediately after WaitForReady: every file's rows must already be durable,
// including zero-usage files, with no missing or stale rows.
func TestExp11InitialBulkPass2UsageRowsDurableAtReady(t *testing.T) {
	dir := t.TempDir()
	want, _ := exp11WriteProject(t, dir, 32)

	idx := exp11NewIndexer(t, dir)
	t.Logf("indexer workers: %d", idx.workers)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	exp11AssertUsageTable(t, idx, want)
}

// TestExp11IncrementalReindexFileUpdatesOnlyTargetRows proves that after the
// initial bulk pass, ReindexFile is still direct: the target file's rows are
// replaced by the time it returns and every other file's rows are untouched.
func TestExp11IncrementalReindexFileUpdatesOnlyTargetRows(t *testing.T) {
	dir := t.TempDir()
	want, callers := exp11WriteProject(t, dir, 12)

	idx := exp11NewIndexer(t, dir)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()
	exp11AssertUsageTable(t, idx, want)

	before := exp11UsageTable(t, idx)
	target := callers[3]
	updatedSource := `<?php
namespace App;
function runUpdated(Target $t): void {
    $t->value;
}
`
	if err := os.WriteFile(target, []byte(updatedSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", target, err)
	}
	if err := idx.ReindexFile(target); err != nil {
		t.Fatalf("ReindexFile(%s): %v", target, err)
	}

	after := exp11UsageTable(t, idx)
	wantTarget := exp11ExpectedRows(t, updatedSource, []exp11WantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "App\\Target::$value", token: "value"},
	})
	if !slices.Equal(after[target], wantTarget) {
		t.Errorf("usage rows of reindexed %s = %v, want %v", target, after[target], wantTarget)
	}
	for filePath, beforeRows := range before {
		if filePath == target {
			continue
		}
		if !slices.Equal(after[filePath], beforeRows) {
			t.Errorf("ReindexFile(%s) changed %s: before %v, after %v", target, filePath, beforeRows, after[filePath])
		}
	}
	for filePath, afterRows := range after {
		if filePath == target {
			continue
		}
		if _, existed := before[filePath]; !existed {
			t.Errorf("ReindexFile(%s) created usage rows for %s: %v", target, filePath, afterRows)
		}
	}
}

// TestExp11IncrementalReindexRemovesStaleUsageRows starts from the initial
// index, changes one file, and reindexes it both from disk and from supplied
// content. Each step must leave only the fresh rows: no old symbol name may
// survive a replacement.
func TestExp11IncrementalReindexRemovesStaleUsageRows(t *testing.T) {
	dir := t.TempDir()
	declarations := writePHPFile(t, dir, "Declarations.php", exp11DeclarationsPHP)
	initialSource := `<?php
namespace App;
function initial(Target $t, Other $o): void {
    $t->hit();
    $o->ping();
}
`
	target := writePHPFile(t, dir, "mutable.php", initialSource)

	idx := exp11NewIndexer(t, dir)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()
	exp11AssertUsageTable(t, idx, map[string][]string{
		declarations: nil,
		target: exp11ExpectedRows(t, initialSource, []exp11WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Other", token: "Other"},
			{name: "App\\Target::hit", token: "hit"},
			{name: "App\\Other::ping", token: "ping"},
		}),
	})

	updatedSource := `<?php
namespace App;
function updated(Other $o): void {
    $o->ping();
}
`
	if err := os.WriteFile(target, []byte(updatedSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", target, err)
	}
	if err := idx.ReindexFile(target); err != nil {
		t.Fatalf("ReindexFile(%s): %v", target, err)
	}
	exp11AssertUsageTable(t, idx, map[string][]string{
		declarations: nil,
		target: exp11ExpectedRows(t, updatedSource, []exp11WantUsage{
			{name: "App\\Other", token: "Other"},
			{name: "App\\Other::ping", token: "ping"},
		}),
	})

	quietSource := `<?php
namespace App;
function quiet(): void {}
`
	if err := idx.ReindexFileContent(target, []byte(quietSource)); err != nil {
		t.Fatalf("ReindexFileContent(%s): %v", target, err)
	}
	exp11AssertUsageTable(t, idx, map[string][]string{
		declarations: nil,
		target:       nil,
	})
}
