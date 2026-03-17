package indexer

import (
	"context"
	"fmt"
	"io/ioutil"
	"log"
	"os"
	"path/filepath"
	"runtime/metrics"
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
	storage           *store.Storage
	rootPath          string
	workspaceRoots    []string
	workers           int
	fileQueue         chan string
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	scanWg            sync.WaitGroup
	checkWg           sync.WaitGroup
	mu                sync.RWMutex
	indexedFiles      map[string]bool
	profile           bool
	profileStats      profilingStats
	batchMu           sync.Mutex
	batchFiles        []store.FileSymbols
	batchSize         int
	startupProgressCb ProgressCallback
	startupTotal      int32
	startupDone       int32
	startupEndOnce    sync.Once
	fileContentReader func(filePath string) ([]byte, error)
	stopped           bool
	stoppedMu         sync.Mutex

	statChan          chan fileWithStat
	filesToIndexChan  chan fileToIndex
	indexingReady     chan struct{}
	indexingReadyOnce sync.Once
	indexesDropped    bool

	filesScanned  int64
	filesUpToDate int64
	filesToIndex  int64
	filesIndexed  int64
}

type fileWithStat struct {
	path string
	info os.FileInfo
}

type fileToIndex struct {
	path    string
	mtimeNs int64
	size    int64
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

func shouldIgnoreFilePath(filePath string) bool {
	skips := parseSkipPathSubstrings()
	if len(skips) == 0 {
		return false
	}
	low := strings.ToLower(filePath)
	for _, s := range skips {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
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

	log.Printf(
		"Index profile: files_total=%d indexed=%d skipped=%d ignored=%d total=%s walk=%.1f%% stat=%.1f%% state=%.1f%% read=%.1f%% parse=%.1f%% extract=%.1f%% db=%.1f%%",
		totalFiles,
		indexed,
		skipped,
		ignored,
		totalDuration.String(),
		percent(walkNs),
		percent(statNs),
		percent(stateNs),
		percent(readNs),
		percent(parseNs),
		percent(extractNs),
		percent(dbNs),
	)
}

type IndexerConfig struct {
	RootPath                string
	WorkspaceRoots          []string
	DBPath                  string
	StartupProgressCallback ProgressCallback
	FileContentReader       func(filePath string) ([]byte, error)
	StorageFactory          func(dbPath string) (*store.Storage, error)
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

	return &Indexer{
		storage:           storage,
		rootPath:          config.RootPath,
		workspaceRoots:    workspaceRoots,
		workers:           workers,
		fileQueue:         make(chan string, workers*2),
		ctx:               ctx,
		cancel:            cancel,
		indexedFiles:      make(map[string]bool),
		profile:           parseProfileEnabled(),
		batchSize:         parseBatchSize(),
		startupProgressCb: config.StartupProgressCallback,
		fileContentReader: config.FileContentReader,
	}, nil
}

func (i *Indexer) flushBatch() error {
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

func (i *Indexer) Start() error {
	log.Printf("Starting indexer with %d workers for path: %s", i.workers, i.rootPath)

	i.mu.Lock()
	i.indexedFiles = make(map[string]bool)
	i.mu.Unlock()

	i.statChan = make(chan fileWithStat, 1000)
	i.filesToIndexChan = make(chan fileToIndex, 1000)
	i.indexingReady = make(chan struct{})
	i.indexingReadyOnce = sync.Once{}
	i.indexesDropped = false

	atomic.StoreInt64(&i.filesScanned, 0)
	atomic.StoreInt64(&i.filesUpToDate, 0)
	atomic.StoreInt64(&i.filesToIndex, 0)
	atomic.StoreInt64(&i.filesIndexed, 0)

	for w := 0; w < i.workers; w++ {
		i.wg.Add(1)
		go i.workerFileToIndex()
	}

	i.checkWg.Add(1)
	go i.checkFilesUpToDate()

	i.scanWg.Add(1)
	go i.scanProject()

	return nil
}

func (i *Indexer) Stop() {
	// Make Stop() idempotent - safe to call multiple times
	i.stoppedMu.Lock()
	if i.stopped {
		i.stoppedMu.Unlock()
		log.Println("Indexer already stopped, skipping...")
		return
	}
	i.stopped = true
	i.stoppedMu.Unlock()

	log.Println("Stopping indexer...")
	i.cancel()
	i.scanWg.Wait()
	i.checkWg.Wait()

	if i.filesToIndexChan != nil {
		// checkFilesUpToDate is responsible for closing this channel.
	}

	i.indexingReadyOnce.Do(func() {
		if i.indexingReady != nil {
			close(i.indexingReady)
		}
	})

	i.wg.Wait()
	// Flush any remaining batch symbols
	if err := i.flushBatch(); err != nil {
		log.Printf("Failed to flush final batch: %v", err)
	}
	// Release batch buffer memory
	i.batchMu.Lock()
	i.batchFiles = nil
	i.batchMu.Unlock()
	if i.indexesDropped {
		if err := i.storage.CreateIndexes(); err != nil {
			log.Printf("Warning: failed to recreate indexes: %v", err)
		}
	}
	// Force final WAL checkpoint to prevent WAL growth
	if _, err := i.storage.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		log.Printf("Warning: failed to checkpoint WAL in Stop(): %v", err)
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
				if err := i.indexFileWithData(f); err != nil {
					log.Printf("Failed to index file %s: %v", f.path, err)
				}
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

	var batch []store.FileCheckInfo
	var batchPaths []fileToIndex
	batch = make([]store.FileCheckInfo, 0, 500)
	batchPaths = make([]fileToIndex, 0, 500)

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
				i.mu.Lock()
				i.indexedFiles[f.path] = true
				i.mu.Unlock()
				atomic.AddInt64(&i.filesUpToDate, 1)
				i.reportStartupProgress(f.path)
				continue
			}

			atomic.AddInt64(&i.filesToIndex, 1)
			i.filesToIndexChan <- f
			i.reportStartupProgress(f.path)

			if atomic.LoadInt64(&i.filesToIndex) == 500 {
				i.indexingReadyOnce.Do(func() {
					if err := i.storage.DropIndexes(); err != nil {
						log.Printf("Warning: failed to drop indexes: %v", err)
					}
					i.indexesDropped = true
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

		maxSize := parseMaxFileSizeBytes()
		if (maxSize > 0 && size > maxSize) || shouldIgnoreFilePath(st.path) {
			if err := i.addToBatch(store.FileSymbols{FilePath: st.path, MtimeNs: mtimeNs, Size: size, Symbols: nil}); err != nil {
				log.Printf("Failed to batch clear ignored file symbols: %v", err)
			}
			i.mu.Lock()
			i.indexedFiles[st.path] = true
			i.mu.Unlock()
			i.reportStartupProgress(st.path)
			continue
		}

		batch = append(batch, store.FileCheckInfo{FilePath: st.path, MtimeNs: mtimeNs, Size: size})
		batchPaths = append(batchPaths, fileToIndex{path: st.path, mtimeNs: mtimeNs, size: size})
		if len(batch) >= 500 {
			if err := flush(); err != nil {
				log.Printf("Failed to batch check file state: %v", err)
			}
		}
	}

	if err := flush(); err != nil {
		log.Printf("Failed to batch check file state: %v", err)
	}

	// If we never hit the threshold, allow indexing to start (or finish) without dropping indexes.
	i.indexingReadyOnce.Do(func() {
		if i.indexingReady != nil {
			close(i.indexingReady)
		}
	})
}

func (i *Indexer) worker() {
	defer i.wg.Done()
	// Deprecated legacy worker using fileQueue. Kept to avoid invasive changes.
	for {
		select {
		case <-i.ctx.Done():
			return
		case filePath, ok := <-i.fileQueue:
			if !ok {
				return
			}
			if err := i.indexFile(filePath); err != nil {
				log.Printf("Failed to index file %s: %v", filePath, err)
			}
		}
	}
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
	var validRoots []string

	// Filter out empty or invalid workspace roots
	for _, root := range i.workspaceRoots {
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
				return nil
			}

			if i.shouldIndexFile(path) {
				files = append(files, fileWithStat{path: path, info: info})
			}

			return nil
		})

		if err != nil {
			log.Printf("Error scanning workspace root %s: %v", root, err)
		}
	}

	log.Printf("Project scanning completed, found %d files across %d workspace roots", len(files), len(validRoots))

	total := len(files)
	atomic.StoreInt32(&i.startupTotal, int32(total))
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

func (i *Indexer) shouldIndexFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".php"
}

func (i *Indexer) indexFile(filePath string) error {
	statStart := time.Now()
	stat, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("failed to stat file: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.statNs, time.Since(statStart).Nanoseconds())
	}

	return i.indexFileWithData(fileToIndex{path: filePath, mtimeNs: stat.ModTime().UnixNano(), size: stat.Size()})
}

func (i *Indexer) indexFileWithData(f fileToIndex) error {
	filePath := f.path
	mtimeNs := f.mtimeNs
	size := f.size
	var err error

	maxSize := parseMaxFileSizeBytes()
	if (maxSize > 0 && size > maxSize) || shouldIgnoreFilePath(filePath) {
		if err := i.addToBatch(store.FileSymbols{FilePath: filePath, MtimeNs: mtimeNs, Size: size, Symbols: nil}); err != nil {
			return fmt.Errorf("failed to batch clear ignored file symbols: %w", err)
		}
		i.mu.Lock()
		i.indexedFiles[filePath] = true
		i.mu.Unlock()
		if i.profile {
			atomic.AddInt64(&i.profileStats.filesIgnored, 1)
		}
		return nil
	}

	readStart := time.Now()
	var content []byte
	if i.fileContentReader != nil {
		content, err = i.fileContentReader(filePath)
	} else {
		content, err = ioutil.ReadFile(filePath)
	}
	if err != nil {
		return fmt.Errorf("failed to read file: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.readNs, time.Since(readStart).Nanoseconds())
	}

	parseStart := time.Now()
	doc, err := analysis.Parse(i.ctx, content, filePath)
	if err != nil {
		return fmt.Errorf("failed to parse file: %w", err)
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
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		return fmt.Errorf("failed to extract symbols: %w", err)
	}
	for _, s := range analysis.ExtractPhpDocUsageSymbols(content) {
		s.FilePath = filePath
		symbols = append(symbols, s)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.extractNs, time.Since(extractStart).Nanoseconds())
	}

	dbStart := time.Now()
	if err := i.addToBatch(store.FileSymbols{FilePath: filePath, MtimeNs: mtimeNs, Size: size, Symbols: symbols}); err != nil {
		return fmt.Errorf("failed to add symbols to batch: %w", err)
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.dbNs, time.Since(dbStart).Nanoseconds())
		atomic.AddInt64(&i.profileStats.filesIndexed, 1)
	}

	i.mu.Lock()
	i.indexedFiles[filePath] = true
	i.mu.Unlock()
	atomic.AddInt64(&i.filesIndexed, 1)

	if parsePerFileIndexLogEnabled() {
		log.Printf("Indexed file: %s (%d symbols)", filePath, len(symbols))
	}
	return nil
}

func (i *Indexer) Flush() error {
	return i.flushBatch()
}

func (i *Indexer) ReindexFile(filePath string) error {
	i.mu.Lock()
	delete(i.indexedFiles, filePath)
	i.mu.Unlock()

	if err := i.indexFile(filePath); err != nil {
		return err
	}
	return i.flushBatch()
}

type ProgressCallback func(current, total int, message string)

type reindexResult struct {
	filePath string
	mtimeNs  int64
	size     int64
	symbols  []analysis.Symbol
	ignored  bool
	err      error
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

	maxSize := parseMaxFileSizeBytes()
	if (maxSize > 0 && size > maxSize) || shouldIgnoreFilePath(filePath) {
		return reindexResult{filePath: filePath, mtimeNs: mtimeNs, size: size, ignored: true}
	}

	readStart := time.Now()
	var content []byte
	if i.fileContentReader != nil {
		content, err = i.fileContentReader(filePath)
	} else {
		content, err = ioutil.ReadFile(filePath)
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
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		return reindexResult{filePath: filePath, err: fmt.Errorf("failed to extract symbols: %w", err)}
	}
	if i.profile {
		atomic.AddInt64(&i.profileStats.extractNs, time.Since(extractStart).Nanoseconds())
	}

	return reindexResult{filePath: filePath, mtimeNs: mtimeNs, size: size, symbols: symbols}
}

func (i *Indexer) ReindexAll(progressCallback ProgressCallback) error {
	log.Printf("Starting full reindex in %d workers...\n", i.workers)
	if i.profile {
		i.resetProfile()
	}
	reindexStart := time.Now()

	if err := i.storage.ClearAll(); err != nil {
		return fmt.Errorf("failed to clear storage: %w", err)
	}
	if err := i.storage.DropIndexes(); err != nil {
		log.Printf("Warning: failed to drop indexes: %v", err)
	}

	i.mu.Lock()
	i.indexedFiles = make(map[string]bool)
	i.mu.Unlock()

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
			log.Printf("Failed to batch index %d files: %v", len(batch), err)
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
			log.Printf("Failed to index file %s: %v", res.filePath, res.err)
			if progressCallback != nil {
				progressCallback(processed, total, filepath.Base(res.filePath))
			}
			continue
		}

		batch = append(batch, store.FileSymbols{FilePath: res.filePath, MtimeNs: res.mtimeNs, Size: res.size, Symbols: res.symbols})
		if len(batch) >= i.batchSize {
			flushBatch()
		}
		if i.profile {
			atomic.AddInt64(&i.profileStats.filesIndexed, 1)
		}

		i.mu.Lock()
		i.indexedFiles[res.filePath] = true
		i.mu.Unlock()

		if progressCallback != nil {
			progressCallback(processed, total, filepath.Base(res.filePath))
		}
	}

	flushBatch()
	if err := i.storage.CreateIndexes(); err != nil {
		log.Printf("Warning: failed to recreate indexes: %v", err)
	}

	select {
	case <-i.ctx.Done():
		return fmt.Errorf("indexer stopped")
	default:
	}

	log.Printf("Full reindex completed: %d files", total)
	if i.profile {
		i.logProfileSummary(total, time.Since(reindexStart))
	}
	return nil
}

func (i *Indexer) FindDefinition(symbolName string) (*store.SymbolInfo, error) {
	return i.storage.FindDefinition(symbolName)
}

func (i *Indexer) FindReferences(symbolName string) ([]store.UsageInfo, error) {
	return i.storage.FindReferences(symbolName)
}

func (i *Indexer) FindImplementations(interfaceName string) ([]store.SymbolInfo, error) {
	return i.storage.FindImplementations(interfaceName)
}

func (i *Indexer) FindChildren(parentName string) ([]store.SymbolInfo, error) {
	return i.storage.FindChildren(parentName)
}

func (i *Indexer) FindParents(childName string) ([]store.SymbolInfo, error) {
	return i.storage.FindParents(childName)
}

func (i *Indexer) FindMethodInterfaceImplementation(methodName string, className string) ([]store.SymbolInfo, error) {
	return i.storage.FindMethodInterfaceImplementation(methodName, className)
}

func (i *Indexer) FindInterfacesImplementedByClass(className string) ([]store.SymbolInfo, error) {
	return i.storage.FindInterfacesImplementedByClass(className)
}

func (i *Indexer) FindSymbolsByFile(filePath string) ([]store.SymbolInfo, error) {
	return i.storage.FindSymbolsByFile(filePath)
}

func (i *Indexer) FindSymbolByName(symbolName string) (*store.SymbolInfo, error) {
	return i.storage.FindSymbolByName(symbolName)
}

func (i *Indexer) GetSymbolAtPosition(filePath string, line, column int) (*store.SymbolInfo, error) {
	// First check if we're on a usage - if so, find the definition
	usageSymbol, err := i.getUsageAtPosition(filePath, line, column)
	if err == nil && usageSymbol != nil {
		// Found a usage, now get the definition
		def, err := i.storage.FindDefinition(usageSymbol.SymbolName)
		if err == nil && def != nil {
			return def, nil
		}
		// If definition not found, fall through to original logic
	}

	// If not on a usage, look for declarations (original behavior)
	symbols, err := i.storage.GetAllSymbols()
	if err != nil {
		return nil, fmt.Errorf("failed to get all symbols: %w", err)
	}

	// Find symbols closest to the requested line
	var closestSymbol *store.SymbolInfo
	minDistance := 1000000

	for _, symbol := range symbols {
		if symbol.FilePath == filePath {
			distance := abs(symbol.Line - line)
			if distance < minDistance {
				minDistance = distance
				closestSymbol = &symbol
			}
		}
	}

	if closestSymbol == nil {
		return nil, fmt.Errorf("no symbol found near position %d:%d", line, column)
	}

	return closestSymbol, nil
}

func (i *Indexer) getUsageAtPosition(filePath string, line, column int) (*store.UsageInfo, error) {
	// Get all usages for this file
	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages 
		WHERE file_path = ?
		ORDER BY line, col
	`

	rows, err := i.storage.DB().Query(query, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to query usages: %w", err)
	}
	defer rows.Close()

	// LSP provides 0-based coordinates, database stores 1-based
	adjustedLine := line + 1
	adjustedColumn := column + 1

	for rows.Next() {
		var usage store.UsageInfo
		err := rows.Scan(&usage.SymbolName, &usage.FilePath, &usage.Line, &usage.Col, &usage.EndLine, &usage.EndCol)
		if err != nil {
			continue
		}

		// Check if the position is within this usage
		if (adjustedLine >= usage.Line && adjustedLine <= usage.EndLine) &&
			(adjustedColumn >= usage.Col && adjustedColumn <= usage.EndCol) {
			return &usage, nil
		}
	}

	return nil, fmt.Errorf("no usage found at position %d:%d", line, column)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
