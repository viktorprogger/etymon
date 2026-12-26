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

// TestRenamePropertyFamilyThroughTraitChainFromEveryLevel pins the property
// member-family contract across a trait-in-trait chain: the property is
// declared once in the deepest trait and used through every intermediate
// trait, a class using the middle trait, and a class using the outermost
// trait. Rename invoked at any level of that chain must produce the same
// complete edit set, while a same-named property in an unrelated trait/class
// family stays isolated.
func TestRenamePropertyFamilyThroughTraitChainFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	t3Path := filepath.Join(root, "T3.php")
	t2Path := filepath.Join(root, "T2.php")
	t1Path := filepath.Join(root, "T1.php")
	qPath := filepath.Join(root, "Q.php")
	cPath := filepath.Join(root, "C.php")
	tOtherPath := filepath.Join(root, "TOther.php")
	uPath := filepath.Join(root, "U.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	t3Src := `<?php
namespace App;
trait T3 {
    public int $value = 0;
    public function readT3(): int {
        return $this->value;
    }
}
`
	t2Src := `<?php
namespace App;
trait T2 {
    use T3;
    public function readT2(): int {
        return $this->value;
    }
}
`
	t1Src := `<?php
namespace App;
trait T1 {
    use T2;
    public function readT1(): int {
        return $this->value;
    }
}
`
	qSrc := `<?php
namespace App;
class Q {
    use T3;
    public function readQ(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C {
    use T1;
    public function readC(): int {
        return $this->value;
    }
}
`
	tOtherSrc := `<?php
namespace App;
trait TOther {
    public int $value = 0;
    public function readTOther(): int {
        return $this->value;
    }
}
`
	uSrc := `<?php
namespace App;
class U {
    use TOther;
    public function readU(): int {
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
function touch(C $c, Q $q, U $u, Other $o, $untyped): void {
    echo $c->value;
    echo $q->value;
    echo $u->value;
    echo $o->value;
    echo $untyped->value;
}
`

	writeFile(t, t3Path, t3Src)
	writeFile(t, t2Path, t2Src)
	writeFile(t, t1Path, t1Src)
	writeFile(t, qPath, qSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, tOtherPath, tOtherSrc)
	writeFile(t, uPath, uSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t3Path, t2Path, t1Path, qPath, cPath, tOtherPath, uPath, otherPath, callerPath)

	// The whole trait chain has exactly one declaration, wherever the family
	// is queried from.
	for _, owner := range []string{"App\\T1", "App\\T2", "App\\T3", "App\\Q", "App\\C"} {
		family, err := idx.MemberFamily(owner, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", owner, err)
		}
		if len(family) != 1 || family[0].Name != "App\\T3::$value" {
			t.Fatalf("MemberFamily(%s, $value) = %+v, want exactly [App\\T3::$value]", owner, family)
		}
	}

	// traitChainAtValue positions the cursor on the `value` identifier token:
	// marker locates the surrounding declaration/access and the offset inside
	// the marker lands on the member name, never on `$` or `->`.
	traitChainAtValue := func(t *testing.T, content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		off := strings.LastIndex(marker, "value")
		if off < 0 {
			t.Fatalf("marker %q must contain the value token", marker)
		}
		pos.Character += uint32(off) //nolint:gosec // test fixture positions
		return pos
	}

	// traitChainNormalize flattens an edit set into sorted, path-independent
	// entries so different invocations can be compared exactly.
	traitChainNormalize := func(t *testing.T, edit *protocol.WorkspaceEdit, fixturePaths []string) []string {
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

	// traitChainEditCounts reduces an edit set to per-file replacement counts.
	traitChainEditCounts := func(t *testing.T, edit *protocol.WorkspaceEdit) map[string]map[string]int {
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

	// traitChainRename runs HandleRename with a dialog context that would pick
	// the family option if asked; the counting equivalent of
	// familyRenameContext(). It returns the dialog call count so the test can
	// assert no family prompt was required for a single-declaration family.
	traitChainRename := func(t *testing.T, path, content, marker string, nth int) (*protocol.WorkspaceEdit, int) {
		t.Helper()
		dialogCalls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			dialogCalls++
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
				Position:     traitChainAtValue(t, content, marker, nth),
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

	fixturePaths := []string{t3Path, t2Path, t1Path, qPath, cPath, tOtherPath, uPath, otherPath, callerPath}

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
	equalCounts := func(a, b map[string]int) bool {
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

	type positiveInvocation struct {
		name    string
		path    string
		content string
		marker  string
		nth     int
	}
	positiveInvocations := []positiveInvocation{
		{name: "T3 declaration", path: t3Path, content: t3Src, marker: "public int $value", nth: 1},
		{name: "T3 usage", path: t3Path, content: t3Src, marker: "->value", nth: 1},
		{name: "T2 usage", path: t2Path, content: t2Src, marker: "->value", nth: 1},
		{name: "T1 usage", path: t1Path, content: t1Src, marker: "->value", nth: 1},
		{name: "Q usage", path: qPath, content: qSrc, marker: "->value", nth: 1},
		{name: "C usage", path: cPath, content: cSrc, marker: "->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
		{name: "Caller $q->value", path: callerPath, content: callerSrc, marker: "$q->value", nth: 1},
	}

	var firstNormalized []string
	var positiveEdit *protocol.WorkspaceEdit
	for _, inv := range positiveInvocations {
		edit, dialogCalls := traitChainRename(t, inv.path, inv.content, inv.marker, inv.nth)
		if dialogCalls != 0 {
			t.Fatalf("%s: single-declaration property family must not prompt a dialog, got %d call(s)", inv.name, dialogCalls)
		}
		normalized := traitChainNormalize(t, edit, fixturePaths)
		if firstNormalized == nil {
			firstNormalized = normalized
			positiveEdit = edit
		} else if got, want := normalized, firstNormalized; !equalStrings(got, want) {
			t.Fatalf("%s: edit set differs from the trait-declaration invocation.\nwant: %v\ngot:  %v", inv.name, want, got)
		}

		counts := traitChainEditCounts(t, edit)
		wantCounts := map[string]map[string]int{
			"T3.php":     {"$renamed": 1, "renamed": 1},
			"T2.php":     {"renamed": 1},
			"T1.php":     {"renamed": 1},
			"Q.php":      {"renamed": 1},
			"C.php":      {"renamed": 1},
			"Caller.php": {"renamed": 2},
		}
		if len(counts) != len(wantCounts) {
			t.Fatalf("%s: unexpected files in edit set: %+v", inv.name, counts)
		}
		for file, want := range wantCounts {
			if got := counts[file]; !equalCounts(got, want) {
				t.Fatalf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
			}
		}
	}

	// Negative isolation: an unrelated trait/class family with the same
	// property name is a separate rename scope.
	for _, inv := range []positiveInvocation{
		{name: "TOther declaration", path: tOtherPath, content: tOtherSrc, marker: "public int $value", nth: 1},
		{name: "Caller $u->value", path: callerPath, content: callerSrc, marker: "$u->value", nth: 1},
	} {
		edit, dialogCalls := traitChainRename(t, inv.path, inv.content, inv.marker, inv.nth)
		if dialogCalls != 0 {
			t.Fatalf("%s: single-declaration property family must not prompt a dialog, got %d call(s)", inv.name, dialogCalls)
		}
		byFile := collectRenameEdits(t, edit)
		for _, isolated := range []string{t3Path, t2Path, t1Path, qPath, cPath, otherPath} {
			if len(byFile[isolated]) != 0 {
				t.Fatalf("%s: trait-chain family file %s must stay untouched, got %+v", inv.name, filepath.Base(isolated), byFile[isolated])
			}
		}
		counts := traitChainEditCounts(t, edit)
		wantCounts := map[string]map[string]int{
			"TOther.php": {"$renamed": 1, "renamed": 1},
			"U.php":      {"renamed": 1},
			"Caller.php": {"renamed": 1},
		}
		if len(counts) != len(wantCounts) {
			t.Fatalf("%s: unexpected files in isolated edit set: %+v", inv.name, counts)
		}
		for file, want := range wantCounts {
			if got := counts[file]; !equalCounts(got, want) {
				t.Fatalf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
			}
		}
		callerEdits := byFile[callerPath]
		if len(callerEdits) != 1 {
			t.Fatalf("%s: expected one Caller edit, got %+v", inv.name, callerEdits)
		}
		wantPos := traitChainAtValue(t, callerSrc, "$u->value", 1)
		if callerEdits[0].Range.Start != wantPos {
			t.Fatalf("%s: Caller edit must target $u->value at %+v, got %+v", inv.name, wantPos, callerEdits[0].Range)
		}
		if callerEdits[0].Range.End.Character != wantPos.Character+uint32(len("value")) { //nolint:gosec // test fixture positions
			t.Fatalf("%s: Caller edit must cover the value token only, got %+v", inv.name, callerEdits[0].Range)
		}
	}

	// The positive edit is applied exactly once; the rename must rewrite the
	// trait-chain family and leave every negative/non-chain file byte-identical.
	applyWorkspaceEditOnDisk(t, positiveEdit)

	wantT3 := `<?php
namespace App;
trait T3 {
    public int $renamed = 0;
    public function readT3(): int {
        return $this->renamed;
    }
}
`
	wantT2 := `<?php
namespace App;
trait T2 {
    use T3;
    public function readT2(): int {
        return $this->renamed;
    }
}
`
	wantT1 := `<?php
namespace App;
trait T1 {
    use T2;
    public function readT1(): int {
        return $this->renamed;
    }
}
`
	wantQ := `<?php
namespace App;
class Q {
    use T3;
    public function readQ(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C {
    use T1;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(C $c, Q $q, U $u, Other $o, $untyped): void {
    echo $c->renamed;
    echo $q->renamed;
    echo $u->value;
    echo $o->value;
    echo $untyped->value;
}
`

	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"T3.php", t3Path, wantT3},
		{"T2.php", t2Path, wantT2},
		{"T1.php", t1Path, wantT1},
		{"Q.php", qPath, wantQ},
		{"C.php", cPath, wantC},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after family rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}

	// Negative/non-chain files must be byte-identical: the unrelated trait
	// family and the independent class keep their own $value, and Caller's
	// $u/$o/$untyped accesses (checked in wantCaller) stay untouched.
	for _, tc := range []struct {
		name string
		path string
		src  string
	}{
		{"TOther.php", tOtherPath, tOtherSrc},
		{"U.php", uPath, uSrc},
		{"Other.php", otherPath, otherSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("non-chain file %s must remain byte-identical after the trait-chain rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.src, got)
		}
	}
}
