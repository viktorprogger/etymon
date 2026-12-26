package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// ws10PositionOnLineToken returns the position of token inside the unique
// single-line marker lineText in src.
func ws10PositionOnLineToken(t *testing.T, src, lineText, token string) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, lineText, 1)
	offset := strings.Index(lineText, token)
	if offset < 0 {
		t.Fatalf("line %q does not contain token %q", lineText, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	return pos
}

func ws10PrepareRename(t *testing.T, ts *TestServer, path string, pos protocol.Position) (any, error) {
	t.Helper()
	return ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
}

func ws10RequirePrepareRename(t *testing.T, label string, ts *TestServer, path string, pos protocol.Position) (protocol.Range, string) {
	t.Helper()
	result, err := ws10PrepareRename(t, ts, path, pos)
	if err != nil {
		t.Fatalf("%s: HandlePrepareRename(%v) failed: %v", label, pos, err)
	}
	prepared, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("%s: HandlePrepareRename(%v) = %#v, want a prepare-rename map", label, pos, result)
	}
	rng, ok := prepared["range"].(protocol.Range)
	if !ok {
		t.Fatalf("%s: HandlePrepareRename(%v) range = %#v, want protocol.Range", label, pos, prepared["range"])
	}
	placeholder, ok := prepared["placeholder"].(string)
	if !ok {
		t.Fatalf("%s: HandlePrepareRename(%v) placeholder = %#v, want string", label, pos, prepared["placeholder"])
	}
	return rng, placeholder
}

// TestWS10REN1FunctionRenamePreservesQualifiedCallTokens pins REN-1: renaming
// a function must keep the qualification style of each call token while short
// unqualified calls stay bare (short renamed name, not a qualified name).
func TestWS10REN1FunctionRenamePreservesQualifiedCallTokens(t *testing.T) {
	ts := NewTestServer(t)
	declPath := filepath.Join(ts.tmpDir, "Fns.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	declSrc := `<?php
namespace App;
function helper(): void {}
`
	callerSrc := `<?php
namespace App;
function caller(): void {
    \App\helper();
    App\helper();
    helper();
}
`
	writeFile(t, declPath, declSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, declPath, callerPath)

	pos := ws10PositionOnLineToken(t, declSrc, "function helper(): void {}", "helper")
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(declPath)},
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
	for path := range byFile {
		if path != declPath && path != callerPath {
			t.Fatalf("unexpected rename edit target %q: %+v", path, byFile[path])
		}
	}
	if got := len(byFile[declPath]); got != 1 {
		t.Fatalf("declaration edits = %d, want 1: %+v", got, byFile[declPath])
	}

	applyWorkspaceEditOnDisk(t, edit)

	wantDecl := `<?php
namespace App;
function renamed(): void {}
`
	if got := readTestFile(t, declPath); got != wantDecl {
		t.Fatalf("renamed declaration file mismatch.\nwant:\n%s\ngot:\n%s", wantDecl, got)
	}

	wantCaller := `<?php
namespace App;
function caller(): void {
    \App\renamed();
    App\renamed();
    renamed();
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("qualified/short function call tokens were not preserved.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
}

// TestWS10REN4PrivateInitiatingFamilyExcludesPublicChild pins REN-4 in the
// private-initiating direction: a private declaration cannot be overridden, so
// choosing family mode must not rename an unrelated public child method.
func TestWS10REN4PrivateInitiatingFamilyExcludesPublicChild(t *testing.T) {
	ts := NewTestServer(t)
	parentPath := filepath.Join(ts.tmpDir, "ParentClass.php")
	childPath := filepath.Join(ts.tmpDir, "ChildClass.php")

	parentSrc := `<?php
namespace App;
class ParentClass {
    private function act(): void {}
}
`
	childSrc := `<?php
namespace App;
class ChildClass extends ParentClass {
    public function act(): void {}
}
`
	writeFile(t, parentPath, parentSrc)
	writeFile(t, childPath, childSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, parentPath, childPath)

	pos := ws10PositionOnLineToken(t, parentSrc, "    private function act(): void {}", "act")
	edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(parentPath)},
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
	if got := byFile[childPath]; len(got) != 0 {
		t.Fatalf("private initiating declaration must not rename unrelated public child override: %+v", got)
	}
	parentEdits := byFile[parentPath]
	if len(parentEdits) != 1 || parentEdits[0].NewText != "renamed" {
		t.Fatalf("parent edits = %+v, want exactly one rename of the private declaration", parentEdits)
	}
}

// TestWS10REN4NonPrivateInitiatingFamilyExcludesPrivateChild pins REN-4 in the
// non-private-initiating direction: private descendants are not overrides and
// must stay outside family mode.
func TestWS10REN4NonPrivateInitiatingFamilyExcludesPrivateChild(t *testing.T) {
	ts := NewTestServer(t)
	parentPath := filepath.Join(ts.tmpDir, "ParentClass.php")
	childPath := filepath.Join(ts.tmpDir, "ChildClass.php")

	parentSrc := `<?php
namespace App;
class ParentClass {
    public function act(): void {}
}
`
	childSrc := `<?php
namespace App;
class ChildClass extends ParentClass {
    private function act(): void {}
}
`
	writeFile(t, parentPath, parentSrc)
	writeFile(t, childPath, childSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, parentPath, childPath)

	pos := ws10PositionOnLineToken(t, parentSrc, "    public function act(): void {}", "act")
	edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(parentPath)},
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
	if got := byFile[childPath]; len(got) != 0 {
		t.Fatalf("private descendant must stay outside family rename: %+v", got)
	}
	parentEdits := byFile[parentPath]
	if len(parentEdits) != 1 || parentEdits[0].NewText != "renamed" {
		t.Fatalf("parent edits = %+v, want exactly one rename of the declaration", parentEdits)
	}
}

// TestWS10REN5PrepareRenameAcceptsLeadingDollarOnPropertyToken pins REN-5:
// prepareRename on the leading `$` of a property declaration or static property
// usage token must return the same valid range/placeholder as one byte later.
// The ordinary local-variable path must keep working unchanged.
func TestWS10REN5PrepareRenameAcceptsLeadingDollarOnPropertyToken(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "Props.php")
	src := `<?php
namespace App;
class Props {
    public int $declared = 0;
    public static int $staticProp = 1;
    public function run(): void {
        $local = 1;
        echo $local;
        echo $this->declared;
        echo self::$staticProp;
        echo Props::$staticProp;
    }
}
`
	writeFile(t, path, src)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, path)

	cases := []struct {
		name     string
		lineText string
		token    string
	}{
		{
			name:     "property declaration leading dollar",
			lineText: "    public int $declared = 0;",
			token:    "$declared",
		},
		{
			name:     "static property declaration leading dollar",
			lineText: "    public static int $staticProp = 1;",
			token:    "$staticProp",
		},
		{
			name:     "self static property usage leading dollar",
			lineText: "        echo self::$staticProp;",
			token:    "$staticProp",
		},
		{
			name:     "class static property usage leading dollar",
			lineText: "        echo Props::$staticProp;",
			token:    "$staticProp",
		},
		{
			name:     "non-property local variable leading dollar",
			lineText: "        echo $local;",
			token:    "$local",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dollarPos := ws10PositionOnLineToken(t, src, tc.lineText, tc.token)
			afterDollarPos := dollarPos
			afterDollarPos.Character++

			wantRange := protocol.Range{
				Start: dollarPos,
				End: protocol.Position{
					Line:      dollarPos.Line,
					Character: dollarPos.Character + uint32(len(tc.token)), //nolint:gosec // ASCII test fixture token
				},
			}

			gotAtDollar, placeholderAtDollar := ws10RequirePrepareRename(t, tc.name+" (at $)", ts, path, dollarPos)
			gotAfterDollar, placeholderAfterDollar := ws10RequirePrepareRename(t, tc.name+" (after $)", ts, path, afterDollarPos)

			if gotAtDollar != wantRange {
				t.Fatalf("prepareRename cursor on leading `$` range = %+v, want %+v", gotAtDollar, wantRange)
			}
			if placeholderAtDollar != tc.token {
				t.Fatalf("prepareRename cursor on leading `$` placeholder = %q, want %q", placeholderAtDollar, tc.token)
			}
			if gotAfterDollar != wantRange {
				t.Fatalf("prepareRename cursor one byte later range = %+v, want %+v", gotAfterDollar, wantRange)
			}
			if placeholderAfterDollar != tc.token {
				t.Fatalf("prepareRename cursor one byte later placeholder = %q, want %q", placeholderAfterDollar, tc.token)
			}
		})
	}
}

const ws10DocFixture = `<?php
namespace App;
/**
 * @var Foo::$bar property short class
 * @var \App\Foo::$bar property fully qualified
 * @var Foo::bar() method call
 * @var Foo::bar method reference
 * @var $this->bar property on this
 * @var $this->bar() method call on this
 */
class Foo {
    /** @var Foo::$bar property field */
    public int $bar = 0;

    /** @see Foo::bar() method declaration doc */
    public function bar(): void {}

    public function run(): void {
        /** @var Foo::$bar local property doc */
        $value = $this->bar;
        $this->bar();
    }
}
`

const ws10DocWantPropertyRename = `<?php
namespace App;
/**
 * @var Foo::$baz property short class
 * @var \App\Foo::$baz property fully qualified
 * @var Foo::bar() method call
 * @var Foo::bar method reference
 * @var $this->baz property on this
 * @var $this->bar() method call on this
 */
class Foo {
    /** @var Foo::$baz property field */
    public int $baz = 0;

    /** @see Foo::bar() method declaration doc */
    public function bar(): void {}

    public function run(): void {
        /** @var Foo::$baz local property doc */
        $value = $this->baz;
        $this->bar();
    }
}
`

const ws10DocWantMethodRename = `<?php
namespace App;
/**
 * @var Foo::$bar property short class
 * @var \App\Foo::$bar property fully qualified
 * @var Foo::process() method call
 * @var Foo::process method reference
 * @var $this->bar property on this
 * @var $this->process() method call on this
 */
class Foo {
    /** @var Foo::$bar property field */
    public int $bar = 0;

    /** @see Foo::process() method declaration doc */
    public function process(): void {}

    public function run(): void {
        /** @var Foo::$bar local property doc */
        $value = $this->bar;
        $this->process();
    }
}
`

// TestWS10DOC2MemberRenameUsesKindAwarePhpDocEdits pins DOC-2 integration:
// property rename updates property PHPDoc references (including Foo::$bar and
// fully qualified forms) without touching method docs, while method rename
// updates method docs only and leaves property docs alone.
func TestWS10DOC2MemberRenameUsesKindAwarePhpDocEdits(t *testing.T) {
	tests := []struct {
		name       string
		lineText   string
		token      string
		offset     int
		newName    string
		wantSource string
	}{
		{
			name:       "property rename updates property docs only",
			lineText:   "    public int $bar = 0;",
			token:      "$bar",
			offset:     1, // cursor on the property name after `$`
			newName:    "baz",
			wantSource: ws10DocWantPropertyRename,
		},
		{
			name:       "method rename updates method docs only",
			lineText:   "    public function bar(): void {}",
			token:      "bar",
			offset:     0,
			newName:    "process",
			wantSource: ws10DocWantMethodRename,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := NewTestServer(t)
			path := filepath.Join(ts.tmpDir, "Foo.php")
			writeFile(t, path, ws10DocFixture)

			idx := startServerIndexer(t, ts)
			indexFiles(t, idx, path)

			pos := ws10PositionOnLineToken(t, ws10DocFixture, tc.lineText, tc.token)
			pos.Character += uint32(tc.offset) //nolint:gosec // ASCII test fixture offset

			edit, err := ts.HandleRename(nil, &protocol.RenameParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
					Position:     pos,
				},
				NewName: tc.newName,
			})
			if err != nil {
				t.Fatalf("HandleRename failed: %v", err)
			}
			if edit == nil {
				t.Fatal("HandleRename returned nil edit")
			}

			applyWorkspaceEditOnDisk(t, edit)

			if got := readTestFile(t, path); got != tc.wantSource {
				t.Fatalf("rename %s with %q produced mismatched source.\nwant:\n%s\ngot:\n%s",
					tc.name, tc.newName, tc.wantSource, got)
			}
		})
	}
}
