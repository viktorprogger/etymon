package server

import (
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReindexQueue_CoalescedRerunUsesLatestCallback(t *testing.T) {
	q := newReindexQueue()
	const path = "file.php"

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	var mu sync.Mutex
	var calls []string
	record := func(name string) {
		mu.Lock()
		calls = append(calls, name)
		mu.Unlock()
	}

	var firstBlocked atomic.Bool
	first := func() {
		record("first")
		if firstBlocked.CompareAndSwap(false, true) {
			close(firstStarted)
			<-releaseFirst
		}
	}
	second := func() {
		record("second")
	}

	q.Submit(path, first)
	<-firstStarted

	// Submit a second callback while the first pass is still in flight. The
	// coalesced rerun must execute this latest callback, not the original one.
	q.Submit(path, second)
	close(releaseFirst)
	q.Wait()

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()

	want := []string{"first", "second"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("coalesced rerun executed callbacks %v, want %v", got, want)
	}
}

func TestReindexQueue_CoalescedRerunUsesLatestOfMultipleSubmissions(t *testing.T) {
	q := newReindexQueue()
	const path = "file.php"

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})

	var mu sync.Mutex
	var calls []string
	record := func(name string) {
		mu.Lock()
		calls = append(calls, name)
		mu.Unlock()
	}

	var firstBlocked atomic.Bool
	first := func() {
		record("first")
		if firstBlocked.CompareAndSwap(false, true) {
			close(firstStarted)
			<-releaseFirst
		}
	}
	second := func() { record("second") }
	third := func() { record("third") }
	fourth := func() { record("fourth") }

	q.Submit(path, first)
	<-firstStarted

	// A burst of submissions while one pass is in flight must coalesce into a
	// single rerun that executes the most recently submitted callback.
	q.Submit(path, second)
	q.Submit(path, third)
	q.Submit(path, fourth)
	close(releaseFirst)
	q.Wait()

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()

	want := []string{"first", "fourth"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("coalesced rerun executed callbacks %v, want %v", got, want)
	}
}

func TestReindexQueue_WaitForNilWaitersMapDoesNotPanic(t *testing.T) {
	// Struct-literal construction leaves waiters nil, matching the zero value of
	// the struct's internal maps. Submit must still work and WaitFor must not
	// panic when registering a waiter.
	q := &reindexQueue{
		inflight: make(map[string]bool),
		sem:      make(chan struct{}, 1),
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var workFinished atomic.Bool

	q.Submit("file.php", func() {
		close(started)
		<-release
		workFinished.Store(true)
	})
	<-started

	// WaitFor is called synchronously so the nil-map panic surfaces in this test
	// goroutine and turns into a clean failure rather than crashing the package.
	// A timer releases the in-flight work only if WaitFor blocks as expected.
	var releaseOnce sync.Once
	releaseWork := func() {
		releaseOnce.Do(func() { close(release) })
	}
	timer := time.AfterFunc(50*time.Millisecond, releaseWork)
	defer timer.Stop()

	func() {
		defer func() {
			if r := recover(); r != nil {
				releaseWork()
				t.Fatalf("WaitFor panicked with nil waiters map: %v", r)
			}
		}()
		q.WaitFor([]string{"file.php"})
	}()

	releaseWork()
	if !workFinished.Load() {
		t.Fatal("WaitFor returned before the in-flight callback finished")
	}
}
