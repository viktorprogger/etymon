package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestAskRenameModeDismissesWhenCallReturnsNoChoice(t *testing.T) {
	ts := NewTestServer(t)
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		// A dismissed or failed request leaves the result pointer untouched.
	}}

	if got := ts.askRenameMode(ctx, "save", 2); got != renameDismiss {
		t.Fatalf("no-choice dialog result = %v, want renameDismiss", got)
	}
}

func TestAskRenameModeWithoutClientCallUsesSingleRename(t *testing.T) {
	ts := NewTestServer(t)

	if got := ts.askRenameMode(&glsp.Context{}, "save", 2); got != renameSingle {
		t.Fatalf("no-client rename mode = %v, want renameSingle", got)
	}
}

func TestHandleRenameMethodCancelLeavesFamilyFixtureUnchanged(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir
	iPath := filepath.Join(root, "I.php")
	implPath := filepath.Join(root, "Impl.php")
	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	implSrc := `<?php
namespace App;
class Impl implements I {
    public function save(): void {}
}
`
	writeFile(t, iPath, iSrc)
	writeFile(t, implPath, implSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, implPath)

	calls := 0
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		calls++
		// Simulate dismissal/request failure: do not populate result.
	}}
	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(implPath)},
			Position:     positionOf(t, implSrc, "save", 1),
		},
		NewName: "persist",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("rename dialog calls = %d, want 1", calls)
	}
	if edit == nil {
		t.Fatal("cancelled rename returned nil WorkspaceEdit")
	}
	if len(edit.DocumentChanges) != 0 {
		t.Fatalf("cancelled rename returned document changes: %+v", edit.DocumentChanges)
	}
	if got := collectRenameEdits(t, edit); len(got) != 0 {
		t.Fatalf("cancelled rename returned text edits: %+v", got)
	}

	for path, want := range map[string]string{iPath: iSrc, implPath: implSrc} {
		got, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read fixture %s: %v", path, readErr)
		}
		if string(got) != want {
			t.Errorf("fixture %s changed after cancellation", path)
		}
	}
}
