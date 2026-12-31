package server

import (
	"path/filepath"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/store"
)

func TestNewServer(t *testing.T) {
	ts := NewTestServer(t)

	if ts.Server == nil {
		t.Fatal("Server should not be nil")
	}

	if ts.GetConfig() == nil {
		t.Error("Config should not be nil")
	}

	if ts.GetDocumentManager() == nil {
		t.Error("DocumentManager should not be nil")
	}
}

func TestServerSetGetContext(t *testing.T) {
	ts := NewTestServer(t)

	ctx := &glsp.Context{}
	ts.SetContext(ctx)

	retrieved := ts.GetContext()
	if retrieved != ctx {
		t.Error("Retrieved context should match set context")
	}
}

func TestDocumentManager(t *testing.T) {
	ts := NewTestServer(t)

	uri := protocol.DocumentUri("file:///test.php")
	content := "<?php\nclass Test {}\n"

	ts.OpenDocument(uri, content)

	retrieved, ok := ts.GetDocumentContent(uri)
	if !ok {
		t.Error("Document should exist")
	}

	if retrieved != content {
		t.Errorf("Expected content %q, got %q", content, retrieved)
	}

	ts.CloseDocument(uri)

	_, ok = ts.GetDocumentContent(uri)
	if ok {
		t.Error("Document should not exist after close")
	}
}

func TestCreateHandler(t *testing.T) {
	ts := NewTestServer(t)

	handler := ts.CreateHandler()

	if handler.Initialize == nil {
		t.Error("Initialize handler should not be nil")
	}

	if handler.Initialized == nil {
		t.Error("Initialized handler should not be nil")
	}

	if handler.Shutdown == nil {
		t.Error("Shutdown handler should not be nil")
	}

	if handler.TextDocumentDidOpen == nil {
		t.Error("DidOpen handler should not be nil")
	}

	if handler.TextDocumentDidChange == nil {
		t.Error("DidChange handler should not be nil")
	}

	if handler.TextDocumentDidSave == nil {
		t.Error("DidSave handler should not be nil")
	}

	if handler.TextDocumentDidClose == nil {
		t.Error("DidClose handler should not be nil")
	}

	if handler.TextDocumentDefinition == nil {
		t.Error("Definition handler should not be nil")
	}

	if handler.TextDocumentReferences == nil {
		t.Error("References handler should not be nil")
	}

	if handler.TextDocumentImplementation == nil {
		t.Error("Implementation handler should not be nil")
	}

	if handler.TextDocumentPrepareRename == nil {
		t.Error("PrepareRename handler should not be nil")
	}

	if handler.TextDocumentRename == nil {
		t.Error("Rename handler should not be nil")
	}

	if handler.TextDocumentCodeLens == nil {
		t.Error("CodeLens handler should not be nil")
	}

	if handler.WorkspaceWillRenameFiles == nil {
		t.Error("WillRenameFiles handler should not be nil")
	}

	if handler.WorkspaceDidRenameFiles == nil {
		t.Error("DidRenameFiles handler should not be nil")
	}

	if handler.TextDocumentCodeAction == nil {
		t.Error("CodeAction handler should not be nil")
	}

	if handler.CodeActionResolve == nil {
		t.Error("CodeActionResolve handler should not be nil")
	}

	if handler.WorkspaceExecuteCommand == nil {
		t.Error("ExecuteCommand handler should not be nil")
	}
}

func TestOriginForPath(t *testing.T) {
	stubRoot := filepath.FromSlash("/stubs")
	srv := &Server{config: &config.Config{StubPaths: []string{stubRoot}}}

	cases := []struct {
		path string
		want store.Origin
	}{
		{stubRoot, store.OriginStub},
		{filepath.Join(stubRoot, "PDO.php"), store.OriginStub},
		{filepath.FromSlash("/stubs-other/PDO.php"), store.OriginWorkspace},
		{filepath.FromSlash("/workspace/App.php"), store.OriginWorkspace},
	}
	for _, tc := range cases {
		if got := srv.originForPath(tc.path); got != tc.want {
			t.Errorf("originForPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
		if got := srv.isStubPath(tc.path); got != tc.want.IsStub() {
			t.Errorf("isStubPath(%q) = %v, want %v", tc.path, got, tc.want.IsStub())
		}
	}

	if got := (&Server{}).originForPath(filepath.Join(stubRoot, "PDO.php")); got != store.OriginWorkspace {
		t.Errorf("originForPath without config = %q, want workspace", got)
	}
}
