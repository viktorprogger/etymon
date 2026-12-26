package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func leadingBackslashTraitAdaptationTokenPosition(
	t *testing.T,
	src, marker, token string,
	nth int,
) protocol.Position {
	t.Helper()
	offset := strings.Index(marker, token)
	if offset < 0 {
		t.Fatalf("marker %q does not contain target token %q", marker, token)
	}
	pos := positionOf(t, src, marker, nth)
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside src for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], token) {
		t.Fatalf("position %+v targets %q, want token %q (marker %q)", pos, line[start:], token, marker)
	}
	return pos
}

func leadingBackslashTraitAdaptationLocation(
	t *testing.T,
	path, src, marker, token string,
	nth int,
) protocol.Location {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	return protocol.Location{
		URI: util.PathToURI(path),
		Range: protocol.Range{
			Start: pos,
			End: protocol.Position{
				Line:      pos.Line,
				Character: pos.Character + uint32(len(token)), //nolint:gosec // ASCII test fixture token
			},
		},
	}
}

func leadingBackslashTraitAdaptationEditKey(
	t *testing.T,
	path, src, marker, token string,
	nth int,
	newText string,
) string {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	return fmt.Sprintf("%s:%d:%d-%d:%d=%s",
		filepath.Base(filepath.Clean(path)),
		pos.Line, pos.Character,
		pos.Line, pos.Character+uint32(len(token)), //nolint:gosec // ASCII test fixture token
		newText)
}

func leadingBackslashTraitAdaptationKnownPaths(paths ...string) map[string]bool {
	out := make(map[string]bool, len(paths))
	for _, path := range paths {
		out[filepath.Clean(path)] = true
	}
	return out
}

func leadingBackslashTraitAdaptationNormalizeEdits(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
	known map[string]bool,
) []string {
	t.Helper()
	out := make([]string, 0)
	byFile := collectRenameEdits(t, edit)
	for path, edits := range byFile {
		clean := filepath.Clean(path)
		if !known[clean] {
			t.Errorf("rename produced edits for unexpected file %s: %+v", path, edits)
			continue
		}
		for _, e := range edits {
			out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%s",
				filepath.Base(clean),
				e.Range.Start.Line, e.Range.Start.Character,
				e.Range.End.Line, e.Range.End.Character,
				e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

func leadingBackslashTraitAdaptationAssertEdits(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	want []string,
	known map[string]bool,
) {
	t.Helper()
	got := leadingBackslashTraitAdaptationNormalizeEdits(t, edit, known)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, "\n") != strings.Join(wantSorted, "\n") {
		t.Fatalf("%s: edits =\n%v\nwant:\n%v", label, got, wantSorted)
	}
}

func leadingBackslashTraitAdaptationAssertTokenUntouched(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	path, src, marker, token string,
	nth int,
) {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	end := protocol.Position{
		Line:      pos.Line,
		Character: pos.Character + uint32(len(token)), //nolint:gosec // ASCII test fixture token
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

func leadingBackslashTraitAdaptationRefLocation(ref store.UsageInfo) protocol.Location {
	return protocol.Location{
		URI: util.PathToURI(ref.FilePath),
		Range: protocol.Range{
			Start: protocol.Position{
				Line:      uint32(ref.Line - 1), //nolint:gosec // stored lines are 1-based
				Character: uint32(ref.Col),      //nolint:gosec // stored cols are non-negative
			},
			End: protocol.Position{
				Line:      uint32(ref.EndLine - 1), //nolint:gosec // stored lines are 1-based
				Character: uint32(ref.EndCol),      //nolint:gosec // stored cols are non-negative
			},
		},
	}
}

func leadingBackslashTraitAdaptationRefLocationSet(refs []store.UsageInfo) map[protocol.Location]bool {
	out := make(map[protocol.Location]bool, len(refs))
	for _, ref := range refs {
		out[leadingBackslashTraitAdaptationRefLocation(ref)] = true
	}
	return out
}

func leadingBackslashTraitAdaptationUsageSymbolAt(
	t *testing.T,
	usages []store.UsageInfo,
	src, marker, token string,
	nth int,
) string {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	wantLine := int(pos.Line) + 1 // stored lines are 1-based
	wantCol := int(pos.Character)
	for _, usage := range usages {
		if usage.Line == wantLine && usage.Col == wantCol {
			return usage.SymbolName
		}
	}
	t.Fatalf("no usage at token %q in %q (line %d col %d); usages=%+v",
		token, marker, wantLine, wantCol, usages)
	return ""
}

func leadingBackslashTraitAdaptationDefinitionAt(
	t *testing.T,
	ts *TestServer,
	path, src, marker, token string,
	nth int,
) any {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("HandleDefinition(%s) failed: %v", marker, err)
	}
	return res
}

func leadingBackslashTraitAdaptationAssertLocation(
	t *testing.T,
	label string,
	got any,
	want protocol.Location,
) {
	t.Helper()
	loc, ok := got.(protocol.Location)
	if !ok {
		t.Fatalf("%s: HandleDefinition = %#v, want protocol.Location %+v", label, got, want)
	}
	if loc != want {
		t.Fatalf("%s: HandleDefinition = %+v, want %+v", label, loc, want)
	}
}

func leadingBackslashTraitAdaptationHandleRename(
	t *testing.T,
	ts *TestServer,
	path, src, marker, token string,
	nth int,
	newName string,
) *protocol.WorkspaceEdit {
	t.Helper()
	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: newName,
	})
	if err != nil {
		t.Fatalf("HandleRename(%s) failed: %v", marker, err)
	}
	return edit
}

// TestLeadingBackslashTraitAdaptationResolutionInsteadof pins leading-backslash
// trait adaptation resolution for an `insteadof` clause: the adaptation rows
// keep the extractor contract spelling (`\Vendor\T1`), but member lookup,
// navigation, references, and rename must resolve the adapted trait and honor
// the excluded sibling trait.
func TestLeadingBackslashTraitAdaptationResolutionInsteadof(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir
	t1Path := filepath.Join(root, "Vendor", "T1.php")
	t2Path := filepath.Join(root, "Vendor", "T2.php")
	cPath := filepath.Join(root, "App", "C.php")
	callerPath := filepath.Join(root, "App", "Caller.php")

	const t1Src = `<?php
namespace Vendor;
trait T1 {
    public function foo(): void {}
}
`
	const t2Src = `<?php
namespace Vendor;
trait T2 {
    public function foo(): void {}
}
`
	const cSrc = `<?php
namespace App;
class C {
    use \Vendor\T1, \Vendor\T2 {
        \Vendor\T1::foo insteadof \Vendor\T2;
    }
}
`
	const callerSrc = `<?php
namespace App;
function callC(C $c): void {
    $c->foo();
}
`

	writeFile(t, t1Path, t1Src)
	writeFile(t, t2Path, t2Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t1Path, t2Path, cPath, callerPath)

	const t1DeclMarker = "public function foo(): void {}"
	const callerCallMarker = "$c->foo();"

	t.Run("FindMemberDefinition", func(t *testing.T) {
		def, err := idx.FindMemberDefinition("App\\C", "foo")
		if err != nil {
			t.Fatalf("FindMemberDefinition(App\\C, foo) failed: %v", err)
		}
		if def == nil {
			t.Fatalf("FindMemberDefinition(App\\C, foo) = nil, want Vendor\\T1::foo")
		}
		if def.Name != "Vendor\\T1::foo" || def.ParentName != "Vendor\\T1" {
			t.Fatalf("FindMemberDefinition(App\\C, foo) = %s (parent %s), want Vendor\\T1::foo (not excluded Vendor\\T2::foo)",
				def.Name, def.ParentName)
		}
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		want := leadingBackslashTraitAdaptationLocation(
			t, t1Path, t1Src, t1DeclMarker, "foo", 1)
		got := leadingBackslashTraitAdaptationDefinitionAt(
			t, ts, callerPath, callerSrc, callerCallMarker, "foo", 1)
		leadingBackslashTraitAdaptationAssertLocation(t, "HandleDefinition($c->foo())", got, want)
	})

	t.Run("UsageSymbolUsesCanonicalName", func(t *testing.T) {
		usages, err := idx.FindUsagesByFile(callerPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(Caller.php) failed: %v", err)
		}
		got := leadingBackslashTraitAdaptationUsageSymbolAt(
			t, usages, callerSrc, callerCallMarker, "foo", 1)
		if got != "Vendor\\T1::foo" {
			t.Errorf("usage at $c->foo() has symbol %q, want %q", got, "Vendor\\T1::foo")
		}
	})

	t.Run("MemberFamily", func(t *testing.T) {
		family, err := idx.MemberFamily("App\\C", "foo")
		if err != nil {
			t.Fatalf("MemberFamily(App\\C, foo) failed: %v", err)
		}
		names := make([]string, 0, len(family))
		for _, symbol := range family {
			names = append(names, symbol.Name)
		}
		sort.Strings(names)
		want := []string{"Vendor\\T1::foo", "Vendor\\T2::foo"}
		sort.Strings(want)
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("MemberFamily(App\\C, foo) = %v, want exactly %v", names, want)
		}
	})

	t.Run("References", func(t *testing.T) {
		callLoc := leadingBackslashTraitAdaptationLocation(
			t, callerPath, callerSrc, callerCallMarker, "foo", 1)

		t1Refs, err := idx.FindAllReferences("Vendor\\T1::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(Vendor\\T1::foo) failed: %v", err)
		}
		if !leadingBackslashTraitAdaptationRefLocationSet(t1Refs)[callLoc] {
			t.Errorf("references from Vendor\\T1::foo must include caller $c->foo(), got %+v", t1Refs)
		}

		t2Refs, err := idx.FindAllReferences("Vendor\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(Vendor\\T2::foo) failed: %v", err)
		}
		if leadingBackslashTraitAdaptationRefLocationSet(t2Refs)[callLoc] {
			t.Errorf("references from excluded Vendor\\T2::foo must exclude caller $c->foo(), got %+v", t2Refs)
		}
	})

	t.Run("Rename", func(t *testing.T) {
		known := leadingBackslashTraitAdaptationKnownPaths(t1Path, t2Path, cPath, callerPath)
		const adaptationMarker = `\Vendor\T1::foo insteadof \Vendor\T2;`
		wantEdits := []string{
			leadingBackslashTraitAdaptationEditKey(t, t1Path, t1Src, t1DeclMarker, "foo", 1, "renamed"),
			leadingBackslashTraitAdaptationEditKey(t, callerPath, callerSrc, callerCallMarker, "foo", 1, "renamed"),
			leadingBackslashTraitAdaptationEditKey(t, cPath, cSrc, adaptationMarker, "foo", 1, "renamed"),
		}
		invocations := []struct {
			name   string
			path   string
			src    string
			marker string
			token  string
		}{
			{name: "T1 declaration", path: t1Path, src: t1Src, marker: t1DeclMarker, token: "foo"},
			{name: "$c->foo() call", path: callerPath, src: callerSrc, marker: callerCallMarker, token: "foo"},
		}
		for _, inv := range invocations {
			inv := inv
			t.Run(inv.name, func(t *testing.T) {
				edit := leadingBackslashTraitAdaptationHandleRename(
					t, ts, inv.path, inv.src, inv.marker, inv.token, 1, "renamed")
				leadingBackslashTraitAdaptationAssertEdits(t, inv.name, edit, wantEdits, known)

				// The clause's leading-backslash trait names must keep their
				// source spelling (never rewritten to normalized names).
				leadingBackslashTraitAdaptationAssertTokenUntouched(
					t, inv.name, edit, cPath, cSrc, adaptationMarker, `\Vendor\T1`, 1)
				leadingBackslashTraitAdaptationAssertTokenUntouched(
					t, inv.name, edit, cPath, cSrc, adaptationMarker, `\Vendor\T2`, 1)
			})
		}
	})
}

// TestLeadingBackslashTraitAdaptationResolutionAlias pins leading-backslash
// trait adaptation resolution for an `as` alias clause: `$c->bar()` resolves
// through the alias to `Vendor\T1::foo`, both call sites share the canonical
// declaration reference, and rename mirrors the unqualified alias baseline
// without touching the clause's leading-backslash trait name or alias target.
func TestLeadingBackslashTraitAdaptationResolutionAlias(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir
	t1Path := filepath.Join(root, "Vendor", "T1.php")
	cPath := filepath.Join(root, "App", "C.php")
	callerPath := filepath.Join(root, "App", "Caller.php")

	const t1Src = `<?php
namespace Vendor;
trait T1 {
    public function foo(): void {}
}
`
	const cSrc = `<?php
namespace App;
class C {
    use \Vendor\T1 {
        \Vendor\T1::foo as bar;
    }
}
`
	const callerSrc = `<?php
namespace App;
function callC(C $c): void {
    $c->foo();
    $c->bar();
}
`

	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t1Path, cPath, callerPath)

	const t1DeclMarker = "public function foo(): void {}"
	const adaptationMarker = `\Vendor\T1::foo as bar;`
	const callerFooMarker = "$c->foo();"
	const callerBarMarker = "$c->bar();"

	t.Run("FindMemberDefinition", func(t *testing.T) {
		for _, member := range []string{"foo", "bar"} {
			def, err := idx.FindMemberDefinition("App\\C", member)
			if err != nil {
				t.Fatalf("FindMemberDefinition(App\\C, %s) failed: %v", member, err)
			}
			if def == nil {
				t.Fatalf("FindMemberDefinition(App\\C, %s) = nil, want Vendor\\T1::foo", member)
			}
			if def.Name != "Vendor\\T1::foo" {
				t.Fatalf("FindMemberDefinition(App\\C, %s) = %s, want Vendor\\T1::foo", member, def.Name)
			}
		}
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		want := leadingBackslashTraitAdaptationLocation(
			t, t1Path, t1Src, t1DeclMarker, "foo", 1)
		for _, call := range []struct {
			marker string
			token  string
		}{
			{marker: callerFooMarker, token: "foo"},
			{marker: callerBarMarker, token: "bar"},
		} {
			got := leadingBackslashTraitAdaptationDefinitionAt(
				t, ts, callerPath, callerSrc, call.marker, call.token, 1)
			leadingBackslashTraitAdaptationAssertLocation(t, "HandleDefinition("+call.marker+")", got, want)
		}
	})

	t.Run("UsageSymbolsUseCanonicalName", func(t *testing.T) {
		usages, err := idx.FindUsagesByFile(callerPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(Caller.php) failed: %v", err)
		}
		for _, call := range []struct {
			marker string
			token  string
		}{
			{marker: callerFooMarker, token: "foo"},
			{marker: callerBarMarker, token: "bar"},
		} {
			got := leadingBackslashTraitAdaptationUsageSymbolAt(
				t, usages, callerSrc, call.marker, call.token, 1)
			if got != "Vendor\\T1::foo" {
				t.Errorf("usage at %s has symbol %q, want %q", call.marker, got, "Vendor\\T1::foo")
			}
		}
	})

	t.Run("References", func(t *testing.T) {
		fooCallLoc := leadingBackslashTraitAdaptationLocation(
			t, callerPath, callerSrc, callerFooMarker, "foo", 1)
		barCallLoc := leadingBackslashTraitAdaptationLocation(
			t, callerPath, callerSrc, callerBarMarker, "bar", 1)

		refs, err := idx.FindAllReferences("Vendor\\T1::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(Vendor\\T1::foo) failed: %v", err)
		}
		locs := leadingBackslashTraitAdaptationRefLocationSet(refs)
		if !locs[fooCallLoc] {
			t.Errorf("references from Vendor\\T1::foo must include $c->foo(), got %+v", refs)
		}
		if !locs[barCallLoc] {
			t.Errorf("references from Vendor\\T1::foo must include $c->bar(), got %+v", refs)
		}
	})

	t.Run("MemberFamily", func(t *testing.T) {
		family, err := idx.MemberFamily("App\\C", "bar")
		if err != nil {
			t.Fatalf("MemberFamily(App\\C, bar) failed: %v", err)
		}
		if len(family) != 0 {
			t.Fatalf("MemberFamily(App\\C, bar) = %+v, want empty (no declaration named bar)", family)
		}
	})

	t.Run("Rename", func(t *testing.T) {
		known := leadingBackslashTraitAdaptationKnownPaths(t1Path, cPath, callerPath)
		// Mirrors the unqualified alias baseline: the adapted original method
		// name in the clause (`foo`) is a reference and is renamed, while the
		// clause's leading-backslash trait name and `as bar` alias stay intact.
		wantEdits := []string{
			leadingBackslashTraitAdaptationEditKey(t, t1Path, t1Src, t1DeclMarker, "foo", 1, "renamed"),
			leadingBackslashTraitAdaptationEditKey(t, callerPath, callerSrc, callerFooMarker, "foo", 1, "renamed"),
			leadingBackslashTraitAdaptationEditKey(t, callerPath, callerSrc, callerBarMarker, "bar", 1, "renamed"),
			leadingBackslashTraitAdaptationEditKey(t, cPath, cSrc, adaptationMarker, "foo", 1, "renamed"),
		}
		invocations := []struct {
			name   string
			path   string
			src    string
			marker string
			token  string
		}{
			{name: "T1 declaration", path: t1Path, src: t1Src, marker: t1DeclMarker, token: "foo"},
			{name: "$c->bar() call", path: callerPath, src: callerSrc, marker: callerBarMarker, token: "bar"},
		}
		for _, inv := range invocations {
			inv := inv
			t.Run(inv.name, func(t *testing.T) {
				edit := leadingBackslashTraitAdaptationHandleRename(
					t, ts, inv.path, inv.src, inv.marker, inv.token, 1, "renamed")
				leadingBackslashTraitAdaptationAssertEdits(t, inv.name, edit, wantEdits, known)

				// The clause and use declaration must keep the
				// leading-backslash trait name spelling, and the alias target
				// declaration is not rewritten.
				leadingBackslashTraitAdaptationAssertTokenUntouched(
					t, inv.name, edit, cPath, cSrc, adaptationMarker, `\Vendor\T1`, 1)
				leadingBackslashTraitAdaptationAssertTokenUntouched(
					t, inv.name, edit, cPath, cSrc, adaptationMarker, "bar", 1)
				leadingBackslashTraitAdaptationAssertTokenUntouched(
					t, inv.name, edit, cPath, cSrc, `use \Vendor\T1 {`, `\Vendor\T1`, 1)
			})
		}
	})
}
