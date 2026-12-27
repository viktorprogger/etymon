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
