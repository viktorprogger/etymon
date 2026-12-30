package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// Cycle 6 characterization: during the eager initial Start() bulk Pass 2, a
// file whose usage rows cannot change under cross-file resolution must skip
// Pass 2 computation/writes while Pass 1's durable usage rows remain final.
// Incremental paths, changed-file rerun, zero-usage fast path and Stop
// resolution stay unchanged.
//
// Pass 2 engagement is observed through a test-local SQLite audit table and an
// AFTER DELETE trigger on usages: fresh Pass 1 ReindexFiles inserts rows
// without deletes, while Pass 2 ReplaceFilesUsages/ReplaceFileUsages deletes
// and reinserts. Any audit row for a fresh file therefore means Pass 2 wrote.

const p2ssDeclarationsPHP = `<?php
namespace App;
class Target {
    public const SOME = 1;
    public static $value;
    public function hit(): void {}
    public static function make(): void {}
}
class Row {
    public $value;
}
interface Contract {}
class Base {}
`

const p2ssAppFunctionsPHP = `<?php
namespace App;
function foo(): void {}
`

const p2ssSubFunctionsPHP = `<?php
namespace App\Sub;
function subFn(): void {}
`

const p2ssGlobalFunctionsPHP = `<?php
function globalSee(): void {}
function globalLink(): void {}
`

const p2ssDeclarationsWithOtherPHP = `<?php
namespace App;
class Target {
    public function hit(): void {}
}
class Other {}
`

const p2ssSafeTypesSource = `<?php
namespace App;
class SafeTypes {
    public Target $prop;
    public function run(Target $param): Target {
        return $param;
    }
}
`

type p2ssWantUsage struct {
	name       string
	token      string
	occurrence int
}

type p2ssFixture struct {
	name     string
	fileName string
	source   string
	want     []p2ssWantUsage
}

var p2ssSafeFixtures = []p2ssFixture{
	{
		name:     "typed_parameter_return_property_refs",
		fileName: "safe_types.php",
		source:   p2ssSafeTypesSource,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target", occurrence: 0},
			{name: "App\\Target", token: "Target", occurrence: 1},
			{name: "App\\Target", token: "Target", occurrence: 2},
		},
	},
	{
		name:     "use_import",
		fileName: "safe_use.php",
		source: `<?php
namespace App;
use App\Lib\Imported;
`,
		want: []p2ssWantUsage{
			{name: "App\\Lib\\Imported", token: `App\Lib\Imported`},
		},
	},
	{
		name:     "new_target",
		fileName: "safe_new.php",
		source: `<?php
namespace App;
function build() {
    return new Target();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		},
	},
	{
		name:     "class_constant_and_class_token",
		fileName: "safe_class_const.php",
		source: `<?php
namespace App;
function constRefs(): string {
    $a = Target::SOME;
    return Target::class;
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target", occurrence: 0},
			{name: "App\\Target::SOME", token: "SOME"},
			{name: "App\\Target", token: "Target", occurrence: 1},
		},
	},
	{
		name:     "instanceof",
		fileName: "safe_instanceof.php",
		source: `<?php
namespace App;
function check($x): bool {
    return $x instanceof Target;
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		},
	},
	{
		name:     "catch_type",
		fileName: "safe_catch.php",
		source: `<?php
namespace App;
function guard(): void {
    try {} catch (Target $e) {}
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		},
	},
	{
		name:     "attribute",
		fileName: "safe_attribute.php",
		source: `<?php
namespace App;
#[Target]
class Attributed {}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		},
	},
	{
		name:     "extends_implements",
		fileName: "safe_extends.php",
		source: `<?php
namespace App;
class Child extends Base implements Contract {}
`,
		want: []p2ssWantUsage{
			{name: "App\\Base", token: "Base"},
			{name: "App\\Contract", token: "Contract"},
		},
	},
	{
		name:     "phpdoc_type",
		fileName: "safe_phpdoc.php",
		source: `<?php
namespace App;
/**
 * @param \App\Target $target
 * @return \App\Row
 */
function docTyped($target) {}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: `\App\Target`},
			{name: "App\\Row", token: `\App\Row`},
		},
	},
}

var p2ssUnsafeFixtures = []p2ssFixture{
	{
		name:     "member_call",
		fileName: "unsafe_member_call.php",
		source: `<?php
namespace App;
function callMember(Target $t): void {
    $t->hit();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		},
	},
	{
		name:     "nullsafe_member_call",
		fileName: "unsafe_nullsafe_member_call.php",
		source: `<?php
namespace App;
function callNullsafe(Target $t): void {
    $t?->hit();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		},
	},
	{
		name:     "member_access",
		fileName: "unsafe_member_access.php",
		source: `<?php
namespace App;
function accessMember(Row $r) {
    return $r->value;
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Row", token: "Row"},
			{name: "App\\Row::$value", token: "value"},
		},
	},
	{
		name:     "nullsafe_member_access",
		fileName: "unsafe_nullsafe_member_access.php",
		source: `<?php
namespace App;
function accessNullsafe(Row $r) {
    return $r?->value;
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Row", token: "Row"},
			{name: "App\\Row::$value", token: "value"},
		},
	},
	{
		name:     "scoped_call",
		fileName: "unsafe_scoped_call.php",
		source: `<?php
namespace App;
function callStatic(): void {
    Target::make();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::make", token: "make"},
		},
	},
	{
		name:     "scoped_property",
		fileName: "unsafe_scoped_property.php",
		source: `<?php
namespace App;
function readStaticProp() {
    return Target::$value;
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		},
	},
	{
		name:     "bare_function_call",
		fileName: "unsafe_bare_function.php",
		source: `<?php
namespace App;
function callFoo(): void {
    foo();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: "foo"},
		},
	},
	{
		name:     "qualified_function_call",
		fileName: "unsafe_qualified_function.php",
		source: `<?php
namespace App;
function callQualified(): void {
    Sub\subFn();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\Sub\\subFn", token: `Sub\subFn`},
		},
	},
	{
		name:     "fully_qualified_function_call",
		fileName: "unsafe_fully_qualified_function.php",
		source: `<?php
namespace App;
function callAbsolute(): void {
    \App\foo();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: `\App\foo`},
		},
	},
	{
		name:     "relative_function_call",
		fileName: "unsafe_relative_function.php",
		source: `<?php
namespace App;
function callRelative(): void {
    namespace\foo();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: `namespace\foo`},
		},
	},
	{
		name:     "function_call_in_default_parameter",
		fileName: "unsafe_default_param_call.php",
		source: `<?php
namespace App;
function defaultCall($v = foo()) {}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: "foo"},
		},
	},
	{
		name:     "function_call_in_attribute_argument",
		fileName: "unsafe_attribute_arg_call.php",
		source: `<?php
namespace App;
#[Target(foo())]
class AttributeCall {}
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\foo", token: "foo"},
		},
	},
	{
		name:     "function_call_in_nested_closure",
		fileName: "unsafe_nested_closure_call.php",
		source: `<?php
namespace App;
function closureCall(): void {
    $fn = function () {
        foo();
    };
}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: "foo"},
		},
	},
	{
		name:     "function_call_in_nested_arrow",
		fileName: "unsafe_nested_arrow_call.php",
		source: `<?php
namespace App;
function arrowCall(): void {
    $fn = fn() => foo();
}
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: "foo"},
		},
	},
	{
		name:     "unresolved_bare_function_call_dropped",
		fileName: "unsafe_unresolved_bare_function.php",
		source: `<?php
namespace App;
function callMissing(): void {
    missingFn();
}
`,
		want: nil,
	},
	{
		name:     "phpdoc_see_unresolved_dropped",
		fileName: "unsafe_phpdoc_see_unresolved.php",
		source: `<?php
namespace App;
/**
 * @see missingSee()
 */
function seeDoc() {}
`,
		want: nil,
	},
	{
		name:     "phpdoc_link_unresolved_dropped",
		fileName: "unsafe_phpdoc_link_unresolved.php",
		source: `<?php
namespace App;
/**
 * @link missingLink()
 */
function linkDoc() {}
`,
		want: nil,
	},
	{
		name:     "phpdoc_see_resolved_normalized",
		fileName: "unsafe_phpdoc_see_resolved.php",
		source: `<?php
namespace App;
/**
 * @see globalSee()
 */
function seeDocResolved() {}
`,
		want: []p2ssWantUsage{
			{name: "globalSee", token: "globalSee"},
		},
	},
	{
		name:     "phpdoc_link_resolved_normalized",
		fileName: "unsafe_phpdoc_link_resolved.php",
		source: `<?php
namespace App;
/**
 * @link globalLink()
 */
function linkDocResolved() {}
`,
		want: []p2ssWantUsage{
			{name: "globalLink", token: "globalLink"},
		},
	},
	{
		name:     "malformed_member_call_missing_brace",
		fileName: "unsafe_malformed_member.php",
		source: `<?php
namespace App;
function brokenMember(Target $t): void {
    $t->hit();
`,
		want: []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "hit", token: "hit"},
		},
	},
	{
		name:     "malformed_function_call_missing_brace",
		fileName: "unsafe_malformed_function.php",
		source: `<?php
namespace App;
function brokenFunction(): void {
    foo();
`,
		want: []p2ssWantUsage{
			{name: "App\\foo", token: "foo"},
		},
	},
}

// p2ssTokenRange converts a token occurrence into the 1-based line and
// 0-based/exclusive columns stored in the usages table.
func p2ssTokenRange(t *testing.T, source, token string, occurrence int) (line, col, endLine, endCol int) {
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

func p2ssExpectedRows(t *testing.T, source string, wants []p2ssWantUsage) []string {
	t.Helper()
	rows := make([]string, 0, len(wants))
	for _, want := range wants {
		line, col, endLine, endCol := p2ssTokenRange(t, source, want.token, want.occurrence)
		rows = append(rows, fmt.Sprintf("%s@%d:%d-%d:%d", want.name, line, col, endLine, endCol))
	}
	slices.Sort(rows)
	return rows
}

// p2ssNewAuditedIndexer installs the delete-audit table/trigger before Start.
// The trigger has no schema side effects on production tables and disappears
// with the temporary database.
func p2ssNewAuditedIndexer(t *testing.T, dir string) *Indexer {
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
	if _, err := idx.storage.DB().Exec(`CREATE TABLE IF NOT EXISTS p2ss_usage_delete_audit (file_path TEXT NOT NULL)`); err != nil {
		t.Fatalf("create Pass 2 delete audit table: %v", err)
	}
	if _, err := idx.storage.DB().Exec(`CREATE TRIGGER IF NOT EXISTS p2ss_usage_delete_audit_trg AFTER DELETE ON usages BEGIN INSERT INTO p2ss_usage_delete_audit(file_path) VALUES (old.file_path); END`); err != nil {
		t.Fatalf("create Pass 2 delete audit trigger: %v", err)
	}
	return idx
}

func p2ssDeleteAuditCounts(t *testing.T, idx *Indexer) map[string]int {
	t.Helper()
	rows, err := idx.storage.DB().Query(`SELECT file_path, COUNT(*) FROM p2ss_usage_delete_audit GROUP BY file_path`)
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

func p2ssDeleteAuditCount(t *testing.T, idx *Indexer, filePath string) int {
	t.Helper()
	var count int
	if err := idx.storage.DB().QueryRow(
		`SELECT COUNT(*) FROM p2ss_usage_delete_audit WHERE file_path = ?`, filePath,
	).Scan(&count); err != nil {
		t.Fatalf("query delete audit count for %s: %v", filePath, err)
	}
	return count
}

func p2ssResetDeleteAudit(t *testing.T, idx *Indexer) {
	t.Helper()
	if _, err := idx.storage.DB().Exec(`DELETE FROM p2ss_usage_delete_audit`); err != nil {
		t.Fatalf("reset delete audit: %v", err)
	}
}

func p2ssUsageTable(t *testing.T, idx *Indexer) map[string][]string {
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

func p2ssWriteFixtures(t *testing.T, dir string, fixtures []p2ssFixture) map[string]string {
	t.Helper()
	paths := make(map[string]string, len(fixtures))
	for _, fixture := range fixtures {
		paths[fixture.name] = writePHPFile(t, dir, fixture.fileName, fixture.source)
	}
	return paths
}

func TestPass2SafeSkipInitialBulkSafeConstructsSkipPass2(t *testing.T) {
	dir := t.TempDir()
	writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsPHP)
	paths := p2ssWriteFixtures(t, dir, p2ssSafeFixtures)

	idx := p2ssNewAuditedIndexer(t, dir)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	audit := p2ssDeleteAuditCounts(t, idx)
	table := p2ssUsageTable(t, idx)
	for _, fixture := range p2ssSafeFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			filePath := paths[fixture.name]
			gotRows := table[filePath]
			wantRows := p2ssExpectedRows(t, fixture.source, fixture.want)
			if len(gotRows) == 0 {
				t.Fatalf("precondition: safe file %s has no durable usage rows", filePath)
			}
			if !slices.Equal(gotRows, wantRows) {
				t.Errorf("usage rows of safe file = %v, want %v", gotRows, wantRows)
			}
			if got := audit[filePath]; got != 0 {
				t.Errorf("Pass 2 delete audit for safe file = %d, want 0 (safe file must skip Pass 2 computation/writes during initial bulk pass)", got)
			}
		})
	}
}

func TestPass2SafeSkipInitialBulkUnsafeConstructsRunPass2(t *testing.T) {
	dir := t.TempDir()
	writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsPHP)
	writePHPFile(t, dir, "AppFunctions.php", p2ssAppFunctionsPHP)
	writePHPFile(t, dir, "SubFunctions.php", p2ssSubFunctionsPHP)
	writePHPFile(t, dir, "GlobalFunctions.php", p2ssGlobalFunctionsPHP)
	paths := p2ssWriteFixtures(t, dir, p2ssUnsafeFixtures)

	idx := p2ssNewAuditedIndexer(t, dir)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	audit := p2ssDeleteAuditCounts(t, idx)
	table := p2ssUsageTable(t, idx)
	for _, fixture := range p2ssUnsafeFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			filePath := paths[fixture.name]
			gotRows := table[filePath]
			wantRows := p2ssExpectedRows(t, fixture.source, fixture.want)
			if !slices.Equal(gotRows, wantRows) {
				t.Errorf("usage rows of unsafe file = %v, want %v", gotRows, wantRows)
			}
			if got := audit[filePath]; got == 0 {
				t.Errorf("Pass 2 delete audit for unsafe file = 0, want >0 (sensitive syntax must not be safely skipped)")
			}
		})
	}
}

func TestPass2SafeSkipIncrementalPathsAlwaysRunPass2(t *testing.T) {
	t.Run("ReindexFile safe one-usage file", func(t *testing.T) {
		dir := t.TempDir()
		writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsWithOtherPHP)
		initialSource := `<?php
namespace App;
function f(Target $t): void {}
`
		updatedSource := `<?php
namespace App;
function f(): void {
    $x = new Other();
}
`
		safePath := writePHPFile(t, dir, "safe.php", initialSource)
		idx := p2ssNewAuditedIndexer(t, dir)
		if err := idx.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		idx.WaitForReady()

		initialWant := p2ssExpectedRows(t, initialSource, []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		})
		if got := p2ssUsageTable(t, idx)[safePath]; !slices.Equal(got, initialWant) {
			t.Fatalf("precondition: initial usage rows = %v, want %v", got, initialWant)
		}

		if err := os.WriteFile(safePath, []byte(updatedSource), 0o644); err != nil {
			t.Fatalf("rewrite %s: %v", safePath, err)
		}
		p2ssResetDeleteAudit(t, idx)
		if err := idx.ReindexFile(safePath); err != nil {
			t.Fatalf("ReindexFile(%s): %v", safePath, err)
		}

		updatedWant := p2ssExpectedRows(t, updatedSource, []p2ssWantUsage{
			{name: "App\\Other", token: "Other"},
		})
		if got := p2ssUsageTable(t, idx)[safePath]; !slices.Equal(got, updatedWant) {
			t.Errorf("usage rows after ReindexFile = %v, want %v", got, updatedWant)
		}
		if got := p2ssDeleteAuditCount(t, idx, safePath); got != 2 {
			t.Errorf("delete audit events for %s = %d, want 2 (Pass 1 ReindexFiles delete + Pass 2 ReplaceFileUsages delete; incremental must always run Pass 2)", safePath, got)
		}
	})

	t.Run("ReindexFileContent safe one-usage file", func(t *testing.T) {
		dir := t.TempDir()
		writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsWithOtherPHP)
		initialSource := `<?php
namespace App;
function f(Target $t): void {}
`
		updatedContent := `<?php
namespace App;
function f(Other $o): void {}
`
		safePath := writePHPFile(t, dir, "safe.php", initialSource)
		idx := p2ssNewAuditedIndexer(t, dir)
		if err := idx.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		idx.WaitForReady()

		initialWant := p2ssExpectedRows(t, initialSource, []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
		})
		if got := p2ssUsageTable(t, idx)[safePath]; !slices.Equal(got, initialWant) {
			t.Fatalf("precondition: initial usage rows = %v, want %v", got, initialWant)
		}

		p2ssResetDeleteAudit(t, idx)
		if err := idx.ReindexFileContent(safePath, []byte(updatedContent)); err != nil {
			t.Fatalf("ReindexFileContent(%s): %v", safePath, err)
		}

		updatedWant := p2ssExpectedRows(t, updatedContent, []p2ssWantUsage{
			{name: "App\\Other", token: "Other"},
		})
		if got := p2ssUsageTable(t, idx)[safePath]; !slices.Equal(got, updatedWant) {
			t.Errorf("usage rows after ReindexFileContent = %v, want %v", got, updatedWant)
		}
		if got := p2ssDeleteAuditCount(t, idx, safePath); got != 2 {
			t.Errorf("delete audit events for %s = %d, want 2 (Pass 1 ReindexFiles delete + Pass 2 ReplaceFileUsages delete; incremental must always run Pass 2)", safePath, got)
		}
	})

	t.Run("ReindexFile unsafe edit resolves cross-file", func(t *testing.T) {
		dir := t.TempDir()
		writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsWithOtherPHP)
		initialSource := `<?php
namespace App;
function f(Target $t): void {
    $t->missing();
}
`
		updatedSource := `<?php
namespace App;
function f(Target $t): void {
    $t->hit();
}
`
		callerPath := writePHPFile(t, dir, "caller.php", initialSource)
		idx := p2ssNewAuditedIndexer(t, dir)
		if err := idx.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		idx.WaitForReady()

		initialWant := p2ssExpectedRows(t, initialSource, []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "missing", token: "missing"},
		})
		if got := p2ssUsageTable(t, idx)[callerPath]; !slices.Equal(got, initialWant) {
			t.Fatalf("precondition: initial usage rows = %v, want %v", got, initialWant)
		}

		if err := os.WriteFile(callerPath, []byte(updatedSource), 0o644); err != nil {
			t.Fatalf("rewrite %s: %v", callerPath, err)
		}
		p2ssResetDeleteAudit(t, idx)
		if err := idx.ReindexFile(callerPath); err != nil {
			t.Fatalf("ReindexFile(%s): %v", callerPath, err)
		}

		updatedWant := p2ssExpectedRows(t, updatedSource, []p2ssWantUsage{
			{name: "App\\Target", token: "Target"},
			{name: "App\\Target::hit", token: "hit"},
		})
		if got := p2ssUsageTable(t, idx)[callerPath]; !slices.Equal(got, updatedWant) {
			t.Errorf("usage rows after unsafe ReindexFile = %v, want %v", got, updatedWant)
		}
		if got := p2ssDeleteAuditCount(t, idx, callerPath); got == 0 {
			t.Errorf("delete audit events for unsafe incremental file = 0, want >0")
		}
	})
}

func TestPass2SafeSkipStopPreservesSkippedSafeFileState(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "index.db")
	writePHPFile(t, dir, "Declarations.php", p2ssDeclarationsPHP)
	safePath := writePHPFile(t, dir, "safe_types.php", p2ssSafeTypesSource)
	wantRows := p2ssExpectedRows(t, p2ssSafeTypesSource, []p2ssWantUsage{
		{name: "App\\Target", token: "Target", occurrence: 0},
		{name: "App\\Target", token: "Target", occurrence: 1},
		{name: "App\\Target", token: "Target", occurrence: 2},
	})

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       dir,
		WorkspaceRoots: []string{dir},
		DBPath:         dbPath,
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	if got := p2ssUsageTable(t, idx)[safePath]; !slices.Equal(got, wantRows) {
		t.Fatalf("usage rows before Stop = %v, want %v", got, wantRows)
	}
	info, err := os.Stat(safePath)
	if err != nil {
		t.Fatalf("stat %s: %v", safePath, err)
	}
	mtimeNs := info.ModTime().UnixNano()
	size := info.Size()

	idx.Stop()

	reopened, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("reopen storage after Stop: %v", err)
	}
	defer reopened.Close()

	usages, err := reopened.FindUsagesByFile(safePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after reopen: %v", err)
	}
	gotRows := make([]string, 0, len(usages))
	for _, usage := range usages {
		gotRows = append(gotRows, fmt.Sprintf("%s@%d:%d-%d:%d", usage.SymbolName, usage.Line, usage.Col, usage.EndLine, usage.EndCol))
	}
	slices.Sort(gotRows)
	if !slices.Equal(gotRows, wantRows) {
		t.Errorf("safe file usage rows after Stop/reopen = %v, want %v", gotRows, wantRows)
	}
	upToDate, err := reopened.IsFileUpToDate(safePath, mtimeNs, size)
	if err != nil {
		t.Fatalf("IsFileUpToDate after reopen: %v", err)
	}
	if !upToDate {
		t.Errorf("safe file_state did not survive Stop (resolved skipped task must not be cleared as unresolved)")
	}
	var stateRows int
	if err := reopened.DB().QueryRow(`SELECT COUNT(*) FROM file_state WHERE file_path = ?`, safePath).Scan(&stateRows); err != nil {
		t.Fatalf("query file_state after reopen: %v", err)
	}
	if stateRows != 1 {
		t.Errorf("file_state rows for safe file after Stop = %d, want 1", stateRows)
	}
}

// TestPass2SafeSkipChangedSafeFileRerunsPass1 is a focused white-box check of
// the existing stat-mismatch rerun path: a safe file changes on disk between
// Pass 1 registration (held bulk Pass 2) and bulk preparation, so the prepared
// task must rerun Pass 1 and end with fresh rows, never stale Pass 1 rows.
func TestPass2SafeSkipChangedSafeFileRerunsPass1(t *testing.T) {
	dir := t.TempDir()
	oldSource := `<?php
namespace App;
function f(Alpha $a): void {}
`
	newSource := `<?php
namespace App;
function f(Beta $b): void {
    // changed
}
`
	filePath := writePHPFile(t, dir, "safe.php", oldSource)
	idx := newDirectIndexer(t, dir)

	outcome, err := idx.indexFile(filePath)
	if err != nil {
		t.Fatalf("indexFile(%s): %v", filePath, err)
	}
	if outcome == nil {
		t.Fatalf("indexFile(%s) returned nil outcome", filePath)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}
	oldWant := p2ssExpectedRows(t, oldSource, []p2ssWantUsage{
		{name: "App\\Alpha", token: "Alpha"},
	})
	if got := p2ssUsageTable(t, idx)[filePath]; !slices.Equal(got, oldWant) {
		t.Fatalf("precondition: initial usage rows = %v, want %v", got, oldWant)
	}

	scheduler := newPassScheduler()
	idx.scheduler = scheduler
	scheduler.holdPass2UntilSealed()
	scheduler.register(filePath, outcome.declared, outcome.deps, nil, false)

	if err := os.WriteFile(filePath, []byte(newSource), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", filePath, err)
	}
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat %s: %v", filePath, err)
	}
	entry, ok := idx.pass1Cache.get(filePath)
	if !ok {
		t.Fatalf("pass1Cache lost metadata for %s", filePath)
	}
	if info.ModTime().UnixNano() == entry.mtimeNs && info.Size() == entry.size {
		t.Fatalf("precondition: rewritten safe file stat matches Pass 1 cache")
	}

	scheduler.sealPass1()
	tasks, ok := scheduler.nextTaskBatch(pass2BatchMaxFiles)
	if !ok || len(tasks) != 1 {
		t.Fatalf("nextTaskBatch after seal = (%d tasks, %v), want 1", len(tasks), ok)
	}
	if tasks[0].file != filePath || tasks[0].generation != 1 || !tasks[0].bulk {
		t.Fatalf("unexpected first bulk task: file=%s generation=%d bulk=%v", tasks[0].file, tasks[0].generation, tasks[0].bulk)
	}

	idx.runPass2BulkTasks(tasks)

	scheduler.mu.Lock()
	generation := 0
	if f := scheduler.files[filePath]; f != nil {
		generation = f.generation
	}
	scheduler.mu.Unlock()
	if generation != 2 {
		t.Fatalf("changed safe file Pass 1 rerun did not register generation 2; generation=%d", generation)
	}

	rerunTasks, ok := scheduler.nextTaskBatch(pass2BatchMaxFiles)
	if !ok || len(rerunTasks) != 1 {
		t.Fatalf("nextTaskBatch for rerun generation = (%d tasks, %v), want 1", len(rerunTasks), ok)
	}
	if rerunTasks[0].file != filePath || rerunTasks[0].generation != 2 || rerunTasks[0].bulk {
		t.Fatalf("unexpected rerun task: file=%s generation=%d bulk=%v", rerunTasks[0].file, rerunTasks[0].generation, rerunTasks[0].bulk)
	}
	idx.runPass2Task(rerunTasks[0])

	freshWant := p2ssExpectedRows(t, newSource, []p2ssWantUsage{
		{name: "App\\Beta", token: "Beta"},
	})
	if got := p2ssUsageTable(t, idx)[filePath]; !slices.Equal(got, freshWant) {
		t.Errorf("usage rows after changed safe file rerun = %v, want fresh rows %v (must not keep stale Pass 1 rows)", got, freshWant)
	}
}

// TestPass2SafeSkipZeroUsageFastPathStillDeletesStaleRows keeps the existing
// evicted zero-usage fast path verified alongside the new safe-skip contract:
// metadata-only zero-usage entries must still delete stale rows.
func TestPass2SafeSkipZeroUsageFastPathStillDeletesStaleRows(t *testing.T) {
	dir := t.TempDir()
	filePath := writePHPFile(t, dir, "quiet.php", quietPHP)
	idx := newDirectIndexer(t, dir)
	indexRealFile(t, idx, filePath)
	seedUsage(t, idx, filePath, "App\\Stale")
	evictPass1Payload(t, idx, filePath)

	if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}
	after, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("zero-usage fast path left stale usage rows: %+v", after)
	}
}
