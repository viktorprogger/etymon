package indexer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

const quietPHP = `<?php
namespace App;
class Quiet {
    public function ping(): void {}
}
`

const callerPHP = `<?php
namespace App;
function run(A $a): void {
    $a->doIt();
}
`

const declarationPHP = `<?php
namespace App;
class A {
    public function doIt(): void {}
}
`

// newDirectIndexer builds an indexer without Start so tests can exercise the
// Pass 2 contract directly. Stop closes the storage in cleanup.
func newDirectIndexer(t *testing.T, dir string) *Indexer {
	t.Helper()
	idx, err := NewIndexer(IndexerConfig{
		RootPath: dir,
		DBPath:   filepath.Join(dir, "test.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	return idx
}

// buildPass1CacheEntry mirrors the Pass 1 payload: extracted symbols with
// local resolution, plus PHPDoc usage symbols tagged with the file path.
func buildPass1CacheEntry(t *testing.T, filePath string, content []byte) pass1CacheEntry {
	t.Helper()
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat %s: %v", filePath, err)
	}
	doc, err := analysis.Parse(context.Background(), content, filePath)
	if err != nil {
		t.Fatalf("parse %s: %v", filePath, err)
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols %s: %v", filePath, err)
	}
	symbols, _ = analysis.ResolveLocalUsageTypesWithDeps(doc, symbols)
	phpdocSymbols := analysis.ExtractPhpDocUsageSymbols(doc)
	for i := range phpdocSymbols {
		phpdocSymbols[i].FilePath = filePath
	}
	return pass1CacheEntry{
		mtimeNs:       info.ModTime().UnixNano(),
		size:          info.Size(),
		hasPayload:    true,
		content:       content,
		symbols:       symbols,
		phpdocSymbols: phpdocSymbols,
	}
}

// indexDeclaration persists a real declaration file so usages can resolve
// against the stored index without running the full scan.
func indexDeclaration(t *testing.T, idx *Indexer, dir string) string {
	t.Helper()
	path := writePHPFile(t, dir, "A.php", declarationPHP)
	if _, err := idx.indexFile(path); err != nil {
		t.Fatalf("indexFile(%s): %v", path, err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}
	return path
}

func seedUsage(t *testing.T, idx *Indexer, filePath, name string) {
	t.Helper()
	err := idx.storage.ReplaceFileUsages(filePath, []analysis.Symbol{{
		Name: name,
		Kind: analysis.SymbolKindUsage,
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: 0, Column: 0},
			EndPoint:   analysis.Point{Row: 0, Column: 5},
		},
	}})
	if err != nil {
		t.Fatalf("seed usage: %v", err)
	}
}

// TestCachedZeroUsageFileDeletesStaleUsages characterizes the existing Pass 2
// contract: a cache-valid file whose cached symbols contain no usage still
// replaces its usage rows, deleting stale ones.
func TestCachedZeroUsageFileDeletesStaleUsages(t *testing.T) {
	dir := t.TempDir()
	filePath := writePHPFile(t, dir, "quiet.php", quietPHP)
	content := []byte(quietPHP)

	idx := newDirectIndexer(t, dir)
	idx.pass1Cache.put(filePath, buildPass1CacheEntry(t, filePath, content))
	seedUsage(t, idx, filePath, "App\\Stale")

	before, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile before: %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("precondition: stale usage rows = %d, want 1", len(before))
	}

	if err := idx.resolveFileUsages(filePath, content, true, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}

	after, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("stale usages were not deleted: %+v", after)
	}
}

// TestCachedZeroUsageFastPathSkipsReadAndDeletesStaleUsages positively pins the
// fast path: a cache-valid zero-usage file whose disk mtime+size still match is
// not read or parsed, yet its stale usage rows are still deleted.
func TestCachedZeroUsageFastPathSkipsReadAndDeletesStaleUsages(t *testing.T) {
	dir := t.TempDir()
	filePath := writePHPFile(t, dir, "quiet.php", quietPHP)

	idx := newDirectIndexer(t, dir)
	idx.pass1Cache.put(filePath, buildPass1CacheEntry(t, filePath, []byte(quietPHP)))
	seedUsage(t, idx, filePath, "App\\Stale")

	before, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile before: %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("precondition: stale usage rows = %d, want 1", len(before))
	}

	readCalled := false
	idx.fileContentReader = func(string) ([]byte, error) {
		readCalled = true
		return nil, errors.New("fast path must not read the file")
	}
	t.Cleanup(func() { idx.fileContentReader = nil })

	if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}
	if readCalled {
		t.Fatal("fileContentReader was called; cache-valid zero-usage file should skip reading")
	}

	after, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("stale usages were not deleted: %+v", after)
	}
}

// TestCachedPhpDocUsageResolvesOnStart protects inclusion of cached
// phpdocSymbols in the future fast-path decision: a PHPDoc-only usage must
// still resolve and be stored during the initial index.
func TestCachedPhpDocUsageResolvesOnStart(t *testing.T) {
	dir := t.TempDir()
	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {}
`)
	docFile := writePHPFile(t, dir, "doc.php", `<?php
namespace App;
/** @var \App\A $a */
function f() {}
`)

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       dir,
		WorkspaceRoots: []string{dir},
		DBPath:         filepath.Join(dir, "test.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	names := usageNames(t, idx, docFile)
	if !containsName(names, "App\\A") {
		t.Fatalf("PHPDoc-only usage was not stored; usages = %v", names)
	}
}

// TestCachedCodeUsageStillResolves ensures a cached code usage is not skipped:
// the cached symbols already contain a usage and Pass 2 must still resolve and
// store it.
func TestCachedCodeUsageStillResolves(t *testing.T) {
	dir := t.TempDir()
	idx := newDirectIndexer(t, dir)
	indexDeclaration(t, idx, dir)

	filePath := writePHPFile(t, dir, "caller.php", callerPHP)
	content := []byte(callerPHP)
	idx.pass1Cache.put(filePath, buildPass1CacheEntry(t, filePath, content))

	if err := idx.resolveFileUsages(filePath, content, true, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}

	names := usageNames(t, idx, filePath)
	if !containsName(names, "App\\A::doIt") {
		t.Fatalf("cached code usage was not resolved and stored; usages = %v", names)
	}
}

// TestCacheMissResolvesUsage ensures an empty cache always takes the full
// extract/resolve path.
func TestCacheMissResolvesUsage(t *testing.T) {
	dir := t.TempDir()
	idx := newDirectIndexer(t, dir)
	indexDeclaration(t, idx, dir)

	filePath := writePHPFile(t, dir, "caller.php", callerPHP)
	if err := idx.resolveFileUsages(filePath, []byte(callerPHP), true, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}

	names := usageNames(t, idx, filePath)
	if !containsName(names, "App\\A::doIt") {
		t.Fatalf("usage from cache miss was not stored; usages = %v", names)
	}
}

// TestContentMismatchInvalidatesZeroUsageCache ensures a cached zero-usage
// entry is not reused when the supplied content differs and contains a usage.
func TestContentMismatchInvalidatesZeroUsageCache(t *testing.T) {
	dir := t.TempDir()
	idx := newDirectIndexer(t, dir)
	indexDeclaration(t, idx, dir)

	filePath := writePHPFile(t, dir, "caller.php", quietPHP)
	// Cache the zero-usage payload for this path, then hand Pass 2 different
	// content that does contain a resolvable usage.
	idx.pass1Cache.put(filePath, buildPass1CacheEntry(t, filePath, []byte(quietPHP)))

	if err := idx.resolveFileUsages(filePath, []byte(callerPHP), true, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}

	names := usageNames(t, idx, filePath)
	if !containsName(names, "App\\A::doIt") {
		t.Fatalf("mismatched content did not invalidate the zero-usage cache; usages = %v", names)
	}
}

// TestStatMismatchInvalidatesZeroUsageCache ensures a cached zero-usage entry
// is not reused when the file on disk changed. Both size and mtime mismatches
// are covered deterministically.
func TestStatMismatchInvalidatesZeroUsageCache(t *testing.T) {
	t.Run("size", func(t *testing.T) {
		dir := t.TempDir()
		idx := newDirectIndexer(t, dir)
		indexDeclaration(t, idx, dir)

		filePath := writePHPFile(t, dir, "caller.php", callerPHP)
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		entry := buildPass1CacheEntry(t, filePath, []byte(quietPHP))
		// Same mtime, different size: only the size check can notice the change.
		entry.mtimeNs = info.ModTime().UnixNano()
		entry.size = info.Size() + 1
		idx.pass1Cache.put(filePath, entry)

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}

		names := usageNames(t, idx, filePath)
		if !containsName(names, "App\\A::doIt") {
			t.Fatalf("size mismatch did not invalidate the zero-usage cache; usages = %v", names)
		}
	})

	t.Run("mtime", func(t *testing.T) {
		dir := t.TempDir()
		idx := newDirectIndexer(t, dir)
		indexDeclaration(t, idx, dir)

		filePath := writePHPFile(t, dir, "caller.php", callerPHP)
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		entry := buildPass1CacheEntry(t, filePath, []byte(quietPHP))
		// Same size, stale mtime: only the mtime check can notice the change.
		entry.size = info.Size()
		old := time.Unix(1_600_000_000, 0)
		if err := os.Chtimes(filePath, old, old); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
		entry.mtimeNs = info.ModTime().UnixNano()
		idx.pass1Cache.put(filePath, entry)

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}

		names := usageNames(t, idx, filePath)
		if !containsName(names, "App\\A::doIt") {
			t.Fatalf("mtime mismatch did not invalidate the zero-usage cache; usages = %v", names)
		}
	})
}
