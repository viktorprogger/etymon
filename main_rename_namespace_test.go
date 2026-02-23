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

func TestRenameNamespace_Positive_UpdatesUseFunctionAndConst(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	defOld := filepath.Join(root, "src", "Foo", "Bar.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, defOld, "<?php\nnamespace App\\Foo;\nfunction f() {}\nconst C = 1;\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse function App\\Foo\\f;\nuse const App\\Foo\\C;\n$f = f();\n$x = C;\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, defOld, consumer)

	renameNamespaceAndApply(t, defOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use function App\\Bar\\f;") {
		t.Fatalf("expected updated use function, got: %q", got)
	}
	if !strings.Contains(got, "use const App\\Bar\\C;") {
		t.Fatalf("expected updated use const, got: %q", got)
	}
}

func TestRenameNamespace_Negative_DoesNotTouchSimilarPrefix(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	barOld := filepath.Join(root, "src", "FooBar", "Z.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, barOld, "<?php\nnamespace App\\FooBar;\nclass Z {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\FooBar\\Z;\n$x = new Z();\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, barOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if strings.Contains(got, "App\\BarBar") || strings.Contains(got, "use App\\Bar\\") {
		t.Fatalf("did not expect FooBar to be modified, got: %q", got)
	}
	if !strings.Contains(got, "use App\\FooBar\\Z;") {
		t.Fatalf("expected FooBar import unchanged, got: %q", got)
	}
}

func TestRenameNamespace_Positive_MidSegmentRename_MovesFolderAndUpdates(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"A\\":"src/"}}}`)

	classOld := filepath.Join(root, "src", "B", "C", "K.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, classOld, "<?php\nnamespace A\\B\\C;\nclass K {}\n")
	writeFile(t, consumer, "<?php\nnamespace A;\nuse A\\B\\C\\K;\n$x = new K();\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, classOld, consumer)

	// Rename A\B\C -> A\X\C (B changed in the middle)
	renameNamespaceAndApply(t, classOld, float64(1), float64(14), "A\\X\\C")

	classNew := filepath.Join(root, "src", "X", "C", "K.php")
	if _, err := os.Stat(classNew); err != nil {
		t.Fatalf("expected moved class at %s: %v", classNew, err)
	}
	if _, err := os.Stat(classOld); err == nil {
		t.Fatalf("expected old class path to not exist")
	}

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use A\\X\\C\\K;") {
		t.Fatalf("expected updated import, got: %q", got)
	}
}

func TestGetNamespaceAtPosition(t *testing.T) {
	// Create a temporary test file
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.php")
	content := `<?php

namespace Test\OldNamespace;

class TestClass
{
    public function test(): void
    {
        // Some code
    }
}`

	err := os.WriteFile(testFile, []byte(content), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	uri := protocol.DocumentUri("file://" + testFile)

	// Test position on namespace
	namespace, err := GetNamespaceAtPosition(uri, testFile, 2, 10) // Line 2, character 10 (on "namespace")
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if namespace != "Test\\OldNamespace" {
		t.Fatalf("Expected 'Test\\OldNamespace', got: '%s'", namespace)
	}

	// Test position on namespace name
	namespace, err = GetNamespaceAtPosition(uri, testFile, 2, 20) // Line 2, character 20 (on namespace name)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if namespace != "Test\\OldNamespace" {
		t.Fatalf("Expected 'Test\\OldNamespace', got: '%s'", namespace)
	}

	// Test position not on namespace
	_, err = GetNamespaceAtPosition(uri, testFile, 4, 5) // Line 4, character 5 (on class)
	if err == nil {
		t.Fatal("Expected error for position not on namespace")
	}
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

func TestRenameNamespace_Positive_PartialRename_AffectsAllChildNamespaces(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"A\\":"src/"}}}`)

	// Create files in A\B\C and A\B\D
	fileC := filepath.Join(root, "src", "B", "C", "ClassC.php")
	fileD := filepath.Join(root, "src", "B", "D", "ClassD.php")

	writeFile(t, fileC, "<?php\nnamespace A\\B\\C;\nclass ClassC {}\n")
	writeFile(t, fileD, "<?php\nnamespace A\\B\\D;\nclass ClassD {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fileC, fileD)

	// Rename A\B\C -> A\Bb\C (should also rename A\B\D -> A\Bb\D)
	renameNamespaceAndApply(t, fileC, float64(1), float64(14), "A\\Bb\\C")

	// Check that both files moved to the new location
	newFileC := filepath.Join(root, "src", "Bb", "C", "ClassC.php")
	newFileD := filepath.Join(root, "src", "Bb", "D", "ClassD.php")

	if _, err := os.Stat(newFileC); err != nil {
		t.Fatalf("expected moved ClassC at %s: %v", newFileC, err)
	}
	if _, err := os.Stat(newFileD); err != nil {
		t.Fatalf("expected moved ClassD at %s: %v", newFileD, err)
	}

	// Check namespace declarations
	contentC, _ := os.ReadFile(newFileC)
	if !strings.Contains(string(contentC), "namespace A\\Bb\\C;") {
		t.Fatalf("expected namespace A\\Bb\\C in ClassC, got: %s", contentC)
	}

	contentD, _ := os.ReadFile(newFileD)
	if !strings.Contains(string(contentD), "namespace A\\Bb\\D;") {
		t.Fatalf("expected namespace A\\Bb\\D in ClassD, got: %s", contentD)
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
