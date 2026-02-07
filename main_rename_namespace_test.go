package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func renameNamespaceAndApply(t *testing.T, filePath string, line float64, ch float64, newNS string) *protocol.WorkspaceEdit {
	t.Helper()
	params := &protocol.ExecuteCommandParams{
		Command:   renameNamespaceCommand,
		Arguments: []any{"file://" + filePath, line, ch, newNS},
	}

	resAny, err := executeRenameNamespaceCommand(params)
	if err != nil {
		t.Fatalf("executeRenameNamespaceCommand: %v", err)
	}
	res, _ := resAny.(map[string]any)
	if res == nil {
		t.Fatalf("expected result")
	}
	wsEdit, _ := res["workspaceEdit"].(*protocol.WorkspaceEdit)
	if wsEdit == nil {
		t.Fatalf("expected workspaceEdit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)
	return wsEdit
}

func TestRenameNamespace_Positive_MovesPSR4FilesAndUpdatesDeclarationsAndUsages(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	bazOld := filepath.Join(root, "src", "Foo", "Baz.php")
	quxOld := filepath.Join(root, "src", "Foo", "Qux.php")
	consumer := filepath.Join(root, "src", "Other", "Consumer.php")
	wrong := filepath.Join(root, "other", "Wrong.php")

	writeFile(t, bazOld, "<?php\nnamespace App\\Foo;\nclass Baz {}\n")
	writeFile(t, quxOld, "<?php\nnamespace App\\Foo;\nuse App\\Foo\\Baz;\nclass Qux { public function f(Baz $b): Baz { return new Baz(); } }\n")
	writeFile(t, consumer, "<?php\nnamespace App\\Other;\nuse App\\Foo\\Baz;\nclass Consumer { public function f(\\App\\Foo\\Baz $b): Baz { return new Baz(); } }\n")
	writeFile(t, wrong, "<?php\nnamespace App\\Foo;\nclass Wrong {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, bazOld, quxOld, consumer, wrong)

	renameNamespaceAndApply(t, bazOld, float64(2), float64(6), "App\\Foo1\\Bar")

	bazNew := filepath.Join(root, "src", "Foo1", "Bar", "Baz.php")
	quxNew := filepath.Join(root, "src", "Foo1", "Bar", "Qux.php")

	if _, err := os.Stat(bazNew); err != nil {
		t.Fatalf("expected moved Baz at %s: %v", bazNew, err)
	}
	if _, err := os.Stat(quxNew); err != nil {
		t.Fatalf("expected moved Qux at %s: %v", quxNew, err)
	}
	if _, err := os.Stat(bazOld); err == nil {
		t.Fatalf("expected old Baz path to not exist")
	}
	if _, err := os.Stat(quxOld); err == nil {
		t.Fatalf("expected old Qux path to not exist")
	}

	b, _ := os.ReadFile(bazNew)
	if !strings.Contains(string(b), "namespace App\\Foo1\\Bar;") {
		t.Fatalf("expected Baz namespace updated, got: %q", string(b))
	}

	q, _ := os.ReadFile(quxNew)
	qStr := string(q)
	if !strings.Contains(qStr, "namespace App\\Foo1\\Bar;") {
		t.Fatalf("expected Qux namespace updated, got: %q", qStr)
	}
	if !strings.Contains(qStr, "use App\\Foo1\\Bar\\Baz;") {
		t.Fatalf("expected Qux import updated, got: %q", qStr)
	}

	c, _ := os.ReadFile(consumer)
	cStr := string(c)
	if !strings.Contains(cStr, "use App\\Foo1\\Bar\\Baz;") {
		t.Fatalf("expected consumer import updated, got: %q", cStr)
	}
	if !strings.Contains(cStr, "\\App\\Foo1\\Bar\\Baz") {
		t.Fatalf("expected consumer fully-qualified usage updated, got: %q", cStr)
	}

	w, _ := os.ReadFile(wrong)
	wStr := string(w)
	if !strings.Contains(wStr, "namespace App\\Foo1\\Bar;") {
		t.Fatalf("expected wrong-location file namespace updated, got: %q", wStr)
	}
	if _, err := os.Stat(wrong); err != nil {
		t.Fatalf("expected wrong-location file not moved: %v", err)
	}
}

func TestRenameNamespace_Negative_EmptyNewNamespace_NoResult(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	p := filepath.Join(root, "src", "Foo.php")
	writeFile(t, p, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, p)

	params := &protocol.ExecuteCommandParams{
		Command:   renameNamespaceCommand,
		Arguments: []any{"file://" + p, float64(2), float64(6), ""},
	}
	resAny, err := executeRenameNamespaceCommand(params)
	if err != nil {
		t.Fatalf("executeRenameNamespaceCommand: %v", err)
	}
	if resAny != nil {
		t.Fatalf("expected nil")
	}
}

func TestTextDocumentRename_Positive_OnNamespaceDeclaration_RenamesNamespace(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	bazOld := filepath.Join(root, "src", "Foo", "Baz.php")
	writeFile(t, bazOld, "<?php\nnamespace App\\Foo;\nclass Baz {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, bazOld)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + bazOld)},
			Position:     protocol.Position{Line: 1, Character: 15},
		},
		NewName: "App\\Foo1\\Bar",
	}

	wsEdit, err := rename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	bazNew := filepath.Join(root, "src", "Foo1", "Bar", "Baz.php")
	if _, err := os.Stat(bazNew); err != nil {
		t.Fatalf("expected moved Baz at %s: %v", bazNew, err)
	}
	b, _ := os.ReadFile(bazNew)
	if !strings.Contains(string(b), "namespace App\\Foo1\\Bar;") {
		t.Fatalf("expected Baz namespace updated, got: %q", string(b))
	}
}
