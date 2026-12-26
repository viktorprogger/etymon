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

// TestRenamePropertyFamilyInheritanceChainFromEveryLevel pins the property
// member-family contract across a multi-level inheritance chain. The property
// is redeclared in P, C, G, and a sibling branch, and referenced through
// `$this->value`, typed receivers, and an unrelated same-named property.
// Rename invoked at any declaration, property usage, or typed call site must
// produce the exact same family edit set, leaving same-named methods, the
// unrelated class, and untyped receivers alone.
func TestRenamePropertyFamilyInheritanceChainFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	sibPath := filepath.Join(root, "Sib.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function value(): void {
        $this->value = 1;
        $this->value();
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    public int $value = 0;
    public function value(): void {
        $this->value = 1;
        $this->value();
    }
}
`
	gSrc := `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function value(): void {
        $this->value = 1;
        $this->value();
    }
}
`
	sibSrc := `<?php
namespace App;
class Sib extends P {
    public int $value = 0;
    public function value(): void {
        $this->value = 1;
        $this->value();
    }
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public int $value = 0;
    public function value(): void {
        $this->value = 1;
        $this->value();
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g, Sib $s, Other $o, $untyped): void {
    $p->value = 1;
    $c->value = 1;
    $g->value = 1;
    $s->value = 1;
    $o->value = 1;
    $untyped->value = 1;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, sibPath, sibSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Declarations are indexed before Caller so typed usages resolve.
	indexFiles(t, idx, pPath, cPath, gPath, sibPath, otherPath, callerPath)

	hierarchyPosition := func(content, marker string, nth, offset int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		pos.Character += uint32(offset) //nolint:gosec // test fixture positions
		return pos
	}

	hierarchyEditString := func(path string, start protocol.Position, tokenLen int, newText string) string {
		t.Helper()
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			start.Line, start.Character,
			start.Line, start.Character+uint32(tokenLen), //nolint:gosec // test fixture positions
			newText)
	}

	hierarchyNormalize := func(byFile map[string][]protocol.TextEdit, paths []string) []string {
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
			if len(edits) == 0 {
				continue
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

	hierarchyEqualStrings := func(a, b []string) bool {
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

	type hierarchyInvocation struct {
		name        string
		path        string
		content     string
		marker      string
		nth         int
		tokenOffset int
	}

	invocations := []hierarchyInvocation{
		{name: "P declaration", path: pPath, content: pSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "C declaration", path: cPath, content: cSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "G declaration", path: gPath, content: gSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "Sib declaration", path: sibPath, content: sibSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "P $this->value", path: pPath, content: pSrc, marker: "$this->value = 1;", nth: 1, tokenOffset: len("$this->")},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value = 1;", nth: 1, tokenOffset: len("$this->")},
		{name: "G $this->value", path: gPath, content: gSrc, marker: "$this->value = 1;", nth: 1, tokenOffset: len("$this->")},
		{name: "Sib $this->value", path: sibPath, content: sibSrc, marker: "$this->value = 1;", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $p->value", path: callerPath, content: callerSrc, marker: "$p->value", nth: 1, tokenOffset: len("$p->")},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1, tokenOffset: len("$c->")},
		{name: "Caller $g->value", path: callerPath, content: callerSrc, marker: "$g->value", nth: 1, tokenOffset: len("$g->")},
		{name: "Caller $s->value", path: callerPath, content: callerSrc, marker: "$s->value", nth: 1, tokenOffset: len("$s->")},
	}

	fixturePaths := []string{pPath, cPath, gPath, sibPath, otherPath, callerPath}

	wantEdits := []string{
		hierarchyEditString(pPath, positionOf(t, pSrc, "$value", 1), len("$value"), "$renamed"),
		hierarchyEditString(pPath, hierarchyPosition(pSrc, "$this->value = 1;", 1, len("$this->")), len("value"), "renamed"),
		hierarchyEditString(cPath, positionOf(t, cSrc, "$value", 1), len("$value"), "$renamed"),
		hierarchyEditString(cPath, hierarchyPosition(cSrc, "$this->value = 1;", 1, len("$this->")), len("value"), "renamed"),
		hierarchyEditString(gPath, positionOf(t, gSrc, "$value", 1), len("$value"), "$renamed"),
		hierarchyEditString(gPath, hierarchyPosition(gSrc, "$this->value = 1;", 1, len("$this->")), len("value"), "renamed"),
		hierarchyEditString(sibPath, positionOf(t, sibSrc, "$value", 1), len("$value"), "$renamed"),
		hierarchyEditString(sibPath, hierarchyPosition(sibSrc, "$this->value = 1;", 1, len("$this->")), len("value"), "renamed"),
		hierarchyEditString(callerPath, hierarchyPosition(callerSrc, "$p->value", 1, len("$p->")), len("value"), "renamed"),
		hierarchyEditString(callerPath, hierarchyPosition(callerSrc, "$c->value", 1, len("$c->")), len("value"), "renamed"),
		hierarchyEditString(callerPath, hierarchyPosition(callerSrc, "$g->value", 1, len("$g->")), len("value"), "renamed"),
		hierarchyEditString(callerPath, hierarchyPosition(callerSrc, "$s->value", 1, len("$s->")), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	var familyEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
				Position:     hierarchyPosition(inv.content, inv.marker, inv.nth, inv.tokenOffset),
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
		}
		if edit == nil {
			t.Fatalf("%s: HandleRename returned nil edit", inv.name)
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
			{cPath, 2},
			{gPath, 2},
			{sibPath, 2},
			{otherPath, 0},
			{callerPath, 4},
		} {
			if got := len(byFile[mc.path]); got != mc.want {
				t.Fatalf("%s: edits for %s = %d, want %d: %+v",
					inv.name, filepath.Base(mc.path), got, mc.want, byFile[mc.path])
			}
		}
		for _, path := range []string{pPath, cPath, gPath, sibPath} {
			counts := map[string]int{}
			for _, e := range byFile[path] {
				counts[e.NewText]++
			}
			if counts["$renamed"] != 1 || counts["renamed"] != 1 || len(counts) != 2 {
				t.Fatalf("%s: %s replacement texts = %+v, want one $renamed declaration and one renamed usage",
					inv.name, filepath.Base(path), counts)
			}
		}
		for _, e := range byFile[callerPath] {
			if e.NewText != "renamed" {
				t.Fatalf("%s: Caller edit must be a usage rename, got %+v", inv.name, e)
			}
		}

		gotEdits := hierarchyNormalize(byFile, fixturePaths)
		if !hierarchyEqualStrings(gotEdits, wantEdits) {
			t.Fatalf("%s: edit set differs from exact family expectation.\nwant: %v\ngot:  %v", inv.name, wantEdits, gotEdits)
		}
	}

	if familyEdit == nil {
		t.Fatal("expected at least one family rename edit")
	}

	prepared, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
			Position:     hierarchyPosition(pSrc, "$value", 1, 1),
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename at P::$value failed: %v", err)
	}
	preparedMap, ok := prepared.(map[string]any)
	if !ok {
		t.Fatalf("expected prepare rename map at P::$value, got %+v", prepared)
	}
	if placeholder, _ := preparedMap["placeholder"].(string); placeholder != "$value" {
		t.Fatalf("prepare rename placeholder at P::$value = %q, want %q", placeholder, "$value")
	}

	applyWorkspaceEditOnDisk(t, familyEdit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function value(): void {
        $this->renamed = 1;
        $this->value();
    }
}
`
	wantC := `<?php
namespace App;
class C extends P {
    public int $renamed = 0;
    public function value(): void {
        $this->renamed = 1;
        $this->value();
    }
}
`
	wantG := `<?php
namespace App;
class G extends C {
    public int $renamed = 0;
    public function value(): void {
        $this->renamed = 1;
        $this->value();
    }
}
`
	wantSib := `<?php
namespace App;
class Sib extends P {
    public int $renamed = 0;
    public function value(): void {
        $this->renamed = 1;
        $this->value();
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, G $g, Sib $s, Other $o, $untyped): void {
    $p->renamed = 1;
    $c->renamed = 1;
    $g->renamed = 1;
    $s->renamed = 1;
    $o->value = 1;
    $untyped->value = 1;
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
		{"Sib.php", sibPath, wantSib},
		{"Other.php", otherPath, otherSrc},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after family property rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}
}

// TestRenamePropertyInheritedWithoutRedeclaration pins the single-declaration
// inherited property case: P declares $value, C and G inherit it without
// redeclaring, and all usages resolve back to App\P::$value. MemberFamily has
// length 1, so rename must never prompt for the family mode dialog and every
// invocation must rewrite the same declaration, inherited usages, and typed
// call sites.
func TestRenamePropertyInheritedWithoutRedeclaration(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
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
    public function read(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g): void {
    $p->value = 1;
    $c->value = 1;
    $g->value = 1;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, pPath, cPath, gPath, callerPath)

	family, err := idx.MemberFamily("App\\C", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\C, $value) failed: %v", err)
	}
	if len(family) != 1 || family[0].Name != "App\\P::$value" || family[0].ParentName != "App\\P" {
		t.Fatalf("MemberFamily(App\\C, $value) = %+v, want exactly the inherited declaration App\\P::$value", family)
	}

	inheritedPosition := func(content, marker string, nth, offset int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		pos.Character += uint32(offset) //nolint:gosec // test fixture positions
		return pos
	}

	inheritedEditString := func(path string, start protocol.Position, tokenLen int, newText string) string {
		t.Helper()
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			start.Line, start.Character,
			start.Line, start.Character+uint32(tokenLen), //nolint:gosec // test fixture positions
			newText)
	}

	inheritedNormalize := func(byFile map[string][]protocol.TextEdit, paths []string) []string {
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

	inheritedEqualStrings := func(a, b []string) bool {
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

	type inheritedInvocation struct {
		name        string
		path        string
		content     string
		marker      string
		nth         int
		tokenOffset int
	}

	invocations := []inheritedInvocation{
		{name: "P declaration", path: pPath, content: pSrc, marker: "$value", nth: 1, tokenOffset: 1},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "G $this->value", path: gPath, content: gSrc, marker: "$this->value", nth: 1, tokenOffset: len("$this->")},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1, tokenOffset: len("$c->")},
		{name: "Caller $g->value", path: callerPath, content: callerSrc, marker: "$g->value", nth: 1, tokenOffset: len("$g->")},
	}

	fixturePaths := []string{pPath, cPath, gPath, callerPath}

	wantEdits := []string{
		inheritedEditString(pPath, positionOf(t, pSrc, "$value", 1), len("$value"), "$renamed"),
		inheritedEditString(pPath, inheritedPosition(pSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		inheritedEditString(cPath, inheritedPosition(cSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		inheritedEditString(gPath, inheritedPosition(gSrc, "$this->value", 1, len("$this->")), len("value"), "renamed"),
		inheritedEditString(callerPath, inheritedPosition(callerSrc, "$p->value", 1, len("$p->")), len("value"), "renamed"),
		inheritedEditString(callerPath, inheritedPosition(callerSrc, "$c->value", 1, len("$c->")), len("value"), "renamed"),
		inheritedEditString(callerPath, inheritedPosition(callerSrc, "$g->value", 1, len("$g->")), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	dialogCalls := 0
	countingCtx := &glsp.Context{Call: func(method string, params any, result any) {
		dialogCalls++
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}

	var inheritedEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		callsBefore := dialogCalls
		edit, err := ts.HandleRename(countingCtx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
				Position:     inheritedPosition(inv.content, inv.marker, inv.nth, inv.tokenOffset),
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
		}
		if edit == nil {
			t.Fatalf("%s: HandleRename returned nil edit", inv.name)
		}
		if dialogCalls != callsBefore {
			t.Fatalf("%s: single-declaration inherited property family must not request a dialog, got %d call(s)",
				inv.name, dialogCalls-callsBefore)
		}
		if inheritedEdit == nil {
			inheritedEdit = edit
		}

		byFile := collectRenameEdits(t, edit)
		for _, mc := range []struct {
			path string
			want int
		}{
			{pPath, 2},
			{cPath, 1},
			{gPath, 1},
			{callerPath, 3},
		} {
			if got := len(byFile[mc.path]); got != mc.want {
				t.Fatalf("%s: edits for %s = %d, want %d: %+v",
					inv.name, filepath.Base(mc.path), got, mc.want, byFile[mc.path])
			}
		}
		pCounts := map[string]int{}
		for _, e := range byFile[pPath] {
			pCounts[e.NewText]++
		}
		if pCounts["$renamed"] != 1 || pCounts["renamed"] != 1 || len(pCounts) != 2 {
			t.Fatalf("%s: P.php replacement texts = %+v, want one $renamed declaration and one renamed usage",
				inv.name, pCounts)
		}
		for _, path := range []string{cPath, gPath, callerPath} {
			for _, e := range byFile[path] {
				if e.NewText != "renamed" {
					t.Fatalf("%s: %s edit must rename a usage to renamed, got %+v",
						inv.name, filepath.Base(path), e)
				}
			}
		}

		gotEdits := inheritedNormalize(byFile, fixturePaths)
		if !inheritedEqualStrings(gotEdits, wantEdits) {
			t.Fatalf("%s: edit set differs from exact inherited property expectation.\nwant: %v\ngot:  %v",
				inv.name, wantEdits, gotEdits)
		}
	}
	if dialogCalls != 0 {
		t.Fatalf("inherited single-declaration property rename requested %d dialog(s), want 0", dialogCalls)
	}
	if inheritedEdit == nil {
		t.Fatal("expected at least one inherited property rename edit")
	}

	applyWorkspaceEditOnDisk(t, inheritedEdit)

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
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, G $g): void {
    $p->renamed = 1;
    $c->renamed = 1;
    $g->renamed = 1;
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
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after inherited property rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}
}

// TestRenamePropertySingleModeDoesNotCrossHierarchy pins the nil-context
// single-mode behavior for a redeclared property: even though MemberFamily
// spans P and C, a nil client context selects single-declaration rename. Only
// P's declaration, P's own usage, and P-typed call sites may change; C's
// redeclaration, its own usage, and C-typed call sites stay untouched.
func TestRenamePropertySingleModeDoesNotCrossHierarchy(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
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
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c): void {
    $p->value = 1;
    $c->value = 1;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, pPath, cPath, callerPath)

	singlePosition := func(content, marker string, nth, offset int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		pos.Character += uint32(offset) //nolint:gosec // test fixture positions
		return pos
	}

	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
			Position:     singlePosition(pSrc, "$value", 1, 1),
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename(nil) at P declaration failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename(nil) at P declaration returned nil edit")
	}

	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[pPath]); got != 2 {
		t.Fatalf("single-mode rename edits for P.php = %d, want 2: %+v", got, byFile[pPath])
	}
	pCounts := map[string]int{}
	for _, e := range byFile[pPath] {
		pCounts[e.NewText]++
	}
	if pCounts["$renamed"] != 1 || pCounts["renamed"] != 1 || len(pCounts) != 2 {
		t.Fatalf("single-mode P.php replacement texts = %+v, want one $renamed declaration and one renamed usage", pCounts)
	}
	if got := len(byFile[cPath]); got != 0 {
		t.Fatalf("single-mode rename must not edit redeclaring child C.php: %+v", byFile[cPath])
	}
	callerEdits := byFile[callerPath]
	if len(callerEdits) != 1 {
		t.Fatalf("single-mode rename Caller.php edits = %d, want 1: %+v", len(callerEdits), callerEdits)
	}
	if callerEdits[0].NewText != "renamed" {
		t.Fatalf("single-mode Caller.php edit must rename usage to renamed, got %+v", callerEdits[0])
	}
	wantCallerStart := singlePosition(callerSrc, "$p->value", 1, len("$p->"))
	wantCallerRange := protocol.Range{
		Start: wantCallerStart,
		End: protocol.Position{
			Line:      wantCallerStart.Line,
			Character: wantCallerStart.Character + uint32(len("value")), //nolint:gosec // test fixture positions
		},
	}
	if callerEdits[0].Range != wantCallerRange {
		t.Fatalf("single-mode Caller.php edit must target $p->value %+v, got %+v", wantCallerRange, callerEdits[0].Range)
	}

	applyWorkspaceEditOnDisk(t, edit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c): void {
    $p->renamed = 1;
    $c->value = 1;
}
`
	if got := readTestFile(t, pPath); got != wantP {
		t.Fatalf("unexpected P.php after single-mode property rename.\nwant:\n%s\ngot:\n%s", wantP, got)
	}
	if got := readTestFile(t, cPath); got != cSrc {
		t.Fatalf("single-mode rename must leave C.php byte-identical.\nwant:\n%s\ngot:\n%s", cSrc, got)
	}
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("unexpected Caller.php after single-mode property rename.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
}
