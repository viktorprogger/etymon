package indexer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// FR-9: a stale task rejected after close must not count as resolved, and Stop
// must invalidate the persisted file state so the next start reindexes it.
func TestFR9StopInvalidatesStaleUnresolvedRerunState(t *testing.T) {
	content := "<?php\nnamespace App;\nfunction run() { $x->m(); }\n"
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "fr9.db")
	file := filepath.Join(root, "Caller.php")
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexer(IndexerConfig{RootPath: root, WorkspaceRoots: []string{root}, DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := idx.indexFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatal(err)
	}
	_ = outcome

	s := newPassScheduler()
	idx.scheduler = s
	s.register(file, []string{"App\\run"}, nil, []byte(content), true)
	task, ok := s.nextTask()
	if !ok {
		t.Fatal("expected task")
	}
	s.mu.Lock()
	s.files[file].pass2Stale = true
	s.mu.Unlock()
	s.close()
	idx.runPass2Task(task)
	if got := s.closedUnresolvedFiles(); len(got) != 1 || got[0] != file {
		t.Fatalf("stale closed task marked resolved: %v", got)
	}
	idx.Stop()

	reopened, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	defer reopened.Close()
	upToDate, err := reopened.IsFileUpToDate(file, info.ModTime().UnixNano(), info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if upToDate {
		t.Fatal("Stop left stale unresolved file marked up-to-date")
	}
}

// FR-10: stopping while initial Pass 2 is still held before sealPass1 must
// invalidate persisted file state instead of treating unresolved usages as
// up-to-date.
func TestFR10StopBeforeHeldInitialSealInvalidatesFileState(t *testing.T) {
	content := "<?php\nnamespace App;\nfunction run() { $x->m(); }\n"
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "fr10.db")
	file := filepath.Join(root, "Held.php")
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexer(IndexerConfig{RootPath: root, WorkspaceRoots: []string{root}, DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idx.indexFile(file); err != nil {
		t.Fatal(err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatal(err)
	}
	s := newPassScheduler()
	idx.scheduler = s
	s.holdPass2UntilSealed()
	s.register(file, []string{"App\\run"}, nil, nil, false)
	// Stop closes the scheduler before the initial finisher can seal/enqueue.
	idx.Stop()

	reopened, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	defer reopened.Close()
	upToDate, err := reopened.IsFileUpToDate(file, info.ModTime().UnixNano(), info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if upToDate {
		t.Fatal("Stop before sealPass1 left held file marked up-to-date")
	}
}

// FR-9: a task that was already claimed, then marked stale and closed, must not
// become resolved merely because resolution returns nil after a rejected write.
func TestFR9ClaimedStaleClosedTaskStaysUnresolvedAfterMark(t *testing.T) {
	s := newPassScheduler()
	s.register("F.php", nil, nil, nil, false)
	task, ok := s.nextTask()
	if !ok {
		t.Fatal("expected task")
	}
	s.mu.Lock()
	s.files["F.php"].pass2Stale = true
	s.mu.Unlock()
	s.close()
	s.markPass2Resolved(task)
	if got := s.closedUnresolvedFiles(); len(got) != 1 || got[0] != "F.php" {
		t.Fatalf("stale closed claimed task marked resolved: %v", got)
	}
}

// FR-9: a Pass 1 rerun racing scheduler close must leave the file eligible for
// next-start reindex instead of persisting new Pass 1 state with unresolved
// usages.
func TestFR9ClosedSchedulerPass1RerunLeavesFileEligibleForReindex(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "fr9_rerun.db")
	file := filepath.Join(root, "Rerun.php")
	if err := os.WriteFile(file, []byte("<?php\nnamespace App;\nclass Before {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexer(IndexerConfig{RootPath: root, WorkspaceRoots: []string{root}, DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idx.indexFile(file); err != nil {
		t.Fatal(err)
	}
	if err := idx.flushBatch(); err != nil {
		t.Fatal(err)
	}
	// Change the file so the queued task takes the Pass 1 rerun branch.
	if err := os.WriteFile(file, []byte("<?php\nnamespace App;\nclass After { public function run() {} }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newPassScheduler()
	idx.scheduler = s
	s.register(file, []string{"App\\Before"}, nil, nil, false)
	task, ok := s.nextTask()
	if !ok {
		t.Fatal("expected rerun task")
	}
	s.close()
	idx.runPass2Task(task)
	if got := s.closedUnresolvedFiles(); len(got) != 1 || got[0] != file {
		t.Fatalf("closed rerun did not leave file unresolved: %v", got)
	}
	idx.Stop()
	reopened, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("reopen storage: %v", err)
	}
	defer reopened.Close()
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	upToDate, err := reopened.IsFileUpToDate(file, info.ModTime().UnixNano(), info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if upToDate {
		t.Fatal("closed Pass 1 rerun left file marked up-to-date")
	}
}
