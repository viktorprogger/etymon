package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestHandleInitialize_AdvertisesSaveIncludeText(t *testing.T) {
	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass CapabilitySentinel {}\n")

	ts := newTestServerForRoot(t, root)
	ctx := newNoopGLSPContext()
	rootURI := util.PathToURI(root)
	raw, err := ts.HandleInitialize(ctx, &protocol.InitializeParams{
		RootURI: &rootURI,
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(root, "test.db"),
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ts.Shutdown() })

	res, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must return protocol.InitializeResult, got %T", raw)

	var syncOpts protocol.TextDocumentSyncOptions
	switch v := res.Capabilities.TextDocumentSync.(type) {
	case protocol.TextDocumentSyncOptions:
		syncOpts = v
	case *protocol.TextDocumentSyncOptions:
		require.NotNil(t, v)
		syncOpts = *v
	default:
		t.Fatalf("unexpected TextDocumentSync capability type %T", res.Capabilities.TextDocumentSync)
	}

	var saveOpts protocol.SaveOptions
	switch v := syncOpts.Save.(type) {
	case protocol.SaveOptions:
		saveOpts = v
	case *protocol.SaveOptions:
		require.NotNil(t, v)
		saveOpts = *v
	default:
		t.Fatalf("expected SaveOptions capability, got %T", syncOpts.Save)
	}
	require.NotNil(t, saveOpts.IncludeText, "SaveOptions.IncludeText must be advertised")
	require.True(t, *saveOpts.IncludeText, "SaveOptions.IncludeText must be true")

	// Ensure the asynchronously started indexer is ready before cleanup shuts it down.
	_ = waitForInitialSymbol(t, ts, sentinelPath, `App\CapabilitySentinel`)
}

func TestHandleDidChange_WholeDocumentReplacesContentAndReindexes(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	path := filepath.Join(root, "Whole.php")
	oldContent := "<?php\nnamespace App;\nclass WholeOld {}\n"
	newContent := "<?php\nnamespace App;\nclass WholeNew {}\n"
	writeFile(t, path, oldContent)
	indexFiles(t, idx, path)
	require.True(t, indexHasSymbol(idx, `App\WholeOld`), "WholeOld should be indexed before the change")

	uri := util.PathToURI(path)
	require.NoError(t, ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        uri,
			LanguageID: "php",
			Version:    1,
			Text:       oldContent,
		},
	}))
	require.NoError(t, ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			Version:                2,
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: newContent},
		},
	}))

	content, ok := ts.docMgr.Get(uri)
	require.True(t, ok, "document should still be open in document manager")
	assert.Equal(t, newContent, string(content), "whole-document change must replace document manager content")

	// Always wait for the throttled reindex so its timer fires before test cleanup closes the indexer.
	waitForWatchCondition(t, watchTestTimeout, "index to contain WholeNew and drop WholeOld after whole-document change", func() bool {
		return indexHasSymbol(idx, `App\WholeNew`) && !indexHasSymbol(idx, `App\WholeOld`)
	})
}

// TestOpenBufferSurvivesExternalDeletionUntilClose pins that an open editor buffer stays
// canonical when its backing file is deleted by an external process: the index must keep
// tracking buffer edits, and only didClose may reconcile the missing path away.
func TestOpenBufferSurvivesExternalDeletionUntilClose(t *testing.T) {
	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	path := filepath.Join(root, "Deleted.php")
	diskContent := "<?php\nnamespace App;\nclass DeletedOnDisk {}\n"
	bufferV1 := "<?php\nnamespace App;\nclass BufferV1 {}\n"
	bufferV2 := "<?php\nnamespace App;\nclass BufferV2 {}\n"

	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass DeletedSentinel {}\n")
	writeFile(t, path, diskContent)

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, sentinelPath, `App\DeletedSentinel`)
	waitForWatchCondition(t, watchTestTimeout, "initial on-disk symbol to be indexed", func() bool {
		return indexHasSymbol(idx, `App\DeletedOnDisk`)
	})

	uri := util.PathToURI(path)
	require.NoError(t, ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        uri,
			LanguageID: "php",
			Version:    1,
			Text:       bufferV1,
		},
	}))
	waitForWatchCondition(t, watchTestTimeout, "open buffer content to be indexed", func() bool {
		return indexHasSymbol(idx, `App\BufferV1`) && !indexHasSymbol(idx, `App\DeletedOnDisk`)
	})

	// External deletion while the document stays open in the editor, followed by another
	// buffer edit: reconciliation must reindex the buffer instead of removing the path.
	require.NoError(t, os.Remove(path))
	require.NoError(t, ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			Version:                2,
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: bufferV2},
		},
	}))

	waitForWatchCondition(t, watchTestTimeout, "open buffer to stay indexed after external deletion", func() bool {
		return indexHasSymbol(idx, `App\BufferV2`) && !indexHasSymbol(idx, `App\BufferV1`)
	})

	// Closing the document makes disk state authoritative again: the missing file is removed.
	require.NoError(t, ts.HandleDidClose(nil, &protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
	}))

	waitForWatchCondition(t, watchTestTimeout, "closed buffer of a deleted file to be removed", func() bool {
		return !indexHasSymbol(idx, `App\BufferV2`)
	})
}

func TestHandleDidSave_TextUpdatesIndexWithoutDidChange(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	path := filepath.Join(root, "Saved.php")
	oldContent := "<?php\nnamespace App;\nclass SavedOld {}\n"
	newContent := "<?php\nnamespace App;\nclass SavedNew {}\n"
	writeFile(t, path, oldContent)
	indexFiles(t, idx, path)
	require.True(t, indexHasSymbol(idx, `App\SavedOld`), "SavedOld should be indexed before save")

	uri := util.PathToURI(path)
	savedText := newContent
	require.NoError(t, ts.HandleDidSave(nil, &protocol.DidSaveTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
		Text:         &savedText,
	}))

	waitForWatchCondition(t, watchTestTimeout, "index to reflect saved text (SavedNew present, SavedOld removed)", func() bool {
		return indexHasSymbol(idx, `App\SavedNew`) && !indexHasSymbol(idx, `App\SavedOld`)
	})
}

func TestOpenBufferPrecedenceAndCloseReconciliation(t *testing.T) {
	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	path := filepath.Join(root, "Buffer.php")
	diskBefore := "<?php\nnamespace App;\nclass DiskBefore {}\n"
	diskAfter := "<?php\nnamespace App;\nclass DifferentDiskVersion {}\n"
	bufferContent := "<?php\nnamespace App;\nclass BufferVersion {}\n"

	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass BufferSentinel {}\n")
	writeFile(t, path, diskBefore)

	ts := initializeWatchTestServer(t, root)
	idx := waitForInitialSymbol(t, ts, sentinelPath, `App\BufferSentinel`)
	// Ensure the pre-existing disk file was also part of the finished initial scan.
	waitForWatchCondition(t, watchTestTimeout, "initial DiskBefore symbol to be indexed", func() bool {
		return indexHasSymbol(idx, `App\DiskBefore`)
	})

	uri := util.PathToURI(path)
	require.NoError(t, ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        uri,
			LanguageID: "php",
			Version:    1,
			Text:       bufferContent,
		},
	}))
	waitForWatchCondition(t, watchTestTimeout, "open buffer content BufferVersion to be indexed", func() bool {
		return indexHasSymbol(idx, `App\BufferVersion`) && !indexHasSymbol(idx, `App\DiskBefore`)
	})

	// External disk overwrite while the document stays open in the editor.
	writeFile(t, path, diskAfter)
	// Allow watcher + debounce + reindex time to process the external write.
	time.Sleep(500 * time.Millisecond)

	require.True(t, indexHasSymbol(idx, `App\BufferVersion`),
		"open editor buffer must remain canonical after external disk overwrite")
	require.False(t, indexHasSymbol(idx, `App\DifferentDiskVersion`),
		"external disk overwrite must not replace the open buffer in the index")

	require.NoError(t, ts.HandleDidClose(nil, &protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
	}))

	waitForWatchCondition(t, watchTestTimeout, "index to reconcile to DifferentDiskVersion after close", func() bool {
		return indexHasSymbol(idx, `App\DifferentDiskVersion`) && !indexHasSymbol(idx, `App\BufferVersion`)
	})
}
