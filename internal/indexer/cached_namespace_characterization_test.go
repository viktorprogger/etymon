package indexer

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// Exp10 characterization: Pass 2 must resolve usages with the namespace/alias
// context that belongs to the content actually being indexed. A cache-valid
// payload may reuse Pass 1 context, but a content mismatch must re-extract from
// the new content and must never apply stale namespace/import information.

const exp10NewTargetPHP = `<?php
namespace NewNs;
class Target { public function hit(): void {} }
`

const exp10OldTargetPHP = `<?php
namespace OldNs;
class Target { public function hit(): void {} }
`

const exp10NewAliasCallerPHP = `<?php
namespace NewNs;
use NewNs\Target as Alias;
function f(Alias $a): void { $a->hit(); }
`

const exp10OldAliasCallerPHP = `<?php
namespace OldNs;
use OldNs\Target as Alias;
function f(Alias $a): void { $a->hit(); }
`

// exp10BuildPass1CacheEntry mirrors real Pass 1 extraction for the Exp10
// fixtures: symbols are extracted (which populates the document namespace
// cache), locally resolved, and the cached NamespaceInfo is carried into the
// payload so cache-valid Pass 2 reuses it exactly like production does.
func exp10BuildPass1CacheEntry(t *testing.T, filePath string, content []byte) pass1CacheEntry {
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
	namespaceInfo := analysis.CachedNamespaceInfo(doc)
	if namespaceInfo == nil {
		t.Fatalf("ExtractSymbols did not populate the document namespace cache for %s", filePath)
	}
	return pass1CacheEntry{
		mtimeNs:       info.ModTime().UnixNano(),
		size:          info.Size(),
		hasPayload:    true,
		content:       content,
		symbols:       symbols,
		phpdocSymbols: phpdocSymbols,
		namespaceInfo: namespaceInfo,
	}
}

// exp10IndexPHP indexes one fixture file through the normal Pass 1 batch path.
func exp10IndexPHP(t *testing.T, idx *Indexer, dir, name, src string) string {
	t.Helper()
	path := writePHPFile(t, dir, name, src)
	if _, err := idx.indexFile(path); err != nil {
		t.Fatalf("indexFile(%s): %v", path, err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}
	return path
}

// exp10SetupNamespaceTargets indexes both candidate target classes so a wrong
// namespace or alias binding would resolve instead of staying unresolved.
func exp10SetupNamespaceTargets(t *testing.T, dir string) *Indexer {
	t.Helper()
	idx := newDirectIndexer(t, dir)
	exp10IndexPHP(t, idx, dir, "NewTarget.php", exp10NewTargetPHP)
	exp10IndexPHP(t, idx, dir, "OldTarget.php", exp10OldTargetPHP)
	return idx
}

// exp10AssertNamespaceAliasResolution requires the NewNs binding and rejects
// any stale OldNs binding or raw alias binding. Unresolved names are allowed.
func exp10AssertNamespaceAliasResolution(t *testing.T, names []string) {
	t.Helper()
	if !containsName(names, "NewNs\\Target::hit") {
		t.Fatalf("usage was not resolved through NewNs alias; usages = %v", names)
	}
	for _, name := range names {
		for _, forbidden := range []string{"OldNs\\Target", "Alias", "NewNs\\Alias"} {
			if name == forbidden || strings.HasPrefix(name, forbidden+"::") {
				t.Fatalf("wrong namespace/alias binding %q; usages = %v", name, names)
			}
		}
	}
}

// TestExp10CachedNamespaceAliasResolvesAcrossPass2 pins both cache-valid Pass 2
// entry points: explicit content (hasContent=true) and stat-valid content
// (hasContent=false, no re-read).
func TestExp10CachedNamespaceAliasResolvesAcrossPass2(t *testing.T) {
	t.Run("hasContent true", func(t *testing.T) {
		dir := t.TempDir()
		idx := exp10SetupNamespaceTargets(t, dir)
		filePath := writePHPFile(t, dir, "caller.php", exp10NewAliasCallerPHP)
		content := []byte(exp10NewAliasCallerPHP)
		idx.pass1Cache.put(filePath, exp10BuildPass1CacheEntry(t, filePath, content))

		if err := idx.resolveFileUsages(filePath, content, true, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		exp10AssertNamespaceAliasResolution(t, usageNames(t, idx, filePath))
	})

	t.Run("stat-valid hasContent false", func(t *testing.T) {
		dir := t.TempDir()
		idx := exp10SetupNamespaceTargets(t, dir)
		filePath := writePHPFile(t, dir, "caller.php", exp10NewAliasCallerPHP)
		idx.pass1Cache.put(filePath, exp10BuildPass1CacheEntry(t, filePath, []byte(exp10NewAliasCallerPHP)))

		readCalled := false
		idx.fileContentReader = func(string) ([]byte, error) {
			readCalled = true
			return nil, errors.New("cache-valid content must not be read again")
		}
		t.Cleanup(func() { idx.fileContentReader = nil })

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		if readCalled {
			t.Fatalf("fileContentReader was called for a stat-valid cache entry")
		}
		exp10AssertNamespaceAliasResolution(t, usageNames(t, idx, filePath))
	})
}

// TestExp10ContentMismatchReextractsNamespaceAlias pins that changed content
// invalidates the cached payload: the new namespace/import must drive Pass 2 and
// the old namespace/alias binding must not appear in the stored usages.
func TestExp10ContentMismatchReextractsNamespaceAlias(t *testing.T) {
	t.Run("hasContent true uses new content", func(t *testing.T) {
		dir := t.TempDir()
		idx := exp10SetupNamespaceTargets(t, dir)
		// Disk still holds the old content; Pass 2 is handed different content.
		filePath := writePHPFile(t, dir, "caller.php", exp10OldAliasCallerPHP)
		idx.pass1Cache.put(filePath, exp10BuildPass1CacheEntry(t, filePath, []byte(exp10OldAliasCallerPHP)))

		if err := idx.resolveFileUsages(filePath, []byte(exp10NewAliasCallerPHP), true, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		exp10AssertNamespaceAliasResolution(t, usageNames(t, idx, filePath))
	})

	t.Run("stat mismatch reads new content", func(t *testing.T) {
		dir := t.TempDir()
		idx := exp10SetupNamespaceTargets(t, dir)
		// Disk holds the new content while the cache entry carries old content
		// and a stat that no longer matches, forcing a re-read and re-extract.
		filePath := writePHPFile(t, dir, "caller.php", exp10NewAliasCallerPHP)
		entry := exp10BuildPass1CacheEntry(t, filePath, []byte(exp10OldAliasCallerPHP))
		entry.size++
		idx.pass1Cache.put(filePath, entry)

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		exp10AssertNamespaceAliasResolution(t, usageNames(t, idx, filePath))
	})
}
