package indexer

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// Cycle 8 characterization: Pass 1 payloads evicted from the bounded in-memory
// payload cache are spilled to one recognizable temporary file outside the
// repository so initial bulk Pass 2 can reuse the exact content, extracted
// symbols, PHPDoc symbols and namespace info without re-reading the source.
//
// Observable contract pinned here:
//   - eligible evicted unsafe files are read once through FileContentReader
//     (Pass 1 only); the delete audit proves Pass 2 still computed/diffed rows;
//   - safe-skip and zero-usage entries are not spilled and keep 1 read/0 deletes;
//   - forced-spill indexing produces byte-identical index tables to the
//     in-memory payload-cache path for rich PHP constructs;
//   - a changed file after Pass 1 reruns Pass 1 and never reuses stale spill;
//   - incremental ReindexFile/ReindexFileContent never reuse stale spill data;
//   - corrupt/truncated spill data and failed spill creation fall back to the
//     source-read path without failing indexing or producing partial rows;
//   - the temporary spill file uses prefix "php-etymon-pass1-", is removed
//     before WaitForReady returns and is removed idempotently by Stop, including
//     when a later spill is created after readiness.

const c8SpillFilePrefix = "php-etymon-pass1-"

const c8SpillDeclarationsPHP = `<?php
namespace App;
class Target {
    public function hit(): void {}
    public function oldHit(): void {}
    public function freshHit(): void {}
    public static function make(): void {}
    public $value;
}
class Row {
    public $value;
}
`

const c8SpillRichDeclarationsPHP = `<?php
namespace App;

interface HydratorInterface {
    /**
     * @template T of object
     * @param class-string<T> $class
     * @return T
     */
    public function create(string $class, array $data = []): object;
}
final class ValidatingHydrator implements HydratorInterface {
    public function create(string $class, array $data = []): object {}
}
class Target {
    public function hit(): void {}
    public static function make(): void {}
    public $value;
}
class Row {
    public $value;
}
trait TraitA {
    public function foo(): void {}
}
trait TraitB {
    public function foo(): void {}
}
class UsesTraits {
    use TraitA, TraitB {
        TraitB::foo insteadof TraitA;
        TraitA::foo as bar;
    }
}
class Result {
    public function getErrorMessages(): array {}
}
trait ValidatedInputTrait {
    public function getValidationResult(): Result {}
}
class Payload {
    use ValidatedInputTrait;
}
function globalSee(): void {}
function globalLink(): void {}
`

const c8SpillRichCallerPHP = `<?php
namespace App;

use App\Target as AliasTarget;
use App\Row as ImportedRow;
use function App\globalSee as aliasedSee;

/**
 * @see globalSee()
 * @link globalLink()
 * @param AliasTarget $target
 * @return ImportedRow
 */
function richCall(AliasTarget $target, ValidatingHydrator $hydrator, UsesTraits $traits, ImportedRow $row): void {
    $target->hit();
    AliasTarget::make();
    $row->value;
    $traits->foo();
    $traits->bar();
    $payload = $hydrator->create(Payload::class, []);
    $payload->getValidationResult()->getErrorMessages();
    aliasedSee();
}
`

const c8SpillRichPhpDocCallerPHP = `<?php
namespace App;

/**
 * @see globalSee()
 * @link globalLink()
 * @var Payload $payload
 */
function docSpill($payload): void {}
`

const c8SpillRichMalformedCallerPHP = `<?php
namespace App;
function brokenSpill(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
`

const c8SpillRichQuietPHP = `<?php
namespace App;
class Quiet {
    public function idle(): void {}
}
`

const c8SpillSafeTypesSource = `<?php
namespace App;
class SafeTypes {
    public Target $prop;
    public function run(Target $param): Target {
        return $param;
    }
}
`

const c8SpillQuietSource = `<?php
namespace App;
class QuietNoUsages {
    public function ping(): void {}
}
`

type c8SpillWantUsage struct {
	name       string
	token      string
	occurrence int
}

// c8SpillIsolateTempDir points the temporary-directory environment
// variables at a fresh test temp dir so spill files never leak into the real
// /tmp and can be audited per test. Callers must create any other temp dirs
// before calling this helper.
func c8SpillIsolateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	return dir
}

// c8SpillListTempFilesNoTest lists recognizable spill files without touching
// testing.T, so it is safe to call from worker goroutines through a reader hook.
func c8SpillListTempFilesNoTest(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasPrefix(entry.Name(), c8SpillFilePrefix) {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

func c8SpillListTempFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := c8SpillListTempFilesNoTest(dir)
	if err != nil {
		t.Fatalf("list spill temp dir %s: %v", dir, err)
	}
	return files
}

func c8SpillAssertNoTempFiles(t *testing.T, dir, context string) {
	t.Helper()
	if files := c8SpillListTempFiles(t, dir); len(files) != 0 {
		t.Errorf("%s: spill temp files remain in isolated temp dir: %v", context, files)
	}
}

func c8SpillAssertNoTempFilesUnder(t *testing.T, root string) {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), c8SpillFilePrefix) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(found) != 0 {
		t.Errorf("spill temp files must live outside the repository/temp project, found: %v", found)
	}
}

type c8SpillReadCounter struct {
	mu      sync.Mutex
	counts  map[string]int
	onRead  func(filePath string)
	readErr error
	hookErr error
}

func (c *c8SpillReadCounter) read(filePath string) ([]byte, error) {
	c.mu.Lock()
	if c.counts == nil {
		c.counts = make(map[string]int)
	}
	c.counts[filePath]++
	hook := c.onRead
	c.mu.Unlock()

	if hook != nil {
		hook(filePath)
	}
	content, err := os.ReadFile(filePath)
	if err != nil {
		c.mu.Lock()
		if c.readErr == nil {
			c.readErr = err
		}
		c.mu.Unlock()
		return nil, err
	}
	return content, nil
}

func (c *c8SpillReadCounter) count(filePath string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[filePath]
}

func (c *c8SpillReadCounter) recordHookErr(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	if c.hookErr == nil {
		c.hookErr = err
	}
	c.mu.Unlock()
}

func (c *c8SpillReadCounter) hookErrValue() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hookErr
}

func c8SpillNewAuditedIndexer(t *testing.T, projectDir, dbPath string, maxPayloads int) *Indexer {
	t.Helper()
	idx, err := NewIndexer(IndexerConfig{
		RootPath:       projectDir,
		WorkspaceRoots: []string{projectDir},
		DBPath:         dbPath,
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	idx.pass1Cache.maxPayloads = maxPayloads
	if _, err := idx.storage.DB().Exec(`CREATE TABLE IF NOT EXISTS c8_spill_usage_delete_audit (file_path TEXT NOT NULL)`); err != nil {
		t.Fatalf("create delete audit table: %v", err)
	}
	if _, err := idx.storage.DB().Exec(`CREATE TRIGGER IF NOT EXISTS c8_spill_usage_delete_audit_trg AFTER DELETE ON usages BEGIN INSERT INTO c8_spill_usage_delete_audit(file_path) VALUES (old.file_path); END`); err != nil {
		t.Fatalf("create delete audit trigger: %v", err)
	}
	return idx
}

func c8SpillDeleteAuditCount(t *testing.T, idx *Indexer, filePath string) int {
	t.Helper()
	var count int
	if err := idx.storage.DB().QueryRow(
		`SELECT COUNT(*) FROM c8_spill_usage_delete_audit WHERE file_path = ?`, filePath,
	).Scan(&count); err != nil {
		t.Fatalf("query delete audit count for %s: %v", filePath, err)
	}
	return count
}

func c8SpillTokenRange(t *testing.T, source, token string, occurrence int) (line, col, endLine, endCol int) {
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

func c8SpillExpectedRows(t *testing.T, source string, wants []c8SpillWantUsage) []string {
	t.Helper()
	rows := make([]string, 0, len(wants))
	for _, want := range wants {
		line, col, endLine, endCol := c8SpillTokenRange(t, source, want.token, want.occurrence)
		rows = append(rows, fmt.Sprintf("%s@%d:%d-%d:%d", want.name, line, col, endLine, endCol))
	}
	slices.Sort(rows)
	return rows
}

func c8SpillUsageTable(t *testing.T, idx *Indexer) map[string][]string {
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

func c8SpillUsageNameSet(t *testing.T, idx *Indexer) map[string]bool {
	t.Helper()
	rows, err := idx.storage.DB().Query(`SELECT DISTINCT symbol_name FROM usages`)
	if err != nil {
		t.Fatalf("query distinct usage names: %v", err)
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan usage name: %v", err)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate usage names: %v", err)
	}
	return out
}

func c8SpillFormatCell(v any, project string) string {
	var s string
	switch x := v.(type) {
	case nil:
		s = "<nil>"
	case []byte:
		s = string(x)
	case string:
		s = x
	case int64:
		s = strconv.FormatInt(x, 10)
	default:
		s = fmt.Sprint(x)
	}
	if project != "" && strings.HasPrefix(s, project) {
		s = "$SRC" + strings.TrimPrefix(s, project)
	}
	return s
}

func c8SpillQueryRows(t *testing.T, idx *Indexer, project, query string) []string {
	t.Helper()
	rows, err := idx.storage.DB().Query(query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns for %q: %v", query, err)
	}
	out := make([]string, 0)
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		parts := make([]string, len(cols))
		for i, value := range values {
			parts[i] = c8SpillFormatCell(value, project)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %q: %v", query, err)
	}
	slices.Sort(out)
	return out
}

type c8SpillSnapshot struct {
	usages          []string
	symbols         []string
	inheritance     []string
	implementations []string
	fileDeps        []string
	traitUses       []string
	traitAliases    []string
	fileStates      []string
}

func c8SpillTakeSnapshot(t *testing.T, idx *Indexer, project string) c8SpillSnapshot {
	t.Helper()
	return c8SpillSnapshot{
		usages:          c8SpillQueryRows(t, idx, project, `SELECT file_path, symbol_name, line, col, end_line, end_col FROM usages`),
		symbols:         c8SpillQueryRows(t, idx, project, `SELECT file_path, name, kind, line, col, end_line, end_col, parent_name, return_type, declared_type, template_params, template_args, param_types FROM symbols`),
		inheritance:     c8SpillQueryRows(t, idx, project, `SELECT child_name, parent_name FROM inheritance`),
		implementations: c8SpillQueryRows(t, idx, project, `SELECT class_name, interface_name FROM implementations`),
		fileDeps:        c8SpillQueryRows(t, idx, project, `SELECT file_path, dep_fqcn FROM file_deps`),
		traitUses:       c8SpillQueryRows(t, idx, project, `SELECT class_name, trait_name FROM trait_uses`),
		traitAliases:    c8SpillQueryRows(t, idx, project, `SELECT class_name, trait_name, method_name, alias_name, visibility, excluded FROM trait_aliases`),
		fileStates:      c8SpillQueryRows(t, idx, project, `SELECT file_path, mtime_ns, size, origin, origin_root FROM file_state`),
	}
}

func c8SpillAssertSnapshotEqual(t *testing.T, field string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s differ between forced-spill and in-memory payload cache:\nforced-spill:\n  %s\nin-memory:\n  %s",
			field, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// TestCycle8SpillReusesEvictedPass1Payload is the primary reuse characterization:
// an evicted eligible unsafe file is read once (Pass 1 only), Pass 2 still runs
// and deletes the unknown-call row, final usage rows are exact, and the initial
// spill temp file is gone by WaitForReady.
func TestCycle8SpillReusesEvictedPass1Payload(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
	callerSource := `<?php
namespace App;
function callSpill(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
	callerPath := writePHPFile(t, project, "caller.php", callerSource)

	spillDir := c8SpillIsolateTempDir(t)
	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	reads := &c8SpillReadCounter{}
	idx.fileContentReader = reads.read

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	wantRows := c8SpillExpectedRows(t, callerSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "App\\Target::hit", token: "hit"},
	})
	gotRows := c8SpillUsageTable(t, idx)[callerPath]
	if len(gotRows) == 0 {
		t.Fatalf("precondition: final usage rows for %s are empty", callerPath)
	}
	if !slices.Equal(gotRows, wantRows) {
		t.Errorf("final usage rows for evicted eligible file = %v, want %v", gotRows, wantRows)
	}
	if audit := c8SpillDeleteAuditCount(t, idx, callerPath); audit == 0 {
		t.Errorf("Pass 2 delete audit for %s = 0, want >0 (Pass 2 must still compute/diff rows)", callerPath)
	}
	if got := reads.count(callerPath); got != 1 {
		t.Errorf("file reads for evicted eligible file = %d, want 1 (Pass 1 only; a second read means Pass 2 re-read the source instead of reusing the spilled Pass 1 payload)", got)
	}
	c8SpillAssertNoTempFiles(t, spillDir, "after WaitForReady")
	c8SpillAssertNoTempFilesUnder(t, project)
}

// TestCycle8SpillDoesNotSpillSafeOrZeroUsageEntries keeps the negative contract:
// safe-skip entries (even with usages) and zero-usage entries are not dumped to
// the spill file, keep exact rows, one read and zero Pass 2 deletes.
func TestCycle8SpillDoesNotSpillSafeOrZeroUsageEntries(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
	safeSource := c8SpillSafeTypesSource
	safePath := writePHPFile(t, project, "a_safe.php", safeSource)
	quietPath := writePHPFile(t, project, "b_quiet.php", c8SpillQuietSource)
	probeSource := `<?php
namespace App;
class SafeProbe {
    public Target $prop;
}
`
	probePath := writePHPFile(t, project, "z_probe.php", probeSource)

	spillDir := c8SpillIsolateTempDir(t)
	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	// One Pass 1 worker makes the observation deterministic: before z_probe is
	// read, a_safe and b_quiet have already completed Pass 1.
	idx.workers = 1

	var mu sync.Mutex
	var observations [][]string
	reads := &c8SpillReadCounter{}
	reads.onRead = func(filePath string) {
		if filePath != probePath {
			return
		}
		files, err := c8SpillListTempFilesNoTest(spillDir)
		reads.recordHookErr(err)
		mu.Lock()
		observations = append(observations, files)
		mu.Unlock()
	}
	idx.fileContentReader = reads.read

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()
	if err := reads.hookErrValue(); err != nil {
		t.Fatalf("spill temp dir observation failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(observations) == 0 {
		t.Fatalf("precondition: probe file %s was not read", probePath)
	}
	for _, observed := range observations {
		if len(observed) != 0 {
			t.Errorf("safe/zero-usage Pass 1 entries created spill files %v; only needsPass2 && hasUsages entries may be spilled", observed)
		}
	}

	table := c8SpillUsageTable(t, idx)
	safeWant := c8SpillExpectedRows(t, safeSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target", occurrence: 0},
		{name: "App\\Target", token: "Target", occurrence: 1},
		{name: "App\\Target", token: "Target", occurrence: 2},
	})
	if !slices.Equal(table[safePath], safeWant) {
		t.Errorf("safe file usage rows = %v, want %v", table[safePath], safeWant)
	}
	probeWant := c8SpillExpectedRows(t, probeSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target"},
	})
	if !slices.Equal(table[probePath], probeWant) {
		t.Errorf("probe file usage rows = %v, want %v", table[probePath], probeWant)
	}
	if len(table[quietPath]) != 0 {
		t.Errorf("quiet file usage rows = %v, want none", table[quietPath])
	}
	for _, path := range []string{safePath, quietPath, probePath} {
		if got := reads.count(path); got != 1 {
			t.Errorf("reads for %s = %d, want 1 (safe/zero-usage entries skip Pass 2 and must not be spilled/re-read)", path, got)
		}
		if audit := c8SpillDeleteAuditCount(t, idx, path); audit != 0 {
			t.Errorf("Pass 2 delete audit for %s = %d, want 0", path, audit)
		}
	}
	c8SpillAssertNoTempFiles(t, spillDir, "after safe/zero-usage initial pass")
}

// TestCycle8SpillParityWithInMemoryPayloadCache compares every relevant index
// table produced with forced spill (maxPayloads=0) against the in-memory payload
// cache path for rich constructs, then verifies the forced-spill run read each
// source file exactly once.
func TestCycle8SpillParityWithInMemoryPayloadCache(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	writePHPFile(t, project, "Declarations.php", c8SpillRichDeclarationsPHP)
	writePHPFile(t, project, "rich_caller.php", c8SpillRichCallerPHP)
	writePHPFile(t, project, "phpdoc_caller.php", c8SpillRichPhpDocCallerPHP)
	writePHPFile(t, project, "malformed_caller.php", c8SpillRichMalformedCallerPHP)
	writePHPFile(t, project, "quiet.php", c8SpillRichQuietPHP)

	spillDir := c8SpillIsolateTempDir(t)

	run := func(label, dbPath string, maxPayloads int) (c8SpillSnapshot, *c8SpillReadCounter, *Indexer) {
		t.Helper()
		idx := c8SpillNewAuditedIndexer(t, project, dbPath, maxPayloads)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		if err := idx.Start(); err != nil {
			t.Fatalf("%s Start: %v", label, err)
		}
		idx.WaitForReady()
		snapshot := c8SpillTakeSnapshot(t, idx, project)
		return snapshot, reads, idx
	}

	forced, forcedReads, forcedIdx := run("forced-spill", filepath.Join(base, "forced.db"), 0)

	projectFiles, err := filepath.Glob(filepath.Join(project, "*.php"))
	if err != nil {
		t.Fatalf("glob project files: %v", err)
	}
	if len(projectFiles) != 5 {
		t.Fatalf("project file count = %d, want 5", len(projectFiles))
	}
	for _, path := range projectFiles {
		if got := forcedReads.count(path); got != 1 {
			t.Errorf("forced-spill reads for %s = %d, want 1 (Pass 1 only; spilled eligible payloads must be reused by Pass 2)", path, got)
		}
	}

	// Sanity-check that the rich fixtures actually exercised the constructs
	// whose payload data must survive serialization.
	names := c8SpillUsageNameSet(t, forcedIdx)
	for _, want := range []string{
		"App\\Target::hit",
		"App\\Target::make",
		"App\\Row::$value",
		"App\\TraitB::foo",
		"App\\TraitA::foo",
		"App\\Payload",
		"App\\ValidatedInputTrait::getValidationResult",
		"App\\Result::getErrorMessages",
		"App\\globalSee",
	} {
		if !names[want] {
			t.Errorf("rich fixture did not produce expected resolved usage %q; available usages = %v", want, names)
		}
	}
	if len(forced.usages) == 0 || len(forced.symbols) == 0 {
		t.Fatalf("rich parity fixture produced empty usages/symbols: usages=%d symbols=%d", len(forced.usages), len(forced.symbols))
	}

	forcedIdx.Stop()
	c8SpillAssertNoTempFiles(t, spillDir, "after forced-spill Stop")

	inMemory, inMemoryReads, inMemoryIdx := run("in-memory", filepath.Join(base, "inmemory.db"), pass1PayloadCacheLimit)
	defer inMemoryIdx.Stop()

	for _, path := range projectFiles {
		if got := inMemoryReads.count(path); got != 1 {
			t.Errorf("in-memory reads for %s = %d, want 1 (Pass 1 only; in-memory payload cache must be reused)", path, got)
		}
	}

	c8SpillAssertSnapshotEqual(t, "usages", forced.usages, inMemory.usages)
	c8SpillAssertSnapshotEqual(t, "symbols", forced.symbols, inMemory.symbols)
	c8SpillAssertSnapshotEqual(t, "inheritance", forced.inheritance, inMemory.inheritance)
	c8SpillAssertSnapshotEqual(t, "implementations", forced.implementations, inMemory.implementations)
	c8SpillAssertSnapshotEqual(t, "file_deps", forced.fileDeps, inMemory.fileDeps)
	c8SpillAssertSnapshotEqual(t, "trait_uses", forced.traitUses, inMemory.traitUses)
	c8SpillAssertSnapshotEqual(t, "trait_aliases", forced.traitAliases, inMemory.traitAliases)
	c8SpillAssertSnapshotEqual(t, "file_state", forced.fileStates, inMemory.fileStates)
}

// TestCycle8SpillConcurrentPass1Reuse exercises multiple Pass 1 workers spilling
// evicted eligible payloads into the shared temp file concurrently while Pass 2
// workers reuse them after seal; all rows must stay exact and every file must be
// read once (run under -race for append/read safety).
func TestCycle8SpillConcurrentPass1Reuse(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)

	const callerCount = 24
	type callerFixture struct {
		path   string
		source string
	}
	fixtures := make([]callerFixture, 0, callerCount)
	for i := 0; i < callerCount; i++ {
		source := fmt.Sprintf(`<?php
namespace App;
function concurrentCall%d(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn%d();
}
`, i, i)
		path := writePHPFile(t, project, fmt.Sprintf("caller%02d.php", i), source)
		fixtures = append(fixtures, callerFixture{path: path, source: source})
	}

	spillDir := c8SpillIsolateTempDir(t)
	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	idx.workers = 4
	reads := &c8SpillReadCounter{}
	idx.fileContentReader = reads.read

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	table := c8SpillUsageTable(t, idx)
	for _, fixture := range fixtures {
		wantRows := c8SpillExpectedRows(t, fixture.source, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		if got := table[fixture.path]; !slices.Equal(got, wantRows) {
			t.Errorf("usage rows for %s = %v, want %v", fixture.path, got, wantRows)
		}
		if audit := c8SpillDeleteAuditCount(t, idx, fixture.path); audit == 0 {
			t.Errorf("Pass 2 delete audit for %s = 0, want >0", fixture.path)
		}
		if got := reads.count(fixture.path); got != 1 {
			t.Errorf("reads for %s = %d, want 1 (Pass 1 only; concurrent spilled payloads must be reused)", fixture.path, got)
		}
	}
	c8SpillAssertNoTempFiles(t, spillDir, "after concurrent initial pass")
}

// TestCycle8SpillChangedFileAfterPass1RerunsWithoutStaleSpill pins that a stat
// mismatch after Pass 1 still reruns Pass 1 and never resolves from stale spill
// data: the final rows are the new content's rows and total source reads are
// exactly initial Pass 1 + rerun Pass 1.
func TestCycle8SpillChangedFileAfterPass1RerunsWithoutStaleSpill(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
	oldSource := `<?php
namespace App;
function changed(Target $t): void {
    $t->oldHit();
}
`
	newSource := `<?php
namespace App;
function changed(Target $t): void {
    $t->hit();
}
`
	callerPath := writePHPFile(t, project, "caller.php", oldSource)

	spillDir := c8SpillIsolateTempDir(t)
	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	reads := &c8SpillReadCounter{}
	idx.fileContentReader = reads.read
	indexRealFile(t, idx, declPath)

	outcome, err := idx.indexFile(callerPath)
	if err != nil {
		t.Fatalf("indexFile(%s): %v", callerPath, err)
	}
	if outcome == nil {
		t.Fatalf("indexFile(%s) returned nil outcome", callerPath)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}
	if files := c8SpillListTempFiles(t, spillDir); len(files) == 0 {
		t.Fatalf("expected evicted eligible Pass 1 payload to create a %q temp file; none found", c8SpillFilePrefix)
	}

	// Pass 1 local resolution has no cross-file lookup, so a method name stays a
	// bare `oldHit` row here; only Pass 2 with the cross-file lookup qualifies it
	// as `App\Target::oldHit`.
	oldWant := c8SpillExpectedRows(t, oldSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "oldHit", token: "oldHit"},
	})
	if got := c8SpillUsageTable(t, idx)[callerPath]; !slices.Equal(got, oldWant) {
		t.Fatalf("precondition: Pass 1 rows = %v, want %v", got, oldWant)
	}

	scheduler := newPassScheduler()
	idx.scheduler = scheduler
	scheduler.holdPass2UntilSealed()
	scheduler.registerWithNeedsPass2(callerPath, outcome.declared, outcome.deps, nil, false, outcome.needsPass2)

	if err := os.WriteFile(callerPath, []byte(newSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", callerPath, err)
	}
	info, err := os.Stat(callerPath)
	if err != nil {
		t.Fatalf("stat %s: %v", callerPath, err)
	}
	entry, ok := idx.pass1Cache.get(callerPath)
	if !ok {
		t.Fatalf("pass1Cache lost metadata for %s", callerPath)
	}
	if info.ModTime().UnixNano() == entry.mtimeNs && info.Size() == entry.size {
		t.Fatalf("precondition: rewritten file stat matches Pass 1 cache")
	}

	scheduler.sealPass1()
	tasks, ok := scheduler.nextTaskBatch(pass2BatchMaxFiles)
	if !ok || len(tasks) != 1 {
		t.Fatalf("nextTaskBatch after seal = (%d tasks, %v), want 1", len(tasks), ok)
	}
	if tasks[0].file != callerPath || tasks[0].generation != 1 || !tasks[0].bulk {
		t.Fatalf("unexpected first bulk task: file=%s generation=%d bulk=%v", tasks[0].file, tasks[0].generation, tasks[0].bulk)
	}

	idx.runPass2BulkTasks(tasks)

	rerunTasks, ok := scheduler.nextTaskBatch(pass2BatchMaxFiles)
	if !ok || len(rerunTasks) != 1 {
		t.Fatalf("nextTaskBatch for rerun generation = (%d tasks, %v), want 1", len(rerunTasks), ok)
	}
	if rerunTasks[0].file != callerPath || rerunTasks[0].generation != 2 || rerunTasks[0].bulk {
		t.Fatalf("unexpected rerun task: file=%s generation=%d bulk=%v", rerunTasks[0].file, rerunTasks[0].generation, rerunTasks[0].bulk)
	}
	idx.runPass2Task(rerunTasks[0])

	newWant := c8SpillExpectedRows(t, newSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "App\\Target::hit", token: "hit"},
	})
	gotRows := c8SpillUsageTable(t, idx)[callerPath]
	if !slices.Equal(gotRows, newWant) {
		t.Errorf("usage rows after changed-file rerun = %v, want fresh rows %v (must not reuse stale spilled payload)", gotRows, newWant)
	}
	for _, row := range gotRows {
		if strings.Contains(row, "oldHit") {
			t.Errorf("stale spilled symbol survived changed-file rerun: %v", gotRows)
		}
	}
	if got := reads.count(callerPath); got < 2 {
		t.Errorf("source reads after changed-file rerun = %d, want at least 2 (initial Pass 1 plus rerun Pass 1 must read the changed content)", got)
	}
	if audit := c8SpillDeleteAuditCount(t, idx, callerPath); audit == 0 {
		t.Errorf("delete audit for changed file = 0, want >0 after rerun/Pass 2")
	}

	idx.Stop()
	c8SpillAssertNoTempFiles(t, spillDir, "after Stop following changed-file rerun")
}

// TestCycle8SpillIncrementalReindexUsesFreshContentNotStaleSpill verifies
// ReindexFile and ReindexFileContent remain authoritative after spill exists:
// changed disk content and supplied content both replace rows exactly, stale
// spilled payloads are never reused across content changes, and Stop cleans up
// any later spill temp file.
func TestCycle8SpillIncrementalReindexUsesFreshContentNotStaleSpill(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
	initialSource := `<?php
namespace App;
function incremental(Target $t): void {
    $t->oldHit();
}
`
	diskSource := `<?php
namespace App;
function incremental(Target $t): void {
    $t->hit();
}
`
	suppliedSource := `<?php
namespace App;
function incremental(Target $t): void {
    $t->freshHit();
}
`
	callerPath := writePHPFile(t, project, "caller.php", initialSource)

	spillDir := c8SpillIsolateTempDir(t)
	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	reads := &c8SpillReadCounter{}
	idx.fileContentReader = reads.read

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	checkRows := func(stage, source string, targetMethod, forbiddenMethod string) {
		t.Helper()
		want := c8SpillExpectedRows(t, source, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::" + targetMethod, token: targetMethod},
		})
		got := c8SpillUsageTable(t, idx)[callerPath]
		if !slices.Equal(got, want) {
			t.Errorf("%s usage rows = %v, want %v", stage, got, want)
		}
		for _, row := range got {
			if strings.Contains(row, forbiddenMethod) {
				t.Errorf("%s retained stale symbol %q: %v", stage, forbiddenMethod, got)
			}
		}
	}

	checkRows("initial", initialSource, "oldHit", "hit")
	if got := reads.count(callerPath); got != 1 {
		t.Errorf("initial reads for %s = %d, want 1 (Pass 1 only; spilled payload reused by Pass 2)", callerPath, got)
	}
	c8SpillAssertNoTempFiles(t, spillDir, "after initial ready")

	if err := os.WriteFile(callerPath, []byte(diskSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", callerPath, err)
	}
	if err := idx.ReindexFile(callerPath); err != nil {
		t.Fatalf("ReindexFile(%s): %v", callerPath, err)
	}
	checkRows("ReindexFile", diskSource, "hit", "oldHit")
	afterReindex := reads.count(callerPath)
	if afterReindex <= 1 {
		t.Errorf("reads after ReindexFile = %d, want >1 (ReindexFile Pass 1 must read the changed disk content)", afterReindex)
	}

	// Disk still holds diskSource, but ReindexFileContent must resolve from the
	// supplied content and never from either disk or a stale spilled payload.
	if err := idx.ReindexFileContent(callerPath, []byte(suppliedSource)); err != nil {
		t.Fatalf("ReindexFileContent(%s): %v", callerPath, err)
	}
	checkRows("ReindexFileContent", suppliedSource, "freshHit", "hit")
	afterContent := reads.count(callerPath)
	if afterContent != afterReindex {
		t.Errorf("reads after ReindexFileContent = %d, want unchanged %d (supplied content must not read disk)", afterContent, afterReindex)
	}

	// A subsequent ReindexFile goes back to disk content and must not reuse the
	// previously supplied in-memory/content payload or any stale spill record.
	if err := idx.ReindexFile(callerPath); err != nil {
		t.Fatalf("second ReindexFile(%s): %v", callerPath, err)
	}
	checkRows("second ReindexFile", diskSource, "hit", "freshHit")
	if got := reads.count(callerPath); got <= afterContent {
		t.Errorf("reads after second ReindexFile = %d, want >%d (second ReindexFile must read disk content, not stale supplied/spilled content)", got, afterContent)
	}

	idx.Stop()
	c8SpillAssertNoTempFiles(t, spillDir, "after Stop following incremental reindexes")
}

// TestCycle8SpillCorruptTempFileFallsBackToSourceRead corrupts or truncates the
// spill temp file after Pass 1 and before Pass 2. The existing direct-indexer
// seam makes this deterministic: Pass 2 must detect the bad record, fall back
// exactly to the source-read/extract path without panic or partial rows, and
// still produce the exact final usage rows.
func TestCycle8SpillCorruptTempFileFallsBackToSourceRead(t *testing.T) {
	t.Run("garbage record", func(t *testing.T) {
		base := t.TempDir()
		project := filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
		callerSource := `<?php
namespace App;
function corruptGarbage(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
		callerPath := writePHPFile(t, project, "caller.php", callerSource)

		spillDir := c8SpillIsolateTempDir(t)
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		indexRealFile(t, idx, declPath)
		indexRealFile(t, idx, callerPath)

		spillFiles := c8SpillListTempFiles(t, spillDir)
		if len(spillFiles) == 0 {
			t.Fatalf("expected evicted eligible Pass 1 payload to create a %q temp file; none found", c8SpillFilePrefix)
		}
		for _, spillFile := range spillFiles {
			if err := os.WriteFile(spillFile, []byte("corrupt-php-etymon-pass1-record\x00\xff not valid spill data"), 0o600); err != nil {
				t.Fatalf("corrupt spill file %s: %v", spillFile, err)
			}
		}

		if err := idx.resolveFileUsages(callerPath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages with corrupt spill returned error: %v", err)
		}
		wantRows := c8SpillExpectedRows(t, callerSource, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		if got := c8SpillUsageTable(t, idx)[callerPath]; !slices.Equal(got, wantRows) {
			t.Errorf("usage rows after corrupt spill fallback = %v, want %v", got, wantRows)
		}
		if got := reads.count(callerPath); got != 2 {
			t.Errorf("source reads after corrupt spill fallback = %d, want 2 (Pass 1 read + fallback Pass 2 read)", got)
		}
	})

	t.Run("truncated record", func(t *testing.T) {
		base := t.TempDir()
		project := filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
		callerSource := `<?php
namespace App;
function corruptTruncated(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
		callerPath := writePHPFile(t, project, "caller.php", callerSource)

		spillDir := c8SpillIsolateTempDir(t)
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		indexRealFile(t, idx, declPath)
		indexRealFile(t, idx, callerPath)

		spillFiles := c8SpillListTempFiles(t, spillDir)
		if len(spillFiles) == 0 {
			t.Fatalf("expected evicted eligible Pass 1 payload to create a %q temp file; none found", c8SpillFilePrefix)
		}
		for _, spillFile := range spillFiles {
			data, err := os.ReadFile(spillFile)
			if err != nil {
				t.Fatalf("read spill file %s: %v", spillFile, err)
			}
			if len(data) < 2 {
				t.Fatalf("precondition: spill file %s is too small (%d bytes) to truncate", spillFile, len(data))
			}
			if err := os.WriteFile(spillFile, data[:len(data)/2], 0o600); err != nil {
				t.Fatalf("truncate spill file %s: %v", spillFile, err)
			}
		}

		if err := idx.resolveFileUsages(callerPath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages with truncated spill returned error: %v", err)
		}
		wantRows := c8SpillExpectedRows(t, callerSource, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		if got := c8SpillUsageTable(t, idx)[callerPath]; !slices.Equal(got, wantRows) {
			t.Errorf("usage rows after truncated spill fallback = %v, want %v", got, wantRows)
		}
		if got := reads.count(callerPath); got != 2 {
			t.Errorf("source reads after truncated spill fallback = %d, want 2 (Pass 1 read + fallback Pass 2 read)", got)
		}
	})

	t.Run("multiple records never produce partial results", func(t *testing.T) {
		base := t.TempDir()
		project := filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
		firstSource := `<?php
namespace App;
function corruptFirst(Target $t): void {
    $t->oldHit();
    c8SpillUndefinedFn();
}
`
		secondSource := `<?php
namespace App;
function corruptSecond(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
		firstPath := writePHPFile(t, project, "a_first.php", firstSource)
		secondPath := writePHPFile(t, project, "b_second.php", secondSource)

		spillDir := c8SpillIsolateTempDir(t)
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		indexRealFile(t, idx, declPath)
		for _, path := range []string{firstPath, secondPath} {
			indexRealFile(t, idx, path)
		}

		spillFiles := c8SpillListTempFiles(t, spillDir)
		if len(spillFiles) == 0 {
			t.Fatalf("expected evicted eligible Pass 1 payloads to create a %q temp file; none found", c8SpillFilePrefix)
		}
		for _, spillFile := range spillFiles {
			data, err := os.ReadFile(spillFile)
			if err != nil {
				t.Fatalf("read spill file %s: %v", spillFile, err)
			}
			garbage := []byte(strings.Repeat("X", len(data)))
			if len(garbage) < 8 {
				garbage = []byte("XXXXXXXX")
			}
			if err := os.WriteFile(spillFile, garbage, 0o600); err != nil {
				t.Fatalf("corrupt spill file %s: %v", spillFile, err)
			}
		}

		for _, path := range []string{firstPath, secondPath} {
			if err := idx.resolveFileUsages(path, nil, false, store.NewLookup(idx.storage)); err != nil {
				t.Fatalf("resolveFileUsages(%s) with corrupt spill returned error: %v", path, err)
			}
		}
		firstWant := c8SpillExpectedRows(t, firstSource, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::oldHit", token: "oldHit"},
		})
		secondWant := c8SpillExpectedRows(t, secondSource, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		table := c8SpillUsageTable(t, idx)
		if got := table[firstPath]; !slices.Equal(got, firstWant) {
			t.Errorf("first file usage rows after corrupt multi-record spill = %v, want %v", got, firstWant)
		}
		if got := table[secondPath]; !slices.Equal(got, secondWant) {
			t.Errorf("second file usage rows after corrupt multi-record spill = %v, want %v", got, secondWant)
		}
		for _, path := range []string{firstPath, secondPath} {
			if got := reads.count(path); got != 2 {
				t.Errorf("source reads for %s after corrupt multi-record spill = %d, want 2 (Pass 1 + fallback Pass 2 read)", path, got)
			}
		}
	})
}

// TestCycle8SpillPayloadReleaseAndCacheMissFallback pins the negative boundary:
// clearing a payload or removing a metadata entry releases any in-memory spill
// reference, so Pass 2 must use the existing cache-miss source read/extract
// fallback rather than reopening stale spill data.
func TestCycle8SpillPayloadReleaseAndCacheMissFallback(t *testing.T) {
	setup := func(t *testing.T) (project, spillDir string, idx *Indexer, reads *c8SpillReadCounter, callerPath, callerSource string) {
		t.Helper()
		base := t.TempDir()
		project = filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
		callerSource = `<?php
namespace App;
function releasedSpill(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
		callerPath = writePHPFile(t, project, "caller.php", callerSource)
		spillDir = c8SpillIsolateTempDir(t)
		idx = c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		reads = &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		indexRealFile(t, idx, declPath)
		indexRealFile(t, idx, callerPath)
		if files := c8SpillListTempFiles(t, spillDir); len(files) == 0 {
			t.Fatalf("expected evicted eligible Pass 1 payload to create a %q temp file; none found", c8SpillFilePrefix)
		}
		return project, spillDir, idx, reads, callerPath, callerSource
	}
	assertFallback := func(t *testing.T, idx *Indexer, reads *c8SpillReadCounter, callerPath, callerSource string) {
		t.Helper()
		if err := idx.resolveFileUsages(callerPath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		wantRows := c8SpillExpectedRows(t, callerSource, []c8SpillWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		if got := c8SpillUsageTable(t, idx)[callerPath]; !slices.Equal(got, wantRows) {
			t.Errorf("usage rows after fallback = %v, want %v", got, wantRows)
		}
		if got := reads.count(callerPath); got != 2 {
			t.Errorf("source reads after fallback = %d, want 2 (Pass 1 read + cache-miss fallback read)", got)
		}
	}

	t.Run("clearPayload releases spill reference", func(t *testing.T) {
		_, _, idx, reads, callerPath, callerSource := setup(t)
		idx.pass1Cache.clearPayload(callerPath)
		assertFallback(t, idx, reads, callerPath, callerSource)
	})

	t.Run("removed cache entry uses cache-miss fallback", func(t *testing.T) {
		_, _, idx, reads, callerPath, callerSource := setup(t)
		idx.pass1Cache.remove(callerPath)
		assertFallback(t, idx, reads, callerPath, callerSource)
	})
}

// TestCycle8SpillCreationFailureFallsBackWithoutFailingIndex makes spill file
// creation fail by pointing the temporary-directory environment variables at a
// regular file. Pass 1 must still succeed
// (the file index must not fail) and Pass 2 must fall back to the normal source
// read/extract path with exact rows.
func TestCycle8SpillCreationFailureFallsBackWithoutFailingIndex(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	declPath := writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
	callerSource := `<?php
namespace App;
function spillFailFallback(Target $t): void {
    $t->hit();
    c8SpillUndefinedFn();
}
`
	callerPath := writePHPFile(t, project, "caller.php", callerSource)

	notADir := filepath.Join(base, "not-a-directory")
	if err := os.WriteFile(notADir, []byte("TMPDIR points at a regular file"), 0o600); err != nil {
		t.Fatalf("create non-directory TMPDIR target: %v", err)
	}
	t.Setenv("TMPDIR", notADir)
	t.Setenv("TMP", notADir)
	t.Setenv("TEMP", notADir)

	idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
	reads := &c8SpillReadCounter{}
	idx.fileContentReader = reads.read
	indexRealFile(t, idx, declPath)

	outcome, err := idx.indexFile(callerPath)
	if err != nil {
		t.Fatalf("indexFile(%s) failed when spill creation failed: %v", callerPath, err)
	}
	if outcome == nil {
		t.Fatalf("indexFile(%s) returned nil outcome when spill creation failed", callerPath)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}

	if err := idx.resolveFileUsages(callerPath, nil, false, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages after spill creation failure returned error: %v", err)
	}
	wantRows := c8SpillExpectedRows(t, callerSource, []c8SpillWantUsage{
		{name: "App\\Target", token: "Target"},
		{name: "App\\Target::hit", token: "hit"},
	})
	if got := c8SpillUsageTable(t, idx)[callerPath]; !slices.Equal(got, wantRows) {
		t.Errorf("usage rows after spill creation failure = %v, want %v", got, wantRows)
	}
	if got := reads.count(callerPath); got != 2 {
		t.Errorf("source reads after spill creation failure = %d, want 2 (Pass 1 read + non-cached Pass 2 fallback read)", got)
	}
}

// TestCycle8SpillTempFileLifecycle pins the temp file lifecycle: the spill file
// is created during Pass 1 with the recognizable prefix outside the repository,
// removed before WaitForReady returns, and a later spill created after readiness
// is still closed/removed by Stop idempotently.
func TestCycle8SpillTempFileLifecycle(t *testing.T) {
	t.Run("removed before initial readiness", func(t *testing.T) {
		base := t.TempDir()
		project := filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		writePHPFile(t, project, "a_caller.php", `<?php
namespace App;
function lifecycleA(Target $t): void {
    $t->hit();
}
`)
		writePHPFile(t, project, "b_caller.php", `<?php
namespace App;
function lifecycleB(Target $t): void {
    $t->oldHit();
    c8SpillUndefinedFn();
}
`)
		writePHPFile(t, project, "z_declarations.php", c8SpillDeclarationsPHP)

		spillDir := c8SpillIsolateTempDir(t)
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		// One Pass 1 worker: when b_caller is read, a_caller has already been
		// evicted/spilled, so the temp file must be observable then.
		idx.workers = 1

		var mu sync.Mutex
		var observed [][]string
		reads := &c8SpillReadCounter{}
		reads.onRead = func(filePath string) {
			if filepath.Base(filePath) != "b_caller.php" {
				return
			}
			files, err := c8SpillListTempFilesNoTest(spillDir)
			reads.recordHookErr(err)
			mu.Lock()
			observed = append(observed, files)
			mu.Unlock()
		}
		idx.fileContentReader = reads.read

		if err := idx.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		idx.WaitForReady()
		if err := reads.hookErrValue(); err != nil {
			t.Fatalf("spill temp dir observation failed: %v", err)
		}

		mu.Lock()
		if len(observed) == 0 {
			mu.Unlock()
			t.Fatalf("b_caller.php was not read during Pass 1")
		}
		sawSpillDuringPass1 := false
		for _, files := range observed {
			if len(files) != 0 {
				sawSpillDuringPass1 = true
			}
		}
		observedCopy := append([][]string(nil), observed...)
		mu.Unlock()
		if !sawSpillDuringPass1 {
			t.Fatalf("expected a %q temp file during Pass 1 after the first eligible eviction; observations = %v (current HEAD creates no spill file)", c8SpillFilePrefix, observedCopy)
		}

		c8SpillAssertNoTempFiles(t, spillDir, "after initial WaitForReady")
		c8SpillAssertNoTempFilesUnder(t, project)
	})

	t.Run("Stop removes later spill idempotently", func(t *testing.T) {
		base := t.TempDir()
		project := filepath.Join(base, "project")
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatalf("mkdir project: %v", err)
		}
		writePHPFile(t, project, "Declarations.php", c8SpillDeclarationsPHP)
		writePHPFile(t, project, "caller.php", `<?php
namespace App;
function laterInitial(Target $t): void {
    $t->hit();
}
`)
		spillDir := c8SpillIsolateTempDir(t)
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, "index.db"), 0)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read

		if err := idx.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		idx.WaitForReady()
		c8SpillAssertNoTempFiles(t, spillDir, "after initial readiness before later spill")

		laterSource := `<?php
namespace App;
function laterSpill(Target $t): void {
    $t->oldHit();
}
`
		laterPath := writePHPFile(t, project, "later.php", laterSource)
		indexRealFile(t, idx, laterPath)

		laterSpillFiles := c8SpillListTempFiles(t, spillDir)
		if len(laterSpillFiles) == 0 {
			t.Fatalf("expected later evicted eligible Pass 1 payload to create a %q temp file; none found", c8SpillFilePrefix)
		}
		for _, file := range laterSpillFiles {
			if !strings.HasPrefix(filepath.Base(file), c8SpillFilePrefix) {
				t.Errorf("unexpected temp file name %s, want prefix %q", file, c8SpillFilePrefix)
			}
		}

		idx.Stop()
		c8SpillAssertNoTempFiles(t, spillDir, "after Stop following later spill")
		// Stop must stay idempotent and leave no temp file behind on a second call.
		idx.Stop()
		c8SpillAssertNoTempFiles(t, spillDir, "after second Stop")
		c8SpillAssertNoTempFilesUnder(t, project)
	})

}
