package indexer

import (
	"context"
	"crypto/sha1" //nolint:gosec // progress counter is bounded by total, sha1 used for path hashing not security
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/viktorprogger/php-etymon/internal/logger"
)

type MultiRootMode string

const (
	ModePerFolder MultiRootMode = "perFolder"
	ModeShared    MultiRootMode = "shared"
)

type Manager struct {
	mode              MultiRootMode
	indexers          map[string]*Indexer
	sharedIndexer     *Indexer
	mu                sync.RWMutex
	workers           int
	fileContentReader func(filePath string) ([]byte, error)
	stubPaths         []string
	ctx               context.Context
	cancel            context.CancelFunc
}

type ManagerConfig struct {
	Mode              MultiRootMode
	WorkspaceRoots    []string
	RootPath          string
	DBPath            string
	FileContentReader func(filePath string) ([]byte, error)
	ProgressCallback  ProgressCallback
	StubPaths         []string
}

// wrapMultiRootCallback splits one combined callback into n per-root callbacks.
// Each per-root callback tracks its own current/total; the combined callback
// is invoked with (minPct, 100, message) so the caller sees the slowest root.
// The "end" condition (current >= total) is only reached when every root is done.
func wrapMultiRootCallback(n int, combined ProgressCallback) []ProgressCallback {
	callbacks := make([]ProgressCallback, n)
	if combined == nil || n <= 1 {
		for i := range callbacks {
			callbacks[i] = combined
		}
		return callbacks
	}

	dones := make([]int32, n)
	totals := make([]int32, n)
	var mu sync.Mutex

	for i := 0; i < n; i++ {
		callbacks[i] = func(current, total int, message string) {
			atomic.StoreInt32(&dones[i], int32(current)) //nolint:gosec // progress counter is bounded by total, sha1 used for path hashing not security
			atomic.StoreInt32(&totals[i], int32(total))  //nolint:gosec // progress counter is bounded by total, sha1 used for path hashing not security

			minPct := 100
			for j := 0; j < n; j++ {
				t := int(atomic.LoadInt32(&totals[j]))
				c := int(atomic.LoadInt32(&dones[j]))
				if t <= 0 {
					minPct = 0
					break
				}
				pct := (c * 100) / t
				if pct < minPct {
					minPct = pct
				}
			}

			mu.Lock()
			combined(minPct, 100, message)
			mu.Unlock()
		}
	}
	return callbacks
}

func NewManager(config ManagerConfig) (*Manager, error) {
	maxProcs := maxProcsFromRuntime()
	workers := workersFromMaxProcs(maxProcs)

	ctx, cancel := context.WithCancel(context.Background())

	m := &Manager{
		mode:              config.Mode,
		indexers:          make(map[string]*Indexer),
		workers:           workers,
		fileContentReader: config.FileContentReader,
		stubPaths:         config.StubPaths,
		ctx:               ctx,
		cancel:            cancel,
	}

	if config.Mode == ModeShared {
		dbPath := config.DBPath
		if dbPath == "" {
			dbPath = getDefaultDBPath(config.RootPath)
		}

		idxConfig := IndexerConfig{
			RootPath:                config.RootPath,
			WorkspaceRoots:          config.WorkspaceRoots,
			DBPath:                  dbPath,
			StartupProgressCallback: config.ProgressCallback,
			FileContentReader:       config.FileContentReader,
			StubPaths:               config.StubPaths,
		}

		idx, err := NewIndexer(idxConfig)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("failed to create shared indexer: %w", err)
		}

		m.sharedIndexer = idx
	} else {
		callbacks := wrapMultiRootCallback(len(config.WorkspaceRoots), config.ProgressCallback)
		for i, root := range config.WorkspaceRoots {
			dbPath := getDefaultDBPath(root)
			// A configured path is unambiguous for one per-folder root; keep
			// isolated defaults for multiple roots.
			if len(config.WorkspaceRoots) == 1 && config.DBPath != "" {
				dbPath = config.DBPath
			}

			idxConfig := IndexerConfig{
				RootPath:                root,
				WorkspaceRoots:          []string{root},
				DBPath:                  dbPath,
				StartupProgressCallback: callbacks[i],
				FileContentReader:       config.FileContentReader,
				StubPaths:               config.StubPaths,
			}

			idx, err := NewIndexer(idxConfig)
			if err != nil {
				cancel()
				return nil, fmt.Errorf("failed to create indexer for root %s: %w", root, err)
			}

			m.indexers[root] = idx
		}
	}

	return m, nil
}

func getDefaultDBPath(rootPath string) string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}

	h := sha1.Sum([]byte(rootPath)) //nolint:gosec // progress counter is bounded by total, sha1 used for path hashing not security
	projectID := hex.EncodeToString(h[:])
	return filepath.Join(cacheDir, "php-etymon", projectID, "php-etymon.db")
}

func (m *Manager) Start() error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Start is non-blocking (it only initializes and launches goroutines), so call it
	// synchronously while holding the manager lock. This orders it against Stop, which
	// needs the write lock: Stop can never overlap a goroutine-launched Start.
	if m.sharedIndexer != nil {
		if err := m.sharedIndexer.Start(); err != nil {
			logger.Error("shared indexer failed to start", "error", err)
		}
		return nil
	}

	for root, idx := range m.indexers {
		if err := idx.Start(); err != nil {
			logger.Error("indexer failed to start", "root", root, "error", err)
		}
	}

	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.sharedIndexer != nil {
		m.sharedIndexer.Stop()
	}

	for _, idx := range m.indexers {
		idx.Stop()
	}

	m.cancel()
}

func (m *Manager) GetIndexerForRoot(root string) *Indexer {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		return m.sharedIndexer
	}

	return m.indexers[root]
}

func (m *Manager) GetIndexerForFile(filePath string) *Indexer {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		return m.sharedIndexer
	}

	if idx, ok := m.indexerForFileLocked(filePath); ok {
		return idx
	}
	if mappedPath := m.mapWorktreePath(filePath); mappedPath != "" {
		if idx, ok := m.indexerForFileLocked(mappedPath); ok {
			return idx
		}
	}
	return nil
}

func (m *Manager) indexerForFileLocked(filePath string) (*Indexer, bool) {
	roots := make([]string, 0, len(m.indexers))
	for root := range m.indexers {
		roots = append(roots, root)
	}
	root := mostSpecificRootForFile(roots, filePath)
	if root == "" {
		return nil, false
	}
	for candidate, idx := range m.indexers {
		if filepath.Clean(candidate) == root {
			return idx, true
		}
	}
	return nil, false
}

func mostSpecificRootForFile(roots []string, filePath string) string {
	if len(roots) == 0 || strings.TrimSpace(filePath) == "" {
		return ""
	}
	cleanedFile := filepath.Clean(filePath)
	best := ""
	bestLen := -1
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		cleanedRoot := filepath.Clean(root)
		rel, err := filepath.Rel(cleanedRoot, cleanedFile)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			continue
		}
		if len(cleanedRoot) > bestLen || (len(cleanedRoot) == bestLen && cleanedRoot < best) {
			best = cleanedRoot
			bestLen = len(cleanedRoot)
		}
	}
	return best
}

// GetRootForFile returns the most specific normalized workspace root that contains filePath, or empty string if none.
func (m *Manager) GetRootForFile(filePath string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		roots := m.sharedIndexer.WorkspaceRoots()
		if root := mostSpecificRootForFile(roots, filePath); root != "" {
			return root
		}
		if len(roots) > 0 {
			return filepath.Clean(roots[0])
		}
		return ""
	}

	roots := make([]string, 0, len(m.indexers))
	for root := range m.indexers {
		roots = append(roots, root)
	}
	if root := mostSpecificRootForFile(roots, filePath); root != "" {
		return root
	}
	if mappedPath := m.mapWorktreePath(filePath); mappedPath != "" {
		return mostSpecificRootForFile(roots, mappedPath)
	}
	return ""
}

func (m *Manager) mapWorktreePath(filePath string) string {
	dir := filepath.Dir(filePath)

	for {
		gitFile := filepath.Join(dir, ".git")
		info, err := os.Stat(gitFile)
		if err != nil {
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
			continue
		}

		if !info.IsDir() {
			content, err := os.ReadFile(gitFile)
			if err != nil {
				return ""
			}

			gitDirLine := strings.TrimSpace(string(content))
			if !strings.HasPrefix(gitDirLine, "gitdir: ") {
				return ""
			}

			gitDirPath := strings.TrimPrefix(gitDirLine, "gitdir: ")
			if !filepath.IsAbs(gitDirPath) {
				gitDirPath = filepath.Join(dir, gitDirPath)
			}

			commonDirFile := filepath.Join(gitDirPath, "commondir")
			commonDirContent, err := os.ReadFile(commonDirFile)
			if err != nil {
				return ""
			}

			commonDir := strings.TrimSpace(string(commonDirContent))
			if !filepath.IsAbs(commonDir) {
				commonDir = filepath.Join(filepath.Dir(gitDirPath), commonDir)
			}

			commonDir = filepath.Clean(commonDir)
			if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
				commonDir = resolved
			}

			dirResolved := dir
			if resolved, err := filepath.EvalSymlinks(dir); err == nil {
				dirResolved = resolved
			}

			filePathResolved := filePath
			if resolved, err := filepath.EvalSymlinks(filepath.Dir(filePath)); err == nil {
				filePathResolved = filepath.Join(resolved, filepath.Base(filePath))
			}

			for root := range m.indexers {
				rootClean := filepath.Clean(root)
				if resolved, err := filepath.EvalSymlinks(rootClean); err == nil {
					rootClean = resolved
				}
				if rootClean == commonDir {
					relPath, err := filepath.Rel(dirResolved, filePathResolved)
					if err != nil {
						return ""
					}
					return filepath.Join(commonDir, relPath)
				}

				rel, err := filepath.Rel(rootClean, commonDir)
				if err == nil && !strings.HasPrefix(rel, "..") {
					relPath, err := filepath.Rel(dirResolved, filePathResolved)
					if err != nil {
						return ""
					}
					return filepath.Join(rootClean, relPath)
				}
			}

			return ""
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return ""
}

func (m *Manager) GetAllIndexers() []*Indexer {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		return []*Indexer{m.sharedIndexer}
	}

	indexers := make([]*Indexer, 0, len(m.indexers))
	for _, idx := range m.indexers {
		indexers = append(indexers, idx)
	}
	return indexers
}

func (m *Manager) GetRoots() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		return m.sharedIndexer.WorkspaceRoots()
	}

	roots := make([]string, 0, len(m.indexers))
	for root := range m.indexers {
		roots = append(roots, root)
	}
	return roots
}

func (m *Manager) ReindexRoot(root string, progressCallback ProgressCallback) error {
	idx := m.GetIndexerForRoot(root)
	if idx == nil {
		return fmt.Errorf("no indexer found for root: %s", root)
	}

	return idx.ReindexAll(progressCallback)
}

// AddRoot adds a new workspace root to the manager, creating and starting a new indexer for it.
// In shared mode the root is registered with the shared indexer, which indexes its existing
// PHP files asynchronously.
func (m *Manager) AddRoot(root string, fileContentReader func(string) ([]byte, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.sharedIndexer != nil {
		m.sharedIndexer.AddWorkspaceRoot(root)
		return nil
	}

	if _, exists := m.indexers[root]; exists {
		return nil
	}

	idxConfig := IndexerConfig{
		RootPath:          root,
		WorkspaceRoots:    []string{root},
		DBPath:            getDefaultDBPath(root),
		FileContentReader: fileContentReader,
		StubPaths:         m.stubPaths,
	}

	idx, err := NewIndexer(idxConfig)
	if err != nil {
		return fmt.Errorf("failed to create indexer for root %s: %w", root, err)
	}

	m.indexers[root] = idx

	// Synchronous under m.mu so RemoveRoot/Stop cannot race this Start.
	if err := idx.Start(); err != nil {
		logger.Error("indexer failed to start", "root", root, "error", err)
	}

	return nil
}

// RemoveRoot stops and removes the indexer for the given workspace root.
func (m *Manager) RemoveRoot(root string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.sharedIndexer != nil {
		if err := m.sharedIndexer.RemoveWorkspaceRoot(root); err != nil {
			logger.Error("failed to remove shared workspace root", "root", root, "error", err)
		}
		return
	}

	idx, exists := m.indexers[root]
	if !exists {
		return
	}

	idx.Stop()
	delete(m.indexers, root)
}

func (m *Manager) ReindexAll(progressCallback ProgressCallback) error {
	indexers := m.GetAllIndexers()

	callbacks := wrapMultiRootCallback(len(indexers), progressCallback)

	var wg sync.WaitGroup
	errChan := make(chan error, len(indexers))

	for i, idx := range indexers {
		wg.Add(1)
		go func(idx *Indexer, cb ProgressCallback) {
			defer wg.Done()
			if err := idx.ReindexAll(cb); err != nil {
				errChan <- err
			}
		}(idx, callbacks[i])
	}

	wg.Wait()
	close(errChan)

	var firstErr error
	for err := range errChan {
		if firstErr == nil {
			firstErr = err
		}
		logger.Error("reindex failed", "error", err)
	}

	return firstErr
}
