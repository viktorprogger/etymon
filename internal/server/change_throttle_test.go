package server

import (
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestChangeThrottle_FiresAfterDelay(t *testing.T) {
	var mu sync.Mutex
	var got []string

	ct := newChangeThrottle(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
	})

	ct.Add("/a.php")

	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	assert.Empty(t, got, "should not fire before delay")
	mu.Unlock()

	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"/a.php"}, got)
	mu.Unlock()
}

func TestChangeThrottle_AccumulatesMultiplePaths(t *testing.T) {
	var mu sync.Mutex
	var got []string

	ct := newChangeThrottle(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
	})

	ct.Add("/a.php")
	ct.Add("/b.php")
	ct.Add("/c.php")

	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	sort.Strings(got)
	assert.Equal(t, []string{"/a.php", "/b.php", "/c.php"}, got)
	mu.Unlock()
}

func TestChangeThrottle_DeduplicatesSamePath(t *testing.T) {
	var mu sync.Mutex
	var got []string

	ct := newChangeThrottle(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
	})

	ct.Add("/a.php")
	ct.Add("/a.php")
	ct.Add("/a.php")

	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"/a.php"}, got)
	mu.Unlock()
}

func TestChangeThrottle_ResetsTimerOnNewAdd(t *testing.T) {
	var mu sync.Mutex
	var got []string
	fired := make(chan struct{})

	ct := newChangeThrottle(60*time.Millisecond, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
		close(fired)
	})

	ct.Add("/a.php")
	time.Sleep(40 * time.Millisecond)
	ct.Add("/b.php") // resets the timer

	// At this point only 40ms passed since first Add, timer reset to 60ms more
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	assert.Empty(t, got, "should not have fired yet after timer reset")
	mu.Unlock()

	// Wait for the reset timer to fire
	select {
	case <-fired:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("flush was never called")
	}

	mu.Lock()
	sort.Strings(got)
	assert.Equal(t, []string{"/a.php", "/b.php"}, got)
	mu.Unlock()
}

func TestChangeThrottle_ClearsAfterFire(t *testing.T) {
	calls := 0
	var mu sync.Mutex
	var allPaths [][]string

	ct := newChangeThrottle(50*time.Millisecond, func(paths []string) {
		mu.Lock()
		calls++
		allPaths = append(allPaths, paths)
		mu.Unlock()
	})

	ct.Add("/a.php")
	time.Sleep(150 * time.Millisecond)

	ct.Add("/b.php")
	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, calls, "should fire twice for two separate bursts")
	assert.Equal(t, []string{"/a.php"}, allPaths[0])
	assert.Equal(t, []string{"/b.php"}, allPaths[1])
}
