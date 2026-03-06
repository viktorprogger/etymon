package lsp

import (
	"testing"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func storeTestEntry(path string, ttl time.Duration) *codeLensCacheEntry {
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
		codeLensCacheMu.Lock()
		defer codeLensCacheMu.Unlock()
		delete(codeLensCache, path)
	})
	codeLensCacheMu.Lock()
	codeLensCache[path] = entry
	codeLensCacheMu.Unlock()
	return entry
}

func TestCodeLensCache(t *testing.T) {
	testPath := "/test/file.php"

	t.Run("cache stores and retrieves entries", func(t *testing.T) {
		InvalidateCodeLensCache(testPath)

		original := storeTestEntry(testPath, 10*time.Minute)
		defer InvalidateCodeLensCache(testPath)

		codeLensCacheMu.Lock()
		cached, ok := codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if !ok || cached == nil {
			t.Fatal("Expected cache entry to exist")
		}
		if len(cached.lenses) != len(original.lenses) {
			t.Errorf("Expected %d lenses, got %d", len(original.lenses), len(cached.lenses))
		}
	})

	t.Run("timer evicts entry after expiration", func(t *testing.T) {
		InvalidateCodeLensCache(testPath)

		storeTestEntry(testPath, 50*time.Millisecond)

		codeLensCacheMu.Lock()
		_, ok := codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if !ok {
			t.Fatal("Expected cache entry to exist immediately after creation")
		}

		time.Sleep(100 * time.Millisecond)

		codeLensCacheMu.Lock()
		_, ok = codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if ok {
			t.Error("Expected cache entry to be evicted by timer")
		}
	})

	t.Run("timer resets on access", func(t *testing.T) {
		InvalidateCodeLensCache(testPath)

		entry := storeTestEntry(testPath, 80*time.Millisecond)

		time.Sleep(50 * time.Millisecond)

		entry.timer.Stop()
		entry.timer = time.AfterFunc(80*time.Millisecond, func() {
			codeLensCacheMu.Lock()
			defer codeLensCacheMu.Unlock()
			delete(codeLensCache, testPath)
		})

		time.Sleep(50 * time.Millisecond)

		codeLensCacheMu.Lock()
		_, ok := codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if !ok {
			t.Error("Expected cache entry to still exist after timer reset")
		}

		time.Sleep(100 * time.Millisecond)

		codeLensCacheMu.Lock()
		_, ok = codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if ok {
			t.Error("Expected cache entry to be evicted after reset timer expired")
		}
	})

	t.Run("InvalidateCodeLensCache removes entry and stops timer", func(t *testing.T) {
		InvalidateCodeLensCache(testPath)

		storeTestEntry(testPath, 10*time.Minute)

		codeLensCacheMu.Lock()
		_, ok := codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if !ok {
			t.Fatal("Expected cache entry to exist before invalidation")
		}

		InvalidateCodeLensCache(testPath)

		codeLensCacheMu.Lock()
		_, ok = codeLensCache[testPath]
		codeLensCacheMu.Unlock()
		if ok {
			t.Error("Expected cache entry to be removed after invalidation")
		}
	})

	t.Run("InvalidateCodeLensCache is safe for missing entries", func(t *testing.T) {
		InvalidateCodeLensCache("/nonexistent/file.php")
	})
}
