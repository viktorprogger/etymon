package indexer

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"
)

// ws7Late is the prefix for helpers of the in-flight late-dependency
// regression suite. A late duplicate registration of an already-completed
// dependency adds a new unresolved transitive dependency to a dependent whose
// Pass 2 task was already dequeued and is in flight. The scheduler must revoke
// that in-flight claim, must never enqueue a duplicate task for the same
// generation while the first attempt is still in flight, and must release a
// single current-generation retry only after the invalidated attempt finishes
// and the new dependency completes.

func ws7LateTaskRefs(tasks []*pass2Task) []string {
	out := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if task == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, fmt.Sprintf("%s#%d", task.file, task.generation))
	}
	return out
}

// ws7LateReadySnapshot returns a sorted snapshot of the ready queue, including
// duplicates, without consuming it.
func ws7LateReadySnapshot(s *passScheduler) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ws7LateTaskRefs(s.ready)
	sort.Strings(out)
	return out
}

// ws7LateReadyTasks returns pointers to queued tasks for file without
// consuming them.
func ws7LateReadyTasks(s *passScheduler, file string) []*pass2Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*pass2Task
	for _, task := range s.ready {
		if task.file == file {
			out = append(out, task)
		}
	}
	return out
}

// ws7LateDrainReady dequeues exactly the currently queued tasks through
// nextTask, matching how Pass 2 workers consume the queue.
func ws7LateDrainReady(t *testing.T, s *passScheduler) []*pass2Task {
	t.Helper()
	s.mu.Lock()
	n := len(s.ready)
	s.mu.Unlock()

	out := make([]*pass2Task, 0, n)
	for i := 0; i < n; i++ {
		task, ok := s.nextTask()
		if !ok {
			t.Fatalf("nextTask returned no task while draining %d ready tasks (got %d)", n, i)
		}
		out = append(out, task)
	}
	return out
}

// ws7LateSetupInflightATask builds the deterministic sequence that puts
// A.php's generation-1 task in flight and then adds an unresolved late
// dependency to it:
//
//  1. B1.php declares App\B; its task is dequeued and completed so App\B is
//     Pass 1 complete and the ready queue is empty.
//  2. A.php declares App\A with dependency App\B; its generation-1 task is
//     dequeued via nextTask and left unfinished (in flight).
//  3. B2.php re-declares App\B with late dependency App\E while Pass 1 is not
//     sealed, propagating App\E into A's dependency set.
func ws7LateSetupInflightATask(t *testing.T) (*passScheduler, *pass2Task, <-chan struct{}) {
	t.Helper()

	s := newPassScheduler()

	doneB1 := s.register("B1.php", []string{"App\\B"}, nil, nil, false)
	b1Task, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask returned no task for B1.php")
	}
	if b1Task.file != "B1.php" || b1Task.generation != 1 {
		t.Fatalf("dequeued task = %s#%d, want B1.php#1", b1Task.file, b1Task.generation)
	}
	s.completePass2("B1.php", b1Task.generation)
	select {
	case <-doneB1:
	default:
		t.Fatal("B1.php waiter did not close after its Pass 2 completed")
	}

	doneA := s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	firstTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask returned no task for A.php")
	}
	if firstTask.file != "A.php" || firstTask.generation != 1 {
		t.Fatalf("dequeued task = %s#%d, want A.php#1", firstTask.file, firstTask.generation)
	}

	s.register("B2.php", []string{"App\\B"}, []string{"App\\E"}, nil, false)

	return s, firstTask, doneA
}

// TestWS7InflightLateDependencyRevokesAndRequeuesOnce reproduces the in-flight
// late-dependency regression: while A.php's generation-1 task is dequeued but
// not finished, a late duplicate declaration of its completed dependency App\B
// adds unresolved App\E. The in-flight task must lose its claim, no duplicate
// A task may be enqueued while the first attempt is in flight, and exactly one
// current-generation retry must be queued once the invalidated attempt is
// finished/aborted and App\E is complete.
func TestWS7InflightLateDependencyRevokesAndRequeuesOnce(t *testing.T) {
	s, firstTask, doneA := ws7LateSetupInflightATask(t)

	// The late unresolved dependency must revoke the in-flight task's claim so
	// its Pass 2 write can never commit.
	claimWhileInflight := s.claimPass2(firstTask)

	// Registering E.php completes App\E, releasing A's pending count. While
	// the first A task is still in flight, no duplicate A task may be queued.
	s.register("E.php", []string{"App\\E"}, nil, nil, false)

	readyAWhileInflight := ws7LateReadyTasks(s, "A.php")
	if claimWhileInflight || len(readyAWhileInflight) != 0 {
		t.Fatalf(
			"late dependency App\\E handled incorrectly while A.php gen-1 task is in flight: claimPass2(firstTask)=%v, ready A tasks=%v, all ready=%v; want claim=false and no duplicate A task",
			claimWhileInflight,
			ws7LateTaskRefs(readyAWhileInflight),
			ws7LateReadySnapshot(s),
		)
	}

	// Finishing/aborting the invalidated first attempt releases its in-flight
	// slot. App\E is already complete, so exactly one retry for the current
	// generation must be enqueued now.
	s.completePass2("A.php", firstTask.generation)

	select {
	case <-doneA:
		t.Fatal("A.php done channel closed when the invalidated in-flight attempt aborted, before the retry completed")
	default:
	}

	readyAAfterAbort := ws7LateReadyTasks(s, "A.php")
	if len(readyAAfterAbort) != 1 {
		t.Fatalf(
			"ready A tasks after aborting invalidated first attempt = %v, all ready=%v; want exactly one current-generation retry",
			ws7LateTaskRefs(readyAAfterAbort),
			ws7LateReadySnapshot(s),
		)
	}
	if readyAAfterAbort[0].generation != 1 {
		t.Fatalf("retry A task generation = %d, want 1 (same Pass 1 generation)", readyAAfterAbort[0].generation)
	}

	// Drain all queued tasks as workers would, complete the non-A tasks, and
	// verify the single A retry is claimable.
	tasks := ws7LateDrainReady(t, s)
	var aTasks []*pass2Task
	for _, task := range tasks {
		if task.file == "A.php" {
			aTasks = append(aTasks, task)
			continue
		}
		s.completePass2(task.file, task.generation)
	}
	if len(aTasks) != 1 {
		t.Fatalf("drained A tasks = %v, want exactly one retry", ws7LateTaskRefs(aTasks))
	}
	retry := aTasks[0]
	if !s.claimPass2(retry) {
		t.Fatalf("claimPass2(retry A.php#%d) = false; want true for the current generation", retry.generation)
	}

	s.completePass2(retry.file, retry.generation)

	select {
	case <-doneA:
	default:
		t.Fatal("A.php done channel did not close after the retry completed")
	}
	if extra := ws7LateReadyTasks(s, "A.php"); len(extra) != 0 {
		t.Fatalf("duplicate A task remained after retry completion: %v", ws7LateTaskRefs(extra))
	}

	// Repeated completion of a finished generation must not close done twice
	// or panic.
	ws7AssertNoPanic(t, "repeated completePass2 after retry completion", func() {
		s.completePass2("A.php", 1)
	})
}

// TestWS7InflightLateDependencyRetryWaitsForDependency verifies the ordering
// half of the contract: if the invalidated in-flight attempt is aborted while
// the late dependency is still unresolved, no retry is queued until that
// dependency completes; then exactly one retry for the current generation is
// queued, claimable, and closes the done channel once.
func TestWS7InflightLateDependencyRetryWaitsForDependency(t *testing.T) {
	s, firstTask, doneA := ws7LateSetupInflightATask(t)

	// Abort the invalidated in-flight attempt before App\E is complete.
	s.completePass2("A.php", firstTask.generation)

	if early := ws7LateReadyTasks(s, "A.php"); len(early) != 0 {
		t.Fatalf("A retry queued before late dependency App\\E completed: %v (all ready=%v)",
			ws7LateTaskRefs(early), ws7LateReadySnapshot(s))
	}

	s.register("E.php", []string{"App\\E"}, nil, nil, false)

	readyA := ws7LateReadyTasks(s, "A.php")
	if len(readyA) != 1 {
		t.Fatalf(
			"ready A tasks after App\\E completed = %v, all ready=%v; want exactly one current-generation retry",
			ws7LateTaskRefs(readyA),
			ws7LateReadySnapshot(s),
		)
	}
	if readyA[0].generation != 1 {
		t.Fatalf("retry A task generation = %d, want 1", readyA[0].generation)
	}

	select {
	case <-doneA:
		t.Fatal("A.php done channel closed before its retry completed")
	default:
	}

	tasks := ws7LateDrainReady(t, s)
	var aTasks []*pass2Task
	for _, task := range tasks {
		if task.file == "A.php" {
			aTasks = append(aTasks, task)
			continue
		}
		s.completePass2(task.file, task.generation)
	}
	if len(aTasks) != 1 {
		t.Fatalf("drained A tasks = %v, want exactly one retry", ws7LateTaskRefs(aTasks))
	}
	retry := aTasks[0]
	if !s.claimPass2(retry) {
		t.Fatalf("claimPass2(retry A.php#%d) = false; want true for the current generation", retry.generation)
	}
	s.completePass2(retry.file, retry.generation)

	select {
	case <-doneA:
	default:
		t.Fatal("A.php done channel did not close after the retry completed")
	}
	if extra := ws7LateReadyTasks(s, "A.php"); len(extra) != 0 {
		t.Fatalf("duplicate A task remained after retry completion: %v", ws7LateTaskRefs(extra))
	}
}

// TestWS7InflightLateDependencyIndexerAbortsStaleTask drives the same in-flight
// late-dependency sequence through a minimal real indexer. The invalidated
// in-flight task must abort cleanly through runPass2Task without writing stale
// usage rows, and the cleanup must queue exactly one retry after App\E
// completes.
func TestWS7InflightLateDependencyIndexerAbortsStaleTask(t *testing.T) {
	idx, root := ws7NewMinimalIndexer(t)
	s := newPassScheduler()
	idx.scheduler = s

	b1Path := filepath.Join(root, "B1.php")
	aPath := filepath.Join(root, "A.php")
	b2Path := filepath.Join(root, "B2.php")
	ePath := filepath.Join(root, "E.php")

	doneB1 := s.register(b1Path, []string{"App\\B"}, nil, nil, false)
	b1Task, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask returned no task for B1.php")
	}
	s.completePass2(b1Task.file, b1Task.generation)
	select {
	case <-doneB1:
	default:
		t.Fatal("B1.php waiter did not close after its Pass 2 completed")
	}

	staleContent := []byte("<?php\nnamespace App;\nfunction ws7LateA() {\n    $x->staleMethod();\n}\n")
	doneA := s.register(aPath, []string{"App\\A"}, []string{"App\\B"}, staleContent, true)
	firstTask, ok := s.nextTask()
	if !ok {
		t.Fatal("nextTask returned no task for A.php")
	}
	if firstTask.file != aPath || firstTask.generation != 1 {
		t.Fatalf("dequeued task = %s#%d, want %s#1", firstTask.file, firstTask.generation, aPath)
	}

	// Late duplicate declaration of App\B adds unresolved App\E while A.php's
	// generation-1 task is in flight and Pass 1 is not sealed.
	s.register(b2Path, []string{"App\\B"}, []string{"App\\E"}, nil, false)

	claimWhileInflight := s.claimPass2(firstTask)

	// Running the invalidated in-flight task must abort as a no-op: no stale
	// usage rows may be persisted while App\E is unresolved.
	ws7AssertNoPanic(t, "runPass2Task(invalidated in-flight A task)", func() {
		idx.runPass2Task(firstTask)
	})

	usages := ws7Usages(t, idx, aPath)
	names := ws7UsageNames(t, idx, aPath)
	if containsName(names, "staleMethod") {
		t.Fatalf(
			"invalidated in-flight A task committed stale usage rows while App\\E was unresolved: claimPass2(firstTask)=%v, usages=%s",
			claimWhileInflight,
			ws7FormatUsages(usages),
		)
	}
	if claimWhileInflight {
		t.Fatal("claimPass2(first in-flight A task) = true after late unresolved dependency App\\E was added; want false")
	}
	select {
	case <-doneA:
		t.Fatal("A.php done channel closed on aborted invalidated attempt while App\\E was still unresolved")
	default:
	}
	if early := ws7LateReadyTasks(s, aPath); len(early) != 0 {
		t.Fatalf("A retry queued before App\\E completed: %v (all ready=%v)",
			ws7LateTaskRefs(early), ws7LateReadySnapshot(s))
	}

	// Completing App\E must enqueue exactly one current-generation retry.
	s.register(ePath, []string{"App\\E"}, nil, nil, false)

	readyA := ws7LateReadyTasks(s, aPath)
	if len(readyA) != 1 {
		t.Fatalf(
			"ready A tasks after App\\E completed = %v, all ready=%v; want exactly one current-generation retry",
			ws7LateTaskRefs(readyA),
			ws7LateReadySnapshot(s),
		)
	}

	tasks := ws7LateDrainReady(t, s)
	var aTasks []*pass2Task
	for _, task := range tasks {
		if task.file == aPath {
			aTasks = append(aTasks, task)
			continue
		}
		s.completePass2(task.file, task.generation)
	}
	if len(aTasks) != 1 {
		t.Fatalf("drained A tasks = %v, want exactly one retry", ws7LateTaskRefs(aTasks))
	}
	retry := aTasks[0]
	if retry.generation != 1 {
		t.Fatalf("retry A task generation = %d, want 1", retry.generation)
	}
	if !s.claimPass2(retry) {
		t.Fatalf("claimPass2(retry A task) = false; want true for the current generation")
	}
	ws7AssertNoPanic(t, "runPass2Task(valid A retry)", func() {
		idx.runPass2Task(retry)
	})

	select {
	case <-doneA:
	default:
		t.Fatal("A.php done channel did not close after the valid retry completed")
	}
	if extra := ws7LateReadyTasks(s, aPath); len(extra) != 0 {
		t.Fatalf("duplicate A task remained after valid retry completed: %v", ws7LateTaskRefs(extra))
	}
}
