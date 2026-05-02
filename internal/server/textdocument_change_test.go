package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestHandleDidChange_TriggersReindexAfterThrottle(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	path := filepath.Join(root, "Foo.php")
	writeFile(t, path, "<?php\nnamespace App;\nclass OldClass {}\n")
	indexFiles(t, idx, path)

	_, err := idx.FindSymbolByName("App\\OldClass")
	require.NoError(t, err, "OldClass should be in index before change")

	// Simulate an unsaved edit: update in-memory content and notify change
	uri := protocol.DocumentUri(util.PathToURI(path))
	newContent := "<?php\nnamespace App;\nclass NewClass {}\n"
	ts.docMgr.Set(uri, []byte(newContent))

	err = ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
		},
		ContentChanges: []interface{}{
			protocol.TextDocumentContentChangeEventWhole{Text: newContent},
		},
	})
	require.NoError(t, err)

	// Wait for throttle (150ms) + reindex queue processing
	time.Sleep(400 * time.Millisecond)

	_, err = idx.FindSymbolByName("App\\NewClass")
	assert.NoError(t, err, "NewClass should be in index after reindex")

	_, err = idx.FindSymbolByName("App\\OldClass")
	assert.Error(t, err, "OldClass should be gone from index after reindex")
}

func TestHandleDidChange_ThrottleCoalescesRapidChanges(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	path := filepath.Join(root, "Foo.php")
	writeFile(t, path, "<?php\nnamespace App;\nclass OldClass {}\n")
	indexFiles(t, idx, path)

	uri := protocol.DocumentUri(util.PathToURI(path))

	// Simulate rapid typing: multiple changes within the throttle window
	for i := 0; i < 5; i++ {
		ts.docMgr.Set(uri, []byte("<?php\nnamespace App;\nclass OldClass {}\n"))
		err := ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			},
			ContentChanges: []interface{}{
				protocol.TextDocumentContentChangeEventWhole{Text: "<?php\nnamespace App;\nclass OldClass {}\n"},
			},
		})
		require.NoError(t, err)
		time.Sleep(30 * time.Millisecond)
	}

	// Final content after typing stops
	finalContent := "<?php\nnamespace App;\nclass FinalClass {}\n"
	ts.docMgr.Set(uri, []byte(finalContent))
	err := ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
		},
		ContentChanges: []interface{}{
			protocol.TextDocumentContentChangeEventWhole{Text: finalContent},
		},
	})
	require.NoError(t, err)

	// Wait for throttle + reindex
	time.Sleep(400 * time.Millisecond)

	_, err = idx.FindSymbolByName("App\\FinalClass")
	assert.NoError(t, err, "FinalClass should be in index after coalesced reindex")
}

func TestHandleDidChange_NoReindexBeforeThrottle(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	path := filepath.Join(root, "Foo.php")
	writeFile(t, path, "<?php\nnamespace App;\nclass OldClass {}\n")
	indexFiles(t, idx, path)

	uri := protocol.DocumentUri(util.PathToURI(path))
	newContent := "<?php\nnamespace App;\nclass NewClass {}\n"
	ts.docMgr.Set(uri, []byte(newContent))

	err := ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
		},
		ContentChanges: []interface{}{
			protocol.TextDocumentContentChangeEventWhole{Text: newContent},
		},
	})
	require.NoError(t, err)

	// Check immediately — reindex should not have fired yet
	time.Sleep(50 * time.Millisecond)
	_, err = idx.FindSymbolByName("App\\NewClass")
	assert.Error(t, err, "NewClass should not be in index before throttle fires")

	_, err = idx.FindSymbolByName("App\\OldClass")
	assert.NoError(t, err, "OldClass should still be in index before throttle fires")

	// Let the throttle fire and clean up
	time.Sleep(300 * time.Millisecond)
}
