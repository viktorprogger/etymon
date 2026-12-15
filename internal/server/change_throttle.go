package server

import (
	"sync"
	"time"
)

type changeThrottle struct {
	mu      sync.Mutex
	pending map[string]struct{}
	timer   *time.Timer
	delay   time.Duration
	flush   func(paths []string)
	stopped bool
	flushMu sync.Mutex

	// gen identifies the currently armed timer so a callback from a timer that was
	// stopped or flushed synchronously cannot touch the state of a newer timer.
	gen uint64
}

func newChangeThrottle(delay time.Duration, flush func(paths []string)) *changeThrottle {
	return &changeThrottle{
		pending: make(map[string]struct{}),
		delay:   delay,
		flush:   flush,
	}
}

func (t *changeThrottle) Add(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return
	}
	t.pending[path] = struct{}{}
	if t.timer != nil {
		t.timer.Reset(t.delay)
		return
	}
	t.gen++
	gen := t.gen
	t.timer = time.AfterFunc(t.delay, func() { t.fire(gen) })
}

// FlushNow synchronously flushes any pending paths without waiting for the debounce delay. It
// serializes with the timer callback and Stop via flushMu, so a flush never runs concurrently
// with another flush. After Stop it is a no-op.
func (t *changeThrottle) FlushNow() {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if len(t.pending) == 0 {
		t.mu.Unlock()
		return
	}
	paths := make([]string, 0, len(t.pending))
	for p := range t.pending {
		paths = append(paths, p)
	}
	t.pending = make(map[string]struct{})
	// Invalidate any timer callback that already started firing before the Stop above.
	t.gen++
	t.mu.Unlock()

	t.flush(paths)
}

// Stop cancels any pending flush, prevents future adds from scheduling work, and waits for an
// in-flight flush callback to finish. It is idempotent.
func (t *changeThrottle) Stop() {
	t.mu.Lock()
	if !t.stopped {
		t.stopped = true
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
		t.pending = make(map[string]struct{})
	}
	t.mu.Unlock()

	// Wait for any flush already in progress so no callback runs after Stop returns.
	t.flushMu.Lock()
	defer t.flushMu.Unlock() //nolint:gocritic // lock/unlock pair is a barrier, not a critical section
}

func (t *changeThrottle) fire(gen uint64) {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()

	t.mu.Lock()
	if t.stopped || t.gen != gen {
		t.mu.Unlock()
		return
	}
	paths := make([]string, 0, len(t.pending))
	for p := range t.pending {
		paths = append(paths, p)
	}
	t.pending = make(map[string]struct{})
	t.timer = nil
	t.mu.Unlock()
	if len(paths) == 0 {
		return
	}
	t.flush(paths)
}
