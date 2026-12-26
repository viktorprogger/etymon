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

type sharedReaderTraitPropertyInvocation struct {
	name    string
	path    string
	content string
	marker  string
	nth     int
}

// sharedReaderTraitPropertyValuePosition locates marker in content and moves
// the cursor onto the trailing `value` identifier token, never onto `$` or
// `->`.
func sharedReaderTraitPropertyValuePosition(t *testing.T, content, marker string, nth int) protocol.Position {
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

// sharedReaderTraitPropertyRenameContext counts client dialog requests while
// delegating selection to familyRenameContext.
func sharedReaderTraitPropertyRenameContext(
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

// sharedReaderTraitPropertyNormalize flattens an edit set into sorted,
// path-independent entries so every invocation can be compared exactly.
func sharedReaderTraitPropertyNormalize(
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
			out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
				filepath.Base(cleanPath),
				e.Range.Start.Line, e.Range.Start.Character,
				e.Range.End.Line, e.Range.End.Character,
				e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

func sharedReaderTraitPropertyEditCounts(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
) map[string]map[string]int {
	t.Helper()
	counts := make(map[string]map[string]int)
	for path, edits := range collectRenameEdits(t, edit) {
		base := filepath.Base(filepath.Clean(path))
		if counts[base] == nil {
			counts[base] = make(map[string]int)
		}
		for _, e := range edits {
			counts[base][e.NewText]++
		}
	}
	return counts
}

func sharedReaderTraitPropertyEqualCounts(a, b map[string]int) bool {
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

func sharedReaderTraitPropertyEditKey(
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

// TestSharedReaderTraitPropertyFamilyFromEveryLevel pins the property
// member-family contract when a trait without a declaration reads a property
// shared by a base class declaration and a subclass redeclaration. The family
// for `$value` must be exactly {App\P::$value, App\D::$value}: C inherits P,
// D redeclares compatibly, and T only reads `$this->value`. Rename from every
// declaration, `$this->value` usage (including T), and typed call site must
// each prompt exactly once and produce the identical complete edit set, while
// the unrelated Other family and untyped receiver stay untouched.
func TestSharedReaderTraitPropertyFamilyFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	tPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	dPath := filepath.Join(root, "D.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function readP(): int {
        return $this->value;
    }
}
`
	tSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    use T;
    public function readC(): int {
        return $this->value;
    }
}
`
	dSrc := `<?php
namespace App;
class D extends C {
    use T;
    public int $value = 0;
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
function touch(P $p, C $c, D $d, Other $o, $u): void {
    echo $p->value;
    echo $c->value;
    echo $d->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, dPath, dSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// P, T, C, D index order resolves inheritance and trait composition.
	indexFiles(t, idx, pPath, tPath, cPath, dPath, otherPath, callerPath)

	// The family closure has exactly the two declarations P and D; C and T
	// both see that same closure.
	wantFamily := []string{"App\\D::$value", "App\\P::$value"}
	sort.Strings(wantFamily)
	for _, owner := range []string{"App\\P", "App\\C", "App\\D", "App\\T"} {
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
	otherFamily, err := idx.MemberFamily("App\\Other", "$value")
	if err != nil {
		t.Errorf("MemberFamily(App\\Other, $value) failed: %v", err)
	} else if len(otherFamily) != 1 || otherFamily[0].Name != "App\\Other::$value" {
		t.Errorf("MemberFamily(App\\Other, $value) = %+v, want isolated App\\Other::$value", otherFamily)
	}

	fixturePaths := []string{pPath, tPath, cPath, dPath, otherPath, callerPath}

	// Exact normalized edit set: P/D declarations, every $this read in P/T/C/D,
	// and the typed p/c/d call sites. C and T declare nothing, Other is absent.
	wantEdits := []string{
		sharedReaderTraitPropertyEditKey(pPath, positionOf(t, pSrc, "$value", 1), len("$value"), "$renamed"),
		sharedReaderTraitPropertyEditKey(pPath, sharedReaderTraitPropertyValuePosition(t, pSrc, "$this->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(tPath, sharedReaderTraitPropertyValuePosition(t, tSrc, "$this->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(cPath, sharedReaderTraitPropertyValuePosition(t, cSrc, "$this->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(dPath, positionOf(t, dSrc, "$value", 1), len("$value"), "$renamed"),
		sharedReaderTraitPropertyEditKey(dPath, sharedReaderTraitPropertyValuePosition(t, dSrc, "$this->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(callerPath, sharedReaderTraitPropertyValuePosition(t, callerSrc, "$p->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(callerPath, sharedReaderTraitPropertyValuePosition(t, callerSrc, "$c->value", 1), len("value"), "renamed"),
		sharedReaderTraitPropertyEditKey(callerPath, sharedReaderTraitPropertyValuePosition(t, callerSrc, "$d->value", 1), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	wantCounts := map[string]map[string]int{
		"P.php":      {"$renamed": 1, "renamed": 1},
		"T.php":      {"renamed": 1},
		"C.php":      {"renamed": 1},
		"D.php":      {"$renamed": 1, "renamed": 1},
		"Caller.php": {"renamed": 3},
	}

	negativeCallerTokens := []string{"$o->value", "$u->value"}

	invocations := []sharedReaderTraitPropertyInvocation{
		{name: "P declaration", path: pPath, content: pSrc, marker: "public int $value", nth: 1},
		{name: "D declaration", path: dPath, content: dSrc, marker: "public int $value", nth: 1},
		{name: "P $this->value", path: pPath, content: pSrc, marker: "$this->value", nth: 1},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1},
		{name: "D $this->value", path: dPath, content: dSrc, marker: "$this->value", nth: 1},
		{name: "T $this->value", path: tPath, content: tSrc, marker: "$this->value", nth: 1},
		{name: "Caller $p->value", path: callerPath, content: callerSrc, marker: "$p->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
		{name: "Caller $d->value", path: callerPath, content: callerSrc, marker: "$d->value", nth: 1},
	}

	var positiveEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			dialogCalls := 0
			pos := sharedReaderTraitPropertyValuePosition(t, inv.content, inv.marker, inv.nth)
			edit, err := ts.HandleRename(
				sharedReaderTraitPropertyRenameContext(t, inv.name, &dialogCalls),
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
				t.Errorf("%s: dialog Call invoked %d time(s), want exactly 1 for the two-declaration family", inv.name, dialogCalls)
			}
			if edit == nil {
				t.Fatalf("%s: HandleRename returned nil edit; want exact family edit set %v (dialogCalls=%d)",
					inv.name, wantEdits, dialogCalls)
			}
			if positiveEdit == nil {
				positiveEdit = edit
			}

			byFile := collectRenameEdits(t, edit)
			if _, ok := byFile[filepath.Clean(otherPath)]; ok {
				t.Errorf("%s: unrelated Other.php must not receive edits: %+v", inv.name, byFile[filepath.Clean(otherPath)])
			}
			for _, token := range negativeCallerTokens {
				negPos := sharedReaderTraitPropertyValuePosition(t, callerSrc, token, 1)
				for _, e := range byFile[filepath.Clean(callerPath)] {
					if e.Range.Start.Line == negPos.Line &&
						e.Range.Start.Character <= negPos.Character &&
						negPos.Character < e.Range.End.Character {
						t.Errorf("%s: negative call site %s must stay untouched, got %+v", inv.name, token, e)
					}
				}
			}

			gotEdits := sharedReaderTraitPropertyNormalize(t, edit, fixturePaths)
			if strings.Join(gotEdits, "\n") != strings.Join(wantEdits, "\n") {
				t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantEdits, gotEdits)
			}

			counts := sharedReaderTraitPropertyEditCounts(t, edit)
			if len(counts) != len(wantCounts) {
				t.Errorf("%s: unexpected files in edit set: %+v", inv.name, counts)
			}
			for file, want := range wantCounts {
				if got := counts[file]; !sharedReaderTraitPropertyEqualCounts(got, want) {
					t.Errorf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
				}
			}
		})
	}
	if positiveEdit == nil {
		t.Fatal("no positive workspace edit was collected")
	}

	// Nothing may have changed on disk before the explicit apply.
	for _, tc := range []struct {
		path string
		src  string
	}{
		{pPath, pSrc}, {tPath, tSrc}, {cPath, cSrc},
		{dPath, dSrc}, {otherPath, otherSrc}, {callerPath, callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				filepath.Base(tc.path), tc.src, got)
		}
	}

	applyWorkspaceEditOnDisk(t, positiveEdit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function readP(): int {
        return $this->renamed;
    }
}
`
	wantT := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C extends P {
    use T;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantD := `<?php
namespace App;
class D extends C {
    use T;
    public int $renamed = 0;
    public function readD(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, D $d, Other $o, $u): void {
    echo $p->renamed;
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
		{"P.php", pPath, wantP},
		{"T.php", tPath, wantT},
		{"C.php", cPath, wantC},
		{"D.php", dPath, wantD},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("unexpected %s after shared-reader trait property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}

	// Negative isolation: Other.php stays byte-identical; C/T gained no
	// property declaration.
	if got := readTestFile(t, otherPath); got != otherSrc {
		t.Errorf("unrelated Other.php must remain byte-identical.\nwant:\n%s\ngot:\n%s", otherSrc, got)
	}
}
