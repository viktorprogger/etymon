// Package server implements the LSP server for PHP.
//
// The server handles LSP protocol requests and coordinates between
// the indexer, storage, and analysis components to provide code
// navigation features for PHP projects.
//
// Key components:
//   - Server: Main server structure managing lifecycle and state
//   - DocumentManager: Thread-safe document state management
//   - Handlers: LSP protocol request handlers
//
// The server supports:
//   - Go to definition, find references, find implementations
//   - Symbol renaming (classes, interfaces, traits, enums)
//   - Code lens for PSR-4 violations
//   - File and folder rename operations with automatic refactoring
//
// Example usage:
//
//	cfg := config.New(rootPath, initOptions)
//	srv := server.New(cfg)
//	handler := srv.CreateHandler()
//	glspServer := glsp.NewServer(&handler, cfg.ServerName, false)
//	glspServer.RunStdio()
package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/fileops"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

const (
	// LSP commands sent to the client to trigger user-facing operations.
	MoveClassClientCommand       = "php-etymon.moveClass"
	RenameNamespaceClientCommand = "php-etymon.renameNamespace"

	// Internal code-action discriminators used in code action data payloads.
	internalMoveClassAction       = "php-etymon.internal.moveClass"
	internalRenameNamespaceAction = "php-etymon.internal.renameNamespace"

	// LSP execute-command identifiers.
	ReindexCommand          = "php-etymon.internal.reindexProject"
	GetMoveClassInfoCommand = "php-etymon.internal.getMoveClassInfo"
	MoveClassCommand        = "php-etymon.internal.moveClass"
	RenameNamespaceCommand  = "php-etymon.internal.renameNamespace"
)

type Server struct {
	config         *config.Config
	indexerManager *indexer.Manager
	docMgr         *DocumentManager
	ctx            *glsp.Context
	mu             sync.RWMutex
	psr4Cache      *fileops.PSR4Cache
	codeLensCache  *codeLensCache
	reindexQueue   *reindexQueue
	invalidator    *invalidator
	changeThrottle *changeThrottle
	fileWatcher    *fileWatcher
	diagnostics    *documentDiagnostics
	stopped        bool
}

func New(cfg *config.Config) *Server {
	s := &Server{
		config:        cfg,
		docMgr:        NewDocumentManager(),
		psr4Cache:     fileops.NewPSR4Cache(),
		codeLensCache: newCodeLensCache(),
		reindexQueue:  newReindexQueue(),
		diagnostics:   newDocumentDiagnostics(),
	}
	s.invalidator = newInvalidator(s)
	s.changeThrottle = newChangeThrottle(150*time.Millisecond, s.flushChangedFiles)
	return s
}

func (s *Server) SetContext(ctx *glsp.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
}

func (s *Server) GetContext() *glsp.Context {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ctx
}

func (s *Server) SetIndexerManager(mgr *indexer.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexerManager = mgr
}

func (s *Server) GetIndexerManager() *indexer.Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.indexerManager
}

// originForPath classifies path against the configured read-only stub roots.
func (s *Server) originForPath(path string) store.Origin {
	if s.config == nil {
		return store.OriginWorkspace
	}
	for _, root := range s.config.StubPaths {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return store.OriginStub
		}
	}
	return store.OriginWorkspace
}

// isStubPath reports whether path belongs to a configured read-only stub root.
func (s *Server) isStubPath(path string) bool {
	return s.originForPath(path).IsStub()
}

func (s *Server) GetIndexerForFile(filePath string) *indexer.Indexer {
	s.mu.RLock()
	mgr := s.indexerManager
	s.mu.RUnlock()
	if mgr == nil {
		return nil
	}
	idx := mostSpecificIndexerForFile(mgr, filePath)
	if idx == nil {
		idx = mgr.GetIndexerForFile(filePath)
	}
	if idx == nil {
		logger.Warn("no indexer found for file", "path", filePath, "roots", mgr.GetRoots())
	}
	return idx
}

// mostSpecificIndexerForFile resolves the indexer owning filePath by selecting
// the most specific containing workspace root. Manager.GetIndexerForFile
// iterates a map, which is nondeterministic when one workspace root is nested
// inside another. Returns nil when no containing root matches so callers can
// fall back to the manager's worktree-aware lookup.
func mostSpecificIndexerForFile(mgr *indexer.Manager, filePath string) *indexer.Indexer {
	bestLen := -1
	var best *indexer.Indexer
	for _, root := range mgr.GetRoots() {
		if !fileWithinRoot(root, filePath) {
			continue
		}
		cleaned := filepath.Clean(root)
		if len(cleaned) <= bestLen {
			continue
		}
		idx := mgr.GetIndexerForRoot(root)
		if idx == nil {
			continue
		}
		best = idx
		bestLen = len(cleaned)
	}
	return best
}

// GetRootForFile returns the workspace root that contains filePath, falling back to config.RootPath.
func (s *Server) GetRootForFile(filePath string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.indexerManager == nil {
		return s.config.RootPath
	}
	root := s.indexerManager.GetRootForFile(filePath)
	if root == "" {
		return s.config.RootPath
	}
	return root
}

func (s *Server) getFileContent(filePath string) ([]byte, error) {
	uri := util.PathToURI(filePath)

	// Try to get from document manager first (open documents)
	if content, ok := s.docMgr.Get(uri); ok {
		return content, nil
	}

	// Fall back to reading from disk
	return os.ReadFile(filePath)
}

func (s *Server) GetDocumentManager() *DocumentManager {
	return s.docMgr
}

func (s *Server) GetConfig() *config.Config {
	return s.config
}

func (s *Server) isStopped() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stopped
}

// syncPendingChanges synchronously flushes debounced change events (LSP document changes and OS
// watcher events) and waits for the reindex queue to drain, so an on-demand request observes the
// latest reconciled index and cache state instead of the state from before the change throttle
// fired. Cache invalidation performed by the reconciliation runs before Wait returns.
//
// It must only be called from on-demand request handlers: never from reindexQueue work or from a
// changeThrottle flush callback, and never while holding a lock those paths need.
func (s *Server) syncPendingChanges(paths ...string) {
	if s.isStopped() {
		return
	}
	if s.invalidator != nil && len(paths) > 0 {
		s.invalidator.Prioritize(paths...)
	}
	if s.changeThrottle != nil {
		s.changeThrottle.FlushNow()
	}
	if s.reindexQueue == nil {
		return
	}
	if len(paths) == 0 {
		// Global operations (workspace folder changes, commands) still need a
		// full barrier.
		s.reindexQueue.Wait()
		return
	}
	// Scoped requests wait for their own paths, their reverse dependents in
	// the current graph, and pending invalidations (which may introduce a
	// dependency absent from the pre-change graph), while unrelated queued
	// work does not block them.
	s.waitForRelevantQueue(paths, nil)
}

// waitForRelevantQueue waits for queued work affecting basePaths and owners.
// It repeats until recomputed targets are no longer in flight so cascades
// scheduled while waiting are included, without globally draining unrelated
// queue entries.
func (s *Server) waitForRelevantQueue(basePaths, owners []string) {
	if s.reindexQueue == nil {
		return
	}
	for {
		paths := s.relevantQueueTargets(basePaths, owners)
		if len(paths) == 0 {
			return
		}
		s.reindexQueue.WaitFor(paths)
		// Recompute after waiting: reconciling a requested file can change its
		// dependencies or submit cascades that must also finish before return.
		next := s.relevantQueueTargets(basePaths, owners)
		if len(next) == 0 || !s.reindexQueue.AnyInflight(next) {
			return
		}
	}
}

func (s *Server) relevantQueueTargets(basePaths, owners []string) []string {
	targets := make(map[string]struct{})
	add := func(path string) {
		if path != "" {
			targets[path] = struct{}{}
		}
	}
	var activeOwners []string
	var baseDeps []string
	for _, path := range basePaths {
		add(path)
		if idx := s.GetIndexerForFile(path); idx != nil {
			if symbols, err := idx.FindSymbolsByFile(path); err == nil {
				names := make([]string, 0, len(symbols))
				for _, sym := range symbols {
					if sym.Name != "" {
						names = append(names, sym.Name)
					}
				}
				names = append(names, symbolOwnerClasses(symbols)...)
				names = dedupeStrings(names)
				activeOwners = append(activeOwners, names...)
				if deps, err := idx.FilesDependingOnAny(names); err == nil {
					for _, dep := range deps {
						add(dep)
					}
				}
			}
			if deps, err := idx.FileDependencies(path); err == nil {
				baseDeps = append(baseDeps, deps...)
			}
		}
	}
	if len(owners) > 0 {
		for _, path := range basePaths {
			if idx := s.GetIndexerForFile(path); idx != nil {
				if deps, err := idx.FilesDependingOnAny(owners); err == nil {
					for _, dep := range deps {
						add(dep)
					}
				}
			}
		}
	}
	if s.invalidator != nil {
		for _, path := range s.invalidator.activePathsDependingOn(activeOwners) {
			add(path)
		}
		for _, path := range s.invalidator.activePathsDeclaringAny(baseDeps) {
			add(path)
		}
	}
	paths := make([]string, 0, len(targets))
	for path := range targets {
		paths = append(paths, path)
	}
	return paths
}

// waitForDependents blocks until queued reindex work for files depending on
// owners is done. It complements per-request waiting: the request document may
// be clean while a dependent file has pending edits that change the answer.
// The queue is drained rather than filtered through the current reverse
// dependency graph because an in-flight task may belong to a pre-change
// dependency edge that the index has already dropped.
func (s *Server) waitForDependents(idx *indexer.Indexer, owners []string) {
	if s.reindexQueue == nil || idx == nil || len(owners) == 0 {
		return
	}
	for {
		targets := make(map[string]struct{})
		if deps, err := idx.FilesDependingOnAny(owners); err == nil {
			for _, dep := range deps {
				targets[dep] = struct{}{}
			}
		}
		// Pending/running invalidations cover pre-change reverse edges that
		// disappeared from the index while their task is still in flight.
		if s.invalidator != nil {
			for _, path := range s.invalidator.activePathsDependingOn(owners) {
				targets[path] = struct{}{}
			}
		}
		paths := make([]string, 0, len(targets))
		for path := range targets {
			paths = append(paths, path)
		}
		if len(paths) == 0 {
			return
		}
		s.reindexQueue.WaitFor(paths)
		if !s.reindexQueue.AnyInflight(paths) {
			return
		}
	}
}

// waitForDependentsOfSymbol waits for dependents of the class owning symbolName.
func (s *Server) waitForDependentsOfSymbol(idx *indexer.Indexer, symbolName string) {
	owner := symbolName
	if i := strings.Index(owner, "::"); i >= 0 {
		owner = owner[:i]
	}
	s.waitForDependents(idx, []string{owner})
}

// waitForDependentsOfFile waits for dependents of every class declared in filePath.
func (s *Server) waitForDependentsOfFile(idx *indexer.Indexer, filePath string) {
	symbols, err := idx.FindSymbolsByFile(filePath)
	if err != nil {
		return
	}
	s.waitForDependents(idx, symbolOwnerClasses(symbols))
}

// flushChangedFiles runs on the unified change throttle after OS watcher and LSP document
// events have coalesced. Each unique path is reconciled independently through the reindexQueue.
func (s *Server) flushChangedFiles(paths []string) {
	if s.isStopped() {
		return
	}

	if s.invalidator != nil {
		paths = s.invalidator.Prioritized(paths)
	}

	seen := make(map[string]struct{}, len(paths))
	for _, filePath := range paths {
		if filePath == "" || s.isStubPath(filePath) {
			continue
		}
		if _, dup := seen[filePath]; dup {
			continue
		}
		seen[filePath] = struct{}{}

		idx := s.GetIndexerForFile(filePath)
		if idx == nil {
			continue
		}
		if s.invalidator != nil {
			s.invalidator.Schedule(filePath, false)
			continue
		}
		s.reindexQueue.Submit(filePath, func() {
			s.reconcileChangedFile(idx, filePath)
		})
	}
}

func (s *Server) reconcileChangedFile(idx *indexer.Indexer, filePath string) {
	if s.isStubPath(filePath) {
		return
	}
	idx.WaitForReady()
	if s.isStopped() {
		return
	}

	// Capture pre-change dependency information before mutating the index so usages that are
	// removed or moved by this change still invalidate their definition files' code lenses.
	preChange := s.collectDependentCodeLensCachePaths(idx, filePath)
	s.invalidateCodeLensCachePaths(preChange)

	info, statErr := os.Stat(filePath)
	switch {
	case statErr == nil && info.IsDir():
		// Directories are not indexed directly; their files are reconciled individually.
		return
	case statErr == nil:
		if err := idx.ReindexFile(filePath); err != nil {
			logger.Error("failed to reindex changed file", "path", filePath, "error", err)
		}
	case os.IsNotExist(statErr):
		// An open editor buffer outlives its backing file: keep the buffer canonical and
		// reindex its content instead of dropping the path. didClose reconciles it away.
		if content, ok := s.docMgr.Get(util.PathToURI(filePath)); ok {
			if err := idx.ReindexFileContent(filePath, content); err != nil {
				logger.Error("failed to reindex open document with missing backing file", "path", filePath, "error", err)
			}
		} else if err := idx.RemoveFile(filePath); err != nil {
			logger.Error("failed to remove deleted file from index", "path", filePath, "error", err)
		}
	default:
		logger.Error("failed to stat changed file", "path", filePath, "error", statErr)
	}

	postChange := s.collectDependentCodeLensCachePaths(idx, filePath)
	s.invalidateCodeLensCachePaths(preChange)
	s.invalidateCodeLensCachePaths(postChange)
}

func (s *Server) Shutdown() error {
	logger.Info("shutting down server")

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	s.mu.Unlock()

	s.stopFileWatcher()
	if s.changeThrottle != nil {
		s.changeThrottle.Stop()
	}
	// Stop the indexers first: this wakes any queued task blocked in
	// WaitForReady during a never-started or in-progress initial scan and drains
	// in-flight single-file reindex operations before storage closes. Queued
	// work is then drained; server callbacks observe the stopped server and
	// indexer calls return errors before touching closed storage.
	if mgr := s.GetIndexerManager(); mgr != nil {
		mgr.Stop()
	}
	if s.reindexQueue != nil {
		s.reindexQueue.Wait()
	}
	s.codeLensCache.clear()
	return nil
}

// invalidateCodeLensCacheUnderRoot removes cached code lenses for files inside
// root. The containment test is path-boundary safe so a root-shared path prefix
// such as "/work/app-sibling" is not treated as living under "/work/app".
func (s *Server) invalidateCodeLensCacheUnderRoot(root string) {
	if s.codeLensCache == nil || root == "" {
		return
	}
	cleanedRoot := filepath.Clean(root)

	s.codeLensCache.mu.Lock()
	defer s.codeLensCache.mu.Unlock()
	for path, entry := range s.codeLensCache.cache {
		if !fileWithinRoot(cleanedRoot, path) {
			continue
		}
		if entry != nil && entry.timer != nil {
			entry.timer.Stop()
		}
		delete(s.codeLensCache.cache, path)
	}
}

func BoolPtr(b bool) *bool {
	return &b
}

func StringPtr(s string) *string {
	return &s
}

func TextDocumentSyncKindPtr(k protocol.TextDocumentSyncKind) *protocol.TextDocumentSyncKind {
	return &k
}

func UintPtr(u uint32) *uint32 {
	return &u
}

func CreateProgressCallback(ctx *glsp.Context, token string) func(current, total int, message string) {
	var beginOnce sync.Once
	var endOnce sync.Once

	return func(current, total int, message string) {
		beginOnce.Do(func() {
			ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
				Token: protocol.ProgressToken{Value: token},
				Value: protocol.WorkDoneProgressBegin{
					Kind:        "begin",
					Title:       "Indexing PHP project",
					Cancellable: BoolPtr(false),
					Message:     StringPtr("Scanning files..."),
					Percentage:  UintPtr(0),
				},
			})
		})

		percentage := uint32(0)
		if total > 0 {
			percentage = uint32((current * 100) / total) //nolint:gosec // percentage calculation result fits uint32
		}
		ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
			Token: protocol.ProgressToken{Value: token},
			Value: protocol.WorkDoneProgressReport{
				Kind:       "report",
				Message:    StringPtr(message),
				Percentage: &percentage,
			},
		})

		if total <= 0 || current >= total {
			endOnce.Do(func() {
				ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
					Token: protocol.ProgressToken{Value: token},
					Value: protocol.WorkDoneProgressEnd{
						Kind:    "end",
						Message: StringPtr("Indexing completed"),
					},
				})
			})
		}
	}
}

func (s *Server) InitializeIndexer(ctx *glsp.Context, progressCallback func(int, int, string)) error {
	cfg := s.GetConfig()

	// Update config with initialization options if available
	if ctx != nil {
		// Try to get initialization options from the context
		// Note: This depends on the GLSP library implementation
		logger.Info("Checking for initialization options in context")
	}

	mode := indexer.ModePerFolder
	if cfg.MultiRootMode == "shared" {
		mode = indexer.ModeShared
	}

	mgrConfig := indexer.ManagerConfig{
		Mode:              mode,
		WorkspaceRoots:    cfg.WorkspaceRoots,
		RootPath:          cfg.RootPath,
		DBPath:            cfg.DBPath,
		FileContentReader: s.getFileContent,
		ProgressCallback:  progressCallback,
		StubPaths:         cfg.StubPaths,
	}

	mgr, err := indexer.NewManager(mgrConfig)
	if err != nil {
		return err
	}

	s.SetIndexerManager(mgr)

	// Register filesystem watches synchronously before starting the initial scan so changes
	// made during initial indexing are observed and not lost. Watcher availability is best-effort:
	// exhausting inotify watches or lacking permissions must degrade to an unwatched server, not
	// abort LSP initialization entirely.
	if err := s.startFileWatcher(); err != nil {
		logger.Warn("failed to start file watcher; continuing without filesystem watching", "error", err)
	}

	// Always clear stale stub rows, including when stub paths were removed from
	// the configuration entirely: disabling stubs must drop their indexed files.
	for _, idx := range mgr.GetAllIndexers() {
		if err := idx.ClearStubsNotUnder(cfg.StubPaths); err != nil {
			logger.Warn("failed to clear stale stub files", "error", err)
		}
	}

	return mgr.Start()
}
