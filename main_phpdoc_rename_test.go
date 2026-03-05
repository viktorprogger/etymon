package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestMoveClass_Positive_PhpdocOnlyReference_UpdatesUseAndDoc(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected updated use import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc to keep short name Foo, got: %q", got)
	}
}

func TestMoveClass_Positive_ShortReferenceOnlyUseUpdated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction f(): string { return Foo::class; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	want := "<?php\nnamespace App;\nuse App2\\Foo;\nfunction f(): string { return Foo::class; }\n"
	if got != want {
		t.Fatalf("unexpected consumer content.\nwant:\n%q\ngot:\n%q", want, got)
	}
}

func TestMoveClass_Positive_PhpdocAdditionalTags_TriggerUseInsertion(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @return Foo */\n"+
		"/** @throws Foo */\n"+
		"/** @property Foo $p */\n"+
		"function f(): void {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for phpdoc-only references, got: %q", got)
	}
	for _, want := range []string{"@return Foo", "@throws Foo", "@property Foo"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q preserved, got: %q", want, got)
		}
	}
}

func TestMoveClass_Positive_PhpdocGenericsAndTemplate_TriggerUseInsertion(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	ifacePath := filepath.Join(root, "src", "FooInterface.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo implements FooInterface {}\n")
	writeFile(t, ifacePath, "<?php\nnamespace App;\ninterface FooInterface {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @param array<int, Foo> $a */\n"+
		"/** @param class-string<Foo> $b */\n"+
		"/** @template T of FooInterface */\n"+
		"/** @param T $c */\n"+
		"function f($a, $b, $c): void {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, ifacePath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for phpdoc generic Foo refs, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocInlineSee_TriggersUseInsertion(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** {@see Foo} */\nfunction f(): void {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for inline see, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocInlineUses_TriggersUseInsertion(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** {@uses Foo} */\nfunction f(): void {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for inline uses, got: %q", got)
	}
}

func TestMoveClass_Positive_MixedCodeAndPhpdocShort_ImportIsNotDuplicated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @param Foo $a */\n"+
		"function f(Foo $a): Foo { return $a; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if strings.Count(got, "use App2\\Foo;") != 1 {
		t.Fatalf("expected exactly 1 import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc short name preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_GroupUse_BaseBeforeBraces_IsUpdated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo\\{Foo};\nfunction f(Foo $a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\{Foo};") {
		t.Fatalf("expected updated group-use base, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocOnlyReference_DoesNotDuplicateUse(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App2\\Foo;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if strings.Count(got, "use App2\\Foo;") != 1 {
		t.Fatalf("expected no duplicate import, got: %q", got)
	}
}

func TestMoveClass_Positive_ShortNameConflict_AddsAutoAlias(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/","Other\\":"other/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	otherFooPath := filepath.Join(root, "other", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, otherFooPath, "<?php\nnamespace Other;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse Other\\Foo;\n/** @param \\App\\Foo $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, otherFooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo as FooAlias;") {
		t.Fatalf("expected auto-alias import, got: %q", got)
	}
	if !strings.Contains(got, "@param FooAlias") {
		t.Fatalf("expected phpdoc updated to alias type, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocOnlyReference_AddsMissingUse(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected new import added for phpdoc reference, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc to keep short name Foo, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocFullyQualified_Updated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** @var \\App\\Foo $a */\n$a = null;\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "@var \\App2\\Foo") {
		t.Fatalf("expected phpdoc fully-qualified reference updated, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocUnionAndArray_Updated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	otherPath := filepath.Join(root, "src", "Other.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, otherPath, "<?php\nnamespace App;\nclass Other {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\nuse App\\Other;\n/** @param Foo|Other[] $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, otherPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected updated import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo|Other[]") {
		t.Fatalf("expected union/array doc type preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocReference_PreservesExplicitAlias(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo as X;\n/** @param X $a */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo as X;") {
		t.Fatalf("expected updated aliased import, got: %q", got)
	}
	if !strings.Contains(got, "@param X") {
		t.Fatalf("expected phpdoc alias reference preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocKeepsUseNotRemovedAsUnused(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @var Foo $a */\n$a = null;\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "/** @var Foo") {
		t.Fatalf("expected phpdoc still present, got: %q", got)
	}
	if !strings.Contains(got, "use App\\Foo;") {
		t.Fatalf("expected import preserved on no-op move, got: %q", got)
	}
}

func TestRenameClass_Positive_RenamesPhpdocReferences(t *testing.T) {
	tmp := t.TempDir()
	workspaceRoot = tmp

	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** @return Foo */\nfunction f() {}\n/** @var \\A\\Foo $x */\n$x = null;\n")

	idx := startIndexerForRoot(t, tmp)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := rename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use A\\Bar;") {
		t.Fatalf("expected use updated, got: %q", got)
	}
	if !strings.Contains(got, "@return Bar") {
		t.Fatalf("expected phpdoc short name updated, got: %q", got)
	}
	if !strings.Contains(got, "@var \\A\\Bar") {
		t.Fatalf("expected phpdoc fully qualified updated, got: %q", got)
	}
}

func TestRenameClass_Positive_PhpdocTypeShapes_AreUpdated(t *testing.T) {
	tmp := t.TempDir()
	workspaceRoot = tmp

	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** @param ?Foo $a */\n/** @param Foo[] $b */\n/** @param array<Foo> $c */\n/** @param class-string<Foo> $d */\n/** @param (Foo|int)[] $e */\n/** @param Foo&\\A\\Foo $f */\nfunction f($a, $b, $c, $d, $e, $f) {}\n")

	idx := startIndexerForRoot(t, tmp)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := rename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"use A\\Bar;",
		"@param ?Bar",
		"@param Bar[]",
		"@param array<Bar>",
		"@param class-string<Bar>",
		"@param (Bar|int)[]",
		"@param Bar&\\A\\Bar",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestRenameClass_Negative_PhpdocPlainText_NotRenamed(t *testing.T) {
	tmp := t.TempDir()
	workspaceRoot = tmp

	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** This mentions Foo but is not a type: Foo. */\nfunction f() {}\n")

	idx := startIndexerForRoot(t, tmp)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := rename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "This mentions Foo but is not a type") {
		t.Fatalf("expected doc text still present, got: %q", got)
	}
	if !strings.Contains(got, "not a type: Foo") {
		t.Fatalf("expected plain text Foo to remain, got: %q", got)
	}
	if strings.Contains(got, "not a type: Bar") {
		t.Fatalf("did not expect plain text Foo to be renamed to Bar, got: %q", got)
	}
}

func TestRenameClass_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	tmp := t.TempDir()
	workspaceRoot = tmp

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

	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")

	var docLines []string
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\A\\Foo */")
	}
	writeFile(t, usePath, "<?php\nnamespace B;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startIndexerForRoot(t, tmp)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}
	wsEdit, err := rename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	for _, tag := range tags {
		want := tag + " \\A\\Bar"
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestMoveClass_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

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

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	var docLines []string
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\App\\Foo */")
	}
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	for _, tag := range tags {
		want := tag + " \\App2\\Foo"
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestRenameNamespace_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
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
	var docLines []string
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\App\\Foo\\Foo */")
	}
	writeFile(t, consumer, "<?php\nnamespace App;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, defOld, consumer)

	renameNamespaceAndApply(t, defOld, float64(1), float64(14), "App\\Bar")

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
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\Foo;\n/** @param Foo $a */\n/** @var \\App\\Foo\\Foo $b */\nfunction f($a) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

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
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\{Foo, Foo as FooAlias};\nfunction f(Foo $a): FooAlias { return $a; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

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
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\{Foo\\Foo, Foo\\Foo as FooAlias};\nfunction f(\\App\\Foo\\Foo $a): FooAlias { return $a; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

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
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\Foo\\{\n    Foo,\n    Foo as FooAlias,\n};\nfunction f(Foo $a): FooAlias { return $a; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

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
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooOld := filepath.Join(root, "src", "Foo", "Foo.php")
	consumer := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooOld, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumer, "<?php\nnamespace App;\nuse App\\{\n    Foo\\Foo,\n    Foo\\Foo as FooAlias,\n};\nfunction f(\\App\\Foo\\Foo $a): FooAlias { return $a; }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooOld, consumer)

	renameNamespaceAndApply(t, fooOld, float64(1), float64(14), "App\\Bar")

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
