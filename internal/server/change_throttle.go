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
	t.pending[path] = struct{}{}
	if t.timer != nil {
		t.timer.Reset(t.delay)
	} else {
		t.timer = time.AfterFunc(t.delay, t.fire)
	}
}

func (t *changeThrottle) fire() {
	t.mu.Lock()
	paths := make([]string, 0, len(t.pending))
	for p := range t.pending {
		paths = append(paths, p)
	}
	t.pending = make(map[string]struct{})
	t.timer = nil
	t.mu.Unlock()
	t.flush(paths)
}
