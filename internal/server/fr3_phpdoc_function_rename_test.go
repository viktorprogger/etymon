package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestFR3ClassRenameDoesNotEditFunctionPhpDocLinks(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")
	blockPath := filepath.Join(ts.tmpDir, "FunctionLinks.php")

	classSrc := `<?php
namespace App;
class Foo {}
`
	consumerSrc := `<?php
namespace App;
/** @param Foo $value */
/** {@see \App\Foo()} */
function consume(Foo $value): void {}
`
	blockSrc := `<?php
namespace App;
/** @see \App\Foo() */
`

	writeFile(t, classPath, classSrc)
	writeFile(t, consumerPath, consumerSrc)
	writeFile(t, blockPath, blockSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, consumerPath, blockPath)

	pos := positionOf(t, classSrc, "class Foo {}", 1)
	pos.Character += uint32(len("class ")) //nolint:gosec // ASCII fixture
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(classPath)},
			Position:     pos,
		},
		NewName: "Bar",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename returned nil edit")
	}
	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[blockPath]); got != 0 {
		t.Fatalf("class rename edited function PHPDoc link: %+v", byFile[blockPath])
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantClass := `<?php
namespace App;
class Bar {}
`
	wantConsumer := `<?php
namespace App;
/** @param Bar $value */
/** {@see \App\Foo()} */
function consume(Bar $value): void {}
`
	if got := readTestFile(t, filepath.Join(ts.tmpDir, "Bar.php")); got != wantClass {
		t.Fatalf("class fixture = %q, want %q", got, wantClass)
	}
	if got := readTestFile(t, consumerPath); got != wantConsumer {
		t.Fatalf("class consumer = %q, want %q", got, wantConsumer)
	}
	if got := readTestFile(t, blockPath); got != blockSrc {
		t.Fatalf("function link file = %q, want unchanged %q", got, blockSrc)
	}
}

func TestFR3GlobalFunctionRenameUpdatesNamespacedPhpDocFallback(t *testing.T) {
	ts := NewTestServer(t)
	globalPath := filepath.Join(ts.tmpDir, "Global.php")
	blockPath := filepath.Join(ts.tmpDir, "NamespacedPhpDoc.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	globalSrc := `<?php
function helper(): void {}
`
	blockSrc := `<?php
namespace App;
/** @see helper() */
`
	callerSrc := `<?php
namespace App;
function run(): void { \helper(); }
`

	writeFile(t, globalPath, globalSrc)
	writeFile(t, blockPath, blockSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, globalPath, blockPath, callerPath)

	pos := positionOf(t, globalSrc, "function helper(): void {}", 1)
	pos.Character += uint32(len("function ")) //nolint:gosec // ASCII fixture
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(globalPath)},
			Position:     pos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename returned nil edit")
	}
	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[blockPath]); got != 1 {
		t.Fatalf("global fallback PHPDoc edits = %+v, want one helper link edit", byFile[blockPath])
	}
	if got := len(byFile[callerPath]); got != 1 {
		t.Fatalf("global qualified call edits = %+v, want one edit", byFile[callerPath])
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantGlobal := `<?php
function renamed(): void {}
`
	wantBlock := `<?php
namespace App;
/** @see renamed() */
`
	wantCaller := `<?php
namespace App;
function run(): void { \renamed(); }
`
	if got := readTestFile(t, globalPath); got != wantGlobal {
		t.Fatalf("global declaration = %q, want %q", got, wantGlobal)
	}
	if got := readTestFile(t, blockPath); got != wantBlock {
		t.Fatalf("fallback PHPDoc file = %q, want %q", got, wantBlock)
	}
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("global qualified caller = %q, want %q", got, wantCaller)
	}
}

func TestFR3FunctionRenameUpdatesOnlyFunctionPhpDocLinksIncludingBlockOnlyFile(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")
	blockPath := filepath.Join(ts.tmpDir, "PhpDoc.php")

	classSrc := `<?php
namespace App;
class Foo {}
`
	functionSrc := `<?php
namespace App;
function Foo(): int { return 1; }
`
	consumerSrc := `<?php
namespace App;
/**
 * @param Foo $value
 * @return Foo
 * @var Foo $typed
 * @extends Foo
 * @see Foo
 * @see Foo()
 * @see \App\Foo
 */
function consume(Foo $value): Foo {
    Foo();
    return $value;
}
`
	blockSrc := `/**
 * @see \App\Foo
 * @uses \App\Foo()
 * @link \App\Foo
 */`

	writeFile(t, classPath, classSrc)
	writeFile(t, functionPath, functionSrc)
	writeFile(t, consumerPath, consumerSrc)
	writeFile(t, blockPath, blockSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath, blockPath)

	pos := positionOf(t, functionSrc, "function Foo(): int { return 1; }", 1)
	pos.Character += uint32(len("function ")) //nolint:gosec // ASCII fixture
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(functionPath)},
			Position:     pos,
		},
		NewName: "Bar",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename returned nil edit")
	}
	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[classPath]); got != 0 {
		t.Fatalf("same-named class edits = %+v, want none", byFile[classPath])
	}
	if got := len(byFile[functionPath]); got != 1 {
		t.Fatalf("function edits = %+v, want declaration only", byFile[functionPath])
	}
	if got := len(byFile[consumerPath]); got != 3 {
		t.Fatalf("consumer edits = %+v, want call and two qualified function links", byFile[consumerPath])
	}
	if got := len(byFile[blockPath]); got != 3 {
		t.Fatalf("block-only PHPDoc edits = %+v, want three function links", byFile[blockPath])
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantFunction := `<?php
namespace App;
function Bar(): int { return 1; }
`
	wantConsumer := `<?php
namespace App;
/**
 * @param Foo $value
 * @return Foo
 * @var Foo $typed
 * @extends Foo
 * @see Foo
 * @see Bar()
 * @see \App\Bar
 */
function consume(Foo $value): Foo {
    Bar();
    return $value;
}
`
	wantBlock := `/**
 * @see \App\Bar
 * @uses \App\Bar()
 * @link \App\Bar
 */`
	if got := readTestFile(t, classPath); got != classSrc {
		t.Fatalf("class fixture changed during function rename:\n%s", got)
	}
	if got := readTestFile(t, functionPath); got != wantFunction {
		t.Fatalf("function fixture = %q, want %q", got, wantFunction)
	}
	if got := readTestFile(t, consumerPath); got != wantConsumer {
		t.Fatalf("consumer fixture = %q, want %q", got, wantConsumer)
	}
	if got := readTestFile(t, blockPath); got != wantBlock {
		t.Fatalf("block-only PHPDoc fixture = %q, want %q", got, wantBlock)
	}
}
