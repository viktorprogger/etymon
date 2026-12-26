package indexer

import (
	"sort"
	"testing"
	"time"
)

func drainReady(s *passScheduler) []*pass2Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.ready
	s.ready = nil
	return out
}

func readyFiles(s *passScheduler) []string {
	tasks := drainReady(s)
	names := make([]string, 0, len(tasks))
	for _, task := range tasks {
		names = append(names, task.file)
	}
	sort.Strings(names)
	return names
}

func assertReady(t *testing.T, s *passScheduler, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := readyFiles(s)
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v", got, want)
		}
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("channel did not close")
	}
}

func TestSchedulerDirectDependency(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()

	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s)

	s.register("B.php", []string{"App\\B"}, nil, nil, false)
	assertReady(t, s, "A.php", "B.php")

	s.completePass2("A.php", 1)
	s.completePass2("B.php", 1)
	s.sealPass1()
	waitClosed(t, idle)
}

func TestSchedulerDependencyAlreadyCompleted(t *testing.T) {
	s := newPassScheduler()

	s.register("B.php", []string{"App\\B"}, nil, nil, false)
	assertReady(t, s, "B.php")

	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s, "A.php")
}

func TestSchedulerTransitiveDependencyDiscoveredLate(t *testing.T) {
	s := newPassScheduler()

	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s)

	s.register("B.php", []string{"App\\B"}, []string{"App\\C"}, nil, false)
	// A was waiting on B; it now also waits on B's dependency C.
	assertReady(t, s)

	s.register("C.php", []string{"App\\C"}, nil, nil, false)
	assertReady(t, s, "A.php", "B.php", "C.php")
}

func TestSchedulerTwoWaitersOneDependency(t *testing.T) {
	s := newPassScheduler()

	s.register("A.php", []string{"App\\A"}, []string{"App\\D"}, nil, false)
	s.register("B.php", []string{"App\\B"}, []string{"App\\D"}, nil, false)
	assertReady(t, s)

	s.register("D.php", []string{"App\\D"}, nil, nil, false)
	assertReady(t, s, "A.php", "B.php", "D.php")
}

func TestSchedulerCycle(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()

	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	s.register("B.php", []string{"App\\B"}, []string{"App\\A"}, nil, false)

	ready := drainReady(s)
	if len(ready) != 2 {
		t.Fatalf("cycle produced %d ready tasks, want 2", len(ready))
	}
	seen := map[string]bool{}
	for _, task := range ready {
		if seen[task.file] {
			t.Fatalf("duplicate enqueue for %s", task.file)
		}
		seen[task.file] = true
		s.completePass2(task.file, task.generation)
	}

	s.sealPass1()
	waitClosed(t, idle)
}

func TestSchedulerSelfDependency(t *testing.T) {
	s := newPassScheduler()

	s.register("A.php", []string{"App\\A"}, []string{"App\\A"}, nil, false)
	assertReady(t, s, "A.php")
}

func TestSchedulerMissingDependencyReleasedAtSeal(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()

	s.register("A.php", []string{"App\\A"}, []string{"Vendor\\Missing"}, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php")
	s.completePass2("A.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerRepeatedCompletionIsNoop(t *testing.T) {
	s := newPassScheduler()

	s.register("A.php", []string{"App\\A"}, nil, nil, false)
	tasks := drainReady(s)
	if len(tasks) != 1 {
		t.Fatalf("ready = %d, want 1", len(tasks))
	}
	s.completePass2("A.php", tasks[0].generation)
	s.completePass2("A.php", tasks[0].generation)

	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pending = %d after double completion, want 0", pending)
	}
}

func TestSchedulerSupersededGeneration(t *testing.T) {
	s := newPassScheduler()

	first := s.register("A.php", []string{"App\\A"}, nil, nil, false)
	assertReady(t, s, "A.php")
	second := s.register("A.php", []string{"App\\A"}, nil, nil, false)
	waitClosed(t, first)

	tasks := drainReady(s)
	if len(tasks) != 1 || tasks[0].generation != 2 {
		t.Fatalf("ready tasks = %+v, want one generation 2 task", tasks)
	}
	s.completePass2("A.php", 1) // stale generation: no-op
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pending = %d after stale completion, want 1", pending)
	}

	s.completePass2("A.php", 2)
	waitClosed(t, second)
}

func TestSchedulerCloseReleasesWaiters(t *testing.T) {
	s := newPassScheduler()

	done := s.register("A.php", []string{"App\\A"}, []string{"Vendor\\Missing"}, nil, false)
	s.close()
	waitClosed(t, done)

	if _, ok := s.nextTask(); ok {
		t.Fatalf("nextTask returned a task after close")
	}
}

func TestSchedulerHeldUntilSealReleasesReadyTasks(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s)

	s.register("B.php", []string{"App\\B"}, nil, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php", "B.php")

	s.completePass2("A.php", 1)
	s.completePass2("B.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerHeldUntilSealReleasesMissingDependency(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	s.register("A.php", []string{"App\\A"}, []string{"Vendor\\Missing"}, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php")

	s.completePass2("A.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerHeldDeepCompletedChain(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	s.register("C.php", []string{"App\\C"}, nil, nil, false)
	s.register("B.php", []string{"App\\B"}, []string{"App\\C"}, nil, false)
	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php", "B.php", "C.php")

	s.completePass2("A.php", 1)
	s.completePass2("B.php", 1)
	s.completePass2("C.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerHeldStubDeclaration(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	s.registerStub("stub.php", []string{"Vendor\\Base"})
	s.register("A.php", []string{"App\\A"}, []string{"Vendor\\Base"}, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php")

	s.completePass2("A.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerHeldSupersededGeneration(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	first := s.register("A.php", []string{"App\\A"}, nil, nil, false)
	second := s.register("A.php", []string{"App\\A"}, nil, nil, false)
	waitClosed(t, first)

	s.sealPass1()
	tasks := drainReady(s)
	if len(tasks) != 1 || tasks[0].file != "A.php" || tasks[0].generation != 2 {
		t.Fatalf("ready tasks = %+v, want one A.php generation 2 task", tasks)
	}

	s.completePass2("A.php", tasks[0].generation)
	waitClosed(t, second)
	waitClosed(t, idle)
}

func TestSchedulerPostSealPassThrough(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()

	s.sealPass1()
	waitClosed(t, idle)

	s.register("A.php", []string{"App\\A"}, []string{"Vendor\\Missing"}, nil, false)
	assertReady(t, s, "A.php")

	// Registration after the seal starts a new idle epoch.
	idle = s.idle()
	s.completePass2("A.php", 1)
	waitClosed(t, idle)
}

func TestSchedulerHeldTransitiveMissingDependency(t *testing.T) {
	s := newPassScheduler()
	idle := s.idle()
	s.holdPass2UntilSealed()

	s.register("B.php", []string{"App\\B"}, []string{"Vendor\\Missing"}, nil, false)
	s.register("A.php", []string{"App\\A"}, []string{"App\\B"}, nil, false)
	assertReady(t, s)

	s.sealPass1()
	assertReady(t, s, "A.php", "B.php")

	s.completePass2("A.php", 1)
	s.completePass2("B.php", 1)
	waitClosed(t, idle)
}
