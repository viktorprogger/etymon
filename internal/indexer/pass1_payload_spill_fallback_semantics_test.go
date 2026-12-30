package indexer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// Cycle 8 amendment regression: on the CRM corpus the pre-Cycle-8 in-memory
// cached-payload path and the pre-Cycle-8 evicted-entry fallback path are not
// semantically equivalent. Pass 1 local resolution has no cross-file lookup,
// so it can lock a member usage onto a same-document declaration; the Pass 2
// cached path keeps that name when the real lookup later finds an ambiguous
// union, while the evicted fallback re-extracts the raw symbols and leaves the
// bare member name unresolved. Spilled payload reuse must reproduce the
// fallback path, not the cached path.
//
// The compact fixture mirrors both observed corpus patterns:
//   - vimeo/psalm MutableUnion.php: `$old_type->getBuilder()` with a
//     `Union|MutableUnion` parameter;
//   - league/uri Uri.php: `$uri` after conditional `self::tryNew($uri)` and
//     `$base = $this; $base->withFragment(...)`.
//
// The two declarations live in other files of the fixture project, so Pass 1
// local resolution sees only the same-document method while Pass 2 lookup sees
// both unrelated declarations and cannot collapse the ambiguous union.

const c8FallbackUnionDeclPHP = `<?php
namespace Fixture\Fallback;
final class UnionDecl {
    public function getBuilder(): MutableUnionDecl { return new MutableUnionDecl(); }
}
`

const c8FallbackMutableUnionDeclPHP = `<?php
namespace Fixture\Fallback;
final class MutableUnionDecl {
    public function getBuilder(): self { return $this; }
    public function substitute(UnionDecl|MutableUnionDecl $old_type, UnionDecl|MutableUnionDecl|null $new_type = null): self {
        $old_type = $old_type->getBuilder();
        if ($new_type) {
            $new_type = $new_type->getBuilder();
        }
        return $this;
    }
}
`

const c8FallbackExtDeclPHP = `<?php
namespace Fixture\Fallback;
final class ExtDecl {
    public function withFragment(string|null $fragment): static { return $this; }
}
`

const c8FallbackLocalUriDeclPHP = `<?php
namespace Fixture\Fallback;
final class LocalUriDecl {
    public function withFragment(string|null $fragment): static { return $this; }
    public function normalize(): static { return $this; }
    public function toString(): string { return ''; }
    public static function tryNew(string $uri = ''): ?self { return null; }
    public function equals(LocalUriDecl|ExtDecl|string $uri): bool {
        if (!$uri instanceof LocalUriDecl && !$uri instanceof ExtDecl) {
            $uri = self::tryNew($uri);
        }
        if (null === $uri) {
            return false;
        }
        $base = $this;
        if (true) {
            $uri = $uri->withFragment(null);
            $base = $base->withFragment(null);
        }
        return $base->normalize()->toString() === '';
    }
}
`

type c8FallbackFixtureFile struct {
	name   string
	source string
	// callExpr and fallbackName identify the ambiguous member call whose
	// semantics differ: cachedName is produced by the in-memory cached path,
	// while fallbackName is produced by re-extracting raw symbols in Pass 2.
	calls []c8FallbackCallExpectation
}

type c8FallbackCallExpectation struct {
	callExpr     string
	cachedName   string
	fallbackName string
}

var c8FallbackFixtureFiles = []c8FallbackFixtureFile{
	{
		name:   "UnionDecl.php",
		source: c8FallbackUnionDeclPHP,
	},
	{
		name:   "ExtDecl.php",
		source: c8FallbackExtDeclPHP,
	},
	{
		name:   "MutableUnionDecl.php",
		source: c8FallbackMutableUnionDeclPHP,
		calls: []c8FallbackCallExpectation{
			{
				callExpr:     "$old_type->getBuilder",
				cachedName:   `Fixture\Fallback\MutableUnionDecl::getBuilder`,
				fallbackName: "getBuilder",
			},
			{
				callExpr:     "$new_type->getBuilder",
				cachedName:   `Fixture\Fallback\MutableUnionDecl::getBuilder`,
				fallbackName: "getBuilder",
			},
		},
	},
	{
		name:   "LocalUriDecl.php",
		source: c8FallbackLocalUriDeclPHP,
		calls: []c8FallbackCallExpectation{
			{
				callExpr:     "$uri->withFragment",
				cachedName:   `Fixture\Fallback\LocalUriDecl::withFragment`,
				fallbackName: "withFragment",
			},
		},
	},
}

// c8FallbackCallRow returns the exact persisted usage row string for the member
// name token of a unique call expression such as `$uri->withFragment`.
func c8FallbackCallRow(t *testing.T, source, callExpr, symbolName string) string {
	t.Helper()
	idx := strings.Index(source, callExpr)
	if idx < 0 {
		t.Fatalf("call expression %q not found in fixture source:\n%s", callExpr, source)
	}
	if strings.Index(source[idx+len(callExpr):], callExpr) >= 0 {
		t.Fatalf("call expression %q is not unique in fixture source:\n%s", callExpr, source)
	}
	sep := strings.LastIndex(callExpr, "->")
	if sep < 0 {
		t.Fatalf("call expression %q has no member operator", callExpr)
	}
	member := callExpr[sep+2:]
	start := idx + sep + 2
	lineStart := strings.LastIndex(source[:start], "\n") + 1
	row := strings.Count(source[:start], "\n") + 1
	col := start - lineStart
	return fmt.Sprintf("%s@%d:%d-%d:%d", symbolName, row, col, row, col+len(member))
}

// c8FallbackReferenceRows reproduces the pre-Cycle-8 evicted-entry Pass 2
// fallback directly on a fresh document: Parse, ExtractSymbols,
// ExtractPhpDocUsageSymbols, then ResolveUsageTypesWithNamespaceInfo and
// ResolveFunctionCallUsages with a nil namespace override, using the index
// lookup built from the fixture declarations.
func c8FallbackReferenceRows(t *testing.T, idx *Indexer, filePath, source string) []string {
	t.Helper()
	doc, err := analysis.Parse(context.Background(), []byte(source), filePath)
	if err != nil {
		t.Fatalf("reference Parse(%s): %v", filePath, err)
	}
	defer func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	}()

	rawSymbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("reference ExtractSymbols(%s): %v", filePath, err)
	}
	rawSymbols = append([]analysis.Symbol(nil), rawSymbols...)
	phpdocSymbols := analysis.ExtractPhpDocUsageSymbols(doc)

	lookup := store.NewLookup(idx.storage)
	resolved := analysis.ResolveUsageTypesWithNamespaceInfo(doc, rawSymbols, lookup, nil)
	resolved = analysis.ResolveFunctionCallUsages(doc, resolved, lookup, nil)
	phpdocSymbols = analysis.ResolvePhpDocFunctionUsageSymbols(phpdocSymbols, lookup)

	seen := make(map[string]bool)
	rows := make([]string, 0)
	add := func(symbol analysis.Symbol) {
		if symbol.Kind != analysis.SymbolKindUsage {
			return
		}
		row := fmt.Sprintf("%s@%d:%d-%d:%d",
			symbol.Name,
			symbol.Range.StartPoint.Row+1,
			symbol.Range.StartPoint.Column,
			symbol.Range.EndPoint.Row+1,
			symbol.Range.EndPoint.Column,
		)
		if seen[row] {
			return
		}
		seen[row] = true
		rows = append(rows, row)
	}
	for _, symbol := range resolved {
		add(symbol)
	}
	for _, symbol := range phpdocSymbols {
		symbol.FilePath = filePath
		add(symbol)
	}
	slices.Sort(rows)
	return rows
}

func c8FallbackParseRuns(t *testing.T, base, project string, files []c8FallbackFixtureFile) (map[string][]string, map[string][]string, map[string]int, *Indexer) {
	t.Helper()

	run := func(label string, maxPayloads int) (map[string][]string, map[string]int, *Indexer) {
		t.Helper()
		idx := c8SpillNewAuditedIndexer(t, project, filepath.Join(base, label+".db"), maxPayloads)
		reads := &c8SpillReadCounter{}
		idx.fileContentReader = reads.read
		if err := idx.Start(); err != nil {
			t.Fatalf("%s Start: %v", label, err)
		}
		idx.WaitForReady()
		table := c8SpillUsageTable(t, idx)
		rowsByFile := make(map[string][]string, len(files))
		readsByFile := make(map[string]int, len(files))
		for _, file := range files {
			path := filepath.Join(project, file.name)
			rowsByFile[file.name] = table[path]
			readsByFile[file.name] = reads.count(path)
		}
		return rowsByFile, readsByFile, idx
	}

	cachedRows, _, _ := run("cached", pass1PayloadCacheLimit)
	spillRows, spillReads, spillIdx := run("spill", 0)
	return cachedRows, spillRows, spillReads, spillIdx
}

// TestCycle8SpillMatchesEvictedEntryFallbackSemantics pins the amended spill
// contract: the fixture must first be shown to differ between the in-memory
// payload cache and the evicted-entry fallback, then the forced-spill path must
// match the fallback reference exactly and the cached path must not match.
func TestCycle8SpillMatchesEvictedEntryFallbackSemantics(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	for _, file := range c8FallbackFixtureFiles {
		writePHPFile(t, project, file.name, file.source)
	}

	// Isolate TMPDIR after creating the project root so spill temp files never
	// leak into the project or global temp dir.
	c8SpillIsolateTempDir(t)

	cachedRows, spillRows, spillReads, spillIdx := c8FallbackParseRuns(t, base, project, c8FallbackFixtureFiles)

	for _, file := range c8FallbackFixtureFiles {
		if len(file.calls) == 0 {
			continue
		}
		path := filepath.Join(project, file.name)
		referenceRows := c8FallbackReferenceRows(t, spillIdx, path, file.source)

		// Precondition: the fixture must distinguish the two old semantics.
		if slices.Equal(cachedRows[file.name], referenceRows) {
			t.Fatalf("fixture %s does not distinguish in-memory cached-path semantics from evicted-entry fallback semantics:\n  cached:    %v\n  reference: %v",
				file.name, cachedRows[file.name], referenceRows)
		}

		for _, call := range file.calls {
			cachedRow := c8FallbackCallRow(t, file.source, call.callExpr, call.cachedName)
			fallbackRow := c8FallbackCallRow(t, file.source, call.callExpr, call.fallbackName)

			if !slices.Contains(cachedRows[file.name], cachedRow) {
				t.Errorf("%s cached-path rows missing over-resolved %q for %s\n  want row: %s\n  rows: %v",
					file.name, call.cachedName, call.callExpr, cachedRow, cachedRows[file.name])
			}
			if slices.Contains(cachedRows[file.name], fallbackRow) {
				t.Errorf("%s cached-path rows unexpectedly contain fallback row %s for %s; fixture does not separate the semantics\n  rows: %v",
					file.name, fallbackRow, call.callExpr, cachedRows[file.name])
			}
			if !slices.Contains(referenceRows, fallbackRow) {
				t.Errorf("%s fallback reference rows missing %s for %s\n  want row: %s\n  rows: %v",
					file.name, call.fallbackName, call.callExpr, fallbackRow, referenceRows)
			}
			if slices.Contains(referenceRows, cachedRow) {
				t.Errorf("%s fallback reference rows unexpectedly contain cached row %s for %s\n  rows: %v",
					file.name, cachedRow, call.callExpr, referenceRows)
			}
			if !slices.Contains(spillRows[file.name], fallbackRow) {
				t.Errorf("%s forced-spill rows missing fallback row %s for %s; spill must mimic evicted-entry fallback semantics\n  rows: %v",
					file.name, fallbackRow, call.callExpr, spillRows[file.name])
			}
			if slices.Contains(spillRows[file.name], cachedRow) {
				t.Errorf("%s forced-spill rows contain cached-path row %s for %s; spill must not reuse post-local-resolution cached symbols\n  rows: %v",
					file.name, cachedRow, call.callExpr, spillRows[file.name])
			}
		}

		if !slices.Equal(spillRows[file.name], referenceRows) {
			t.Errorf("%s forced-spill rows differ from evicted-entry fallback reference:\n  spill:     %v\n  reference: %v",
				file.name, spillRows[file.name], referenceRows)
		}
		if slices.Equal(spillRows[file.name], cachedRows[file.name]) {
			t.Errorf("%s forced-spill rows unexpectedly match in-memory cached-path rows:\n  cached: %v",
				file.name, cachedRows[file.name])
		}
		if got := spillReads[file.name]; got != 1 {
			t.Errorf("%s forced-spill reads = %d, want 1 (Pass 1 only; the spill path must reuse the spilled payload rather than fall back to a second source read)", file.name, got)
		}
	}
}
