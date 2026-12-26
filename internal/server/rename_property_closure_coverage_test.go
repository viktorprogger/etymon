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

// closureCoverageValueCursor resolves marker occurrence nth in src, moves
// offset characters into the match, and asserts the resulting position
// targets the standalone property identifier "value".
func closureCoverageValueCursor(t *testing.T, src, marker string, nth, offset int) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, marker, nth)
	pos.Character += uint32(offset) //nolint:gosec // test fixture positions are ASCII
	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v is outside source", pos)
	}
	line := lines[pos.Line]
	if int(pos.Character) > len(line) || !strings.HasPrefix(line[pos.Character:], "value") {
		t.Fatalf("position %+v does not target value token in line %q", pos, line)
	}
	end := int(pos.Character) + len("value")
	if end < len(line) {
		c := line[end]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			t.Fatalf("position %+v targets inside a longer identifier in line %q", pos, line)
		}
	}
	return pos
}

func closureCoverageEditLine(path string, pos protocol.Position, tokenLen int, newText string) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(path),
		pos.Line, pos.Character,
		pos.Line, pos.Character+uint32(tokenLen), //nolint:gosec // fixture token length
		newText)
}

func closureCoverageNormalize(byFile map[string][]protocol.TextEdit) []string {
	out := make([]string, 0)
	for path, edits := range byFile {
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

func closureCoverageEqual(a, b []string) bool {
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

func closureCoverageFamilyNames(t *testing.T, idx *indexer.Indexer, typeName, member string) []string {
	t.Helper()
	family, err := idx.MemberFamily(typeName, member)
	if err != nil {
		t.Fatalf("MemberFamily(%s, %s) failed: %v", typeName, member, err)
	}
	names := make([]string, 0, len(family))
	for _, symbol := range family {
		names = append(names, symbol.Name)
	}
	sort.Strings(names)
	return names
}

func closureCoverageIndexedFixtures(t *testing.T, ts *TestServer, order []string, sources map[string]string) (*indexer.Indexer, map[string]string) {
	t.Helper()
	paths := make(map[string]string, len(order))
	indexPaths := make([]string, 0, len(order))
	for _, name := range order {
		path := filepath.Join(ts.tmpDir, name+".php")
		paths[name] = path
		writeFile(t, path, sources[name])
		indexPaths = append(indexPaths, path)
	}
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, indexPaths...)
	return idx, paths
}

type closureCoverageInvocation struct {
	name string
	path string
	pos  protocol.Position
}

// closureCoverageRunInvocations invokes HandleRename at every supplied entry
// point, requiring exactly one family dialog per invocation and the identical
// exact normalized edit set for all of them. It returns the first workspace
// edit for the caller to apply and inspect on disk.
func closureCoverageRunInvocations(t *testing.T, ts *TestServer, invocations []closureCoverageInvocation, wantCounts map[string]int, wantCanonical []string) *protocol.WorkspaceEdit {
	t.Helper()
	var firstEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		calls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			calls++
			if method != string(protocol.ServerWindowShowMessageRequest) {
				t.Errorf("%s: unexpected client request %q", inv.name, method)
			}
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
				Position:     inv.pos,
			},
			NewName: "renamed",
		})
		if calls != 1 {
			t.Errorf("%s: family rename requested %d dialog call(s), want exactly 1", inv.name, calls)
		}
		if err != nil {
			t.Errorf("%s: HandleRename failed: %v", inv.name, err)
			continue
		}
		if edit == nil {
			t.Errorf("%s: HandleRename returned nil edit", inv.name)
			continue
		}
		if firstEdit == nil {
			firstEdit = edit
		}

		byFile := collectRenameEdits(t, edit)
		for path, want := range wantCounts {
			clean := filepath.Clean(path)
			if got := len(byFile[clean]); got != want {
				t.Errorf("%s: edits for %s = %d, want %d: %+v",
					inv.name, filepath.Base(path), got, want, byFile[clean])
			}
		}
		got := closureCoverageNormalize(byFile)
		if !closureCoverageEqual(got, wantCanonical) {
			t.Errorf("%s: edit set differs from exact family expectation.\nwant: %v\ngot:  %v",
				inv.name, wantCanonical, got)
		}
	}
	return firstEdit
}

// TestClosureCoverageRenamePropertyParentTraitConsumerFamily pins PI-001:
// a parent class property and a compatible trait property consumed by C and
// inherited by G/S form one member family. MemberFamily must expose exactly
// {App\P::$value, App\T::$value} from P, T, C, G, and S; renaming from any
// declaration, internal read, or typed call site must request exactly one
// dialog and produce the identical exact edit set, leaving unrelated Other,
// $o->value, and untyped $u->value untouched.
func TestClosureCoverageRenamePropertyParentTraitConsumerFamily(t *testing.T) {
	ts := NewTestServer(t)

	sources := map[string]string{
		"P": `<?php
namespace App;
class P {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`,
		"T": `<?php
namespace App;
trait T {
    public int $value = 0;
    public function traitRead(): int {
        return $this->value;
    }
}
`,
		"C": `<?php
namespace App;
class C extends P {
    use T;
    public function read(): int {
        return $this->value;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public function read(): int {
        return $this->value;
    }
}
`,
		"S": `<?php
namespace App;
class S extends P {
    public function read(): int {
        return $this->value;
    }
}
`,
		"Other": `<?php
namespace App;
class Other {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(P $p, C $c, G $g, S $s, Other $o, $u): void {
    $p->value = 1;
    $c->value = 2;
    $g->value = 3;
    $s->value = 4;
    $o->value = 5;
    $u->value = 6;
}
`,
	}

	order := []string{"P", "T", "C", "G", "S", "Other", "Caller"}
	idx, paths := closureCoverageIndexedFixtures(t, ts, order, sources)

	pPath, tPath := paths["P"], paths["T"]
	cPath, gPath, sPath := paths["C"], paths["G"], paths["S"]
	otherPath, callerPath := paths["Other"], paths["Caller"]

	pSrc, tSrc := sources["P"], sources["T"]
	cSrc, gSrc, sSrc := sources["C"], sources["G"], sources["S"]
	otherSrc, callerSrc := sources["Other"], sources["Caller"]

	wantFamily := []string{"App\\P::$value", "App\\T::$value"}
	for _, typeName := range []string{"App\\P", "App\\C", "App\\G", "App\\S", "App\\T"} {
		got := closureCoverageFamilyNames(t, idx, typeName, "$value")
		if !closureCoverageEqual(got, wantFamily) {
			t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", typeName, got, wantFamily)
		}
	}
	wantOtherFamily := []string{"App\\Other::$value"}
	if got := closureCoverageFamilyNames(t, idx, "App\\Other", "$value"); !closureCoverageEqual(got, wantOtherFamily) {
		t.Errorf("MemberFamily(App\\Other, $value) = %v, want exactly %v", got, wantOtherFamily)
	}

	decl := func(src string) protocol.Position {
		return closureCoverageValueCursor(t, src, "$value", 1, 1)
	}
	declRange := func(src string) protocol.Position {
		return positionOf(t, src, "$value", 1)
	}
	member := func(src, expr string) protocol.Position {
		return closureCoverageValueCursor(t, src, expr, 1, len(expr)-len("value"))
	}

	wantEdits := []string{
		closureCoverageEditLine(pPath, declRange(pSrc), len("$value"), "$renamed"),
		closureCoverageEditLine(pPath, member(pSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(tPath, declRange(tSrc), len("$value"), "$renamed"),
		closureCoverageEditLine(tPath, member(tSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(cPath, member(cSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(gPath, member(gSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(sPath, member(sSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$p->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$c->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$g->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$s->value"), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	wantCounts := map[string]int{
		pPath:      2,
		tPath:      2,
		cPath:      1,
		gPath:      1,
		sPath:      1,
		otherPath:  0,
		callerPath: 4,
	}

	invocations := []closureCoverageInvocation{
		{name: "P declaration", path: pPath, pos: decl(pSrc)},
		{name: "T declaration", path: tPath, pos: decl(tSrc)},
		{name: "P $this->value", path: pPath, pos: member(pSrc, "$this->value")},
		{name: "T $this->value", path: tPath, pos: member(tSrc, "$this->value")},
		{name: "C $this->value", path: cPath, pos: member(cSrc, "$this->value")},
		{name: "G $this->value", path: gPath, pos: member(gSrc, "$this->value")},
		{name: "S $this->value", path: sPath, pos: member(sSrc, "$this->value")},
		{name: "Caller $p->value", path: callerPath, pos: member(callerSrc, "$p->value")},
		{name: "Caller $c->value", path: callerPath, pos: member(callerSrc, "$c->value")},
		{name: "Caller $g->value", path: callerPath, pos: member(callerSrc, "$g->value")},
		{name: "Caller $s->value", path: callerPath, pos: member(callerSrc, "$s->value")},
	}

	edit := closureCoverageRunInvocations(t, ts, invocations, wantCounts, wantEdits)

	// No invocation may have modified files before the explicit apply.
	for _, name := range order {
		if got := readTestFile(t, paths[name]); got != sources[name] {
			t.Errorf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s", name, sources[name], got)
		}
	}

	if edit == nil {
		t.Fatal("no workspace edit collected from positive invocations")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantFiles := map[string]string{
		"P": `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"T": `<?php
namespace App;
trait T {
    public int $renamed = 0;
    public function traitRead(): int {
        return $this->renamed;
    }
}
`,
		"C": `<?php
namespace App;
class C extends P {
    use T;
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"S": `<?php
namespace App;
class S extends P {
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"Other": otherSrc,
		"Caller": `<?php
namespace App;
function touch(P $p, C $c, G $g, S $s, Other $o, $u): void {
    $p->renamed = 1;
    $c->renamed = 2;
    $g->renamed = 3;
    $s->renamed = 4;
    $o->value = 5;
    $u->value = 6;
}
`,
	}
	for _, name := range order {
		want, ok := wantFiles[name]
		if !ok {
			t.Fatalf("missing expected text for %s", name)
		}
		if got := readTestFile(t, paths[name]); got != want {
			t.Errorf("unexpected %s after family property rename.\nwant:\n%s\ngot:\n%s", name, want, got)
		}
	}
}

// TestClosureCoverageRenamePropertyTwoTraitFamily pins PI-004: a class using
// two traits that both declare compatible $value properties forms one family
// across TA, TB, the consuming class C, and subclass G. MemberFamily must
// expose exactly {App\TA::$value, App\TB::$value} from TA, TB, C, and G;
// renaming from either declaration, any $this->value read, or typed Caller
// accesses must request exactly one dialog and produce the identical exact
// edit set, leaving unrelated Other, $o->value, and untyped $u->value alone.
func TestClosureCoverageRenamePropertyTwoTraitFamily(t *testing.T) {
	ts := NewTestServer(t)

	sources := map[string]string{
		"TA": `<?php
namespace App;
trait TA {
    public int $value = 0;
    public function traitARead(): int {
        return $this->value;
    }
}
`,
		"TB": `<?php
namespace App;
trait TB {
    public int $value = 0;
    public function traitBRead(): int {
        return $this->value;
    }
}
`,
		"C": `<?php
namespace App;
class C {
    use TA, TB;
    public function read(): int {
        return $this->value;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public function read(): int {
        return $this->value;
    }
}
`,
		"Other": `<?php
namespace App;
class Other {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(C $c, G $g, Other $o, $u): void {
    $c->value = 1;
    $g->value = 2;
    $o->value = 3;
    $u->value = 4;
}
`,
	}

	order := []string{"TA", "TB", "C", "G", "Other", "Caller"}
	idx, paths := closureCoverageIndexedFixtures(t, ts, order, sources)

	taPath, tbPath := paths["TA"], paths["TB"]
	cPath, gPath := paths["C"], paths["G"]
	otherPath, callerPath := paths["Other"], paths["Caller"]

	taSrc, tbSrc := sources["TA"], sources["TB"]
	cSrc, gSrc := sources["C"], sources["G"]
	otherSrc, callerSrc := sources["Other"], sources["Caller"]

	wantFamily := []string{"App\\TA::$value", "App\\TB::$value"}
	for _, typeName := range []string{"App\\TA", "App\\TB", "App\\C", "App\\G"} {
		got := closureCoverageFamilyNames(t, idx, typeName, "$value")
		if !closureCoverageEqual(got, wantFamily) {
			t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", typeName, got, wantFamily)
		}
	}
	wantOtherFamily := []string{"App\\Other::$value"}
	if got := closureCoverageFamilyNames(t, idx, "App\\Other", "$value"); !closureCoverageEqual(got, wantOtherFamily) {
		t.Errorf("MemberFamily(App\\Other, $value) = %v, want exactly %v", got, wantOtherFamily)
	}

	decl := func(src string) protocol.Position {
		return closureCoverageValueCursor(t, src, "$value", 1, 1)
	}
	declRange := func(src string) protocol.Position {
		return positionOf(t, src, "$value", 1)
	}
	member := func(src, expr string) protocol.Position {
		return closureCoverageValueCursor(t, src, expr, 1, len(expr)-len("value"))
	}

	wantEdits := []string{
		closureCoverageEditLine(taPath, declRange(taSrc), len("$value"), "$renamed"),
		closureCoverageEditLine(taPath, member(taSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(tbPath, declRange(tbSrc), len("$value"), "$renamed"),
		closureCoverageEditLine(tbPath, member(tbSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(cPath, member(cSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(gPath, member(gSrc, "$this->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$c->value"), len("value"), "renamed"),
		closureCoverageEditLine(callerPath, member(callerSrc, "$g->value"), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	wantCounts := map[string]int{
		taPath:     2,
		tbPath:     2,
		cPath:      1,
		gPath:      1,
		otherPath:  0,
		callerPath: 2,
	}

	invocations := []closureCoverageInvocation{
		{name: "TA declaration", path: taPath, pos: decl(taSrc)},
		{name: "TB declaration", path: tbPath, pos: decl(tbSrc)},
		{name: "TA $this->value", path: taPath, pos: member(taSrc, "$this->value")},
		{name: "TB $this->value", path: tbPath, pos: member(tbSrc, "$this->value")},
		{name: "C $this->value", path: cPath, pos: member(cSrc, "$this->value")},
		{name: "G $this->value", path: gPath, pos: member(gSrc, "$this->value")},
		{name: "Caller $c->value", path: callerPath, pos: member(callerSrc, "$c->value")},
		{name: "Caller $g->value", path: callerPath, pos: member(callerSrc, "$g->value")},
	}

	edit := closureCoverageRunInvocations(t, ts, invocations, wantCounts, wantEdits)

	// No invocation may have modified files before the explicit apply.
	for _, name := range order {
		if got := readTestFile(t, paths[name]); got != sources[name] {
			t.Errorf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s", name, sources[name], got)
		}
	}

	if edit == nil {
		t.Fatal("no workspace edit collected from positive invocations")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantFiles := map[string]string{
		"TA": `<?php
namespace App;
trait TA {
    public int $renamed = 0;
    public function traitARead(): int {
        return $this->renamed;
    }
}
`,
		"TB": `<?php
namespace App;
trait TB {
    public int $renamed = 0;
    public function traitBRead(): int {
        return $this->renamed;
    }
}
`,
		"C": `<?php
namespace App;
class C {
    use TA, TB;
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public function read(): int {
        return $this->renamed;
    }
}
`,
		"Other": otherSrc,
		"Caller": `<?php
namespace App;
function touch(C $c, G $g, Other $o, $u): void {
    $c->renamed = 1;
    $g->renamed = 2;
    $o->value = 3;
    $u->value = 4;
}
`,
	}
	for _, name := range order {
		want, ok := wantFiles[name]
		if !ok {
			t.Fatalf("missing expected text for %s", name)
		}
		if got := readTestFile(t, paths[name]); got != want {
			t.Errorf("unexpected %s after family property rename.\nwant:\n%s\ngot:\n%s", name, want, got)
		}
	}
}
