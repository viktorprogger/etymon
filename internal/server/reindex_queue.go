package server

import (
	"runtime"
	"sync"
)

// reindexQueue coalesces concurrent reindex requests for the same file.
//
// If a file is already being indexed when a new request arrives, the new
// request sets a "rerun" flag instead of spawning another goroutine. Once
// the running goroutine finishes its current pass, it checks the flag and
// performs another pass before releasing the slot. This guarantees that the
// index always reflects the latest file state while bounding the number of
// concurrent goroutines to at most one per file and at most [concurrency]
// total.
type reindexQueue struct {
	mu       sync.Mutex
	inflight map[string]bool // filePath -> needsRerun
	waiters  map[string][]chan struct{}
	sem      chan struct{}

	// cond is created lazily under mu so direct struct-literal construction of a
	// reindexQueue keeps working.
	cond *sync.Cond
}

// waitCond returns the queue's condition variable, creating it on first use. Callers must hold
// q.mu.
func (q *reindexQueue) waitCond() *sync.Cond {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
	return q.cond
}

// Wait blocks until every submitted file task (including coalesced reruns) has finished and the
// queue is idle. Work submitted while Wait is blocked is also waited for. q.mu is released while
// blocked, so callbacks that Submit more work cannot deadlock against Wait.
func (q *reindexQueue) Wait() {
	q.mu.Lock()
	defer q.mu.Unlock()

	cond := q.waitCond()
	for len(q.inflight) > 0 {
		cond.Wait()
	}
}

// WaitFor blocks until the given paths have no in-flight work left. Paths that are idle return
// immediately, and unrelated queued work is not waited for. Callers must not hold locks needed by
// the queued work.
func (q *reindexQueue) WaitFor(paths []string) {
	q.mu.Lock()
	var pending []chan struct{}
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if _, active := q.inflight[path]; !active {
			continue
		}
		ch := make(chan struct{})
		q.waiters[path] = append(q.waiters[path], ch)
		pending = append(pending, ch)
	}
	q.mu.Unlock()

	for _, ch := range pending {
		<-ch
	}
}

// finishLocked removes a completed path and releases its waiters. Callers must hold q.mu.
func (q *reindexQueue) finishLocked(filePath string) {
	delete(q.inflight, filePath)
	for _, ch := range q.waiters[filePath] {
		close(ch)
	}
	delete(q.waiters, filePath)
	if q.cond != nil {
		q.cond.Broadcast()
	}
}

func newReindexQueue() *reindexQueue {
	concurrency := runtime.GOMAXPROCS(0)
	if concurrency < 1 {
		concurrency = 1
	}
	return &reindexQueue{
		inflight: make(map[string]bool),
		waiters:  make(map[string][]chan struct{}),
		sem:      make(chan struct{}, concurrency),
	}
}

// Submit schedules fn to run for filePath. If filePath is already being
// processed, fn will be executed again after the current pass finishes
// (coalescing). At most one goroutine per filePath is active at any time.
func (q *reindexQueue) Submit(filePath string, fn func()) {
	q.mu.Lock()
	needsRerun, active := q.inflight[filePath]
	if active {
		if !needsRerun {
			q.inflight[filePath] = true // request a rerun after current pass
		}
		q.mu.Unlock()
		return
	}
	q.inflight[filePath] = false // in-flight, no rerun needed yet
	q.mu.Unlock()

	go func() {
		q.sem <- struct{}{}
		defer func() { <-q.sem }()

		for {
			fn()

			q.mu.Lock()
			if !q.inflight[filePath] {
				q.finishLocked(filePath)
				q.mu.Unlock()
				return
			}
			q.inflight[filePath] = false // reset rerun flag, go again
			q.mu.Unlock()
		}
	}()
}
