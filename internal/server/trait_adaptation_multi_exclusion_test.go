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

func traitMultiExclusionTokenPosition(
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

func traitMultiExclusionLocation(
	t *testing.T,
	path, src, marker, token string,
	nth int,
) protocol.Location {
	t.Helper()
	pos := traitMultiExclusionTokenPosition(t, src, marker, token, nth)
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

func traitMultiExclusionEditKey(
	t *testing.T,
	path, src, marker, token string,
	nth int,
	newText string,
) string {
	t.Helper()
	pos := traitMultiExclusionTokenPosition(t, src, marker, token, nth)
	return fmt.Sprintf("%s:%d:%d-%d:%d=%s",
		filepath.Base(filepath.Clean(path)),
		pos.Line, pos.Character,
		pos.Line, pos.Character+uint32(len(token)), //nolint:gosec // ASCII test fixture token
		newText)
}

func traitMultiExclusionNormalizeEdits(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
	known map[string]bool,
) []string {
	t.Helper()
	out := make([]string, 0)
	for path, edits := range collectRenameEdits(t, edit) {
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

func traitMultiExclusionAssertEdits(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	want []string,
	known map[string]bool,
) {
	t.Helper()
	got := traitMultiExclusionNormalizeEdits(t, edit, known)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, "\n") != strings.Join(wantSorted, "\n") {
		t.Fatalf("%s: edits =\n%v\nwant:\n%v", label, got, wantSorted)
	}
}

func traitMultiExclusionAssertTokenUntouched(
	t *testing.T,
	label string,
	edit *protocol.WorkspaceEdit,
	path, src, marker, token string,
	nth int,
) {
	t.Helper()
	pos := traitMultiExclusionTokenPosition(t, src, marker, token, nth)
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

func traitMultiExclusionRefLocations(refs []store.UsageInfo) []protocol.Location {
	out := make([]protocol.Location, 0, len(refs))
	for _, ref := range refs {
		out = append(out, protocol.Location{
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
		})
	}
	return out
}

func traitMultiExclusionNormalizeLocations(
	t *testing.T,
	locs []protocol.Location,
) []string {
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

func traitMultiExclusionAssertLocationsExact(
	t *testing.T,
	label string,
	got, want []protocol.Location,
) {
	t.Helper()
	gotNormalized := traitMultiExclusionNormalizeLocations(t, got)
	wantNormalized := traitMultiExclusionNormalizeLocations(t, want)
	if strings.Join(gotNormalized, "\n") != strings.Join(wantNormalized, "\n") {
		t.Fatalf("%s: locations =\n%v\nwant:\n%v", label, gotNormalized, wantNormalized)
	}
}

func traitMultiExclusionLocationSet(locs []protocol.Location) map[protocol.Location]bool {
	out := make(map[protocol.Location]bool, len(locs))
	for _, loc := range locs {
		out[loc] = true
	}
	return out
}

func traitMultiExclusionHandleReferences(
	t *testing.T,
	ts *TestServer,
	path string,
	pos protocol.Position,
) []protocol.Location {
	t.Helper()
	locs, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: false},
	})
	if err != nil {
		t.Fatalf("HandleReferences(%s) failed: %v", filepath.Base(path), err)
	}
	return locs
}

func traitMultiExclusionHandleRename(
	t *testing.T,
	ts *TestServer,
	path, src, marker, token string,
	nth int,
	newName string,
) *protocol.WorkspaceEdit {
	t.Helper()
	pos := traitMultiExclusionTokenPosition(t, src, marker, token, nth)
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

func TestTraitAdaptationMultiExclusion(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	t1Path := filepath.Join(root, "T1.php")
	t2Path := filepath.Join(root, "T2.php")
	t3Path := filepath.Join(root, "T3.php")
	cPath := filepath.Join(root, "App", "C.php")
	callerPath := filepath.Join(root, "App", "Caller.php")

	const t1Src = `<?php
namespace App;
trait T1 {
    public function foo(): void {}
}
`
	const t2Src = `<?php
namespace App;
trait T2 {
    public function foo(): void {}
}
`
	const t3Src = `<?php
namespace App;
trait T3 {
    public function foo(): void {}
}
`
	const cSrc = `<?php
namespace App;
class C {
    use T1, T2, T3 {
        T1::foo insteadof T2, T3;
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
	writeFile(t, t3Path, t3Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t1Path, t2Path, t3Path, cPath, callerPath)

	const methodDeclMarker = "public function foo(): void {}"
	const clauseMarker = "T1::foo insteadof T2, T3;"
	const callerCallMarker = "$c->foo();"

	t1FooDeclLoc := traitMultiExclusionLocation(
		t, t1Path, t1Src, methodDeclMarker, "foo", 1)
	t2FooDeclLoc := traitMultiExclusionLocation(
		t, t2Path, t2Src, methodDeclMarker, "foo", 1)
	t3FooDeclLoc := traitMultiExclusionLocation(
		t, t3Path, t3Src, methodDeclMarker, "foo", 1)
	clauseFooLoc := traitMultiExclusionLocation(
		t, cPath, cSrc, clauseMarker, "foo", 1)
	callerFooLoc := traitMultiExclusionLocation(
		t, callerPath, callerSrc, callerCallMarker, "foo", 1)

	t.Run("HandleDefinitionResolvesConsumerToWinnerTrait", func(t *testing.T) {
		pos := traitMultiExclusionTokenPosition(
			t, callerSrc, callerCallMarker, "foo", 1)
		got, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(callerPath)},
				Position:     pos,
			},
		})
		if err != nil {
			t.Fatalf("HandleDefinition($c->foo()) failed: %v", err)
		}
		loc, ok := got.(protocol.Location)
		if !ok {
			t.Fatalf("HandleDefinition($c->foo()) = %#v, want protocol.Location %+v",
				got, t1FooDeclLoc)
		}
		if loc != t1FooDeclLoc {
			t.Fatalf("HandleDefinition($c->foo()) = %+v, want %+v (winner T1::foo declaration)",
				loc, t1FooDeclLoc)
		}
	})

	t.Run("References", func(t *testing.T) {
		t1Want := []protocol.Location{clauseFooLoc, callerFooLoc}

		t.Run("T1WinnerIncludesConsumer", func(t *testing.T) {
			refs, err := idx.FindAllReferences("App\\T1::foo")
			if err != nil {
				t.Fatalf("FindAllReferences(App\\T1::foo) failed: %v", err)
			}
			refLocs := traitMultiExclusionRefLocations(refs)
			traitMultiExclusionAssertLocationsExact(
				t, "FindAllReferences(App\\T1::foo)", refLocs, t1Want)

			declPos := traitMultiExclusionTokenPosition(
				t, t1Src, methodDeclMarker, "foo", 1)
			handleLocs := traitMultiExclusionHandleReferences(t, ts, t1Path, declPos)
			traitMultiExclusionAssertLocationsExact(
				t, "HandleReferences(T1::foo declaration)", handleLocs, t1Want)
		})

		excluded := []struct {
			name         string
			symbol       string
			path         string
			src          string
			declLocation protocol.Location
		}{
			{
				name:         "T2",
				symbol:       "App\\T2::foo",
				path:         t2Path,
				src:          t2Src,
				declLocation: t2FooDeclLoc,
			},
			{
				name:         "T3",
				symbol:       "App\\T3::foo",
				path:         t3Path,
				src:          t3Src,
				declLocation: t3FooDeclLoc,
			},
		}
		for _, excludedTrait := range excluded {
			excludedTrait := excludedTrait
			t.Run(excludedTrait.name+"ExcludesConsumerAndClauseTarget", func(t *testing.T) {
				refs, err := idx.FindAllReferences(excludedTrait.symbol)
				if err != nil {
					t.Fatalf("FindAllReferences(%s) failed: %v", excludedTrait.symbol, err)
				}
				refLocs := traitMultiExclusionRefLocations(refs)
				traitMultiExclusionAssertLocationsExact(
					t, "FindAllReferences("+excludedTrait.symbol+")", refLocs, nil)
				refSet := traitMultiExclusionLocationSet(refLocs)
				if refSet[callerFooLoc] {
					t.Errorf("FindAllReferences(%s) must exclude consumer $c->foo(), got %+v",
						excludedTrait.symbol, refLocs)
				}
				if refSet[clauseFooLoc] {
					t.Errorf("FindAllReferences(%s) must exclude clause target T1::foo, got %+v",
						excludedTrait.symbol, refLocs)
				}
				if refSet[t1FooDeclLoc] || refSet[excludedTrait.declLocation] {
					t.Errorf("FindAllReferences(%s) must not return declaration locations, got %+v",
						excludedTrait.symbol, refLocs)
				}

				declPos := traitMultiExclusionTokenPosition(
					t, excludedTrait.src, methodDeclMarker, "foo", 1)
				handleLocs := traitMultiExclusionHandleReferences(
					t, ts, excludedTrait.path, declPos)
				traitMultiExclusionAssertLocationsExact(
					t, "HandleReferences("+excludedTrait.name+"::foo declaration)", handleLocs, nil)
				handleSet := traitMultiExclusionLocationSet(handleLocs)
				if handleSet[callerFooLoc] {
					t.Errorf("HandleReferences(%s::foo declaration) must exclude consumer $c->foo(), got %+v",
						excludedTrait.name, handleLocs)
				}
				if handleSet[clauseFooLoc] {
					t.Errorf("HandleReferences(%s::foo declaration) must exclude clause target T1::foo, got %+v",
						excludedTrait.name, handleLocs)
				}
			})
		}
	})

	t.Run("RenameExcludedTraitDeclaration", func(t *testing.T) {
		known := make(map[string]bool, 5)
		for _, path := range []string{t1Path, t2Path, t3Path, cPath, callerPath} {
			known[filepath.Clean(path)] = true
		}

		invocations := []struct {
			name      string
			path      string
			src       string
			otherPath string
			otherSrc  string
		}{
			{name: "T2::foo declaration", path: t2Path, src: t2Src, otherPath: t3Path, otherSrc: t3Src},
			{name: "T3::foo declaration", path: t3Path, src: t3Src, otherPath: t2Path, otherSrc: t2Src},
		}
		for _, inv := range invocations {
			inv := inv
			t.Run(inv.name, func(t *testing.T) {
				wantEdits := []string{
					traitMultiExclusionEditKey(
						t, inv.path, inv.src, methodDeclMarker, "foo", 1, "renamed"),
				}
				edit := traitMultiExclusionHandleRename(
					t, ts, inv.path, inv.src, methodDeclMarker, "foo", 1, "renamed")
				traitMultiExclusionAssertEdits(t, inv.name, edit, wantEdits, known)

				// Excluded-trait declaration rename must not touch the consumer
				// call, the winner trait's declaration, or the sibling excluded
				// trait's declaration.
				traitMultiExclusionAssertTokenUntouched(
					t, inv.name, edit,
					callerPath, callerSrc, callerCallMarker, "foo", 1)
				traitMultiExclusionAssertTokenUntouched(
					t, inv.name, edit,
					t1Path, t1Src, methodDeclMarker, "foo", 1)
				traitMultiExclusionAssertTokenUntouched(
					t, inv.name, edit,
					inv.otherPath, inv.otherSrc, methodDeclMarker, "foo", 1)
			})
		}
	})
}
