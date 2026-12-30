package indexer

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

const phpDocOnlyUsagePHP = `<?php
namespace App;
/** @var \App\A $a */
function f() {}
`

// indexRealFile runs Pass 1 through indexFile and flushes the batch so the
// file's symbols and cache metadata are committed.
func indexRealFile(t *testing.T, idx *Indexer, filePath string) {
	t.Helper()
	if _, err := idx.indexFile(filePath); err != nil {
		t.Fatalf("indexFile(%s): %v", filePath, err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch after %s: %v", filePath, err)
	}
}

// evictPass1Payload drops only the full Pass 1 payload for filePath, leaving
// its lightweight metadata entry in place, and verifies that cache state.
func evictPass1Payload(t *testing.T, idx *Indexer, filePath string) {
	t.Helper()
	if _, ok := idx.pass1Cache.get(filePath); !ok {
		t.Fatalf("pass1Cache has no metadata entry for %s before payload eviction", filePath)
	}
	idx.pass1Cache.mu.Lock()
	idx.pass1Cache.dropPayloadLocked(filePath)
	idx.pass1Cache.mu.Unlock()
	entry, ok := idx.pass1Cache.get(filePath)
	if !ok {
		t.Fatalf("pass1Cache lost metadata entry for %s after payload eviction", filePath)
	}
	if entry.hasPayload {
		t.Fatalf("pass1Cache payload for %s was not evicted", filePath)
	}
}

// TestEvictedZeroUsageFastPathSkipsReadAndDeletesStaleUsages pins the desired
// Pass 2 fast path for a file indexed by real Pass 1: when its full payload is
// evicted but the lightweight metadata still records a zero-usage file whose
// mtime+size match disk, Pass 2 must skip reading/parsing and still delete
// stale usage rows.
func TestEvictedZeroUsageFastPathSkipsReadAndDeletesStaleUsages(t *testing.T) {
	dir := t.TempDir()
	filePath := writePHPFile(t, dir, "quiet.php", quietPHP)

	idx := newDirectIndexer(t, dir)
	indexRealFile(t, idx, filePath)

	entry, ok := idx.pass1Cache.get(filePath)
	if !ok {
		t.Fatalf("Pass 1 did not cache metadata for %s", filePath)
	}
	if !entry.hasPayload {
		t.Fatalf("Pass 1 did not retain a payload for %s", filePath)
	}
	if containsUsageSymbol(entry.symbols) || containsUsageSymbol(entry.phpdocSymbols) {
		t.Fatalf("precondition: quiet file unexpectedly has usage symbols")
	}

	seedUsage(t, idx, filePath, "App\\Stale")
	evictPass1Payload(t, idx, filePath)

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
		t.Fatal("fileContentReader was called; evicted zero-usage metadata should skip reading")
	}

	after, err := idx.storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("stale usages were not deleted: %+v", after)
	}
}

// TestEvictedZeroUsageStatMismatchFallsBack ensures evicted zero-usage
// metadata is not trusted when the on-disk file's stat no longer matches.
func TestEvictedZeroUsageStatMismatchFallsBack(t *testing.T) {
	t.Run("changed content", func(t *testing.T) {
		dir := t.TempDir()
		idx := newDirectIndexer(t, dir)
		indexDeclaration(t, idx, dir)

		filePath := writePHPFile(t, dir, "caller.php", quietPHP)
		indexRealFile(t, idx, filePath)
		evictPass1Payload(t, idx, filePath)

		if err := os.WriteFile(filePath, []byte(callerPHP), 0o644); err != nil {
			t.Fatalf("replace %s: %v", filePath, err)
		}
		entry, ok := idx.pass1Cache.get(filePath)
		if !ok {
			t.Fatalf("pass1Cache lost metadata for %s", filePath)
		}
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat %s: %v", filePath, err)
		}
		if info.ModTime().UnixNano() == entry.mtimeNs && info.Size() == entry.size {
			t.Fatalf("precondition: on-disk metadata did not differ from cached metadata")
		}

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		names := usageNames(t, idx, filePath)
		if !containsName(names, "App\\A::doIt") {
			t.Fatalf("stat mismatch did not invalidate evicted zero-usage metadata; usages = %v", names)
		}
	})

	t.Run("same mtime different size", func(t *testing.T) {
		dir := t.TempDir()
		idx := newDirectIndexer(t, dir)
		indexDeclaration(t, idx, dir)

		filePath := writePHPFile(t, dir, "caller.php", quietPHP)
		indexRealFile(t, idx, filePath)
		entry, ok := idx.pass1Cache.get(filePath)
		if !ok {
			t.Fatalf("pass1Cache lost metadata for %s", filePath)
		}
		evictPass1Payload(t, idx, filePath)

		if err := os.WriteFile(filePath, []byte(callerPHP), 0o644); err != nil {
			t.Fatalf("replace %s: %v", filePath, err)
		}
		oldMtime := time.Unix(0, entry.mtimeNs)
		if err := os.Chtimes(filePath, oldMtime, oldMtime); err != nil {
			t.Fatalf("chtimes %s: %v", filePath, err)
		}
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat %s: %v", filePath, err)
		}
		if info.ModTime().UnixNano() != entry.mtimeNs {
			t.Fatalf("precondition: mtime changed (%d != %d)", info.ModTime().UnixNano(), entry.mtimeNs)
		}
		if info.Size() == entry.size {
			t.Fatalf("precondition: size did not change (%d)", info.Size())
		}

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		names := usageNames(t, idx, filePath)
		if !containsName(names, "App\\A::doIt") {
			t.Fatalf("size mismatch did not invalidate evicted zero-usage metadata; usages = %v", names)
		}
	})

	t.Run("same size stale mtime", func(t *testing.T) {
		dir := t.TempDir()
		idx := newDirectIndexer(t, dir)
		indexDeclaration(t, idx, dir)

		filePath := writePHPFile(t, dir, "caller.php", quietPHP)
		indexRealFile(t, idx, filePath)
		entry, ok := idx.pass1Cache.get(filePath)
		if !ok {
			t.Fatalf("pass1Cache lost metadata for %s", filePath)
		}
		evictPass1Payload(t, idx, filePath)

		paddedCaller := callerPHP + strings.Repeat(" ", len(quietPHP)-len(callerPHP))
		if len(paddedCaller) != len(quietPHP) {
			t.Fatalf("precondition: padded caller length %d != %d", len(paddedCaller), len(quietPHP))
		}
		if err := os.WriteFile(filePath, []byte(paddedCaller), 0o644); err != nil {
			t.Fatalf("replace %s: %v", filePath, err)
		}
		newMtime := time.Unix(0, entry.mtimeNs).Add(2 * time.Second)
		if err := os.Chtimes(filePath, newMtime, newMtime); err != nil {
			t.Fatalf("chtimes %s: %v", filePath, err)
		}
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat %s: %v", filePath, err)
		}
		if info.Size() != entry.size {
			t.Fatalf("precondition: size changed (%d != %d)", info.Size(), entry.size)
		}
		if info.ModTime().UnixNano() == entry.mtimeNs {
			t.Fatalf("precondition: mtime did not differ from cached metadata")
		}

		if err := idx.resolveFileUsages(filePath, nil, false, store.NewLookup(idx.storage)); err != nil {
			t.Fatalf("resolveFileUsages: %v", err)
		}
		names := usageNames(t, idx, filePath)
		if !containsName(names, "App\\A::doIt") {
			t.Fatalf("mtime mismatch did not invalidate evicted zero-usage metadata; usages = %v", names)
		}
	})
}

// TestEvictedZeroUsageHasContentMismatchFallsBack ensures Pass 2 cannot trust
// evicted zero-usage metadata when explicit content is supplied: content
// equality is unverifiable without the evicted payload, so the supplied
// content must be resolved.
func TestEvictedZeroUsageHasContentMismatchFallsBack(t *testing.T) {
	dir := t.TempDir()
	idx := newDirectIndexer(t, dir)
	indexDeclaration(t, idx, dir)

	filePath := writePHPFile(t, dir, "caller.php", quietPHP)
	indexRealFile(t, idx, filePath)
	evictPass1Payload(t, idx, filePath)

	readCalled := false
	idx.fileContentReader = func(string) ([]byte, error) {
		readCalled = true
		return nil, errors.New("supplied content must be used without reading")
	}
	t.Cleanup(func() { idx.fileContentReader = nil })

	if err := idx.resolveFileUsages(filePath, []byte(callerPHP), true, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}
	if readCalled {
		t.Fatal("fileContentReader was called; supplied content should be resolved directly")
	}
	names := usageNames(t, idx, filePath)
	if !containsName(names, "App\\A::doIt") {
		t.Fatalf("supplied content mismatch did not invalidate evicted zero-usage metadata; usages = %v", names)
	}
}

// TestEvictedZeroUsagePhpDocUsageNotSkipped ensures a file whose only usage
// comes from PHPDoc is not treated as zero-usage after payload eviction.
func TestEvictedZeroUsagePhpDocUsageNotSkipped(t *testing.T) {
	dir := t.TempDir()
	idx := newDirectIndexer(t, dir)
	indexDeclaration(t, idx, dir)

	docFile := writePHPFile(t, dir, "doc.php", phpDocOnlyUsagePHP)
	indexRealFile(t, idx, docFile)

	entry, ok := idx.pass1Cache.get(docFile)
	if !ok {
		t.Fatalf("Pass 1 did not cache metadata for %s", docFile)
	}
	if !containsUsageSymbol(entry.phpdocSymbols) {
		t.Fatalf("precondition: PHPDoc usage symbols were not extracted during Pass 1")
	}
	evictPass1Payload(t, idx, docFile)

	if err := idx.resolveFileUsages(docFile, nil, false, store.NewLookup(idx.storage)); err != nil {
		t.Fatalf("resolveFileUsages: %v", err)
	}
	names := usageNames(t, idx, docFile)
	if !containsName(names, "App\\A") {
		t.Fatalf("PHPDoc-only usage was skipped after payload eviction; usages = %v", names)
	}
}

// TestEvictedZeroUsageEvictionKeepsOnlyMetadata pins the existing eviction
// contract: payload fields are cleared while mtime/size metadata remains.
func TestEvictedZeroUsageEvictionKeepsOnlyMetadata(t *testing.T) {
	dir := t.TempDir()
	filePath := writePHPFile(t, dir, "quiet.php", quietPHP)

	idx := newDirectIndexer(t, dir)
	indexRealFile(t, idx, filePath)

	before, ok := idx.pass1Cache.get(filePath)
	if !ok {
		t.Fatalf("Pass 1 did not cache metadata for %s", filePath)
	}
	if !before.hasPayload {
		t.Fatalf("Pass 1 did not retain a payload for %s", filePath)
	}
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat %s: %v", filePath, err)
	}
	wantMtime := info.ModTime().UnixNano()
	wantSize := info.Size()
	if before.mtimeNs != wantMtime || before.size != wantSize {
		t.Fatalf("cached metadata = (%d, %d), want (%d, %d)", before.mtimeNs, before.size, wantMtime, wantSize)
	}

	evictPass1Payload(t, idx, filePath)

	after, ok := idx.pass1Cache.get(filePath)
	if !ok {
		t.Fatalf("pass1Cache lost metadata for %s", filePath)
	}
	if after.hasPayload {
		t.Fatalf("hasPayload = true after eviction")
	}
	if after.content != nil || after.symbols != nil || after.phpdocSymbols != nil || after.namespaceInfo != nil {
		t.Fatalf("payload fields were not cleared after eviction: content=%v symbols=%v phpdocSymbols=%v namespaceInfo=%v",
			after.content != nil, after.symbols != nil, after.phpdocSymbols != nil, after.namespaceInfo != nil)
	}
	if after.mtimeNs != wantMtime || after.size != wantSize {
		t.Fatalf("metadata changed after eviction: got (%d, %d), want (%d, %d)", after.mtimeNs, after.size, wantMtime, wantSize)
	}
}
