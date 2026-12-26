package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// removalDrainTimeout bounds the negative assertion "the removal handler has not returned yet".
// A negative can only be observed by giving the event a chance to happen, so a bounded wait is
// unavoidable here; it is only reached while queued work is deliberately blocked.
const removalDrainTimeout = 200 * time.Millisecond

// newWorkspaceRemovalTestServer starts a server with one indexed workspace root.
func newWorkspaceRemovalTestServer(t *testing.T) (*TestServer, string) {
	t.Helper()

	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	ts.GetConfig().RootPath = root
	ts.GetConfig().WorkspaceRoots = []string{root}

	idx := ts.InitIndexer()
	require.NoError(t, idx.Start())
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	return ts, root
}

// requireWorkspaceRemovalWaitsForQueuedReindex queues a reindex task that blocks until the test
// releases it, then removes the workspace root and asserts the handler does not return (and
// therefore Manager.RemoveRoot does not stop the indexer) before the task finished.
func requireWorkspaceRemovalWaitsForQueuedReindex(t *testing.T, ts *TestServer, root string) {
	t.Helper()

	started := make(chan struct{})
	release := make(chan struct{})
	ts.reindexQueue.Submit(filepath.Join(root, "Queued.php"), func() {
		close(started)
		<-release
	})
	<-started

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
		close(release)
		t.Fatalf("workspace-folder removal returned (err = %v) while queued reindex work was still running", err)
	case <-time.After(removalDrainTimeout):
	}

	close(release)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("workspace-folder removal did not return after the queued reindex work finished")
	}

	require.NotContains(t, ts.GetIndexerManager().GetRoots(), root, "removed root must be unregistered after the drain")
}

func TestHandleDidChangeWorkspaceFolders_RemovalDrainsQueuedReindex(t *testing.T) {
	ts, root := newWorkspaceRemovalTestServer(t)
	t.Cleanup(func() { _ = ts.Shutdown() })

	requireWorkspaceRemovalWaitsForQueuedReindex(t, ts, root)
}

// TestHandleDidChangeWorkspaceFolders_RemovalDrainsQueuedReindexWhileStopping covers the case
// that is not covered by the debounce flush: once the server is stopping, the pending-change
// sync no longer drains the queue, but RemoveRoot still stops the indexer, so a late removal
// notification must not let queued work run against a stopped indexer.
func TestHandleDidChangeWorkspaceFolders_RemovalDrainsQueuedReindexWhileStopping(t *testing.T) {
	ts, root := newWorkspaceRemovalTestServer(t)

	require.NoError(t, ts.Shutdown())

	requireWorkspaceRemovalWaitsForQueuedReindex(t, ts, root)
}
