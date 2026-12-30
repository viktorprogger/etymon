package indexer

import (
	"sort"
	"strings"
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
	// needsPass2 marks a task whose Pass 1 observed usage forms that can be
	// rewritten or dropped by Pass 2 cross-file lookup. It is copied from the
	// registration and only consulted for bulk initial tasks.
	needsPass2 bool
	// rerunCount records how many Pass 1 reruns this change chain already
	// triggered, so the rerun cap is per change rather than per lifetime.
	rerunCount int
	done       chan struct{}
}

// filePass is the scheduler state of one registered file.
type filePass struct {
	file       string
	generation int
	deps       map[string]struct{}
	declared   map[string]struct{}
	pending    int
	// pass2Queued means one Pass 2 attempt for this generation is outstanding:
	// either waiting in the ready queue or already dequeued and in flight. It
	// stays set until the attempt completes or is withdrawn then handed off to
	// a retry, so at most one attempt can ever exist per generation.
	pass2Queued bool
	// pass2InFlight is set when a worker dequeues the queued attempt and
	// cleared when that attempt completes or aborts.
	pass2InFlight bool
	// pass2Stale marks an in-flight attempt invalidated by a late dependency.
	// Its claim is revoked so it cannot write, and its completion aborts the
	// attempt instead of finishing the generation.
	pass2Stale bool
	pass2Done  bool
	// closedResolved records that this generation's Pass 2 was resolved either
	// before close or by a matching closed-drain task. Close initializes it from
	// pass2Done so Stop can invalidate persisted state only for unresolved files.
	closedResolved bool
	// bulk is captured at registration time from holdPass2, so only files
	// registered during the initial held Pass 1 are marked bulk.
	bulk bool
	// needsPass2 is captured at registration time; initial Pass 1 safe files
	// may skip bulk Pass 2 while all other registrations default to resolving.
	needsPass2 bool
	rerunCount int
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
	// commitMu is the commit serialization barrier. Any scheduler operation
	// that can supersede a generation, propagate a late dependency, release
	// initial Pass 2 or close the scheduler holds commitMu before mu, and
	// commitPass2/commitPass2Batch hold it across generation validation and
	// the storage write while releasing mu for the I/O. Lock ordering is
	// always commitMu -> mu; mu is never held while acquiring commitMu, and
	// no storage I/O or user callback runs while mu is held.
	commitMu    sync.Mutex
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

// normalizeSymbolName canonicalizes a PHP symbol name for dependency matching:
// PHP class, function and method names are case-insensitive.
func normalizeSymbolName(name string) string {
	return strings.ToLower(name)
}

func setOf(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		if v == "" {
			continue
		}
		out[normalizeSymbolName(v)] = struct{}{}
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
// Once the scheduler is closed the channel stays closed.
func (s *passScheduler) idle() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleCh == nil {
		s.idleCh = make(chan struct{})
		s.idleClosed = false
	}
	return s.idleCh
}

func (s *passScheduler) ensureIdleLocked() {
	if s.idleCh == nil || s.idleClosed {
		s.idleCh = make(chan struct{})
		s.idleClosed = false
	}
}

func (s *passScheduler) updateIdleLocked() {
	if s.pending != 0 || !s.pass1Sealed || s.idleClosed {
		return
	}
	if s.idleCh == nil {
		s.idleCh = make(chan struct{})
	}
	close(s.idleCh)
	s.idleClosed = true
}

// waitIdle blocks until Pass 1 is sealed and no registered file has unfinished
// Pass 2 work. It always waits on the current idle epoch, so a registration
// after an earlier idle close starts a new epoch that is also awaited.
func (s *passScheduler) waitIdle() {
	for {
		s.mu.Lock()
		if s.pass1Sealed && s.pending == 0 && s.idleClosed {
			s.mu.Unlock()
			return
		}
		if s.idleCh == nil {
			s.idleCh = make(chan struct{})
			s.idleClosed = false
		}
		ch := s.idleCh
		s.mu.Unlock()
		<-ch
	}
}

// idleNow reports whether the scheduler is currently in the idle state.
func (s *passScheduler) idleNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pass1Sealed && s.pending == 0 && (s.idleCh == nil || s.idleClosed)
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

// withdrawQueuedLocked invalidates a file's outstanding Pass 2 attempt after a
// late dependency discovery means the file must wait again before its Pass 2
// may run. A task still sitting in the ready queue is removed; a task already
// dequeued (in flight) keeps its slot but is marked stale, so its claim is
// revoked and its completion aborts the attempt rather than finishing it.
func (s *passScheduler) withdrawQueuedLocked(f *filePass) {
	if !f.pass2Queued {
		return
	}
	if f.pass2InFlight {
		f.pass2Stale = true
		return
	}
	f.pass2Queued = false
	for idx, task := range s.ready {
		if task.file == f.file && task.generation == f.generation {
			s.ready = append(s.ready[:idx], s.ready[idx+1:]...)
			return
		}
	}
}

// addDependencyLocked records dep as a dependency of f. A dependency that is
// not yet Pass 1 complete while Pass 1 is still open makes f wait on it again,
// withdrawing an already queued task. It reports whether f's dependency set
// grew.
func (s *passScheduler) addDependencyLocked(f *filePass, dep string) bool {
	if dep == "" {
		return false
	}
	if _, own := f.declared[dep]; own {
		return false
	}
	if _, ok := f.deps[dep]; ok {
		return false
	}
	f.deps[dep] = struct{}{}
	if s.isCompletedLocked(dep) || s.pass1Sealed {
		return true
	}
	if f.pass2Queued || f.pass2InFlight {
		s.withdrawQueuedLocked(f)
	}
	f.pending++
	s.addWaiterLocked(dep, f.file)
	return true
}

// inheritLocked merges a completed dependency closure into f's dependency set,
// including transitive closures of completed members. It reports whether
// f's dependency set grew.
func (s *passScheduler) inheritLocked(f *filePass, closure map[string]struct{}) bool {
	if len(closure) == 0 {
		return false
	}
	grew := false
	visited := make(map[string]struct{}, len(closure))
	queue := make([]string, 0, len(closure))
	for dep := range closure {
		queue = append(queue, dep)
	}
	for len(queue) > 0 {
		dep := queue[0]
		queue = queue[1:]
		if _, seen := visited[dep]; seen {
			continue
		}
		visited[dep] = struct{}{}
		if s.addDependencyLocked(f, dep) {
			grew = true
		}
		if !s.isCompletedLocked(dep) {
			continue
		}
		for transitive := range s.resolved[dep] {
			if _, seen := visited[transitive]; !seen {
				queue = append(queue, transitive)
			}
		}
	}
	return grew
}

// mergeDeclaredLocked merges f's dependency set into the resolved closure of
// every name f declares and returns the names whose closure grew.
func (s *passScheduler) mergeDeclaredLocked(f *filePass) []string {
	var grown []string
	for name := range f.declared {
		resolved, ok := s.resolved[name]
		if !ok {
			continue
		}
		before := len(resolved)
		mergeSet(resolved, f.deps)
		if len(resolved) != before {
			grown = append(grown, name)
		}
	}
	return grown
}

// propagateLocked re-waits files that depend on names whose transitive
// dependency closure grew after they were already released. Dependencies
// discovered late must not let a released file run before its new dependency.
func (s *passScheduler) propagateLocked(names []string) {
	queue := append([]string(nil), names...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, f := range s.files {
			if f.pass2Done {
				continue
			}
			if _, ok := f.deps[name]; !ok {
				continue
			}
			if s.inheritLocked(f, s.resolved[name]) {
				queue = append(queue, s.mergeDeclaredLocked(f)...)
				if f.pending == 0 {
					s.enqueueLocked(f)
				}
			}
		}
	}
}

// register records the Pass 1 completion of file: declared names become visible
// to waiters, and the file's own Pass 2 is queued once all its dependencies are
// complete. The returned channel closes when this generation's Pass 2 finishes
// or is superseded.
func (s *passScheduler) register(file string, declared, deps []string, content []byte, hasContent bool) <-chan struct{} {
	return s.registerGenerationWithNeedsPass2(file, declared, deps, content, hasContent, 0, true)
}

// registerWithNeedsPass2 is register for initial Pass 1 outcomes that may
// carry a conservative needsPass2 flag. It has the same registration semantics
// as register otherwise.
func (s *passScheduler) registerWithNeedsPass2(file string, declared, deps []string, content []byte, hasContent bool, needsPass2 bool) <-chan struct{} {
	return s.registerGenerationWithNeedsPass2(file, declared, deps, content, hasContent, 0, needsPass2)
}

// registerGeneration is register with an explicit Pass 1 rerun count for the
// new generation, so the rerun cap is scoped to the change chain that caused
// it instead of the file's lifetime generation counter.
func (s *passScheduler) registerGeneration(file string, declared, deps []string, content []byte, hasContent bool, rerunCount int) <-chan struct{} {
	return s.registerGenerationWithNeedsPass2(file, declared, deps, content, hasContent, rerunCount, true)
}

func (s *passScheduler) registerGenerationWithNeedsPass2(file string, declared, deps []string, content []byte, hasContent bool, rerunCount int, needsPass2 bool) <-chan struct{} {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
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
		// its queued task is withdrawn so it can never run.
		old.pass2Done = true
		close(old.done)
		s.withdrawQueuedLocked(old)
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
		needsPass2: needsPass2,
		rerunCount: rerunCount,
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

	for name := range f.declared {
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
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	closure := setOf(declared)
	if s.holdPass2 {
		// Held Pass 2 cannot run, so stub usages are never resolved and the
		// declared closure is not needed for waiters.
		for name := range closure {
			s.completeLocked(name, nil)
		}
		s.updateIdleLocked()
		return
	}
	for name := range closure {
		s.completeLocked(name, closure)
	}
	s.updateIdleLocked()
}

// completeLocked marks name as Pass 1 complete and releases its waiters,
// merging the declaring file's transitive dependencies into them. If name was
// already complete, a larger late closure is propagated to the files that
// already depend on name so they are re-waited for the new dependencies.
func (s *passScheduler) completeLocked(name string, closure map[string]struct{}) {
	if _, ok := s.completed[name]; ok {
		if len(closure) == 0 {
			return
		}
		resolved, ok := s.resolved[name]
		if !ok {
			resolved = make(map[string]struct{})
			s.resolved[name] = resolved
		}
		before := len(resolved)
		mergeSet(resolved, closure)
		if len(resolved) != before {
			s.propagateLocked([]string{name})
		}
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
		if s.inheritLocked(f, s.resolved[name]) {
			s.propagateLocked(s.mergeDeclaredLocked(f))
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
		needsPass2: f.needsPass2,
		rerunCount: f.rerunCount,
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
	// A dequeued current-generation attempt is now in flight. Superseded,
	// completed and closed-drain tasks keep no live slot to release.
	if f := s.files[task.file]; f != nil && f.generation == task.generation && !f.pass2Done {
		f.pass2InFlight = true
	}
	return task, true
}

// nextTaskBatch blocks until a Pass 2 task is ready or the scheduler is closed
// and returns a bounded leading run of queued tasks. A non-bulk first task (or
// maxBulk <= 1) is returned alone so incremental work keeps immediate direct
// handling; otherwise up to maxBulk consecutive bulk tasks are dequeued in
// queue order, stopping before the first non-bulk task. Every dequeued matching
// live current-generation task is marked in flight like nextTask.
func (s *passScheduler) nextTaskBatch(maxBulk int) ([]*pass2Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.ready) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.ready) == 0 {
		return nil, false
	}

	limit := 1
	if maxBulk > 1 && s.ready[0].bulk {
		limit = maxBulk
	}
	count := 0
	for count < len(s.ready) && count < limit && s.ready[count].bulk {
		count++
	}
	if count == 0 {
		// The first ready task is non-bulk: dequeue exactly one task.
		count = 1
	}

	batch := make([]*pass2Task, count)
	copy(batch, s.ready[:count])
	s.ready = s.ready[count:]
	for _, task := range batch {
		if f := s.files[task.file]; f != nil && f.generation == task.generation && !f.pass2Done {
			f.pass2InFlight = true
		}
	}
	return batch, true
}

// claimPass2 reports whether task's generation is still the current
// registration of its file. Workers call it before executing a dequeued task
// and again before writing usages, so a superseded generation can never write
// stale rows even after it left the ready queue.
//
// After close the scheduler keeps its state transition, marking every file
// pass2Done to release waiters, but queued tasks still drain and must write:
// so a closed scheduler allows a task whose generation still matches the
// file's current registration, while superseded generations remain rejected.
func (s *passScheduler) claimPass2(task *pass2Task) bool {
	if task == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimPass2Locked(task)
}

func (s *passScheduler) claimPass2Locked(task *pass2Task) bool {
	if task == nil {
		return false
	}
	f := s.files[task.file]
	if f == nil || f.generation != task.generation {
		return false
	}
	if s.closed {
		// Closed schedulers release waiters by marking files pass2Done, but
		// still drain matching queued work. A stale attempt must never write,
		// even after close.
		return !f.pass2Stale
	}
	return !f.pass2Done && !f.pass2Stale && f.pending == 0
}

// commitPass2 revalidates task ownership and executes commit under the commit
// barrier. The barrier excludes superseding registrations, late-dependency
// propagation and close between validation and the storage write, while mu is
// released for the I/O so unrelated scheduler operations keep making progress.
func (s *passScheduler) commitPass2(task *pass2Task, commit func() error) (bool, error) {
	if task == nil || commit == nil {
		return false, nil
	}
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	valid := s.claimPass2Locked(task)
	s.mu.Unlock()
	if !valid {
		return false, nil
	}
	if err := commit(); err != nil {
		return true, err
	}
	s.mu.Lock()
	if f := s.files[task.file]; f != nil && f.generation == task.generation {
		f.closedResolved = true
	}
	s.mu.Unlock()
	return true, nil
}

// commitPass2Batch revalidates every task and executes commit for all valid
// tasks under the commit barrier. The barrier excludes superseding
// registrations, late-dependency propagation and Stop close between validation
// and the storage transaction, so older generations can never overwrite rows
// written by newer ones, while mu is released for the I/O so other workers can
// dequeue/claim/complete unrelated tasks meanwhile.
// attempted mirrors tasks: a true entry was valid and included in the batch
// commit, false entries were invalid and must not be written. A failed commit
// leaves closedResolved untouched so fallback retries can revalidate ownership.
func (s *passScheduler) commitPass2Batch(tasks []*pass2Task, commit func(validIndices []int) error) (attempted []bool, err error) {
	attempted = make([]bool, len(tasks))
	if len(tasks) == 0 {
		return attempted, nil
	}

	s.commitMu.Lock()
	defer s.commitMu.Unlock()

	s.mu.Lock()
	validIndices := make([]int, 0, len(tasks))
	for idx, task := range tasks {
		if !s.claimPass2Locked(task) {
			continue
		}
		validIndices = append(validIndices, idx)
		attempted[idx] = true
	}
	s.mu.Unlock()
	if len(validIndices) == 0 {
		return attempted, nil
	}
	if commit != nil {
		if err := commit(validIndices); err != nil {
			return attempted, err
		}
	}
	s.mu.Lock()
	for _, idx := range validIndices {
		task := tasks[idx]
		if f := s.files[task.file]; f != nil && f.generation == task.generation {
			f.closedResolved = true
		}
	}
	s.mu.Unlock()
	return attempted, nil
}

// markPass2Resolved records that task's usages were resolved successfully so
// Stop keeps their persisted file state. It is safe to call for non-closed
// schedulers and for generations superseded meanwhile.
func (s *passScheduler) markPass2Resolved(task *pass2Task) {
	if task == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[task.file]
	if f == nil || f.generation != task.generation {
		return
	}
	// A stale/revoked attempt may have returned without committing its usage
	// write (for example after close). Only a live matching claim counts as a
	// resolved generation; otherwise Stop must invalidate the persisted state.
	if s.closed && !s.claimPass2Locked(task) {
		return
	}
	if !s.closed && (f.pass2Stale || f.pending != 0) {
		return
	}
	f.closedResolved = true
}

// completeSkippedPass2 finishes a claimed bulk task whose Pass 2 was safely
// skipped without writing. Resolution and completion happen under one
// scheduler lock so a Stop close interleaving preparation, marking and cleanup
// cannot leave the skipped generation unresolved, while a stale attempt keeps
// the existing unresolved/retry semantics. The task completes exactly once.
func (s *passScheduler) completeSkippedPass2(task *pass2Task) {
	if task == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f := s.files[task.file]
	if f == nil || f.generation != task.generation {
		return
	}
	if s.closed {
		// Close already released waiters and marked f.pass2Done. A matching
		// non-stale skipped task is resolved; a stale attempt stays unresolved.
		if !f.pass2Stale {
			f.closedResolved = true
		}
		return
	}
	if f.pass2Done {
		return
	}
	if f.pass2Stale || f.pending != 0 {
		f.pass2InFlight = false
		f.pass2Stale = false
		f.pass2Queued = false
		if f.pending == 0 {
			s.enqueueLocked(f)
		}
		return
	}
	f.pass2InFlight = false
	f.pass2Queued = false
	f.pass2Done = true
	f.closedResolved = true
	close(f.done)
	s.pending--
	s.updateIdleLocked()
}

// completePass2 marks a task generation finished, or aborts an attempt that
// was invalidated by a late dependency while it was in flight. An aborted
// attempt does not finish the generation: it releases the outstanding slot,
// keeps the waiter open, and queues exactly one retry once every dependency is
// complete. Stale generations are no-ops because a superseding registration
// already released their waiter.
func (s *passScheduler) completePass2(file string, generation int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	f := s.files[file]
	if f == nil || f.generation != generation || f.pass2Done {
		return
	}
	f.pass2InFlight = false
	if f.pass2Stale || f.pending != 0 {
		f.pass2Stale = false
		f.pass2Queued = false
		if !s.closed && f.pending == 0 {
			s.enqueueLocked(f)
		}
		return
	}
	f.pass2Queued = false
	f.pass2Done = true
	close(f.done)
	s.pending--
	s.updateIdleLocked()
}

// holdPass2UntilSealed holds enqueueing new Pass 2 tasks until sealPass1
// releases them. Files that become ready while held stay pending; sealing
// enqueues every file whose dependencies are resolved.
func (s *passScheduler) holdPass2UntilSealed() {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdPass2 = true
}

// sealPass1 declares that no further Pass 1 work will arrive: dependencies that
// are still incomplete (vendor or missing classes) can never complete, so they
// are treated as satisfied to avoid waiting forever.
func (s *passScheduler) sealPass1() {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.pass1Sealed {
		return
	}
	if s.closed {
		s.pass1Sealed = true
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
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return
	}
	s.closed = true
	s.pass1Sealed = true
	for _, f := range s.files {
		f.closedResolved = f.pass2Done
		if !f.pass2Done {
			f.pass2Done = true
			close(f.done)
		}
		// Waiters are released immediately; matching queued tasks may still
		// drain and write, while stale tasks are rejected by claimPass2.
		f.pass2InFlight = false
		f.pass2Queued = false
	}
	s.waitingOn = make(map[string]map[string]struct{})
	s.pending = 0
	s.updateIdleLocked()
	s.cond.Broadcast()
}

// closedUnresolvedFiles returns sorted paths whose generation never completed
// or drained successfully before/after close. Stop clears their persisted file
// state so the next start recomputes them instead of trusting unresolved rows.
func (s *passScheduler) closedUnresolvedFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0)
	for path, f := range s.files {
		if !f.closedResolved {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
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
