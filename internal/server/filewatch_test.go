package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// Windows CI can be slow under the race detector and antivirus scanning. Keep enough
// headroom for filesystem notification, debounce, and reindex work without weakening
// the condition being observed.
const watchTestTimeout = 10 * time.Second

func newNoopGLSPContext() *glsp.Context {
	return &glsp.Context{
		Notify: func(_ string, _ any) {},
		Call:   func(_ string, _ any, _ any) {},
	}
}

// initializeWatchTestServer performs the real initialize handshake against root with a no-op
// glsp context and shuts the server down on test cleanup.
func initializeWatchTestServer(t *testing.T, root string) *TestServer {
	t.Helper()

	ts := newTestServerForRoot(t, root)
	ctx := newNoopGLSPContext()
	rootURI := util.PathToURI(root)

	params := &protocol.InitializeParams{
		RootURI: &rootURI,
		WorkspaceFolders: []protocol.WorkspaceFolder{
			{URI: rootURI, Name: filepath.Base(root)},
		},
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(root, "test.db"),
		},
	}

	raw, err := ts.HandleInitialize(ctx, params)
	require.NoError(t, err)
	_, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must return protocol.InitializeResult, got %T", raw)

	t.Cleanup(func() { _ = ts.Shutdown() })
	return ts
}

func waitForWatchCondition(t *testing.T, description string, condition func() bool, diagnostics ...func() string) {
	t.Helper()

	deadline := time.Now().Add(watchTestTimeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			extra := ""
			for _, diagnostic := range diagnostics {
				if detail := diagnostic(); detail != "" {
					extra += "; " + detail
				}
			}
			t.Fatalf("timed out after %s waiting for %s%s", watchTestTimeout, description, extra)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitForInitialSymbol waits for the indexer's initial scan to make symbolName visible from
// filePath, then waits for the initial scan/workers to fully finish and flushes the batch so
// that all pre-existing files are visible before a watcher test starts mutating disk.
func waitForInitialSymbol(t *testing.T, ts *TestServer, filePath, symbolName string) *indexer.Indexer {
	t.Helper()

	var idx *indexer.Indexer
	waitForWatchCondition(t, fmt.Sprintf("initial symbol %q from %s", symbolName, filePath), func() bool {
		idx = ts.GetIndexerForFile(filePath)
		if idx == nil {
			return false
		}
		_ = idx.Flush()
		sym, err := idx.FindSymbolByName(symbolName)
		return err == nil && sym != nil
	})
	require.NotNil(t, idx)

	idx.WaitForReady()
	require.NoError(t, idx.Flush())
	return idx
}

func indexHasSymbol(idx *indexer.Indexer, symbolName string) bool {
	sym, err := idx.FindSymbolByName(symbolName)
	return err == nil && sym != nil
}

func fileHasSymbol(idx *indexer.Indexer, filePath, symbolName string) bool {
	symbols, err := idx.FindSymbolsByFile(filePath)
	if err != nil {
		return false
	}
	for _, sym := range symbols {
		if sym.Name == symbolName {
			return true
		}
	}
	return false
}

func TestOSFileWatcher_ExternalDiskChanges(t *testing.T) {
	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass WatchSentinel {}\n")

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, sentinelPath, `App\WatchSentinel`)

	t.Run("create new php file is indexed", func(t *testing.T) {
		path := filepath.Join(root, "Created.php")
		writeFile(t, path, "<?php\nnamespace App;\nclass ExternallyCreated {}\n")
		// Non-PHP files created next to watched PHP files must be ignored without disrupting watching.
		writeFile(t, filepath.Join(root, "ignored.txt"), "not php")

		waitForWatchCondition(t, "new file symbol App\\ExternallyCreated to be indexed", func() bool {
			return indexHasSymbol(idx, `App\ExternallyCreated`)
		})
	})

	t.Run("modify existing php file updates symbols", func(t *testing.T) {
		path := filepath.Join(root, "Modified.php")
		writeFile(t, path, "<?php\nnamespace App;\nclass ModifyOld {}\n")
		waitForWatchCondition(t, "ModifyOld to be indexed before modification", func() bool {
			return indexHasSymbol(idx, `App\ModifyOld`)
		})

		writeFile(t, path, "<?php\nnamespace App;\nclass ModifyNew {}\n")
		waitForWatchCondition(t, "index to replace ModifyOld with ModifyNew", func() bool {
			return indexHasSymbol(idx, `App\ModifyNew`) && !indexHasSymbol(idx, `App\ModifyOld`)
		})
	})

	t.Run("delete indexed php file removes symbols", func(t *testing.T) {
		path := filepath.Join(root, "Deleted.php")
		writeFile(t, path, "<?php\nnamespace App;\nclass DeleteMe {}\n")
		waitForWatchCondition(t, "DeleteMe to be indexed before deletion", func() bool {
			return indexHasSymbol(idx, `App\DeleteMe`)
		})

		require.NoError(t, os.Remove(path))
		waitForWatchCondition(t, "deleted file symbol App\\DeleteMe to be removed", func() bool {
			return !indexHasSymbol(idx, `App\DeleteMe`)
		})
	})

	t.Run("rename php file moves symbols to new path", func(t *testing.T) {
		oldPath := filepath.Join(root, "RenameOld.php")
		newDir := filepath.Join(root, "moved")
		newPath := filepath.Join(newDir, "RenameNew.php")
		writeFile(t, oldPath, "<?php\nnamespace App;\nclass RenameTarget {}\n")
		waitForWatchCondition(t, "RenameTarget to be indexed at old path", func() bool {
			return indexHasSymbol(idx, `App\RenameTarget`)
		})

		require.NoError(t, os.MkdirAll(newDir, 0o755))
		require.NoError(t, os.Rename(oldPath, newPath))

		newIndexed := false
		oldSymbolCount := -1
		var oldErr error
		waitForWatchCondition(t, "RenameTarget to be indexed at new path and removed from old path", func() bool {
			newIndexed = fileHasSymbol(idx, newPath, `App\RenameTarget`)
			oldSymbols, err := idx.FindSymbolsByFile(oldPath)
			oldErr = err
			oldSymbolCount = len(oldSymbols)
			return newIndexed && err == nil && oldSymbolCount == 0
		}, func() string {
			return fmt.Sprintf("new_indexed=%t old_symbols=%d old_err=%v", newIndexed, oldSymbolCount, oldErr)
		})
	})

	t.Run("new nested directory php file is indexed recursively", func(t *testing.T) {
		nestedDir := filepath.Join(root, "BrandNew", "Deep")
		path := filepath.Join(nestedDir, "Nested.php")
		require.NoError(t, os.MkdirAll(nestedDir, 0o755))
		writeFile(t, path, "<?php\nnamespace App;\nclass NestedCreated {}\n")

		waitForWatchCondition(t, "nested file symbol App\\NestedCreated to be indexed", func() bool {
			return indexHasSymbol(idx, `App\NestedCreated`)
		})
	})
}

func TestOSFileWatcher_AddedWorkspaceFolderWatchesNewRoot(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()

	sentinel1Path := filepath.Join(root1, "Sentinel.php")
	sentinel2Path := filepath.Join(root2, "Sentinel.php")
	writeFile(t, sentinel1Path, "<?php\nnamespace App;\nclass RootOneSentinel {}\n")
	writeFile(t, sentinel2Path, "<?php\nnamespace App;\nclass RootTwoSentinel {}\n")

	ts := initializeWatchTestServer(t, root1)
	_ = waitForInitialSymbol(t, ts, sentinel1Path, `App\RootOneSentinel`)

	require.NoError(t, ts.HandleDidChangeWorkspaceFolders(newNoopGLSPContext(), &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Added: []protocol.WorkspaceFolder{
				{URI: util.PathToURI(root2), Name: filepath.Base(root2)},
			},
		},
	}))

	// Proves the indexer for the newly added root has finished its initial scan.
	idx2 := waitForInitialSymbol(t, ts, sentinel2Path, `App\RootTwoSentinel`)

	createdPath := filepath.Join(root2, "CreatedInNewRoot.php")
	writeFile(t, createdPath, "<?php\nnamespace App;\nclass RootTwoExternal {}\n")

	waitForWatchCondition(t, "new file symbol App\\RootTwoExternal to be indexed in added workspace root", func() bool {
		return indexHasSymbol(idx2, `App\RootTwoExternal`)
	})
}

func TestOSFileWatcher_CodeLensCacheInvalidatedOnExternalUsageChange(t *testing.T) {
	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	defPath := filepath.Join(root, "Greeter.php")
	usagePath := filepath.Join(root, "caller.php")

	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass LensSentinel {}\n")
	writeFile(t, defPath, "<?php\nnamespace App;\nclass Greeter {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nfunction run(): void {\n    $a = new Greeter();\n    $b = new Greeter();\n}\n")

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, sentinelPath, `App\LensSentinel`)

	waitForWatchCondition(t, "initial indexing of Greeter class and two usages", func() bool {
		if !indexHasSymbol(idx, `App\Greeter`) {
			return false
		}
		refs, err := idx.FindReferences(`App\Greeter`)
		return err == nil && len(refs) == 2
	})

	initialRefs, err := idx.FindReferences(`App\Greeter`)
	require.NoError(t, err)
	require.Len(t, initialRefs, 2)
	const initialUsageLine = 4 // 1-based line of "$a = new Greeter();"

	ctx := newNoopGLSPContext()
	params := &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(defPath)},
	}

	lenses, err := ts.HandleCodeLens(ctx, params)
	require.NoError(t, err)
	initialTitle, initialLocs, ok := usageCodeLensState(lenses)
	require.True(t, ok, "expected a usage code lens for Greeter, got: %v", lenses)
	require.Equal(t, "2 usages", initialTitle)
	require.Len(t, initialLocs, 2)
	require.Equal(t, util.PathToURI(usagePath), initialLocs[0].URI)
	require.Equal(t, uint32(initialUsageLine-1), initialLocs[0].Range.Start.Line)

	// Externally rewrite the usage file: move the single remaining usage to line 7 (1-based).
	const newUsageLine = 7
	writeFile(t, usagePath, "<?php\nnamespace App;\n\n\n\nfunction run(): void {\n    $a = new Greeter();\n}\n")

	waitForWatchCondition(t, "index to reflect single usage moved to line 7", func() bool {
		refs, err := idx.FindReferences(`App\Greeter`)
		return err == nil && len(refs) == 1 && refs[0].Line == newUsageLine
	})

	// The class definition's code lens must not be served from a stale cache entry after the
	// externally changed usage file is reindexed.
	var updatedTitle string
	var updatedLocs []protocol.Location
	waitForWatchCondition(t, "code lens for Greeter to reflect 1 usage at line 7", func() bool {
		current, err := ts.HandleCodeLens(ctx, params)
		if err != nil {
			return false
		}
		title, locs, ok := usageCodeLensState(current)
		if !ok {
			return false
		}
		updatedTitle, updatedLocs = title, locs
		return title == "1 usage" &&
			len(locs) == 1 &&
			locs[0].URI == util.PathToURI(usagePath) &&
			locs[0].Range.Start.Line == uint32(newUsageLine-1)
	})
	require.Equal(t, "1 usage", updatedTitle)
	require.Len(t, updatedLocs, 1)
	require.Equal(t, uint32(newUsageLine-1), updatedLocs[0].Range.Start.Line)
}

func usageCodeLensState(lenses []protocol.CodeLens) (string, []protocol.Location, bool) {
	for i := range lenses {
		lens := &lenses[i]
		if lens.Command == nil {
			continue
		}
		title := lens.Command.Title
		if !strings.HasSuffix(title, " usage") && !strings.HasSuffix(title, " usages") {
			continue
		}
		if len(lens.Command.Arguments) < 3 {
			return "", nil, false
		}
		locs, ok := lens.Command.Arguments[2].([]protocol.Location)
		if !ok {
			return "", nil, false
		}
		return title, locs, true
	}
	return "", nil, false
}
