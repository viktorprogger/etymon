package indexer

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// Cycle 13 characterization: the bulk Pass 2 commit pipeline may overlap
// preparation and serialized usage commits internally, but every observable
// contract must stay identical. These tests pass against the pre-Cycle-13
// implementation and pin:
//   - exact persisted usage/symbol rows after initial bulk Pass 2 spanning
//     multiple pass2BatchMaxFiles/pass2BatchMaxSymbols batches,
//   - safe-skip, zero-usage and spill/payload-eviction behavior with no Pass 2
//     writes for skipped files,
//   - Stop during active initial Pass 2 draining queued work, idempotent Stop,
//     closed storage and no unresolved file state or late writes,
//   - incremental ReindexFile/ReindexFileContent waiting for their own Pass 2
//     generation and preserving exact final rows under repeated/concurrent
//     calls,
//   - scheduler generation ownership, supersession, late-dependency retry and
//     closed-unresolved bookkeeping.

const c13DeclarationsPHP = `<?php
namespace App;
class Target {
    public $value;
    public function hit(): void {}
    public static function make(): void {}
    public function m0(): void {}
    public function m1(): void {}
    public function m2(): void {}
    public function m3(): void {}
    public function m4(): void {}
    public function m5(): void {}
}
class Other {
    public function ping(): void {}
}
`

const c13QuietPHP = `<?php
namespace App;
class Quiet {
    public function idle(): void {}
}
`

type c13WantUsage struct {
	name       string
	token      string
	occurrence int
}

func c13TokenRange(t *testing.T, source, token string, occurrence int) (line, col, endLine, endCol int) {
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

func c13ExpectedRows(t *testing.T, source string, wants []c13WantUsage) []string {
	t.Helper()
	rows := make([]string, 0, len(wants))
	for _, want := range wants {
		line, col, endLine, endCol := c13TokenRange(t, source, want.token, want.occurrence)
		rows = append(rows, fmt.Sprintf("%s@%d:%d-%d:%d", want.name, line, col, endLine, endCol))
	}
	slices.Sort(rows)
	return rows
}

func c13UsageTable(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query(`SELECT file_path, symbol_name, line, col, end_line, end_col FROM usages`)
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

func c13AssertUsageTable(t *testing.T, db *sql.DB, want map[string][]string) {
	t.Helper()
	got := c13UsageTable(t, db)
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

func c13SymbolTable(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query(`SELECT file_path, name, kind, parent_name FROM symbols`)
	if err != nil {
		t.Fatalf("query symbols: %v", err)
	}
	defer rows.Close()

	table := make(map[string][]string)
	for rows.Next() {
		var filePath, name, kind, parent string
		if err := rows.Scan(&filePath, &name, &kind, &parent); err != nil {
			t.Fatalf("scan symbol row: %v", err)
		}
		table[filePath] = append(table[filePath], fmt.Sprintf("%s|%s|%s", name, kind, parent))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate symbols: %v", err)
	}
	for filePath := range table {
		slices.Sort(table[filePath])
	}
	return table
}

func c13AssertSymbolTable(t *testing.T, db *sql.DB, want map[string][]string) {
	t.Helper()
	got := c13SymbolTable(t, db)
	for filePath, wantRows := range want {
		if !slices.Equal(got[filePath], wantRows) {
			t.Errorf("symbol rows of %s = %v, want %v", filePath, got[filePath], wantRows)
		}
	}
	for filePath, gotRows := range got {
		if _, ok := want[filePath]; !ok {
			t.Errorf("unexpected symbol rows for %s: %v", filePath, gotRows)
		}
	}
}

func c13SortedStrings(values ...string) []string {
	out := append([]string(nil), values...)
	slices.Sort(out)
	return out
}

func c13NewIndexer(t *testing.T, root, dbPath string) *Indexer {
	t.Helper()
	idx, err := NewIndexer(IndexerConfig{
		RootPath:       root,
		WorkspaceRoots: []string{root},
		DBPath:         dbPath,
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	return idx
}

// c13CallerFixture builds one caller file that exercises every usage shape
// written by Pass 2. Repeating the block many times makes a single file's
// symbol slice large enough to cross pass2BatchMaxSymbols while the caller
// count crosses pass2BatchMaxFiles.
func c13CallerFixture(i, blocks int) (string, []c13WantUsage) {
	var b strings.Builder
	fmt.Fprintf(&b, "<?php\nnamespace App;\nfunction run%03d(Target $t, Other $o): void {\n", i)
	wants := []c13WantUsage{
		{name: "App\\Target", token: "Target", occurrence: 0},
		{name: "App\\Other", token: "Other", occurrence: 0},
	}
	targetOccurrence := 1
	for block := 0; block < blocks; block++ {
		b.WriteString("    $t->hit();\n")
		wants = append(wants, c13WantUsage{name: "App\\Target::hit", token: "hit", occurrence: block})

		b.WriteString("    Target::make();\n")
		wants = append(wants,
			c13WantUsage{name: "App\\Target", token: "Target", occurrence: targetOccurrence},
			c13WantUsage{name: "App\\Target::make", token: "make", occurrence: block},
		)
		targetOccurrence++

		b.WriteString("    $t->value;\n")
		wants = append(wants, c13WantUsage{name: "App\\Target::$value", token: "value", occurrence: block})

		b.WriteString("    $o->ping();\n")
		wants = append(wants, c13WantUsage{name: "App\\Other::ping", token: "ping", occurrence: block})

		b.WriteString("    $fresh = new Target();\n")
		wants = append(wants,
			c13WantUsage{name: "App\\Target", token: "Target", occurrence: targetOccurrence},
		)
		targetOccurrence++
	}
	b.WriteString("}\n")
	return b.String(), wants
}

// TestCycle13InitialBulkPass2ExactRowsAcrossManyBatches indexes enough callers
// and usages that one worker must span both the file-count and symbol-count
// Pass 2 batch bounds. WaitForReady must only return after every row is durable
// and the complete usage and declaration tables must be exact.
func TestCycle13InitialBulkPass2ExactRowsAcrossManyBatches(t *testing.T) {
	dir := t.TempDir()

	declarationsPath := writePHPFile(t, dir, "Declarations.php", c13DeclarationsPHP)
	quietPath := writePHPFile(t, dir, "quiet.php", c13QuietPHP)
	wantUsage := map[string][]string{
		declarationsPath: nil,
		quietPath:        nil,
	}
	wantSymbols := map[string][]string{
		declarationsPath: c13SortedStrings(
			"App\\Target|class|",
			"App\\Target::$value|property|App\\Target",
			"App\\Target::hit|method|App\\Target",
			"App\\Target::make|method|App\\Target",
			"App\\Target::m0|method|App\\Target",
			"App\\Target::m1|method|App\\Target",
			"App\\Target::m2|method|App\\Target",
			"App\\Target::m3|method|App\\Target",
			"App\\Target::m4|method|App\\Target",
			"App\\Target::m5|method|App\\Target",
			"App\\Other|class|",
			"App\\Other::ping|method|App\\Other",
		),
		quietPath: c13SortedStrings(
			"App\\Quiet|class|",
			"App\\Quiet::idle|method|App\\Quiet",
		),
	}

	const callerCount = 84
	const usageBlocks = 18
	for i := 0; i < callerCount; i++ {
		source, wants := c13CallerFixture(i, usageBlocks)
		path := writePHPFile(t, dir, fmt.Sprintf("caller%03d.php", i), source)
		wantUsage[path] = c13ExpectedRows(t, source, wants)
		wantSymbols[path] = c13SortedStrings(fmt.Sprintf("App\\run%03d|function|", i))
	}

	idx := c13NewIndexer(t, dir, filepath.Join(t.TempDir(), "cycle13_bulk.db"))
	// One worker deterministically lets a single claimed batch reach both
	// pass2BatchMaxFiles (64 files) and pass2BatchMaxSymbols (4096 symbols).
	idx.workers = 1
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	c13AssertUsageTable(t, idx.storage.DB(), wantUsage)
	c13AssertSymbolTable(t, idx.storage.DB(), wantSymbols)
}

// c13NewDeleteAuditedIndexer installs a test-local AFTER DELETE audit trigger
// on usages. Pass 1 ReindexFiles only inserts, while every Pass 2 replacement
// (delta ReplaceFilesUsages or ReplaceFileUsages) deletes at least the changed
// row of an unsafe fixture, making Pass 2 writes observable.
func c13NewDeleteAuditedIndexer(t *testing.T, root, dbPath string, maxPayloads int, reader func(string) ([]byte, error)) *Indexer {
	t.Helper()
	idx := c13NewIndexer(t, root, dbPath)
	idx.pass1Cache.maxPayloads = maxPayloads
	if reader != nil {
		idx.fileContentReader = reader
	}
	if _, err := idx.storage.DB().Exec(`CREATE TABLE IF NOT EXISTS c13_usage_delete_audit (file_path TEXT NOT NULL)`); err != nil {
		t.Fatalf("create delete audit table: %v", err)
	}
	if _, err := idx.storage.DB().Exec(`CREATE TRIGGER IF NOT EXISTS c13_usage_delete_audit_trg AFTER DELETE ON usages BEGIN INSERT INTO c13_usage_delete_audit(file_path) VALUES (old.file_path); END`); err != nil {
		t.Fatalf("create delete audit trigger: %v", err)
	}
	return idx
}

func c13DeleteAuditCounts(t *testing.T, idx *Indexer) map[string]int {
	t.Helper()
	rows, err := idx.storage.DB().Query(`SELECT file_path, COUNT(*) FROM c13_usage_delete_audit GROUP BY file_path`)
	if err != nil {
		t.Fatalf("query delete audit counts: %v", err)
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var filePath string
		var count int
		if err := rows.Scan(&filePath, &count); err != nil {
			t.Fatalf("scan delete audit count: %v", err)
		}
		out[filePath] = count
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate delete audit counts: %v", err)
	}
	return out
}

type c13ReadCounter struct {
	mu     sync.Mutex
	counts map[string]int
	onRead func(filePath string, count int)
}

func (c *c13ReadCounter) read(filePath string) ([]byte, error) {
	c.mu.Lock()
	if c.counts == nil {
		c.counts = make(map[string]int)
	}
	c.counts[filePath]++
	count := c.counts[filePath]
	hook := c.onRead
	c.mu.Unlock()
	if hook != nil {
		hook(filePath, count)
	}
	return os.ReadFile(filePath)
}

func (c *c13ReadCounter) count(filePath string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[filePath]
}

func c13ListSpillFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read temp dir %s: %v", dir, err)
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "php-etymon-pass1-") {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	slices.Sort(out)
	return out
}

// TestCycle13InitialBulkSafeSkipZeroUsageAndSpillStayExact exercises the
// initial bulk fast paths with every Pass 1 payload evicted:
//   - a safe file keeps its Pass 1 usage rows and must not run a Pass 2 write,
//   - a zero-usage file must not run a Pass 2 write,
//   - an eligible unsafe file reuses the spilled Pass 1 payload (one source
//     read total), deletes its stale/unknown Pass 1 row, and leaves no spill
//     temp file behind at WaitForReady.
func TestCycle13InitialBulkSafeSkipZeroUsageAndSpillStayExact(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	spillDir := t.TempDir()
	t.Setenv("TMPDIR", spillDir)
	t.Setenv("TMP", spillDir)
	t.Setenv("TEMP", spillDir)

	declarationsPath := writePHPFile(t, project, "Declarations.php", c13DeclarationsPHP)
	safeSource := `<?php
namespace App;
class SafeFile {
    public Target $prop;
    public function run(Target $param): Target {
        return $param;
    }
}
`
	safePath := writePHPFile(t, project, "safe.php", safeSource)
	zeroSource := `<?php
namespace App;
class ZeroUsage {
    public function idle(): void {}
}
`
	zeroPath := writePHPFile(t, project, "zero.php", zeroSource)
	spillSource := `<?php
namespace App;
function spillCaller(Target $t): void {
    $t->hit();
    c13SpillUndefined();
}
`
	spillPath := writePHPFile(t, project, "spill_caller.php", spillSource)

	reads := &c13ReadCounter{}
	idx := c13NewDeleteAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0, reads.read)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	want := map[string][]string{
		declarationsPath: nil,
		safePath: c13ExpectedRows(t, safeSource, []c13WantUsage{
			{name: "App\\Target", token: "Target", occurrence: 0},
			{name: "App\\Target", token: "Target", occurrence: 1},
			{name: "App\\Target", token: "Target", occurrence: 2},
		}),
		zeroPath: nil,
		spillPath: c13ExpectedRows(t, spillSource, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		}),
	}
	c13AssertUsageTable(t, idx.storage.DB(), want)

	audit := c13DeleteAuditCounts(t, idx)
	if got := audit[safePath]; got != 0 {
		t.Errorf("Pass 2 delete audit for safe file = %d, want 0 (safe-skip must not write storage)", got)
	}
	if got := audit[zeroPath]; got != 0 {
		t.Errorf("Pass 2 delete audit for zero-usage file = %d, want 0 (safe-skip must not write storage)", got)
	}
	if got := audit[spillPath]; got == 0 {
		t.Errorf("Pass 2 delete audit for unsafe spilled file = 0, want >0 (Pass 2 must compute and replace rows)")
	}

	if got := reads.count(safePath); got != 1 {
		t.Errorf("source reads for safe file = %d, want 1 (Pass 1 only; Pass 2 must skip)", got)
	}
	if got := reads.count(zeroPath); got != 1 {
		t.Errorf("source reads for zero-usage file = %d, want 1 (Pass 1 only; Pass 2 must skip)", got)
	}
	if got := reads.count(spillPath); got != 1 {
		t.Errorf("source reads for spilled unsafe file = %d, want 1 (Pass 1 only; Pass 2 must reuse spilled payload)", got)
	}
	if files := c13ListSpillFiles(t, spillDir); len(files) != 0 {
		t.Errorf("spill temp files remain after WaitForReady: %v", files)
	}
}

// TestCycle13StopDuringInitialBulkPass2DrainsAndIsIdempotent blocks every Pass 2
// worker deterministically on its Pass 2 source read (spill creation is forced
// to fail by pointing the temporary-directory environment variables at a regular
// file), leaving further tasks queued.
// Stop must release via scheduler close, drain both blocked and queued work,
// persist exact rows, leave no unresolved file_state cleared, reject restarts
// and later reindexes, and remain idempotent on a second Stop.
func TestCycle13StopDuringInitialBulkPass2DrainsAndIsIdempotent(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	notADir := filepath.Join(base, "not-a-directory")
	if err := os.WriteFile(notADir, []byte("TMPDIR must not be a directory"), 0o600); err != nil {
		t.Fatalf("create non-directory TMPDIR target: %v", err)
	}
	t.Setenv("TMPDIR", notADir)
	t.Setenv("TMP", notADir)
	t.Setenv("TEMP", notADir)

	declarationsPath := writePHPFile(t, project, "Declarations.php", c13DeclarationsPHP)
	// More than pass2BatchMaxFiles tasks let both workers claim a non-empty
	// bulk batch and block, leaving the rest of their batches pending until
	// Stop closes the scheduler and releases them.
	const callerCount = 70
	type fixture struct {
		path string
		want []string
	}
	fixtures := make([]fixture, 0, callerCount)
	allPaths := []string{declarationsPath}
	wantUsage := map[string][]string{declarationsPath: nil}
	for i := 0; i < callerCount; i++ {
		source := fmt.Sprintf(`<?php
namespace App;
function stopRun%02d(Target $t): void {
    $t->hit();
    c13StopUndefined%02d();
}
`, i, i)
		path := writePHPFile(t, project, fmt.Sprintf("caller%02d.php", i), source)
		rows := c13ExpectedRows(t, source, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		fixtures = append(fixtures, fixture{path: path, want: rows})
		allPaths = append(allPaths, path)
		wantUsage[path] = rows
	}

	releasePass2 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releasePass2) }) }

	reads := &c13ReadCounter{}
	var pass2Started chan string
	pass2Started = make(chan string, 64)
	reads.onRead = func(filePath string, count int) {
		if count < 2 {
			return
		}
		select {
		case pass2Started <- filePath:
		default:
		}
		<-releasePass2
	}

	const pass2Workers = 2
	idx := c13NewIndexer(t, project, filepath.Join(base, "index.db"))
	t.Cleanup(func() {
		release()
		idx.Stop()
	})
	idx.workers = pass2Workers
	idx.pass1Cache.maxPayloads = 0
	idx.fileContentReader = reads.read

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	s := idx.scheduler
	if s == nil {
		t.Fatal("Start did not create a scheduler")
	}

	for n := 0; n < pass2Workers; n++ {
		select {
		case <-pass2Started:
		case <-time.After(10 * time.Second):
			release()
			t.Fatalf("Pass 2 worker %d never entered its source read; blocked on initialization instead", n)
		}
	}

	// Release the blocked workers exactly when scheduler.close() publishes its
	// closed state and broadcasts, mirroring the existing shutdown hook.
	go func() {
		s.mu.Lock()
		for !s.closed {
			s.cond.Wait()
		}
		s.mu.Unlock()
		release()
	}()

	stopDone := make(chan struct{})
	go func() {
		idx.Stop()
		close(stopDone)
	}()
	select {
	case <-stopDone:
	case <-time.After(30 * time.Second):
		release()
		t.Fatal("Stop did not drain Pass 2 work and finish within 30s")
	}

	// Repeated Stop must be a harmless no-op, Start must refuse, and stopped
	// incremental paths must reject writes.
	idx.Stop()
	if err := idx.Start(); err == nil {
		t.Error("Start after Stop = nil, want non-nil error")
	}
	if err := idx.ReindexFile(fixtures[0].path); err == nil {
		t.Error("ReindexFile after Stop = nil, want non-nil error")
	}
	if err := idx.ReindexFileContent(fixtures[0].path, []byte("<?php\nnamespace App;\nfunction lateWrite(): void {}\n")); err == nil {
		t.Error("ReindexFileContent after Stop = nil, want non-nil error")
	}

	reopened, err := store.NewStorage(filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatalf("reopen storage after Stop: %v", err)
	}
	defer reopened.Close()

	c13AssertUsageTable(t, reopened.DB(), wantUsage)

	// Every path completed (either resolved or safely skipped), so Stop must
	// not have treated any of them as unresolved and cleared file_state.
	rows, err := reopened.DB().Query(`SELECT file_path FROM file_state ORDER BY file_path`)
	if err != nil {
		t.Fatalf("query file_state after Stop: %v", err)
	}
	var gotStates []string
	for rows.Next() {
		var filePath string
		if err := rows.Scan(&filePath); err != nil {
			rows.Close()
			t.Fatalf("scan file_state: %v", err)
		}
		gotStates = append(gotStates, filePath)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("iterate file_state: %v", err)
	}
	rows.Close()
	slices.Sort(allPaths)
	if !slices.Equal(gotStates, allPaths) {
		t.Errorf("file_state paths after Stop = %v, want %v (unresolved state must not be cleared for drained files)", gotStates, allPaths)
	}
}

// TestCycle13IncrementalReindexFileWaitsForPass2AndStaysExact deterministically
// blocks the incremental generation's Pass 2 source read (payload eviction with
// spill disabled), proving ReindexFile does not return before its own Pass 2
// replacement finishes. Repeated ReindexFile calls must replace stale rows
// exactly.
func TestCycle13IncrementalReindexFileWaitsForPass2AndStaysExact(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	notADir := filepath.Join(base, "not-a-directory")
	if err := os.WriteFile(notADir, []byte("TMPDIR must not be a directory"), 0o600); err != nil {
		t.Fatalf("create non-directory TMPDIR target: %v", err)
	}
	t.Setenv("TMPDIR", notADir)
	t.Setenv("TMP", notADir)
	t.Setenv("TEMP", notADir)

	declarationsPath := writePHPFile(t, project, "Declarations.php", c13DeclarationsPHP)
	mutablePath := filepath.Join(project, "mutable.php")

	releasePass2 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releasePass2) }) }

	pass2Started := make(chan struct{})
	var pass2Once sync.Once
	reads := &c13ReadCounter{}
	reads.onRead = func(filePath string, count int) {
		if filePath != mutablePath || count < 2 {
			return
		}
		pass2Once.Do(func() { close(pass2Started) })
		<-releasePass2
	}

	idx := c13NewIndexer(t, project, filepath.Join(base, "index.db"))
	t.Cleanup(func() {
		release()
		idx.Stop()
	})
	idx.pass1Cache.maxPayloads = 0
	idx.fileContentReader = reads.read
	idx.workers = 1

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	initialSource := `<?php
namespace App;
function incremental(Target $t): void {
    $t->hit();
    c13IncrementalUndefined();
}
`
	if err := os.WriteFile(mutablePath, []byte(initialSource), 0o644); err != nil {
		t.Fatalf("write %s: %v", mutablePath, err)
	}

	reindexDone := make(chan error, 1)
	go func() { reindexDone <- idx.ReindexFile(mutablePath) }()

	select {
	case <-pass2Started:
	case <-time.After(10 * time.Second):
		release()
		t.Fatal("incremental ReindexFile never reached its Pass 2 source read")
	}
	select {
	case err := <-reindexDone:
		release()
		t.Fatalf("ReindexFile returned before its Pass 2 generation completed (err=%v)", err)
	default:
	}

	release()
	select {
	case err := <-reindexDone:
		if err != nil {
			t.Fatalf("ReindexFile(%s): %v", mutablePath, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ReindexFile did not return after its Pass 2 source read was released")
	}

	c13AssertUsageTable(t, idx.storage.DB(), map[string][]string{
		declarationsPath: nil,
		mutablePath: c13ExpectedRows(t, initialSource, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		}),
	})

	updatedSource := `<?php
namespace App;
function incremental(Target $t): void {
    $t->value;
    c13IncrementalUpdatedUndefined();
}
`
	if err := os.WriteFile(mutablePath, []byte(updatedSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", mutablePath, err)
	}
	if err := idx.ReindexFile(mutablePath); err != nil {
		t.Fatalf("ReindexFile(%s) after update: %v", mutablePath, err)
	}
	c13AssertUsageTable(t, idx.storage.DB(), map[string][]string{
		declarationsPath: nil,
		mutablePath: c13ExpectedRows(t, updatedSource, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::$value", token: "value"},
		}),
	})
}

// TestCycle13IncrementalReindexFileContentAndConcurrentGenerationsStayExact
// verifies ReindexFileContent persists exact rows on return, removes stale rows
// on repeated calls, and keeps generation ownership under concurrent calls: the
// final table must be exactly one complete candidate generation, never mixed or
// stale, and a final authoritative call must win deterministically.
func TestCycle13IncrementalReindexFileContentAndConcurrentGenerationsStayExact(t *testing.T) {
	dir := t.TempDir()
	declarationsPath := writePHPFile(t, dir, "Declarations.php", c13DeclarationsPHP)
	targetPath := filepath.Join(dir, "provided.php")

	idx := c13NewIndexer(t, dir, filepath.Join(t.TempDir(), "cycle13_incremental.db"))
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	content0 := `<?php
namespace App;
function providedOne(Target $t): void {
    $t->m0();
    c13ProvidedUndefined();
}
`
	if err := idx.ReindexFileContent(targetPath, []byte(content0)); err != nil {
		t.Fatalf("ReindexFileContent(initial): %v", err)
	}
	want0 := c13ExpectedRows(t, content0, []c13WantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "App\\Target::m0", token: "m0"},
	})
	c13AssertUsageTable(t, idx.storage.DB(), map[string][]string{
		declarationsPath: nil,
		targetPath:       want0,
	})

	content1 := `<?php
namespace App;
function providedTwo(Target $t): void {
    $t->m1();
}
`
	if err := idx.ReindexFileContent(targetPath, []byte(content1)); err != nil {
		t.Fatalf("ReindexFileContent(update): %v", err)
	}
	c13AssertUsageTable(t, idx.storage.DB(), map[string][]string{
		declarationsPath: nil,
		targetPath: c13ExpectedRows(t, content1, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::m1", token: "m1"},
		}),
	})

	// Seed a sentinel row set that no concurrent candidate can produce except
	// by being the winning generation.
	sentinel := `<?php
namespace App;
function concurrentSentinel(Target $t): void {
    $t->m0();
}
`
	if err := idx.ReindexFileContent(targetPath, []byte(sentinel)); err != nil {
		t.Fatalf("ReindexFileContent(sentinel): %v", err)
	}

	type candidate struct {
		source string
		rows   []string
	}
	const candidates = 6
	candidateList := make([]candidate, candidates)
	for i := 0; i < candidates; i++ {
		source := fmt.Sprintf(`<?php
namespace App;
function concurrentCall%02d(Target $t): void {
    $t->m%d();
    c13ConcurrentUndefined();
}
`, i, i)
		candidateList[i] = candidate{
			source: source,
			rows: c13ExpectedRows(t, source, []c13WantUsage{
				{name: "App\\Target", token: "Target"},
				{name: fmt.Sprintf("App\\Target::m%d", i), token: fmt.Sprintf("m%d", i)},
			}),
		}
	}

	start := make(chan struct{})
	errCh := make(chan error, candidates)
	var wg sync.WaitGroup
	for i := 0; i < candidates; i++ {
		wg.Add(1)
		go func(c candidate) {
			defer wg.Done()
			<-start
			errCh <- idx.ReindexFileContent(targetPath, []byte(c.source))
		}(candidateList[i])
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent ReindexFileContent failed: %v", err)
		}
	}

	gotRows := c13UsageTable(t, idx.storage.DB())[targetPath]
	matched := false
	for _, c := range candidateList {
		if slices.Equal(gotRows, c.rows) {
			matched = true
			break
		}
	}
	if !matched {
		t.Errorf("concurrent ReindexFileContent final rows = %v, want exactly one complete candidate generation", gotRows)
	}

	finalSource := `<?php
namespace App;
function providedFinal(Target $t): void {
    $t->value;
}
`
	if err := idx.ReindexFileContent(targetPath, []byte(finalSource)); err != nil {
		t.Fatalf("ReindexFileContent(final): %v", err)
	}
	c13AssertUsageTable(t, idx.storage.DB(), map[string][]string{
		declarationsPath: nil,
		targetPath: c13ExpectedRows(t, finalSource, []c13WantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::$value", token: "value"},
		}),
	})
}

// c13ReadyTasksFor returns queued tasks for one file without consuming them.
func c13ReadyTasksFor(s *passScheduler, file string) []*pass2Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*pass2Task
	for _, task := range s.ready {
		if task.file == file {
			out = append(out, task)
		}
	}
	return out
}

// c13DrainReady consumes every currently queued task.
func c13DrainReady(t *testing.T, s *passScheduler) []*pass2Task {
	t.Helper()
	s.mu.Lock()
	n := len(s.ready)
	s.mu.Unlock()
	out := make([]*pass2Task, 0, n)
	for i := 0; i < n; i++ {
		task, ok := s.nextTask()
		if !ok {
			t.Fatalf("nextTask returned no task while draining %d ready tasks (got %d)", n, i)
		}
		out = append(out, task)
	}
	return out
}

// TestCycle13SchedulerSupersededGenerationCommitNeverWrites verifies scheduler
// commit ownership: a superseded generation's commit callback is rejected
// without writing, while the current generation commits exactly once and
// completes normally.
func TestCycle13SchedulerSupersededGenerationCommitNeverWrites(t *testing.T) {
	s := newPassScheduler()

	firstDone := s.register("superseded.php", []string{"App\\Superseded"}, nil, nil, false)
	staleTask, ok := s.nextTask()
	if !ok || staleTask.generation != 1 {
		t.Fatalf("first nextTask = (%+v, %v), want generation 1", staleTask, ok)
	}

	secondDone := s.register("superseded.php", []string{"App\\Superseded"}, nil, nil, false)
	select {
	case <-firstDone:
	default:
		t.Fatal("superseded generation waiter was not released")
	}
	currentTask, ok := s.nextTask()
	if !ok || currentTask.generation != 2 {
		t.Fatalf("second nextTask = (%+v, %v), want generation 2", currentTask, ok)
	}

	staleWrites := 0
	committed, err := s.commitPass2(staleTask, func() error {
		staleWrites++
		return nil
	})
	if err != nil {
		t.Fatalf("commitPass2(stale) error: %v", err)
	}
	if committed || staleWrites != 0 {
		t.Fatalf("superseded commitPass2 = (committed=%v, writes=%d), want (false, 0)", committed, staleWrites)
	}

	currentWrites := 0
	committed, err = s.commitPass2(currentTask, func() error {
		currentWrites++
		return nil
	})
	if err != nil || !committed || currentWrites != 1 {
		t.Fatalf("current commitPass2 = (committed=%v, writes=%d, err=%v), want (true, 1, nil)", committed, currentWrites, err)
	}
	s.completePass2(currentTask.file, currentTask.generation)
	select {
	case <-secondDone:
	default:
		t.Fatal("current generation waiter did not close after completion")
	}

	s.close()
	if got := s.closedUnresolvedFiles(); len(got) != 0 {
		t.Fatalf("closedUnresolvedFiles after committed+completed generation = %v, want empty", got)
	}
}

// TestCycle13SchedulerLateDependencyRetryAndClosedUnresolved pins the
// scheduler-side late-dependency and close bookkeeping used by the commit
// pipeline:
//   - an in-flight task invalidated by a late unresolved dependency can never
//     commit rows and does not mark the generation resolved,
//   - aborting it queues exactly one retry only after the late dependency is
//     complete, and that retry commits exactly once,
//   - closing while a late-dependency-invalidated generation is unresolved
//     reports it (and other unresolved files) from closedUnresolvedFiles,
//     while fully completed files stay resolved.
func TestCycle13SchedulerLateDependencyRetryAndClosedUnresolved(t *testing.T) {
	t.Run("retry after late dependency commits once", func(t *testing.T) {
		s := newPassScheduler()

		doneB1 := s.register("B1.php", []string{"App\\B"}, nil, nil, false)
		b1Task, ok := s.nextTask()
		if !ok {
			t.Fatal("nextTask returned no task for B1.php")
		}
		s.completePass2(b1Task.file, b1Task.generation)
		select {
		case <-doneB1:
		default:
			t.Fatal("B1.php waiter did not close after completion")
		}

		doneA := s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
		firstA, ok := s.nextTask()
		if !ok || firstA.file != "A.php" || firstA.generation != 1 {
			t.Fatalf("nextTask for A.php = (%+v, %v), want A.php generation 1", firstA, ok)
		}

		// Late duplicate declaration of already-completed App\B adds unresolved
		// App\E to A.php's dependency closure while A.php's task is in flight.
		s.register("B2.php", []string{"App\\B"}, []string{"App\\E"}, nil, false)
		if s.claimPass2(firstA) {
			t.Fatal("late unresolved dependency did not revoke the in-flight A.php claim")
		}
		staleWrites := 0
		committed, err := s.commitPass2(firstA, func() error {
			staleWrites++
			return nil
		})
		if err != nil || committed || staleWrites != 0 {
			t.Fatalf("commitPass2(invalidated A task) = (committed=%v, writes=%d, err=%v), want (false, 0, nil)", committed, staleWrites, err)
		}

		// Aborting the invalidated attempt while App\E is unresolved must not
		// enqueue a retry yet.
		s.completePass2(firstA.file, firstA.generation)
		if early := c13ReadyTasksFor(s, "A.php"); len(early) != 0 {
			t.Fatalf("A.php retry queued before late dependency App\\E completed: %+v", early)
		}
		select {
		case <-doneA:
			t.Fatal("A.php waiter closed when the invalidated attempt aborted")
		default:
		}

		s.register("E.php", []string{"App\\E"}, nil, nil, false)
		readyA := c13ReadyTasksFor(s, "A.php")
		if len(readyA) != 1 || readyA[0].generation != 1 {
			t.Fatalf("ready A.php tasks after App\\E completed = %+v, want exactly one generation-1 retry", readyA)
		}

		tasks := c13DrainReady(t, s)
		var retry *pass2Task
		for _, task := range tasks {
			if task.file == "A.php" {
				retry = task
				continue
			}
			s.completePass2(task.file, task.generation)
		}
		if retry == nil || retry.generation != 1 {
			t.Fatalf("drained tasks did not contain the A.php generation-1 retry: %+v", tasks)
		}
		if !s.claimPass2(retry) {
			t.Fatal("retry A.php task was not claimable after App\\E completed")
		}
		retryWrites := 0
		committed, err = s.commitPass2(retry, func() error {
			retryWrites++
			return nil
		})
		if err != nil || !committed || retryWrites != 1 {
			t.Fatalf("commitPass2(retry) = (committed=%v, writes=%d, err=%v), want (true, 1, nil)", committed, retryWrites, err)
		}
		s.completePass2(retry.file, retry.generation)
		select {
		case <-doneA:
		default:
			t.Fatal("A.php waiter did not close after its valid retry completed")
		}

		s.close()
		if got := s.closedUnresolvedFiles(); len(got) != 0 {
			t.Fatalf("closedUnresolvedFiles after all generations completed = %v, want empty", got)
		}
	})

	t.Run("closed invalidated and pending files are unresolved", func(t *testing.T) {
		s := newPassScheduler()

		doneB1 := s.register("B1.php", []string{"App\\B"}, nil, nil, false)
		b1Task, _ := s.nextTask()
		s.completePass2(b1Task.file, b1Task.generation)
		select {
		case <-doneB1:
		default:
			t.Fatal("B1.php waiter did not close after completion")
		}

		doneA := s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
		firstA, ok := s.nextTask()
		if !ok || firstA.file != "A.php" {
			t.Fatalf("nextTask for A.php = (%+v, %v)", firstA, ok)
		}

		// A late duplicate declaration adds unresolved App\E to in-flight A.php.
		doneB2 := s.register("B2.php", []string{"App\\B"}, []string{"App\\E"}, nil, false)
		if s.claimPass2(firstA) {
			t.Fatal("late unresolved dependency did not revoke the in-flight A.php claim")
		}

		s.close()
		select {
		case <-doneA:
		default:
			t.Fatal("close did not release A.php waiter")
		}
		select {
		case <-doneB2:
		default:
			t.Fatal("close did not release B2.php waiter")
		}

		// Even after close, the late-dependency-invalidated generation cannot
		// commit stale rows and must remain unresolved.
		staleWrites := 0
		committed, err := s.commitPass2(firstA, func() error {
			staleWrites++
			return nil
		})
		if err != nil || committed || staleWrites != 0 {
			t.Fatalf("commitPass2(invalidated closed A task) = (committed=%v, writes=%d, err=%v), want (false, 0, nil)", committed, staleWrites, err)
		}

		got := s.closedUnresolvedFiles()
		want := []string{"A.php", "B2.php"}
		if !slices.Equal(got, want) {
			t.Fatalf("closedUnresolvedFiles = %v, want %v (completed B1.php must stay resolved)", got, want)
		}
	})
}
