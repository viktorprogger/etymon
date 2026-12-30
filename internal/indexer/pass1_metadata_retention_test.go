package indexer

import (
	"fmt"
	"testing"
)

// cycle9MetadataPath and cycle9MetadataEntry describe lightweight Pass 1 cache
// entries that retain only the metadata needed for change detection and the
// Pass 2 zero-usage/safe-skip fast paths (no full payload, content or symbols).
func cycle9MetadataPath(n int) string {
	return fmt.Sprintf("/virtual/cycle9/file_%05d.php", n)
}

func cycle9MetadataEntry(n int) pass1CacheEntry {
	return pass1CacheEntry{
		mtimeNs:    int64(1_700_000_000_000_000_000 + int64(n)),
		size:       int64(256 + n),
		usageKnown: true,
		hasUsages:  n%2 == 0,
	}
}

func cycle9AssertMetadataIntact(t *testing.T, cache *pass1ResultCache, path string, want pass1CacheEntry) {
	t.Helper()

	got, ok := cache.get(path)
	if !ok {
		t.Fatalf("Pass 1 metadata entry %s evicted; want retained (pass1CacheLimit=%d)", path, pass1CacheLimit)
	}
	if got.mtimeNs != want.mtimeNs || got.size != want.size ||
		got.usageKnown != want.usageKnown || got.hasUsages != want.hasUsages {
		t.Fatalf("Pass 1 metadata entry %s changed: got {mtimeNs:%d size:%d usageKnown:%t hasUsages:%t}, want {mtimeNs:%d size:%d usageKnown:%t hasUsages:%t}",
			path,
			got.mtimeNs, got.size, got.usageKnown, got.hasUsages,
			want.mtimeNs, want.size, want.usageKnown, want.hasUsages)
	}
	if got.hasPayload || got.content != nil || got.symbols != nil || got.phpdocSymbols != nil {
		t.Fatalf("Pass 1 metadata entry %s unexpectedly retained a full payload", path)
	}
}

// Cycle 9: the lightweight Pass 1 metadata FIFO must retain entries across an
// initial corpus larger than the old 10,000-entry cap so Pass 2 safe-skip,
// zero-usage and spill fast paths still find them. Full Pass 1 payload
// retention stays bounded separately by pass1PayloadCacheLimit.
func TestPass1MetadataRetentionBeyondOldCapacity(t *testing.T) {
	const oldMetadataCapacity = 10_000
	// 10,001 metadata-only entries exceed the old 10,000-entry FIFO cap.
	const inserted = oldMetadataCapacity + 1

	cache := newPass1ResultCache(pass1CacheLimit)
	for n := 0; n < inserted; n++ {
		cache.put(cycle9MetadataPath(n), cycle9MetadataEntry(n))
	}

	// The earliest entries are inserted first and are the first to be FIFO
	// evicted when metadata retention is capped at 10,000.
	for _, n := range []int{0, 1, 2, oldMetadataCapacity - 1, oldMetadataCapacity} {
		cycle9AssertMetadataIntact(t, cache, cycle9MetadataPath(n), cycle9MetadataEntry(n))
	}
	// Every lightweight metadata entry must survive with unchanged metadata.
	for n := 0; n < inserted; n++ {
		cycle9AssertMetadataIntact(t, cache, cycle9MetadataPath(n), cycle9MetadataEntry(n))
	}
}

// Cycle 9: raising the metadata capacity must keep the FIFO bounded: inserting
// one entry past pass1CacheLimit evicts only the oldest metadata entry.
func TestPass1MetadataCacheRemainsBounded(t *testing.T) {
	const inserted = pass1CacheLimit + 1

	cache := newPass1ResultCache(pass1CacheLimit)
	for n := 0; n < inserted; n++ {
		cache.put(cycle9MetadataPath(n), cycle9MetadataEntry(n))
	}

	if _, ok := cache.get(cycle9MetadataPath(0)); ok {
		t.Fatalf("oldest Pass 1 metadata entry retained after inserting %d entries with pass1CacheLimit=%d; want FIFO eviction",
			inserted, pass1CacheLimit)
	}
	cycle9AssertMetadataIntact(t, cache, cycle9MetadataPath(1), cycle9MetadataEntry(1))
	cycle9AssertMetadataIntact(t, cache, cycle9MetadataPath(inserted-1), cycle9MetadataEntry(inserted-1))
}
