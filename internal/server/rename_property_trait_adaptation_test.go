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

type traitAdaptationPropertyInvocation struct {
	name    string
	path    string
	content string
	marker  string
	nth     int
}

// traitAdaptationPropertyValuePosition locates marker in content and moves the
// cursor onto the trailing `value` identifier token, never onto `$` or `->`.
func traitAdaptationPropertyValuePosition(
	t *testing.T,
	content, marker string,
	nth int,
) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain the target value identifier", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], "value") {
		t.Fatalf("position %+v does not target value identifier in line %q (marker %q)",
			pos, line, marker)
	}
	end := start + len("value")
	if end < len(line) {
		next := line[end]
		if next == '_' ||
			(next >= 'a' && next <= 'z') ||
			(next >= 'A' && next <= 'Z') ||
			(next >= '0' && next <= '9') {
			t.Fatalf("position %+v targets inside longer identifier in line %q (marker %q)",
				pos, line, marker)
		}
	}
	return pos
}

// traitAdaptationPropertyRenameContext counts client dialog requests while
// delegating selection to familyRenameContext.
func traitAdaptationPropertyRenameContext(
	t *testing.T,
	invocation string,
	dialogCalls *int,
) *glsp.Context {
	t.Helper()
	base := familyRenameContext()
	return &glsp.Context{Call: func(method string, params any, result any) {
		*dialogCalls = *dialogCalls + 1
		if method != string(protocol.ServerWindowShowMessageRequest) {
			t.Errorf("%s: unexpected client request %q", invocation, method)
		}
		base.Call(method, params, result)
	}}
}

// traitAdaptationPropertyNormalize flattens an edit set into sorted,
// path-independent entries so every invocation can be compared exactly.
func traitAdaptationPropertyNormalize(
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
			t.Errorf("rename produced edits for unexpected file %s: %+v", path, edits)
			continue
		}
		for _, e := range edits {
			out = append(out, traitAdaptationPropertyEditKey(
				cleanPath, e.Range.Start, int(e.Range.End.Character-e.Range.Start.Character), e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

func traitAdaptationPropertyEditKey(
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

func traitAdaptationPropertyAssertTokenUnedited(
	t *testing.T,
	invocation string,
	byFile map[string][]protocol.TextEdit,
	neg traitAdaptationPropertyInvocation,
) {
	t.Helper()
	pos := traitAdaptationPropertyValuePosition(t, neg.content, neg.marker, neg.nth)
	for _, edit := range byFile[filepath.Clean(neg.path)] {
		if edit.Range.Start.Line == pos.Line &&
			edit.Range.Start.Character <= pos.Character &&
			pos.Character < edit.Range.End.Character {
			t.Errorf("%s: negative token %s (%s) must stay untouched, got edit %+v",
				invocation, neg.marker, neg.name, edit)
		}
	}
}

// TestRenamePropertyTraitAdaptationKeepsTraitUsePropertyFamily pins the PR #6
// trait-adaptation extraction contract at the property-family and rename
// boundary: a class `use TProp, M1, M2, M3, M4 { M1::foo insteadof M2, M3, M4;
// M2::foo as private; }` block holds method-only adaptations that must neither
// filter nor join the property family, while every trait-use edge of the class
// (including TProp and the adapted/excluded method traits) must still belong
// to the class graph. The property `$value` is declared by both TProp and C,
// inherited by G without a redeclaration, and read through `$this->value` and
// typed call sites; the unrelated Other family and the untyped receiver stay
// isolated. Rename from every declaration and usage level must prompt once for
// the two-declaration family and yield the identical exact edit set.
func TestRenamePropertyTraitAdaptationKeepsTraitUsePropertyFamily(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	tPropPath := filepath.Join(root, "TProp.php")
	mPaths := []string{
		filepath.Join(root, "M1.php"),
		filepath.Join(root, "M2.php"),
		filepath.Join(root, "M3.php"),
		filepath.Join(root, "M4.php"),
	}
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	tPropSrc := `<?php
namespace App;
trait TProp {
    public int $value = 0;
    public function readTP(): int {
        return $this->value;
    }
}
`
	mSrcs := []string{
		`<?php
namespace App;
trait M1 {
    public function foo(): void {}
}
`,
		`<?php
namespace App;
trait M2 {
    public function foo(): void {}
}
`,
		`<?php
namespace App;
trait M3 {
    public function foo(): void {}
}
`,
		`<?php
namespace App;
trait M4 {
    public function foo(): void {}
}
`,
	}
	cSrc := `<?php
namespace App;
class C {
    use TProp, M1, M2, M3, M4 {
        M1::foo insteadof M2, M3, M4;
        M2::foo as private;
    }
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	gSrc := `<?php
namespace App;
class G extends C {
    public function readG(): int {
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
function touch(C $c, G $g, Other $o, $u): void {
    echo $c->value;
    echo $g->value;
    echo $o->value;
    echo $u->value;
}
`
	const adaptationBlock = "        M1::foo insteadof M2, M3, M4;\n        M2::foo as private;\n"

	writeFile(t, tPropPath, tPropSrc)
	indexPaths := []string{tPropPath}
	for i, path := range mPaths {
		writeFile(t, path, mSrcs[i])
		indexPaths = append(indexPaths, path)
	}
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)
	indexPaths = append(indexPaths, cPath, gPath, otherPath, callerPath)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, indexPaths...)

	// 1. Every trait-use edge of C survives the adaptation block: the TProp
	// declaration carrier and each M1..M4 reader-only trait resolve to the
	// same two-declaration property family {C::$value, TProp::$value}.
	wantFamily := []string{"App\\C::$value", "App\\TProp::$value"}
	sort.Strings(wantFamily)
	familyOwners := append(
		[]string{"App\\TProp", "App\\C", "App\\G"},
		"App\\M1", "App\\M2", "App\\M3", "App\\M4",
	)
	for _, owner := range familyOwners {
		family, err := idx.MemberFamily(owner, "$value")
		if err != nil {
			t.Errorf("MemberFamily(%s, $value) failed: %v", owner, err)
			continue
		}
		names := make([]string, 0, len(family))
		for _, symbol := range family {
			names = append(names, symbol.Name)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != strings.Join(wantFamily, ",") {
			t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", owner, names, wantFamily)
		}
	}
	if family, err := idx.MemberFamily("App\\Other", "$value"); err != nil {
		t.Errorf("MemberFamily(App\\Other, $value) failed: %v", err)
	} else if len(family) != 1 || family[0].Name != "App\\Other::$value" {
		t.Errorf("MemberFamily(App\\Other, $value) = %+v, want isolated App\\Other::$value", family)
	}
	// The method-only adaptations (`foo`) never become property carriers.
	if family, err := idx.MemberFamily("App\\C", "$foo"); err != nil {
		t.Errorf("MemberFamily(App\\C, $foo) failed: %v", err)
	} else if len(family) != 0 {
		t.Errorf("MemberFamily(App\\C, $foo) = %+v, want no property family for adaptation method foo", family)
	}

	// 2. FindAllReferences is symmetric across TProp, C, and G, and includes
	// exactly the family's property usages: every `$this->value` read in
	// TProp/C/G plus the typed `$c->value`/`$g->value` call sites.
	traitAdaptationUsageKey := func(path, src, marker string) string {
		t.Helper()
		pos := traitAdaptationPropertyValuePosition(t, src, marker, 1)
		return fmt.Sprintf("%s:%d:%d-%d:%d",
			filepath.Base(path),
			pos.Line+1, pos.Character,
			pos.Line+1, pos.Character+uint32(len("value"))) //nolint:gosec // ASCII fixture positions
	}
	wantRefs := []string{
		traitAdaptationUsageKey(tPropPath, tPropSrc, "$this->value"),
		traitAdaptationUsageKey(cPath, cSrc, "$this->value"),
		traitAdaptationUsageKey(gPath, gSrc, "$this->value"),
		traitAdaptationUsageKey(callerPath, callerSrc, "$c->value"),
		traitAdaptationUsageKey(callerPath, callerSrc, "$g->value"),
	}
	sort.Strings(wantRefs)
	for _, memberName := range []string{
		"App\\TProp::$value",
		"App\\C::$value",
		"App\\G::$value",
	} {
		refs, err := idx.FindAllReferences(memberName)
		if err != nil {
			t.Errorf("FindAllReferences(%s) failed: %v", memberName, err)
			continue
		}
		gotRefs := make([]string, 0, len(refs))
		for _, ref := range refs {
			gotRefs = append(gotRefs, fmt.Sprintf("%s:%d:%d-%d:%d",
				filepath.Base(ref.FilePath),
				ref.Line, ref.Col, ref.EndLine, ref.EndCol))
		}
		sort.Strings(gotRefs)
		if strings.Join(gotRefs, "\n") != strings.Join(wantRefs, "\n") {
			t.Errorf("FindAllReferences(%s) =\n%v\nwant:\n%v",
				memberName, gotRefs, wantRefs)
		}
	}

	// 3. Exact family edit set: both declarations, both $this reads, G's
	// inherited $this read, and the two typed call sites.
	wantEdits := []string{
		traitAdaptationPropertyEditKey(tPropPath, positionOf(t, tPropSrc, "$value", 1), len("$value"), "$renamed"),
		traitAdaptationPropertyEditKey(
			tPropPath,
			traitAdaptationPropertyValuePosition(t, tPropSrc, "$this->value", 1),
			len("value"), "renamed"),
		traitAdaptationPropertyEditKey(cPath, positionOf(t, cSrc, "$value", 1), len("$value"), "$renamed"),
		traitAdaptationPropertyEditKey(
			cPath,
			traitAdaptationPropertyValuePosition(t, cSrc, "$this->value", 1),
			len("value"), "renamed"),
		traitAdaptationPropertyEditKey(
			gPath,
			traitAdaptationPropertyValuePosition(t, gSrc, "$this->value", 1),
			len("value"), "renamed"),
		traitAdaptationPropertyEditKey(
			callerPath,
			traitAdaptationPropertyValuePosition(t, callerSrc, "$c->value", 1),
			len("value"), "renamed"),
		traitAdaptationPropertyEditKey(
			callerPath,
			traitAdaptationPropertyValuePosition(t, callerSrc, "$g->value", 1),
			len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	fixturePaths := append([]string{tPropPath}, mPaths...)
	fixturePaths = append(fixturePaths, cPath, gPath, otherPath, callerPath)
	negativeTokens := []traitAdaptationPropertyInvocation{
		{name: "Other $this->value", path: otherPath, content: otherSrc, marker: "$this->value", nth: 1},
		{name: "Caller $o->value", path: callerPath, content: callerSrc, marker: "$o->value", nth: 1},
		{name: "Caller $u->value", path: callerPath, content: callerSrc, marker: "$u->value", nth: 1},
	}

	invocations := []traitAdaptationPropertyInvocation{
		{name: "TProp declaration", path: tPropPath, content: tPropSrc, marker: "public int $value", nth: 1},
		{name: "TProp $this->value", path: tPropPath, content: tPropSrc, marker: "$this->value", nth: 1},
		{name: "C declaration", path: cPath, content: cSrc, marker: "public int $value", nth: 1},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1},
		{name: "G $this->value", path: gPath, content: gSrc, marker: "$this->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
		{name: "Caller $g->value", path: callerPath, content: callerSrc, marker: "$g->value", nth: 1},
	}

	var positiveEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			dialogCalls := 0
			pos := traitAdaptationPropertyValuePosition(t, inv.content, inv.marker, inv.nth)
			edit, err := ts.HandleRename(
				traitAdaptationPropertyRenameContext(t, inv.name, &dialogCalls),
				&protocol.RenameParams{
					TextDocumentPositionParams: protocol.TextDocumentPositionParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
						Position:     pos,
					},
					NewName: "renamed",
				},
			)
			if err != nil {
				t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
			}
			if dialogCalls != 1 {
				t.Errorf("%s: dialog invoked %d time(s), want exactly 1 for the two-declaration family",
					inv.name, dialogCalls)
			}
			if edit == nil {
				t.Fatalf("%s: HandleRename returned nil edit; want exact family edit set %v",
					inv.name, wantEdits)
			}
			if positiveEdit == nil {
				positiveEdit = edit
			}

			byFile := collectRenameEdits(t, edit)
			for _, neg := range negativeTokens {
				traitAdaptationPropertyAssertTokenUnedited(t, inv.name, byFile, neg)
			}
			if edits := byFile[filepath.Clean(otherPath)]; len(edits) != 0 {
				t.Errorf("%s: unrelated Other.php must stay untouched, got %+v", inv.name, edits)
			}

			gotEdits := traitAdaptationPropertyNormalize(t, edit, fixturePaths)
			if strings.Join(gotEdits, "\n") != strings.Join(wantEdits, "\n") {
				t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantEdits, gotEdits)
			}
		})
	}
	if positiveEdit == nil {
		t.Fatal("no positive workspace edit was collected")
	}

	// HandleRename computes edits without mutating the workspace.
	unchanged := []struct {
		name string
		path string
		src  string
	}{
		{"TProp.php", tPropPath, tPropSrc},
		{"M1.php", mPaths[0], mSrcs[0]},
		{"M2.php", mPaths[1], mSrcs[1]},
		{"M3.php", mPaths[2], mSrcs[2]},
		{"M4.php", mPaths[3], mSrcs[3]},
		{"C.php", cPath, cSrc},
		{"G.php", gPath, gSrc},
		{"Other.php", otherPath, otherSrc},
		{"Caller.php", callerPath, callerSrc},
	}
	for _, tc := range unchanged {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.src, got)
		}
	}

	applyWorkspaceEditOnDisk(t, positiveEdit)

	wantTProp := `<?php
namespace App;
trait TProp {
    public int $renamed = 0;
    public function readTP(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C {
    use TProp, M1, M2, M3, M4 {
        M1::foo insteadof M2, M3, M4;
        M2::foo as private;
    }
    public int $renamed = 0;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantG := `<?php
namespace App;
class G extends C {
    public function readG(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(C $c, G $g, Other $o, $u): void {
    echo $c->renamed;
    echo $g->renamed;
    echo $o->value;
    echo $u->value;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"TProp.php", tPropPath, wantTProp},
		{"C.php", cPath, wantC},
		{"G.php", gPath, wantG},
		{"Caller.php", callerPath, wantCaller},
	} {
		got := readTestFile(t, tc.path)
		if got != tc.want {
			t.Errorf("unexpected %s after trait-adaptation property family rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}

	// The adaptation block must remain byte-identical and the unrelated
	// fixtures must not change at all.
	if got := readTestFile(t, cPath); !strings.Contains(got, adaptationBlock) {
		t.Errorf("C.php adaptation block must remain byte-identical.\nwant substring:\n%s\ngot:\n%s",
			adaptationBlock, got)
	}
	for _, tc := range []struct {
		name string
		path string
		src  string
	}{
		{"M1.php", mPaths[0], mSrcs[0]},
		{"M2.php", mPaths[1], mSrcs[1]},
		{"M3.php", mPaths[2], mSrcs[2]},
		{"M4.php", mPaths[3], mSrcs[3]},
		{"Other.php", otherPath, otherSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Errorf("%s must remain byte-identical after the property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.src, got)
		}
	}
}
