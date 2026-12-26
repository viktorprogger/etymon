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

// TestAsymmetricSharedTraitPropertyFamilyFromEveryLevel pins the property
// member-family contract when a trait declares a property and one using class
// redeclares it compatibly while another does not. The property family for
// `$value` must be exactly {App\T::$value, App\A::$value}; B, C, and D inherit
// T's declaration and never introduce new declarations. Rename invoked from
// any declaration, `$this->value` usage, or typed call site must prompt exactly
// once and produce the identical family edit set, leaving the unrelated class
// and untyped receiver untouched.
func TestAsymmetricSharedTraitPropertyFamilyFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	tPath := filepath.Join(root, "T.php")
	aPath := filepath.Join(root, "A.php")
	bPath := filepath.Join(root, "B.php")
	cPath := filepath.Join(root, "C.php")
	dPath := filepath.Join(root, "D.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	tSrc := `<?php
namespace App;
trait T {
    public int $value = 0;
    public function readT(): int {
        return $this->value;
    }
}
`
	aSrc := `<?php
namespace App;
class A {
    use T;
    public int $value = 0;
    public function readA(): int {
        return $this->value;
    }
}
`
	bSrc := `<?php
namespace App;
class B {
    use T;
    public function readB(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends A {
    public function readC(): int {
        return $this->value;
    }
}
`
	dSrc := `<?php
namespace App;
class D extends B {
    public function readD(): int {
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
function touch(A $a, B $b, C $c, D $d, Other $o, $u): void {
    echo $a->value;
    echo $b->value;
    echo $c->value;
    echo $d->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, tPath, tSrc)
	writeFile(t, aPath, aSrc)
	writeFile(t, bPath, bSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, dPath, dSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Trait T is indexed before its users so the family closure resolves.
	indexFiles(t, idx, tPath, aPath, bPath, cPath, dPath, otherPath, callerPath)

	// Family closure: only T and A declare the property; B/C/D inherit it.
	wantFamily := []string{"App\\A::$value", "App\\T::$value"}
	sort.Strings(wantFamily)
	for _, owner := range []string{"App\\T", "App\\A", "App\\B", "App\\C", "App\\D"} {
		family, err := idx.MemberFamily(owner, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", owner, err)
		}
		names := make([]string, 0, len(family))
		for _, symbol := range family {
			names = append(names, symbol.Name)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != strings.Join(wantFamily, ",") {
			t.Fatalf("MemberFamily(%s, $value) = %v, want exactly %v", owner, names, wantFamily)
		}
	}
	otherFamily, err := idx.MemberFamily("App\\Other", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\Other, $value) failed: %v", err)
	}
	if len(otherFamily) != 1 || otherFamily[0].Name != "App\\Other::$value" {
		t.Fatalf("MemberFamily(App\\Other, $value) = %+v, want isolated App\\Other::$value", otherFamily)
	}

	// asymmetricSharedTraitAtValue positions the cursor on the `value`
	// identifier token: marker locates the surrounding declaration/access and
	// the offset inside the marker lands on the member name, never on `$` or
	// `->`.
	asymmetricSharedTraitAtValue := func(t *testing.T, content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		off := strings.LastIndex(marker, "value")
		if off < 0 {
			t.Fatalf("marker %q must contain the value token", marker)
		}
		pos.Character += uint32(off) //nolint:gosec // test fixture positions
		return pos
	}

	// asymmetricSharedTraitNormalize flattens an edit set into sorted entries
	// so every entry point can be compared exactly.
	asymmetricSharedTraitNormalize := func(t *testing.T, edit *protocol.WorkspaceEdit, fixturePaths []string) []string {
		t.Helper()
		known := make(map[string]bool, len(fixturePaths))
		for _, p := range fixturePaths {
			known[p] = true
		}
		byFile := collectRenameEdits(t, edit)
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

	asymmetricSharedTraitEditCounts := func(t *testing.T, edit *protocol.WorkspaceEdit) map[string]map[string]int {
		t.Helper()
		counts := make(map[string]map[string]int)
		for path, edits := range collectRenameEdits(t, edit) {
			base := filepath.Base(path)
			if counts[base] == nil {
				counts[base] = make(map[string]int)
			}
			for _, e := range edits {
				counts[base][e.NewText]++
			}
		}
		return counts
	}

	asymmetricSharedTraitEqualCounts := func(a, b map[string]int) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if b[k] != v {
				return false
			}
		}
		return true
	}

	// asymmetricSharedTraitRename runs HandleRename with a counting dialog
	// context that picks the family option. Every invocation must prompt once
	// because the family has two declarations.
	asymmetricSharedTraitRename := func(t *testing.T, path, content, marker string, nth int) (*protocol.WorkspaceEdit, int) {
		t.Helper()
		dialogCalls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			dialogCalls++
			if method != string(protocol.ServerWindowShowMessageRequest) {
				t.Errorf("HandleRename at %s:%s issued unexpected client request %q", filepath.Base(path), marker, method)
			}
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
				Position:     asymmetricSharedTraitAtValue(t, content, marker, nth),
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("HandleRename at %s:%s failed: %v", filepath.Base(path), marker, err)
		}
		if edit == nil {
			t.Fatalf("HandleRename at %s:%s returned nil edit", filepath.Base(path), marker)
		}
		return edit, dialogCalls
	}

	fixturePaths := []string{tPath, aPath, bPath, cPath, dPath, otherPath, callerPath}

	type asymmetricSharedTraitInvocation struct {
		name    string
		path    string
		content string
		marker  string
		nth     int
	}
	invocations := []asymmetricSharedTraitInvocation{
		{name: "T declaration", path: tPath, content: tSrc, marker: "public int $value", nth: 1},
		{name: "T usage", path: tPath, content: tSrc, marker: "$this->value", nth: 1},
		{name: "A declaration", path: aPath, content: aSrc, marker: "public int $value", nth: 1},
		{name: "A usage", path: aPath, content: aSrc, marker: "$this->value", nth: 1},
		{name: "B usage", path: bPath, content: bSrc, marker: "$this->value", nth: 1},
		{name: "C usage", path: cPath, content: cSrc, marker: "$this->value", nth: 1},
		{name: "D usage", path: dPath, content: dSrc, marker: "$this->value", nth: 1},
		{name: "Caller $a->value", path: callerPath, content: callerSrc, marker: "$a->value", nth: 1},
		{name: "Caller $b->value", path: callerPath, content: callerSrc, marker: "$b->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
		{name: "Caller $d->value", path: callerPath, content: callerSrc, marker: "$d->value", nth: 1},
	}

	var firstNormalized []string
	var positiveEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		edit, dialogCalls := asymmetricSharedTraitRename(t, inv.path, inv.content, inv.marker, inv.nth)
		if dialogCalls != 1 {
			t.Fatalf("%s: dialog Call invoked %d times, want exactly 1 because family len=2", inv.name, dialogCalls)
		}
		normalized := asymmetricSharedTraitNormalize(t, edit, fixturePaths)
		if firstNormalized == nil {
			firstNormalized = normalized
			positiveEdit = edit
		} else if got, want := normalized, firstNormalized; strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: edit set differs from the T-declaration invocation.\nwant: %v\ngot:  %v", inv.name, want, got)
		}

		counts := asymmetricSharedTraitEditCounts(t, edit)
		wantCounts := map[string]map[string]int{
			"T.php":      {"$renamed": 1, "renamed": 1},
			"A.php":      {"$renamed": 1, "renamed": 1},
			"B.php":      {"renamed": 1},
			"C.php":      {"renamed": 1},
			"D.php":      {"renamed": 1},
			"Caller.php": {"renamed": 4},
		}
		if len(counts) != len(wantCounts) {
			t.Fatalf("%s: unexpected files in edit set: %+v", inv.name, counts)
		}
		for file, want := range wantCounts {
			if got := counts[file]; !asymmetricSharedTraitEqualCounts(got, want) {
				t.Fatalf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
			}
		}
		if _, ok := counts["Other.php"]; ok {
			t.Fatalf("%s: unrelated Other.php must not be edited: %+v", inv.name, counts["Other.php"])
		}

		// Exact negative call sites: $o->value and $u->value must not receive
		// edits.
		byFile := collectRenameEdits(t, edit)
		for _, expr := range []string{"$o->value", "$u->value"} {
			negativePos := asymmetricSharedTraitAtValue(t, callerSrc, expr, 1)
			for _, e := range byFile[callerPath] {
				if e.Range.Start.Line == negativePos.Line && e.Range.Start.Character == negativePos.Character {
					t.Fatalf("%s: negative call site %s was renamed: %+v", inv.name, expr, e)
				}
			}
		}
	}

	// Expected exact normalized edit set for the shared trait/asymmetric
	// redeclaration family.
	editString := func(path string, start protocol.Position, tokenLen int, newText string) string {
		t.Helper()
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			start.Line, start.Character,
			start.Line, start.Character+uint32(tokenLen), //nolint:gosec // test fixture positions
			newText)
	}
	wantEdits := []string{
		editString(tPath, positionOf(t, tSrc, "$value", 1), len("$value"), "$renamed"),
		editString(tPath, asymmetricSharedTraitAtValue(t, tSrc, "$this->value", 1), len("value"), "renamed"),
		editString(aPath, positionOf(t, aSrc, "$value", 1), len("$value"), "$renamed"),
		editString(aPath, asymmetricSharedTraitAtValue(t, aSrc, "$this->value", 1), len("value"), "renamed"),
		editString(bPath, asymmetricSharedTraitAtValue(t, bSrc, "$this->value", 1), len("value"), "renamed"),
		editString(cPath, asymmetricSharedTraitAtValue(t, cSrc, "$this->value", 1), len("value"), "renamed"),
		editString(dPath, asymmetricSharedTraitAtValue(t, dSrc, "$this->value", 1), len("value"), "renamed"),
		editString(callerPath, asymmetricSharedTraitAtValue(t, callerSrc, "$a->value", 1), len("value"), "renamed"),
		editString(callerPath, asymmetricSharedTraitAtValue(t, callerSrc, "$b->value", 1), len("value"), "renamed"),
		editString(callerPath, asymmetricSharedTraitAtValue(t, callerSrc, "$c->value", 1), len("value"), "renamed"),
		editString(callerPath, asymmetricSharedTraitAtValue(t, callerSrc, "$d->value", 1), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)
	if got, want := firstNormalized, wantEdits; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("unexpected family edit set.\nwant: %v\ngot:  %v", want, got)
	}

	// Nothing above may have modified the files before the explicit apply.
	for _, tc := range []struct {
		path string
		src  string
	}{
		{tPath, tSrc}, {aPath, aSrc}, {bPath, bSrc}, {cPath, cSrc},
		{dPath, dSrc}, {otherPath, otherSrc}, {callerPath, callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				filepath.Base(tc.path), tc.src, got)
		}
	}

	// Apply the positive edit once and verify exact on-disk results.
	if positiveEdit == nil {
		t.Fatal("no positive workspace edit was collected")
	}
	applyWorkspaceEditOnDisk(t, positiveEdit)

	wantT := `<?php
namespace App;
trait T {
    public int $renamed = 0;
    public function readT(): int {
        return $this->renamed;
    }
}
`
	wantA := `<?php
namespace App;
class A {
    use T;
    public int $renamed = 0;
    public function readA(): int {
        return $this->renamed;
    }
}
`
	wantB := `<?php
namespace App;
class B {
    use T;
    public function readB(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C extends A {
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantD := `<?php
namespace App;
class D extends B {
    public function readD(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(A $a, B $b, C $c, D $d, Other $o, $u): void {
    echo $a->renamed;
    echo $b->renamed;
    echo $c->renamed;
    echo $d->renamed;
    echo $o->value;
    echo $u->value;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"T.php", tPath, wantT},
		{"A.php", aPath, wantA},
		{"B.php", bPath, wantB},
		{"C.php", cPath, wantC},
		{"D.php", dPath, wantD},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after family rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}

	// Negative isolation: Other.php stays byte-identical; the exact B/C/D
	// texts above already prove B/C/D gained no property declaration.
	if got := readTestFile(t, otherPath); got != otherSrc {
		t.Fatalf("unrelated Other.php must remain byte-identical.\nwant:\n%s\ngot:\n%s", otherSrc, got)
	}
}
