package indexer

import (
	"sync"
	"testing"
	"time"
)

func TestFR12ClosedSchedulerRejectsStaleTaskButDrainsCurrent(t *testing.T) {
	s := newPassScheduler()
	s.register("stale.php", nil, nil, nil, false)
	staleTask, ok := s.nextTask()
	if !ok {
		t.Fatal("expected stale task")
	}
	s.register("current.php", nil, nil, nil, false)
	currentTask, ok := s.nextTask()
	if !ok {
		t.Fatal("expected current task")
	}

	s.mu.Lock()
	s.files["stale.php"].pass2Stale = true
	s.mu.Unlock()
	s.close()

	if s.claimPass2(staleTask) {
		t.Fatal("closed scheduler allowed a stale generation to claim")
	}
	if !s.claimPass2(currentTask) {
		t.Fatal("closed scheduler rejected a matching current drain task")
	}
}

func TestFR13CommitSerializesSupersedingGeneration(t *testing.T) {
	s := newPassScheduler()
	s.register("file.php", nil, nil, nil, false)
	task, ok := s.nextTask()
	if !ok {
		t.Fatal("expected task")
	}

	commitStarted := make(chan struct{})
	releaseCommit := make(chan struct{})
	commitDone := make(chan bool, 1)
	go func() {
		committed, err := s.commitPass2(task, func() error {
			close(commitStarted)
			<-releaseCommit
			return nil
		})
		if err != nil {
			t.Errorf("commit error: %v", err)
		}
		commitDone <- committed
	}()
	<-commitStarted

	superseded := make(chan struct{})
	go func() {
		s.registerGeneration("file.php", nil, nil, nil, false, 1)
		close(superseded)
	}()
	select {
	case <-superseded:
		close(releaseCommit)
		t.Fatal("new generation registered before older commit finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseCommit)
	if !<-commitDone {
		t.Fatal("current commit was unexpectedly rejected")
	}
	select {
	case <-superseded:
	case <-time.After(3 * time.Second):
		t.Fatal("superseding registration did not complete after commit")
	}
}

func TestFR14CloseBookkeepingIdempotentAndTracksUnresolved(t *testing.T) {
	s := newPassScheduler()
	s.holdPass2UntilSealed()
	s.register("resolved.php", nil, nil, nil, false)
	s.register("unresolved.php", nil, nil, nil, false)
	s.mu.Lock()
	s.files["resolved.php"].pass2Done = true
	s.mu.Unlock()

	s.close()
	s.close() // idempotent

	s.mu.Lock()
	closed, pending, idleClosed := s.closed, s.pending, s.idleClosed
	waiting := len(s.waitingOn)
	for path, f := range s.files {
		if !f.pass2Done || f.pass2Queued || f.pass2InFlight {
			s.mu.Unlock()
			t.Fatalf("file %s has live flags after close: %+v", path, f)
		}
	}
	s.mu.Unlock()
	if !closed || pending != 0 || !idleClosed {
		t.Fatalf("close invariants not reconciled: closed=%v pending=%d idleClosed=%v", closed, pending, idleClosed)
	}
	if waiting != 0 {
		t.Fatalf("waitingOn not cleared: %d entries", waiting)
	}
	if got := s.closedUnresolvedFiles(); len(got) != 1 || got[0] != "unresolved.php" {
		t.Fatalf("unresolved files = %v, want [unresolved.php]", got)
	}
}

func TestClosedDrainMarksResolvedOnlyAfterCommit(t *testing.T) {
	s := newPassScheduler()
	s.register("file.php", nil, nil, nil, false)
	task, _ := s.nextTask()
	s.close()
	var once sync.Once
	committed, err := s.commitPass2(task, func() error { once.Do(func() {}); return nil })
	if err != nil || !committed {
		t.Fatalf("commitPass2 = (%v, %v), want (true, nil)", committed, err)
	}
	if got := s.closedUnresolvedFiles(); len(got) != 0 {
		t.Fatalf("resolved drain left unresolved files: %v", got)
	}
}
