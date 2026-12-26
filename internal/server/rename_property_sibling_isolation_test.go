package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// siblingIsolationValuePosition resolves marker occurrence nth in src and
// moves the cursor onto the standalone "value" identifier inside the marker,
// matching how a client positions rename on a property token.
func siblingIsolationValuePosition(t *testing.T, src, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, marker, nth)
	off := strings.LastIndex(marker, "value")
	if off < 0 {
		t.Fatalf("marker %q must contain the value token", marker)
	}
	pos.Character += uint32(off) //nolint:gosec // test fixture positions are ASCII
	return pos
}

func siblingIsolationEditEntry(path string, start protocol.Position, tokenLen int, text string) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(path),
		start.Line, start.Character,
		start.Line, start.Character+uint32(tokenLen), //nolint:gosec // fixture token length
		text)
}

// siblingIsolationNormalize flattens a workspace edit into sorted exact
// entries and rejects edits outside the fixture's known paths.
func siblingIsolationNormalize(t *testing.T, label string, edit *protocol.WorkspaceEdit, fixturePaths []string) []string {
	t.Helper()
	known := make(map[string]bool, len(fixturePaths))
	for _, p := range fixturePaths {
		known[filepath.Clean(p)] = true
	}
	out := make([]string, 0)
	for path, edits := range collectRenameEdits(t, edit) {
		clean := filepath.Clean(path)
		if !known[clean] {
			t.Errorf("%s: rename produced edits for unexpected file %s: %+v", label, clean, edits)
			continue
		}
		for _, e := range edits {
			out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
				filepath.Base(clean),
				e.Range.Start.Line, e.Range.Start.Character,
				e.Range.End.Line, e.Range.End.Character,
				e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

// siblingIsolationRenameFamily invokes HandleRename with a counting dialog
// context that selects the whole-family option and enforces the expected
// dialog count.
func siblingIsolationRenameFamily(t *testing.T, ts *TestServer, label, path string, pos protocol.Position, wantDialogs int) *protocol.WorkspaceEdit {
	t.Helper()
	dialogs := 0
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		dialogs++
		if method != string(protocol.ServerWindowShowMessageRequest) {
			t.Errorf("%s: unexpected client request %q", label, method)
		}
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("%s: HandleRename failed: %v", label, err)
	}
	if edit == nil {
		t.Fatalf("%s: HandleRename returned nil edit", label)
	}
	if dialogs != wantDialogs {
		t.Errorf("%s: family rename requested %d dialog call(s), want %d", label, dialogs, wantDialogs)
	}
	return edit
}

func siblingIsolationAssertFamily(t *testing.T, idx *indexer.Indexer, typeName string, want ...string) {
	t.Helper()
	family, err := idx.MemberFamily(typeName, "$value")
	if err != nil {
		t.Fatalf("MemberFamily(%s, $value) failed: %v", typeName, err)
	}
	names := make([]string, 0, len(family))
	for _, symbol := range family {
		names = append(names, symbol.Name)
	}
	sort.Strings(names)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(names, ",") != strings.Join(wantSorted, ",") {
		t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", typeName, names, wantSorted)
	}
}

func siblingIsolationAssertEditSet(t *testing.T, label string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s: rename edit set differs from exact family expectation.\nwant: %v\ngot:  %v", label, want, got)
	}
}

func siblingIsolationAssertFiles(t *testing.T, label string, wants, paths map[string]string) {
	t.Helper()
	names := make([]string, 0, len(wants))
	for name := range wants {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path, ok := paths[name]
		if !ok {
			t.Fatalf("%s: unknown fixture name %s", label, name)
		}
		if got := readTestFile(t, path); got != wants[name] {
			t.Errorf("%s: unexpected %s on disk.\nwant:\n%s\ngot:\n%s", label, name, wants[name], got)
		}
	}
}

// TestSiblingIsolationRenamePropertyFamilyAcrossTraits pins the carrier-aware
// property family contract for sibling classes separated by a property-less
// parent and holding distinct traits. P declares no $value; A extends P and
// uses TA, B extends P and uses TB; TA and TB each declare $value and A and B
// both redeclare it compatibly. The families are therefore {A::$value,
// TA::$value} and {B::$value, TB::$value}; family rename from either side must
// edit only its own declarations/usages and its own typed call sites, never
// the sibling family, and must leave the files byte-identical until applied.
func TestSiblingIsolationRenamePropertyFamilyAcrossTraits(t *testing.T) {
	sources := map[string]string{
		"P": `<?php
namespace App;
class P {
    public function baseOnly(): int {
        return 0;
    }
}
`,
		"TA": `<?php
namespace App;
trait TA {
    public int $value = 0;
    public function readTA(): int {
        return $this->value;
    }
}
`,
		"TB": `<?php
namespace App;
trait TB {
    public int $value = 0;
    public function readTB(): int {
        return $this->value;
    }
}
`,
		"A": `<?php
namespace App;
class A extends P {
    use TA;
    public int $value = 0;
    public function readA(): int {
        return $this->value;
    }
}
`,
		"B": `<?php
namespace App;
class B extends P {
    use TB;
    public int $value = 0;
    public function readB(): int {
        return $this->value;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(A $a, B $b, $u): void {
    $a->value = 1;
    $b->value = 2;
    $u->value = 3;
}
`,
	}
	order := []string{"P", "TA", "TB", "A", "B", "Caller"}
	callerSrc := sources["Caller"]

	const wantRenamedA = `<?php
namespace App;
class A extends P {
    use TA;
    public int $renamed = 0;
    public function readA(): int {
        return $this->renamed;
    }
}
`
	const wantRenamedTA = `<?php
namespace App;
trait TA {
    public int $renamed = 0;
    public function readTA(): int {
        return $this->renamed;
    }
}
`
	const wantRenamedB = `<?php
namespace App;
class B extends P {
    use TB;
    public int $renamed = 0;
    public function readB(): int {
        return $this->renamed;
    }
}
`
	const wantRenamedTB = `<?php
namespace App;
trait TB {
    public int $renamed = 0;
    public function readTB(): int {
        return $this->renamed;
    }
}
`
	const renamedCallerFromA = `<?php
namespace App;
function touch(A $a, B $b, $u): void {
    $a->renamed = 1;
    $b->value = 2;
    $u->value = 3;
}
`
	const renamedCallerFromB = `<?php
namespace App;
function touch(A $a, B $b, $u): void {
    $a->value = 1;
    $b->renamed = 2;
    $u->value = 3;
}
`

	directions := []struct {
		name             string
		anchorFixture    string
		anchorTraitFix   string
		anchorClass      string
		anchorTrait      string
		anchorCallerExpr string
		otherClass       string
		otherTrait       string
		otherCallerExpr  string
		wantFamily       []string
		wantAnchor       string
		wantAnchorTrait  string
		wantCaller       string
	}{
		{
			name:             "from_a_family",
			anchorFixture:    "A",
			anchorTraitFix:   "TA",
			anchorClass:      "App\\A",
			anchorTrait:      "App\\TA",
			anchorCallerExpr: "$a->value",
			otherClass:       "App\\B",
			otherTrait:       "App\\TB",
			otherCallerExpr:  "$b->value",
			wantFamily:       []string{"App\\A::$value", "App\\TA::$value"},
			wantAnchor:       wantRenamedA,
			wantAnchorTrait:  wantRenamedTA,
			wantCaller:       renamedCallerFromA,
		},
		{
			name:             "from_b_family",
			anchorFixture:    "B",
			anchorTraitFix:   "TB",
			anchorClass:      "App\\B",
			anchorTrait:      "App\\TB",
			anchorCallerExpr: "$b->value",
			otherClass:       "App\\A",
			otherTrait:       "App\\TA",
			otherCallerExpr:  "$a->value",
			wantFamily:       []string{"App\\B::$value", "App\\TB::$value"},
			wantAnchor:       wantRenamedB,
			wantAnchorTrait:  wantRenamedTB,
			wantCaller:       renamedCallerFromB,
		},
	}

	for _, dir := range directions {
		t.Run(dir.name, func(t *testing.T) {
			ts := NewTestServer(t)
			paths := make(map[string]string, len(order))
			fixturePaths := make([]string, 0, len(order))
			indexPaths := make([]string, 0, len(order))
			for _, name := range order {
				path := filepath.Join(ts.tmpDir, name+".php")
				paths[name] = path
				fixturePaths = append(fixturePaths, path)
				writeFile(t, path, sources[name])
				indexPaths = append(indexPaths, path)
			}
			idx := startServerIndexer(t, ts)
			indexFiles(t, idx, indexPaths...)

			// P carries no $value, so it splits the two sibling families.
			siblingIsolationAssertFamily(t, idx, "App\\P")
			siblingIsolationAssertFamily(t, idx, dir.anchorClass, dir.wantFamily...)
			siblingIsolationAssertFamily(t, idx, dir.anchorTrait, dir.wantFamily...)
			otherFamily := []string{dir.otherClass + "::$value", dir.otherTrait + "::$value"}
			siblingIsolationAssertFamily(t, idx, dir.otherClass, otherFamily...)
			siblingIsolationAssertFamily(t, idx, dir.otherTrait, otherFamily...)

			wantEdits := []string{
				siblingIsolationEditEntry(paths[dir.anchorTraitFix], positionOf(t, sources[dir.anchorTraitFix], "$value", 1), len("$value"), "$renamed"),
				siblingIsolationEditEntry(paths[dir.anchorTraitFix], siblingIsolationValuePosition(t, sources[dir.anchorTraitFix], "$this->value", 1), len("value"), "renamed"),
				siblingIsolationEditEntry(paths[dir.anchorFixture], positionOf(t, sources[dir.anchorFixture], "$value", 1), len("$value"), "$renamed"),
				siblingIsolationEditEntry(paths[dir.anchorFixture], siblingIsolationValuePosition(t, sources[dir.anchorFixture], "$this->value", 1), len("value"), "renamed"),
				siblingIsolationEditEntry(paths["Caller"], siblingIsolationValuePosition(t, callerSrc, dir.anchorCallerExpr, 1), len("value"), "renamed"),
			}
			sort.Strings(wantEdits)

			invocations := []struct {
				name string
				path string
				pos  protocol.Position
			}{
				{
					name: dir.anchorFixture + " declaration",
					path: paths[dir.anchorFixture],
					pos:  siblingIsolationValuePosition(t, sources[dir.anchorFixture], "public int $value", 1),
				},
				{
					name: dir.anchorTraitFix + " declaration",
					path: paths[dir.anchorTraitFix],
					pos:  siblingIsolationValuePosition(t, sources[dir.anchorTraitFix], "public int $value", 1),
				},
				{
					name: "Caller " + dir.anchorCallerExpr,
					path: paths["Caller"],
					pos:  siblingIsolationValuePosition(t, callerSrc, dir.anchorCallerExpr, 1),
				},
			}

			var firstEdit *protocol.WorkspaceEdit
			for _, inv := range invocations {
				edit := siblingIsolationRenameFamily(t, ts, inv.name, inv.path, inv.pos, 1)
				got := siblingIsolationNormalize(t, inv.name, edit, fixturePaths)
				siblingIsolationAssertEditSet(t, inv.name, got, wantEdits)
				if firstEdit == nil {
					firstEdit = edit
				}
			}

			// Nothing may touch the workspace before the explicit apply, and
			// the sibling family files must stay byte-identical afterwards.
			for _, name := range order {
				if got := readTestFile(t, paths[name]); got != sources[name] {
					t.Errorf("before apply: %s changed on disk.\nwant:\n%s\ngot:\n%s", name, sources[name], got)
				}
			}

			if firstEdit == nil {
				t.Fatal("no workspace edit collected from positive invocations")
			}
			applyWorkspaceEditOnDisk(t, firstEdit)

			wantFiles := make(map[string]string, len(order))
			for _, name := range order {
				wantFiles[name] = sources[name]
			}
			wantFiles[dir.anchorFixture] = dir.wantAnchor
			wantFiles[dir.anchorTraitFix] = dir.wantAnchorTrait
			wantFiles["Caller"] = dir.wantCaller
			siblingIsolationAssertFiles(t, dir.name+" after apply", wantFiles, paths)

			// The sibling typed call site is negative: the other family's
			// property must not be renamed in Caller on disk.
			otherCallerPos := siblingIsolationValuePosition(t, callerSrc, dir.otherCallerExpr, 1)
			callerLines := strings.Split(readTestFile(t, paths["Caller"]), "\n")
			if int(otherCallerPos.Line) < len(callerLines) && strings.Contains(callerLines[otherCallerPos.Line], "renamed") {
				t.Errorf("%s: sibling call site %s was renamed: line %q",
					dir.name, dir.otherCallerExpr, callerLines[otherCallerPos.Line])
			}
		})
	}
}

// TestSiblingIsolationRenamePropertyFamilyPureInheritance pins the same
// carrier-aware isolation without traits: P declares no $value, A extends P
// and declares $value, A2 extends A and redeclares $value, and B extends P and
// declares $value. The carrier-connected family from A/A2 is {A::$value,
// A2::$value}; B is its own family because property-less P blocks traversal.
// Family rename through the A/A2 family must edit only A, A2, and the typed
// $a/$a2 call sites, leaving B, $b->value, and untyped $u->value untouched.
func TestSiblingIsolationRenamePropertyFamilyPureInheritance(t *testing.T) {
	sources := map[string]string{
		"P": `<?php
namespace App;
class P {
    public function baseOnly(): int {
        return 0;
    }
}
`,
		"A": `<?php
namespace App;
class A extends P {
    public int $value = 0;
    public function readA(): int {
        return $this->value;
    }
}
`,
		"A2": `<?php
namespace App;
class A2 extends A {
    public int $value = 0;
    public function readA2(): int {
        return $this->value;
    }
}
`,
		"B": `<?php
namespace App;
class B extends P {
    public int $value = 0;
    public function readB(): int {
        return $this->value;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(A $a, A2 $a2, B $b, $u): void {
    $a->value = 1;
    $a2->value = 2;
    $b->value = 3;
    $u->value = 4;
}
`,
	}
	order := []string{"P", "A", "A2", "B", "Caller"}
	callerSrc := sources["Caller"]

	const wantRenamedA = `<?php
namespace App;
class A extends P {
    public int $renamed = 0;
    public function readA(): int {
        return $this->renamed;
    }
}
`
	const wantRenamedA2 = `<?php
namespace App;
class A2 extends A {
    public int $renamed = 0;
    public function readA2(): int {
        return $this->renamed;
    }
}
`
	const wantRenamedB = `<?php
namespace App;
class B extends P {
    public int $renamed = 0;
    public function readB(): int {
        return $this->renamed;
    }
}
`
	const renamedCallerFromA = `<?php
namespace App;
function touch(A $a, A2 $a2, B $b, $u): void {
    $a->renamed = 1;
    $a2->renamed = 2;
    $b->value = 3;
    $u->value = 4;
}
`
	const renamedCallerFromB = `<?php
namespace App;
function touch(A $a, A2 $a2, B $b, $u): void {
    $a->value = 1;
    $a2->value = 2;
    $b->renamed = 3;
    $u->value = 4;
}
`

	t.Run("from_a_family", func(t *testing.T) {
		ts := NewTestServer(t)
		paths := make(map[string]string, len(order))
		fixturePaths := make([]string, 0, len(order))
		indexPaths := make([]string, 0, len(order))
		for _, name := range order {
			path := filepath.Join(ts.tmpDir, name+".php")
			paths[name] = path
			fixturePaths = append(fixturePaths, path)
			writeFile(t, path, sources[name])
			indexPaths = append(indexPaths, path)
		}
		idx := startServerIndexer(t, ts)
		indexFiles(t, idx, indexPaths...)

		wantFamily := []string{"App\\A::$value", "App\\A2::$value"}
		siblingIsolationAssertFamily(t, idx, "App\\P")
		siblingIsolationAssertFamily(t, idx, "App\\A", wantFamily...)
		siblingIsolationAssertFamily(t, idx, "App\\A2", wantFamily...)
		siblingIsolationAssertFamily(t, idx, "App\\B", "App\\B::$value")

		wantEdits := []string{
			siblingIsolationEditEntry(paths["A"], positionOf(t, sources["A"], "$value", 1), len("$value"), "$renamed"),
			siblingIsolationEditEntry(paths["A"], siblingIsolationValuePosition(t, sources["A"], "$this->value", 1), len("value"), "renamed"),
			siblingIsolationEditEntry(paths["A2"], positionOf(t, sources["A2"], "$value", 1), len("$value"), "$renamed"),
			siblingIsolationEditEntry(paths["A2"], siblingIsolationValuePosition(t, sources["A2"], "$this->value", 1), len("value"), "renamed"),
			siblingIsolationEditEntry(paths["Caller"], siblingIsolationValuePosition(t, callerSrc, "$a->value", 1), len("value"), "renamed"),
			siblingIsolationEditEntry(paths["Caller"], siblingIsolationValuePosition(t, callerSrc, "$a2->value", 1), len("value"), "renamed"),
		}
		sort.Strings(wantEdits)

		invocations := []struct {
			name string
			path string
			pos  protocol.Position
		}{
			{
				name: "A declaration",
				path: paths["A"],
				pos:  siblingIsolationValuePosition(t, sources["A"], "public int $value", 1),
			},
			{
				name: "A2 declaration",
				path: paths["A2"],
				pos:  siblingIsolationValuePosition(t, sources["A2"], "public int $value", 1),
			},
			{
				name: "Caller $a->value",
				path: paths["Caller"],
				pos:  siblingIsolationValuePosition(t, callerSrc, "$a->value", 1),
			},
			{
				name: "Caller $a2->value",
				path: paths["Caller"],
				pos:  siblingIsolationValuePosition(t, callerSrc, "$a2->value", 1),
			},
		}

		var firstEdit *protocol.WorkspaceEdit
		for _, inv := range invocations {
			edit := siblingIsolationRenameFamily(t, ts, inv.name, inv.path, inv.pos, 1)
			got := siblingIsolationNormalize(t, inv.name, edit, fixturePaths)
			siblingIsolationAssertEditSet(t, inv.name, got, wantEdits)
			if firstEdit == nil {
				firstEdit = edit
			}
		}

		for _, name := range order {
			if got := readTestFile(t, paths[name]); got != sources[name] {
				t.Errorf("before apply: %s changed on disk.\nwant:\n%s\ngot:\n%s", name, sources[name], got)
			}
		}

		if firstEdit == nil {
			t.Fatal("no workspace edit collected from positive invocations")
		}
		applyWorkspaceEditOnDisk(t, firstEdit)

		wantFiles := make(map[string]string, len(order))
		for _, name := range order {
			wantFiles[name] = sources[name]
		}
		wantFiles["A"] = wantRenamedA
		wantFiles["A2"] = wantRenamedA2
		wantFiles["Caller"] = renamedCallerFromA
		siblingIsolationAssertFiles(t, "from_a_family after apply", wantFiles, paths)

		if got := readTestFile(t, paths["B"]); got != sources["B"] {
			t.Errorf("sibling B.php must remain byte-identical after A-family rename.\nwant:\n%s\ngot:\n%s", sources["B"], got)
		}
	})

	t.Run("from_b_family", func(t *testing.T) {
		ts := NewTestServer(t)
		paths := make(map[string]string, len(order))
		fixturePaths := make([]string, 0, len(order))
		indexPaths := make([]string, 0, len(order))
		for _, name := range order {
			path := filepath.Join(ts.tmpDir, name+".php")
			paths[name] = path
			fixturePaths = append(fixturePaths, path)
			writeFile(t, path, sources[name])
			indexPaths = append(indexPaths, path)
		}
		idx := startServerIndexer(t, ts)
		indexFiles(t, idx, indexPaths...)

		wantFamily := []string{"App\\A::$value", "App\\A2::$value"}
		siblingIsolationAssertFamily(t, idx, "App\\P")
		siblingIsolationAssertFamily(t, idx, "App\\A", wantFamily...)
		siblingIsolationAssertFamily(t, idx, "App\\A2", wantFamily...)
		siblingIsolationAssertFamily(t, idx, "App\\B", "App\\B::$value")

		// B is the only declaration in its family, so no family dialog is
		// shown and the rename stays on B's own declaration and references.
		wantEdits := []string{
			siblingIsolationEditEntry(paths["B"], positionOf(t, sources["B"], "$value", 1), len("$value"), "$renamed"),
			siblingIsolationEditEntry(paths["B"], siblingIsolationValuePosition(t, sources["B"], "$this->value", 1), len("value"), "renamed"),
			siblingIsolationEditEntry(paths["Caller"], siblingIsolationValuePosition(t, callerSrc, "$b->value", 1), len("value"), "renamed"),
		}
		sort.Strings(wantEdits)

		declPos := siblingIsolationValuePosition(t, sources["B"], "public int $value", 1)
		edit := siblingIsolationRenameFamily(t, ts, "B declaration", paths["B"], declPos, 0)
		got := siblingIsolationNormalize(t, "B declaration", edit, fixturePaths)
		siblingIsolationAssertEditSet(t, "B declaration", got, wantEdits)

		for _, name := range order {
			if content := readTestFile(t, paths[name]); content != sources[name] {
				t.Errorf("before apply: %s changed on disk.\nwant:\n%s\ngot:\n%s", name, sources[name], content)
			}
		}

		applyWorkspaceEditOnDisk(t, edit)

		wantFiles := make(map[string]string, len(order))
		for _, name := range order {
			wantFiles[name] = sources[name]
		}
		wantFiles["B"] = wantRenamedB
		wantFiles["Caller"] = renamedCallerFromB
		siblingIsolationAssertFiles(t, "from_b_family after apply", wantFiles, paths)

		for _, name := range []string{"A", "A2"} {
			if content := readTestFile(t, paths[name]); content != sources[name] {
				t.Errorf("sibling %s.php must remain byte-identical after B-family rename.\nwant:\n%s\ngot:\n%s", name, sources[name], content)
			}
		}
	})
}
