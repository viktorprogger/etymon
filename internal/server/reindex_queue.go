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
	sem      chan struct{}
}

func newReindexQueue() *reindexQueue {
	concurrency := runtime.GOMAXPROCS(0)
	if concurrency < 1 {
		concurrency = 1
	}
	return &reindexQueue{
		inflight: make(map[string]bool),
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
				delete(q.inflight, filePath)
				q.mu.Unlock()
				return
			}
			q.inflight[filePath] = false // reset rerun flag, go again
			q.mu.Unlock()
		}
	}()
}
