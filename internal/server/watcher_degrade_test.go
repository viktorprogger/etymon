package server

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestHandleInitialize_WatcherCreationFailureDegrades pins the contract that a failure to create
// the OS file watcher (e.g. inotify watch exhaustion) degrades to running without file watching
// instead of aborting the whole LSP initialization.
func TestHandleInitialize_WatcherCreationFailureDegrades(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "Sentinel.php")
	writeFile(t, filePath, "<?php\nnamespace App;\nclass WatcherlessSentinel {}\n")

	orig := newFileWatcherForServer
	t.Cleanup(func() { newFileWatcherForServer = orig })
	newFileWatcherForServer = func(func(string)) (*fileWatcher, error) {
		return nil, errors.New("simulated inotify watch exhaustion")
	}

	ts := newTestServerForRoot(t, root)
	t.Cleanup(func() { _ = ts.Shutdown() })

	ctx := newNoopGLSPContext()
	rootURI := util.PathToURI(root)
	raw, err := ts.HandleInitialize(ctx, &protocol.InitializeParams{
		RootURI: &rootURI,
		WorkspaceFolders: []protocol.WorkspaceFolder{
			{URI: rootURI, Name: filepath.Base(root)},
		},
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(root, "test.db"),
		},
	})
	require.NoError(t, err, "watcher startup failure must not abort initialize")
	_, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must still return protocol.InitializeResult, got %T", raw)

	require.Nil(t, ts.fileWatcher, "no watcher must be installed when its creation failed")

	// The rest of the LSP remains functional: the initial scan still indexes the workspace.
	waitForInitialSymbol(t, ts, filePath, `App\WatcherlessSentinel`)
}

// TestHandleInitialize_WorkspaceRootWatchFailureDegrades pins the other degradation path: a
// workspace root that cannot be watched (here a non-existent directory) must be logged and
// skipped while initialize still succeeds and the remaining roots are watched and indexed.
func TestHandleInitialize_WorkspaceRootWatchFailureDegrades(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "Sentinel.php")
	writeFile(t, filePath, "<?php\nnamespace App;\nclass PartiallyWatchedSentinel {}\n")
	missingRoot := filepath.Join(root, "does-not-exist")

	ts := newTestServerForRoot(t, root)
	t.Cleanup(func() { _ = ts.Shutdown() })

	ctx := newNoopGLSPContext()
	rootURI := util.PathToURI(root)
	missingURI := util.PathToURI(missingRoot)
	raw, err := ts.HandleInitialize(ctx, &protocol.InitializeParams{
		RootURI: &rootURI,
		WorkspaceFolders: []protocol.WorkspaceFolder{
			{URI: rootURI, Name: filepath.Base(root)},
			{URI: missingURI, Name: "does-not-exist"},
		},
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(root, "test.db"),
		},
	})
	require.NoError(t, err, "an unwatchable workspace root must not abort initialize")
	_, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must still return protocol.InitializeResult, got %T", raw)

	ts.mu.RLock()
	w := ts.fileWatcher
	ts.mu.RUnlock()
	require.NotNil(t, w, "the watcher must stay installed for the watchable root")

	waitForInitialSymbol(t, ts, filePath, `App\PartiallyWatchedSentinel`)
}

// TestHandleInitialize_InstallsFileWatcher guards the opposite direction: a successful watcher
// creation must still install the watcher, so a "fix" that silently disables watching fails.
func TestHandleInitialize_InstallsFileWatcher(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "Sentinel.php"), "<?php\nnamespace App;\nclass WatchedSentinel {}\n")

	ts := initializeWatchTestServer(t, root)

	ts.mu.RLock()
	w := ts.fileWatcher
	ts.mu.RUnlock()
	require.NotNil(t, w, "file watcher must be installed after a successful initialize")
}
