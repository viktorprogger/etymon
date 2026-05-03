package server

import (
	"sync"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
)

const codeLensCacheTTL = 10 * time.Minute

type codeLensCacheEntry struct {
	lenses []protocol.CodeLens
	timer  *time.Timer
}

type codeLensCache struct {
	mu    sync.Mutex
	cache map[string]*codeLensCacheEntry
}

func newCodeLensCache() *codeLensCache {
	return &codeLensCache{
		cache: make(map[string]*codeLensCacheEntry),
	}
}

func (c *codeLensCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	for k, entry := range c.cache {
		if entry != nil && entry.timer != nil {
			entry.timer.Stop()
		}
		delete(c.cache, k)
	}
}

func (c *codeLensCache) invalidate(docPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entry, ok := c.cache[docPath]; ok {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(c.cache, docPath)
	}
}

func (c *codeLensCache) get(docPath string) ([]protocol.CodeLens, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.cache[docPath]
	if !ok {
		return nil, false
	}
	if entry.timer != nil {
		entry.timer.Stop()
	}
	entry.timer = time.AfterFunc(codeLensCacheTTL, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur, ok := c.cache[docPath]; ok && cur == entry {
			delete(c.cache, docPath)
		}
	})
	return entry.lenses, true
}

func (c *codeLensCache) set(docPath string, lenses []protocol.CodeLens) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if old, ok := c.cache[docPath]; ok && old.timer != nil {
		old.timer.Stop()
	}
	entry := &codeLensCacheEntry{lenses: lenses}
	entry.timer = time.AfterFunc(codeLensCacheTTL, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur, ok := c.cache[docPath]; ok && cur == entry {
			delete(c.cache, docPath)
		}
	})
	c.cache[docPath] = entry
}

// invalidateDependentCodeLensCache invalidates the code lens cache for docPath
// and all files that depend on symbols defined in docPath.
func (s *Server) invalidateDependentCodeLensCache(idx *indexer.Indexer, docPath string) {
	s.codeLensCache.invalidate(docPath)

	if idx == nil {
		return
	}

	symbols, err := idx.FindSymbolsByFile(docPath)
	if err != nil {
		logger.Error("failed to find symbols for cache invalidation", "path", docPath, "error", err)
		return
	}

	seen := make(map[string]struct{})
	invalidate := func(path string) {
		if path == docPath {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		s.codeLensCache.invalidate(path)
	}

	for _, sym := range symbols {
		// For interfaces - find all implementations
		if sym.Kind == "interface" {
			impls, err := idx.FindImplementations(sym.Name)
			if err == nil {
				for _, impl := range impls {
					invalidate(impl.FilePath)
				}
			}
		}

		// For classes/traits/interfaces - find direct children
		children, err := idx.FindChildren(sym.Name)
		if err == nil {
			for _, child := range children {
				invalidate(child.FilePath)
			}
		}

		// For classes/traits/interfaces - find all classes that extend/implement this symbol
		if sym.Kind == "class" || sym.Kind == "trait" || sym.Kind == "interface" {
			refs, err := idx.FindReferences(sym.Name)
			if err == nil {
				for _, ref := range refs {
					refSymbols, err := idx.FindSymbolsByFile(ref.FilePath)
					if err == nil {
						for _, refSym := range refSymbols {
							if refSym.ParentName == sym.Name {
								invalidate(ref.FilePath)
							}
						}
					}
				}
			}
		}
	}

	// Invalidate code lens for definition files of all symbols used in the changed file.
	usages, err := idx.FindUsagesByFile(docPath)
	if err != nil {
		logger.Error("failed to find usages for cache invalidation", "path", docPath, "error", err)
		return
	}
	for _, usage := range usages {
		def, err := idx.FindDefinition(usage.SymbolName)
		if err != nil {
			continue
		}
		if def == nil {
			continue
		}
		invalidate(def.FilePath)
	}
}
