package indexer

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"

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
		ctx:               ctx,
		cancel:            cancel,
	}

	if config.Mode == ModeShared {
		dbPath := config.DBPath
		if dbPath == "" {
			var err error
			dbPath, err = getDefaultDBPath(config.RootPath)
			if err != nil {
				cancel()
				return nil, fmt.Errorf("failed to get default DB path: %w", err)
			}
		}

		idxConfig := IndexerConfig{
			RootPath:                config.RootPath,
			WorkspaceRoots:          config.WorkspaceRoots,
			DBPath:                  dbPath,
			StartupProgressCallback: config.ProgressCallback,
			FileContentReader:       config.FileContentReader,
		}

		idx, err := NewIndexer(idxConfig)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("failed to create shared indexer: %w", err)
		}

		m.sharedIndexer = idx
	} else {
		for _, root := range config.WorkspaceRoots {
			dbPath, err := getDefaultDBPath(root)
			if err != nil {
				cancel()
				return nil, fmt.Errorf("failed to get DB path for root %s: %w", root, err)
			}

			idxConfig := IndexerConfig{
				RootPath:                root,
				WorkspaceRoots:          []string{root},
				DBPath:                  dbPath,
				StartupProgressCallback: config.ProgressCallback,
				FileContentReader:       config.FileContentReader,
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

func getDefaultDBPath(rootPath string) (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}

	h := sha1.Sum([]byte(rootPath))
	projectID := hex.EncodeToString(h[:])
	return filepath.Join(cacheDir, "php-etymon", projectID, "php-etymon.db"), nil
}

func (m *Manager) Start() error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.sharedIndexer != nil {
		go func() {
			if err := m.sharedIndexer.Start(); err != nil {
				logger.Error("shared indexer failed to start", "error", err)
			}
		}()
		return nil
	}

	for root, idx := range m.indexers {
		root := root
		idx := idx
		go func() {
			if err := idx.Start(); err != nil {
				logger.Error("indexer failed to start", "root", root, "error", err)
			}
		}()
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

	for root, idx := range m.indexers {
		if filepath.HasPrefix(filePath, root) {
			return idx
		}
	}

	return nil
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
		return m.sharedIndexer.workspaceRoots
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

func (m *Manager) ReindexAll(progressCallback ProgressCallback) error {
	indexers := m.GetAllIndexers()

	var wg sync.WaitGroup
	errChan := make(chan error, len(indexers))

	for _, idx := range indexers {
		wg.Add(1)
		go func(i *Indexer) {
			defer wg.Done()
			if err := i.ReindexAll(progressCallback); err != nil {
				errChan <- err
			}
		}(idx)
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
