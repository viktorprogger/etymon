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

type traitConsumerPropertyInvocation struct {
	name    string
	path    string
	content string
	marker  string
	nth     int
}

// traitConsumerPropertyValuePosition locates marker and moves the cursor onto
// the trailing `value` identifier token, never onto `$`, `$this`, or `->`.
func traitConsumerPropertyValuePosition(t *testing.T, content, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain target identifier value", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], "value") {
		t.Fatalf("position %+v does not target value identifier in line %q (marker %q)", pos, line, marker)
	}
	end := start + len("value")
	if end < len(line) {
		next := line[end]
		if next == '_' || (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') {
			t.Fatalf("position %+v targets inside longer identifier in line %q (marker %q)", pos, line, marker)
		}
	}
	return pos
}

func traitConsumerPropertyRenameContext(dialogCalls *int) *glsp.Context {
	return &glsp.Context{Call: func(method string, params any, result any) {
		*dialogCalls = *dialogCalls + 1
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
}

func traitConsumerPropertyCleanedEdits(t *testing.T, edit *protocol.WorkspaceEdit) map[string][]protocol.TextEdit {
	t.Helper()
	raw := collectRenameEdits(t, edit)
	out := make(map[string][]protocol.TextEdit, len(raw))
	for path, edits := range raw {
		clean := filepath.Clean(path)
		out[clean] = append(out[clean], edits...)
	}
	return out
}

func traitConsumerPropertyNormalize(t *testing.T, byFile map[string][]protocol.TextEdit, knownPaths []string) []string {
	t.Helper()
	known := make(map[string]bool, len(knownPaths))
	for _, path := range knownPaths {
		known[filepath.Clean(path)] = true
	}
	out := make([]string, 0)
	for path, edits := range byFile {
		if !known[path] {
			t.Errorf("rename produced edits for unexpected file %s: %+v", path, edits)
			continue
		}
		for _, edit := range edits {
			out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
				filepath.Base(path),
				edit.Range.Start.Line, edit.Range.Start.Character,
				edit.Range.End.Line, edit.Range.End.Character,
				edit.NewText))
		}
	}
	sort.Strings(out)
	return out
}

func traitConsumerPropertyEqualStrings(a, b []string) bool {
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

func traitConsumerPropertyDeclarationEditKey(t *testing.T, path, src string) string {
	t.Helper()
	start := positionOf(t, src, "$value", 1)
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(path),
		start.Line, start.Character,
		start.Line, start.Character+uint32(len("$value")), //nolint:gosec // ASCII test fixture positions
		"$renamed")
}

func traitConsumerPropertyMemberEditKey(t *testing.T, path, src, marker string, nth int) string {
	t.Helper()
	start := traitConsumerPropertyValuePosition(t, src, marker, nth)
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(path),
		start.Line, start.Character,
		start.Line, start.Character+uint32(len("value")), //nolint:gosec // ASCII test fixture positions
		"renamed")
}

func traitConsumerPropertyAssertTokenUnedited(
	t *testing.T,
	invocation string,
	byFile map[string][]protocol.TextEdit,
	neg traitConsumerPropertyInvocation,
) {
	t.Helper()
	pos := traitConsumerPropertyValuePosition(t, neg.content, neg.marker, neg.nth)
	for _, edit := range byFile[filepath.Clean(neg.path)] {
		if edit.Range.Start.Line == pos.Line &&
			edit.Range.Start.Character <= pos.Character &&
			pos.Character < edit.Range.End.Character {
			t.Errorf("%s: negative token %s (%s) must stay untouched, got edit %+v",
				invocation, neg.marker, neg.name, edit)
		}
	}
}

func traitConsumerPropertyRunPositiveInvocation(
	t *testing.T,
	ts *TestServer,
	inv traitConsumerPropertyInvocation,
	knownPaths []string,
	wantNormalized []string,
	negativePaths []string,
	negativeTokens []traitConsumerPropertyInvocation,
) *protocol.WorkspaceEdit {
	t.Helper()
	dialogCalls := 0
	pos := traitConsumerPropertyValuePosition(t, inv.content, inv.marker, inv.nth)
	edit, err := ts.HandleRename(
		traitConsumerPropertyRenameContext(&dialogCalls),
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
	if dialogCalls != 0 {
		t.Errorf("%s: dialog invoked %d time(s), want 0 for a single-declaration property family",
			inv.name, dialogCalls)
	}
	if edit == nil {
		t.Fatalf("%s: HandleRename returned nil edit; want exact edit set %v", inv.name, wantNormalized)
	}

	byFile := traitConsumerPropertyCleanedEdits(t, edit)
	for _, path := range negativePaths {
		if edits := byFile[filepath.Clean(path)]; len(edits) != 0 {
			t.Errorf("%s: negative file %s must stay untouched, got %+v",
				inv.name, filepath.Base(path), edits)
		}
	}
	for _, neg := range negativeTokens {
		traitConsumerPropertyAssertTokenUnedited(t, inv.name, byFile, neg)
	}

	gotNormalized := traitConsumerPropertyNormalize(t, byFile, knownPaths)
	if !traitConsumerPropertyEqualStrings(gotNormalized, wantNormalized) {
		t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantNormalized, gotNormalized)
	}
	return edit
}

// TestTraitConsumerPropertyTraitReadsClassProperty pins PI-002: a trait
// method that reads a property declared by its consuming class (through
// inheritance) belongs to the class property family. Rename from any class
// declaration/usage, the trait usage, or the typed call site must produce the
// exact same single-declaration family edit set with no dialog, and the trait
// cursor must never yield a nil/no-op edit. An unrelated class+trait family
// with the same property name must remain isolated.
func TestTraitConsumerPropertyTraitReadsClassProperty(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	tPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	otherBasePath := filepath.Join(root, "OtherBase.php")
	tuPath := filepath.Join(root, "TU.php")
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
	otherBaseSrc := `<?php
namespace App;
class OtherBase {
    public function readOtherBase(): int {
        return $this->value;
    }
}
`
	tuSrc := `<?php
namespace App;
trait TU {
    public function readTU(): int {
        return $this->value;
    }
}
`
	otherSrc := `<?php
namespace App;
class Other extends OtherBase {
    use TU;
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(C $c, Other $o, $u): void {
    echo $c->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherBasePath, otherBaseSrc)
	writeFile(t, tuPath, tuSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, pPath, tPath, cPath, otherBasePath, tuPath, otherPath, callerPath)

	fixturePaths := []string{pPath, tPath, cPath, otherBasePath, tuPath, otherPath, callerPath}
	negativePaths := []string{otherBasePath, tuPath, otherPath}
	negativeTokens := []traitConsumerPropertyInvocation{
		{name: "negative $o->value", path: callerPath, content: callerSrc, marker: "$o->value", nth: 1},
		{name: "negative $u->value", path: callerPath, content: callerSrc, marker: "$u->value", nth: 1},
	}

	wantEdits := []string{
		traitConsumerPropertyDeclarationEditKey(t, pPath, pSrc),
		traitConsumerPropertyMemberEditKey(t, pPath, pSrc, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, cPath, cSrc, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, tPath, tSrc, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, callerPath, callerSrc, "$c->value", 1),
	}
	sort.Strings(wantEdits)

	invocations := []traitConsumerPropertyInvocation{
		{name: "P declaration", path: pPath, content: pSrc, marker: "$value", nth: 1},
		{name: "P $this->value", path: pPath, content: pSrc, marker: "$this->value", nth: 1},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1},
		{name: "T $this->value", path: tPath, content: tSrc, marker: "$this->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
	}

	var storedEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			edit := traitConsumerPropertyRunPositiveInvocation(
				t, ts, inv, fixturePaths, wantEdits, negativePaths, negativeTokens,
			)
			if storedEdit == nil && edit != nil {
				storedEdit = edit
			}
		})
	}
	if storedEdit == nil {
		t.Fatal("no positive invocation returned a workspace edit")
	}

	// Nothing may have changed on disk before the explicit apply.
	for _, tc := range []struct {
		path string
		src  string
	}{
		{pPath, pSrc}, {tPath, tSrc}, {cPath, cSrc},
		{otherBasePath, otherBaseSrc}, {tuPath, tuSrc}, {otherPath, otherSrc},
		{callerPath, callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				filepath.Base(tc.path), tc.src, got)
		}
	}

	applyWorkspaceEditOnDisk(t, storedEdit)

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
	wantCaller := `<?php
namespace App;
function touch(C $c, Other $o, $u): void {
    echo $c->renamed;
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
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("unexpected %s after trait-consumer property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}
	for _, tc := range []struct {
		name string
		path string
		src  string
	}{
		{"OtherBase.php", otherBasePath, otherBaseSrc},
		{"TU.php", tuPath, tuSrc},
		{"Other.php", otherPath, otherSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Errorf("negative file %s must remain byte-identical.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.src, got)
		}
	}
}

// TestTraitConsumerPropertyOuterTraitDeclaresInnerTraitRead pins PI-003: an
// outer trait declares the property while a composed inner trait only reads
// `$this->value`; consuming traits and class inherit that family through trait
// composition. MemberFamily must resolve to the single outer-trait declaration
// from every level, and rename from every declaration/usage/call-site must
// produce the exact same no-dialog edit set. The inner-trait cursor must
// resolve to the outer trait declaration and never return nil/no edit, while
// an unrelated same-named trait/class family remains isolated.
func TestTraitConsumerPropertyOuterTraitDeclaresInnerTraitRead(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	t3Path := filepath.Join(root, "T3.php")
	t2Path := filepath.Join(root, "T2.php")
	t1Path := filepath.Join(root, "T1.php")
	cPath := filepath.Join(root, "C.php")
	tOtherPath := filepath.Join(root, "TOther.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	t3Src := `<?php
namespace App;
trait T3 {
    public function readT3(): int {
        return $this->value;
    }
}
`
	t2Src := `<?php
namespace App;
trait T2 {
    use T3;
    public int $value = 0;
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
	otherSrc := `<?php
namespace App;
class Other {
    use TOther;
    public function readOther(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(C $c, Other $o, $u): void {
    echo $c->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, t3Path, t3Src)
	writeFile(t, t2Path, t2Src)
	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, tOtherPath, tOtherSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t3Path, t2Path, t1Path, cPath, tOtherPath, otherPath, callerPath)

	const wantFamilyName = "App\\T2::$value"
	for _, owner := range []string{"App\\T2", "App\\T3", "App\\T1", "App\\C"} {
		family, err := idx.MemberFamily(owner, "$value")
		if err != nil {
			t.Errorf("MemberFamily(%s, $value) failed: %v", owner, err)
			continue
		}
		names := make([]string, 0, len(family))
		for _, symbol := range family {
			names = append(names, symbol.Name)
		}
		if len(names) != 1 || names[0] != wantFamilyName {
			t.Errorf("MemberFamily(%s, $value) = %v, want exactly [%s]", owner, names, wantFamilyName)
		}
	}

	fixturePaths := []string{t3Path, t2Path, t1Path, cPath, tOtherPath, otherPath, callerPath}
	negativePaths := []string{tOtherPath, otherPath}
	negativeTokens := []traitConsumerPropertyInvocation{
		{name: "negative $o->value", path: callerPath, content: callerSrc, marker: "$o->value", nth: 1},
		{name: "negative $u->value", path: callerPath, content: callerSrc, marker: "$u->value", nth: 1},
	}

	wantEdits := []string{
		traitConsumerPropertyDeclarationEditKey(t, t2Path, t2Src),
		traitConsumerPropertyMemberEditKey(t, t2Path, t2Src, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, t3Path, t3Src, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, t1Path, t1Src, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, cPath, cSrc, "$this->value", 1),
		traitConsumerPropertyMemberEditKey(t, callerPath, callerSrc, "$c->value", 1),
	}
	sort.Strings(wantEdits)

	invocations := []traitConsumerPropertyInvocation{
		{name: "T2 declaration", path: t2Path, content: t2Src, marker: "$value", nth: 1},
		{name: "T2 $this->value", path: t2Path, content: t2Src, marker: "$this->value", nth: 1},
		{name: "T3 $this->value", path: t3Path, content: t3Src, marker: "$this->value", nth: 1},
		{name: "T1 $this->value", path: t1Path, content: t1Src, marker: "$this->value", nth: 1},
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value", nth: 1},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value", nth: 1},
	}

	var storedEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			edit := traitConsumerPropertyRunPositiveInvocation(
				t, ts, inv, fixturePaths, wantEdits, negativePaths, negativeTokens,
			)
			if storedEdit == nil && edit != nil {
				storedEdit = edit
			}
		})
	}
	if storedEdit == nil {
		t.Fatal("no positive invocation returned a workspace edit")
	}

	for _, tc := range []struct {
		path string
		src  string
	}{
		{t3Path, t3Src}, {t2Path, t2Src}, {t1Path, t1Src}, {cPath, cSrc},
		{tOtherPath, tOtherSrc}, {otherPath, otherSrc}, {callerPath, callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				filepath.Base(tc.path), tc.src, got)
		}
	}

	applyWorkspaceEditOnDisk(t, storedEdit)

	wantT3 := `<?php
namespace App;
trait T3 {
    public function readT3(): int {
        return $this->renamed;
    }
}
`
	wantT2 := `<?php
namespace App;
trait T2 {
    use T3;
    public int $renamed = 0;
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
function touch(C $c, Other $o, $u): void {
    echo $c->renamed;
    echo $o->value;
    echo $u->value;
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
		{"C.php", cPath, wantC},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("unexpected %s after outer-trait property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}
	for _, tc := range []struct {
		name string
		path string
		src  string
	}{
		{"TOther.php", tOtherPath, tOtherSrc},
		{"Other.php", otherPath, otherSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Errorf("negative file %s must remain byte-identical.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.src, got)
		}
	}
}
