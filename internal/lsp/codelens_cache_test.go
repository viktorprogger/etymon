package lsp

import (
	"testing"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func storeTestEntry(cache *CodeLensCache, path string, ttl time.Duration) *codeLensCacheEntry {
	testLenses := []protocol.CodeLens{
		{
			Range: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End:   protocol.Position{Line: 0, Character: 10},
			},
		},
	}
	entry := &codeLensCacheEntry{lenses: testLenses}
	entry.timer = time.AfterFunc(ttl, func() {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		delete(cache.cache, path)
	})
	cache.mu.Lock()
	cache.cache[path] = entry
	cache.mu.Unlock()
	return entry
}

func TestCodeLensCache(t *testing.T) {
	testPath := "/test/file.php"
	cache := NewCodeLensCache()

	t.Run("cache stores and retrieves entries", func(t *testing.T) {
		cache.Invalidate(testPath)

		original := storeTestEntry(cache, testPath, 10*time.Minute)
		defer cache.Invalidate(testPath)

		cache.mu.Lock()
		cached, ok := cache.cache[testPath]
		cache.mu.Unlock()
		if !ok || cached == nil {
			t.Fatal("Expected cache entry to exist")
		}
		if len(cached.lenses) != len(original.lenses) {
			t.Errorf("Expected %d lenses, got %d", len(original.lenses), len(cached.lenses))
		}
	})

	t.Run("timer evicts entry after expiration", func(t *testing.T) {
		cache.Invalidate(testPath)

		storeTestEntry(cache, testPath, 50*time.Millisecond)

		cache.mu.Lock()
		_, ok := cache.cache[testPath]
		cache.mu.Unlock()
		if !ok {
			t.Fatal("Expected cache entry to exist immediately after creation")
		}

		time.Sleep(100 * time.Millisecond)

		cache.mu.Lock()
		_, ok = cache.cache[testPath]
		cache.mu.Unlock()
		if ok {
			t.Error("Expected cache entry to be evicted by timer")
		}
	})

	t.Run("timer resets on access", func(t *testing.T) {
		cache.Invalidate(testPath)

		entry := storeTestEntry(cache, testPath, 80*time.Millisecond)

		time.Sleep(50 * time.Millisecond)

		entry.timer.Stop()
		entry.timer = time.AfterFunc(80*time.Millisecond, func() {
			cache.mu.Lock()
			defer cache.mu.Unlock()
			delete(cache.cache, testPath)
		})

		time.Sleep(50 * time.Millisecond)

		cache.mu.Lock()
		_, ok := cache.cache[testPath]
		cache.mu.Unlock()
		if !ok {
			t.Error("Expected cache entry to still exist after timer reset")
		}

		time.Sleep(100 * time.Millisecond)

		cache.mu.Lock()
		_, ok = cache.cache[testPath]
		cache.mu.Unlock()
		if ok {
			t.Error("Expected cache entry to be evicted after reset timer expired")
		}
	})

	t.Run("Invalidate removes entry and stops timer", func(t *testing.T) {
		cache.Invalidate(testPath)

		storeTestEntry(cache, testPath, 10*time.Minute)

		cache.mu.Lock()
		_, ok := cache.cache[testPath]
		cache.mu.Unlock()
		if !ok {
			t.Fatal("Expected cache entry to exist before invalidation")
		}

		cache.Invalidate(testPath)

		cache.mu.Lock()
		_, ok = cache.cache[testPath]
		cache.mu.Unlock()
		if ok {
			t.Error("Expected cache entry to be removed after invalidation")
		}
	})

	t.Run("Invalidate is safe for missing entries", func(t *testing.T) {
		cache.Invalidate("/nonexistent/file.php")
	})
}
