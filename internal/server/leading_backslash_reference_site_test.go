package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

const leadingBackslashReferenceSiteFooSrc = `<?php
namespace App;
class Foo {
    public function run(): void {}
}
`

const leadingBackslashReferenceSiteCallerSrc = `<?php
namespace App;
function f(\App\Foo $a): \App\Foo {
    $b = new \App\Foo();
    \App\Foo::run();
    return $b;
}
`

type leadingBackslashReferenceSiteFixture struct {
	ts         *TestServer
	fooPath    string
	callerPath string
	fooSrc     string
	callerSrc  string
}

func leadingBackslashReferenceSiteSetup(t *testing.T) *leadingBackslashReferenceSiteFixture {
	t.Helper()

	ts := NewTestServer(t)
	fooPath := filepath.Join(ts.tmpDir, "Foo.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")
	writeFile(t, fooPath, leadingBackslashReferenceSiteFooSrc)
	writeFile(t, callerPath, leadingBackslashReferenceSiteCallerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, callerPath)

	return &leadingBackslashReferenceSiteFixture{
		ts:         ts,
		fooPath:    fooPath,
		callerPath: callerPath,
		fooSrc:     leadingBackslashReferenceSiteFooSrc,
		callerSrc:  leadingBackslashReferenceSiteCallerSrc,
	}
}

// leadingBackslashReferenceSiteTokenPosition locates the start of token
// inside the nth occurrence of marker in src and verifies the cursor is placed
// on that exact identifier token.
func leadingBackslashReferenceSiteTokenPosition(t *testing.T, src, marker, token string, nth int) protocol.Position {
	t.Helper()

	offset := strings.Index(marker, token)
	if offset < 0 {
		t.Fatalf("marker %q does not contain target token %q", marker, token)
	}
	pos := positionOf(t, src, marker, nth)
	pos.Character += uint32(offset) //nolint:gosec // ASCII fixture offsets

	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside source for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], token) {
		t.Fatalf("position %+v targets %q, want token %q (marker %q)", pos, line[start:], token, marker)
	}
	return pos
}

func leadingBackslashReferenceSiteLocation(t *testing.T, path, src, marker, token string, nth int) protocol.Location {
	t.Helper()

	pos := leadingBackslashReferenceSiteTokenPosition(t, src, marker, token, nth)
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

func leadingBackslashReferenceSiteRangeLocation(t *testing.T, path, src, needle string, nth int) protocol.Location {
	t.Helper()
	require.NotContains(t, needle, "\n", "range location helper expects a single-line needle")
	pos := positionOf(t, src, needle, nth)
	return protocol.Location{
		URI: util.PathToURI(path),
		Range: protocol.Range{
			Start: pos,
			End: protocol.Position{
				Line:      pos.Line,
				Character: pos.Character + uint32(len(needle)), //nolint:gosec // ASCII fixture needle
			},
		},
	}
}

func leadingBackslashReferenceSiteTextDocumentEdit(path string, edits ...protocol.TextEdit) protocol.TextDocumentEdit {
	anyEdits := make([]any, len(edits))
	for i := range edits {
		anyEdits[i] = edits[i]
	}
	return protocol.TextDocumentEdit{
		TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
		},
		Edits: anyEdits,
	}
}

func leadingBackslashReferenceSiteHandleDefinition(t *testing.T, ts *TestServer, path string, pos protocol.Position) any {
	t.Helper()

	res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
	require.NoError(t, err)
	return res
}

func leadingBackslashReferenceSiteHandleReferences(t *testing.T, ts *TestServer, path string, pos protocol.Position) []protocol.Location {
	t.Helper()

	locs, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: false},
	})
	require.NoError(t, err)
	return locs
}

func leadingBackslashReferenceSiteHandleRename(t *testing.T, ts *TestServer, path string, pos protocol.Position, newName string) *protocol.WorkspaceEdit {
	t.Helper()

	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: newName,
	})
	require.NoError(t, err)
	return edit
}

func leadingBackslashReferenceSiteNormalizeLocations(t *testing.T, locs []protocol.Location) []string {
	t.Helper()

	out := make([]string, 0, len(locs))
	for _, loc := range locs {
		path, err := util.URIToPath(loc.URI)
		require.NoError(t, err)
		out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d",
			filepath.Clean(path),
			loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character))
	}
	sort.Strings(out)
	return out
}

func leadingBackslashReferenceSiteAssertLocationsExact(t *testing.T, label string, got, want []protocol.Location) {
	t.Helper()

	assert.Equal(t, leadingBackslashReferenceSiteNormalizeLocations(t, want), leadingBackslashReferenceSiteNormalizeLocations(t, got), "%s: normalized exact location set", label)

	gotSorted := append([]protocol.Location(nil), got...)
	wantSorted := append([]protocol.Location(nil), want...)
	less := func(a, b protocol.Location) bool {
		if a.URI != b.URI {
			return a.URI < b.URI
		}
		if a.Range.Start.Line != b.Range.Start.Line {
			return a.Range.Start.Line < b.Range.Start.Line
		}
		if a.Range.Start.Character != b.Range.Start.Character {
			return a.Range.Start.Character < b.Range.Start.Character
		}
		if a.Range.End.Line != b.Range.End.Line {
			return a.Range.End.Line < b.Range.End.Line
		}
		return a.Range.End.Character < b.Range.End.Character
	}
	sort.Slice(gotSorted, func(i, j int) bool { return less(gotSorted[i], gotSorted[j]) })
	sort.Slice(wantSorted, func(i, j int) bool { return less(wantSorted[i], wantSorted[j]) })
	assert.Equal(t, wantSorted, gotSorted, "%s: exact protocol.Location set", label)
}

func leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t *testing.T, edit *protocol.WorkspaceEdit) []string {
	t.Helper()

	if edit == nil {
		return nil
	}
	out := make([]string, 0, len(edit.DocumentChanges))
	for _, change := range edit.DocumentChanges {
		switch v := change.(type) {
		case protocol.TextDocumentEdit:
			path, err := util.URIToPath(v.TextDocument.URI)
			require.NoError(t, err)
			edits := make([]string, 0, len(v.Edits))
			for _, raw := range v.Edits {
				te, ok := raw.(protocol.TextEdit)
				require.True(t, ok, "unexpected text edit type %T", raw)
				edits = append(edits, fmt.Sprintf("%d:%d-%d:%d=%s",
					te.Range.Start.Line, te.Range.Start.Character,
					te.Range.End.Line, te.Range.End.Character,
					te.NewText))
			}
			sort.Strings(edits)
			out = append(out, fmt.Sprintf("edit:%s:%s", filepath.Clean(path), strings.Join(edits, ",")))
		case protocol.RenameFile:
			oldPath, err := util.URIToPath(v.OldURI)
			require.NoError(t, err)
			newPath, err := util.URIToPath(v.NewURI)
			require.NoError(t, err)
			out = append(out, fmt.Sprintf("rename:%s->%s", filepath.Clean(oldPath), filepath.Clean(newPath)))
		default:
			out = append(out, fmt.Sprintf("other:%T:%+v", change, change))
		}
	}
	sort.Strings(out)
	return out
}

func TestLeadingBackslashReferenceSiteDefinition(t *testing.T) {
	fx := leadingBackslashReferenceSiteSetup(t)

	fooDecl := leadingBackslashReferenceSiteLocation(t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
	runDecl := leadingBackslashReferenceSiteLocation(t, fx.fooPath, fx.fooSrc, "public function run", "run", 1)

	cases := []struct {
		name       string
		marker     string
		token      string
		want       protocol.Location
		declMarker string
		declToken  string
	}{
		{name: "parameter type", marker: "f(\\App\\Foo $a)", token: "Foo", want: fooDecl, declMarker: "class Foo", declToken: "Foo"},
		{name: "return type", marker: "): \\App\\Foo", token: "Foo", want: fooDecl, declMarker: "class Foo", declToken: "Foo"},
		{name: "new expression", marker: "new \\App\\Foo", token: "Foo", want: fooDecl, declMarker: "class Foo", declToken: "Foo"},
		{name: "static call scope", marker: "\\App\\Foo::run", token: "Foo", want: fooDecl, declMarker: "class Foo", declToken: "Foo"},
		{name: "static call method", marker: "\\App\\Foo::run", token: "run", want: runDecl, declMarker: "public function run", declToken: "run"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			declPos := leadingBackslashReferenceSiteTokenPosition(t, fx.fooSrc, tc.declMarker, tc.declToken, 1)
			declGot := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.fooPath, declPos)
			declLoc, ok := declGot.(protocol.Location)
			require.True(t, ok, "HandleDefinition from declaration = %#v, want protocol.Location", declGot)
			assert.Equal(t, tc.want, declLoc, "declaration definition location")

			pos := leadingBackslashReferenceSiteTokenPosition(t, fx.callerSrc, tc.marker, tc.token, 1)
			got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.callerPath, pos)
			gotLoc, ok := got.(protocol.Location)
			require.True(t, ok, "HandleDefinition from leading-backslash reference = %#v, want protocol.Location", got)
			assert.Equal(t, tc.want, gotLoc, "leading-backslash reference definition location")
		})
	}
}

func TestLeadingBackslashReferenceSiteReferences(t *testing.T) {
	fx := leadingBackslashReferenceSiteSetup(t)

	classUsageSites := []struct {
		name   string
		marker string
		token  string
	}{
		{name: "parameter type", marker: "f(\\App\\Foo $a)", token: "Foo"},
		{name: "return type", marker: "): \\App\\Foo", token: "Foo"},
		{name: "new expression", marker: "new \\App\\Foo", token: "Foo"},
		{name: "static call scope", marker: "\\App\\Foo::run", token: "Foo"},
	}
	nameUsageSite := struct {
		marker string
		token  string
	}{marker: "\\App\\Foo::run", token: "run"}

	// Baseline declaration references must be non-empty and include the
	// leading-backslash usages with exact ranges.
	classDeclPos := leadingBackslashReferenceSiteTokenPosition(t, fx.fooSrc, "class Foo", "Foo", 1)
	classBaseline := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.fooPath, classDeclPos)
	classWant := []protocol.Location{
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 1),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 2),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 3),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 4),
	}
	require.NotEmpty(t, classBaseline, "class declaration references must include leading-backslash usages")
	leadingBackslashReferenceSiteAssertLocationsExact(t, "baseline class declaration references", classBaseline, classWant)

	runDeclPos := leadingBackslashReferenceSiteTokenPosition(t, fx.fooSrc, "public function run", "run", 1)
	runBaseline := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.fooPath, runDeclPos)
	runWant := []protocol.Location{
		leadingBackslashReferenceSiteLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo::run`, "run", 1),
	}
	require.NotEmpty(t, runBaseline, "method declaration references must include the leading-backslash call")
	leadingBackslashReferenceSiteAssertLocationsExact(t, "baseline method declaration references", runBaseline, runWant)

	for _, tc := range classUsageSites {
		t.Run("class "+tc.name, func(t *testing.T) {
			pos := leadingBackslashReferenceSiteTokenPosition(t, fx.callerSrc, tc.marker, tc.token, 1)
			got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.callerPath, pos)
			leadingBackslashReferenceSiteAssertLocationsExact(t, "HandleReferences leading-backslash class reference", got, classBaseline)
		})
	}

	t.Run("method static call", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(t, fx.callerSrc, nameUsageSite.marker, nameUsageSite.token, 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.callerPath, pos)
		leadingBackslashReferenceSiteAssertLocationsExact(t, "HandleReferences leading-backslash method call", got, runBaseline)
	})
}

func TestLeadingBackslashReferenceSiteRename(t *testing.T) {
	fx := leadingBackslashReferenceSiteSetup(t)

	classDeclPos := leadingBackslashReferenceSiteTokenPosition(t, fx.fooSrc, "class Foo", "Foo", 1)
	classDeclLoc := leadingBackslashReferenceSiteLocation(t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
	classRefLocs := []protocol.Location{
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 1),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 2),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 3),
		leadingBackslashReferenceSiteRangeLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo`, 4),
	}
	classExpected := &protocol.WorkspaceEdit{
		DocumentChanges: []any{
			leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
				protocol.TextEdit{Range: classDeclLoc.Range, NewText: "Bar"}),
			leadingBackslashReferenceSiteTextDocumentEdit(fx.callerPath,
				protocol.TextEdit{Range: classRefLocs[0].Range, NewText: `\App\Bar`},
				protocol.TextEdit{Range: classRefLocs[1].Range, NewText: `\App\Bar`},
				protocol.TextEdit{Range: classRefLocs[2].Range, NewText: `\App\Bar`},
				protocol.TextEdit{Range: classRefLocs[3].Range, NewText: `\App\Bar`}),
			protocol.RenameFile{
				Kind:   "rename",
				OldURI: util.PathToURI(fx.fooPath),
				NewURI: util.PathToURI(filepath.Join(filepath.Dir(fx.fooPath), "Bar.php")),
			},
		},
	}
	classWantNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, classExpected)
	classBaseline := leadingBackslashReferenceSiteHandleRename(t, fx.ts, fx.fooPath, classDeclPos, "Bar")
	require.NotNil(t, classBaseline, "class rename from declaration must produce workspace edit")
	classBaselineNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, classBaseline)
	assert.Equal(t, classWantNorm, classBaselineNorm, "baseline class declaration rename set")

	classSites := []struct {
		name   string
		marker string
		token  string
	}{
		{name: "parameter type", marker: "f(\\App\\Foo $a)", token: "Foo"},
		{name: "return type", marker: "): \\App\\Foo", token: "Foo"},
		{name: "new expression", marker: "new \\App\\Foo", token: "Foo"},
		{name: "static call scope", marker: "\\App\\Foo::run", token: "Foo"},
	}
	for _, tc := range classSites {
		t.Run("class "+tc.name, func(t *testing.T) {
			pos := leadingBackslashReferenceSiteTokenPosition(t, fx.callerSrc, tc.marker, tc.token, 1)
			got := leadingBackslashReferenceSiteHandleRename(t, fx.ts, fx.callerPath, pos, "Bar")
			require.NotNil(t, got, "leading-backslash class rename must produce workspace edit")
			assert.Equal(t, classBaselineNorm, leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, got), "leading-backslash class rename set")
		})
	}

	runDeclPos := leadingBackslashReferenceSiteTokenPosition(t, fx.fooSrc, "public function run", "run", 1)
	runDeclLoc := leadingBackslashReferenceSiteLocation(t, fx.fooPath, fx.fooSrc, "public function run", "run", 1)
	runUsageLoc := leadingBackslashReferenceSiteLocation(t, fx.callerPath, fx.callerSrc, `\App\Foo::run`, "run", 1)
	runExpected := &protocol.WorkspaceEdit{
		DocumentChanges: []any{
			leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
				protocol.TextEdit{Range: runDeclLoc.Range, NewText: "execute"}),
			leadingBackslashReferenceSiteTextDocumentEdit(fx.callerPath,
				protocol.TextEdit{Range: runUsageLoc.Range, NewText: "execute"}),
		},
	}
	runWantNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, runExpected)
	runBaseline := leadingBackslashReferenceSiteHandleRename(t, fx.ts, fx.fooPath, runDeclPos, "execute")
	require.NotNil(t, runBaseline, "method rename from declaration must produce workspace edit")
	runBaselineNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, runBaseline)
	assert.Equal(t, runWantNorm, runBaselineNorm, "baseline method declaration rename set")
	assert.Len(t, runBaselineNorm, 2, "method rename must touch only declaration and leading-backslash call")

	runSitePos := leadingBackslashReferenceSiteTokenPosition(t, fx.callerSrc, "\\App\\Foo::run", "run", 1)
	runGot := leadingBackslashReferenceSiteHandleRename(t, fx.ts, fx.callerPath, runSitePos, "execute")
	require.NotNil(t, runGot, "leading-backslash method rename must produce workspace edit")
	assert.Equal(t, runBaselineNorm, leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, runGot), "leading-backslash method rename set")
}
