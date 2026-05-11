package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestRenameNamespace_MixedHierarchy_MovesOnlyPSR4AndKeepsProblematicDirs(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	goodAppOld := filepath.Join(root, "src", "Foo", "Application", "ClassA.php")
	goodInfraOld := filepath.Join(root, "src", "Foo", "Infrastructure", "Persistence", "ClassB.php")
	badNonPsr4Old := filepath.Join(root, "src", "Foo", "BadNonPsr4", "Weird.php")
	badSyntaxOld := filepath.Join(root, "src", "Foo", "Broken", "Broken.php")
	badMultiNsOld := filepath.Join(root, "src", "Foo", "Multi", "Multi.php")
	goodInBadNonPsr4Old := filepath.Join(root, "src", "Foo", "BadNonPsr4", "Ok1.php")
	goodInBrokenOld := filepath.Join(root, "src", "Foo", "Broken", "Ok2.php")
	goodInMultiOld := filepath.Join(root, "src", "Foo", "Multi", "Ok3.php")

	writeFile(t, goodAppOld, "<?php\nnamespace App\\Foo\\Application;\nclass ClassA {}\n")
	writeFile(t, goodInfraOld, "<?php\nnamespace App\\Foo\\Infrastructure\\Persistence;\nclass ClassB {}\n")
	writeFile(t, badNonPsr4Old, "<?php\nnamespace App\\Foo\\Bad;\nclass Weird {}\n")
	writeFile(t, badSyntaxOld, "<?php\nnamespace \\nclass Broken {}\n")
	writeFile(t, badMultiNsOld, "<?php\nnamespace App\\Foo\\Multi { class A {} }\nnamespace App\\Foo\\Multi2 { class B {} }\n")
	writeFile(t, goodInBadNonPsr4Old, "<?php\nnamespace App\\Foo\\BadNonPsr4;\nclass Ok1 {}\n")
	writeFile(t, goodInBrokenOld, "<?php\nnamespace App\\Foo\\Broken;\nclass Ok2 {}\n")
	writeFile(t, goodInMultiOld, "<?php\nnamespace App\\Foo\\Multi;\nclass Ok3 {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, goodAppOld, goodInfraOld, badNonPsr4Old, badSyntaxOld, badMultiNsOld, goodInBadNonPsr4Old, goodInBrokenOld, goodInMultiOld)

	renameNamespaceAndApply(t, ts, goodAppOld, float64(1), float64(14), "App\\Bar\\Application")

	goodAppNew := filepath.Join(root, "src", "Bar", "Application", "ClassA.php")
	goodInfraNew := filepath.Join(root, "src", "Bar", "Infrastructure", "Persistence", "ClassB.php")
	goodInBadNonPsr4New := filepath.Join(root, "src", "Bar", "BadNonPsr4", "Ok1.php")
	goodInBrokenNew := filepath.Join(root, "src", "Bar", "Broken", "Ok2.php")
	goodInMultiNew := filepath.Join(root, "src", "Bar", "Multi", "Ok3.php")

	if _, err := os.Stat(goodAppNew); err != nil {
		t.Fatalf("expected moved file at %s: %v", goodAppNew, err)
	}
	if _, err := os.Stat(goodInfraNew); err != nil {
		t.Fatalf("expected moved file at %s: %v", goodInfraNew, err)
	}
	if _, err := os.Stat(goodAppOld); err == nil {
		t.Fatalf("expected old path to not exist: %s", goodAppOld)
	}
	if _, err := os.Stat(goodInfraOld); err == nil {
		t.Fatalf("expected old path to not exist: %s", goodInfraOld)
	}
	if _, err := os.Stat(goodInBadNonPsr4New); err != nil {
		t.Fatalf("expected moved file at %s: %v", goodInBadNonPsr4New, err)
	}
	if _, err := os.Stat(goodInBrokenNew); err != nil {
		t.Fatalf("expected moved file at %s: %v", goodInBrokenNew, err)
	}
	if _, err := os.Stat(goodInMultiNew); err != nil {
		t.Fatalf("expected moved file at %s: %v", goodInMultiNew, err)
	}
	if _, err := os.Stat(goodInBadNonPsr4Old); err == nil {
		t.Fatalf("expected old path to not exist: %s", goodInBadNonPsr4Old)
	}
	if _, err := os.Stat(goodInBrokenOld); err == nil {
		t.Fatalf("expected old path to not exist: %s", goodInBrokenOld)
	}
	if _, err := os.Stat(goodInMultiOld); err == nil {
		t.Fatalf("expected old path to not exist: %s", goodInMultiOld)
	}

	if _, err := os.Stat(badNonPsr4Old); err != nil {
		t.Fatalf("expected non-psr4 file to remain: %v", err)
	}
	if _, err := os.Stat(badSyntaxOld); err != nil {
		t.Fatalf("expected syntax-error file to remain: %v", err)
	}
	if _, err := os.Stat(badMultiNsOld); err != nil {
		t.Fatalf("expected multi-namespace file to remain: %v", err)
	}

	if _, err := os.Stat(filepath.Dir(badNonPsr4Old)); err != nil {
		t.Fatalf("expected problematic dir to remain: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(badSyntaxOld)); err != nil {
		t.Fatalf("expected problematic dir to remain: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(badMultiNsOld)); err != nil {
		t.Fatalf("expected problematic dir to remain: %v", err)
	}
}

func TestRenameNamespace_Positive_TargetDirAlreadyExists_DeletesOldEmptyDirs(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Foo", "A", "ClassA.php")
	writeFile(t, oldPath, "<?php\nnamespace App\\Foo\\A;\nclass ClassA {}\n")

	preExistingTarget := filepath.Join(root, "src", "Bar")
	if err := os.MkdirAll(preExistingTarget, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeFile(t, filepath.Join(preExistingTarget, "Keep.php"), "<?php\nnamespace App\\Bar;\nclass Keep {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, oldPath, filepath.Join(preExistingTarget, "Keep.php"))

	renameNamespaceAndApply(t, ts, oldPath, float64(1), float64(14), "App\\Bar\\A")

	newPath := filepath.Join(root, "src", "Bar", "A", "ClassA.php")
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("expected moved file at %s: %v", newPath, err)
	}
	if _, err := os.Stat(oldPath); err == nil {
		t.Fatalf("expected old path to not exist: %s", oldPath)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "Foo")); err == nil {
		t.Fatalf("expected old root dir to be deleted: %s", filepath.Join(root, "src", "Foo"))
	}
	if _, err := os.Stat(filepath.Join(preExistingTarget, "Keep.php")); err != nil {
		t.Fatalf("expected pre-existing file to remain: %v", err)
	}
}

func TestRenameNamespace_Positive_UpdatesUseFunctionAndConst(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	defOld := filepath.Join(root, "src", "Foo", "Bar.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, defOld, "<?php\nnamespace App\\Foo;\nfunction f() {}\nconst C = 1;\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse function App\\Foo\\f;\nuse const App\\Foo\\C;\n$f = f();\n$x = C;\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defOld, consumer)

	renameNamespaceAndApply(t, ts, defOld, float64(1), float64(14), "App\\Bar")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	barOld := filepath.Join(root, "src", "FooBar", "Z.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, barOld, "<?php\nnamespace App\\FooBar;\nclass Z {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\FooBar\\Z;\n$x = new Z();\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, barOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"A\\":"src/"}}}`)

	classOld := filepath.Join(root, "src", "B", "C", "K.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, classOld, "<?php\nnamespace A\\B\\C;\nclass K {}\n")
	writeFile(t, consumer, "<?php\nnamespace A;\nuse A\\B\\C\\K;\n$x = new K();\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classOld, consumer)

	// Rename A\B\C -> A\X\C (B changed in the middle)
	renameNamespaceAndApply(t, ts, classOld, float64(1), float64(14), "A\\X\\C")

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
	content := []byte(`<?php

namespace Test\OldNamespace;

class TestClass
{
    public function test(): void
    {
        // Some code
    }
}`)

	// Test position on namespace
	namespace, err := GetNamespaceAtPositionFromContent(content, 2, 10)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if namespace != "Test\\OldNamespace" {
		t.Fatalf("Expected 'Test\\OldNamespace', got: '%s'", namespace)
	}

	// Test position on namespace name
	namespace, err = GetNamespaceAtPositionFromContent(content, 2, 20)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if namespace != "Test\\OldNamespace" {
		t.Fatalf("Expected 'Test\\OldNamespace', got: '%s'", namespace)
	}

	// Test position not on namespace
	_, err = GetNamespaceAtPositionFromContent(content, 4, 5)
	if err == nil {
		t.Fatal("Expected error for position not on namespace")
	}
}

func TestRenameNamespace_Positive_MovesPSR4FilesAndUpdatesDeclarationsAndUsages(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	bazOld := filepath.Join(root, "src", "Foo", "Baz.php")
	quxOld := filepath.Join(root, "src", "Foo", "Qux.php")
	consumer := filepath.Join(root, "src", "Other", "Consumer.php")
	wrong := filepath.Join(root, "other", "Wrong.php")

	writeFile(t, bazOld, "<?php\nnamespace App\\Foo;\nclass Baz {}\n")
	writeFile(t, quxOld, "<?php\nnamespace App\\Foo;\nuse App\\Foo\\Baz;\nclass Qux { public function f(Baz $b): Baz { return new Baz(); } }\n")
	writeFile(t, consumer, "<?php\nnamespace App\\Other;\nuse App\\Foo\\Baz;\nclass Consumer { public function f(\\App\\Foo\\Baz $b): Baz { return new Baz(); } }\n")
	writeFile(t, wrong, "<?php\nnamespace App\\Foo;\nclass Wrong {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, bazOld, quxOld, consumer, wrong)

	renameNamespaceAndApply(t, ts, bazOld, float64(2), float64(6), "App\\Foo1\\Bar")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"A\\":"src/"}}}`)

	fileC := filepath.Join(root, "src", "B", "C", "ClassC.php")
	fileD := filepath.Join(root, "src", "B", "D", "ClassD.php")

	writeFile(t, fileC, "<?php\nnamespace A\\B\\C;\nclass ClassC {}\n")
	writeFile(t, fileD, "<?php\nnamespace A\\B\\D;\nclass ClassD {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fileC, fileD)

	renameNamespaceAndApply(t, ts, fileC, float64(1), float64(14), "A\\Bb\\C")

	newFileC := filepath.Join(root, "src", "Bb", "C", "ClassC.php")
	newFileD := filepath.Join(root, "src", "Bb", "D", "ClassD.php")

	if _, err := os.Stat(newFileC); err != nil {
		t.Fatalf("expected moved ClassC at %s: %v", newFileC, err)
	}
	if _, err := os.Stat(newFileD); err != nil {
		t.Fatalf("expected moved ClassD at %s: %v", newFileD, err)
	}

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	p := filepath.Join(root, "src", "Foo.php")
	writeFile(t, p, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, p)

	params := &protocol.ExecuteCommandParams{
		Command:   RenameNamespaceCommand,
		Arguments: []any{util.PathToURI(p), float64(2), float64(6), ""},
	}
	resAny, err := ts.executeRenameNamespace(nil, params)
	if err != nil {
		t.Fatalf("executeRenameNamespace: %v", err)
	}
	if resAny != nil {
		t.Fatalf("expected nil")
	}
}

func TestTextDocumentRename_Positive_OnNamespaceDeclaration_RenamesNamespace(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	bazOld := filepath.Join(root, "src", "Foo", "Baz.php")
	writeFile(t, bazOld, "<?php\nnamespace App\\Foo;\nclass Baz {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, bazOld)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(bazOld)},
			Position:     protocol.Position{Line: 1, Character: 15},
		},
		NewName: "App\\Foo1\\Bar",
	}

	wsEdit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("HandleRename: %v", err)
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

func TestRenameNamespace_Negative_MultiNamespaceFile_IsNotTouched(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	trigger := filepath.Join(root, "src", "Foo", "Trigger.php")
	multi := filepath.Join(root, "src", "Foo", "Multi.php")

	writeFile(t, trigger, "<?php\nnamespace App\\Foo;\nclass Trigger {}\n")
	writeFile(t, multi, "<?php\nnamespace App\\Foo { class A {} }\nnamespace App\\Foo\\Other { class B {} }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, trigger, multi)

	original, err := os.ReadFile(multi)
	if err != nil {
		t.Fatalf("read multi: %v", err)
	}

	renameNamespaceAndApply(t, ts, trigger, float64(1), float64(14), "App\\Bar")

	if _, err := os.Stat(multi); err != nil {
		t.Fatalf("expected multi-namespace file to remain at %s: %v", multi, err)
	}

	after, err := os.ReadFile(multi)
	if err != nil {
		t.Fatalf("read multi after: %v", err)
	}
	if string(after) != string(original) {
		t.Fatalf("expected multi-namespace file content unchanged, got: %q", string(after))
	}
	if strings.Contains(string(after), "App\\Bar") {
		t.Fatalf("did not expect multi-namespace file to be rewritten, got: %q", string(after))
	}
}

func TestRenameNamespace_Positive_RemovesRedundantUseWhenSameNamespaceAfterMove(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldA := filepath.Join(root, "src", "Foo", "A.php")
	barB := filepath.Join(root, "src", "Bar", "B.php")

	writeFile(t, barB, "<?php\nnamespace App\\Bar;\nclass B {}\n")
	writeFile(t, oldA, "<?php\nnamespace App\\Foo;\nuse App\\Bar\\B;\nclass A { public function f(): B { return new B(); } }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, oldA, barB)

	renameNamespaceAndApply(t, ts, oldA, float64(1), float64(14), "App\\Bar")

	newA := filepath.Join(root, "src", "Bar", "A.php")
	if _, err := os.Stat(newA); err != nil {
		t.Fatalf("expected moved A at %s: %v", newA, err)
	}
	if _, err := os.Stat(oldA); err == nil {
		t.Fatalf("expected old A path to not exist")
	}

	b, err := os.ReadFile(newA)
	if err != nil {
		t.Fatalf("read new A: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "namespace App\\Bar;") {
		t.Fatalf("expected namespace updated, got: %q", got)
	}
	if strings.Contains(got, "use App\\Bar\\B") {
		t.Fatalf("expected redundant use removed (same namespace), got: %q", got)
	}
	if !strings.Contains(got, "new B()") {
		t.Fatalf("expected short usage to remain, got: %q", got)
	}
}

func TestRenameNamespace_Positive_AddsUseForClassInUntouchedMultiNamespaceFile(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	multi := filepath.Join(root, "src", "Foo", "Multi.php")
	consumerOld := filepath.Join(root, "src", "Foo", "Consumer.php")

	writeFile(t, multi, "<?php\nnamespace App\\Foo { class Dep {} }\nnamespace App\\Foo\\Other { class X {} }\n")
	writeFile(t, consumerOld, "<?php\nnamespace App\\Foo;\nclass Consumer { public function f(): Dep { return new Dep(); } }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, multi, consumerOld)

	renameNamespaceAndApply(t, ts, consumerOld, float64(1), float64(14), "App\\Bar")

	consumerNew := filepath.Join(root, "src", "Bar", "Consumer.php")
	if _, err := os.Stat(consumerNew); err != nil {
		t.Fatalf("expected moved consumer at %s: %v", consumerNew, err)
	}
	if _, err := os.Stat(consumerOld); err == nil {
		t.Fatalf("expected old consumer path to not exist")
	}

	if _, err := os.Stat(multi); err != nil {
		t.Fatalf("expected multi-namespace file to remain at %s: %v", multi, err)
	}
	multiContent, _ := os.ReadFile(multi)
	if strings.Contains(string(multiContent), "App\\Bar") {
		t.Fatalf("did not expect multi file to be rewritten, got: %q", string(multiContent))
	}

	b, err := os.ReadFile(consumerNew)
	if err != nil {
		t.Fatalf("read consumer new: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "namespace App\\Bar;") {
		t.Fatalf("expected consumer namespace updated, got: %q", got)
	}
	if !strings.Contains(got, "use App\\Foo\\Dep;") {
		t.Fatalf("expected use to be added for Dep from untouched file, got: %q", got)
	}
	if !strings.Contains(got, "new Dep()") {
		t.Fatalf("expected short usage Dep to remain, got: %q", got)
	}
}

func TestRenameNamespace_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	tags := []string{
		"@extends",
		"@implements",
		"@template",
		"@template-extends",
		"@template-implements",
		"@phpstan-extends",
		"@phpstan-implements",
		"@phpstan-template",
		"@psalm-template",
		"@psalm-extends",
		"@psalm-implements",
	}

	defOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, defOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	docLines := make([]string, 0, len(tags))
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\App\\Foo\\Foo */")
	}
	writeFile(t, consumer, "<?php\nnamespace App;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defOld, consumer)

	renameNamespaceAndApply(t, ts, defOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	for _, tag := range tags {
		want := tag + " \\App\\Bar\\Foo"
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestRenameNamespace_Positive_RenamesPhpdocReferencesAndUses(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\Foo;\n/** @param Foo $a */\n/** @var \\App\\Foo\\Foo $b */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App\\Bar\\Foo;") {
		t.Fatalf("expected updated import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected short phpdoc type preserved, got: %q", got)
	}
	if !strings.Contains(got, "@var \\App\\Bar\\Foo") {
		t.Fatalf("expected fully qualified phpdoc updated, got: %q", got)
	}
}

func TestRenameNamespace_Positive_GroupUse_SingleLine_BaseBeforeBraces(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\{Foo, Foo as FooAlias};\nfunction f(Foo $a): FooAlias { return $a; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App\\Bar\\{Foo, Foo as FooAlias};") {
		t.Fatalf("expected group-use base updated, got: %q", got)
	}
}

func TestRenameNamespace_Positive_GroupUse_SingleLine_NamespaceInsideBraces(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\{Foo\\Foo, Foo\\Foo as FooAlias};\nfunction f(\\App\\Foo\\Foo $a): FooAlias { return $a; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App\\{Bar\\Foo, Bar\\Foo as FooAlias};") {
		t.Fatalf("expected group-use inner namespace updated, got: %q", got)
	}
	if !strings.Contains(got, "\\App\\Bar\\Foo") {
		t.Fatalf("expected fully-qualified usage updated, got: %q", got)
	}
}

func TestRenameNamespace_Positive_GroupUse_MultiLine_BaseBeforeBraces(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\{\n    Foo,\n    Foo as FooAlias,\n};\nfunction f(Foo $a): FooAlias { return $a; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App\\Bar\\{") {
		t.Fatalf("expected group-use base updated, got: %q", got)
	}
}

func TestRenameNamespace_Positive_GroupUse_MultiLine_NamespaceInsideBraces(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\{\n    Foo\\Foo,\n    Foo\\Foo as FooAlias,\n};\nfunction f(\\App\\Foo\\Foo $a): FooAlias { return $a; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, ts, fooOld, float64(1), float64(14), "App\\Bar")

	b, err := os.ReadFile(consumer)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App\\{\n    Bar\\Foo") {
		t.Fatalf("expected group-use inner namespace updated, got: %q", got)
	}
	if !strings.Contains(got, "\\App\\Bar\\Foo") {
		t.Fatalf("expected fully-qualified usage updated, got: %q", got)
	}
}
