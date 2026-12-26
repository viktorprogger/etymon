package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func ws10Followup2PositionOnLineToken(t *testing.T, src, lineText, token string) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, lineText, 1)
	offset := strings.Index(lineText, token)
	if offset < 0 {
		t.Fatalf("line %q does not contain token %q", lineText, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	return pos
}

func ws10Followup2Rename(
	t *testing.T,
	ts *TestServer,
	path string,
	pos protocol.Position,
	newName string,
) *protocol.WorkspaceEdit {
	t.Helper()
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: newName,
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename returned nil edit")
	}
	return edit
}

// Cross-kind collision fixture: App\Foo is both a class and a function. PHP
// keeps class and function names in separate symbol tables, so renaming one
// kind must never rewrite usages of the other kind that share the same
// fully-qualified name.
const ws10Followup2CollisionClassSrc = `<?php
namespace App;
class Foo {
    public const KIND = 1;

    public static function build(): Foo {
        return new Foo();
    }
}
`

const ws10Followup2CollisionFunctionSrc = `<?php
namespace App;
function Foo(): int {
    return 1;
}
`

const ws10Followup2CollisionConsumerSrc = `<?php
namespace App;
use App\Foo;
class Consumer {
    public Foo $typed;

    public function run(): Foo {
        $created = new Foo();
        $absolute = new \App\Foo();
        $static = Foo::build();
        $kind = Foo::KIND;
        $bareCall = Foo();
        $absoluteCall = \App\Foo();
        return $created;
    }
}
`

// TestWS10Followup2ClassRenamePreservesSameNamedFunctionUsages pins the class
// direction of the cross-kind collision: renaming App\Foo the class to Bar
// updates the class declaration, class type hints, object creation and static
// accesses, but must leave the same-named function declaration and calls alone.
func TestWS10Followup2ClassRenamePreservesSameNamedFunctionUsages(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, classPath, ws10Followup2CollisionClassSrc)
	writeFile(t, functionPath, ws10Followup2CollisionFunctionSrc)
	writeFile(t, consumerPath, ws10Followup2CollisionConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup2PositionOnLineToken(t, ws10Followup2CollisionClassSrc, "class Foo {", "Foo")
	edit := ws10Followup2Rename(t, ts, classPath, pos, "Bar")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[functionPath]; len(got) != 0 {
		t.Fatalf("renaming class App\\Foo must not edit the same-named function file: %+v", got)
	}
	if got := byFile[consumerPath]; len(got) == 0 {
		t.Fatalf("renaming class App\\Foo must edit class usages in the consumer file: %+v", byFile)
	}

	applyWorkspaceEditOnDisk(t, edit)

	newClassPath := filepath.Join(ts.tmpDir, "Bar.php")
	wantClass := `<?php
namespace App;
class Bar {
    public const KIND = 1;

    public static function build(): Bar {
        return new Bar();
    }
}
`
	if got := readTestFile(t, newClassPath); got != wantClass {
		t.Fatalf("class declaration source after class rename mismatch.\nwant:\n%s\ngot:\n%s", wantClass, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup2CollisionFunctionSrc {
		t.Fatalf("same-named function declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup2CollisionFunctionSrc, got)
	}

	wantConsumer := `<?php
namespace App;
use App\Bar;
class Consumer {
    public Bar $typed;

    public function run(): Bar {
        $created = new Bar();
        $absolute = new \App\Bar();
        $static = Bar::build();
        $kind = Bar::KIND;
        $bareCall = Foo();
        $absoluteCall = \App\Foo();
        return $created;
    }
}
`
	if got := readTestFile(t, consumerPath); got != wantConsumer {
		t.Fatalf("class rename rewrote same-named function usages or missed class usages.\nwant:\n%s\ngot:\n%s",
			wantConsumer, got)
	}
}

// TestWS10Followup2FunctionRenamePreservesSameNamedClassUsages pins the
// function direction of the cross-kind collision: renaming App\Foo the
// function to renamed updates the function declaration and calls, but must not
// rewrite the same-named class import, type hints, object creation, static
// method access or class constant access.
func TestWS10Followup2FunctionRenamePreservesSameNamedClassUsages(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, classPath, ws10Followup2CollisionClassSrc)
	writeFile(t, functionPath, ws10Followup2CollisionFunctionSrc)
	writeFile(t, consumerPath, ws10Followup2CollisionConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup2PositionOnLineToken(t, ws10Followup2CollisionFunctionSrc, "function Foo(): int {", "Foo")
	edit := ws10Followup2Rename(t, ts, functionPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("renaming function App\\Foo must not edit the same-named class file: %+v", got)
	}
	if got := byFile[consumerPath]; len(got) == 0 {
		t.Fatalf("renaming function App\\Foo must edit function calls in the consumer file: %+v", byFile)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, classPath); got != ws10Followup2CollisionClassSrc {
		t.Fatalf("same-named class declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup2CollisionClassSrc, got)
	}

	wantFunction := `<?php
namespace App;
function renamed(): int {
    return 1;
}
`
	if got := readTestFile(t, functionPath); got != wantFunction {
		t.Fatalf("function declaration source after function rename mismatch.\nwant:\n%s\ngot:\n%s",
			wantFunction, got)
	}

	wantConsumer := `<?php
namespace App;
use App\Foo;
class Consumer {
    public Foo $typed;

    public function run(): Foo {
        $created = new Foo();
        $absolute = new \App\Foo();
        $static = Foo::build();
        $kind = Foo::KIND;
        $bareCall = renamed();
        $absoluteCall = \App\renamed();
        return $created;
    }
}
`
	if got := readTestFile(t, consumerPath); got != wantConsumer {
		t.Fatalf("function rename rewrote same-named class usages or missed function calls.\nwant:\n%s\ngot:\n%s",
			wantConsumer, got)
	}
}

// TestWS10Followup2GlobalFunctionAliasImportRenamesTargetKeepsAliasCall pins
// the unqualified explicit alias form: `use function helper as h;` must have
// its import target renamed to the new global function name while the alias
// call token `h()` stays untouched.
func TestWS10Followup2GlobalFunctionAliasImportRenamesTargetKeepsAliasCall(t *testing.T) {
	ts := NewTestServer(t)
	globalsPath := filepath.Join(ts.tmpDir, "Globals.php")
	callerPath := filepath.Join(ts.tmpDir, "AliasCaller.php")

	globalsSrc := `<?php
function helper(): void {}
`
	callerSrc := `<?php
namespace App;
use function helper as h;
function run(): void {
    h();
}
`
	writeFile(t, globalsPath, globalsSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, globalsPath, callerPath)

	pos := ws10Followup2PositionOnLineToken(t, globalsSrc, "function helper(): void {}", "helper")
	edit := ws10Followup2Rename(t, ts, globalsPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if len(byFile) != 2 {
		t.Fatalf("expected edits over exactly global declaration and alias caller, got %+v", byFile)
	}
	if edits := byFile[globalsPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("global declaration edits = %+v, want exactly one rename", edits)
	}
	if edits := byFile[callerPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("alias caller edits = %+v, want exactly one import-target rename and no h() edit", edits)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, globalsPath); got != `<?php
function renamed(): void {}
` {
		t.Fatalf("global declaration source after rename mismatch:\n%s", got)
	}
	wantCaller := `<?php
namespace App;
use function renamed as h;
function run(): void {
    h();
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("unqualified alias import target was not updated or alias call was corrupted.\nwant:\n%s\ngot:\n%s",
			wantCaller, got)
	}
}

// TestWS10Followup2GroupFunctionAliasImportRenamesTargetKeepsAliasCall pins
// the qualified group alias form: `use function App\{helper as h};` must have
// only the imported name renamed while the alias call `h()` stays untouched.
func TestWS10Followup2GroupFunctionAliasImportRenamesTargetKeepsAliasCall(t *testing.T) {
	ts := NewTestServer(t)
	declPath := filepath.Join(ts.tmpDir, "AppFns.php")
	callerPath := filepath.Join(ts.tmpDir, "GroupAliasCaller.php")

	declSrc := `<?php
namespace App;
function helper(): void {}
`
	callerSrc := `<?php
namespace Other;
use function App\{helper as h};
function run(): void {
    h();
}
`
	writeFile(t, declPath, declSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, declPath, callerPath)

	pos := ws10Followup2PositionOnLineToken(t, declSrc, "function helper(): void {}", "helper")
	edit := ws10Followup2Rename(t, ts, declPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if len(byFile) != 2 {
		t.Fatalf("expected edits over exactly App\\helper declaration and group caller, got %+v", byFile)
	}
	if edits := byFile[declPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("App\\helper declaration edits = %+v, want exactly one rename", edits)
	}
	if edits := byFile[callerPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("group alias caller edits = %+v, want exactly one imported-name rename and no h() edit", edits)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, declPath); got != `<?php
namespace App;
function renamed(): void {}
` {
		t.Fatalf("App\\helper declaration source after rename mismatch:\n%s", got)
	}
	wantCaller := `<?php
namespace Other;
use function App\{renamed as h};
function run(): void {
    h();
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("group alias imported name was not updated or alias call was corrupted.\nwant:\n%s\ngot:\n%s",
			wantCaller, got)
	}
}

// TestWS10Followup2UnusedUnqualifiedFunctionImportStillGetsEdit pins that a
// file containing only an unused `use function helper;` clause is still a
// rename target: the import must update even though there are no calls.
func TestWS10Followup2UnusedUnqualifiedFunctionImportStillGetsEdit(t *testing.T) {
	ts := NewTestServer(t)
	globalsPath := filepath.Join(ts.tmpDir, "Globals.php")
	callerPath := filepath.Join(ts.tmpDir, "UnusedImport.php")

	globalsSrc := `<?php
function helper(): void {}
`
	callerSrc := `<?php
namespace App;
use function helper;
function run(): void {}
`
	writeFile(t, globalsPath, globalsSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, globalsPath, callerPath)

	pos := ws10Followup2PositionOnLineToken(t, globalsSrc, "function helper(): void {}", "helper")
	edit := ws10Followup2Rename(t, ts, globalsPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if edits := byFile[globalsPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("global declaration edits = %+v, want exactly one rename", edits)
	}
	callerEdits := byFile[callerPath]
	if len(callerEdits) != 1 || callerEdits[0].NewText != "renamed" {
		t.Fatalf("unused import caller edits = %+v, want exactly one import rename", callerEdits)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, globalsPath); got != `<?php
function renamed(): void {}
` {
		t.Fatalf("global declaration source after rename mismatch:\n%s", got)
	}
	wantCaller := `<?php
namespace App;
use function renamed;
function run(): void {}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("unused unqualified import was not updated.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
}
