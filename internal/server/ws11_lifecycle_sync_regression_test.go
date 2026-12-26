package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

const (
	ws11DefContent              = "<?php\nnamespace App;\nclass Target {}\n"
	ws11UseWithoutTargetContent = `<?php
namespace App;
class User {
    public function go(): void {
        $x = 1;
    }
}
`
	ws11UseWithTargetContent = `<?php
namespace App;
class User {
    public function go(): void {
        $x = new Target();
    }
}
`
)

// ws11UsageRange returns the 0-based LSP range of the `Target` identifier in the first
// `new Target()` usage found in src.
func ws11UsageRange(t *testing.T, src string) protocol.Range {
	t.Helper()
	for i, line := range strings.Split(src, "\n") {
		idx := strings.Index(line, "new Target()")
		if idx < 0 {
			continue
		}
		col := idx + len("new ")
		return protocol.Range{
			Start: protocol.Position{Line: uint32(i), Character: uint32(col)},                 //nolint:gosec // fixture line/column values fit uint32
			End:   protocol.Position{Line: uint32(i), Character: uint32(col + len("Target"))}, //nolint:gosec // fixture line/column values fit uint32
		}
	}
	t.Fatalf("fixture %q contains no `new Target()` usage:\n%s", src, src)
	return protocol.Range{}
}

func ws11HasDependent(idx *indexer.Indexer, owner, filePath string) bool {
	deps, err := idx.FilesDependingOnAny([]string{owner})
	if err != nil {
		return false
	}
	for _, dep := range deps {
		if filepath.Clean(dep) == filepath.Clean(filePath) {
			return true
		}
	}
	return false
}

type ws11DependencyFixture struct {
	defPath string
	usePath string
	ts      *TestServer
	idx     *indexer.Indexer
}

// ws11StartDependencyFixture writes Def.php (App\Target) and Use.php with useContent, then
// starts the server's indexer and waits for the initial scan so dependency edges are indexed.
func ws11StartDependencyFixture(t *testing.T, useContent string) *ws11DependencyFixture {
	t.Helper()

	root := t.TempDir()
	defPath := filepath.Join(root, "Def.php")
	usePath := filepath.Join(root, "Use.php")
	writeFile(t, defPath, ws11DefContent)
	writeFile(t, usePath, useContent)

	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)
	t.Cleanup(func() { _ = ts.Shutdown() })

	return &ws11DependencyFixture{
		defPath: defPath,
		usePath: usePath,
		ts:      ts,
		idx:     idx,
	}
}

// INV-2: syncPendingChanges for a request path must wait for affected in-flight
// reverse-dependent work, not only for the exact path in the queue.
func TestWS11Inv2SyncPendingChangesWaitsForInFlightReverseDependency(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)
	require.True(t, ws11HasDependent(fx.idx, `App\Target`, fx.usePath),
		"setup: expected %s to depend on App\\Target", fx.usePath)

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()

	fx.ts.reindexQueue.Submit(fx.usePath, func() {
		close(started)
		<-release
	})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight reverse-dependent queue task did not start")
	}

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.defPath)
		close(done)
	}()

	select {
	case <-done:
		unblock()
		t.Fatalf("syncPendingChanges(%s) returned while reverse-dependent file %s was in flight", fx.defPath, fx.usePath)
	case <-time.After(150 * time.Millisecond):
	}

	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges did not return after the reverse-dependent work finished")
	}
	fx.ts.reindexQueue.Wait()
}

// INV-2: a request must wait for pending change invalidation of a file whose
// dependency on the requested symbol only exists after that pending change. The
// pre-change reverse dependency graph is stale and does not contain the consumer
// yet, so a request that trusts only current reverse edges answers before the
// consumer is reindexed.
func TestWS11Inv2RequestWaitsForPendingReverseDependency(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithoutTargetContent)
	require.False(t, ws11HasDependent(fx.idx, `App\Target`, fx.usePath),
		"setup: %s must not depend on App\\Target before the pending edit", fx.usePath)

	freezeChangeThrottle(fx.ts)

	origReconcile := fx.ts.invalidator.reconcile
	reconcileStarted := make(chan struct{})
	releaseReconcile := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseReconcile) }) }

	fx.ts.invalidator.reconcile = func(filePath string) {
		if filepath.Clean(filePath) == filepath.Clean(fx.usePath) {
			startOnce.Do(func() { close(reconcileStarted) })
			<-releaseReconcile
		}
		origReconcile(filePath)
	}
	defer func() {
		unblock()
		fx.ts.reindexQueue.Wait()
		fx.ts.invalidator.reconcile = origReconcile
	}()

	useURI := util.PathToURI(fx.usePath)
	require.NoError(t, fx.ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        useURI,
			LanguageID: "php",
			Version:    1,
			Text:       ws11UseWithTargetContent,
		},
	}))

	type refResult struct {
		locs []protocol.Location
		err  error
	}
	resultCh := make(chan refResult, 1)
	go func() {
		locs, err := fx.ts.HandleReferences(nil, &protocol.ReferenceParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.defPath)},
				Position:     protocol.Position{Line: 2, Character: 6}, // `Target` in `class Target {}`
			},
			Context: protocol.ReferenceContext{IncludeDeclaration: false},
		})
		resultCh <- refResult{locs: locs, err: err}
	}()

	select {
	case <-reconcileStarted:
	case <-time.After(3 * time.Second):
		unblock()
		t.Fatal("request did not flush the pending change and schedule its invalidation")
	}

	select {
	case res := <-resultCh:
		unblock()
		t.Fatalf("HandleReferences returned before the pending consumer invalidation finished: locs=%+v err=%v", res.locs, res.err)
	case <-time.After(150 * time.Millisecond):
	}

	unblock()
	var res refResult
	select {
	case res = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("HandleReferences did not return after the pending consumer invalidation finished")
	}
	require.NoError(t, res.err)

	wantRange := ws11UsageRange(t, ws11UseWithTargetContent)
	var useLocs []protocol.Location
	for _, loc := range res.locs {
		if loc.URI == useURI {
			useLocs = append(useLocs, loc)
		}
	}
	require.Len(t, useLocs, 1, "expected one App\\Target reference in the edited consumer, got %+v", res.locs)
	require.Equal(t, wantRange, useLocs[0].Range,
		"references must reflect the reindexed pending consumer usage")
}

// INV-2: waitForDependents must not rely only on the current reverse dependency
// graph. A task for a pre-change dependent that is still in flight after its
// dependency edge was removed must still be waited for.
func TestWS11Inv2WaitForDependentsWaitsForStalePreChangeEdgeWork(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)
	require.True(t, ws11HasDependent(fx.idx, `App\Target`, fx.usePath),
		"setup: expected %s to depend on App\\Target", fx.usePath)

	// Remove the dependency from the index while leaving a pre-change dependent
	// invalidation task in flight (paused after its reconciliation pass).
	writeFile(t, fx.usePath, ws11UseWithoutTargetContent)

	origReconcile := fx.ts.invalidator.reconcile
	indexUpdated := make(chan struct{})
	releaseTask := make(chan struct{})
	var updatedOnce sync.Once
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseTask) }) }

	fx.ts.invalidator.reconcile = func(filePath string) {
		origReconcile(filePath)
		if filepath.Clean(filePath) == filepath.Clean(fx.usePath) {
			updatedOnce.Do(func() { close(indexUpdated) })
			<-releaseTask
		}
	}
	defer func() {
		unblock()
		fx.ts.reindexQueue.Wait()
		fx.ts.invalidator.reconcile = origReconcile
	}()

	fx.ts.invalidator.Schedule(fx.usePath, false)

	select {
	case <-indexUpdated:
	case <-time.After(3 * time.Second):
		unblock()
		t.Fatal("pre-change dependent invalidation did not update the index")
	}

	require.False(t, ws11HasDependent(fx.idx, `App\Target`, fx.usePath),
		"setup: reverse dependency edge should already be gone from the index while the task is still in flight")

	done := make(chan struct{})
	go func() {
		fx.ts.waitForDependents(fx.idx, []string{`App\Target`})
		close(done)
	}()

	select {
	case <-done:
		unblock()
		t.Fatal("waitForDependents returned while a stale pre-change reverse-dependent task was still in flight")
	case <-time.After(150 * time.Millisecond):
	}

	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("waitForDependents did not return after the in-flight dependent task finished")
	}
}

// INV-2: nested workspace roots have distinct indexers. A request for a file in
// the nested root must deterministically resolve the nested indexer and wait for
// its reverse-dependent work instead of resolving the parent indexer by map
// iteration order.
func TestWS11Inv2NestedRootRequestWaitsForDependentWork(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	base := t.TempDir()
	parentRoot := filepath.Join(base, "workspace")
	childRoot := filepath.Join(parentRoot, "nested")
	require.NoError(t, os.MkdirAll(childRoot, 0o755))

	declPath := filepath.Join(childRoot, "Decl.php")
	consumerPath := filepath.Join(childRoot, "Consumer.php")
	writeFile(t, declPath, ws11DefContent)
	writeFile(t, consumerPath, ws11UseWithTargetContent)

	mgr, err := indexer.NewManager(indexer.ManagerConfig{
		Mode:           indexer.ModePerFolder,
		WorkspaceRoots: []string{parentRoot, childRoot},
		RootPath:       parentRoot,
	})
	require.NoError(t, err)
	t.Cleanup(func() { mgr.Stop() })

	parentIdx := mgr.GetIndexerForRoot(parentRoot)
	childIdx := mgr.GetIndexerForRoot(childRoot)
	require.NotNil(t, parentIdx)
	require.NotNil(t, childIdx)
	require.False(t, parentIdx == childIdx, "setup: expected distinct nested root indexers")

	require.NoError(t, childIdx.ReindexFile(declPath))
	require.NoError(t, childIdx.ReindexFile(consumerPath))
	require.True(t, ws11HasDependent(childIdx, `App\Target`, consumerPath),
		"setup: nested-root consumer should depend on App\\Target")
	refs, err := childIdx.FindAllReferences(`App\Target`)
	require.NoError(t, err)
	require.NotEmpty(t, refs, "setup: nested-root consumer usage should resolve to App\\Target")
	sym, err := childIdx.GetSymbolAtExactPosition(declPath, 2, 6)
	require.NoError(t, err)
	require.NotNil(t, sym)
	_, err = parentIdx.GetSymbolAtExactPosition(declPath, 2, 6)
	require.Error(t, err, "setup: parent-root indexer should not contain the nested declaration")

	ts := newTestServerForRoot(t, parentRoot)
	ts.GetConfig().RootPath = parentRoot
	ts.GetConfig().WorkspaceRoots = []string{parentRoot, childRoot}
	ts.SetIndexerManager(mgr)
	t.Cleanup(func() { _ = ts.Shutdown() })

	// Each GetIndexerForFile call iterates a map; one iteration can resolve the
	// parent indexer for the nested file and answer before the dependent work.
	const attempts = 16
	for attempt := 0; attempt < attempts; attempt++ {
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }

		ts.reindexQueue.Submit(consumerPath, func() {
			<-release
		})

		type refResult struct {
			locs []protocol.Location
			err  error
		}
		resultCh := make(chan refResult, 1)
		go func() {
			locs, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(declPath)},
					Position:     protocol.Position{Line: 2, Character: 6}, // `Target` in `class Target {}`
				},
				Context: protocol.ReferenceContext{IncludeDeclaration: false},
			})
			resultCh <- refResult{locs: locs, err: err}
		}()

		select {
		case res := <-resultCh:
			unblock()
			ts.reindexQueue.Wait()
			t.Fatalf("attempt %d: nested-root request returned before dependent invalidation work finished: locs=%+v err=%v",
				attempt, res.locs, res.err)
		case <-time.After(100 * time.Millisecond):
		}

		unblock()
		var res refResult
		select {
		case res = <-resultCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("attempt %d: nested-root request did not return after dependent work finished", attempt)
		}
		require.NoError(t, res.err, "attempt %d", attempt)
		require.NotEmpty(t, res.locs, "attempt %d: expected App\\Target references from nested root", attempt)
		ts.reindexQueue.Wait()
	}
}

// SRV-1: removing a workspace root must invalidate cached code lenses for files
// under that root while keeping cache entries for other roots and path-prefix
// siblings outside the removed root.
func TestWS11Srv1WorkspaceRootRemovalClearsCodeLensCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	rootA := t.TempDir()
	rootB := t.TempDir()

	ts := newTestServerForRoot(t, rootA)
	ts.GetConfig().RootPath = rootA
	ts.GetConfig().WorkspaceRoots = []string{rootA, rootB}

	mgr, err := indexer.NewManager(indexer.ManagerConfig{
		Mode:           indexer.ModePerFolder,
		WorkspaceRoots: []string{rootA, rootB},
		RootPath:       rootA,
	})
	require.NoError(t, err)
	t.Cleanup(func() { mgr.Stop() })
	ts.SetIndexerManager(mgr)

	pathAMain := filepath.Join(rootA, "Main.php")
	pathANested := filepath.Join(rootA, "src", "Nested.php")
	pathBMain := filepath.Join(rootB, "Main.php")
	pathBNested := filepath.Join(rootB, "src", "Nested.php")
	pathSiblingPrefix := rootA + "-sibling" + string(filepath.Separator) + "Main.php"

	for _, path := range []string{pathAMain, pathANested, pathBMain, pathBNested, pathSiblingPrefix} {
		ts.codeLensCache.set(path, []protocol.CodeLens{{}})
	}
	cacheHas := func(path string) bool {
		ts.codeLensCache.mu.Lock()
		defer ts.codeLensCache.mu.Unlock()
		_, ok := ts.codeLensCache.cache[path]
		return ok
	}
	for _, path := range []string{pathAMain, pathANested, pathBMain, pathBNested, pathSiblingPrefix} {
		require.True(t, cacheHas(path), "setup: expected cache entry for %s", path)
	}

	err = ts.HandleDidChangeWorkspaceFolders(newNoopGLSPContext(), &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Removed: []protocol.WorkspaceFolder{{URI: util.PathToURI(rootA), Name: "rootA"}},
		},
	})
	require.NoError(t, err)

	require.False(t, cacheHas(pathAMain), "removing root %s must clear its codeLensCache entry", rootA)
	require.False(t, cacheHas(pathANested), "removing root %s must clear nested file cache entries", rootA)
	require.True(t, cacheHas(pathBMain), "removing root %s must keep entries for other root %s", rootA, rootB)
	require.True(t, cacheHas(pathBNested), "removing root %s must keep nested entries for other root %s", rootA, rootB)
	require.True(t, cacheHas(pathSiblingPrefix), "removing root %s must not clear a sibling path outside the root", rootA)
}

// SRV-2: Shutdown must not deadlock by waiting for queued tasks that are blocked
// in WaitForReady (for example while an indexer has not finished/started its
// initial indexing lifecycle), and a task released by shutdown must not write
// after the indexer/storage is stopped.
func TestWS11Srv2ShutdownDoesNotDeadlockOnWaitForReadyTask(t *testing.T) {
	ts := NewTestServer(t)
	idx := ts.InitIndexer() // created but not started: WaitForReady blocks until Start/Stop
	t.Cleanup(func() { _ = ts.Shutdown() })
	t.Cleanup(func() { idx.Stop() })

	targetPath := filepath.Join(ts.tmpDir, "Blocked.php")
	writeFile(t, targetPath, "<?php\nnamespace App;\nclass Blocked {}\n")

	entered := make(chan struct{})
	writeErr := make(chan error, 1)
	var enteredOnce sync.Once
	ts.reindexQueue.Submit(targetPath, func() {
		enteredOnce.Do(func() { close(entered) })
		idx.WaitForReady()
		writeErr <- idx.ReindexFile(targetPath)
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued WaitForReady task did not start")
	}

	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- ts.Shutdown()
	}()

	select {
	case err := <-shutdownDone:
		require.NoError(t, err, "Shutdown must succeed")
	case <-time.After(1 * time.Second):
		// Old ordering waits for the queue before stopping the indexer, so
		// WaitForReady never wakes. Stop the indexer to unblock cleanup, then
		// report the hang.
		idx.Stop()
		select {
		case <-shutdownDone:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("Shutdown deadlocked waiting for a queued task blocked in WaitForReady")
	}

	select {
	case err := <-writeErr:
		require.Error(t, err, "queued task must not write after shutdown stopped the indexer/storage")
	case <-time.After(3 * time.Second):
		t.Fatal("queued WaitForReady task did not finish when shutdown returned")
	}
}

// SRV-2: removing a workspace root must not deadlock behind queued tasks
// blocked in WaitForReady; stopping the removed root must unblock them and no
// write may occur after its storage closes.
func TestWS11Srv2WorkspaceRootRemovalDoesNotDeadlockOnWaitForReadyTask(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	ts.GetConfig().RootPath = root
	ts.GetConfig().WorkspaceRoots = []string{root}

	idx := ts.InitIndexer() // created but not started: WaitForReady blocks until Start/Stop
	t.Cleanup(func() { _ = ts.Shutdown() })
	t.Cleanup(func() { idx.Stop() })

	targetPath := filepath.Join(root, "Blocked.php")
	writeFile(t, targetPath, "<?php\nnamespace App;\nclass Blocked {}\n")

	entered := make(chan struct{})
	writeErr := make(chan error, 1)
	var enteredOnce sync.Once
	ts.reindexQueue.Submit(targetPath, func() {
		enteredOnce.Do(func() { close(entered) })
		idx.WaitForReady()
		writeErr <- idx.ReindexFile(targetPath)
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued WaitForReady task did not start")
	}

	done := make(chan error, 1)
	go func() {
		done <- ts.HandleDidChangeWorkspaceFolders(newNoopGLSPContext(), &protocol.DidChangeWorkspaceFoldersParams{
			Event: protocol.WorkspaceFoldersChangeEvent{
				Removed: []protocol.WorkspaceFolder{{URI: util.PathToURI(root), Name: "root"}},
			},
		})
	}()

	select {
	case err := <-done:
		require.NoError(t, err, "workspace root removal must succeed")
	case <-time.After(1 * time.Second):
		// Old ordering waits for the queue before RemoveRoot; WaitForReady
		// cannot wake until the indexer is stopped.
		idx.Stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("workspace root removal deadlocked waiting for a queued task blocked in WaitForReady")
	}

	select {
	case err := <-writeErr:
		require.Error(t, err, "queued task must not write after root removal closed the indexer storage")
	case <-time.After(3 * time.Second):
		t.Fatal("queued WaitForReady task did not finish when root removal returned")
	}

	for _, existing := range ts.GetIndexerManager().GetRoots() {
		require.NotEqual(t, filepath.Clean(root), filepath.Clean(existing),
			"removed root must be unregistered")
	}
}
