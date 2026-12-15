package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
)

// fileWatcher observes workspace roots recursively with fsnotify and reports changed PHP file
// paths through onEvent. It only tracks .php files and skips the same directories the indexer
// excludes. All filesystem mutation is expected to be reconciled later by the change throttle.
type fileWatcher struct {
	mu      sync.Mutex
	fw      *fsnotify.Watcher
	roots   map[string]struct{}
	watched map[string]string // watched directory -> owning root
	known   map[string]struct{}
	stopped bool
	stopCh  chan struct{}
	done    chan struct{}
	onEvent func(path string)
}

func newFileWatcher(onEvent func(path string)) (*fileWatcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &fileWatcher{
		fw:      fw,
		roots:   make(map[string]struct{}),
		watched: make(map[string]string),
		known:   make(map[string]struct{}),
		stopCh:  make(chan struct{}),
		done:    make(chan struct{}),
		onEvent: onEvent,
	}

	go w.run()
	return w, nil
}

func (w *fileWatcher) run() {
	defer close(w.done)

	for {
		select {
		case <-w.stopCh:
			return
		case event, ok := <-w.fw.Events:
			if !ok {
				return
			}
			w.handleEvent(event)
		case err, ok := <-w.fw.Errors:
			if !ok {
				return
			}
			if err != nil {
				logger.Warn("file watcher error", "error", err)
			}
		}
	}
}

// Stop stops watching and waits for the event loop to exit. It is idempotent.
func (w *fileWatcher) Stop() {
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		close(w.stopCh)
	}
	w.mu.Unlock()

	_ = w.fw.Close()
	<-w.done
}

// AddRoot starts watching root recursively. Existing PHP files are recorded but not emitted,
// since the indexer's initial scan covers them.
func (w *fileWatcher) AddRoot(root string) error {
	root = filepath.Clean(root)

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return nil
	}
	if _, exists := w.roots[root]; exists {
		return nil
	}
	if _, err := os.Stat(root); err != nil {
		return err
	}

	w.roots[root] = struct{}{}
	return w.addDirLocked(root, false)
}

// RemoveRoot stops watching root and forgets its tracked files.
func (w *fileWatcher) RemoveRoot(root string) {
	root = filepath.Clean(root)

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return
	}
	delete(w.roots, root)

	for dir, owner := range w.watched {
		if owner != root && !pathWithin(dir, root) {
			continue
		}
		if w.containedByAnotherRootLocked(dir) {
			continue
		}
		if err := w.fw.Remove(dir); err != nil {
			logger.Warn("failed to remove filesystem watch", "path", dir, "error", err)
		}
		delete(w.watched, dir)
	}
	for file := range w.known {
		if !pathWithin(file, root) {
			continue
		}
		if w.containedByAnotherRootLocked(file) {
			continue
		}
		delete(w.known, file)
	}
}

func (w *fileWatcher) handleEvent(event fsnotify.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return
	}

	path := filepath.Clean(event.Name)
	if w.rootForPathLocked(path) == "" {
		return
	}

	switch {
	case event.Op.Has(fsnotify.Create):
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			if !indexer.ShouldSkipDirectory(path) {
				if err := w.addDirLocked(path, true); err != nil {
					logger.Warn("failed to watch new directory", "path", path, "error", err)
				}
			}
			return
		}
		if isPHPFilePath(path) {
			w.known[path] = struct{}{}
			w.emitLocked(path)
		}
	case event.Op.Has(fsnotify.Write):
		if isPHPFilePath(path) {
			w.known[path] = struct{}{}
			w.emitLocked(path)
		}
	case event.Op.Has(fsnotify.Remove), event.Op.Has(fsnotify.Rename):
		if w.isWatchedDirLocked(path) {
			w.removeDirLocked(path)
			return
		}
		if isPHPFilePath(path) {
			delete(w.known, path)
			w.emitLocked(path)
		}
	case event.Op == 0:
		// fsnotify on Windows emits the old name of a rename with an empty mask for
		// directory watches. Reconcile the path against disk: it is either gone or
		// still present under a path that needs reindexing.
		if isPHPFilePath(path) {
			delete(w.known, path)
			w.emitLocked(path)
		}
	}
}

func (w *fileWatcher) addDirLocked(dir string, scheduleExisting bool) error {
	dir = filepath.Clean(dir)

	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || indexer.ShouldSkipDirectory(dir) {
		return nil
	}

	var phpFiles []string
	walkErr := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if info != nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		path = filepath.Clean(path)
		if info.IsDir() {
			if indexer.ShouldSkipDirectory(path) {
				return filepath.SkipDir
			}
			if _, ok := w.watched[path]; ok {
				return nil
			}
			if err := w.fw.Add(path); err != nil {
				logger.Warn("failed to watch directory", "path", path, "error", err)
				return filepath.SkipDir
			}
			owner := w.rootForPathLocked(path)
			if owner == "" {
				owner = path
			}
			w.watched[path] = owner
			return nil
		}

		if isPHPFilePath(path) {
			phpFiles = append(phpFiles, path)
		}
		return nil
	})
	if walkErr != nil {
		logger.Warn("failed to walk watched directory", "path", dir, "error", walkErr)
	}

	for _, file := range phpFiles {
		w.known[file] = struct{}{}
		if scheduleExisting {
			w.emitLocked(file)
		}
	}

	return walkErr
}

func (w *fileWatcher) removeDirLocked(dir string) {
	affected := make([]string, 0)

	for watchedDir := range w.watched {
		if !pathWithin(watchedDir, dir) {
			continue
		}
		if err := w.fw.Remove(watchedDir); err != nil {
			logger.Warn("failed to remove filesystem watch", "path", watchedDir, "error", err)
		}
		delete(w.watched, watchedDir)
	}
	for file := range w.known {
		if !pathWithin(file, dir) {
			continue
		}
		delete(w.known, file)
		affected = append(affected, file)
	}
	for _, file := range affected {
		w.emitLocked(file)
	}
}

func (w *fileWatcher) isWatchedDirLocked(path string) bool {
	_, ok := w.watched[path]
	return ok
}

func (w *fileWatcher) emitLocked(path string) {
	if w.stopped || w.onEvent == nil {
		return
	}
	w.onEvent(path)
}

func (w *fileWatcher) rootForPathLocked(path string) string {
	best := ""
	for root := range w.roots {
		if !pathWithin(path, root) {
			continue
		}
		if len(root) > len(best) {
			best = root
		}
	}
	return best
}

func (w *fileWatcher) containedByAnotherRootLocked(path string) bool {
	for root := range w.roots {
		if pathWithin(path, root) {
			return true
		}
	}
	return false
}

func isPHPFilePath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".php")
}

func pathWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// newFileWatcherForServer is a seam over newFileWatcher so tests can simulate watcher
// startup failure without depending on OS resource limits.
var newFileWatcherForServer = newFileWatcher

func (s *Server) startFileWatcher() error {
	mgr := s.GetIndexerManager()
	if mgr == nil {
		return nil
	}

	s.stopFileWatcher()

	if s.isStopped() {
		return nil
	}

	// Capture the throttle once: the watcher callback runs on its own goroutine and must not read
	// the mutable server field on every event (that read would race with a replaced throttle).
	throttle := s.changeThrottle
	w, err := newFileWatcherForServer(func(path string) {
		if throttle == nil {
			return
		}
		throttle.Add(path)
	})
	if err != nil {
		return err
	}

	for _, root := range mgr.GetRoots() {
		if err := w.AddRoot(root); err != nil {
			if os.IsNotExist(err) {
				logger.Warn("skipping watch for non-existent workspace root", "root", root)
				continue
			}
			logger.Warn("failed to watch workspace root", "root", root, "error", err)
		}
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		w.Stop()
		return nil
	}
	s.fileWatcher = w
	s.mu.Unlock()

	return nil
}

func (s *Server) stopFileWatcher() {
	s.mu.Lock()
	w := s.fileWatcher
	s.fileWatcher = nil
	s.mu.Unlock()

	if w != nil {
		w.Stop()
	}
}

func (s *Server) addWatchedRoot(root string) {
	s.mu.RLock()
	w := s.fileWatcher
	s.mu.RUnlock()

	if w == nil {
		return
	}
	if err := w.AddRoot(root); err != nil {
		if os.IsNotExist(err) {
			logger.Warn("skipping watch for non-existent workspace root", "root", root)
			return
		}
		logger.Warn("failed to watch workspace root", "root", root, "error", err)
	}
}

func (s *Server) removeWatchedRoot(root string) {
	s.mu.RLock()
	w := s.fileWatcher
	s.mu.RUnlock()

	if w != nil {
		w.RemoveRoot(root)
	}
}
