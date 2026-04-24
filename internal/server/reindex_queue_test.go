package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReindexQueue_SingleFile_NoDuplicateGoroutines(t *testing.T) {
	q := newReindexQueue()

	var concurrent int64
	var maxConcurrent int64
	var mu sync.Mutex
	var done sync.WaitGroup

	const submissions = 50
	done.Add(1)

	// Block the first goroutine so subsequent submissions pile up.
	unblock := make(chan struct{})

	runs := int64(0)
	work := func() {
		cur := atomic.AddInt64(&concurrent, 1)
		mu.Lock()
		if cur > maxConcurrent {
			maxConcurrent = cur
		}
		mu.Unlock()

		if atomic.LoadInt64(&runs) == 0 {
			<-unblock // first run: wait until all submissions are done
		}
		atomic.AddInt64(&runs, 1)
		atomic.AddInt64(&concurrent, -1)
	}

	for i := 0; i < submissions; i++ {
		q.Submit("file.php", work)
	}

	// All submissions are queued; unblock the first goroutine.
	close(unblock)

	// Wait until the queue drains (at most 2 runs: the blocked one + one coalesced rerun).
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("queue did not drain within timeout; runs=%d", atomic.LoadInt64(&runs))
		case <-time.After(10 * time.Millisecond):
		}
		q.mu.Lock()
		idle := len(q.inflight) == 0
		q.mu.Unlock()
		if idle {
			goto drained
		}
	}
drained:

	if got := maxConcurrent; got > 1 {
		t.Errorf("expected at most 1 concurrent goroutine per file, got %d", got)
	}

	r := atomic.LoadInt64(&runs)
	if r < 1 || r > 2 {
		// Exactly 1 run if no rerun was needed, or 2 if the rerun flag was set.
		t.Errorf("expected 1 or 2 runs for coalesced submissions, got %d", r)
	}
}

func TestReindexQueue_DifferentFiles_RunConcurrently(t *testing.T) {
	q := &reindexQueue{
		inflight: make(map[string]bool),
		sem:      make(chan struct{}, 4), // room for 4 concurrent goroutines
	}

	var wg sync.WaitGroup
	started := make(chan string, 10)

	for _, file := range []string{"a.php", "b.php", "c.php"} {
		file := file
		wg.Add(1)
		q.Submit(file, func() {
			started <- file
			time.Sleep(20 * time.Millisecond)
			wg.Done()
		})
	}

	wg.Wait()

	if len(started) != 3 {
		t.Errorf("expected 3 files processed, got %d", len(started))
	}
}

func TestReindexQueue_SemaphoreLimitsConcurrency(t *testing.T) {
	const limit = 2
	q := &reindexQueue{
		inflight: make(map[string]bool),
		sem:      make(chan struct{}, limit),
	}

	var concurrent int64
	var maxConcurrent int64
	var mu sync.Mutex
	var wg sync.WaitGroup

	for i := 0; i < 10; i++ {
		file := string(rune('a'+i)) + ".php"
		wg.Add(1)
		q.Submit(file, func() {
			cur := atomic.AddInt64(&concurrent, 1)
			mu.Lock()
			if cur > maxConcurrent {
				maxConcurrent = cur
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			atomic.AddInt64(&concurrent, -1)
			wg.Done()
		})
	}

	wg.Wait()

	if maxConcurrent > limit {
		t.Errorf("semaphore limit %d violated: max concurrent was %d", limit, maxConcurrent)
	}
}
