package indexer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

type Indexer struct {
	storage          *store.Storage
	rootPath         string
	workspaceRoots   []string
	workspaceRootsMu sync.RWMutex
	// rootGenerations identifies asynchronous scans for added roots. It is
	// lazily initialized because some tests construct Indexer literals directly.
	rootGenerations   map[string]uint64
	rootGenerationSeq uint64
	workers           int
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	scanWg            sync.WaitGroup
	checkWg           sync.WaitGroup
	initWg            sync.WaitGroup
	profile           bool
	profileStats      profilingStats
	batchMu           sync.Mutex
	flushMu           sync.Mutex
	batchFiles        []store.FileSymbols
	batchSize         int
	startupProgressCb ProgressCallback
	startupTotal      int32
	startupDone       int32
	startupEndOnce    sync.Once
	fileContentReader func(filePath string) ([]byte, error)
	stopped           bool
	stoppedMu         sync.Mutex
	// lifecycleMu serializes Start and Stop and guards started and all fields
	// (re)initialized by Start. Stop holds it while draining, so a concurrent
	// Start either fully precedes Stop or is rejected after Stop.
	lifecycleMu   sync.Mutex
	lifecycleCond *sync.Cond
	started       bool
	// startedFlag mirrors started for lock-free reads from ReindexFile, which
	// holds reindexMu while Stop may hold lifecycleMu and wait for reindexMu.
	startedFlag int32
	reindexMu   sync.RWMutex

	scheduler     *passScheduler
	schedulerOnce sync.Once
	pass2Wg       sync.WaitGroup
	// pass2CommitCh is the bounded queue of prepared bulk usage batches for
	// the serial commit writer. It is nil before ensureScheduler (and for
	// manually assigned schedulers in tests), where bulk commits stay
	// synchronous. pass2WriterWg tracks the writer goroutine so Stop can
	// drain it before spilling/close.
	pass2CommitCh chan []*pass2UsageEntry
	pass2WriterWg sync.WaitGroup
	// pass2StateMu guards the commit queue handoff and the quiescence barrier:
	// pass2Active counts Pass 2 workers currently executing a claimed task
	// batch, and pass2PendingCommits counts batches handed to (or being sent
	// to) the writer whose cleanup has not finished yet.
	pass2StateMu        sync.Mutex
	pass2StateCond      *sync.Cond
	pass2Active         int
	pass2PendingCommits int
	initialIdle         <-chan struct{}
	// initialDone is closed once initial indexing has fully finished: Pass 2
	// is idle and the complete secondary index set has been restored.
	initialDone chan struct{}
	pass1Cache  *pass1ResultCache

	statChan          chan fileWithStat
	filesToIndexChan  chan fileToIndex
	indexingReady     chan struct{}
	indexingReadyOnce sync.Once
	indexesDropped    atomic.Bool
	// indexRecreateMu serializes full index recreation so a caller never
	// returns while another caller is still creating the indexes. indexesDropped
	// stays true until the full set was created successfully, including while
	// only the partial initial-Pass-2 index state exists.
	indexRecreateMu sync.Mutex
	// bulkLookup is the immutable lookup snapshot for initial bulk Pass 2.
	// It is nil outside the initial pass, falling back to SQL lookups.
	bulkLookup atomic.Pointer[store.SnapshotLookup]

	filesScanned  int64
	filesUpToDate int64
	filesToIndex  int64
	filesIndexed  int64

	maxFileSize     int64
	skipPaths       []string
	stubPaths       []string
	perFileIndexLog bool
}

type fileWithStat struct {
	path       string
	info       os.FileInfo
	origin     string
	originRoot string
}

type fileToIndex struct {
	path       string
	mtimeNs    int64
	size       int64
	origin     string
	originRoot string

	// content, when hasContent is set, is indexed instead of reading the file from disk or
	// through fileContentReader. It supports open editor buffers whose backing file is gone.
	content    []byte
	hasContent bool
}

type profilingStats struct {
	filesIndexed int64
	filesSkipped int64
	filesIgnored int64
	statNs       int64
	stateNs      int64
	walkNs       int64
	readNs       int64
	parseNs      int64
	extractNs    int64
	dbNs         int64
	pass1Ns      int64
	pass2Ns      int64
	pass2Files   int64
	pass2Retries int64
	pass1Reruns  int64
	cacheHits    int64
	cacheMisses  int64
}

func parseBatchSize() int {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_BATCH_SIZE"))
	if v == "" {
		return 100 // default: flush every 100 files
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 100
	}
	return n
}

func parsePerFileIndexLogEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_INDEX_LOG")))
	return v == "1" || v == "true" || v == "yes"
}

func parseMaxFileSizeBytes() int64 {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_MAX_FILE_SIZE"))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func parseSkipPathSubstrings() []string {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_SKIP_PATH_SUBSTRINGS"))
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func shouldIgnoreFilePath(filePath string, skipPaths []string) bool {
	if len(skipPaths) == 0 {
		return false
	}
	low := strings.ToLower(filePath)
	for _, s := range skipPaths {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

func (i *Indexer) ignoreFilePath(filePath string) bool {
	return shouldIgnoreFilePath(filePath, i.skipPaths)
}

func parseProfileEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_PROFILE")))
	return v == "1" || v == "true" || v == "yes"
}

func (i *Indexer) resetProfile() {
	i.profileStats = profilingStats{}
}

func (i *Indexer) logProfileSummary(totalFiles int, totalDuration time.Duration) {
	statNs := atomic.LoadInt64(&i.profileStats.statNs)
	stateNs := atomic.LoadInt64(&i.profileStats.stateNs)
	walkNs := atomic.LoadInt64(&i.profileStats.walkNs)
	readNs := atomic.LoadInt64(&i.profileStats.readNs)
	parseNs := atomic.LoadInt64(&i.profileStats.parseNs)
	extractNs := atomic.LoadInt64(&i.profileStats.extractNs)
	dbNs := atomic.LoadInt64(&i.profileStats.dbNs)
	indexed := atomic.LoadInt64(&i.profileStats.filesIndexed)
	skipped := atomic.LoadInt64(&i.profileStats.filesSkipped)
	ignored := atomic.LoadInt64(&i.profileStats.filesIgnored)

	totalNs := totalDuration.Nanoseconds()
	if totalNs <= 0 {
		totalNs = 1
	}

	percent := func(ns int64) float64 {
		return (float64(ns) * 100) / float64(totalNs)
	}

	logger.Info(fmt.Sprintf(
		"Index profile: files_total=%d indexed=%d skipped=%d ignored=%d total=%s walk=%.1f%% stat=%.1f%% state=%.1f%% read=%.1f%% parse=%.1f%% extract=%.1f%% db=%.1f%%",
		totalFiles, indexed, skipped, ignored,
		totalDuration.String(),
		percent(walkNs), percent(statNs), percent(stateNs),
		percent(readNs), percent(parseNs), percent(extractNs), percent(dbNs),
	))
	logger.Info(fmt.Sprintf(
		"Two-pass profile: pass1=%s pass2=%s pass2_files=%d retries=%d pass1_reruns=%d cache_hits=%d cache_misses=%d",
		time.Duration(atomic.LoadInt64(&i.profileStats.pass1Ns)).String(),
		time.Duration(atomic.LoadInt64(&i.profileStats.pass2Ns)).String(),
		atomic.LoadInt64(&i.profileStats.pass2Files),
		atomic.LoadInt64(&i.profileStats.pass2Retries),
		atomic.LoadInt64(&i.profileStats.pass1Reruns),
		atomic.LoadInt64(&i.profileStats.cacheHits),
		atomic.LoadInt64(&i.profileStats.cacheMisses),
	))
}

type IndexerConfig struct {
	RootPath                string
	WorkspaceRoots          []string
	DBPath                  string
	StartupProgressCallback ProgressCallback
	FileContentReader       func(filePath string) ([]byte, error)
	StorageFactory          func(dbPath string) (*store.Storage, error)
	StubPaths               []string
}

func maxProcsFromRuntime() int {
	samples := []metrics.Sample{{Name: "/sched/gomaxprocs:threads"}}
	metrics.Read(samples)
	v := samples[0].Value.Uint64()
	if v == 0 {
		return 1
	}
	if v > uint64(^uint(0)>>1) {
		return int(^uint(0) >> 1)
	}
	return int(v)
}

func workersFromMaxProcs(maxProcs int) int {
	if maxProcs < 1 {
		return 1
	}
	if maxProcs > 4 {
		return maxProcs - 1
	}
	return maxProcs
}

func NewIndexer(config IndexerConfig) (*Indexer, error) {
	storageFactory := config.StorageFactory
	if storageFactory == nil {
		storageFactory = store.NewStorage
	}
	storage, err := storageFactory(config.DBPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create storage: %w", err)
	}

	maxProcs := maxProcsFromRuntime()
	workers := workersFromMaxProcs(maxProcs)

	ctx, cancel := context.WithCancel(context.Background())

	workspaceRoots := make([]string, 0, len(config.WorkspaceRoots))
	for _, r := range config.WorkspaceRoots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		workspaceRoots = append(workspaceRoots, r)
	}
	if len(workspaceRoots) == 0 {
		workspaceRoots = []string{config.RootPath}
	}

	idx := &Indexer{
		storage:           storage,
		rootPath:          config.RootPath,
		workspaceRoots:    workspaceRoots,
		workers:           workers,
		ctx:               ctx,
		cancel:            cancel,
		profile:           parseProfileEnabled(),
		batchSize:         parseBatchSize(),
		startupProgressCb: config.StartupProgressCallback,
		fileContentReader: config.FileContentReader,
		maxFileSize:       parseMaxFileSizeBytes(),
		skipPaths:         parseSkipPathSubstrings(),
		stubPaths:         append([]string(nil), config.StubPaths...),
		perFileIndexLog:   parsePerFileIndexLogEnabled(),
		pass1Cache:        newPass1ResultCache(pass1CacheLimit),
	}
	idx.lifecycleCond = sync.NewCond(&idx.lifecycleMu)
	return idx, nil
}

func (i *Indexer) flushBatch() error {
	// Serialize flushes so a concurrent Stop cannot observe an empty buffer
	// while an earlier flush is still committing it.
	i.flushMu.Lock()
	defer i.flushMu.Unlock()

	var batch []store.FileSymbols

	i.batchMu.Lock()
	if len(i.batchFiles) == 0 {
		i.batchMu.Unlock()
		return nil
	}
	batch = i.batchFiles
	i.batchFiles = nil
	i.batchMu.Unlock()

	err := i.storage.ReindexFiles(batch)
	for j := range batch {
		batch[j].Symbols = nil
	}
	return err
}

func (i *Indexer) addToBatch(file store.FileSymbols) error {
	var batch []store.FileSymbols

	i.batchMu.Lock()
	i.batchFiles = append(i.batchFiles, file)
	if len(i.batchFiles) >= i.batchSize {
		batch = i.batchFiles
		i.batchFiles = nil
	}
	i.batchMu.Unlock()

	if batch == nil {
		return nil
	}

	err := i.storage.ReindexFiles(batch)
	for j := range batch {
		batch[j].Symbols = nil
	}
	return err
}

// recreateIndexesIfDropped restores the full secondary index set after a bulk
// phase dropped it. Callers are serialized, so returning from this function
// means the full set is present (unless creation failed, in which case
// indexesDropped stays true and the next caller retries). It is safe to call
// from the startup finisher, Pass 2 workers and Stop.
func (i *Indexer) recreateIndexesIfDropped() {
	i.indexRecreateMu.Lock()
	defer i.indexRecreateMu.Unlock()

	if !i.indexesDropped.Load() {
		return
	}
	if err := i.storage.CreateIndexes(); err != nil {
		logger.Warn("failed to recreate indexes", "error", err)
		return
	}
	i.indexesDropped.Store(false)
}

// lifecycleCondLocked returns the lifecycle condition variable, creating it
// lazily for zero-value Indexers. Callers must hold lifecycleMu.
func (i *Indexer) lifecycleCondLocked() *sync.Cond {
	if i.lifecycleCond == nil {
		i.lifecycleCond = sync.NewCond(&i.lifecycleMu)
	}
	return i.lifecycleCond
}

// Start launches the initial scan and indexing workers. It is non-blocking.
// Concurrent calls and calls concurrent with Stop are serialized; a second
// Start while already started is an idempotent no-op, and Start after Stop
// returns an error instead of relaunching indexing on closed storage.
func (i *Indexer) Start() error {
	i.lifecycleMu.Lock()
	defer i.lifecycleMu.Unlock()
	defer i.lifecycleCondLocked().Broadcast()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}
	if i.started {
		return nil
	}
	i.started = true
	atomic.StoreInt32(&i.startedFlag, 1)

	logger.Info("starting indexer", "workers", i.workers, "path", i.rootPath)

	i.statChan = make(chan fileWithStat, 1000)
	i.filesToIndexChan = make(chan fileToIndex, 1000)
	i.indexingReady = make(chan struct{})
	i.indexingReadyOnce = sync.Once{}
	i.indexesDropped.Store(false)
	i.bulkLookup.Store(nil)
	i.initialDone = make(chan struct{})

	atomic.StoreInt64(&i.filesScanned, 0)
	atomic.StoreInt64(&i.filesUpToDate, 0)
	atomic.StoreInt64(&i.filesToIndex, 0)
	atomic.StoreInt64(&i.filesIndexed, 0)

	scheduler := i.ensureScheduler()
	scheduler.holdPass2UntilSealed()
	i.initialIdle = scheduler.idle()

	for w := 0; w < i.workers; w++ {
		i.wg.Add(1)
		go i.workerFileToIndex()
	}

	i.checkWg.Add(1)
	go i.checkFilesUpToDate()

	i.scanWg.Add(1)
	go i.scanProject()

	i.initWg.Add(1)
	go func() {
		defer i.initWg.Done()
		i.scanWg.Wait()
		i.checkWg.Wait()
		i.wg.Wait()
		// Pass 2 is held until the last Pass 1 batch is durable and the lookup
		// indexes are back, so it never observes a partially persisted file set.
		if err := i.flushBatch(); err != nil {
			logger.Error("failed to flush final pass 1 batch", "error", err)
		}
		// Build the immutable bulk lookup before sealPass1 releases initial
		// Pass 2. While the snapshot is usable, only idx_usages_file is needed
		// for the per-file usage replacement; every other lookup is served by
		// the snapshot. If the snapshot cannot be built, restore the full index
		// set first so the SQL fallback has all its lookup indexes.
		snapshot, snapErr := store.NewSnapshotLookup(i.storage)
		if snapErr != nil {
			logger.Warn("failed to build snapshot lookup; falling back to SQL", "error", snapErr)
			i.recreateIndexesIfDropped()
		} else {
			if i.indexesDropped.Load() {
				if err := i.storage.CreateUsageFileIndex(); err != nil {
					logger.Warn("failed to create partial initial-pass index; restoring full indexes", "error", err)
					i.recreateIndexesIfDropped()
				}
			}
			i.bulkLookup.Store(snapshot)
		}
		i.scheduler.sealPass1()
		i.waitInitialPass2Drained()
		// Initial Pass 2 is idle (including its final commit/cleanup), so no
		// task or pipeline operation can read the Pass 1 spill file
		// anymore: close and remove it before signalling readiness. A later
		// incremental spill creates a fresh temp file that Stop cleans up.
		i.pass1Cache.releaseSpill()
		i.bulkLookup.Store(nil)
		// Pass 2 is idle: restore the full index set before signalling
		// readiness so later SQL lookups (and the final invariants) never
		// observe the partial state.
		i.recreateIndexesIfDropped()
		close(i.initialDone)
		logger.Info("initial indexing complete, releasing memory to OS")
		debug.FreeOSMemory()
		store.ReleaseMemory()
	}()

	return nil
}

// WaitForReady blocks until the initial scan and all background indexing workers
// have finished. Useful in tests to ensure the initial scan of an empty directory
// completes before writing test files, preventing batch-accumulation races.
//
// WaitForReady is safe to call concurrently with Start: while the lifecycle has
// not launched yet it waits for Start (or Stop) so it never observes half
// initialized lifecycle fields and never returns before a concurrent Start's
// initial indexing finishes.
func (i *Indexer) WaitForReady() {
	i.lifecycleMu.Lock()
	cond := i.lifecycleCondLocked()
	for !i.started && !i.isStopped() {
		cond.Wait()
	}
	started := i.started
	stopped := i.isStopped()
	done := i.initialDone
	i.lifecycleMu.Unlock()

	if stopped || !started || done == nil {
		return
	}
	// Initial indexing may still be restoring the full index set after Pass 2
	// became idle; do not report readiness before that finished.
	<-done
}

// waitForStartedInitialReady waits for initial indexing only when Start has
// launched it. A never-started or stopped indexer has no initial scan, so the
// direct single-file paths keep working without Start.
func (i *Indexer) waitForStartedInitialReady() {
	i.lifecycleMu.Lock()
	started := i.started
	stopped := i.isStopped()
	done := i.initialDone
	i.lifecycleMu.Unlock()

	if stopped || !started || done == nil {
		return
	}
	<-done
}

// WorkspaceRoots returns a snapshot of the roots covered by this indexer.
func (i *Indexer) WorkspaceRoots() []string {
	i.workspaceRootsMu.RLock()
	defer i.workspaceRootsMu.RUnlock()

	return append([]string(nil), i.workspaceRoots...)
}

// AddWorkspaceRoot registers root and indexes PHP files that already exist under it. The
// indexing runs asynchronously so adding a large folder does not block the LSP handler.
func (i *Indexer) AddWorkspaceRoot(root string) {
	root = strings.TrimSpace(root)
	if root == "" {
		return
	}
	root = filepath.Clean(root)

	// Serialize registration with removal. The lock is held only for the
	// registration itself; the asynchronous scan takes its read lock later.
	i.reindexMu.Lock()
	i.workspaceRootsMu.Lock()
	for _, existing := range i.workspaceRoots {
		if filepath.Clean(existing) == root {
			i.workspaceRootsMu.Unlock()
			i.reindexMu.Unlock()
			return
		}
	}
	if i.rootGenerations == nil {
		i.rootGenerations = make(map[string]uint64)
	}
	i.rootGenerationSeq++
	generation := i.rootGenerationSeq
	i.rootGenerations[root] = generation
	i.workspaceRoots = append(i.workspaceRoots, root)
	i.workspaceRootsMu.Unlock()
	i.reindexMu.Unlock()

	go func() {
		if err := i.indexRoot(root, generation); err != nil {
			logger.Error("failed to index added workspace root", "root", root, "error", err)
		}
	}()
}

// RemoveWorkspaceRoot removes a workspace root and its persisted workspace rows.
// The write lock waits for any added-root scan to finish before cleaning storage.
func (i *Indexer) RemoveWorkspaceRoot(root string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	root = filepath.Clean(root)

	// Initial workers are not covered by reindexMu, so drain them first before
	// clearing rows. Otherwise their final flush can repopulate this root.
	i.waitForStartedInitialReady()

	i.reindexMu.Lock()
	defer i.reindexMu.Unlock()

	i.workspaceRootsMu.Lock()
	registered := false
	remaining := make([]string, 0, len(i.workspaceRoots))
	for _, existing := range i.workspaceRoots {
		if filepath.Clean(existing) == root {
			registered = true
		} else {
			remaining = append(remaining, existing)
		}
	}
	if !registered {
		i.workspaceRootsMu.Unlock()
		return nil
	}
	// Invalidate the registration before cleanup. A scan that was launched for
	// this registration must not be allowed to write into a later re-add.
	delete(i.rootGenerations, root)
	i.workspaceRootsMu.Unlock()

	if err := i.storage.ClearWorkspaceRoot(root, remaining); err != nil {
		return err
	}

	i.workspaceRootsMu.Lock()
	for n, existing := range i.workspaceRoots {
		if filepath.Clean(existing) == root {
			i.workspaceRoots = append(i.workspaceRoots[:n], i.workspaceRoots[n+1:]...)
			break
		}
	}
	i.workspaceRootsMu.Unlock()
	return nil
}

func (i *Indexer) workspaceRootGenerationMatches(root string, generation uint64) bool {
	root = filepath.Clean(root)
	i.workspaceRootsMu.RLock()
	defer i.workspaceRootsMu.RUnlock()
	return generation != 0 && i.rootGenerations[root] == generation
}

// indexRoot indexes PHP files already present under root without clearing existing state.
func (i *Indexer) indexRoot(root string, generation uint64) error {
	i.waitForStartedInitialReady()

	i.reindexMu.RLock()
	defer i.reindexMu.RUnlock()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}
	if !i.workspaceRootGenerationMatches(root, generation) {
		return nil
	}

	var files []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if i.shouldSkipDirectory(path) {
				return filepath.SkipDir
			}
			return nil
		}
		if i.shouldIndexFile(path) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to scan root: %w", err)
	}

	type rootPass1 struct {
		path    string
		outcome *pass1Outcome
	}
	pending := make([]rootPass1, 0, len(files))
	for _, filePath := range files {
		select {
		case <-i.ctx.Done():
			return fmt.Errorf("indexer stopped")
		default:
		}
		outcome, err := i.indexFile(filePath)
		if err != nil {
			logger.Error("failed to index file in added workspace root", "path", filePath, "error", err)
			continue
		}
		if outcome != nil {
			pending = append(pending, rootPass1{path: filePath, outcome: outcome})
		}
	}

	// Persist this root's Pass 1 symbols before any of its files release
	// cross-file Pass 2 resolution.
	if err := i.flushBatch(); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}

	if !i.hasStarted() {
		// Without an initial Pass 1 stream there is no scheduler to order Pass 2.
		var firstErr error
		lookup := store.NewLookup(i.storage)
		for _, p := range pending {
			select {
			case <-i.ctx.Done():
				return fmt.Errorf("indexer stopped")
			default:
			}
			err := i.resolveFileUsages(p.path, nil, false, lookup)
			i.pass1Cache.clearPayload(p.path)
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}

	// Register every file of the added root for Pass 2 before waiting so files
	// inside the root can depend on declarations indexed in the same root.
	scheduler := i.ensureScheduler()
	done := make([]<-chan struct{}, 0, len(pending))
	for _, p := range pending {
		done = append(done, scheduler.register(p.path, p.outcome.declared, p.outcome.deps, nil, false))
	}
	for _, ch := range done {
		select {
		case <-ch:
		case <-i.ctx.Done():
			return fmt.Errorf("indexer stopped")
		}
	}
	return nil
}

// Stop drains indexing, flushes pending work and closes storage exactly once.
// It is idempotent and serialized against Start: once Stop returns, Start
// cannot relaunch indexing.
func (i *Indexer) Stop() {
	i.lifecycleMu.Lock()
	defer i.lifecycleMu.Unlock()
	defer i.lifecycleCondLocked().Broadcast()

	// Make Stop() idempotent - safe to call multiple times
	i.stoppedMu.Lock()
	if i.stopped {
		i.stoppedMu.Unlock()
		logger.Warn("indexer already stopped, skipping")
		return
	}
	i.stopped = true
	i.stoppedMu.Unlock()

	logger.Info("stopping indexer")
	i.cancel()
	i.scanWg.Wait()
	i.checkWg.Wait()

	// filesToIndexChan: checkFilesUpToDate is responsible for closing this channel.

	i.indexingReadyOnce.Do(func() {
		if i.indexingReady != nil {
			close(i.indexingReady)
		}
	})

	i.wg.Wait()

	// Drain any in-flight single-file reindex operations before closing storage.
	// Taking the lock first also prevents a concurrent ReindexFile from starting
	// new Pass 2 executors while they are being stopped below.
	i.reindexMu.Lock()
	defer i.reindexMu.Unlock()

	// Persist the final partial Pass 1 batch before releasing Pass 2: the
	// scheduler close below lets queued Pass 2 work run, and it must not miss
	// symbols that are still buffered. The later flush is a defensive no-op.
	if err := i.flushBatch(); err != nil {
		logger.Error("failed to flush final batch", "error", err)
	}

	// Release scheduler waiters and stop Pass 2 executors. ReindexFile callers
	// holding the read lock above are waiting on scheduler completion, so they
	// are released here before storage closes.
	if i.scheduler != nil {
		i.scheduler.close()
	}
	i.pass2Wg.Wait()
	// All Pass 2 workers exited, so no further batch can be enqueued. Close
	// and drain the commit writer before readiness/spill/cleanup/shutdown so
	// no usage write or cleanup is still running when storage closes.
	i.closePass2Pipeline()
	i.initWg.Wait()
	// Every Pass 1 and Pass 2 worker is drained: close and remove any spill
	// file created after initial readiness and refuse later spills so Stop
	// never leaves the temp file behind.
	i.pass1Cache.shutdownSpill()

	// Flush any remaining batch symbols
	if err := i.flushBatch(); err != nil {
		logger.Error("failed to flush final batch", "error", err)
	}
	// A file whose Pass 2 never resolved must not remain marked up-to-date:
	// clear its persisted state so the next start recomputes declarations and
	// usages instead of trusting an unresolved index.
	if i.scheduler != nil {
		if unresolved := i.scheduler.closedUnresolvedFiles(); len(unresolved) > 0 {
			for _, filePath := range unresolved {
				if err := i.storage.ClearFile(filePath); err != nil {
					logger.Warn("failed to invalidate unresolved file on stop", "path", filePath, "error", err)
				}
			}
		}
	}
	// Release batch buffer memory
	i.batchMu.Lock()
	i.batchFiles = nil
	i.batchMu.Unlock()
	i.recreateIndexesIfDropped()
	// Force final WAL checkpoint to prevent WAL growth
	if _, err := i.storage.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		logger.Warn("failed to checkpoint WAL in Stop()", "error", err)
	}
	i.storage.Close()
}

func (i *Indexer) workerFileToIndex() {
	defer i.wg.Done()

	for {
		select {
		case <-i.ctx.Done():
			return
		case <-i.indexingReady:
			for f := range i.filesToIndexChan {
				select {
				case <-i.ctx.Done():
					return
				default:
				}
				i.indexPass1(f)
			}
			return
		}
	}
}

func (i *Indexer) checkFilesUpToDate() {
	defer i.checkWg.Done()
	defer func() {
		if i.filesToIndexChan != nil {
			close(i.filesToIndexChan)
		}
		i.indexingReadyOnce.Do(func() {
			if i.indexingReady != nil {
				close(i.indexingReady)
			}
		})
	}()

	batch := make([]store.FileCheckInfo, 0, 500)
	batchPaths := make([]fileToIndex, 0, 500)

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		upToDateMap, err := i.storage.BatchCheckFilesUpToDate(batch)
		if err != nil {
			return err
		}

		for idx := range batchPaths {
			f := batchPaths[idx]
			if upToDateMap[f.path] {
				atomic.AddInt64(&i.filesUpToDate, 1)
				i.reportStartupProgress(f.path)
				continue
			}

			atomic.AddInt64(&i.filesToIndex, 1)
			select {
			case i.filesToIndexChan <- f:
			case <-i.ctx.Done():
				return nil
			}
			i.reportStartupProgress(f.path)

			if atomic.LoadInt64(&i.filesToIndex) == 500 {
				i.indexingReadyOnce.Do(func() {
					if err := i.storage.DropIndexes(); err != nil {
						logger.Warn("failed to drop indexes", "error", err)
					}
					i.indexesDropped.Store(true)
					close(i.indexingReady)
				})
			}
		}

		batch = batch[:0]
		batchPaths = batchPaths[:0]
		return nil
	}

	for st := range i.statChan {
		atomic.AddInt64(&i.filesScanned, 1)

		mtimeNs := st.info.ModTime().UnixNano()
		size := st.info.Size()

		if (st.origin != string(store.OriginStub) && i.maxFileSize > 0 && size > i.maxFileSize) || i.ignoreFilePath(st.path) {
			if err := i.addToBatch(store.FileSymbols{FilePath: st.path, MtimeNs: mtimeNs, Size: size, Symbols: nil, Origin: st.origin, OriginRoot: st.originRoot}); err != nil {
				logger.Error("failed to batch clear ignored file symbols", "error", err)
			}
			i.reportStartupProgress(st.path)
			continue
		}

		batch = append(batch, store.FileCheckInfo{FilePath: st.path, MtimeNs: mtimeNs, Size: size, Origin: st.origin, OriginRoot: st.originRoot})
		batchPaths = append(batchPaths, fileToIndex{path: st.path, mtimeNs: mtimeNs, size: size, origin: st.origin, originRoot: st.originRoot})
		if len(batch) >= 500 {
			if err := flush(); err != nil {
				logger.Error("failed to batch check file state", "error", err)
			}
		}
	}

	if err := flush(); err != nil {
		logger.Error("failed to batch check file state", "error", err)
	}

	// If we never hit the threshold, allow indexing to start (or finish) without dropping indexes.
	i.indexingReadyOnce.Do(func() {
		if i.indexingReady != nil {
			close(i.indexingReady)
		}
	})
}

func (i *Indexer) reportStartupProgress(filePath string) {
	cb := i.startupProgressCb
	if cb == nil {
		return
	}
	total := int(atomic.LoadInt32(&i.startupTotal))
	if total <= 0 {
		return
	}

	current := int(atomic.AddInt32(&i.startupDone, 1))
	cb(current, total, filepath.Base(filePath))
	if current >= total {
		i.startupEndOnce.Do(func() {
			cb(total, total, "done")
		})
	}
}

func (i *Indexer) scanProject() {
	defer i.scanWg.Done()
	defer func() {
		if i.statChan != nil {
			close(i.statChan)
		}
	}()

	var files []fileWithStat
	workspaceRoots := i.WorkspaceRoots()
	validRoots := make([]string, 0, len(workspaceRoots))

	// Filter out empty or invalid workspace roots
	for _, root := range workspaceRoots {
		if root == "" {
			logger.Info("Skipping empty workspace root")
			continue
		}

		// Check if the path exists
		if _, err := os.Stat(root); os.IsNotExist(err) {
			logger.Info("Skipping non-existent workspace root", "path", root)
			continue
		}

		validRoots = append(validRoots, root)
	}

	if len(validRoots) == 0 {
		logger.Info("No valid workspace roots found for scanning")
		return
	}

	for _, root := range validRoots {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}

			if info.IsDir() {
				if i.shouldSkipDirectory(path) {
					return filepath.SkipDir
				}
				if i.isUnderStubRoot(path) {
					return filepath.SkipDir
				}
				return nil
			}

			if i.shouldIndexFile(path) {
				files = append(files, fileWithStat{path: path, info: info})
			}

			return nil
		})

		if err != nil {
			logger.Error("error scanning workspace root", "root", root, "error", err)
		}
	}

	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f.path] = true
	}
	for _, stubRoot := range i.stubPaths {
		info, err := os.Stat(stubRoot)
		if err != nil || !info.IsDir() {
			logger.Warn("stub root is missing or unreadable", "path", stubRoot, "error", err)
			continue
		}
		err = filepath.Walk(stubRoot, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				if i.shouldSkipDirectory(path) {
					return filepath.SkipDir
				}
				return nil
			}
			if seen[path] || !i.shouldIndexFile(path) {
				return nil
			}
			seen[path] = true
			files = append(files, fileWithStat{path: path, info: info, origin: string(store.OriginStub), originRoot: stubRoot})
			return nil
		})
		if err != nil {
			logger.Error("error scanning stub root", "root", stubRoot, "error", err)
		}
	}

	logger.Info("project scanning completed", "files", len(files), "roots", len(validRoots), "stubRoots", len(i.stubPaths))

	total := len(files)
	atomic.StoreInt32(&i.startupTotal, int32(total)) //nolint:gosec // file count fits int32
	if i.startupProgressCb != nil {
		atomic.StoreInt32(&i.startupDone, 0)
		i.startupEndOnce = sync.Once{}
		i.startupProgressCb(0, total, "Starting indexing...")
	}

	for _, f := range files {
		select {
		case i.statChan <- f:
		case <-i.ctx.Done():
			return
		}
	}
}

func (i *Indexer) shouldSkipDirectory(path string) bool {
	return ShouldSkipDirectory(path)
}

// ShouldSkipDirectory reports whether path is a directory excluded from indexing
// (for example dependency, VCS tooling, or cache directories).
func ShouldSkipDirectory(path string) bool {
	dirName := filepath.Base(path)
	skipDirs := []string{
		"node_modules", ".git", ".idea", ".vscode",
		"storage", "bootstrap/cache", "var/cache", "tmp/cache",
	}

	for _, skip := range skipDirs {
		if dirName == skip {
			return true
		}
	}
	return false
}

// FileContent returns a file's current content through the configured reader,
// falling back to disk. It is a read-only convenience for consumers that need
// the text behind indexed byte positions.
func (i *Indexer) FileContent(filePath string) ([]byte, error) {
	if i.fileContentReader != nil {
		if content, err := i.fileContentReader(filePath); err == nil {
			return content, nil
		}
	}
	return os.ReadFile(filePath)
}

func (i *Indexer) shouldIndexFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".php"
}

// isUnderStubRoot reports whether path is a configured stub root or inside one.
func (i *Indexer) isUnderStubRoot(path string) bool {
	for _, root := range i.stubPaths {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (i *Indexer) indexFile(filePath string) (*pass1Outcome, error) {
	statStart := time.Now()
	stat, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.statNs, time.Since(statStart).Nanoseconds())
	}

	return i.indexFileWithData(fileToIndex{path: filePath, mtimeNs: stat.ModTime().UnixNano(), size: stat.Size()})
}

func (i *Indexer) indexFileWithData(f fileToIndex) (*pass1Outcome, error) {
	filePath := f.path
	mtimeNs := f.mtimeNs
	size := f.size
	var err error

	if (f.origin != string(store.OriginStub) && i.maxFileSize > 0 && size > i.maxFileSize) || i.ignoreFilePath(filePath) {
		if err := i.addToBatch(store.FileSymbols{FilePath: filePath, MtimeNs: mtimeNs, Size: size, Symbols: nil, Origin: f.origin, OriginRoot: f.originRoot}); err != nil {
			return nil, fmt.Errorf("failed to batch clear ignored file symbols: %w", err)
		}
		if i.profile {
			atomic.AddInt64(&i.profileStats.filesIgnored, 1)
		}
		i.pass1Cache.remove(filePath)
		return nil, nil
	}

	readStart := time.Now()
	var content []byte
	switch {
	case f.hasContent:
		content = f.content
	case i.fileContentReader != nil:
		content, err = i.fileContentReader(filePath)
	default:
		content, err = os.ReadFile(filePath)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}
	if i.profile && !f.hasContent {
		atomic.AddInt64(&i.profileStats.readNs, time.Since(readStart).Nanoseconds())
	}

	parseStart := time.Now()
	doc, err := analysis.Parse(i.ctx, content, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse file: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.parseNs, time.Since(parseStart).Nanoseconds())
	}
	defer func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	}()

	extractStart := time.Now()
	symbols, rawSymbols, phpdocSymbols, deps, err := extractSemanticSymbols(doc)
	if err != nil {
		return nil, fmt.Errorf("failed to extract symbols: %w", err)
	}
	// Cycle 8 spill capture: the pre-Cycle-8 evicted-entry fallback re-ran
	// ExtractSymbols and ExtractPhpDocUsageSymbols in Pass 2, so a spilled
	// payload carries the raw extraction symbols (before local resolution), the
	// raw PHPDoc symbols (before FilePath assignment) and the full extraction
	// namespace state instead of the post-resolution in-memory cache fields.
	declared := analysis.DeclaredDependencyNames(symbols)
	needsPass2 := doc.HasPass2SensitiveUsage()
	if !needsPass2 {
		for idx := range phpdocSymbols {
			if len(phpdocSymbols[idx].FunctionCandidates) > 0 {
				needsPass2 = true
				break
			}
		}
	}
	hasUsages := containsUsageSymbol(symbols) || containsUsageSymbol(phpdocSymbols)
	var spillRawSymbols, spillRawPhpdocSymbols []analysis.Symbol
	var spillNamespaceState *analysis.DocumentNamespaceStateSnapshot
	if f.origin != string(store.OriginStub) && needsPass2 && hasUsages {
		// Capture spill-only fields for eligible entries. ExtractSymbols seeded
		// doc.nsInfo and doc.nsContextsCache, and the read-only namespace state
		// is unchanged by local resolution and PHPDoc extraction, so this
		// snapshot is the extraction namespace state the old fallback recreated.
		spillRawSymbols = slices.Clone(rawSymbols)
		spillRawPhpdocSymbols = slices.Clone(phpdocSymbols)
		spillNamespaceState = analysis.SnapshotDocumentNamespaceState(doc)
	}
	for idx := range phpdocSymbols {
		phpdocSymbols[idx].FilePath = filePath
	}
	batchSymbols := make([]analysis.Symbol, 0, len(symbols)+len(phpdocSymbols))
	batchSymbols = append(batchSymbols, symbols...)
	batchSymbols = append(batchSymbols, phpdocSymbols...)
	if i.profile {
		atomic.AddInt64(&i.profileStats.extractNs, time.Since(extractStart).Nanoseconds())
	}

	dbStart := time.Now()
	if err := i.addToBatch(store.FileSymbols{FilePath: filePath, MtimeNs: mtimeNs, Size: size, Symbols: batchSymbols, Deps: deps, Origin: f.origin, OriginRoot: f.originRoot}); err != nil {
		return nil, fmt.Errorf("failed to add symbols to batch: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.dbNs, time.Since(dbStart).Nanoseconds())
		atomic.AddInt64(&i.profileStats.filesIndexed, 1)
	}

	atomic.AddInt64(&i.filesIndexed, 1)

	if i.perFileIndexLog {
		logger.Debug("indexed file", "path", filePath, "symbols", len(symbols), "deps", len(deps))
	}

	entry := pass1CacheEntry{mtimeNs: mtimeNs, size: size}
	if f.origin != string(store.OriginStub) {
		entry.content = content
		entry.symbols = symbols
		entry.phpdocSymbols = phpdocSymbols
		entry.namespaceInfo = analysis.CachedNamespaceInfo(doc)
		entry.hasPayload = true
		entry.usageKnown = true
		entry.hasUsages = hasUsages
		// Only entries that still need Pass 2 computation with usage symbols
		// are worth spilling when their full payload is evicted.
		entry.needsPass2 = needsPass2
		entry.spillRawSymbols = spillRawSymbols
		entry.spillRawPhpdocSymbols = spillRawPhpdocSymbols
		entry.spillNamespaceState = spillNamespaceState
	}
	i.pass1Cache.put(filePath, entry)
	return &pass1Outcome{declared: declared, deps: deps, mtimeNs: mtimeNs, size: size, needsPass2: needsPass2}, nil
}

func (i *Indexer) Flush() error {
	return i.flushBatch()
}

func (i *Indexer) hasStarted() bool {
	return atomic.LoadInt32(&i.startedFlag) == 1
}

func (i *Indexer) isStopped() bool {
	i.stoppedMu.Lock()
	defer i.stoppedMu.Unlock()
	return i.stopped
}

// ReindexFile reindexes a single file from its current content source. It waits for the
// initial scan to finish so incremental work cannot be overwritten by stale scan output.
func (i *Indexer) ReindexFile(filePath string) error {
	i.waitForStartedInitialReady()

	i.reindexMu.RLock()
	defer i.reindexMu.RUnlock()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}

	// Persist any pending batch first so a previous stale entry for the same path cannot
	// be flushed together with the freshly parsed symbols.
	if err := i.flushBatch(); err != nil {
		return err
	}
	outcome, err := i.indexFile(filePath)
	if err != nil {
		return err
	}
	if err := i.flushBatch(); err != nil {
		return err
	}
	return i.schedulePass2(filePath, outcome, nil, false)
}

// ReindexFileContent reindexes filePath from the supplied content instead of from disk. It is
// used when an open editor buffer is canonical but the backing file no longer exists. The stored
// file state gets a zero mtime, so any real file at that path is always considered changed and
// is reindexed from disk.
func (i *Indexer) ReindexFileContent(filePath string, content []byte) error {
	i.waitForStartedInitialReady()

	i.reindexMu.RLock()
	defer i.reindexMu.RUnlock()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}

	if err := i.flushBatch(); err != nil {
		return err
	}
	outcome, err := i.indexFileWithData(fileToIndex{
		path:       filePath,
		size:       int64(len(content)),
		content:    content,
		hasContent: true,
	})
	if err != nil {
		return err
	}
	if err := i.flushBatch(); err != nil {
		return err
	}
	return i.schedulePass2(filePath, outcome, content, true)
}

// fileUsageWriter persists or collects one file's resolved usage rows. It is
// either the storage's direct per-file replace or the in-memory collector used
// by the bounded initial bulk batch commit.
type fileUsageWriter func(filePath string, symbols []analysis.Symbol) error

// resolveFileUsages runs Pass 2 for one file against the current index
// snapshot: reuse the content and extracted symbols captured during Pass 1
// when they still match, resolve receivers across files, and replace the
// file's usage rows transactionally. A failure leaves the old rows intact.
func (i *Indexer) resolveFileUsages(filePath string, content []byte, hasContent bool, lookup analysis.TypeLookup) error {
	return i.resolveFileUsagesWithWriter(filePath, content, hasContent, lookup, i.storage.ReplaceFileUsages)
}

// resolveFileUsagesWithWriter is resolveFileUsages with an explicit usage
// writer, so the initial bulk pass can collect and batch writes while
// incremental paths keep writing directly.
func (i *Indexer) resolveFileUsagesWithWriter(filePath string, content []byte, hasContent bool, lookup analysis.TypeLookup, write fileUsageWriter) error {
	if i.ignoreFilePath(filePath) {
		return nil
	}

	entry, cacheOK := i.pass1Cache.get(filePath)
	useCached := cacheOK && entry.hasPayload
	spilledRawReuse := false
	var spilledNamespaceState *analysis.DocumentNamespaceStateSnapshot
	if useCached {
		if hasContent {
			useCached = bytes.Equal(entry.content, content)
		} else if info, err := os.Stat(filePath); err != nil ||
			info.ModTime().UnixNano() != entry.mtimeNs || info.Size() != entry.size {
			useCached = false
		}
	} else if cacheOK && entry.spill.valid() {
		// The payload was evicted into the spill file. The metadata entry is
		// validated against disk exactly like the in-memory cached path and
		// only then is the spilled record trusted; any read/decode failure
		// leaves useCached false so the source-read/extract fallback runs.
		metadataMatches := hasContent
		if !hasContent {
			if info, err := os.Stat(filePath); err == nil &&
				info.ModTime().UnixNano() == entry.mtimeNs && info.Size() == entry.size {
				metadataMatches = true
			}
		}
		if metadataMatches {
			if payload, ok := i.loadSpilledPass1Payload(filePath, entry); ok {
				entry.content = payload.content
				entry.symbols = payload.symbols
				entry.phpdocSymbols = payload.phpdocSymbols
				useCached = !hasContent || bytes.Equal(entry.content, content)
				if useCached {
					// Reuse the raw extraction payload exactly like the old
					// evicted-entry fallback, seeded onto the fresh document.
					spilledRawReuse = true
					spilledNamespaceState = payload.namespaceState
				}
			}
		}
	}

	// A cached payload without any usage symbol cannot produce usage rows, so
	// skip the read/parse/extract/resolve work but still replace the file's
	// usages with an empty list to delete stale rows. The symbol scan keeps the
	// shortcut sound for entries that did not record hasUsages.
	if useCached && !entry.hasUsages && !containsUsageSymbol(entry.symbols) && !containsUsageSymbol(entry.phpdocSymbols) {
		if err := write(filePath, nil); err != nil {
			return fmt.Errorf("failed to replace usages: %w", err)
		}
		return nil
	}

	// A payload-evicted entry that explicitly recorded zero usages is still
	// authoritative while the disk stat matches what Pass 1 saw. Only content
	// from disk can be validated without the evicted payload, so supplied
	// content (hasContent) always falls through to the normal path.
	if cacheOK && !entry.hasPayload && entry.usageKnown && !entry.hasUsages && !hasContent {
		if info, err := os.Stat(filePath); err == nil &&
			info.ModTime().UnixNano() == entry.mtimeNs && info.Size() == entry.size {
			if err := write(filePath, nil); err != nil {
				return fmt.Errorf("failed to replace usages: %w", err)
			}
			return nil
		}
	}

	if useCached && !hasContent {
		content = entry.content
	}
	if !useCached && !hasContent {
		var err error
		if i.fileContentReader != nil {
			content, err = i.fileContentReader(filePath)
		} else {
			content, err = os.ReadFile(filePath)
		}
		if err != nil {
			return fmt.Errorf("failed to read file for pass 2: %w", err)
		}
	}

	doc, err := analysis.Parse(i.ctx, content, filePath)
	if err != nil {
		return fmt.Errorf("failed to parse file for pass 2: %w", err)
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}

	var symbols []analysis.Symbol
	var phpdocSymbols []analysis.Symbol
	var cachedNamespaceInfo *analysis.NamespaceInfo
	if useCached && spilledRawReuse {
		// Exact pre-Cycle-8 evicted-entry fallback parity: seed the fresh
		// document with the cached extraction namespace state, use the raw
		// extraction symbols and raw PHPDoc symbols, and pass a nil namespace
		// override to the resolvers (they then read the seeded document state).
		analysis.RestoreDocumentNamespaceState(doc, spilledNamespaceState)
		symbols = entry.symbols
		phpdocSymbols = entry.phpdocSymbols
		cachedNamespaceInfo = nil
	} else if useCached {
		symbols = entry.symbols
		phpdocSymbols = entry.phpdocSymbols
		cachedNamespaceInfo = entry.namespaceInfo
	} else {
		symbols, err = analysis.ExtractSymbols(doc)
		if err != nil {
			return fmt.Errorf("failed to extract symbols for pass 2: %w", err)
		}
		phpdocSymbols = analysis.ExtractPhpDocUsageSymbols(doc)
	}
	symbols = analysis.ResolveUsageTypesAndFunctionCallUsages(doc, symbols, lookup, cachedNamespaceInfo)
	phpdocSymbols = analysis.ResolvePhpDocFunctionUsageSymbols(phpdocSymbols, lookup)
	allSymbols := make([]analysis.Symbol, 0, len(symbols)+len(phpdocSymbols))
	allSymbols = append(allSymbols, symbols...)
	for _, s := range phpdocSymbols {
		s.FilePath = filePath
		allSymbols = append(allSymbols, s)
	}

	if err := write(filePath, allSymbols); err != nil {
		return fmt.Errorf("failed to replace usages: %w", err)
	}
	return nil
}

// RemoveFile clears all indexed state associated with filePath (symbols, usages, file state,
// and inheritance/implementation rows for classes defined in it).
func (i *Indexer) RemoveFile(filePath string) error {
	i.waitForStartedInitialReady()

	i.reindexMu.RLock()
	defer i.reindexMu.RUnlock()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}

	if err := i.flushBatch(); err != nil {
		return err
	}
	return i.storage.ClearFile(filePath)
}

type ProgressCallback func(current, total int, message string)

type reindexResult struct {
	filePath string
	mtimeNs  int64
	size     int64
	symbols  []analysis.Symbol
	deps     []string
	ignored  bool
	err      error
}

// extractSemanticSymbols is the single semantic extraction path used by both
// initial indexing and full reindexing. The raw symbols are returned separately
// because initial indexing may retain them for its Pass 2 spill payload.
func extractSemanticSymbols(doc *analysis.Document) (symbols, rawSymbols, phpdocSymbols []analysis.Symbol, deps []string, err error) {
	rawSymbols, err = analysis.ExtractSymbols(doc)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	symbols, deps = analysis.ResolveLocalUsageTypesWithDeps(doc, rawSymbols)
	phpdocSymbols = analysis.ExtractPhpDocUsageSymbols(doc)
	return symbols, rawSymbols, phpdocSymbols, deps, nil
}

func (i *Indexer) buildReindexResult(filePath string) reindexResult {
	statStart := time.Now()
	stat, err := os.Stat(filePath)
	if err != nil {
		return reindexResult{filePath: filePath, err: fmt.Errorf("failed to stat file: %w", err)}
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.statNs, time.Since(statStart).Nanoseconds())
	}

	mtimeNs := stat.ModTime().UnixNano()
	size := stat.Size()

	if (i.maxFileSize > 0 && size > i.maxFileSize) || i.ignoreFilePath(filePath) {
		return reindexResult{filePath: filePath, mtimeNs: mtimeNs, size: size, ignored: true}
	}

	readStart := time.Now()
	var content []byte
	if i.fileContentReader != nil {
		content, err = i.fileContentReader(filePath)
	} else {
		content, err = os.ReadFile(filePath)
	}
	if err != nil {
		return reindexResult{filePath: filePath, err: fmt.Errorf("failed to read file: %w", err)}
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.readNs, time.Since(readStart).Nanoseconds())
	}

	parseStart := time.Now()
	doc, err := analysis.Parse(i.ctx, content, filePath)
	if err != nil {
		return reindexResult{filePath: filePath, err: fmt.Errorf("failed to parse file: %w", err)}
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.parseNs, time.Since(parseStart).Nanoseconds())
	}
	defer func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	}()

	extractStart := time.Now()
	symbols, _, phpdocSymbols, deps, err := extractSemanticSymbols(doc)
	if err != nil {
		return reindexResult{filePath: filePath, err: fmt.Errorf("failed to extract symbols: %w", err)}
	}
	for idx := range phpdocSymbols {
		phpdocSymbols[idx].FilePath = filePath
	}
	symbols = append(symbols, phpdocSymbols...)
	if i.profile {
		atomic.AddInt64(&i.profileStats.extractNs, time.Since(extractStart).Nanoseconds())
	}

	return reindexResult{filePath: filePath, mtimeNs: mtimeNs, size: size, symbols: symbols, deps: deps}
}

func (i *Indexer) ReindexAll(progressCallback ProgressCallback) error {
	// Wait for a started indexer's initial Pass 1/Pass 2 work to finish before
	// clearing and rebuilding the index. An unstarted indexer has no initial
	// scan to wait for.
	i.waitForStartedInitialReady()

	// Serialize with Stop and single-file reindex paths so storage is neither
	// closed nor concurrently mutated while the full rebuild is in flight.
	i.reindexMu.Lock()
	defer i.reindexMu.Unlock()

	if i.isStopped() {
		return fmt.Errorf("indexer stopped")
	}

	logger.Info("starting full reindex", "workers", i.workers)
	if i.profile {
		i.resetProfile()
	}
	reindexStart := time.Now()

	if err := i.storage.ClearAll(); err != nil {
		return fmt.Errorf("failed to clear storage: %w", err)
	}
	if err := i.storage.DropIndexes(); err != nil {
		logger.Warn("failed to drop indexes", "error", err)
	}

	var files []string
	walkStart := time.Now()
	err := filepath.Walk(i.rootPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if i.shouldSkipDirectory(path) {
				return filepath.SkipDir
			}
			return nil
		}
		if i.shouldIndexFile(path) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to scan project: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.walkNs, time.Since(walkStart).Nanoseconds())
	}

	total := len(files)
	if progressCallback != nil {
		progressCallback(0, total, "Starting indexing...")
	}

	jobs := make(chan string, i.workers*2)
	results := make(chan reindexResult, i.workers*2)

	var workersWG sync.WaitGroup
	for w := 0; w < i.workers; w++ {
		workersWG.Add(1)
		go func() {
			defer workersWG.Done()
			for filePath := range jobs {
				select {
				case <-i.ctx.Done():
					return
				default:
				}
				results <- i.buildReindexResult(filePath)
			}
		}()
	}

	go func() {
		for _, filePath := range files {
			select {
			case jobs <- filePath:
			case <-i.ctx.Done():
				close(jobs)
				return
			}
		}
		close(jobs)
	}()

	go func() {
		workersWG.Wait()
		close(results)
	}()

	processed := 0
	batch := make([]store.FileSymbols, 0, i.batchSize)
	flushBatch := func() {
		if len(batch) == 0 {
			return
		}
		dbStart := time.Now()
		if err := i.storage.ReindexFiles(batch); err != nil {
			logger.Error("failed to batch index files", "count", len(batch), "error", err)
		} else if i.profile {
			atomic.AddInt64(&i.profileStats.dbNs, time.Since(dbStart).Nanoseconds())
		}
		for j := range batch {
			batch[j].Symbols = nil
		}
		batch = batch[:0]
	}
	defer flushBatch()
	for res := range results {
		processed++

		if res.err != nil {
			logger.Error("failed to index file", "path", res.filePath, "error", res.err)
			if progressCallback != nil {
				progressCallback(processed, total, filepath.Base(res.filePath))
			}
			continue
		}

		batch = append(batch, store.FileSymbols{FilePath: res.filePath, MtimeNs: res.mtimeNs, Size: res.size, Symbols: res.symbols, Deps: res.deps})
		if len(batch) >= i.batchSize {
			flushBatch()
		}
		if i.profile {
			atomic.AddInt64(&i.profileStats.filesIndexed, 1)
		}

		if progressCallback != nil {
			progressCallback(processed, total, filepath.Base(res.filePath))
		}
	}

	flushBatch()
	if err := i.storage.CreateIndexes(); err != nil {
		logger.Warn("failed to recreate indexes", "error", err)
	}
	if len(files) > 0 {
		lookup := store.NewLookup(i.storage)
		for _, filePath := range files {
			if err := i.resolveFileUsages(filePath, nil, false, lookup); err != nil {
				logger.Error("failed to resolve usages after full reindex", "path", filePath, "error", err)
			}
		}
	}

	select {
	case <-i.ctx.Done():
		return fmt.Errorf("indexer stopped")
	default:
	}

	if progressCallback != nil {
		progressCallback(total, total, "Indexing completed")
	}

	logger.Info("full reindex completed", "files", total)
	if i.profile {
		i.logProfileSummary(total, time.Since(reindexStart))
	}
	debug.FreeOSMemory()
	store.ReleaseMemory()
	return nil
}

const (
	// pass1CacheLimit bounds the lightweight Pass 1 metadata FIFO (mtime/size
	// plus the usage flags used for change detection and the Pass 2 zero-usage
	// and safe-skip fast paths) at 100,000 entries, so a typical full corpus
	// keeps its metadata entries across Pass 1 and Pass 2. This is independent
	// of pass1PayloadCacheLimit, which separately bounds retained full payloads.
	pass1CacheLimit = 100000
	// pass1PayloadCacheLimit bounds how many full Pass 1 payloads (content and
	// extracted symbols) stay in memory between Pass 1 and Pass 2. Metadata for
	// change detection remains in the larger FIFO bounded by pass1CacheLimit
	// (100,000 entries) and is lightweight. Evicting a payload spills
	// the raw extraction symbols, raw PHPDoc symbols and extraction namespace
	// state to a temporary file so initial Pass 2 can mimic the old fallback
	// without re-reading/re-extracting, but only for entries that still need
	// Pass 2 computation and recorded usage symbols (needsPass2 && hasUsages);
	// safe, zero-usage and cache-miss entries keep the re-read/re-extract
	// fallback.
	pass1PayloadCacheLimit = 128
	// pass2MaxAttempts bounds retries of a failing Pass 2 before the file is
	// reported incomplete and indexing continues.
	pass2MaxAttempts = 3
	// pass2BatchMaxFiles bounds the leading bulk Pass 2 run claimed per worker
	// batch, and pass2BatchMaxSymbols bounds the captured symbol slices held
	// pending until the batch transaction commits.
	pass2BatchMaxFiles   = 64
	pass2BatchMaxSymbols = 4096
	// pass2CommitQueueBatches bounds how many prepared bulk usage batches may
	// wait for the serial commit writer. Every batch is already bounded by
	// pass2BatchMaxFiles and pass2BatchMaxSymbols, so the queue plus one
	// pending batch per Pass 2 worker bounds captured usage memory and applies
	// backpressure to preparation.
	pass2CommitQueueBatches = 4
	// maxPass1Generations bounds Pass 1 reruns triggered by one change chain
	// where the file keeps changing between passes. It is not a lifetime
	// generation counter: a fresh registration starts a new rerun budget.
	maxPass1Generations = 3
)

// pass1Outcome is what Pass 2 scheduling needs to know about a finished
// Pass 1 file.
type pass1Outcome struct {
	declared []string
	deps     []string
	mtimeNs  int64
	size     int64
	// needsPass2 reports that Pass 1 observed code usage forms or PHPDoc
	// function-link candidates that Pass 2 cross-file lookup can rewrite or
	// drop. Safe files keep their durable Pass 1 usage rows during the initial
	// bulk Pass 2; incremental paths always resolve.
	needsPass2 bool
}

type pass1CacheEntry struct {
	mtimeNs    int64
	size       int64
	hasPayload bool
	// usageKnown reports whether hasUsages was computed for this entry. It is
	// kept when the payload is evicted so Pass 2 can still distinguish a known
	// zero-usage file from one whose status is unknown (stub or legacy entry).
	usageKnown    bool
	hasUsages     bool
	content       []byte
	symbols       []analysis.Symbol
	phpdocSymbols []analysis.Symbol
	namespaceInfo *analysis.NamespaceInfo
	// needsPass2 reports that Pass 1 observed Pass 2 sensitive usage forms or
	// PHPDoc function-link candidates. Together with hasUsages it marks the
	// entries whose evicted payload is worth spilling for Pass 2 reuse; safe
	// and zero-usage entries are never spilled.
	needsPass2 bool
	// The spill-only capture fields reproduce the pre-Cycle-8 evicted-entry
	// fallback in Pass 2: raw extraction symbols (before local resolution), raw
	// PHPDoc symbols (before FilePath assignment) and the full extraction
	// namespace state (document NamespaceInfo + per-range namespace contexts).
	// They are held alongside the bounded in-memory payload fields and are
	// cleared whenever that payload is spilled, dropped, cleared or removed.
	spillRawSymbols       []analysis.Symbol
	spillRawPhpdocSymbols []analysis.Symbol
	spillNamespaceState   *analysis.DocumentNamespaceStateSnapshot
	// spill references the spilled copy of an evicted payload, if any. It is
	// released whenever the payload or the whole metadata entry is cleared.
	spill spillRecordRef
}

// containsUsageSymbol reports whether symbols include a usage that Pass 2 must
// resolve and persist.
func containsUsageSymbol(symbols []analysis.Symbol) bool {
	for idx := range symbols {
		if symbols[idx].Kind == analysis.SymbolKindUsage {
			return true
		}
	}
	return false
}

// pass1ResultCache is a bounded FIFO of Pass 1 file states. Lightweight
// metadata entries are bounded by max (pass1CacheLimit = 100,000) so change
// detection and the Pass 2 zero-usage/safe-skip fast paths cover a typical
// corpus, while full payloads (content and extracted symbols) are separately
// bounded by maxPayloads (pass1PayloadCacheLimit = 128) so a large project
// cannot pin every file's payload in memory until Pass 2 drains. Evicting a
// payload spills its raw extraction symbols, raw PHPDoc symbols and extraction
// namespace state to a temporary file when the entry is eligible for reuse
// (needsPass2 && hasUsages), so initial Pass 2 reproduces the old
// source-read/re-extract fallback semantics without re-reading or
// re-extracting; safe-skip, zero-usage and cache-miss entries keep the
// source-read/re-extract fallback.
type pass1ResultCache struct {
	mu           sync.Mutex
	entries      map[string]pass1CacheEntry
	order        []string
	payloadOrder []string
	max          int
	maxPayloads  int
	// spill holds evicted eligible payloads for Pass 2 reuse. It is created
	// lazily on the first spill and cleaned up at initial readiness and Stop.
	spill *pass1SpillStore
}

func newPass1ResultCache(max int) *pass1ResultCache {
	maxPayloads := pass1PayloadCacheLimit
	if max > 0 && maxPayloads > max {
		maxPayloads = max
	}
	return &pass1ResultCache{
		entries:     make(map[string]pass1CacheEntry),
		max:         max,
		maxPayloads: maxPayloads,
		spill:       newPass1SpillStore(),
	}
}

func (c *pass1ResultCache) put(path string, entry pass1CacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.entries[path]; !ok {
		if len(c.order) >= c.max {
			oldest := c.order[0]
			c.order = c.order[1:]
			c.removePayloadOrderLocked(oldest)
			c.dropPayloadLocked(oldest)
			delete(c.entries, oldest)
		}
		c.order = append(c.order, path)
	}

	if !entry.hasPayload {
		entry.hasPayload = false
		// Keep lightweight usage metadata (usageKnown/hasUsages) while
		// dropping only the full payload fields.
		entry.content = nil
		entry.symbols = nil
		entry.phpdocSymbols = nil
		entry.namespaceInfo = nil
		entry.spillRawSymbols = nil
		entry.spillRawPhpdocSymbols = nil
		entry.spillNamespaceState = nil
		c.removePayloadOrderLocked(path)
		c.entries[path] = entry
		return
	}

	// Track payload retention in insertion order so the oldest full payloads
	// are released while their metadata stays for change detection.
	c.removePayloadOrderLocked(path)
	c.payloadOrder = append(c.payloadOrder, path)
	c.entries[path] = entry
	for len(c.payloadOrder) > c.maxPayloads {
		oldest := c.payloadOrder[0]
		c.payloadOrder = c.payloadOrder[1:]
		c.evictPayloadLocked(oldest)
	}
}

func (c *pass1ResultCache) get(path string) (pass1CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[path]
	return entry, ok
}

func (c *pass1ResultCache) removePayloadOrderLocked(path string) {
	for idx, p := range c.payloadOrder {
		if p == path {
			c.payloadOrder = append(c.payloadOrder[:idx], c.payloadOrder[idx+1:]...)
			return
		}
	}
}

// evictPayloadLocked releases one in-memory payload for a metadata entry that
// stays in the cache. Eligible entries (needsPass2 && hasUsages) spill their
// raw extraction symbols, raw PHPDoc symbols and extraction namespace state
// first so initial Pass 2 reproduces the pre-Cycle-8 fallback without
// re-reading or re-extracting; a spill failure leaves no reference and Pass 2
// falls back to the source read+extract. Safe-skip and zero-usage entries are
// never spilled.
func (c *pass1ResultCache) evictPayloadLocked(path string) {
	entry, ok := c.entries[path]
	if !ok || !entry.hasPayload {
		return
	}
	if entry.needsPass2 && entry.hasUsages && c.spill != nil && entry.spillNamespaceState != nil {
		if ref, ok := c.spill.append(path, spilledPass1Payload{
			content:        entry.content,
			symbols:        entry.spillRawSymbols,
			phpdocSymbols:  entry.spillRawPhpdocSymbols,
			namespaceState: entry.spillNamespaceState,
		}); ok {
			entry.hasPayload = false
			entry.content = nil
			entry.symbols = nil
			entry.phpdocSymbols = nil
			entry.namespaceInfo = nil
			entry.spillRawSymbols = nil
			entry.spillRawPhpdocSymbols = nil
			entry.spillNamespaceState = nil
			entry.spill = ref
			c.entries[path] = entry
			return
		}
	}
	c.dropPayloadLocked(path)
}

func (c *pass1ResultCache) dropPayloadLocked(path string) {
	entry, ok := c.entries[path]
	if !ok {
		return
	}
	if !entry.hasPayload && !entry.spill.valid() &&
		entry.spillRawSymbols == nil && entry.spillRawPhpdocSymbols == nil &&
		entry.spillNamespaceState == nil {
		return
	}
	entry.hasPayload = false
	// Preserve usageKnown/hasUsages so the metadata-only zero-usage fast
	// path still works after payload eviction.
	entry.content = nil
	entry.symbols = nil
	entry.phpdocSymbols = nil
	entry.namespaceInfo = nil
	entry.spillRawSymbols = nil
	entry.spillRawPhpdocSymbols = nil
	entry.spillNamespaceState = nil
	// Release any spilled reference so a cleared payload can never reopen
	// stale spill data.
	entry.spill = spillRecordRef{}
	c.entries[path] = entry
}

// releaseSpill closes and removes the current spill file, invalidating every
// outstanding record reference. A later spill lazily creates a fresh file.
func (c *pass1ResultCache) releaseSpill() {
	if c == nil || c.spill == nil {
		return
	}
	c.spill.release()
}

// shutdownSpill closes and removes the spill file and refuses later spills.
func (c *pass1ResultCache) shutdownSpill() {
	if c == nil || c.spill == nil {
		return
	}
	c.spill.shutdown()
}

func (c *pass1ResultCache) clearPayload(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removePayloadOrderLocked(path)
	c.dropPayloadLocked(path)
}

func (c *pass1ResultCache) remove(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[path]; !ok {
		return
	}
	// Release any retained payload/spill capture fields before dropping the
	// metadata entry.
	c.removePayloadOrderLocked(path)
	c.dropPayloadLocked(path)
	delete(c.entries, path)
	for idx, p := range c.order {
		if p == path {
			c.order = append(c.order[:idx], c.order[idx+1:]...)
			break
		}
	}
}

// ensureScheduler lazily creates the two-pass scheduler and its Pass 2
// executors. ReindexFile can run without Start, so this cannot live only in
// Start; Stop closes the scheduler exactly once.
func (i *Indexer) ensureScheduler() *passScheduler {
	i.schedulerOnce.Do(func() {
		i.scheduler = newPassScheduler()
		ch := make(chan []*pass2UsageEntry, pass2CommitQueueBatches)
		i.pass2StateMu.Lock()
		i.pass2CommitCh = ch
		i.pass2StateCond = sync.NewCond(&i.pass2StateMu)
		i.pass2StateMu.Unlock()
		i.pass2WriterWg.Add(1)
		go i.pass2CommitWriter(ch)
		for w := 0; w < i.workers; w++ {
			i.pass2Wg.Add(1)
			go i.pass2Worker()
		}
	})
	return i.scheduler
}

// indexPass1 indexes one file and registers its Pass 1 completion with the
// scheduler. During initial indexing Pass 2 is held until sealPass1, so the
// batch does not have to be flushed per file; addToBatch still flushes at
// batchSize and Start flushes the final partial batch before releasing Pass 2.
func (i *Indexer) indexPass1(f fileToIndex) {
	passStart := time.Now()
	defer func() { atomic.AddInt64(&i.profileStats.pass1Ns, time.Since(passStart).Nanoseconds()) }()
	outcome, err := i.indexFileWithData(f)
	if err != nil {
		logger.Error("failed to index file", "path", f.path, "error", err)
		return
	}
	if outcome == nil {
		return
	}
	if f.origin == string(store.OriginStub) {
		// Stub usages are never resolved, but their declarations must release
		// workspace files waiting on them.
		i.ensureScheduler().registerStub(f.path, outcome.declared)
		return
	}
	i.ensureScheduler().registerWithNeedsPass2(f.path, outcome.declared, outcome.deps, nil, false, outcome.needsPass2)
}

// schedulePass2 registers a file for Pass 2 and waits for it. Waiting keeps the
// ReindexFile contract that usages are current when the call returns; the
// scheduler itself never blocks a worker on a dependency.
func (i *Indexer) schedulePass2(filePath string, outcome *pass1Outcome, content []byte, hasContent bool) error {
	if outcome == nil {
		return nil
	}
	if !i.hasStarted() {
		// Without an initial scan there is no Pass 1 stream to wait on, so
		// resolving directly preserves single-file ReindexFile semantics.
		defer i.pass1Cache.clearPayload(filePath)
		return i.resolveFileUsages(filePath, content, hasContent, store.NewLookup(i.storage))
	}
	done := i.ensureScheduler().register(filePath, outcome.declared, outcome.deps, content, hasContent)
	select {
	case <-done:
		return nil
	case <-i.ctx.Done():
		return fmt.Errorf("indexer stopped")
	}
}

// markPass2WorkActive records that a worker is executing a claimed task batch.
// The initial readiness barrier uses it together with pass2PendingCommits so
// spill/cache are not released while a superseded or final cleanup is still
// touching them.
func (i *Indexer) markPass2WorkActive() {
	i.pass2StateMu.Lock()
	i.pass2Active++
	i.pass2StateMu.Unlock()
}

func (i *Indexer) markPass2WorkIdle() {
	i.pass2StateMu.Lock()
	i.pass2Active--
	if i.pass2Active == 0 && i.pass2PendingCommits == 0 && i.pass2StateCond != nil {
		i.pass2StateCond.Broadcast()
	}
	i.pass2StateMu.Unlock()
}

// waitPass2PipelineQuiescent blocks until no Pass 2 worker is executing a
// claimed batch and every batch handed to the commit writer (including its
// commit/fallback/cleanup and symbol release) has finished.
func (i *Indexer) waitPass2PipelineQuiescent() {
	i.pass2StateMu.Lock()
	defer i.pass2StateMu.Unlock()
	for i.pass2Active > 0 || i.pass2PendingCommits > 0 {
		if i.pass2StateCond == nil {
			return
		}
		i.pass2StateCond.Wait()
	}
}

// waitInitialPass2Drained waits until the initial bulk Pass 2 is idle, its
// workers (when stopping) and commit pipeline are quiescent, and no new idle
// epoch opened meanwhile. It mirrors the old <-initialIdle wait but also
// covers delayed offline cleanup in the commit writer.
func (i *Indexer) waitInitialPass2Drained() {
	if i.initialIdle != nil {
		<-i.initialIdle
	}
	for {
		if i.isStopped() {
			// close() releases the idle wait while Pass 2 workers may still
			// be draining queued tasks. Stop adds no more workers after this
			// point, so waiting here keeps spill/cache alive for the drain.
			i.pass2Wg.Wait()
		}
		if i.scheduler != nil {
			i.scheduler.waitIdle()
		}
		i.waitPass2PipelineQuiescent()
		if i.scheduler == nil || i.scheduler.idleNow() {
			return
		}
	}
}

// enqueuePass2CommitBatch hands a bounded prepared usage batch to the serial
// commit writer, applying backpressure when the queue is full. Without a
// pipeline (manually assigned test schedulers) it commits synchronously.
func (i *Indexer) enqueuePass2CommitBatch(entries []*pass2UsageEntry) {
	if len(entries) == 0 {
		return
	}
	i.pass2StateMu.Lock()
	ch := i.pass2CommitCh
	if ch == nil {
		i.pass2StateMu.Unlock()
		i.commitBulkPass2Entries(entries)
		for _, entry := range entries {
			entry.symbols = nil
		}
		return
	}
	i.pass2PendingCommits++
	i.pass2StateMu.Unlock()

	ch <- entries
}

// pass2CommitWriter is the single serial consumer of prepared bulk usage
// batches. Preparation workers keep resolving the next claimed batch while
// this goroutine writes storage transactions and performs the post-commit
// fallback/cleanup, mirroring the old synchronous commitPending path exactly.
func (i *Indexer) pass2CommitWriter(ch chan []*pass2UsageEntry) {
	defer i.pass2WriterWg.Done()
	for entries := range ch {
		i.commitBulkPass2Entries(entries)
		// Release captured symbols promptly once commit/fallback cleanup
		// finished, matching the old pending-batch reset.
		for _, entry := range entries {
			entry.symbols = nil
		}
		i.pass2StateMu.Lock()
		i.pass2PendingCommits--
		if i.pass2Active == 0 && i.pass2PendingCommits == 0 && i.pass2StateCond != nil {
			i.pass2StateCond.Broadcast()
		}
		i.pass2StateMu.Unlock()
	}
}

// closePass2Pipeline closes the commit queue after all Pass 2 workers exited
// and waits for the writer to drain every queued batch and exit.
func (i *Indexer) closePass2Pipeline() {
	i.pass2StateMu.Lock()
	ch := i.pass2CommitCh
	i.pass2CommitCh = nil
	i.pass2StateMu.Unlock()
	if ch == nil {
		return
	}
	close(ch)
	i.pass2WriterWg.Wait()
}

func (i *Indexer) pass2Worker() {
	defer i.pass2Wg.Done()
	for {
		tasks, ok := i.scheduler.nextTaskBatch(pass2BatchMaxFiles)
		if !ok {
			return
		}
		i.markPass2WorkActive()
		if len(tasks) == 1 && !tasks[0].bulk {
			i.runPass2Task(tasks[0])
		} else {
			i.runPass2BulkTasks(tasks)
		}
		i.markPass2WorkIdle()
	}
}

// pass2UsageEntry is one captured usage replacement produced by bulk task
// preparation. Its symbols stay in memory only while the bounded pending batch
// waits for commit or direct fallback, then are released after cleanup.
type pass2UsageEntry struct {
	task     *pass2Task
	filePath string
	symbols  []analysis.Symbol
}

// prepareBulkPass2Task resolves one claimed bulk task into a captured usage
// replacement without writing storage. It preserves the same ignore, changed
// file rerun, lookup selection, cache accounting and retry behavior as
// runPass2Task. The second return value reports a safe initial bulk skip: the
// task's Pass 1 usage rows are final, so storage must not be written. Skipping
// is decided only after ignore checks, cache accounting and the changed-file
// rerun path, and only for a verified unchanged cache entry.
func (i *Indexer) prepareBulkPass2Task(task *pass2Task) (*pass2UsageEntry, bool) {
	if i.ignoreFilePath(task.file) {
		return nil, false
	}

	cacheVerified := false
	if !task.hasContent && task.rerunCount < maxPass1Generations {
		if entry, ok := i.pass1Cache.get(task.file); ok {
			atomic.AddInt64(&i.profileStats.cacheHits, 1)
			if info, err := os.Stat(task.file); err == nil {
				if info.ModTime().UnixNano() != entry.mtimeNs || info.Size() != entry.size {
					// The file changed after the bulk snapshot was built: restore
					// the full index set before unpublishing the snapshot so the
					// remaining SQL lookups never run without their indexes.
					i.recreateIndexesIfDropped()
					i.bulkLookup.Store(nil)
					outcome, err := i.indexFile(task.file)
					if err == nil {
						if err := i.flushBatch(); err != nil {
							logger.Warn("failed to flush rerun pass 1 batch", "path", task.file, "error", err)
						} else if outcome != nil {
							atomic.AddInt64(&i.profileStats.pass1Reruns, 1)
							i.scheduler.registerGeneration(task.file, outcome.declared, outcome.deps, nil, false, task.rerunCount+1)
							return nil, false
						}
					} else {
						logger.Warn("failed to rerun pass 1 for changed file", "path", task.file, "error", err)
					}
				} else {
					cacheVerified = true
				}
			}
		} else {
			atomic.AddInt64(&i.profileStats.cacheMisses, 1)
		}
	}

	if task.bulk && !task.needsPass2 && cacheVerified {
		return nil, true
	}

	lookup := analysis.TypeLookup(store.NewLookup(i.storage))
	if task.bulk {
		if snapshot := i.bulkLookup.Load(); snapshot != nil {
			lookup = snapshot
		}
	}

	// The collector captures the resolved replacement in memory; storage is
	// untouched until the bounded batch commits.
	var captured *pass2UsageEntry
	writeUsages := func(filePath string, symbols []analysis.Symbol) error {
		captured = &pass2UsageEntry{
			task:     task,
			filePath: filePath,
			symbols:  symbols,
		}
		return nil
	}

	var err error
	for attempt := 1; attempt <= pass2MaxAttempts; attempt++ {
		captured = nil
		err = i.resolveFileUsagesWithWriter(task.file, task.content, task.hasContent, lookup, writeUsages)
		if err == nil {
			if captured == nil {
				i.scheduler.markPass2Resolved(task)
			}
			return captured, false
		}
		atomic.AddInt64(&i.profileStats.pass2Retries, 1)
		logger.Warn("pass 2 attempt failed", "path", task.file, "attempt", attempt, "error", err)
	}
	logger.Error("pass 2 incomplete after retries; keeping previous usages", "path", task.file, "error", err)
	return nil, false
}

// cleanupBulkPass2Task releases the cached pass 1 payload and finishes the
// attempt exactly once for a claimed bulk task. It mirrors runPass2Task's
// deferred cleanup order and accounts cleanup time to pass 2. A safe skipped
// task marks its generation resolved and complete under one scheduler lock so a
// Stop close interleaving preparation, marking and cleanup cannot leave a
// skipped file unresolved.
func (i *Indexer) cleanupBulkPass2Task(task *pass2Task, skipped bool) {
	cleanupStart := time.Now()
	if skipped {
		i.scheduler.completeSkippedPass2(task)
	} else {
		i.scheduler.completePass2(task.file, task.generation)
	}
	i.pass1Cache.clearPayload(task.file)
	atomic.AddInt64(&i.profileStats.pass2Ns, time.Since(cleanupStart).Nanoseconds())
}

// runPass2BulkTasks executes a bounded run of bulk Pass 2 tasks. Each task is
// prepared into an in-memory usage replacement; pending replacements are handed
// in bounded batches to the serial commit writer so preparation can overlap the
// previous ReplaceFilesUsages transaction. The writer commits each bounded
// batch in one transaction and falls back to revalidated direct per-file writes
// if the batch fails.
func (i *Indexer) runPass2BulkTasks(tasks []*pass2Task) {
	if i.scheduler == nil || len(tasks) == 0 {
		return
	}

	pending := make([]*pass2UsageEntry, 0, len(tasks))
	pendingSymbols := 0

	commitPending := func() {
		if len(pending) == 0 {
			return
		}
		entries := pending
		pending = make([]*pass2UsageEntry, 0, len(tasks))
		pendingSymbols = 0
		i.enqueuePass2CommitBatch(entries)
	}

	for _, task := range tasks {
		if task == nil {
			continue
		}
		if !i.scheduler.claimPass2(task) {
			// Invalidated before preparation: release the outstanding slot and
			// queue at most one retry when still current, with no profile task
			// count matching runPass2Task.
			i.scheduler.completePass2(task.file, task.generation)
			continue
		}

		prepStart := time.Now()
		atomic.AddInt64(&i.profileStats.pass2Files, 1)
		entry, skipped := i.prepareBulkPass2Task(task)
		atomic.AddInt64(&i.profileStats.pass2Ns, time.Since(prepStart).Nanoseconds())

		if entry == nil {
			i.cleanupBulkPass2Task(task, skipped)
			continue
		}

		// Keep memory bounded by both pending files and accumulated symbols; a
		// single oversized entry may still form a batch of one.
		if len(pending) > 0 &&
			(len(pending) >= pass2BatchMaxFiles || pendingSymbols+len(entry.symbols) > pass2BatchMaxSymbols) {
			commitPending()
		}
		pending = append(pending, entry)
		pendingSymbols += len(entry.symbols)
	}
	commitPending()
}

// commitBulkPass2Entries commits captured usage replacements for a pending
// batch in input order, then cleans up every claimed entry exactly once. It is
// called by the serial commit writer (or directly when no pipeline exists). On
// batch failure each attempted entry retries direct per-file replacement while
// keeping generation ownership revalidated.
func (i *Indexer) commitBulkPass2Entries(entries []*pass2UsageEntry) {
	if len(entries) == 0 {
		return
	}
	writeStart := time.Now()
	defer func() {
		// Count the shared batch write/fallback window once per worker batch.
		atomic.AddInt64(&i.profileStats.pass2Ns, time.Since(writeStart).Nanoseconds())
	}()

	tasks := make([]*pass2Task, len(entries))
	for idx, entry := range entries {
		tasks[idx] = entry.task
	}
	attempted, err := i.scheduler.commitPass2Batch(tasks, func(validIndices []int) error {
		files := make([]store.FileUsages, 0, len(validIndices))
		for _, idx := range validIndices {
			entry := entries[idx]
			files = append(files, store.FileUsages{
				FilePath: entry.filePath,
				Symbols:  entry.symbols,
			})
		}
		defer func() {
			for idx := range files {
				files[idx].Symbols = nil
			}
		}()
		return i.storage.ReplaceFilesUsages(files)
	})

	if err != nil {
		for idx, entry := range entries {
			if !attempted[idx] {
				continue
			}
			// The failed batch transaction is attempt 1 for each valid entry.
			atomic.AddInt64(&i.profileStats.pass2Retries, 1)
			logger.Warn("pass 2 attempt failed", "path", entry.task.file, "attempt", 1, "error", err)
			i.fallbackBulkPass2Write(entry, err)
		}
	} else {
		// Mirror runPass2Task's post-success mark: closedResolved is set while
		// the batch commit holds the scheduler mutex, but a Stop close that
		// interleaves after it is released must not overwrite the successful
		// write. Invalid/unattempted entries are not marked.
		for idx, entry := range entries {
			if !attempted[idx] {
				continue
			}
			i.scheduler.markPass2Resolved(entry.task)
		}
	}

	for _, entry := range entries {
		i.cleanupBulkPass2Task(entry.task, false)
	}
}

// fallbackBulkPass2Write retries one attempted batch entry with direct
// single-file usage replacement up to pass2MaxAttempts total attempts. The
// failed batch write already counted as attempt 1, so direct retries start at
// attempt 2 and each revalidates generation ownership through commitPass2.
func (i *Indexer) fallbackBulkPass2Write(entry *pass2UsageEntry, batchErr error) {
	lastErr := batchErr
	for attempt := 2; attempt <= pass2MaxAttempts; attempt++ {
		committed, err := i.scheduler.commitPass2(entry.task, func() error {
			return i.storage.ReplaceFileUsages(entry.filePath, entry.symbols)
		})
		if !committed && err == nil {
			// Superseded or invalidated before the retry could write; stop
			// without marking the generation as resolved.
			return
		}
		if err == nil {
			// Mirror runPass2Task's post-success mark so a Stop close that
			// interleaves after commitPass2 released the mutex keeps the
			// usages that were just persisted.
			i.scheduler.markPass2Resolved(entry.task)
			return
		}
		lastErr = err
		atomic.AddInt64(&i.profileStats.pass2Retries, 1)
		logger.Warn("pass 2 attempt failed", "path", entry.task.file, "attempt", attempt, "error", err)
	}
	logger.Error("pass 2 incomplete after retries; keeping previous usages", "path", entry.task.file, "error", lastErr)
}

// runPass2Task executes one scheduled Pass 2. A task whose generation was
// superseded before it ran is a no-op so stale usages are never written. If
// the file changed since Pass 1, Pass 1 is rerun and a new generation is
// registered (bounded per change chain); otherwise the usages are resolved and
// replaced with bounded retries.
func (i *Indexer) runPass2Task(task *pass2Task) {
	if i.scheduler == nil || task == nil {
		return
	}
	if !i.scheduler.claimPass2(task) {
		// The attempt was invalidated in flight by a late dependency (or its
		// generation was superseded). Release the outstanding slot and queue
		// at most one retry when the file is still current and waiting;
		// superseded, closed and already completed tasks are no-ops.
		i.scheduler.completePass2(task.file, task.generation)
		return
	}
	passStart := time.Now()
	defer func() {
		atomic.AddInt64(&i.profileStats.pass2Ns, time.Since(passStart).Nanoseconds())
		atomic.AddInt64(&i.profileStats.pass2Files, 1)
	}()
	defer i.pass1Cache.clearPayload(task.file)
	defer i.scheduler.completePass2(task.file, task.generation)

	if i.ignoreFilePath(task.file) {
		return
	}

	if !task.hasContent && task.rerunCount < maxPass1Generations {
		if entry, ok := i.pass1Cache.get(task.file); ok {
			atomic.AddInt64(&i.profileStats.cacheHits, 1)
			if info, err := os.Stat(task.file); err == nil &&
				(info.ModTime().UnixNano() != entry.mtimeNs || info.Size() != entry.size) {
				// The file changed after the bulk snapshot was built: restore
				// the full index set before unpublishing the snapshot so the
				// remaining SQL lookups never run without their indexes.
				i.recreateIndexesIfDropped()
				i.bulkLookup.Store(nil)
				outcome, err := i.indexFile(task.file)
				if err == nil {
					if err := i.flushBatch(); err != nil {
						logger.Warn("failed to flush rerun pass 1 batch", "path", task.file, "error", err)
					} else if outcome != nil {
						atomic.AddInt64(&i.profileStats.pass1Reruns, 1)
						i.scheduler.registerGeneration(task.file, outcome.declared, outcome.deps, nil, false, task.rerunCount+1)
						return
					}
				} else {
					logger.Warn("failed to rerun pass 1 for changed file", "path", task.file, "error", err)
				}
			}
		} else {
			atomic.AddInt64(&i.profileStats.cacheMisses, 1)
		}
	}

	lookup := analysis.TypeLookup(store.NewLookup(i.storage))
	if task.bulk {
		if snapshot := i.bulkLookup.Load(); snapshot != nil {
			lookup = snapshot
		}
	}

	writeUsages := fileUsageWriter(func(filePath string, symbols []analysis.Symbol) error {
		// Re-check generation ownership before the transactional per-file write
		// so a task superseded while resolving cannot overwrite newer rows.
		_, err := i.scheduler.commitPass2(task, func() error {
			return i.storage.ReplaceFileUsages(filePath, symbols)
		})
		return err
	})

	var err error
	for attempt := 1; attempt <= pass2MaxAttempts; attempt++ {
		err = i.resolveFileUsagesWithWriter(task.file, task.content, task.hasContent, lookup, writeUsages)
		if err == nil {
			i.scheduler.markPass2Resolved(task)
			return
		}
		atomic.AddInt64(&i.profileStats.pass2Retries, 1)
		logger.Warn("pass 2 attempt failed", "path", task.file, "attempt", attempt, "error", err)
	}
	logger.Error("pass 2 incomplete after retries; keeping previous usages", "path", task.file, "error", err)
}
