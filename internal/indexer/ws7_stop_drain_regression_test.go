package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// ws7FormatUsages renders usage rows so a failing assertion shows exactly what
// was persisted instead of only "missing expected name".
func ws7FormatUsages(usages []store.UsageInfo) string {
	if len(usages) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(usages))
	for _, u := range usages {
		parts = append(parts, fmt.Sprintf("%s@%d:%d", u.SymbolName, u.Line, u.Col))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func ws7Usages(t *testing.T, idx *Indexer, file string) []store.UsageInfo {
	t.Helper()

	usages, err := idx.FindUsagesByFile(file)
	if err != nil {
		t.Fatalf("FindUsagesByFile(%s): %v", file, err)
	}
	return usages
}

// TestWS7CloseDrainsQueuedPass2UsageRows reproduces the close-drain regression:
// Indexer.Stop() calls passScheduler.close() before pass2Wg.Wait(), and close()
// used to mark files pass2Done while claimPass2 rejected a closed scheduler, so
// queued Pass 2 tasks drained by nextTask executed as no-ops and their resolved
// usage rows were permanently dropped. This test mirrors Stop's pre-worker-close
// sequence directly: enqueue both files while Pass 2 is held, seal Pass 1,
// dequeue both tasks, close the scheduler, then run the dequeued tasks.
func TestWS7CloseDrainsQueuedPass2UsageRows(t *testing.T) {
	idx, root := ws7NewMinimalIndexer(t)

	aPath := filepath.Join(root, "A.php")
	bPath := filepath.Join(root, "B.php")
	ws7WriteFile(t, aPath, `<?php
namespace App;
class A {
    public function m(): void {}
}
`)
	ws7WriteFile(t, bPath, `<?php
namespace App;
class B {
    public function run(A $a): void {
        $a->m();
    }
}
`)

	outcomeA, err := idx.indexFile(aPath)
	if err != nil {
		t.Fatalf("indexFile(A.php): %v", err)
	}
	outcomeB, err := idx.indexFile(bPath)
	if err != nil {
		t.Fatalf("indexFile(B.php): %v", err)
	}
	if outcomeA == nil || outcomeB == nil {
		t.Fatalf("indexFile returned nil outcome: A=%v B=%v", outcomeA, outcomeB)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}

	s := newPassScheduler()
	idx.scheduler = s
	s.holdPass2UntilSealed()
	s.register(aPath, outcomeA.declared, outcomeA.deps, nil, false)
	s.register(bPath, outcomeB.declared, outcomeB.deps, nil, false)
	s.sealPass1()

	// Sealing enqueues both files in map iteration order, so match by path.
	tasks := make([]*pass2Task, 0, 2)
	seen := make(map[string]bool, 2)
	for n := 0; n < 2; n++ {
		task, ok := s.nextTask()
		if !ok {
			t.Fatalf("nextTask returned no task for dequeue %d; ready queue was empty", n+1)
		}
		if task.generation != 1 {
			t.Fatalf("task for %s has generation %d, want 1", task.file, task.generation)
		}
		tasks = append(tasks, task)
		seen[task.file] = true
	}
	if !seen[aPath] || !seen[bPath] {
		t.Fatalf("sealed Pass 2 did not queue both files: got %v", seen)
	}

	// Mirror Stop's pre-worker-close sequence: the scheduler is closed while
	// both tasks are already dequeued for execution.
	s.close()

	for _, task := range tasks {
		idx.runPass2Task(task)
	}

	usages := ws7Usages(t, idx, bPath)
	names := ws7UsageNames(t, idx, bPath)
	if !containsName(names, "App\\A::m") {
		t.Fatalf("Pass 2 tasks drained after scheduler close dropped resolved usages; B.php usage rows = %s", ws7FormatUsages(usages))
	}
	if containsName(names, "m") {
		t.Fatalf("B.php member call stayed unresolved after Pass 2 drain; usage rows = %s", ws7FormatUsages(usages))
	}
}

// TestWS7ClosePreservesSupersededPass2Rejection guards SCH-1 after close: a
// superseded generation task that was dequeued before a newer registration must
// still be rejected as a no-op even while the scheduler is closed, while the
// current generation's queued task must still write fresh usages. It prevents a
// naive close-drain fix that drops generation ownership checking.
func TestWS7ClosePreservesSupersededPass2Rejection(t *testing.T) {
	idx, root := ws7NewMinimalIndexer(t)

	file := filepath.Join(root, "caller.php")
	staleContent := []byte("<?php\nnamespace App;\nfunction run() {\n    $x->staleMethod();\n}\n")
	freshContent := []byte("<?php\nnamespace App;\nfunction run() {\n    $x->freshMethod();\n}\n")

	s := newPassScheduler()
	idx.scheduler = s

	firstDone := s.register(file, []string{"App\\run"}, nil, staleContent, true)
	staleTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask did not return the first generation task")
	}
	if staleTask.generation != 1 {
		t.Fatalf("stale task generation = %d, want 1", staleTask.generation)
	}

	// Supersede generation 1 while its dequeued task has not run yet; the
	// replacement generation 2 is queued but not dequeued.
	secondDone := s.register(file, []string{"App\\run"}, nil, freshContent, true)
	select {
	case <-firstDone:
	default:
		t.Fatal("superseded generation waiter was not released")
	}

	s.close()

	// close() must not discard the queued task of the current generation: it
	// still drains through nextTask.
	currentTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask after close did not drain the queued current generation task")
	}
	if currentTask.generation != 2 {
		t.Fatalf("drained task generation = %d, want 2", currentTask.generation)
	}
	if extra, ok := s.nextTask(); ok {
		t.Fatalf("nextTask after close returned unexpected extra task for %s (generation %d)", extra.file, extra.generation)
	}

	// The superseded task stays a no-op on a closed scheduler.
	idx.runPass2Task(staleTask)
	usages := ws7Usages(t, idx, file)
	if len(usages) != 0 {
		t.Fatalf("superseded Pass 2 task wrote stale usage rows on closed scheduler: %s", ws7FormatUsages(usages))
	}

	// The current generation still writes its fresh usages after close.
	idx.runPass2Task(currentTask)
	usages = ws7Usages(t, idx, file)
	names := ws7UsageNames(t, idx, file)
	if !containsName(names, "freshMethod") {
		t.Fatalf("current generation task did not write fresh usages after close: %s", ws7FormatUsages(usages))
	}
	if containsName(names, "staleMethod") {
		t.Fatalf("stale usage rows present after current generation task: %s", ws7FormatUsages(usages))
	}

	// Replaying the superseded task after the current generation completed must
	// not overwrite the fresh rows either.
	idx.runPass2Task(staleTask)
	usages = ws7Usages(t, idx, file)
	names = ws7UsageNames(t, idx, file)
	if containsName(names, "staleMethod") || !containsName(names, "freshMethod") {
		t.Fatalf("superseded task corrupted fresh usage rows after close: %s", ws7FormatUsages(usages))
	}

	select {
	case <-secondDone:
	default:
		t.Fatal("current generation waiter was not released")
	}
}

// TestWS7StopDrainsQueuedPass2TasksEndToEnd verifies through Start/Stop that
// Pass 2 tasks still queued when Stop begins closing are drained and their
// resolved usages are persisted before storage closes.
//
// Determinism: every Pass 2 worker is first occupied by a "blocker" file whose
// Pass 2 read goes through FileContentReader and waits on closedSignal, so the
// target files stay queued with no free worker. closedSignal is released by a
// goroutine that waits on the scheduler condition variable until closed is set
// (the same broadcast nextTask relies on to terminate after close), so the
// release happens exactly when close() has finished its state transition. No
// sleeps or polling are involved.
func TestWS7StopDrainsQueuedPass2TasksEndToEnd(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "ws7_stop_drain.db")

	closedSignal := make(chan struct{})
	var releaseOnce sync.Once
	releaseBlockers := func() { releaseOnce.Do(func() { close(closedSignal) }) }

	var blockers sync.Map // path -> chan struct{} closed when a worker enters the blocking read
	var blockerOnce sync.Map

	reader := func(filePath string) ([]byte, error) {
		if v, ok := blockers.Load(filePath); ok {
			entered := v.(chan struct{})
			onceV, _ := blockerOnce.LoadOrStore(filePath, &sync.Once{})
			onceV.(*sync.Once).Do(func() { close(entered) })
			<-closedSignal
			// Valid PHP with no symbols: the blocker only has to occupy the
			// worker until the scheduler closes.
			return []byte("<?php\nnamespace App;\n"), nil
		}
		return os.ReadFile(filePath)
	}

	idx, err := NewIndexer(IndexerConfig{
		RootPath:          root,
		WorkspaceRoots:    []string{root},
		DBPath:            dbPath,
		FileContentReader: reader,
	})
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(idx.Stop)

	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	aPath := filepath.Join(root, "A.php")
	bPath := filepath.Join(root, "B.php")
	ws7WriteFile(t, aPath, `<?php
namespace App;
class A {
    public function m(): void {}
}
`)
	ws7WriteFile(t, bPath, `<?php
namespace App;
class B {
    public function run(A $a): void {
        $a->m();
    }
}
`)

	outcomeA, err := idx.indexFile(aPath)
	if err != nil {
		t.Fatalf("indexFile(A.php): %v", err)
	}
	outcomeB, err := idx.indexFile(bPath)
	if err != nil {
		t.Fatalf("indexFile(B.php): %v", err)
	}
	if outcomeA == nil || outcomeB == nil {
		t.Fatalf("indexFile returned nil outcome: A=%v B=%v", outcomeA, outcomeB)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flushBatch: %v", err)
	}

	s := idx.scheduler
	if s == nil {
		t.Fatal("Start did not create a scheduler")
	}
	workerCount := idx.workers
	if workerCount < 1 {
		t.Fatalf("indexer workers = %d, want >= 1", workerCount)
	}

	// Occupy every Pass 2 worker with a blocker task so the target tasks below
	// cannot be dequeued before Stop closes the scheduler.
	blockerEntered := make([]chan struct{}, 0, workerCount)
	for n := 0; n < workerCount; n++ {
		blockerPath := filepath.Join(root, fmt.Sprintf("Blocker%d.php", n))
		entered := make(chan struct{})
		blockers.Store(blockerPath, entered)
		blockerOnce.Store(blockerPath, &sync.Once{})
		blockerEntered = append(blockerEntered, entered)
		s.register(blockerPath, []string{fmt.Sprintf("App\\Blocker%d", n)}, nil, nil, false)
	}
	for n, entered := range blockerEntered {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			releaseBlockers()
			t.Fatalf("Pass 2 worker %d did not enter its blocker task; %d workers expected", n, workerCount)
		}
	}

	// All workers are blocked, so these Pass 2 tasks stay queued until Stop.
	s.register(aPath, outcomeA.declared, outcomeA.deps, nil, false)
	s.register(bPath, outcomeB.declared, outcomeB.deps, nil, false)

	// Release the blocked workers exactly when the scheduler closes. close()
	// sets closed and broadcasts on the scheduler cond, which is the same
	// termination path nextTask depends on after close.
	go func() {
		s.mu.Lock()
		for !s.closed {
			s.cond.Wait()
		}
		s.mu.Unlock()
		releaseBlockers()
	}()

	stopDone := make(chan struct{})
	go func() {
		idx.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(10 * time.Second):
		releaseBlockers()
		t.Fatal("Stop did not drain the queued Pass 2 tasks and finish within 10s")
	}

	// Reopen the database after Stop to read what was persisted before storage
	// closed.
	storage, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("reopen storage after Stop: %v", err)
	}
	defer storage.Close()

	usages, err := storage.FindUsagesByFile(bPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile(B.php) after Stop: %v", err)
	}
	names := make([]string, 0, len(usages))
	for _, u := range usages {
		names = append(names, u.SymbolName)
	}
	if !containsName(names, "App\\A::m") {
		t.Fatalf("Stop dropped queued Pass 2 usage rows; B.php usage rows persisted before storage close = %s", ws7FormatUsages(usages))
	}
}
