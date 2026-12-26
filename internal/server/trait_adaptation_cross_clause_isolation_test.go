package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestTraitAdaptationCrossClauseIsolation(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	t1Path := filepath.Join(root, "T1.php")
	t2Path := filepath.Join(root, "T2.php")
	cPath := filepath.Join(root, "App", "C.php")
	callerPath := filepath.Join(root, "App", "Caller.php")

	const t1Src = `<?php
namespace App;
trait T1 {
    public function foo(): void {}
    public function bar(): void {}
}
`
	const t2Src = `<?php
namespace App;
trait T2 {
    public function foo(): void {}
    public function bar(): void {}
}
`
	const cSrc = `<?php
namespace App;
class C {
    use T1, T2 {
        T1::foo insteadof T2;
        T2::bar insteadof T1;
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
	writeFile(t, t2Path, t2Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, t1Path, t2Path, cPath, callerPath)

	const fooDeclMarker = "public function foo(): void {}"
	const barDeclMarker = "public function bar(): void {}"
	const fooClauseMarker = "T1::foo insteadof T2;"
	const barClauseMarker = "T2::bar insteadof T1;"
	const callerFooMarker = "$c->foo();"
	const callerBarMarker = "$c->bar();"

	t1FooDeclLoc := traitMultiExclusionLocation(
		t, t1Path, t1Src, fooDeclMarker, "foo", 1)
	t2BarDeclLoc := traitMultiExclusionLocation(
		t, t2Path, t2Src, barDeclMarker, "bar", 1)
	fooClauseLoc := traitMultiExclusionLocation(
		t, cPath, cSrc, fooClauseMarker, "foo", 1)
	barClauseLoc := traitMultiExclusionLocation(
		t, cPath, cSrc, barClauseMarker, "bar", 1)
	callerFooLoc := traitMultiExclusionLocation(
		t, callerPath, callerSrc, callerFooMarker, "foo", 1)
	callerBarLoc := traitMultiExclusionLocation(
		t, callerPath, callerSrc, callerBarMarker, "bar", 1)

	t.Run("HandleDefinitionResolvesEachClauseWinner", func(t *testing.T) {
		cases := []struct {
			name      string
			marker    string
			token     string
			declRange protocol.Location
		}{
			{name: "$c->foo()", marker: callerFooMarker, token: "foo", declRange: t1FooDeclLoc},
			{name: "$c->bar()", marker: callerBarMarker, token: "bar", declRange: t2BarDeclLoc},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				pos := traitMultiExclusionTokenPosition(
					t, callerSrc, tc.marker, tc.token, 1)
				got, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
					TextDocumentPositionParams: protocol.TextDocumentPositionParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(callerPath)},
						Position:     pos,
					},
				})
				if err != nil {
					t.Fatalf("HandleDefinition(%s) failed: %v", tc.name, err)
				}
				loc, ok := got.(protocol.Location)
				if !ok {
					t.Fatalf("HandleDefinition(%s) = %#v, want protocol.Location %+v",
						tc.name, got, tc.declRange)
				}
				if loc != tc.declRange {
					t.Fatalf("HandleDefinition(%s) = %+v, want %+v",
						tc.name, loc, tc.declRange)
				}
			})
		}
	})

	t.Run("References", func(t *testing.T) {
		cases := []struct {
			name       string
			symbol     string
			path       string
			src        string
			declMarker string
			declToken  string
			want       []protocol.Location
		}{
			{
				name:       "T1fooWinner",
				symbol:     "App\\T1::foo",
				path:       t1Path,
				src:        t1Src,
				declMarker: fooDeclMarker,
				declToken:  "foo",
				want:       []protocol.Location{fooClauseLoc, callerFooLoc},
			},
			{
				name:       "T2fooExcluded",
				symbol:     "App\\T2::foo",
				path:       t2Path,
				src:        t2Src,
				declMarker: fooDeclMarker,
				declToken:  "foo",
				want:       nil,
			},
			{
				name:       "T2barWinner",
				symbol:     "App\\T2::bar",
				path:       t2Path,
				src:        t2Src,
				declMarker: barDeclMarker,
				declToken:  "bar",
				want:       []protocol.Location{barClauseLoc, callerBarLoc},
			},
			{
				name:       "T1barExcluded",
				symbol:     "App\\T1::bar",
				path:       t1Path,
				src:        t1Src,
				declMarker: barDeclMarker,
				declToken:  "bar",
				want:       nil,
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				refs, err := idx.FindAllReferences(tc.symbol)
				if err != nil {
					t.Fatalf("FindAllReferences(%s) failed: %v", tc.symbol, err)
				}
				refLocs := traitMultiExclusionRefLocations(refs)
				traitMultiExclusionAssertLocationsExact(
					t, "FindAllReferences("+tc.symbol+")", refLocs, tc.want)

				declPos := traitMultiExclusionTokenPosition(
					t, tc.src, tc.declMarker, tc.declToken, 1)
				handleLocs := traitMultiExclusionHandleReferences(
					t, ts, tc.path, declPos)
				traitMultiExclusionAssertLocationsExact(
					t, "HandleReferences("+tc.symbol+" declaration)", handleLocs, tc.want)
			})
		}
	})

	t.Run("RenameWinnerClauseDeclaration", func(t *testing.T) {
		known := make(map[string]bool, 4)
		for _, path := range []string{t1Path, t2Path, cPath, callerPath} {
			known[filepath.Clean(path)] = true
		}

		wantEdits := []string{
			traitMultiExclusionEditKey(
				t, t1Path, t1Src, fooDeclMarker, "foo", 1, "renamed"),
			traitMultiExclusionEditKey(
				t, cPath, cSrc, fooClauseMarker, "foo", 1, "renamed"),
			traitMultiExclusionEditKey(
				t, callerPath, callerSrc, callerFooMarker, "foo", 1, "renamed"),
		}
		edit := traitMultiExclusionHandleRename(
			t, ts, t1Path, t1Src, fooDeclMarker, "foo", 1, "renamed")
		traitMultiExclusionAssertEdits(t, "Rename T1::foo declaration", edit, wantEdits, known)

		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			t2Path, t2Src, fooDeclMarker, "foo", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			t2Path, t2Src, barDeclMarker, "bar", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			cPath, cSrc, barClauseMarker, "bar", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			cPath, cSrc, fooClauseMarker, "T2", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			cPath, cSrc, barClauseMarker, "T1", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename T1::foo declaration", edit,
			callerPath, callerSrc, callerBarMarker, "bar", 1)
	})

	t.Run("RenameExcludedTraitDeclaration", func(t *testing.T) {
		known := make(map[string]bool, 4)
		for _, path := range []string{t1Path, t2Path, cPath, callerPath} {
			known[filepath.Clean(path)] = true
		}

		wantEdits := []string{
			traitMultiExclusionEditKey(
				t, t1Path, t1Src, barDeclMarker, "bar", 1, "renamed"),
		}
		edit := traitMultiExclusionHandleRename(
			t, ts, t1Path, t1Src, barDeclMarker, "bar", 1, "renamed")
		traitMultiExclusionAssertEdits(t, "Rename excluded T1::bar declaration", edit, wantEdits, known)

		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			t2Path, t2Src, barDeclMarker, "bar", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			cPath, cSrc, barClauseMarker, "bar", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			callerPath, callerSrc, callerBarMarker, "bar", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			t1Path, t1Src, fooDeclMarker, "foo", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			t2Path, t2Src, fooDeclMarker, "foo", 1)
		traitMultiExclusionAssertTokenUntouched(
			t, "Rename excluded T1::bar declaration", edit,
			callerPath, callerSrc, callerFooMarker, "foo", 1)
	})
}
