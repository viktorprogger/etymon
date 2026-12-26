package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ws7NewMinimalIndexer creates an indexer backed by real storage for tests
// that drive scheduler/Pass 2 internals directly. It is not Started; tests own
// the scheduler and worker execution explicitly.
func ws7NewMinimalIndexer(t *testing.T) (*Indexer, string) {
	t.Helper()

	root := t.TempDir()
	idx, err := NewIndexer(IndexerConfig{
		RootPath:       root,
		WorkspaceRoots: []string{root},
		DBPath:         filepath.Join(t.TempDir(), "ws7_index.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(idx.Stop)
	return idx, root
}

func ws7UsageNames(t *testing.T, idx *Indexer, file string) []string {
	t.Helper()

	usages, err := idx.FindUsagesByFile(file)
	if err != nil {
		t.Fatalf("FindUsagesByFile(%s): %v", file, err)
	}
	names := make([]string, 0, len(usages))
	for _, u := range usages {
		names = append(names, u.SymbolName)
	}
	return names
}

func ws7SymbolNames(t *testing.T, idx *Indexer, file string) []string {
	t.Helper()

	symbols, err := idx.FindSymbolsByFile(file)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(%s): %v", file, err)
	}
	names := make([]string, 0, len(symbols))
	for _, s := range symbols {
		names = append(names, s.Name)
	}
	return names
}

func ws7WriteFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func ws7WaitFor(t *testing.T, desc string, timeout time.Duration, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func ws7AssertNoPanic(t *testing.T, desc string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s panicked: %v", desc, r)
		}
	}()
	fn()
}

// SCH-1: a Pass 2 task that was dequeued before a superseding registration
// must not execute or write stale usage rows.
func TestSCH1_SupersededPass2TaskDoesNotWriteStaleUsages(t *testing.T) {
	idx, root := ws7NewMinimalIndexer(t)
	s := newPassScheduler()
	idx.scheduler = s

	file := filepath.Join(root, "caller.php")
	staleContent := "<?php\nnamespace App;\nfunction run() {\n    $x->oldMethod();\n}\n"
	freshContent := "<?php\nnamespace App;\nfunction run() {\n    $x->newMethod();\n}\n"

	firstDone := s.register(file, []string{"App\\run"}, nil, []byte(staleContent), true)
	staleTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask did not return the first generation task")
	}
	if staleTask.generation != 1 {
		t.Fatalf("first task generation = %d, want 1", staleTask.generation)
	}

	// Supersede generation 1 while its already-dequeued task has not run yet.
	secondDone := s.register(file, []string{"App\\run"}, nil, []byte(freshContent), true)
	select {
	case <-firstDone:
	default:
		t.Fatal("superseded generation waiter was not released")
	}

	currentTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask did not return the second generation task")
	}
	if currentTask.generation != 2 {
		t.Fatalf("second task generation = %d, want 2", currentTask.generation)
	}

	// A worker may have dequeued the stale task before the superseding
	// registration happened. Executing it must be a no-op for usages.
	idx.runPass2Task(staleTask)

	names := ws7UsageNames(t, idx, file)
	if containsName(names, "oldMethod") {
		t.Fatalf("superseded Pass 2 task wrote stale usage rows: %v", names)
	}

	idx.runPass2Task(currentTask)
	names = ws7UsageNames(t, idx, file)
	if !containsName(names, "newMethod") {
		t.Fatalf("current Pass 2 task did not write latest usage rows: %v", names)
	}
	if containsName(names, "oldMethod") {
		t.Fatalf("stale usage rows survived current Pass 2 task: %v", names)
	}
	select {
	case <-secondDone:
	default:
		t.Fatal("current generation waiter was not released")
	}
}

// IDX-1: files indexed for a newly added workspace root must be registered for
// Pass 2 so cross-file usages resolve.
func TestIDX1_AddWorkspaceRootSchedulesPass2(t *testing.T) {
	mainRoot := t.TempDir()
	addedRoot := t.TempDir()

	ws7WriteFile(t, filepath.Join(mainRoot, "Target.php"), `<?php
namespace App;
class Target {
    public function hit(): void {}
}
`)
	caller := filepath.Join(addedRoot, "Caller.php")
	ws7WriteFile(t, caller, `<?php
namespace App;
function useIt(Target $t): void {
    $t->hit();
}
`)

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       mainRoot,
		WorkspaceRoots: []string{mainRoot},
		DBPath:         filepath.Join(t.TempDir(), "ws7_idx1.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(idx.Stop)
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	idx.AddWorkspaceRoot(addedRoot)

	ws7WaitFor(t, "caller usage resolved to App\\Target::hit after AddWorkspaceRoot", 2*time.Second, func() bool {
		names := ws7UsageNames(t, idx, caller)
		return containsName(names, "App\\Target::hit")
	})
}

// IDX-2: WaitForReady concurrent with Start must be synchronized with the
// lifecycle fields and must not return before the concurrent Start's initial
// indexing finishes. Race detector verification:
//
//	go test -race -count=1 ./internal/indexer -run TestIDX2
func TestIDX2_WaitForReadyConcurrentWithStart(t *testing.T) {
	type startResult struct {
		err      error
		panicked any
	}
	type waitResult struct {
		panicked any
	}

	for iter := 0; iter < 3; iter++ {
		root := t.TempDir()
		content := []byte("<?php\nnamespace App;\nclass SlowReady {}\n")
		file := filepath.Join(root, "SlowReady.php")
		if err := os.WriteFile(file, content, 0o644); err != nil {
			t.Fatalf("iteration %d: write PHP file: %v", iter, err)
		}

		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseReader := func() { releaseOnce.Do(func() { close(release) }) }
		var blockedOnce sync.Once

		idx, err := NewIndexer(IndexerConfig{
			RootPath:       root,
			WorkspaceRoots: []string{root},
			DBPath:         filepath.Join(t.TempDir(), "ws7_idx2.db"),
			FileContentReader: func(string) ([]byte, error) {
				blockedOnce.Do(func() { <-release })
				return content, nil
			},
		})
		if err != nil {
			t.Fatalf("iteration %d: NewIndexer: %v", iter, err)
		}

		waitDone := make(chan waitResult, 1)
		waitEntered := make(chan struct{})
		go func() {
			close(waitEntered)
			var res waitResult
			func() {
				defer func() { res.panicked = recover() }()
				idx.WaitForReady()
			}()
			waitDone <- res
		}()

		<-waitEntered
		startDone := make(chan startResult, 1)
		go func() {
			var res startResult
			func() {
				defer func() { res.panicked = recover() }()
				res.err = idx.Start()
			}()
			startDone <- res
		}()

		var returnedEarly bool
		var waitRes waitResult
		select {
		case waitRes = <-waitDone:
			returnedEarly = true
		case <-time.After(150 * time.Millisecond):
			// Expected: WaitForReady is blocked while the initial scan's
			// content read is blocked and Start is concurrently running.
		}

		releaseReader()

		var startRes startResult
		select {
		case startRes = <-startDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: Start did not return", iter)
		}
		if !returnedEarly {
			select {
			case waitRes = <-waitDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("iteration %d: WaitForReady did not return after Start completed", iter)
			}
		}

		if returnedEarly || waitRes.panicked != nil {
			if waitRes.panicked != nil {
				t.Errorf("iteration %d: WaitForReady panicked concurrently with Start: %v", iter, waitRes.panicked)
			}
			if returnedEarly {
				t.Errorf("iteration %d: WaitForReady returned before concurrent Start finished initial indexing", iter)
			}
			idx.Stop()
			t.FailNow()
		}
		if startRes.panicked != nil {
			idx.Stop()
			t.Fatalf("iteration %d: Start panicked: %v", iter, startRes.panicked)
		}
		if startRes.err != nil {
			idx.Stop()
			t.Fatalf("iteration %d: Start error: %v", iter, startRes.err)
		}

		names := ws7SymbolNames(t, idx, file)
		idx.Stop()
		if !containsName(names, "App\\SlowReady") {
			t.Fatalf("iteration %d: WaitForReady returned before initial scan indexed the declaration; symbols=%v", iter, names)
		}
	}
}

// IDX-3: the Pass 1 rerun guard is per change/current task, not a lifetime
// generation cap. A file must still be rerun after three prior generations.
func TestIDX3_Pass1RerunAllowedAfterThreeGenerations(t *testing.T) {
	idx, root := ws7NewMinimalIndexer(t)
	file := filepath.Join(root, "Version.php")

	oldContent := "<?php\nnamespace App;\nclass OldVersion {\n    public function old(): void {}\n}\n"
	ws7WriteFile(t, file, oldContent)
	oldStat, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat old file: %v", err)
	}

	// Seed the Pass 1 cache with stale metadata/payload from the old content.
	oldMtime := oldStat.ModTime().UnixNano() - int64(10*time.Second)
	if _, err := idx.indexFileWithData(fileToIndex{
		path:    file,
		mtimeNs: oldMtime,
		size:    oldStat.Size(),
	}); err != nil {
		t.Fatalf("seed pass 1: %v", err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatalf("flush seeded pass 1: %v", err)
	}

	// Change the file on disk before the next Pass 2 task runs.
	newContent := "<?php\nnamespace App;\nclass NewVersion {\n    public function fresh(): void {}\n}\n"
	ws7WriteFile(t, file, newContent)
	newTime := time.Unix(oldStat.ModTime().Unix()+30, 0)
	if err := os.Chtimes(file, newTime, newTime); err != nil {
		t.Fatalf("chtimes new file: %v", err)
	}

	s := newPassScheduler()
	idx.scheduler = s

	for gen := 1; gen <= 3; gen++ {
		done := s.register(file, []string{"App\\Version"}, nil, nil, false)
		task, ok := s.nextTask()
		if !ok {
			t.Fatalf("generation %d: nextTask returned no task", gen)
		}
		if task.generation != gen {
			t.Fatalf("generation %d: task generation = %d", gen, task.generation)
		}
		s.completePass2(task.file, task.generation)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("generation %d waiter did not close", gen)
		}
	}

	// Fourth registration is a fresh change and must still rerun Pass 1.
	done4 := s.register(file, []string{"App\\Version"}, nil, nil, false)
	task4, ok := s.nextTask()
	if !ok {
		t.Fatal("generation 4: nextTask returned no task")
	}
	if task4.generation != 4 {
		t.Fatalf("task4 generation = %d, want 4", task4.generation)
	}

	idx.runPass2Task(task4)

	symbols := ws7SymbolNames(t, idx, file)
	if !containsName(symbols, "App\\NewVersion") || containsName(symbols, "App\\OldVersion") {
		t.Fatalf("Pass 1 was not rerun for generation 4; symbols=%v", symbols)
	}
	_ = done4
}

// IDX-4: expanding the closure of an already-completed dependency name must
// re-wait dependents that were already released from that dependency.
func TestIDX4_LateDependencyClosureRewaitsReleasedDependents(t *testing.T) {
	s := newPassScheduler()

	s.register("B1.php", []string{"App\\B"}, nil, nil, false)
	assertReady(t, s, "B1.php")

	// A depends on already-completed B and on D. It has been released from B
	// and is only waiting on D.
	s.register("A.php", []string{"App\\A"}, []string{"App\\B", "App\\D"}, nil, false)
	assertReady(t, s)

	// A second declaration of B contributes a new transitive dependency C.
	// That late closure must be propagated to A even though A was already
	// released from B.
	s.register("B2.php", []string{"App\\B"}, []string{"App\\C"}, nil, false)
	assertReady(t, s)

	s.register("D.php", []string{"App\\D"}, nil, nil, false)
	// A must still wait for C, so only D is ready here.
	assertReady(t, s, "D.php")

	s.register("C.php", []string{"App\\C"}, nil, nil, false)
	assertReady(t, s, "A.php", "B2.php", "C.php")
}

// IDX-5: the Pass 1 cache must not retain a full payload for every file until
// Pass 2 drains. Retention is bounded independently of the number of files.
func TestIDX5_Pass1CacheBoundsRetainedPayloads(t *testing.T) {
	idx, _ := ws7NewMinimalIndexer(t)

	const inserted = 1024
	// Bound on full Pass 1 payloads retained concurrently; metadata entries
	// may still be kept for change detection. This is intentionally far below
	// pass1CacheLimit so a 10k-file project cannot pin 10k full payloads.
	const maxRetainedPayloadEntries = 256

	payload := []byte("<?php\n// ws7 pass1 payload marker for bounded retention\n")
	for n := 0; n < inserted; n++ {
		path := fmt.Sprintf("/virtual/ws7/file_%04d.php", n)
		idx.pass1Cache.put(path, pass1CacheEntry{
			mtimeNs:    int64(n + 1),
			size:       int64(len(payload)),
			hasPayload: true,
			hasUsages:  true,
			content:    payload,
		})
	}

	retained := 0
	for n := 0; n < inserted; n++ {
		path := fmt.Sprintf("/virtual/ws7/file_%04d.php", n)
		entry, ok := idx.pass1Cache.get(path)
		if ok && entry.hasPayload && entry.content != nil {
			retained++
		}
	}
	if retained > maxRetainedPayloadEntries {
		t.Fatalf("Pass 1 cache retained %d full payloads across %d files; want <= %d",
			retained, inserted, maxRetainedPayloadEntries)
	}
}

// IDX-6: scheduler dependency matching is case-insensitive for PHP symbols.
func TestIDX6_SchedulerDependencyMatchingCaseInsensitive(t *testing.T) {
	s := newPassScheduler()

	s.register("A.php", []string{"App\\A"}, []string{"app\\b"}, nil, false)
	assertReady(t, s) // A is waiting on the case-variant dependency.

	s.register("B.php", []string{"App\\B"}, nil, nil, false)
	// A must be released immediately by B's declaration, without waiting for
	// sealPass1.
	assertReady(t, s, "A.php", "B.php")
}

// IDX-7: ReindexAll must wait for initial Pass 2/readiness before clearing and
// rebuilding the index.
func TestIDX7_ReindexAllWaitsForInitialReady(t *testing.T) {
	root := t.TempDir()
	content := []byte("<?php\nnamespace App;\nclass ReindexTarget {\n    public function hit(): void {}\n}\n")
	file := filepath.Join(root, "ReindexTarget.php")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatalf("write PHP file: %v", err)
	}

	var mu sync.Mutex
	reads := 0
	firstReadStarted := make(chan struct{})
	secondReadStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstOnce, secondOnce, releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }

	reader := func(string) ([]byte, error) {
		mu.Lock()
		reads++
		n := reads
		mu.Unlock()
		switch n {
		case 1:
			firstOnce.Do(func() { close(firstReadStarted) })
			<-releaseFirst
		case 2:
			secondOnce.Do(func() { close(secondReadStarted) })
		}
		return content, nil
	}

	idx, err := NewIndexer(IndexerConfig{
		RootPath:          root,
		WorkspaceRoots:    []string{root},
		DBPath:            filepath.Join(t.TempDir(), "ws7_idx7.db"),
		FileContentReader: reader,
	})
	if err != nil {
		release()
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(func() {
		release()
		idx.Stop()
	})
	if err := idx.Start(); err != nil {
		release()
		t.Fatalf("Start: %v", err)
	}

	select {
	case <-firstReadStarted:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("initial scan never started reading the file")
	}

	reindexDone := make(chan error, 1)
	go func() { reindexDone <- idx.ReindexAll(nil) }()

	var earlyReindex bool
	select {
	case <-secondReadStarted:
		earlyReindex = true
	case <-time.After(300 * time.Millisecond):
	}

	release()

	if earlyReindex {
		select {
		case err := <-reindexDone:
			if err != nil {
				t.Logf("ReindexAll error after starting early: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ReindexAll did not return after releasing initial read")
		}
		t.Fatal("ReindexAll started reading/rebuilding before initial indexing finished")
	}

	select {
	case <-secondReadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("ReindexAll did not read the file after initial indexing became ready")
	}
	select {
	case err := <-reindexDone:
		if err != nil {
			t.Fatalf("ReindexAll: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReindexAll did not complete")
	}
}

// IDX-7: ReindexAll must be serialized with Stop so Stop cannot close storage
// while a full reindex is still in flight.
func TestIDX7_ReindexAllSerializedWithStop(t *testing.T) {
	root := t.TempDir()
	content := []byte("<?php\nnamespace App;\nclass StopTarget {}\n")
	var blockReads atomic.Bool
	readStarted := make(chan struct{})
	releaseRead := make(chan struct{})
	var readOnce sync.Once

	reader := func(string) ([]byte, error) {
		if blockReads.Load() {
			readOnce.Do(func() { close(readStarted) })
			<-releaseRead
		}
		return content, nil
	}

	idx, err := NewIndexer(IndexerConfig{
		RootPath:          root,
		WorkspaceRoots:    []string{root},
		DBPath:            filepath.Join(t.TempDir(), "ws7_idx7_stop.db"),
		FileContentReader: reader,
	})
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	idx.WaitForReady()

	// Add a file after initial readiness so only ReindexAll reads it.
	file := filepath.Join(root, "StopTarget.php")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatalf("write PHP file: %v", err)
	}
	blockReads.Store(true)

	reindexDone := make(chan error, 1)
	go func() { reindexDone <- idx.ReindexAll(nil) }()

	select {
	case <-readStarted:
	case <-time.After(2 * time.Second):
		close(releaseRead)
		idx.Stop()
		t.Fatal("ReindexAll never started reading the file")
	}

	stopDone := make(chan struct{})
	go func() {
		idx.Stop()
		close(stopDone)
	}()

	var stopReturnedEarly bool
	select {
	case <-stopDone:
		stopReturnedEarly = true
	case <-time.After(300 * time.Millisecond):
	}

	close(releaseRead)

	var reindexErr error
	select {
	case reindexErr = <-reindexDone:
	case <-time.After(3 * time.Second):
		t.Error("ReindexAll did not complete after release")
	}
	if !stopReturnedEarly {
		select {
		case <-stopDone:
		case <-time.After(3 * time.Second):
			t.Error("Stop did not complete after ReindexAll finished")
		}
	} else {
		select {
		case <-stopDone:
		case <-time.After(3 * time.Second):
			t.Error("Stop did not complete")
		}
		idx.Stop() // idempotent defensive cleanup
		t.Fatalf("Stop returned while ReindexAll was still in flight (reindexErr=%v)", reindexErr)
	}
}

// SCH-2: scheduler close/idle edge cases must not panic or leave waiters with
// non-terminating idle channels.
func TestSCH2_SchedulerCloseAndIdleEdges(t *testing.T) {
	t.Run("close without prior idle or registration", func(t *testing.T) {
		s := newPassScheduler()
		ws7AssertNoPanic(t, "scheduler.close()", func() { s.close() })

		idle := s.idle()
		select {
		case <-idle:
		case <-time.After(300 * time.Millisecond):
			t.Fatal("idle() after close returned a non-terminating channel")
		}
	})

	t.Run("stub registration then seal without idle", func(t *testing.T) {
		s := newPassScheduler()
		ws7AssertNoPanic(t, "registerStub/sealPass1", func() {
			s.registerStub("stub.php", []string{"Vendor\\Base"})
			s.sealPass1()
		})

		idle := s.idle()
		select {
		case <-idle:
		case <-time.After(300 * time.Millisecond):
			t.Fatal("idle() after stub-only seal returned a non-terminating channel")
		}
	})

	t.Run("idle after close stays closed", func(t *testing.T) {
		s := newPassScheduler()
		_ = s.idle()
		s.close()

		idle := s.idle()
		select {
		case <-idle:
		case <-time.After(300 * time.Millisecond):
			t.Fatal("idle() after close returned a fresh non-terminating channel")
		}
	})

	t.Run("nextTask after close terminates", func(t *testing.T) {
		s := newPassScheduler()
		s.idle()
		s.holdPass2UntilSealed()
		s.register("A.php", []string{"App\\A"}, nil, nil, false)
		s.register("B.php", []string{"App\\B"}, nil, nil, false)
		s.sealPass1()
		s.close()

		deadline := time.After(time.Second)
		for {
			type result struct {
				ok bool
			}
			done := make(chan result, 1)
			go func() {
				_, ok := s.nextTask()
				done <- result{ok: ok}
			}()
			select {
			case res := <-done:
				if !res.ok {
					return
				}
			case <-deadline:
				t.Fatal("nextTask after close did not terminate")
			}
		}
	})
}
