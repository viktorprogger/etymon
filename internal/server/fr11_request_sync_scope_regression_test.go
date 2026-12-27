package server

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestFR11ScopedSyncDoesNotWaitUnrelatedQueueWork(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	fx.ts.reindexQueue.Submit("/unrelated/slow.php", func() {
		close(started)
		<-release
	})
	<-started

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.defPath)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges waited for unrelated queued work")
	}
	require.True(t, fx.ts.reindexQueue.AnyInflight([]string{"/unrelated/slow.php"}))
}

func TestFR11ScopedSyncDoesNotWaitUnrelatedActiveInvalidation(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)
	unrelated := filepath.Join(filepath.Dir(fx.defPath), "Unrelated.php")
	writeFile(t, unrelated, "<?php\nnamespace App;\nclass Unrelated {\n    public function go(): void {}\n}\n")

	origReconcile := fx.ts.invalidator.reconcile
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer func() {
		unblock()
		fx.ts.reindexQueue.Wait()
		fx.ts.invalidator.reconcile = origReconcile
	}()
	fx.ts.invalidator.reconcile = func(filePath string) {
		if filepath.Clean(filePath) == filepath.Clean(unrelated) {
			close(started)
			<-release
			return
		}
		origReconcile(filePath)
	}
	fx.ts.invalidator.Schedule(unrelated, false)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("unrelated invalidation did not start")
	}

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.defPath)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges waited for unrelated active invalidation")
	}
	require.True(t, fx.ts.reindexQueue.AnyInflight([]string{unrelated}))
}

func TestFR11ScopedSyncWaitsInFlightDependencyInvalidation(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)
	// Remove the dependency declaration so the post-reconcile window has no
	// current index/pending declaration to match; only the pre-change snapshot
	// can keep the barrier correct.
	writeFile(t, fx.defPath, "<?php\nnamespace App;\nclass Other {}\n")

	origReconcile := fx.ts.invalidator.reconcile
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer func() {
		unblock()
		fx.ts.reindexQueue.Wait()
		fx.ts.invalidator.reconcile = origReconcile
	}()
	fx.ts.invalidator.reconcile = func(filePath string) {
		if filepath.Clean(filePath) == filepath.Clean(fx.defPath) {
			origReconcile(filePath)
			close(started)
			<-release
			return
		}
		origReconcile(filePath)
	}
	fx.ts.invalidator.Schedule(fx.defPath, false)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("dependency invalidation did not start")
	}

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.usePath)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("syncPendingChanges returned while dependency invalidation was in flight")
	case <-time.After(150 * time.Millisecond):
	}
	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges did not return after dependency invalidation finished")
	}
}

func TestFR11ScopedSyncRecomputesTargetsAfterRequestedEdit(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithoutTargetContent)
	freezeChangeThrottle(fx.ts)

	useURI := util.PathToURI(fx.usePath)
	require.NoError(t, fx.ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        useURI,
			LanguageID: "php",
			Version:    1,
			Text:       ws11UseWithTargetContent,
		},
	}))

	origReconcile := fx.ts.invalidator.reconcile
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer func() {
		unblock()
		fx.ts.reindexQueue.Wait()
		fx.ts.invalidator.reconcile = origReconcile
	}()
	fx.ts.invalidator.reconcile = func(filePath string) {
		if filepath.Clean(filePath) == filepath.Clean(fx.defPath) {
			close(started)
			<-release
			return
		}
		origReconcile(filePath)
	}
	fx.ts.invalidator.Schedule(fx.defPath, false)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("dependency invalidation did not start")
	}

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.usePath)
		close(done)
	}()
	select {
	case <-done:
		unblock()
		t.Fatal("syncPendingChanges did not recompute dependency targets after requested edit")
	case <-time.After(150 * time.Millisecond):
	}
	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges did not return after dependency invalidation finished")
	}
}
