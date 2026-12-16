package indexer

import (
	"sort"
	"sync"
)

// pass2Task is one queued Pass 2 execution. done is closed exactly once, when
// the task's generation completes or is superseded.
type pass2Task struct {
	file       string
	generation int
	content    []byte
	hasContent bool
	// bulk marks a task registered while initial Pass 2 was held, i.e. part
	// of the initial bulk pass that may read the immutable snapshot.
	bulk bool
	done chan struct{}
}

// filePass is the scheduler state of one registered file.
type filePass struct {
	file        string
	generation  int
	deps        map[string]struct{}
	declared    map[string]struct{}
	pending     int
	pass2Queued bool
	pass2Done   bool
	// bulk is captured at registration time from holdPass2, so only files
	// registered during the initial held Pass 1 are marked bulk.
	bulk       bool
	done       chan struct{}
	content    []byte
	hasContent bool
}

// passScheduler orders Pass 2 behind the Pass 1 completion of every direct and
// transitive dependency while staying safe on dependency cycles.
//
// Invariants:
//   - completed holds every dependency name whose Pass 1 is durable.
//   - resolved[name] is the transitive dependency closure of the file that
//     declared name, captured when that file completed Pass 1.
//   - waitingOn[dep] holds files whose pending count includes dep.
//   - a file is enqueued for Pass 2 exactly once per generation, when pending
//     reaches zero.
type passScheduler struct {
	mu          sync.Mutex
	cond        *sync.Cond
	files       map[string]*filePass
	completed   map[string]struct{}
	resolved    map[string]map[string]struct{}
	waitingOn   map[string]map[string]struct{}
	ready       []*pass2Task
	generations map[string]int
	pending     int
	pass1Sealed bool
	holdPass2   bool
	closed      bool
	idleCh      chan struct{}
	idleClosed  bool

	// Measurement counters, guarded by mu.
	registered   int
	enqueued     int
	completedCnt int
	released     int
}

func newPassScheduler() *passScheduler {
	s := &passScheduler{
		files:       make(map[string]*filePass),
		completed:   make(map[string]struct{}),
		resolved:    make(map[string]map[string]struct{}),
		waitingOn:   make(map[string]map[string]struct{}),
		generations: make(map[string]int),
	}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func setOf(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		if v != "" {
			out[v] = struct{}{}
		}
	}
	return out
}

func cloneSet(values map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for v := range values {
		out[v] = struct{}{}
	}
	return out
}

func mergeSet(dst, src map[string]struct{}) {
	for v := range src {
		dst[v] = struct{}{}
	}
}

// idle returns a channel closed when every registered file has finished Pass 2
// after Pass 1 was sealed. A registration after that starts a new idle epoch.
func (s *passScheduler) idle() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureIdleLocked()
	return s.idleCh
}

func (s *passScheduler) ensureIdleLocked() {
	if s.idleCh == nil || s.idleClosed {
		s.idleCh = make(chan struct{})
		s.idleClosed = false
	}
}

func (s *passScheduler) updateIdleLocked() {
	if s.pending == 0 && s.pass1Sealed && !s.idleClosed {
		close(s.idleCh)
		s.idleClosed = true
	}
}

func (s *passScheduler) isCompletedLocked(name string) bool {
	_, ok := s.completed[name]
	return ok
}

func (s *passScheduler) addWaiterLocked(dep, file string) {
	waiters, ok := s.waitingOn[dep]
	if !ok {
		waiters = make(map[string]struct{})
		s.waitingOn[dep] = waiters
	}
	waiters[file] = struct{}{}
}

func (s *passScheduler) detachLocked(f *filePass) {
	for dep := range f.deps {
		waiters, ok := s.waitingOn[dep]
		if !ok {
			continue
		}
		delete(waiters, f.file)
		if len(waiters) == 0 {
			delete(s.waitingOn, dep)
		}
	}
}

// expandLocked unions resolved closures of every already completed dependency
// until the set stops growing.
func (s *passScheduler) expandLocked(deps map[string]struct{}) {
	for {
		changed := false
		for dep := range deps {
			if !s.isCompletedLocked(dep) {
				continue
			}
			for transitive := range s.resolved[dep] {
				if _, ok := deps[transitive]; ok {
					continue
				}
				deps[transitive] = struct{}{}
				changed = true
			}
		}
		if !changed {
			return
		}
	}
}

// register records the Pass 1 completion of file: declared names become visible
// to waiters, and the file's own Pass 2 is queued once all its dependencies are
// complete. The returned channel closes when this generation's Pass 2 finishes
// or is superseded.
func (s *passScheduler) register(file string, declared, deps []string, content []byte, hasContent bool) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	s.ensureIdleLocked()

	if old := s.files[file]; old != nil && !old.pass2Done {
		// A newer generation supersedes the old one; its waiter is released and
		// its queued task becomes a no-op.
		old.pass2Done = true
		close(old.done)
		s.detachLocked(old)
	} else {
		s.pending++
	}

	gen := s.generations[file] + 1
	s.generations[file] = gen
	f := &filePass{
		file:       file,
		generation: gen,
		deps:       setOf(deps),
		declared:   setOf(declared),
		bulk:       s.holdPass2,
		done:       make(chan struct{}),
		content:    content,
		hasContent: hasContent,
	}
	s.files[file] = f
	s.registered++

	if !s.holdPass2 {
		s.expandLocked(f.deps)
		if !s.pass1Sealed {
			for dep := range f.deps {
				if _, own := f.declared[dep]; own || s.isCompletedLocked(dep) {
					continue
				}
				f.pending++
				s.addWaiterLocked(dep, file)
			}
		}
	}

	for _, name := range declared {
		if s.holdPass2 {
			// While Pass 2 is held nothing can be enqueued, so the closure
			// cannot create waiters; keep the completed-name invariant only.
			s.completeLocked(name, nil)
			continue
		}
		s.completeLocked(name, f.deps)
	}

	if f.pending == 0 {
		s.enqueueLocked(f)
	}
	s.updateIdleLocked()
	return f.done
}

// registerStub records a stub file's declarations as Pass 1 complete without
// enqueueing Pass 2: stub usages are never resolved, but workspace files may
// wait on the declarations.
func (s *passScheduler) registerStub(file string, declared []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.holdPass2 {
		// Held Pass 2 cannot run, so stub usages are never resolved and the
		// declared closure is not needed for waiters.
		for _, name := range declared {
			s.completeLocked(name, nil)
		}
		s.updateIdleLocked()
		return
	}
	closure := setOf(declared)
	for name := range closure {
		s.completeLocked(name, closure)
	}
	s.updateIdleLocked()
}

// completeLocked marks name as Pass 1 complete and releases its waiters,
// merging the declaring file's transitive dependencies into them.
func (s *passScheduler) completeLocked(name string, closure map[string]struct{}) {
	if _, ok := s.completed[name]; ok {
		mergeSet(s.resolved[name], closure)
		return
	}
	s.completed[name] = struct{}{}
	s.resolved[name] = cloneSet(closure)
	s.completedCnt++

	waiters := s.waitingOn[name]
	delete(s.waitingOn, name)
	for file := range waiters {
		f := s.files[file]
		if f == nil || f.pass2Done {
			continue
		}
		f.pending--
		s.released++
		for dep := range s.resolved[name] {
			if _, own := f.declared[dep]; own {
				continue
			}
			if _, ok := f.deps[dep]; ok {
				continue
			}
			f.deps[dep] = struct{}{}
			if s.isCompletedLocked(dep) || s.pass1Sealed {
				continue
			}
			f.pending++
			s.addWaiterLocked(dep, f.file)
		}
		if f.pending == 0 {
			s.enqueueLocked(f)
		}
	}
}

func (s *passScheduler) enqueueLocked(f *filePass) {
	if s.holdPass2 || f.pass2Done || f.pass2Queued {
		return
	}
	f.pass2Queued = true
	s.ready = append(s.ready, &pass2Task{
		file:       f.file,
		generation: f.generation,
		content:    f.content,
		hasContent: f.hasContent,
		bulk:       f.bulk,
		done:       f.done,
	})
	s.enqueued++
	s.cond.Signal()
}

// nextTask blocks until a Pass 2 task is ready or the scheduler is closed.
func (s *passScheduler) nextTask() (*pass2Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.ready) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.ready) == 0 {
		return nil, false
	}
	task := s.ready[0]
	s.ready = s.ready[1:]
	return task, true
}

// completePass2 marks a task generation finished. Stale generations are no-ops
// because a superseding registration already released their waiter.
func (s *passScheduler) completePass2(file string, generation int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	f := s.files[file]
	if f == nil || f.generation != generation || f.pass2Done {
		return
	}
	f.pass2Done = true
	close(f.done)
	s.pending--
	s.updateIdleLocked()
}

// holdPass2UntilSealed holds enqueueing new Pass 2 tasks until sealPass1
// releases them. Files that become ready while held stay pending; sealing
// enqueues every file whose dependencies are resolved.
func (s *passScheduler) holdPass2UntilSealed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdPass2 = true
}

// sealPass1 declares that no further Pass 1 work will arrive: dependencies that
// are still incomplete (vendor or missing classes) can never complete, so they
// are treated as satisfied to avoid waiting forever.
func (s *passScheduler) sealPass1() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.pass1Sealed {
		return
	}
	s.pass1Sealed = true
	for len(s.waitingOn) > 0 {
		var dep string
		for d := range s.waitingOn {
			dep = d
			break
		}
		s.completeLocked(dep, nil)
	}
	// Release the hold only after missing dependencies and cycles have been
	// resolved, so every file that is ready now is enqueued exactly once.
	s.holdPass2 = false
	for _, f := range s.files {
		if !f.pass2Done && !f.pass2Queued && f.pending == 0 {
			s.enqueueLocked(f)
		}
	}
	s.updateIdleLocked()
}

// close releases every waiter and stops the Pass 2 executors.
func (s *passScheduler) close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return
	}
	s.closed = true
	s.pass1Sealed = true
	for _, f := range s.files {
		if !f.pass2Done {
			f.pass2Done = true
			close(f.done)
		}
	}
	s.pending = 0
	s.updateIdleLocked()
	s.cond.Broadcast()
}

// stats returns a snapshot of scheduler counters for profiling.
func (s *passScheduler) stats() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]int{
		"registered": s.registered,
		"enqueued":   s.enqueued,
		"completed":  s.completedCnt,
		"released":   s.released,
		"pending":    s.pending,
	}
}

// sortedDeps is a small helper used by diagnostics and tests.
func sortedDeps(deps map[string]struct{}) []string {
	out := make([]string, 0, len(deps))
	for dep := range deps {
		out = append(out, dep)
	}
	sort.Strings(out)
	return out
}
