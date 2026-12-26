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
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// interfaceFamilyTokenPosition locates the start of token inside the nth
// occurrence of marker in src and verifies the cursor is placed on that exact
// identifier token, not inside a longer identifier.
func interfaceFamilyTokenPosition(t *testing.T, src, marker, token string, nth int) protocol.Position {
	t.Helper()

	if strings.Contains(marker, "\n") {
		t.Fatalf("marker %q must be single-line", marker)
	}
	pos := positionOf(t, src, marker, nth)
	offset := strings.Index(marker, token)
	if offset < 0 {
		t.Fatalf("marker %q does not contain target token %q", marker, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII fixture offsets

	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside src for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], token) {
		t.Fatalf("position %+v targets %q, want token %q (marker %q)", pos, line[start:], token, marker)
	}
	end := start + len(token)
	if end < len(line) {
		next := line[end]
		if next == '_' ||
			(next >= 'a' && next <= 'z') ||
			(next >= 'A' && next <= 'Z') ||
			(next >= '0' && next <= '9') {
			t.Fatalf("position %+v targets inside longer identifier in line %q (marker %q)", pos, line, marker)
		}
	}
	return pos
}

func interfaceFamilyLocation(t *testing.T, path, src, marker, token string, nth int) protocol.Location {
	t.Helper()

	pos := interfaceFamilyTokenPosition(t, src, marker, token, nth)
	return protocol.Location{
		URI: util.PathToURI(path),
		Range: protocol.Range{
			Start: pos,
			End: protocol.Position{
				Line:      pos.Line,
				Character: pos.Character + uint32(len(token)), //nolint:gosec // ASCII fixture token
			},
		},
	}
}

func interfaceFamilyNormalizeLocations(t *testing.T, locs []protocol.Location) []string {
	t.Helper()

	out := make([]string, 0, len(locs))
	for _, loc := range locs {
		path, err := util.URIToPath(loc.URI)
		if err != nil {
			t.Fatalf("uriToPath: %v", err)
		}
		out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d",
			filepath.Clean(path),
			loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character))
	}
	sort.Strings(out)
	return out
}

func interfaceFamilyAssertLocationsExact(t *testing.T, label string, got, want []protocol.Location) {
	t.Helper()

	gotSorted := interfaceFamilyNormalizeLocations(t, got)
	wantSorted := interfaceFamilyNormalizeLocations(t, want)
	if strings.Join(gotSorted, "\n") != strings.Join(wantSorted, "\n") {
		t.Errorf("%s: locations = %v, want exactly %v", label, gotSorted, wantSorted)
	}
}

func interfaceFamilyAssertFamily(
	t *testing.T,
	idx *indexer.Indexer,
	label, class, member string,
	want []string,
) {
	t.Helper()

	family, err := idx.MemberFamily(class, member)
	if err != nil {
		t.Fatalf("%s: MemberFamily(%s, %s) failed: %v", label, class, member, err)
	}
	got := make([]string, 0, len(family))
	for _, symbol := range family {
		got = append(got, symbol.Name)
	}
	sort.Strings(got)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, "\n") != strings.Join(wantSorted, "\n") {
		t.Errorf("%s: MemberFamily(%s, %s) = %v, want exactly %v", label, class, member, got, wantSorted)
	}
}

func interfaceFamilyUsageLocations(t *testing.T, refs []store.UsageInfo) []protocol.Location {
	t.Helper()

	out := make([]protocol.Location, 0, len(refs))
	for _, ref := range refs {
		if ref.Line < 1 || ref.EndLine < 1 {
			t.Fatalf("usage %+v has non-positive stored line numbers", ref)
		}
		out = append(out, protocol.Location{
			URI: util.PathToURI(ref.FilePath),
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(ref.Line - 1), //nolint:gosec // stored lines are 1-based
					Character: uint32(ref.Col),      //nolint:gosec // stored columns are non-negative
				},
				End: protocol.Position{
					Line:      uint32(ref.EndLine - 1), //nolint:gosec // stored lines are 1-based
					Character: uint32(ref.EndCol),      //nolint:gosec // stored columns are non-negative
				},
			},
		})
	}
	return out
}

func interfaceFamilyAssertReferences(
	t *testing.T,
	idx *indexer.Indexer,
	label, symbol string,
	want []protocol.Location,
) {
	t.Helper()

	refs, err := idx.FindAllReferences(symbol)
	if err != nil {
		t.Fatalf("%s: FindAllReferences(%s) failed: %v", label, symbol, err)
	}
	got := interfaceFamilyUsageLocations(t, refs)
	interfaceFamilyAssertLocationsExact(t, fmt.Sprintf("%s: FindAllReferences(%s)", label, symbol), got, want)
}

func interfaceFamilyEditKey(path string, start protocol.Position, token, newName string) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(filepath.Clean(path)),
		start.Line, start.Character,
		start.Line, start.Character+uint32(len(token)), //nolint:gosec // ASCII fixture token
		newName)
}

func interfaceFamilyNormalizeRenameEdits(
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

type interfaceFamilyInvocation struct {
	name   string
	path   string
	src    string
	marker string
	token  string
	nth    int
}

type interfaceFamilyProtectedToken struct {
	label  string
	path   string
	src    string
	marker string
	token  string
	nth    int
}

type interfaceFamilyDialogCapture struct {
	calls  int
	method string
	params any
}

func interfaceFamilyRenameContext(capture *interfaceFamilyDialogCapture) *glsp.Context {
	return &glsp.Context{Call: func(method string, params any, result any) {
		capture.calls++
		capture.method = method
		capture.params = params
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
}

func interfaceFamilyAssertTokenUntouched(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	path, src, marker, token string,
	nth int,
) {
	t.Helper()

	pos := interfaceFamilyTokenPosition(t, src, marker, token, nth)
	end := protocol.Position{
		Line:      pos.Line,
		Character: pos.Character + uint32(len(token)), //nolint:gosec // ASCII fixture token
	}
	byFile := collectRenameEdits(t, edit)
	for _, e := range byFile[filepath.Clean(path)] {
		if e.Range.Start.Line != pos.Line || e.Range.End.Line != pos.Line {
			continue
		}
		if e.Range.Start.Character < end.Character && pos.Character < e.Range.End.Character {
			t.Errorf("%s: edit %+v overlaps protected token %q at %v-%v",
				label, e, token, pos, end)
		}
	}
}

func interfaceFamilyAssertFamilyRename(
	t *testing.T,
	ts *TestServer,
	member string,
	dialogDeclarations int,
	invocations []interfaceFamilyInvocation,
	newName string,
	wantEdits []string,
	fixturePaths []string,
	protected []interfaceFamilyProtectedToken,
) {
	t.Helper()

	wantSorted := append([]string(nil), wantEdits...)
	sort.Strings(wantSorted)
	wantMessage := fmt.Sprintf("Rename %q in %d declarations?", member, dialogDeclarations)
	wantActions := []protocol.MessageActionItem{
		{Title: "Rename this method only"},
		{Title: "Rename method and all overrides"},
	}
	var baseline []string
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			capture := &interfaceFamilyDialogCapture{}
			pos := interfaceFamilyTokenPosition(t, inv.src, inv.marker, inv.token, inv.nth)
			edit, err := ts.HandleRename(
				interfaceFamilyRenameContext(capture),
				&protocol.RenameParams{
					TextDocumentPositionParams: protocol.TextDocumentPositionParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
						Position:     pos,
					},
					NewName: newName,
				},
			)
			if err != nil {
				t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
			}
			if capture.calls != 1 {
				t.Errorf("%s: dialog Call invoked %d time(s), want exactly 1 for the family rename", inv.name, capture.calls)
			} else {
				if capture.method != string(protocol.ServerWindowShowMessageRequest) {
					t.Errorf("%s: dialog method = %q, want %q", inv.name, capture.method, protocol.ServerWindowShowMessageRequest)
				}
				params, ok := capture.params.(protocol.ShowMessageRequestParams)
				if !ok {
					t.Errorf("%s: dialog params type = %T, want protocol.ShowMessageRequestParams", inv.name, capture.params)
				} else {
					if params.Type != protocol.MessageTypeInfo {
						t.Errorf("%s: dialog message type = %v, want %v", inv.name, params.Type, protocol.MessageTypeInfo)
					}
					if params.Message != wantMessage {
						t.Errorf("%s: dialog message = %q, want %q", inv.name, params.Message, wantMessage)
					}
					if len(params.Actions) != len(wantActions) {
						t.Errorf("%s: dialog actions = %+v, want %+v", inv.name, params.Actions, wantActions)
					} else {
						for i, wantAction := range wantActions {
							if params.Actions[i].Title != wantAction.Title {
								t.Errorf("%s: dialog action[%d] = %q, want %q",
									inv.name, i, params.Actions[i].Title, wantAction.Title)
							}
						}
					}
				}
			}
			if edit == nil {
				t.Fatalf("%s: HandleRename returned nil edit; want exact family edit set %v", inv.name, wantSorted)
			}
			got := interfaceFamilyNormalizeRenameEdits(t, edit, fixturePaths)
			if strings.Join(got, "\n") != strings.Join(wantSorted, "\n") {
				t.Errorf("%s: exact family rename edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantSorted, got)
			}
			if baseline == nil {
				baseline = got
			} else if strings.Join(baseline, "\n") != strings.Join(got, "\n") {
				t.Errorf("%s: edit set differs from baseline.\nbaseline: %v\ngot:      %v", inv.name, baseline, got)
			}
			for _, token := range protected {
				interfaceFamilyAssertTokenUntouched(
					t, fmt.Sprintf("%s: protected %s", inv.name, token.label), edit,
					token.path, token.src, token.marker, token.token, token.nth)
			}
		})
	}
	if baseline == nil {
		t.Fatal("no family rename invocation collected an edit set")
	}
}

// TestInterfaceFamilyTraitSuppliedImplementation pins the symmetric method
// override family when a class implements an interface and gets the method
// implementation from a trait. MemberFamily, references, and dialog family
// rename must treat the interface declaration, the trait declaration, and the
// implementor's calls as one family regardless of which member roots the
// query, while the unrelated Other::save stays isolated.
func TestInterfaceFamilyTraitSuppliedImplementation(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	traitPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	traitSrc := `<?php
namespace App;
trait T {
    public function save(): void {
        // trait body must stay untouched
    }
    public function keep(): void {}
}
`
	cSrc := `<?php
namespace App;
class C implements I {
    use T;
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, C $c, Other $o): void {
    $i->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, traitPath, traitSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, traitPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\T::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "trait root", "App\\T", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\T::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	traitDeclLoc := interfaceFamilyLocation(t, traitPath, traitSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(traitPath, traitDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, traitPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "trait declaration", path: traitPath, src: traitSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
		{label: "unrelated trait method", path: traitPath, src: traitSrc, marker: "public function keep", token: "keep", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyInheritedParentImplementation pins the symmetric method
// override family when a class implements an interface but inherits the
// matching method from a parent class that does not itself implement the
// interface. The interface and parent declarations, the implementor, and all
// three typed call sites form one family regardless of the query root, while
// Other::save stays isolated.
func TestInterfaceFamilyInheritedParentImplementation(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	pSrc := `<?php
namespace App;
class P {
    public function save(): void {}
}
`
	cSrc := `<?php
namespace App;
class C extends P implements I {
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, P $p, C $c, Other $o): void {
    $i->save();
    $p->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, pPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\P::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "parent root", "App\\P", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	pCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$p->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, pCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\P::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	pDeclLoc := interfaceFamilyLocation(t, pPath, pSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(pPath, pDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, pCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, pPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "parent declaration", path: pPath, src: pSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $p->save", path: callerPath, src: callerSrc, marker: "$p->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyInheritedParentOverride pins the symmetric method family
// when a class both extends a parent declaring save and implements an
// interface declaring save, overriding the method itself. All three
// declarations and every typed call site belong to one family from any root.
func TestInterfaceFamilyInheritedParentOverride(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	pSrc := `<?php
namespace App;
class P {
    public function save(): void {}
}
`
	cSrc := `<?php
namespace App;
class C extends P implements I {
    public function save(): void {}
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, P $p, C $c, Other $o): void {
    $i->save();
    $p->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, pPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\P::save", "App\\C::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "parent root", "App\\P", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "override root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	pCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$p->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, pCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\P::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\C::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	pDeclLoc := interfaceFamilyLocation(t, pPath, pSrc, "public function save", "save", 1)
	cDeclLoc := interfaceFamilyLocation(t, cPath, cSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(pPath, pDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(cPath, cDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, pCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, pPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "parent declaration", path: pPath, src: pSrc, marker: "public function save", token: "save", nth: 1},
		{name: "override declaration", path: cPath, src: cSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $p->save", path: callerPath, src: callerSrc, marker: "$p->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 3, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyTraitChain pins the symmetric method family through a
// nested trait composition: C implements I and uses T1, which uses T2 where
// save is declared. I and T2 declarations, nested traits, implementor, and
// both typed call sites belong to one family from every root.
func TestInterfaceFamilyTraitChain(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	t2Path := filepath.Join(root, "T2.php")
	t1Path := filepath.Join(root, "T1.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	t2Src := `<?php
namespace App;
trait T2 {
    public function save(): void {}
}
`
	t1Src := `<?php
namespace App;
trait T1 {
    use T2;
}
`
	cSrc := `<?php
namespace App;
class C implements I {
    use T1;
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, C $c, Other $o): void {
    $i->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, t2Path, t2Src)
	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, t2Path, t1Path, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\T2::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "declaring trait root", "App\\T2", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "nested trait root", "App\\T1", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\T2::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	t2DeclLoc := interfaceFamilyLocation(t, t2Path, t2Src, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(t2Path, t2DeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, t2Path, t1Path, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "declaring trait declaration", path: t2Path, src: t2Src, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyTraitOnParent pins the symmetric method family when the
// trait supplying save is used by a parent class while the child implements
// the interface. The interface and trait declarations, parent, child, and all
// three typed call sites form one family from every root.
func TestInterfaceFamilyTraitOnParent(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	traitPath := filepath.Join(root, "T.php")
	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	traitSrc := `<?php
namespace App;
trait T {
    public function save(): void {}
}
`
	pSrc := `<?php
namespace App;
class P {
    use T;
}
`
	cSrc := `<?php
namespace App;
class C extends P implements I {
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, P $p, C $c, Other $o): void {
    $i->save();
    $p->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, traitPath, traitSrc)
	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, traitPath, pPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\T::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "declaring trait root", "App\\T", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "parent root", "App\\P", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	pCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$p->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, pCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\T::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	traitDeclLoc := interfaceFamilyLocation(t, traitPath, traitSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(traitPath, traitDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, pCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, traitPath, pPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "trait declaration", path: traitPath, src: traitSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $p->save", path: callerPath, src: callerSrc, marker: "$p->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyDeepInheritedParent pins the symmetric method family for
// an explicit three-level inheritance chain: P declares save, M extends P and
// implements I, C extends M. I and P declarations, every intermediate type,
// and all four typed call sites belong to one family from every root.
func TestInterfaceFamilyDeepInheritedParent(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	pPath := filepath.Join(root, "P.php")
	mPath := filepath.Join(root, "M.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	pSrc := `<?php
namespace App;
class P {
    public function save(): void {}
}
`
	mSrc := `<?php
namespace App;
class M extends P implements I {
}
`
	cSrc := `<?php
namespace App;
class C extends M {
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I $i, P $p, M $m, C $c, Other $o): void {
    $i->save();
    $p->save();
    $m->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, pPath, pSrc)
	writeFile(t, mPath, mSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, pPath, mPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\P::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "parent root", "App\\P", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "middle root", "App\\M", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "leaf root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	pCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$p->save();", "save", 1)
	mCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$m->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, pCallLoc, mCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\P::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	pDeclLoc := interfaceFamilyLocation(t, pPath, pSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(pPath, pDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, pCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, mCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, pPath, mPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "parent declaration", path: pPath, src: pSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $p->save", path: callerPath, src: callerSrc, marker: "$p->save();", token: "save", nth: 1},
		{name: "Caller $m->save", path: callerPath, src: callerSrc, marker: "$m->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyMultiInterfaceSameImplementor pins a class implementing
// two interfaces that both declare save and overriding it once. Both interface
// declarations and the implementor declaration form one family from every
// root, and every typed call site is renamed, while Other::save stays
// isolated.
func TestInterfaceFamilyMultiInterfaceSameImplementor(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	i1Path := filepath.Join(root, "I1.php")
	i2Path := filepath.Join(root, "I2.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	i1Src := `<?php
namespace App;
interface I1 {
    public function save(): void;
}
`
	i2Src := `<?php
namespace App;
interface I2 {
    public function save(): void;
}
`
	cSrc := `<?php
namespace App;
class C implements I1, I2 {
    public function save(): void {}
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(I1 $i1, I2 $i2, C $c, Other $o): void {
    $i1->save();
    $i2->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, i1Path, i1Src)
	writeFile(t, i2Path, i2Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, i1Path, i2Path, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I1::save", "App\\I2::save", "App\\C::save"}
	interfaceFamilyAssertFamily(t, idx, "first interface root", "App\\I1", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "second interface root", "App\\I2", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	i1CallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i1->save();", "save", 1)
	i2CallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i2->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{i1CallLoc, i2CallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I1::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I2::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\C::save", wantRefs)

	i1DeclLoc := interfaceFamilyLocation(t, i1Path, i1Src, "public function save", "save", 1)
	i2DeclLoc := interfaceFamilyLocation(t, i2Path, i2Src, "public function save", "save", 1)
	cDeclLoc := interfaceFamilyLocation(t, cPath, cSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(i1Path, i1DeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(i2Path, i2DeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(cPath, cDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, i1CallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, i2CallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{i1Path, i2Path, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "first interface declaration", path: i1Path, src: i1Src, marker: "public function save", token: "save", nth: 1},
		{name: "second interface declaration", path: i2Path, src: i2Src, marker: "public function save", token: "save", nth: 1},
		{name: "implementor declaration", path: cPath, src: cSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i1->save", path: callerPath, src: callerSrc, marker: "$i1->save();", token: "save", nth: 1},
		{name: "Caller $i2->save", path: callerPath, src: callerSrc, marker: "$i2->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 3, invocations, "persist", wantEdits, fixturePaths, protected)
}

// TestInterfaceFamilyLeadingBackslashTraitSuppliedImplementation pins the same
// symmetric family contract as the trait-supplied implementor case when the
// implementor uses leading-backslash spellings for its interface and trait
// (`implements \App\I { use \App\T; }`) and the caller uses leading-backslash
// parameter type hints. Rename must edit only the declaration and call member
// tokens, preserving every leading-backslash source spelling.
func TestInterfaceFamilyLeadingBackslashTraitSuppliedImplementation(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	traitPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	traitSrc := `<?php
namespace App;
trait T {
    public function save(): void {}
    public function keep(): void {}
}
`
	cSrc := `<?php
namespace App;
class C implements \App\I {
    use \App\T;
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(\App\I $i, \App\C $c, \App\Other $o): void {
    $i->save();
    $c->save();
    $o->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, traitPath, traitSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, traitPath, cPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\T::save"}
	interfaceFamilyAssertFamily(t, idx, "interface root", "App\\I", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "trait root", "App\\T", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "implementor root", "App\\C", "save", wantFamily)
	interfaceFamilyAssertFamily(t, idx, "unrelated control", "App\\Other", "save", []string{"App\\Other::save"})

	iCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	cCallLoc := interfaceFamilyLocation(t, callerPath, callerSrc, "$c->save();", "save", 1)
	wantRefs := []protocol.Location{iCallLoc, cCallLoc}
	interfaceFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	interfaceFamilyAssertReferences(t, idx, "references", "App\\T::save", wantRefs)

	iDeclLoc := interfaceFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	traitDeclLoc := interfaceFamilyLocation(t, traitPath, traitSrc, "public function save", "save", 1)
	wantEdits := []string{
		interfaceFamilyEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(traitPath, traitDeclLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		interfaceFamilyEditKey(callerPath, cCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, traitPath, cPath, otherPath, callerPath}
	invocations := []interfaceFamilyInvocation{
		{name: "interface declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "trait declaration", path: traitPath, src: traitSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $c->save", path: callerPath, src: callerSrc, marker: "$c->save();", token: "save", nth: 1},
	}
	protected := []interfaceFamilyProtectedToken{
		{label: "Other declaration", path: otherPath, src: otherSrc, marker: "public function save", token: "save", nth: 1},
		{label: "Other call", path: callerPath, src: callerSrc, marker: "$o->save();", token: "save", nth: 1},
		{label: "leading-backslash implements", path: cPath, src: cSrc, marker: `class C implements \App\I {`, token: `\App\I`, nth: 1},
		{label: "leading-backslash trait use", path: cPath, src: cSrc, marker: `use \App\T;`, token: `\App\T`, nth: 1},
		{label: "leading-backslash interface type hint", path: callerPath, src: callerSrc, marker: `function call(\App\I $i, \App\C $c, \App\Other $o): void {`, token: `\App\I`, nth: 1},
		{label: "leading-backslash implementor type hint", path: callerPath, src: callerSrc, marker: `function call(\App\I $i, \App\C $c, \App\Other $o): void {`, token: `\App\C`, nth: 1},
		{label: "leading-backslash other type hint", path: callerPath, src: callerSrc, marker: `function call(\App\I $i, \App\C $c, \App\Other $o): void {`, token: `\App\Other`, nth: 1},
		{label: "unrelated trait method", path: traitPath, src: traitSrc, marker: "public function keep", token: "keep", nth: 1},
	}
	interfaceFamilyAssertFamilyRename(
		t, ts, "save", 2, invocations, "persist", wantEdits, fixturePaths, protected)
}
