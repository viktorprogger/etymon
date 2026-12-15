package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestHandleDidRenameFiles_FileRenameIsQueued pins that a file rename is reconciled through the
// shared change throttle and per-file reindex queue instead of calling the indexer inline. With
// the throttle frozen, no index mutation may happen before an explicit flush, and after the
// flush the new path must be indexed while the vanished old path is removed.
func TestHandleDidRenameFiles_FileRenameIsQueued(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "Old.php")
	newPath := filepath.Join(root, "New.php")
	writeFile(t, oldPath, "<?php\nnamespace App;\nclass RenamedThing {}\n")

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, oldPath, `App\RenamedThing`)
	freezeChangeThrottle(ts)

	require.NoError(t, os.Rename(oldPath, newPath))
	require.NoError(t, ts.HandleDidRenameFiles(nil, &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)},
		},
	}))

	// The rename handler must only enqueue work: the frozen throttle cannot have reconciled
	// anything yet, so the index must still show the pre-rename state.
	require.False(t, fileHasSymbol(idx, newPath, `App\RenamedThing`),
		"rename must not reindex the new path inline; it must wait for the change throttle")
	require.True(t, fileHasSymbol(idx, oldPath, `App\RenamedThing`),
		"rename must not drop the old path before reconciliation runs")

	ts.changeThrottle.FlushNow()
	ts.reindexQueue.Wait()

	waitForWatchCondition(t, watchTestTimeout, "renamed file indexed", func() bool {
		return fileHasSymbol(idx, newPath, `App\RenamedThing`)
	})
	waitForWatchCondition(t, watchTestTimeout, "old file removed from index", func() bool {
		return !fileHasSymbol(idx, oldPath, `App\RenamedThing`)
	})
}

// TestHandleDidRenameFiles_DirectoryRenameIsQueued pins the same contract for a directory
// rename: every contained PHP file is queued instead of being reindexed inline by the handler.
func TestHandleDidRenameFiles_DirectoryRenameIsQueued(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "OldDir")
	newDir := filepath.Join(root, "NewDir")
	oldPath := filepath.Join(oldDir, "Inner.php")
	newPath := filepath.Join(newDir, "Inner.php")
	writeFile(t, oldPath, "<?php\nnamespace App;\nclass DirThing {}\n")

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, oldPath, `App\DirThing`)
	freezeChangeThrottle(ts)

	require.NoError(t, os.Rename(oldDir, newDir))
	require.NoError(t, ts.HandleDidRenameFiles(nil, &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{OldURI: util.PathToURI(oldDir), NewURI: util.PathToURI(newDir)},
		},
	}))

	require.False(t, fileHasSymbol(idx, newPath, `App\DirThing`),
		"directory rename must not reindex contained files inline; it must wait for the change throttle")

	ts.changeThrottle.FlushNow()
	ts.reindexQueue.Wait()

	waitForWatchCondition(t, watchTestTimeout, "renamed directory file indexed", func() bool {
		return fileHasSymbol(idx, newPath, `App\DirThing`)
	})
}
