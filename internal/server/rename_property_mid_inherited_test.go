package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestMidInheritedPropertyThreeLevelFamilyRename pins the PI-005 matrix gap:
// a three-level hierarchy where the middle class C inherits the property
// without redeclaring it, the grandchild G redeclares it, and a sibling S of C
// only inherits it. MemberFamily for App\P, App\C, App\G, and App\S must all
// resolve to exactly the two declarations App\P::$value and App\G::$value (no
// declaration for C or S), and a family rename invoked at any level, every
// property usage, and every typed call site must request exactly one dialog
// and yield the identical exact edit set. Other and untyped receivers stay
// untouched.
func TestMidInheritedPropertyThreeLevelFamilyRename(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	sPath := filepath.Join(root, "S.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    public function read(): int {
        return $this->value;
    }
}
`
	gSrc := `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	sSrc := `<?php
namespace App;
class S extends P {
    public function read(): int {
        return $this->value;
    }
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g, S $s, Other $o, $u): void {
    $p->value = 1;
    $c->value = 1;
    $g->value = 1;
    $s->value = 1;
    $o->value = 1;
    $u->value = 1;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, sPath, sSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Declarations are indexed before Caller so typed usages resolve.
	indexFiles(t, idx, pPath, cPath, gPath, sPath, otherPath, callerPath)

	// 1. MemberFamily must agree from every level of the hierarchy and must
	// never include a declaration for the inherited-only C or S.
	for _, class := range []string{"App\\P", "App\\C", "App\\G", "App\\S"} {
		family, err := idx.MemberFamily(class, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", class, err)
		}
		gotNames := make([]string, 0, len(family))
		for _, decl := range family {
			gotNames = append(gotNames, decl.Name)
			if decl.ParentName == "App\\C" || decl.ParentName == "App\\S" {
				t.Fatalf("MemberFamily(%s, $value) must not include a declaration for inherited-only class, got %+v", class, decl)
			}
		}
		sort.Strings(gotNames)
		wantNames := []string{"App\\G::$value", "App\\P::$value"}
		if len(gotNames) != len(wantNames) || gotNames[0] != wantNames[0] || gotNames[1] != wantNames[1] {
			t.Fatalf("MemberFamily(%s, $value) = %v, want exactly %v", class, gotNames, wantNames)
		}
	}

	valueAt := func(content, marker string, nth, offset int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		pos.Character += uint32(offset) //nolint:gosec // test fixture positions
		return pos
	}

	editSignature := func(path string, start protocol.Position, tokenLen int, newText string) string {
		t.Helper()
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			start.Line, start.Character,
			start.Line, start.Character+uint32(tokenLen), //nolint:gosec // test fixture positions
			newText)
	}

	normalize := func(byFile map[string][]protocol.TextEdit, paths []string) []string {
		t.Helper()
		known := make(map[string]bool, len(paths))
		for _, p := range paths {
			known[p] = true
		}
		out := make([]string, 0)
		for path, edits := range byFile {
			if !known[path] {
				t.Fatalf("rename produced edits for unexpected file %s: %+v", path, edits)
			}
			for _, e := range edits {
				out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
					filepath.Base(path),
					e.Range.Start.Line, e.Range.Start.Character,
					e.Range.End.Line, e.Range.End.Character,
					e.NewText))
			}
		}
		sort.Strings(out)
		return out
	}

	equalStrings := func(a, b []string) bool {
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

	fixturePaths := []string{pPath, cPath, gPath, sPath, otherPath, callerPath}

	wantEdits := []string{
		editSignature(pPath, positionOf(t, pSrc, "$value", 1), len("$value"), "$renamed"),
		editSignature(pPath, valueAt(pSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		editSignature(cPath, valueAt(cSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		editSignature(gPath, positionOf(t, gSrc, "$value", 1), len("$value"), "$renamed"),
		editSignature(gPath, valueAt(gSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		editSignature(sPath, valueAt(sSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		editSignature(callerPath, valueAt(callerSrc, "$p->value", 1, len("$p->")), len("value"), "renamed"),
		editSignature(callerPath, valueAt(callerSrc, "$c->value", 1, len("$c->")), len("value"), "renamed"),
		editSignature(callerPath, valueAt(callerSrc, "$g->value", 1, len("$g->")), len("value"), "renamed"),
		editSignature(callerPath, valueAt(callerSrc, "$s->value", 1, len("$s->")), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	otherDeclPos := positionOf(t, otherSrc, "$value", 1)
	otherUsagePos := valueAt(otherSrc, "$this->value", 1, len("$this->"))
	callerOExprPos := valueAt(callerSrc, "$o->value", 1, len("$o->"))
	callerUExprPos := valueAt(callerSrc, "$u->value", 1, len("$u->"))

	type invocation struct {
		name        string
		path        string
		content     string
		marker      string
		nth         int
		tokenOffset int
	}

	invocations := []invocation{
		{name: "P declaration", path: pPath, content: pSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "P $this->value", path: pPath, content: pSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $p->value", path: callerPath, content: callerSrc, marker: "$p->value", nth: 1, tokenOffset: len("$p->")},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1, tokenOffset: len("$c->")},
		{name: "G declaration", path: gPath, content: gSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "G $this->value", path: gPath, content: gSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $g->value", path: callerPath, content: callerSrc, marker: "$g->value", nth: 1, tokenOffset: len("$g->")},
		{name: "S $this->value", path: sPath, content: sSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $s->value", path: callerPath, content: callerSrc, marker: "$s->value", nth: 1, tokenOffset: len("$s->")},
	}

	// 2. Every invocation must prompt exactly once, produce the same exact
	// family edit set, and never touch Other or untyped receivers.
	var familyEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		dialogCalls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			dialogCalls++
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
				Position:     valueAt(inv.content, inv.marker, inv.nth, inv.tokenOffset),
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
		}
		if edit == nil {
			t.Fatalf("%s: HandleRename returned nil edit", inv.name)
		}
		if dialogCalls != 1 {
			t.Fatalf("%s: expected exactly one rename-mode dialog, got %d", inv.name, dialogCalls)
		}
		if familyEdit == nil {
			familyEdit = edit
		}

		byFile := collectRenameEdits(t, edit)
		for _, mc := range []struct {
			path string
			want int
		}{
			{pPath, 2},
			{cPath, 1},
			{gPath, 2},
			{sPath, 1},
			{otherPath, 0},
			{callerPath, 4},
		} {
			if got := len(byFile[mc.path]); got != mc.want {
				t.Fatalf("%s: edits for %s = %d, want %d: %+v",
					inv.name, filepath.Base(mc.path), got, mc.want, byFile[mc.path])
			}
		}

		{
			wantCounts := map[string]map[string]int{
				pPath:      {"$renamed": 1, "renamed": 1},
				cPath:      {"renamed": 1},
				gPath:      {"$renamed": 1, "renamed": 1},
				sPath:      {"renamed": 1},
				callerPath: {"renamed": 4},
			}
			for path, want := range wantCounts {
				got := map[string]int{}
				for _, e := range byFile[path] {
					got[e.NewText]++
				}
				for text, n := range got {
					if want[text] != n {
						t.Fatalf("%s: %s replacement %q count = %d, want %d (all: %+v)",
							inv.name, filepath.Base(path), text, n, want[text], got)
					}
				}
				if len(got) != len(want) {
					t.Fatalf("%s: %s replacement texts = %+v, want %+v",
						inv.name, filepath.Base(path), got, want)
				}
			}
		}

		// Negative cases: the unrelated Other declaration/usage and the
		// $o-> and $u-> call sites must never be renamed.
		for _, neg := range []struct {
			name string
			path string
			pos  protocol.Position
		}{
			{"Other declaration", otherPath, otherDeclPos},
			{"Other $this->value", otherPath, otherUsagePos},
			{"Caller $o->value", callerPath, callerOExprPos},
			{"Caller $u->value", callerPath, callerUExprPos},
		} {
			for _, e := range byFile[neg.path] {
				if e.Range.Start.Line == neg.pos.Line && e.Range.Start.Character == neg.pos.Character {
					t.Fatalf("%s: negative target %s was renamed: %+v", inv.name, neg.name, e)
				}
			}
		}

		gotEdits := normalize(byFile, fixturePaths)
		if !equalStrings(gotEdits, wantEdits) {
			t.Fatalf("%s: edit set differs from exact family expectation.\nwant: %v\ngot:  %v",
				inv.name, wantEdits, gotEdits)
		}
	}
	if familyEdit == nil {
		t.Fatal("expected at least one family rename edit")
	}

	// 3. The unrelated Other class must keep an isolated single-declaration
	// family: no dialog, and only Other plus its typed call site change.
	{
		dialogCalls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			dialogCalls++
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(otherPath)},
				Position:     valueAt(otherSrc, "$value", 1, 1),
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("Other declaration: HandleRename failed: %v", err)
		}
		if edit == nil {
			t.Fatal("Other declaration: HandleRename returned nil edit")
		}
		if dialogCalls != 0 {
			t.Fatalf("Other declaration: isolated property family must not prompt a dialog, got %d call(s)", dialogCalls)
		}
		byFile := collectRenameEdits(t, edit)
		if got := len(byFile[otherPath]); got != 2 {
			t.Fatalf("Other declaration: Other.php edits = %d, want 2: %+v", got, byFile[otherPath])
		}
		if got := len(byFile[callerPath]); got != 1 {
			t.Fatalf("Other declaration: Caller.php edits = %d, want 1: %+v", got, byFile[callerPath])
		}
		for _, path := range []string{pPath, cPath, gPath, sPath} {
			if got := len(byFile[path]); got != 0 {
				t.Fatalf("Other declaration: must not edit %s, got %+v", filepath.Base(path), byFile[path])
			}
		}
		wantIsolated := []string{
			editSignature(otherPath, otherDeclPos, len("$value"), "$renamed"),
			editSignature(otherPath, otherUsagePos, len("value"), "renamed"),
			editSignature(callerPath, callerOExprPos, len("value"), "renamed"),
		}
		sort.Strings(wantIsolated)
		if got := normalize(byFile, fixturePaths); !equalStrings(got, wantIsolated) {
			t.Fatalf("Other declaration: unexpected isolated edit set.\nwant: %v\ngot:  %v", wantIsolated, got)
		}
	}

	// Nothing above may have modified the files before the explicit apply.
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"P.php", pPath, pSrc},
		{"C.php", cPath, cSrc},
		{"G.php", gPath, gSrc},
		{"S.php", sPath, sSrc},
		{"Other.php", otherPath, otherSrc},
		{"Caller.php", callerPath, callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}

	// 4. Apply one positive edit and verify the exact on-disk result. In
	// particular C and S must end up using $this->renamed without any new
	// declaration being created for them.
	applyWorkspaceEditOnDisk(t, familyEdit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C extends P {
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantG := `<?php
namespace App;
class G extends C {
    public int $renamed = 0;
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantS := `<?php
namespace App;
class S extends P {
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, G $g, S $s, Other $o, $u): void {
    $p->renamed = 1;
    $c->renamed = 1;
    $g->renamed = 1;
    $s->renamed = 1;
    $o->value = 1;
    $u->value = 1;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"P.php", pPath, wantP},
		{"C.php", cPath, wantC},
		{"G.php", gPath, wantG},
		{"S.php", sPath, wantS},
		{"Other.php", otherPath, otherSrc},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after three-level family property rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}
}
