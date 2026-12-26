package server

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// utf16Emoji is a non-BMP rune (U+1F600): 1 rune, 4 UTF-8 bytes and 2 UTF-16
// code units. Put before a token on the same line it makes the token's byte,
// rune and UTF-16 columns all differ, so a BMP-only or rune-counting
// implementation cannot pass the boundary tests below.
const utf16Emoji = "😀"

type utf16Token struct {
	pos     protocol.Position
	offset  int
	byteCol int
	runeCol int
}

// locateUTF16Token finds the nth (1-based) occurrence of needle in content and
// returns its UTF-16 LSP position, byte offset, byte column and rune column. It
// pins the fixture preconditions: the UTF-16 column differs from both the byte
// column and the rune count, and the position round-trips to the byte offset.
func locateUTF16Token(t *testing.T, content, needle string, nth int) utf16Token {
	t.Helper()
	if strings.Contains(needle, "\n") {
		t.Fatalf("needle %q must stay on a single line", needle)
	}
	idx := -1
	for i := 0; i < nth; i++ {
		next := strings.Index(content[idx+1:], needle)
		if next < 0 {
			t.Fatalf("%q occurrence %d not found", needle, nth)
		}
		idx += 1 + next
	}
	lineStart := strings.LastIndex(content[:idx], "\n") + 1
	line := strings.Count(content[:idx], "\n")
	prefix := content[lineStart:idx]
	byteCol := len(prefix)
	runeCol := utf8.RuneCountInString(prefix)
	lineBytes := util.LineBytes([]byte(content), line)
	utf16Col := util.ByteColumnToUTF16(lineBytes, byteCol)
	pos := protocol.Position{
		Line:      uint32(line),     //nolint:gosec // test fixture positions
		Character: uint32(utf16Col), //nolint:gosec // test fixture positions
	}

	if utf16Col == byteCol {
		t.Fatalf("%q: UTF-16 column %d equals the byte column %d; fixture lacks a non-BMP prefix",
			needle, utf16Col, byteCol)
	}
	if utf16Col == runeCol {
		t.Fatalf("%q: UTF-16 column %d equals the rune count %d; rune counting would pass",
			needle, utf16Col, runeCol)
	}
	if byteCol == runeCol {
		t.Fatalf("%q: byte column %d equals the rune count %d; fixture is not multi-byte",
			needle, byteCol, runeCol)
	}
	if got := util.LSPToOffset([]byte(content), int(pos.Line), int(pos.Character)); got != idx {
		t.Fatalf("LSPToOffset(%d:%d) = %d, want token offset %d (byte column %d)",
			pos.Line, pos.Character, got, idx, byteCol)
	}
	if gotLine, gotCol := util.OffsetToLSP([]byte(content), idx); gotLine != int(pos.Line) || gotCol != int(pos.Character) {
		t.Fatalf("OffsetToLSP(%d) = %d:%d, want %d:%d", idx, gotLine, gotCol, pos.Line, pos.Character)
	}
	return utf16Token{pos: pos, offset: idx, byteCol: byteCol, runeCol: runeCol}
}

// assertUTF16RangeDecodesTo pins that a UTF-16 range decodes back onto the exact
// token bytes and does not cover the emoji prefix.
func assertUTF16RangeDecodesTo(t *testing.T, label, src string, rng protocol.Range, tok utf16Token, wantToken string) {
	t.Helper()
	content := []byte(src)
	start := util.LSPToOffset(content, int(rng.Start.Line), int(rng.Start.Character))
	end := util.LSPToOffset(content, int(rng.End.Line), int(rng.End.Character))
	if start < 0 || end < 0 || start > end || end > len(content) {
		t.Fatalf("%s: range %+v decodes to invalid offsets %d..%d (content length %d)",
			label, rng, start, end, len(content))
	}
	if start != tok.offset || end != tok.offset+len(wantToken) {
		t.Fatalf("%s: range %+v decodes to offsets %d..%d (%q), want %d..%d (%q)",
			label, rng, start, end, content[start:end], tok.offset, tok.offset+len(wantToken), wantToken)
	}
	covered := string(content[start:end])
	if covered != wantToken {
		t.Fatalf("%s: range covers %q, want exact token %q", label, covered, wantToken)
	}
	if strings.Contains(covered, utf16Emoji) {
		t.Fatalf("%s: range covers the emoji: %q", label, covered)
	}
}

// utf16TextEditsFor returns the text edits a workspace edit carries for one
// document path.
func utf16TextEditsFor(t *testing.T, wsEdit *protocol.WorkspaceEdit, path string) []protocol.TextEdit {
	t.Helper()
	wantURI := util.PathToURI(path)
	var edits []protocol.TextEdit
	for _, dc := range wsEdit.DocumentChanges {
		var tde protocol.TextDocumentEdit
		switch v := dc.(type) {
		case protocol.TextDocumentEdit:
			tde = v
		case *protocol.TextDocumentEdit:
			if v == nil {
				continue
			}
			tde = *v
		default:
			continue
		}
		if tde.TextDocument.URI != wantURI {
			continue
		}
		for _, raw := range tde.Edits {
			if te, ok := raw.(protocol.TextEdit); ok {
				edits = append(edits, te)
			}
		}
	}
	return edits
}

// utf16ApplyEdits applies UTF-16 text edits to in-memory content, pinning that
// the emitted ranges address the intended tokens when decoded as UTF-16 columns.
func utf16ApplyEdits(t *testing.T, content []byte, edits []protocol.TextEdit) []byte {
	t.Helper()
	type span struct {
		start, end int
		text       string
	}
	spans := make([]span, 0, len(edits))
	for _, e := range edits {
		start, end := editOffset(t, content, e)
		spans = append(spans, span{start: start, end: end, text: e.NewText})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	for _, s := range spans {
		content = append(content[:s.start], append([]byte(s.text), content[s.end:]...)...)
	}
	return content
}

// utf16DualFixture has a method declaration and a caller usage each preceded by
// a non-BMP emoji on the same line, plus a local variable for prepareRename.
type utf16DualFixture struct {
	ts         *TestServer
	targetPath string
	targetSrc  string
	targetRun  utf16Token
	callerPath string
	callerSrc  string
	callerRun  utf16Token
	varValue   utf16Token
}

func newUTF16DualFixture(t *testing.T) *utf16DualFixture {
	t.Helper()
	ts := NewTestServer(t)

	targetSrc := `<?php
namespace App;
class Target {
    /* ` + utf16Emoji + ` */ public function run(): void {}
}
`
	targetPath := filepath.Join(ts.tmpDir, "Target.php")
	writeFile(t, targetPath, targetSrc)

	callerSrc := `<?php
namespace App;
function f(Target $t): void {
    /* ` + utf16Emoji + ` */ $value = 1;
    $s = "` + utf16Emoji + `"; $t->run();
}
`
	callerPath := filepath.Join(ts.tmpDir, "caller.php")
	writeFile(t, callerPath, callerSrc)

	fx := &utf16DualFixture{
		ts:         ts,
		targetPath: targetPath,
		targetSrc:  targetSrc,
		targetRun:  locateUTF16Token(t, targetSrc, "run", 1),
		callerPath: callerPath,
		callerSrc:  callerSrc,
		callerRun:  locateUTF16Token(t, callerSrc, "run", 1),
		varValue:   locateUTF16Token(t, callerSrc, "$value", 1),
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, targetPath, callerPath)
	return fx
}

// HandleDefinition must decode the UTF-16 cursor behind the emoji and return
// the target method declaration range encoded in UTF-16.
func TestUTF16DefinitionRange(t *testing.T) {
	fx := newUTF16DualFixture(t)

	res, err := fx.ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.callerPath)},
			Position:     fx.callerRun.pos,
		},
	})
	if err != nil {
		t.Fatalf("HandleDefinition error: %v", err)
	}
	loc, ok := res.(protocol.Location)
	if !ok {
		t.Fatalf("HandleDefinition = %#v, want protocol.Location", res)
	}

	want := protocol.Location{
		URI: util.PathToURI(fx.targetPath),
		Range: protocol.Range{
			Start: fx.targetRun.pos,
			End:   protocol.Position{Line: fx.targetRun.pos.Line, Character: fx.targetRun.pos.Character + uint32(len("run"))}, //nolint:gosec // ASCII fixture token
		},
	}
	if loc != want {
		t.Fatalf("definition location = %+v, want UTF-16 location %+v", loc, want)
	}
	assertUTF16RangeDecodesTo(t, "definition range", fx.targetSrc, loc.Range, fx.targetRun, "run")
}

// HandleReferences must decode both incoming UTF-16 cursors and return the
// exact caller usage location encoded in UTF-16.
func TestUTF16ReferencesExactLocations(t *testing.T) {
	fx := newUTF16DualFixture(t)
	want := protocol.Location{
		URI: util.PathToURI(fx.callerPath),
		Range: protocol.Range{
			Start: fx.callerRun.pos,
			End:   protocol.Position{Line: fx.callerRun.pos.Line, Character: fx.callerRun.pos.Character + uint32(len("run"))}, //nolint:gosec // ASCII fixture token
		},
	}

	checks := []struct {
		name string
		path string
		pos  protocol.Position
	}{
		{name: "from caller usage", path: fx.callerPath, pos: fx.callerRun.pos},
		{name: "from declaration", path: fx.targetPath, pos: fx.targetRun.pos},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			locs, err := fx.ts.HandleReferences(nil, &protocol.ReferenceParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tc.path)},
					Position:     tc.pos,
				},
				Context: protocol.ReferenceContext{IncludeDeclaration: false},
			})
			if err != nil {
				t.Fatalf("HandleReferences(%s %d:%d): %v", filepath.Base(tc.path), tc.pos.Line, tc.pos.Character, err)
			}
			if len(locs) != 1 || locs[0] != want {
				t.Fatalf("references = %+v, want exact location set [%+v]", locs, want)
			}
			assertUTF16RangeDecodesTo(t, "caller reference range", fx.callerSrc, locs[0].Range, fx.callerRun, "run")
		})
	}
}

// HandleRename must convert the incoming UTF-16 cursor and emit UTF-16 ranges
// for every `run` token, leaving the emoji prefix intact in applied edits.
func TestUTF16RenameAppliesEdits(t *testing.T) {
	fx := newUTF16DualFixture(t)

	edit, err := fx.ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.callerPath)},
			Position:     fx.callerRun.pos,
		},
		NewName: "execute",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	if len(byFile) != 2 {
		t.Fatalf("expected edits in exactly two files, got %+v", byFile)
	}

	checks := []struct {
		label    string
		path     string
		src      string
		tok      utf16Token
		wantLine string
	}{
		{
			label:    "declaration",
			path:     fx.targetPath,
			src:      fx.targetSrc,
			tok:      fx.targetRun,
			wantLine: "/* " + utf16Emoji + " */ public function execute(): void {}",
		},
		{
			label:    "caller usage",
			path:     fx.callerPath,
			src:      fx.callerSrc,
			tok:      fx.callerRun,
			wantLine: `$s = "` + utf16Emoji + `"; $t->execute();`,
		},
	}
	for _, c := range checks {
		edits := byFile[filepath.Clean(c.path)]
		if len(edits) != 1 {
			t.Fatalf("%s: expected exactly one edit for %s, got %+v", c.label, filepath.Base(c.path), edits)
		}
		e := edits[0]
		if e.NewText != "execute" {
			t.Fatalf("%s: edit NewText = %q, want %q", c.label, e.NewText, "execute")
		}
		wantRange := protocol.Range{
			Start: c.tok.pos,
			End:   protocol.Position{Line: c.tok.pos.Line, Character: c.tok.pos.Character + uint32(len("run"))}, //nolint:gosec // ASCII fixture token
		}
		if e.Range != wantRange {
			t.Fatalf("%s: edit range = %+v, want UTF-16 range %+v", c.label, e.Range, wantRange)
		}
		assertUTF16RangeDecodesTo(t, c.label+" edit range", c.src, e.Range, c.tok, "run")

		updated := string(utf16ApplyEdits(t, []byte(c.src), edits))
		if !strings.Contains(updated, c.wantLine) {
			t.Fatalf("%s: applied edit = %q, want it to contain %q", c.label, updated, c.wantLine)
		}
		if !utf8.ValidString(updated) {
			t.Fatalf("%s: edited content is not valid UTF-8: %q", c.label, updated)
		}
	}
}

// HandlePrepareRename must return the exact UTF-16 token range and placeholder
// for both a local variable and a method usage behind the emoji.
func TestUTF16PrepareRename(t *testing.T) {
	fx := newUTF16DualFixture(t)

	checks := []struct {
		name      string
		tok       utf16Token
		wantToken string
	}{
		{name: "variable", tok: fx.varValue, wantToken: "$value"},
		{name: "method usage", tok: fx.callerRun, wantToken: "run"},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			result, err := fx.ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.callerPath)},
					Position:     tc.tok.pos,
				},
			})
			if err != nil {
				t.Fatalf("HandlePrepareRename failed: %v", err)
			}
			prepared, ok := result.(map[string]any)
			if !ok {
				t.Fatalf("HandlePrepareRename = %#v, want a prepare-rename map", result)
			}
			rng, ok := prepared["range"].(protocol.Range)
			if !ok {
				t.Fatalf("HandlePrepareRename range = %#v, want protocol.Range", prepared["range"])
			}
			wantRange := protocol.Range{
				Start: tc.tok.pos,
				End:   protocol.Position{Line: tc.tok.pos.Line, Character: tc.tok.pos.Character + uint32(len(tc.wantToken))}, //nolint:gosec // ASCII fixture token
			}
			if rng != wantRange {
				t.Fatalf("HandlePrepareRename range = %+v, want exact UTF-16 token range %+v", rng, wantRange)
			}
			if placeholder, _ := prepared["placeholder"].(string); placeholder != tc.wantToken {
				t.Fatalf("HandlePrepareRename placeholder = %#v, want exact token text %q",
					prepared["placeholder"], tc.wantToken)
			}
			assertUTF16RangeDecodesTo(t, tc.name+" prepare range", fx.callerSrc, rng, tc.tok, tc.wantToken)
		})
	}
}

// utf16CommandFixture is a PSR-4 file whose namespace line starts with a
// non-BMP emoji comment, so the UTF-16 columns of the namespace base and class
// name differ from both their byte and rune columns. The prefix holds seven
// emoji (14 extra bytes over UTF-16 columns), and a function declaration sits
// before the class on the same line: decoding the UTF-16 column lands on the
// Target class name, while treating it as a raw byte column lands inside the
// helper function instead. That makes the fixture discriminating for the
// commands that resolve the symbol behind the position, and the shared
// positionConverter precondition also pins the decode for RenameNamespace,
// which ignores the position once decoded.
type utf16CommandFixture struct {
	ts        *TestServer
	root      string
	path      string
	content   []byte
	classTok  utf16Token // class name `Target` in `class Target`
	nsBaseTok utf16Token // namespace base `App` in `namespace App\Target`
}

func newUTF16CommandFixture(t *testing.T) *utf16CommandFixture {
	t.Helper()
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	line := "/* " + strings.Repeat(utf16Emoji, 7) + " */ namespace App\\Target; function helper() {} class Target {}"
	content := []byte("<?php\n" + line + "\n")
	path := filepath.Join(root, "src", "Target", "Target.php")
	writeFile(t, path, string(content))

	fx := &utf16CommandFixture{
		ts:        ts,
		root:      root,
		path:      path,
		content:   content,
		classTok:  locateUTF16Token(t, string(content), "Target", 2),
		nsBaseTok: locateUTF16Token(t, string(content), "App", 1),
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, path)

	// Preconditions: the UTF-16 position must decode to the byte column that
	// resolves App\Target\Target, while the raw UTF-16 column must not resolve
	// to it. Otherwise an identity toBytePosition would still pass the command
	// tests just like it did before this fixture made raw and decoded positions
	// land on different symbols.
	gotLine, gotCol := newPositionConverter(ts.Server).toBytePosition(path, fx.classTok.pos)
	if gotLine != int(fx.classTok.pos.Line) || gotCol != fx.classTok.byteCol {
		t.Fatalf("fixture precondition: toBytePosition(%d:%d) = %d:%d, want decoded byte %d:%d",
			fx.classTok.pos.Line, fx.classTok.pos.Character, gotLine, gotCol, fx.classTok.pos.Line, fx.classTok.byteCol)
	}
	decoded, err := idx.GetSymbolAtPosition(path, int(fx.classTok.pos.Line), fx.classTok.byteCol)
	if err != nil || decoded == nil || decoded.Name != "App\\Target\\Target" {
		t.Fatalf("fixture precondition: GetSymbolAtPosition(byte %d:%d) = %v, %v; want App\\Target\\Target",
			fx.classTok.pos.Line, fx.classTok.byteCol, decoded, err)
	}
	raw, rawErr := idx.GetSymbolAtPosition(path, int(fx.classTok.pos.Line), int(fx.classTok.pos.Character))
	if rawErr == nil && raw != nil && raw.Name == "App\\Target\\Target" {
		t.Fatalf("fixture precondition: raw UTF-16 column %d resolves to %q; fixture cannot detect missing UTF-16 decode",
			fx.classTok.pos.Character, raw.Name)
	}
	return fx
}

// GetMoveClassInfo must resolve the class behind a UTF-16 column that follows
// a non-BMP emoji on the same line.
func TestUTF16ExecuteCommandMoveClassInfo(t *testing.T) {
	fx := newUTF16CommandFixture(t)

	resAny, err := fx.ts.HandleExecuteCommand(nil, &protocol.ExecuteCommandParams{
		Command:   GetMoveClassInfoCommand,
		Arguments: []any{util.PathToURI(fx.path), float64(fx.classTok.pos.Line), float64(fx.classTok.pos.Character)},
	})
	if err != nil {
		t.Fatalf("HandleExecuteCommand(GetMoveClassInfo): %v", err)
	}
	res, ok := resAny.(map[string]any)
	if !ok || res == nil {
		t.Fatalf("expected GetMoveClassInfo for App\\Target\\Target at UTF-16 position %d:%d, got %#v",
			fx.classTok.pos.Line, fx.classTok.pos.Character, resAny)
	}
	if res["fullName"] != "App\\Target\\Target" {
		t.Fatalf("fullName = %#v, want %q (result %#v)", res["fullName"], "App\\Target\\Target", res)
	}
	if res["currentNamespace"] != "App\\Target" {
		t.Fatalf("currentNamespace = %#v, want %q (result %#v)", res["currentNamespace"], "App\\Target", res)
	}
	if got, _ := res["filePath"].(string); filepath.Clean(got) != filepath.Clean(fx.path) {
		t.Fatalf("filePath = %q, want %q", got, fx.path)
	}
}

// MoveClass must convert the UTF-16 cursor and emit a UTF-16 range replacing
// the namespace declaration while leaving the emoji intact.
func TestUTF16ExecuteCommandMoveClass(t *testing.T) {
	fx := newUTF16CommandFixture(t)

	resAny, err := fx.ts.HandleExecuteCommand(nil, &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{util.PathToURI(fx.path), float64(fx.classTok.pos.Line), float64(fx.classTok.pos.Character), "App2\\Target"},
	})
	if err != nil {
		t.Fatalf("HandleExecuteCommand(MoveClass): %v", err)
	}
	res, ok := resAny.(map[string]any)
	if !ok || res == nil {
		t.Fatalf("expected MoveClass result at UTF-16 position %d:%d, got %#v",
			fx.classTok.pos.Line, fx.classTok.pos.Character, resAny)
	}

	wantNewPath := filepath.Join(fx.root, "src2", "Target", "Target.php")
	if got, _ := res["newPath"].(string); filepath.Clean(got) != filepath.Clean(wantNewPath) {
		t.Fatalf("newPath = %q, want %q", got, wantNewPath)
	}
	wsEdit, ok := res["workspaceEdit"].(*protocol.WorkspaceEdit)
	if !ok || wsEdit == nil {
		t.Fatalf("expected workspaceEdit in result, got %#v", res)
	}

	edits := utf16TextEditsFor(t, wsEdit, fx.path)
	if len(edits) != 1 {
		t.Fatalf("expected exactly one edit for the old file %s, got %+v", fx.path, edits)
	}
	edit := edits[0]
	wantRange := protocol.Range{
		Start: fx.nsBaseTok.pos,
		End:   protocol.Position{Line: fx.nsBaseTok.pos.Line, Character: fx.nsBaseTok.pos.Character + uint32(len("App\\Target"))}, //nolint:gosec // ASCII fixture namespace
	}
	if edit.Range != wantRange {
		t.Fatalf("move namespace edit range = %+v, want UTF-16 range %+v", edit.Range, wantRange)
	}
	if edit.NewText != "App2\\Target" {
		t.Fatalf("move namespace edit NewText = %q, want %q", edit.NewText, "App2\\Target")
	}
	assertUTF16RangeDecodesTo(t, "move namespace edit", string(fx.content), edit.Range, fx.nsBaseTok, "App\\Target")

	updated := string(utf16ApplyEdits(t, fx.content, edits))
	wantLine := "/* " + strings.Repeat(utf16Emoji, 7) + " */ namespace App2\\Target; function helper() {} class Target {}"
	if !strings.Contains(updated, wantLine) {
		t.Fatalf("moved content = %q, want it to contain %q", updated, wantLine)
	}
	if !utf8.ValidString(updated) {
		t.Fatalf("moved content is not valid UTF-8: %q", updated)
	}
}

// RenameNamespace must emit a UTF-16 range covering only the renamed namespace
// segment at the moved PSR-4 path. RenameNamespace itself works from the file
// contents; the shared fixture precondition pins that the command call's
// incoming UTF-16 position is decoded to a byte position before it is
// delegated.
func TestUTF16ExecuteCommandRenameNamespace(t *testing.T) {
	fx := newUTF16CommandFixture(t)

	resAny, err := fx.ts.HandleExecuteCommand(nil, &protocol.ExecuteCommandParams{
		Command:   RenameNamespaceCommand,
		Arguments: []any{util.PathToURI(fx.path), float64(fx.classTok.pos.Line), float64(fx.classTok.pos.Character), "App2\\Target"},
	})
	if err != nil {
		t.Fatalf("HandleExecuteCommand(RenameNamespace): %v", err)
	}
	res, ok := resAny.(map[string]any)
	if !ok || res == nil {
		t.Fatalf("expected RenameNamespace result at UTF-16 position %d:%d, got %#v",
			fx.classTok.pos.Line, fx.classTok.pos.Character, resAny)
	}
	wsEdit, ok := res["workspaceEdit"].(*protocol.WorkspaceEdit)
	if !ok || wsEdit == nil {
		t.Fatalf("expected workspaceEdit in result, got %#v", res)
	}

	newPath := filepath.Join(fx.root, "src2", "Target", "Target.php")
	edits := utf16TextEditsFor(t, wsEdit, newPath)
	var namespaceEdits []protocol.TextEdit
	for _, e := range edits {
		if e.Range.Start.Line == 1 {
			namespaceEdits = append(namespaceEdits, e)
		}
	}
	if len(namespaceEdits) != 1 {
		t.Fatalf("expected exactly one edit on the namespace line for %s, got %+v", newPath, edits)
	}
	edit := namespaceEdits[0]
	wantRange := protocol.Range{
		Start: fx.nsBaseTok.pos,
		End:   protocol.Position{Line: fx.nsBaseTok.pos.Line, Character: fx.nsBaseTok.pos.Character + uint32(len("App"))}, //nolint:gosec // ASCII fixture namespace segment
	}
	if edit.Range != wantRange {
		t.Fatalf("namespace rename edit range = %+v, want UTF-16 range %+v", edit.Range, wantRange)
	}
	if edit.NewText != "App2" {
		t.Fatalf("namespace rename NewText = %q, want %q", edit.NewText, "App2")
	}
	assertUTF16RangeDecodesTo(t, "namespace rename edit", string(fx.content), edit.Range, fx.nsBaseTok, "App")

	updated := string(utf16ApplyEdits(t, fx.content, edits))
	wantLine := "/* " + strings.Repeat(utf16Emoji, 7) + " */ namespace App2\\Target; function helper() {} class Target {}"
	if !strings.Contains(updated, wantLine) {
		t.Fatalf("renamed content = %q, want it to contain %q", updated, wantLine)
	}
	if !utf8.ValidString(updated) {
		t.Fatalf("renamed content is not valid UTF-8: %q", updated)
	}
}

// utf16CodeActionFixture declares two classes on the same emoji-prefixed line.
// Beta matches the file's PSR-4 path (src/Beta.php); Alpha (earlier on the
// line) expects src/Alpha.php. That makes the fixture discriminating: using the
// raw UTF-16 column as a byte column would not land on Beta.
type utf16CodeActionFixture struct {
	ts      *TestServer
	path    string
	content []byte
	betaTok utf16Token
}

func newUTF16CodeActionFixture(t *testing.T) *utf16CodeActionFixture {
	t.Helper()
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	line := "/* " + utf16Emoji + " */ namespace App; class Alpha {} class Beta {}"
	content := []byte("<?php\n" + line + "\n")
	path := filepath.Join(root, "src", "Beta.php")
	writeFile(t, path, string(content))

	fx := &utf16CodeActionFixture{
		ts:      ts,
		path:    path,
		content: content,
		betaTok: locateUTF16Token(t, string(content), "Beta", 1),
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, path)

	// Preconditions on the indexed symbols: the decoded byte column resolves to
	// App\Beta, while the raw UTF-16 column does not.
	decoded, err := idx.GetSymbolAtExactPosition(path, int(fx.betaTok.pos.Line), fx.betaTok.byteCol)
	if err != nil || decoded == nil || decoded.Name != "App\\Beta" {
		t.Fatalf("fixture precondition: GetSymbolAtExactPosition(byte %d:%d) = %v, %v; want App\\Beta",
			fx.betaTok.pos.Line, fx.betaTok.byteCol, decoded, err)
	}
	raw, rawErr := idx.GetSymbolAtPosition(path, int(fx.betaTok.pos.Line), int(fx.betaTok.pos.Character))
	if rawErr == nil && raw != nil && raw.Name == "App\\Beta" {
		t.Fatalf("fixture precondition: raw UTF-16 column %d resolves to %q; fixture cannot detect missing UTF-16 decode",
			fx.betaTok.pos.Character, raw.Name)
	}
	return fx
}

// HandleCodeAction must decode the incoming UTF-16 range Start into a byte
// position and emit Move Class only for Beta (two classes same line) with the
// byte line/column in Data.
func TestCodeActionUTF16MoveClass(t *testing.T) {
	fx := newUTF16CodeActionFixture(t)

	out, err := fx.ts.HandleCodeAction(nil, &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.path)},
		Range: protocol.Range{
			Start: fx.betaTok.pos,
			End: protocol.Position{
				Line:      fx.betaTok.pos.Line,
				Character: fx.betaTok.pos.Character + uint32(len("Beta")), //nolint:gosec // ASCII fixture token
			},
		},
		Context: protocol.CodeActionContext{Only: []protocol.CodeActionKind{"refactor.move"}},
	})
	if err != nil {
		t.Fatalf("HandleCodeAction: %v", err)
	}
	actions, ok := out.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("HandleCodeAction = %#v, want []protocol.CodeAction", out)
	}
	if len(actions) != 1 {
		t.Fatalf("expected exactly one Move Class action for App\\Beta at UTF-16 %d:%d, got %+v",
			fx.betaTok.pos.Line, fx.betaTok.pos.Character, actions)
	}
	move := actions[0]
	if move.Title != "Move Class" {
		t.Fatalf("action title = %q, want %q", move.Title, "Move Class")
	}
	if move.Kind == nil || *move.Kind != "refactor.move" {
		t.Fatalf("Move Class kind = %v, want %q", move.Kind, "refactor.move")
	}

	data, ok := move.Data.(map[string]any)
	if !ok {
		t.Fatalf("Move Class Data = %#v, want map[string]any", move.Data)
	}
	if got, ok := data["line"].(int); !ok || got != int(fx.betaTok.pos.Line) {
		t.Fatalf("Move Class Data[\"line\"] = %#v, want %d", data["line"], fx.betaTok.pos.Line)
	}
	if got, ok := data["character"].(int); !ok || got != fx.betaTok.byteCol {
		t.Fatalf("Move Class Data[\"character\"] = %#v, want decoded byte column %d (UTF-16 column %d)",
			data["character"], fx.betaTok.byteCol, fx.betaTok.pos.Character)
	}
	if got, _ := data["character"].(int); got == int(fx.betaTok.pos.Character) {
		t.Fatalf("Move Class Data[\"character\"] = %d is the raw UTF-16 column, want byte column %d",
			got, fx.betaTok.byteCol)
	}

	lineBytes := util.LineBytes(fx.content, int(fx.betaTok.pos.Line))
	if !strings.Contains(string(lineBytes), "class Alpha") || !strings.Contains(string(lineBytes), "class Beta") {
		t.Fatalf("fixture precondition: emoji-prefixed line %q must declare both Alpha and Beta", lineBytes)
	}
}
