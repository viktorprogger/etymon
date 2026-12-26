package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// TestInvalidationLeadingBackslashDependencyReachesConsumer pins incremental
// invalidation for a consumer whose dependencies are written with a leading
// global namespace separator. file_deps must normalize those names at
// ingestion/read time so FilesDependingOnAny("App\\Foo") finds Caller.php and
// scheduling Foo.php re-resolves Caller.php's property usage.
func TestInvalidationLeadingBackslashDependencyReachesConsumer(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	fooPath := filepath.Join(dir, "Foo.php")
	callerPath := filepath.Join(dir, "Caller.php")

	fooSrc := `<?php
namespace App;
class Foo {
    public function run(): void {}
}
`
	fooWithValueSrc := `<?php
namespace App;
class Foo {
    public int $value = 0;
    public function run(): void {}
}
`
	callerSrc := `<?php
namespace App;
function touch(): void {
    $f = new \App\Foo();
    $f->value;
}
`

	writeFile(t, fooPath, fooSrc)
	writeFile(t, callerPath, callerSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	leadingBackslashInvalidationPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target token %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	leadingBackslashInvalidationUsageAt := func(filePath string, pos protocol.Position, token string) (store.UsageInfo, bool) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(filePath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(filePath), err)
		}
		wantLine := int(pos.Line) + 1 // stored lines are 1-based
		wantCol := int(pos.Character)
		for _, usage := range usages {
			if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
				usage.Line == wantLine && usage.Col == wantCol {
				if usage.EndLine != wantLine || usage.EndCol != wantCol+len(token) {
					t.Errorf("%s: usage at %d:%d has range end %d:%d, want %d:%d",
						filepath.Base(filePath), wantLine, wantCol, usage.EndLine, usage.EndCol, wantLine, wantCol+len(token))
				}
				return usage, true
			}
		}
		return store.UsageInfo{}, false
	}

	leadingBackslashInvalidationDeps := func(filePath string) []string {
		t.Helper()
		deps, err := idx.FileDependencies(filePath)
		if err != nil {
			t.Fatalf("FileDependencies(%s) failed: %v", filepath.Base(filePath), err)
		}
		return deps
	}

	leadingBackslashInvalidationContainsFile := func(paths []string, want string) bool {
		for _, path := range paths {
			if filepath.Clean(path) == filepath.Clean(want) {
				return true
			}
		}
		return false
	}

	// Setup: Foo has no $value property, so Caller's $f->value usage stays bare.
	valuePos := leadingBackslashInvalidationPos(callerSrc, "$f->value", "value", 1)
	initialUsage, ok := leadingBackslashInvalidationUsageAt(callerPath, valuePos, "value")
	if !ok || initialUsage.SymbolName != "value" {
		t.Fatalf("setup: expected Caller $f->value usage to stay bare %q, got %+v (ok=%v)", "value", initialUsage, ok)
	}

	// Contract 1: the normalized owner name must find the leading-backslash
	// consumer through the dependency graph.
	dependents, err := idx.FilesDependingOnAny([]string{"App\\Foo"})
	if err != nil {
		t.Fatalf("FilesDependingOnAny(App\\Foo) failed: %v", err)
	}
	if !leadingBackslashInvalidationContainsFile(dependents, callerPath) {
		t.Errorf("FilesDependingOnAny(App\\Foo) = %v, want Caller.php %s; stored Caller deps = %v",
			dependents, callerPath, leadingBackslashInvalidationDeps(callerPath))
	}

	// Contract 2: adding the property to Foo and invalidating only Foo.php must
	// cascade to Caller and rewrite its usage to the canonical property symbol.
	writeFile(t, fooPath, fooWithValueSrc)
	ts.invalidator.Schedule(fooPath, false)
	ts.reindexQueue.Wait()

	resolvedUsage, ok := leadingBackslashInvalidationUsageAt(callerPath, valuePos, "value")
	if !ok {
		t.Errorf("after Foo property added: missing Caller $f->value usage at %d:%d; stored Caller deps = %v",
			int(valuePos.Line)+1, int(valuePos.Character), leadingBackslashInvalidationDeps(callerPath))
	} else if resolvedUsage.SymbolName != "App\\Foo::$value" {
		t.Errorf("after Foo property added: Caller $f->value usage = %+v, want symbol %q; stored Caller deps = %v",
			resolvedUsage, "App\\Foo::$value", leadingBackslashInvalidationDeps(callerPath))
	}

	usagesAfterAdd, err := idx.FindUsagesByFile(callerPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile(Caller.php) after add failed: %v", err)
	}
	for _, usage := range usagesAfterAdd {
		if usage.SymbolName == "value" && usage.Line == int(valuePos.Line)+1 && usage.Col == int(valuePos.Character) {
			t.Errorf("after Foo property added: stale bare %q usage remains at Caller.php %d:%d: %+v",
				"value", usage.Line, usage.Col, usagesAfterAdd)
		}
	}

	// Contract 3: removing the property again must also cascade and leave no
	// stale canonical member usage behind.
	writeFile(t, fooPath, fooSrc)
	ts.invalidator.Schedule(fooPath, false)
	ts.reindexQueue.Wait()

	revertedUsage, ok := leadingBackslashInvalidationUsageAt(callerPath, valuePos, "value")
	if !ok {
		t.Errorf("after Foo property removed: missing Caller $f->value usage at %d:%d; stored Caller deps = %v",
			int(valuePos.Line)+1, int(valuePos.Character), leadingBackslashInvalidationDeps(callerPath))
	} else if revertedUsage.SymbolName != "value" {
		t.Errorf("after Foo property removed: Caller $f->value usage = %+v, want bare symbol %q; stored Caller deps = %v",
			revertedUsage, "value", leadingBackslashInvalidationDeps(callerPath))
	}

	usagesAfterRemove, err := idx.FindUsagesByFile(callerPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile(Caller.php) after removal failed: %v", err)
	}
	for _, usage := range usagesAfterRemove {
		if usage.SymbolName == "App\\Foo::$value" {
			t.Errorf("after Foo property removed: stale canonical usage remains in Caller.php: %+v", usagesAfterRemove)
		}
	}
}
