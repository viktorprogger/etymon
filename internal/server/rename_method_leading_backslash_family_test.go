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

// leadingBackslashMethodFamilyTokenPosition locates the start of token inside
// the nth occurrence of marker in content and verifies the cursor is placed on
// that exact identifier token, not inside a longer identifier.
func leadingBackslashMethodFamilyTokenPosition(t *testing.T, content, marker, token string, nth int) protocol.Position {
	t.Helper()

	if strings.Contains(marker, "\n") {
		t.Fatalf("marker %q must be single-line", marker)
	}
	pos := positionOf(t, content, marker, nth)
	offset := strings.Index(marker, token)
	if offset < 0 {
		t.Fatalf("marker %q does not contain target token %q", marker, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII fixture offsets

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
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

func leadingBackslashMethodFamilyTokenRange(t *testing.T, content, marker, token string, nth int) protocol.Range {
	t.Helper()

	pos := leadingBackslashMethodFamilyTokenPosition(t, content, marker, token, nth)
	return protocol.Range{
		Start: pos,
		End: protocol.Position{
			Line:      pos.Line,
			Character: pos.Character + uint32(len(token)), //nolint:gosec // ASCII fixture token
		},
	}
}

func leadingBackslashMethodFamilyLocation(t *testing.T, path, content, marker, token string, nth int) protocol.Location {
	t.Helper()

	return protocol.Location{
		URI:   util.PathToURI(path),
		Range: leadingBackslashMethodFamilyTokenRange(t, content, marker, token, nth),
	}
}

func leadingBackslashMethodFamilyNormalizeLocations(t *testing.T, locs []protocol.Location) []string {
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

func leadingBackslashMethodFamilyAssertLocationsExact(t *testing.T, label string, got, want []protocol.Location) {
	t.Helper()

	gotSorted := leadingBackslashMethodFamilyNormalizeLocations(t, got)
	wantSorted := leadingBackslashMethodFamilyNormalizeLocations(t, want)
	if strings.Join(gotSorted, "\n") != strings.Join(wantSorted, "\n") {
		t.Errorf("%s: locations = %v, want exactly %v", label, gotSorted, wantSorted)
	}
}

func leadingBackslashMethodFamilyAssertFamily(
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

func leadingBackslashMethodFamilyUsageLocations(t *testing.T, refs []store.UsageInfo) []protocol.Location {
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

func leadingBackslashMethodFamilyAssertReferences(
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
	got := leadingBackslashMethodFamilyUsageLocations(t, refs)
	leadingBackslashMethodFamilyAssertLocationsExact(t, fmt.Sprintf("%s: FindAllReferences(%s)", label, symbol), got, want)
}

func leadingBackslashMethodFamilyAssertDefinition(
	t *testing.T,
	ts *TestServer,
	label, path string,
	pos protocol.Position,
	want protocol.Location,
) {
	t.Helper()

	got, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("%s: HandleDefinition failed: %v", label, err)
	}
	loc, ok := got.(protocol.Location)
	if !ok {
		t.Fatalf("%s: HandleDefinition = %#v, want protocol.Location %+v", label, got, want)
	}
	leadingBackslashMethodFamilyAssertLocationsExact(t, label, []protocol.Location{loc}, []protocol.Location{want})
}

// leadingBackslashMethodFamilyRenameContext counts client dialog requests while
// delegating selection to familyRenameContext.
func leadingBackslashMethodFamilyRenameContext(
	t *testing.T,
	label string,
	dialogCalls *int,
) *glsp.Context {
	t.Helper()

	base := familyRenameContext()
	return &glsp.Context{Call: func(method string, params any, result any) {
		*dialogCalls = *dialogCalls + 1
		if method != string(protocol.ServerWindowShowMessageRequest) {
			t.Errorf("%s: unexpected client request %q", label, method)
		}
		base.Call(method, params, result)
	}}
}

func leadingBackslashMethodFamilyRenameEditKey(
	path string,
	start protocol.Position,
	token, newName string,
) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(filepath.Clean(path)),
		start.Line, start.Character,
		start.Line, start.Character+uint32(len(token)), //nolint:gosec // ASCII fixture token
		newName)
}

func leadingBackslashMethodFamilyNormalizeRenameEdits(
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

type leadingBackslashMethodFamilyInvocation struct {
	name   string
	path   string
	src    string
	marker string
	token  string
	nth    int
}

func leadingBackslashMethodFamilyAssertFamilyRename(
	t *testing.T,
	ts *TestServer,
	invocations []leadingBackslashMethodFamilyInvocation,
	newName string,
	wantEdits []string,
	fixturePaths []string,
) {
	t.Helper()

	wantSorted := append([]string(nil), wantEdits...)
	sort.Strings(wantSorted)
	var baseline []string
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			dialogCalls := 0
			pos := leadingBackslashMethodFamilyTokenPosition(t, inv.src, inv.marker, inv.token, inv.nth)
			edit, err := ts.HandleRename(
				leadingBackslashMethodFamilyRenameContext(t, inv.name, &dialogCalls),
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
			if dialogCalls != 1 {
				t.Errorf("%s: dialog Call invoked %d time(s), want exactly 1 for the family rename", inv.name, dialogCalls)
			}
			if edit == nil {
				t.Fatalf("%s: HandleRename returned nil edit; want exact family edit set %v", inv.name, wantSorted)
			}
			got := leadingBackslashMethodFamilyNormalizeRenameEdits(t, edit, fixturePaths)
			if strings.Join(got, "\n") != strings.Join(wantSorted, "\n") {
				t.Errorf("%s: exact family rename edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantSorted, got)
			}
			if baseline == nil {
				baseline = got
			} else if strings.Join(baseline, "\n") != strings.Join(got, "\n") {
				t.Errorf("%s: edit set differs from baseline.\nbaseline: %v\ngot:      %v", inv.name, baseline, got)
			}
		})
	}
	if baseline == nil {
		t.Fatal("no family rename invocation collected an edit set")
	}
}

// TestLeadingBackslashMethodFamilyInterfaceImplementation pins the method
// family contract when a class implements an interface through a leading
// backslash (`implements \App\I`). MemberFamily, references, nearest
// definitions, and dialog family rename must all treat App\I::save and
// App\Impl::save as one family, while the unrelated Other::save stays isolated.
func TestLeadingBackslashMethodFamilyInterfaceImplementation(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	iPath := filepath.Join(root, "I.php")
	implPath := filepath.Join(root, "Impl.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	implSrc := `<?php
namespace App;
class Impl implements \App\I {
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
function call(I $i, Impl $impl, Other $other): void {
    $i->save();
    $impl->save();
    $other->save();
}
`

	writeFile(t, iPath, iSrc)
	writeFile(t, implPath, implSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, implPath, otherPath, callerPath)

	wantFamily := []string{"App\\I::save", "App\\Impl::save"}
	leadingBackslashMethodFamilyAssertFamily(t, idx, "interface family", "App\\I", "save", wantFamily)
	leadingBackslashMethodFamilyAssertFamily(t, idx, "implementation family", "App\\Impl", "save", wantFamily)

	iDeclLoc := leadingBackslashMethodFamilyLocation(t, iPath, iSrc, "public function save", "save", 1)
	implDeclLoc := leadingBackslashMethodFamilyLocation(t, implPath, implSrc, "public function save", "save", 1)
	iCallLoc := leadingBackslashMethodFamilyLocation(t, callerPath, callerSrc, "$i->save();", "save", 1)
	implCallLoc := leadingBackslashMethodFamilyLocation(t, callerPath, callerSrc, "$impl->save();", "save", 1)

	wantRefs := []protocol.Location{iCallLoc, implCallLoc}
	leadingBackslashMethodFamilyAssertReferences(t, idx, "references", "App\\I::save", wantRefs)
	leadingBackslashMethodFamilyAssertReferences(t, idx, "references", "App\\Impl::save", wantRefs)

	iCallPos := leadingBackslashMethodFamilyTokenPosition(t, callerSrc, "$i->save();", "save", 1)
	implCallPos := leadingBackslashMethodFamilyTokenPosition(t, callerSrc, "$impl->save();", "save", 1)
	leadingBackslashMethodFamilyAssertDefinition(t, ts, "Caller $i->save definition", callerPath, iCallPos, iDeclLoc)
	leadingBackslashMethodFamilyAssertDefinition(t, ts, "Caller $impl->save definition", callerPath, implCallPos, implDeclLoc)

	wantEdits := []string{
		leadingBackslashMethodFamilyRenameEditKey(iPath, iDeclLoc.Range.Start, "save", "persist"),
		leadingBackslashMethodFamilyRenameEditKey(implPath, implDeclLoc.Range.Start, "save", "persist"),
		leadingBackslashMethodFamilyRenameEditKey(callerPath, iCallLoc.Range.Start, "save", "persist"),
		leadingBackslashMethodFamilyRenameEditKey(callerPath, implCallLoc.Range.Start, "save", "persist"),
	}
	fixturePaths := []string{iPath, implPath, otherPath, callerPath}
	invocations := []leadingBackslashMethodFamilyInvocation{
		{name: "I declaration", path: iPath, src: iSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Impl declaration", path: implPath, src: implSrc, marker: "public function save", token: "save", nth: 1},
		{name: "Caller $i->save", path: callerPath, src: callerSrc, marker: "$i->save();", token: "save", nth: 1},
		{name: "Caller $impl->save", path: callerPath, src: callerSrc, marker: "$impl->save();", token: "save", nth: 1},
	}
	leadingBackslashMethodFamilyAssertFamilyRename(t, ts, invocations, "persist", wantEdits, fixturePaths)
}

// TestLeadingBackslashMethodFamilyClassInheritanceOverride pins the same
// method family contract for class inheritance through a leading backslash
// (`extends \App\Base`). App\Base::run and App\Child::run must form one family
// for MemberFamily, references, nearest definitions, and dialog family rename,
// leaving the unrelated Other::run isolated.
func TestLeadingBackslashMethodFamilyClassInheritanceOverride(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	basePath := filepath.Join(root, "Base.php")
	childPath := filepath.Join(root, "Child.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	baseSrc := `<?php
namespace App;
class Base {
    public function run(): void {}
}
`
	childSrc := `<?php
namespace App;
class Child extends \App\Base {
    public function run(): void {}
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function run(): void {}
}
`
	callerSrc := `<?php
namespace App;
function call(Base $b, Child $c, Other $o): void {
    $b->run();
    $c->run();
    $o->run();
}
`

	writeFile(t, basePath, baseSrc)
	writeFile(t, childPath, childSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, basePath, childPath, otherPath, callerPath)

	wantFamily := []string{"App\\Base::run", "App\\Child::run"}
	leadingBackslashMethodFamilyAssertFamily(t, idx, "base family", "App\\Base", "run", wantFamily)
	leadingBackslashMethodFamilyAssertFamily(t, idx, "child family", "App\\Child", "run", wantFamily)

	baseDeclLoc := leadingBackslashMethodFamilyLocation(t, basePath, baseSrc, "public function run", "run", 1)
	childDeclLoc := leadingBackslashMethodFamilyLocation(t, childPath, childSrc, "public function run", "run", 1)
	baseCallLoc := leadingBackslashMethodFamilyLocation(t, callerPath, callerSrc, "$b->run();", "run", 1)
	childCallLoc := leadingBackslashMethodFamilyLocation(t, callerPath, callerSrc, "$c->run();", "run", 1)

	wantRefs := []protocol.Location{baseCallLoc, childCallLoc}
	leadingBackslashMethodFamilyAssertReferences(t, idx, "references", "App\\Base::run", wantRefs)
	leadingBackslashMethodFamilyAssertReferences(t, idx, "references", "App\\Child::run", wantRefs)

	baseCallPos := leadingBackslashMethodFamilyTokenPosition(t, callerSrc, "$b->run();", "run", 1)
	childCallPos := leadingBackslashMethodFamilyTokenPosition(t, callerSrc, "$c->run();", "run", 1)
	leadingBackslashMethodFamilyAssertDefinition(t, ts, "Caller $b->run definition", callerPath, baseCallPos, baseDeclLoc)
	leadingBackslashMethodFamilyAssertDefinition(t, ts, "Caller $c->run definition", callerPath, childCallPos, childDeclLoc)

	wantEdits := []string{
		leadingBackslashMethodFamilyRenameEditKey(basePath, baseDeclLoc.Range.Start, "run", "execute"),
		leadingBackslashMethodFamilyRenameEditKey(childPath, childDeclLoc.Range.Start, "run", "execute"),
		leadingBackslashMethodFamilyRenameEditKey(callerPath, baseCallLoc.Range.Start, "run", "execute"),
		leadingBackslashMethodFamilyRenameEditKey(callerPath, childCallLoc.Range.Start, "run", "execute"),
	}
	fixturePaths := []string{basePath, childPath, otherPath, callerPath}
	invocations := []leadingBackslashMethodFamilyInvocation{
		{name: "Base declaration", path: basePath, src: baseSrc, marker: "public function run", token: "run", nth: 1},
		{name: "Child declaration", path: childPath, src: childSrc, marker: "public function run", token: "run", nth: 1},
		{name: "Caller $b->run", path: callerPath, src: callerSrc, marker: "$b->run();", token: "run", nth: 1},
		{name: "Caller $c->run", path: callerPath, src: callerSrc, marker: "$c->run();", token: "run", nth: 1},
	}
	leadingBackslashMethodFamilyAssertFamilyRename(t, ts, invocations, "execute", wantEdits, fixturePaths)
}
