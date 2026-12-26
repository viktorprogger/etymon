package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func ws10Followup3PositionOnLineToken(t *testing.T, src, lineText, token string) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, lineText, 1)
	offset := strings.Index(lineText, token)
	if offset < 0 {
		t.Fatalf("line %q does not contain token %q", lineText, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	return pos
}

func ws10Followup3Rename(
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

// Cross-kind fixture with a `use const` import: App\Foo is both a class and a
// function, and the consumer imports the same-named constant App\Foo. PHP
// keeps class, function, and constant names in separate symbol tables, so
// renaming either the class or the function must leave `use const App\Foo;`
// untouched while still renaming the selected kind's declaration and usages.
const ws10Followup3ConstClassSrc = `<?php
namespace App;
class Foo {
    public static function build(): Foo {
        return new Foo();
    }
}
`

const ws10Followup3ConstClassWant = `<?php
namespace App;
class Bar {
    public static function build(): Bar {
        return new Bar();
    }
}
`

const ws10Followup3ConstFunctionSrc = `<?php
namespace App;
function Foo(): int {
    return 1;
}
`

const ws10Followup3ConstFunctionWant = `<?php
namespace App;
function renamed(): int {
    return 1;
}
`

const ws10Followup3SimpleConstConsumerSrc = `<?php
namespace Other;
use const App\Foo;
class SimpleConstConsumer {
    public function run(): \App\Foo {
        $created = new \App\Foo();
        \App\Foo::build();
        $value = \App\Foo();
        return $created;
    }
}
`

const ws10Followup3SimpleConstConsumerWantClassRename = `<?php
namespace Other;
use const App\Foo;
class SimpleConstConsumer {
    public function run(): \App\Bar {
        $created = new \App\Bar();
        \App\Bar::build();
        $value = \App\Foo();
        return $created;
    }
}
`

const ws10Followup3SimpleConstConsumerWantFunctionRename = `<?php
namespace Other;
use const App\Foo;
class SimpleConstConsumer {
    public function run(): \App\Foo {
        $created = new \App\Foo();
        \App\Foo::build();
        $value = \App\renamed();
        return $created;
    }
}
`

const ws10Followup3GroupConstConsumerSrc = `<?php
namespace Other;
use const App\{Foo};
class GroupConstConsumer {
    public function run(): \App\Foo {
        $created = new \App\Foo();
        \App\Foo::build();
        $value = \App\Foo();
        return $created;
    }
}
`

const ws10Followup3GroupConstConsumerWantClassRename = `<?php
namespace Other;
use const App\{Foo};
class GroupConstConsumer {
    public function run(): \App\Bar {
        $created = new \App\Bar();
        \App\Bar::build();
        $value = \App\Foo();
        return $created;
    }
}
`

const ws10Followup3GroupConstConsumerWantFunctionRename = `<?php
namespace Other;
use const App\{Foo};
class GroupConstConsumer {
    public function run(): \App\Foo {
        $created = new \App\Foo();
        \App\Foo::build();
        $value = \App\renamed();
        return $created;
    }
}
`

// TestWS10Followup3ClassRenamePreservesSimpleUseConstImport pins the class
// direction of the `use const` cross-kind isolation: renaming class App\Foo to
// Bar updates class usages but must not rewrite `use const App\Foo;` or the
// same-named function call.
func TestWS10Followup3ClassRenamePreservesSimpleUseConstImport(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "SimpleConstConsumer.php")

	writeFile(t, classPath, ws10Followup3ConstClassSrc)
	writeFile(t, functionPath, ws10Followup3ConstFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3SimpleConstConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3ConstClassSrc, "class Foo {", "Foo")
	edit := ws10Followup3Rename(t, ts, classPath, pos, "Bar")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[functionPath]; len(got) != 0 {
		t.Fatalf("renaming class App\\Foo must not edit the same-named function file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	newClassPath := filepath.Join(ts.tmpDir, "Bar.php")
	if got := readTestFile(t, newClassPath); got != ws10Followup3ConstClassWant {
		t.Fatalf("class declaration source after class rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstClassWant, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3ConstFunctionSrc {
		t.Fatalf("same-named function declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstFunctionSrc, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3SimpleConstConsumerWantClassRename {
		t.Fatalf("class rename corrupted `use const App\\Foo;` or missed class usages.\nwant:\n%s\ngot:\n%s",
			ws10Followup3SimpleConstConsumerWantClassRename, got)
	}
}

// TestWS10Followup3FunctionRenamePreservesSimpleUseConstImport pins the
// function direction of the `use const` cross-kind isolation: renaming
// function App\Foo to renamed updates the function declaration and call but
// must not rewrite `use const App\Foo;` or same-named class usages.
func TestWS10Followup3FunctionRenamePreservesSimpleUseConstImport(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "SimpleConstConsumer.php")

	writeFile(t, classPath, ws10Followup3ConstClassSrc)
	writeFile(t, functionPath, ws10Followup3ConstFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3SimpleConstConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3ConstFunctionSrc, "function Foo(): int {", "Foo")
	edit := ws10Followup3Rename(t, ts, functionPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("renaming function App\\Foo must not edit the same-named class file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, classPath); got != ws10Followup3ConstClassSrc {
		t.Fatalf("same-named class declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstClassSrc, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3ConstFunctionWant {
		t.Fatalf("function declaration source after function rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstFunctionWant, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3SimpleConstConsumerWantFunctionRename {
		t.Fatalf("function rename corrupted `use const App\\Foo;` or missed function calls.\nwant:\n%s\ngot:\n%s",
			ws10Followup3SimpleConstConsumerWantFunctionRename, got)
	}
}

// TestWS10Followup3ClassRenamePreservesGroupUseConstImport guards the group
// const import form `use const App\{Foo};`: renaming class App\Foo to Bar must
// still rename class usages but leave the group const import untouched.
func TestWS10Followup3ClassRenamePreservesGroupUseConstImport(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "GroupConstConsumer.php")

	writeFile(t, classPath, ws10Followup3ConstClassSrc)
	writeFile(t, functionPath, ws10Followup3ConstFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3GroupConstConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3ConstClassSrc, "class Foo {", "Foo")
	edit := ws10Followup3Rename(t, ts, classPath, pos, "Bar")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[functionPath]; len(got) != 0 {
		t.Fatalf("renaming class App\\Foo must not edit the same-named function file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	newClassPath := filepath.Join(ts.tmpDir, "Bar.php")
	if got := readTestFile(t, newClassPath); got != ws10Followup3ConstClassWant {
		t.Fatalf("class declaration source after class rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstClassWant, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3ConstFunctionSrc {
		t.Fatalf("same-named function declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstFunctionSrc, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3GroupConstConsumerWantClassRename {
		t.Fatalf("class rename corrupted `use const App\\{Foo};` or missed class usages.\nwant:\n%s\ngot:\n%s",
			ws10Followup3GroupConstConsumerWantClassRename, got)
	}
}

// TestWS10Followup3FunctionRenamePreservesGroupUseConstImport guards the group
// const import form for function rename: renaming function App\Foo to renamed
// must update the function declaration and call but leave the group const
// import and class usages untouched.
func TestWS10Followup3FunctionRenamePreservesGroupUseConstImport(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "GroupConstConsumer.php")

	writeFile(t, classPath, ws10Followup3ConstClassSrc)
	writeFile(t, functionPath, ws10Followup3ConstFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3GroupConstConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3ConstFunctionSrc, "function Foo(): int {", "Foo")
	edit := ws10Followup3Rename(t, ts, functionPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("renaming function App\\Foo must not edit the same-named class file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, classPath); got != ws10Followup3ConstClassSrc {
		t.Fatalf("same-named class declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstClassSrc, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3ConstFunctionWant {
		t.Fatalf("function declaration source after function rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ConstFunctionWant, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3GroupConstConsumerWantFunctionRename {
		t.Fatalf("function rename corrupted `use const App\\{Foo};` or missed function calls.\nwant:\n%s\ngot:\n%s",
			ws10Followup3GroupConstConsumerWantFunctionRename, got)
	}
}

const ws10Followup3PhpDocClassSrc = `<?php
namespace App;
class Foo {
    public static function build(): Foo {
        return new Foo();
    }
}
`

const ws10Followup3PhpDocFunctionSrc = `<?php
namespace App;
function Foo(): int {
    return 1;
}
`

const ws10Followup3PhpDocFunctionWant = `<?php
namespace App;
function renamed(): int {
    return 1;
}
`

const ws10Followup3PhpDocFunctionWithInlineDocSrc = `<?php
namespace App;
/** {@see \App\Foo} */
function Foo(): int {
    return 1;
}
`

const ws10Followup3PhpDocFunctionWithInlineDocWant = `<?php
namespace App;
/** {@see \App\renamed} */
function renamed(): int {
    return 1;
}
`

const ws10Followup3PhpDocConsumerSrc = `<?php
namespace App;
/**
 * @param Foo $value
 * @return Foo
 */
function consume(Foo $value): Foo {
    /** @var Foo $typed */
    $typed = $value;
    $created = new Foo();
    $created = Foo::build();
    Foo();
    return $created;
}
`

const ws10Followup3PhpDocConsumerWantFunctionRename = `<?php
namespace App;
/**
 * @param Foo $value
 * @return Foo
 */
function consume(Foo $value): Foo {
    /** @var Foo $typed */
    $typed = $value;
    $created = new Foo();
    $created = Foo::build();
    renamed();
    return $created;
}
`

// TestWS10Followup3FunctionRenamePreservesSameNamedClassPhpDocTypes pins the
// function-rename side of PHPDoc kind isolation: renaming function App\Foo to
// renamed must update the function call, but must not rewrite class PHPDoc type
// tags (@param/@return/@var) or class code usages for the same-named App\Foo
// class.
func TestWS10Followup3FunctionRenamePreservesSameNamedClassPhpDocTypes(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, classPath, ws10Followup3PhpDocClassSrc)
	writeFile(t, functionPath, ws10Followup3PhpDocFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3PhpDocConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3PhpDocFunctionSrc, "function Foo(): int {", "Foo")
	edit := ws10Followup3Rename(t, ts, functionPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("renaming function App\\Foo must not edit the same-named class file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, classPath); got != ws10Followup3PhpDocClassSrc {
		t.Fatalf("same-named class declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocClassSrc, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3PhpDocFunctionWant {
		t.Fatalf("function declaration source after function rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocFunctionWant, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3PhpDocConsumerWantFunctionRename {
		t.Fatalf("function rename rewrote class PHPDoc type tags or class usages.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocConsumerWantFunctionRename, got)
	}
}

// TestWS10Followup3FunctionRenameUpdatesFunctionPhpDocReference checks the
// positive PHPDoc side: an actual function PHPDoc reference ({@see \App\Foo})
// still updates on function rename while same-named class PHPDoc type tags
// stay untouched.
func TestWS10Followup3FunctionRenameUpdatesFunctionPhpDocReference(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, classPath, ws10Followup3PhpDocClassSrc)
	writeFile(t, functionPath, ws10Followup3PhpDocFunctionWithInlineDocSrc)
	writeFile(t, consumerPath, ws10Followup3PhpDocConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3PhpDocFunctionWithInlineDocSrc, "function Foo(): int {", "Foo")
	edit := ws10Followup3Rename(t, ts, functionPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("renaming function App\\Foo must not edit the same-named class file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	if got := readTestFile(t, classPath); got != ws10Followup3PhpDocClassSrc {
		t.Fatalf("same-named class declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocClassSrc, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3PhpDocFunctionWithInlineDocWant {
		t.Fatalf("inline function PHPDoc reference was not updated.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocFunctionWithInlineDocWant, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3PhpDocConsumerWantFunctionRename {
		t.Fatalf("function rename rewrote class PHPDoc type tags or class usages.\nwant:\n%s\ngot:\n%s",
			ws10Followup3PhpDocConsumerWantFunctionRename, got)
	}
}

const ws10Followup3ClassOnlyPhpDocClassSrc = `<?php
namespace App;
class Foo {
}
`

const ws10Followup3ClassOnlyPhpDocClassWant = `<?php
namespace App;
class Bar {
}
`

const ws10Followup3ClassOnlyPhpDocFunctionSrc = `<?php
namespace App;
function Foo(): int {
    return 1;
}
`

const ws10Followup3ClassOnlyPhpDocConsumerSrc = `<?php
namespace App;
/** @return Foo */
function run() {
    Foo();
}
`

const ws10Followup3ClassOnlyPhpDocConsumerWantClassRename = `<?php
namespace App;
/** @return Bar */
function run() {
    Foo();
}
`

// TestWS10Followup3ClassRenameUpdatesPhpDocWithOnlyFunctionCallReference pins
// the class-rename PHPDoc case where the consumer has no class code usage,
// only a same-named function call plus a class PHPDoc type tag: renaming class
// App\Foo to Bar must still rewrite `@return Foo` to `@return Bar` while
// leaving `Foo();` untouched.
func TestWS10Followup3ClassRenameUpdatesPhpDocWithOnlyFunctionCallReference(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "ClassFoo.php")
	functionPath := filepath.Join(ts.tmpDir, "FunctionFoo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, classPath, ws10Followup3ClassOnlyPhpDocClassSrc)
	writeFile(t, functionPath, ws10Followup3ClassOnlyPhpDocFunctionSrc)
	writeFile(t, consumerPath, ws10Followup3ClassOnlyPhpDocConsumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, consumerPath)

	pos := ws10Followup3PositionOnLineToken(t, ws10Followup3ClassOnlyPhpDocClassSrc, "class Foo {", "Foo")
	edit := ws10Followup3Rename(t, ts, classPath, pos, "Bar")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[functionPath]; len(got) != 0 {
		t.Fatalf("renaming class App\\Foo must not edit the same-named function file: %+v", got)
	}

	applyWorkspaceEditOnDisk(t, edit)

	newClassPath := filepath.Join(ts.tmpDir, "Bar.php")
	if got := readTestFile(t, newClassPath); got != ws10Followup3ClassOnlyPhpDocClassWant {
		t.Fatalf("class declaration source after class rename mismatch.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ClassOnlyPhpDocClassWant, got)
	}
	if got := readTestFile(t, functionPath); got != ws10Followup3ClassOnlyPhpDocFunctionSrc {
		t.Fatalf("same-named function declaration source must remain untouched.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ClassOnlyPhpDocFunctionSrc, got)
	}
	if got := readTestFile(t, consumerPath); got != ws10Followup3ClassOnlyPhpDocConsumerWantClassRename {
		t.Fatalf("class rename did not update @return Foo or rewrote Foo() call.\nwant:\n%s\ngot:\n%s",
			ws10Followup3ClassOnlyPhpDocConsumerWantClassRename, got)
	}
}
