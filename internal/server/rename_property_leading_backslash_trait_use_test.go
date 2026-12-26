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

// leadingBackslashTraitUsePropertyValuePosition locates marker occurrence nth
// in src and moves the cursor onto the trailing standalone `value` identifier,
// never onto `$` or `->`.
func leadingBackslashTraitUsePropertyValuePosition(t *testing.T, src, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, marker, nth)
	off := strings.LastIndex(marker, "value")
	if off < 0 {
		t.Fatalf("marker %q does not contain target identifier value", marker)
	}
	pos.Character += uint32(off) //nolint:gosec // ASCII fixture positions

	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside source for marker %q", pos, marker)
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

// leadingBackslashTraitUsePropertyTokenRange returns the exact single-line
// range of token inside the first occurrence of marker in src, verifying the
// source text at that range.
func leadingBackslashTraitUsePropertyTokenRange(t *testing.T, src, marker, token string) protocol.Range {
	t.Helper()
	pos := positionOf(t, src, marker, 1)
	off := strings.Index(marker, token)
	if off < 0 {
		t.Fatalf("marker %q does not contain token %q", marker, token)
	}
	start := pos
	start.Character += uint32(off) //nolint:gosec // ASCII fixture positions

	lines := strings.Split(src, "\n")
	if int(start.Line) >= len(lines) {
		t.Fatalf("position %+v outside source for marker %q", start, marker)
	}
	line := lines[start.Line]
	col := int(start.Character)
	if col+len(token) > len(line) || line[col:col+len(token)] != token {
		t.Fatalf("marker %q at %d:%d does not point at token %q in line %q",
			marker, start.Line, start.Character, token, line)
	}
	return protocol.Range{
		Start: start,
		End: protocol.Position{
			Line:      start.Line,
			Character: start.Character + uint32(len(token)), //nolint:gosec // ASCII fixture token
		},
	}
}

func leadingBackslashTraitUsePropertyLocation(t *testing.T, path, src, marker, token string) protocol.Location {
	t.Helper()
	return protocol.Location{
		URI:   util.PathToURI(path),
		Range: leadingBackslashTraitUsePropertyTokenRange(t, src, marker, token),
	}
}

func leadingBackslashTraitUsePropertyEqualStrings(a, b []string) bool {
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

func leadingBackslashTraitUsePropertyMemberFamilyNames(
	t *testing.T,
	idx *indexer.Indexer,
	class, member string,
) []string {
	t.Helper()
	family, err := idx.MemberFamily(class, member)
	if err != nil {
		t.Fatalf("MemberFamily(%s, %s) failed: %v", class, member, err)
	}
	names := make([]string, 0, len(family))
	for _, info := range family {
		names = append(names, info.Name)
	}
	sort.Strings(names)
	return names
}

// leadingBackslashTraitUsePropertyUsageAt returns the canonical usage symbol
// stored at the `value` token of marker in src, if a usage row exists there.
func leadingBackslashTraitUsePropertyUsageAt(
	t *testing.T,
	idx *indexer.Indexer,
	path, src, marker string,
) (string, bool) {
	t.Helper()
	pos := leadingBackslashTraitUsePropertyValuePosition(t, src, marker, 1)
	usages, err := idx.FindUsagesByFile(path)
	if err != nil {
		t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(path), err)
	}
	wantLine := int(pos.Line) + 1
	wantCol := int(pos.Character)
	found := false
	symbol := ""
	for _, usage := range usages {
		if filepath.Clean(usage.FilePath) != filepath.Clean(path) {
			continue
		}
		if usage.Line != wantLine || usage.Col != wantCol {
			continue
		}
		if found {
			t.Fatalf("%s %s: multiple usages at %d:%d: %+v",
				filepath.Base(path), marker, wantLine, wantCol, usages)
		}
		if usage.EndLine != wantLine || usage.EndCol != wantCol+len("value") {
			t.Errorf("%s %s: usage range = %d:%d-%d:%d, want %d:%d-%d:%d",
				filepath.Base(path), marker,
				usage.Line, usage.Col, usage.EndLine, usage.EndCol,
				wantLine, wantCol, wantLine, wantCol+len("value"))
		}
		symbol = usage.SymbolName
		found = true
	}
	return symbol, found
}

func leadingBackslashTraitUsePropertyDefinitionAt(
	t *testing.T,
	ts *TestServer,
	path, src, marker string,
) any {
	t.Helper()
	pos := leadingBackslashTraitUsePropertyValuePosition(t, src, marker, 1)
	res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("HandleDefinition(%s %s) failed: %v", filepath.Base(path), marker, err)
	}
	return res
}

func leadingBackslashTraitUsePropertyReferencesFrom(
	t *testing.T,
	ts *TestServer,
	path, src, marker string,
	includeDeclaration bool,
) []protocol.Location {
	t.Helper()
	pos := leadingBackslashTraitUsePropertyValuePosition(t, src, marker, 1)
	locs, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: includeDeclaration},
	})
	if err != nil {
		t.Fatalf("HandleReferences(%s %s) failed: %v", filepath.Base(path), marker, err)
	}
	return locs
}

func leadingBackslashTraitUsePropertyRename(
	t *testing.T,
	ts *TestServer,
	path, src, marker string,
) (*protocol.WorkspaceEdit, int) {
	t.Helper()
	dialogCalls := 0
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		dialogCalls++
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
	pos := leadingBackslashTraitUsePropertyValuePosition(t, src, marker, 1)
	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename(%s %s) failed: %v", filepath.Base(path), marker, err)
	}
	return edit, dialogCalls
}

func leadingBackslashTraitUsePropertyNormalizeLocations(t *testing.T, locs []protocol.Location) []string {
	t.Helper()
	out := make([]string, 0, len(locs))
	for _, loc := range locs {
		path, err := util.URIToPath(loc.URI)
		if err != nil {
			t.Fatalf("URIToPath(%s) failed: %v", loc.URI, err)
		}
		out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d",
			filepath.Clean(path),
			loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character))
	}
	sort.Strings(out)
	return out
}

func leadingBackslashTraitUsePropertyNormalizeEdits(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
	knownPaths []string,
) []string {
	t.Helper()
	if edit == nil {
		return nil
	}
	known := make(map[string]bool, len(knownPaths))
	for _, path := range knownPaths {
		known[filepath.Clean(path)] = true
	}
	out := make([]string, 0)
	for path, edits := range collectRenameEdits(t, edit) {
		clean := filepath.Clean(path)
		if !known[clean] {
			t.Errorf("rename produced edits for unexpected file %s: %+v", clean, edits)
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

func leadingBackslashTraitUsePropertyEditKey(
	t *testing.T,
	path, src, marker, token, newText string,
) string {
	t.Helper()
	rng := leadingBackslashTraitUsePropertyTokenRange(t, src, marker, token)
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(path),
		rng.Start.Line, rng.Start.Character,
		rng.End.Line, rng.End.Character,
		newText)
}

func leadingBackslashTraitUsePropertyAssertTokenUnedited(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	path, src, marker string,
) {
	t.Helper()
	pos := leadingBackslashTraitUsePropertyValuePosition(t, src, marker, 1)
	for rawPath, edits := range collectRenameEdits(t, edit) {
		if filepath.Clean(rawPath) != filepath.Clean(path) {
			continue
		}
		for _, e := range edits {
			if e.Range.Start.Line == pos.Line &&
				e.Range.Start.Character <= pos.Character &&
				pos.Character < e.Range.End.Character {
				t.Errorf("%s: negative token %s must remain untouched, got edit %+v",
					label, marker, e)
			}
		}
	}
}

// TestLeadingBackslashTraitUsePropertyNormalizesFamilyNavigationAndRename pins
// the property-family contract when a class imports its trait through a
// leading-backslash name (`use \App\T;`). The leading backslash must be
// normalized in the store graph so the trait-declared property resolves
// identically from member-family, canonical usages, definition, references, and
// rename at every level, while an unrelated class/property and untyped
// receivers stay isolated.
func TestLeadingBackslashTraitUsePropertyNormalizesFamilyNavigationAndRename(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	tPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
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
	cSrc := `<?php
namespace App;
class C {
    use \App\T;
    public function readC(): int {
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
function touch(C $c, Other $o, $u): void {
    echo $c->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, tPath, cPath, otherPath, callerPath)

	fixturePaths := []string{tPath, cPath, otherPath, callerPath}

	t.Run("member family", func(t *testing.T) {
		wantTFamily := []string{"App\\T::$value"}
		for _, owner := range []string{"App\\C", "App\\T"} {
			got := leadingBackslashTraitUsePropertyMemberFamilyNames(t, idx, owner, "$value")
			if !leadingBackslashTraitUsePropertyEqualStrings(got, wantTFamily) {
				t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", owner, got, wantTFamily)
			}
		}
		wantOtherFamily := []string{"App\\Other::$value"}
		if got := leadingBackslashTraitUsePropertyMemberFamilyNames(t, idx, "App\\Other", "$value"); !leadingBackslashTraitUsePropertyEqualStrings(got, wantOtherFamily) {
			t.Errorf("MemberFamily(App\\Other, $value) = %v, want exactly %v", got, wantOtherFamily)
		}
	})

	t.Run("canonical usage symbols", func(t *testing.T) {
		cases := []struct {
			name   string
			path   string
			src    string
			marker string
			want   string
		}{
			{name: "T readT $this->value", path: tPath, src: tSrc, marker: "$this->value", want: "App\\T::$value"},
			{name: "C readC $this->value", path: cPath, src: cSrc, marker: "$this->value", want: "App\\T::$value"},
			{name: "Caller $c->value", path: callerPath, src: callerSrc, marker: "$c->value", want: "App\\T::$value"},
			{name: "Other readOther $this->value", path: otherPath, src: otherSrc, marker: "$this->value", want: "App\\Other::$value"},
			{name: "Caller $o->value", path: callerPath, src: callerSrc, marker: "$o->value", want: "App\\Other::$value"},
		}
		for _, tc := range cases {
			symbol, found := leadingBackslashTraitUsePropertyUsageAt(t, idx, tc.path, tc.src, tc.marker)
			if !found {
				t.Errorf("%s: no usage row at %s %s, want canonical %q",
					tc.name, filepath.Base(tc.path), tc.marker, tc.want)
				continue
			}
			if symbol != tc.want {
				t.Errorf("%s: canonical usage symbol = %q, want %q", tc.name, symbol, tc.want)
			}
		}
		uSymbol, uFound := leadingBackslashTraitUsePropertyUsageAt(t, idx, callerPath, callerSrc, "$u->value")
		if uFound && (uSymbol == "App\\T::$value" || uSymbol == "App\\Other::$value") {
			t.Errorf("Caller $u->value usage symbol = %q, untyped access must stay isolated from typed property families", uSymbol)
		}
	})

	t.Run("definition", func(t *testing.T) {
		wantTDecl := leadingBackslashTraitUsePropertyLocation(t, tPath, tSrc, "public int $value", "$value")
		for _, tc := range []struct {
			name   string
			path   string
			src    string
			marker string
		}{
			{name: "T readT $this->value", path: tPath, src: tSrc, marker: "$this->value"},
			{name: "C readC $this->value", path: cPath, src: cSrc, marker: "$this->value"},
			{name: "Caller $c->value", path: callerPath, src: callerSrc, marker: "$c->value"},
		} {
			got := leadingBackslashTraitUsePropertyDefinitionAt(t, ts, tc.path, tc.src, tc.marker)
			loc, ok := got.(protocol.Location)
			if !ok {
				t.Errorf("%s: HandleDefinition = %#v, want protocol.Location %+v", tc.name, got, wantTDecl)
				continue
			}
			if loc != wantTDecl {
				t.Errorf("%s: HandleDefinition = %+v, want %+v", tc.name, loc, wantTDecl)
			}
		}

		wantOtherDecl := leadingBackslashTraitUsePropertyLocation(t, otherPath, otherSrc, "public int $value", "$value")
		for _, tc := range []struct {
			name   string
			path   string
			src    string
			marker string
		}{
			{name: "Other readOther $this->value", path: otherPath, src: otherSrc, marker: "$this->value"},
			{name: "Caller $o->value", path: callerPath, src: callerSrc, marker: "$o->value"},
		} {
			got := leadingBackslashTraitUsePropertyDefinitionAt(t, ts, tc.path, tc.src, tc.marker)
			loc, ok := got.(protocol.Location)
			if !ok {
				t.Errorf("%s: HandleDefinition = %#v, want protocol.Location %+v", tc.name, got, wantOtherDecl)
				continue
			}
			if loc != wantOtherDecl {
				t.Errorf("%s: HandleDefinition = %+v, want %+v", tc.name, loc, wantOtherDecl)
			}
		}

		if got := leadingBackslashTraitUsePropertyDefinitionAt(t, ts, callerPath, callerSrc, "$u->value"); got != nil {
			t.Errorf("Caller $u->value: HandleDefinition = %#v, want nil", got)
		}
	})

	t.Run("references from T declaration", func(t *testing.T) {
		got := leadingBackslashTraitUsePropertyReferencesFrom(t, ts, tPath, tSrc, "public int $value", false)
		want := []protocol.Location{
			leadingBackslashTraitUsePropertyLocation(t, tPath, tSrc, "$this->value", "value"),
			leadingBackslashTraitUsePropertyLocation(t, cPath, cSrc, "$this->value", "value"),
			leadingBackslashTraitUsePropertyLocation(t, callerPath, callerSrc, "$c->value", "value"),
		}
		gotNorm := leadingBackslashTraitUsePropertyNormalizeLocations(t, got)
		wantNorm := leadingBackslashTraitUsePropertyNormalizeLocations(t, want)
		if len(got) != len(want) {
			t.Errorf("references count = %d, want %d; got %v, want %v",
				len(got), len(want), gotNorm, wantNorm)
		}
		if !leadingBackslashTraitUsePropertyEqualStrings(gotNorm, wantNorm) {
			t.Errorf("references = %v, want exactly %v", gotNorm, wantNorm)
		}
	})

	t.Run("rename from every level", func(t *testing.T) {
		wantEdits := []string{
			leadingBackslashTraitUsePropertyEditKey(t, tPath, tSrc, "public int $value", "$value", "$renamed"),
			leadingBackslashTraitUsePropertyEditKey(t, tPath, tSrc, "$this->value", "value", "renamed"),
			leadingBackslashTraitUsePropertyEditKey(t, cPath, cSrc, "$this->value", "value", "renamed"),
			leadingBackslashTraitUsePropertyEditKey(t, callerPath, callerSrc, "$c->value", "value", "renamed"),
		}
		sort.Strings(wantEdits)

		invocations := []struct {
			name   string
			path   string
			src    string
			marker string
		}{
			{name: "T declaration", path: tPath, src: tSrc, marker: "public int $value"},
			{name: "T usage", path: tPath, src: tSrc, marker: "$this->value"},
			{name: "C usage", path: cPath, src: cSrc, marker: "$this->value"},
			{name: "Caller $c->value", path: callerPath, src: callerSrc, marker: "$c->value"},
		}

		negativeTokens := []struct {
			name   string
			path   string
			src    string
			marker string
		}{
			{name: "Other declaration", path: otherPath, src: otherSrc, marker: "$value"},
			{name: "Other read", path: otherPath, src: otherSrc, marker: "$this->value"},
			{name: "Caller $o->value", path: callerPath, src: callerSrc, marker: "$o->value"},
			{name: "Caller $u->value", path: callerPath, src: callerSrc, marker: "$u->value"},
		}

		var storedEdit *protocol.WorkspaceEdit
		for _, inv := range invocations {
			inv := inv
			t.Run(inv.name, func(t *testing.T) {
				edit, dialogCalls := leadingBackslashTraitUsePropertyRename(t, ts, inv.path, inv.src, inv.marker)
				if dialogCalls != 0 {
					t.Errorf("%s: dialog invoked %d time(s), want 0 for a single-declaration property family",
						inv.name, dialogCalls)
				}
				if edit == nil {
					t.Errorf("%s: HandleRename returned nil edit, want exact edits %v", inv.name, wantEdits)
					return
				}
				gotNormalized := leadingBackslashTraitUsePropertyNormalizeEdits(t, edit, fixturePaths)
				if !leadingBackslashTraitUsePropertyEqualStrings(gotNormalized, wantEdits) {
					t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v",
						inv.name, wantEdits, gotNormalized)
				}
				for _, neg := range negativeTokens {
					leadingBackslashTraitUsePropertyAssertTokenUnedited(
						t, inv.name, edit, neg.path, neg.src, neg.marker,
					)
				}
				if storedEdit == nil {
					storedEdit = edit
				}
			})
		}

		if storedEdit == nil {
			t.Fatal("no positive rename invocation returned a workspace edit")
		}

		// Nothing may change on disk before the explicit apply.
		for _, tc := range []struct {
			name string
			path string
			src  string
		}{
			{"T.php", tPath, tSrc},
			{"C.php", cPath, cSrc},
			{"Other.php", otherPath, otherSrc},
			{"Caller.php", callerPath, callerSrc},
		} {
			if got := readTestFile(t, tc.path); got != tc.src {
				t.Errorf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
					tc.name, tc.src, got)
			}
		}

		applyWorkspaceEditOnDisk(t, storedEdit)

		wantT := `<?php
namespace App;
trait T {
    public int $renamed = 0;
    public function readT(): int {
        return $this->renamed;
    }
}
`
		wantC := `<?php
namespace App;
class C {
    use \App\T;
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
			{"T.php", tPath, wantT},
			{"C.php", cPath, wantC},
			{"Caller.php", callerPath, wantCaller},
		} {
			if got := readTestFile(t, tc.path); got != tc.want {
				t.Errorf("unexpected %s after leading-backslash trait-use property rename.\nwant:\n%s\ngot:\n%s",
					tc.name, tc.want, got)
			}
		}
		if got := readTestFile(t, otherPath); got != otherSrc {
			t.Errorf("unrelated Other.php must remain byte-identical after rename.\nwant:\n%s\ngot:\n%s",
				otherSrc, got)
		}
	})
}
