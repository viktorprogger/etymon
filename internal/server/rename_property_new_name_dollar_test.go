package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// renamePropertyNewNameDollarPosition locates marker in content and moves the
// cursor offset bytes into it, so tests can target either the `$` of a
// property declaration (`$value`) or the bare identifier of a member access
// (`$this->value`, `$p->value`).
func renamePropertyNewNameDollarPosition(
	t *testing.T,
	content, marker string,
	nth, offset int,
) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	return pos
}

func renamePropertyNewNameDollarEditString(
	path string,
	start protocol.Position,
	tokenLen int,
	newText string,
) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(filepath.Clean(path)),
		start.Line, start.Character,
		start.Line, start.Character+uint32(tokenLen), //nolint:gosec // ASCII test fixture positions
		newText)
}

func renamePropertyNewNameDollarNormalize(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
	fixturePaths []string,
) []string {
	t.Helper()
	known := make(map[string]bool, len(fixturePaths))
	for _, path := range fixturePaths {
		known[filepath.Clean(path)] = true
	}
	byFile := collectRenameEdits(t, edit)
	out := make([]string, 0)
	for path, edits := range byFile {
		cleanPath := filepath.Clean(path)
		if !known[cleanPath] {
			t.Fatalf("rename produced edits for unexpected file %s: %+v", path, edits)
		}
		for _, e := range edits {
			if e.Range.Start.Line != e.Range.End.Line {
				t.Fatalf("rename edit must stay on one line: %+v", e)
			}
			tokenLen := int(e.Range.End.Character - e.Range.Start.Character)
			out = append(out, renamePropertyNewNameDollarEditString(
				cleanPath, e.Range.Start, tokenLen, e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

func renamePropertyNewNameDollarEqualStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestRenamePropertyNewNameDollarFamilyRenameInsertsSingleDollar pins the
// property rename contract when the client supplies a leading `$` in
// NewName (`$renamed`) and explicitly selects the whole-family mode in the
// dialog. P declares `$value`, C extends P and compatibly redeclares it, and
// both carry a same-named `value` method plus an unrelated Other class.
// Declaration edits must insert exactly `$renamed` (never `$$renamed`), while
// property usage and typed call-site edits must insert bare `renamed` (never
// `$renamed`/`$$renamed`). The family dialog must fire exactly once; the
// same-named methods, untyped receivers, and Other must remain untouched.
func TestRenamePropertyNewNameDollarFamilyRenameInsertsSingleDollar(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function value(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, Other $o, $u): void {
    echo $p->value;
    echo $c->value;
    echo $o->value;
    echo $u->value;
    $p->value();
    $c->value();
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Declarations are indexed before Caller so typed call sites resolve.
	indexFiles(t, idx, pPath, cPath, otherPath, callerPath)

	family, err := idx.MemberFamily("App\\P", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\P, $value) failed: %v", err)
	}
	familyNames := make([]string, 0, len(family))
	for _, decl := range family {
		familyNames = append(familyNames, decl.Name)
	}
	sort.Strings(familyNames)
	wantFamily := []string{"App\\C::$value", "App\\P::$value"}
	if !renamePropertyNewNameDollarEqualStrings(familyNames, wantFamily) {
		t.Fatalf("MemberFamily(App\\P, $value) = %v, want %v", familyNames, wantFamily)
	}

	fixturePaths := []string{pPath, cPath, otherPath, callerPath}

	declEdit := func(path, src string) string {
		t.Helper()
		start := renamePropertyNewNameDollarPosition(t, src, "$value", 1, 0)
		return renamePropertyNewNameDollarEditString(path, start, len("$value"), "$renamed")
	}
	usageEdit := func(path, src, marker string, nth, offset int) string {
		t.Helper()
		start := renamePropertyNewNameDollarPosition(t, src, marker, nth, offset)
		return renamePropertyNewNameDollarEditString(path, start, len("value"), "renamed")
	}
	wantEdits := []string{
		declEdit(pPath, pSrc),
		usageEdit(pPath, pSrc, "$this->value", 1, len("$this->")),
		declEdit(cPath, cSrc),
		usageEdit(cPath, cSrc, "$this->value", 1, len("$this->")),
		usageEdit(callerPath, callerSrc, "$p->value;", 1, len("$p->")),
		usageEdit(callerPath, callerSrc, "$c->value;", 1, len("$c->")),
	}
	sort.Strings(wantEdits)

	dialogCalls := 0
	var dialogMethod string
	var dialogParams any
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		dialogCalls++
		dialogMethod = method
		dialogParams = params
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}

	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
			Position:     renamePropertyNewNameDollarPosition(t, pSrc, "$value", 1, 1),
		},
		NewName: "$renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename at P::$value with NewName %q failed: %v", "$renamed", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename at P::$value with NewName %q returned nil edit", "$renamed")
	}

	if dialogCalls != 1 {
		t.Fatalf("family property rename requested %d dialog call(s), want exactly 1", dialogCalls)
	}
	if dialogMethod != string(protocol.ServerWindowShowMessageRequest) {
		t.Fatalf("dialog method = %q, want %q", dialogMethod, protocol.ServerWindowShowMessageRequest)
	}
	params, ok := dialogParams.(protocol.ShowMessageRequestParams)
	if !ok {
		t.Fatalf("dialog params type = %T, want protocol.ShowMessageRequestParams", dialogParams)
	}
	wantActions := []string{"Rename this method only", "Rename method and all overrides"}
	if len(params.Actions) != len(wantActions) {
		t.Fatalf("dialog actions = %+v, want %v", params.Actions, wantActions)
	}
	for i, wantAction := range wantActions {
		if params.Actions[i].Title != wantAction {
			t.Fatalf("dialog action[%d] = %q, want %q", i, params.Actions[i].Title, wantAction)
		}
	}

	byFile := collectRenameEdits(t, edit)
	for _, mc := range []struct {
		name string
		path string
		want int
	}{
		{"P.php", pPath, 2},
		{"C.php", cPath, 2},
		{"Other.php", otherPath, 0},
		{"Caller.php", callerPath, 2},
	} {
		if got := len(byFile[mc.path]); got != mc.want {
			t.Fatalf("%s edits = %d, want %d: %+v", mc.name, got, mc.want, byFile[mc.path])
		}
	}

	for _, path := range []string{pPath, cPath} {
		var decls, usages int
		wantDeclWidth := uint32(len("$value")) //nolint:gosec // ASCII test fixture positions
		wantUsageWidth := uint32(len("value")) //nolint:gosec // ASCII test fixture positions
		for _, e := range byFile[path] {
			width := e.Range.End.Character - e.Range.Start.Character
			switch e.NewText {
			case "$renamed":
				decls++
				if width != wantDeclWidth {
					t.Fatalf("%s declaration edit range width = %d, want %d: %+v",
						filepath.Base(path), width, wantDeclWidth, e)
				}
			case "renamed":
				usages++
				if width != wantUsageWidth {
					t.Fatalf("%s usage edit range width = %d, want %d: %+v",
						filepath.Base(path), width, wantUsageWidth, e)
				}
			default:
				t.Fatalf("%s unexpected replacement text %q: %+v", filepath.Base(path), e.NewText, e)
			}
		}
		if decls != 1 || usages != 1 {
			t.Fatalf("%s replacement counts = {%q: %d, %q: %d}, want one declaration `$renamed` and one usage `renamed`",
				filepath.Base(path), "$renamed", decls, "renamed", usages)
		}
	}
	for _, e := range byFile[callerPath] {
		if e.NewText != "renamed" {
			t.Fatalf("Caller typed call-site edit must insert bare `renamed`, got %+v", e)
		}
		if strings.HasPrefix(e.NewText, "$") {
			t.Fatalf("Caller typed call-site edit must never insert `$renamed` or `$$renamed`, got %+v", e)
		}
	}
	for path, edits := range byFile {
		for _, e := range edits {
			if strings.Contains(e.NewText, "$$") {
				t.Fatalf("%s produced a double-dollar replacement %q: %+v", filepath.Base(path), e.NewText, e)
			}
		}
	}

	gotEdits := renamePropertyNewNameDollarNormalize(t, edit, fixturePaths)
	if !renamePropertyNewNameDollarEqualStrings(gotEdits, wantEdits) {
		t.Fatalf("edit set differs from exact family expectation.\nwant: %v\ngot:  %v", wantEdits, gotEdits)
	}

	applyWorkspaceEditOnDisk(t, edit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function value(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C extends P {
    public int $renamed = 0;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, Other $o, $u): void {
    echo $p->renamed;
    echo $c->renamed;
    echo $o->value;
    echo $u->value;
    $p->value();
    $c->value();
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"P.php", pPath, wantP},
		{"C.php", cPath, wantC},
		{"Other.php", otherPath, otherSrc},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after leading-dollar family property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}
}
