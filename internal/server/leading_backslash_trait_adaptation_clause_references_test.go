package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

type leadingBackslashTraitAdaptationClauseTrait struct {
	path         string
	src          string
	declMarker   string
	declToken    string
	useListToken string
}

type leadingBackslashTraitAdaptationClauseFixture struct {
	ts  *TestServer
	idx *indexer.Indexer

	t1Path string
	t1Src  string
	cPath  string
	cSrc   string

	callerPath string
	callerSrc  string

	otherTraits []leadingBackslashTraitAdaptationClauseTrait
	knownPaths  []string

	useListMarker            string
	clauseMarker             string
	targetTraitToken         string
	targetTraitSymbol        string
	targetMethodSymbol       string
	renamedTraitUseText      string
	renamedTraitClauseText   string
	renamedMethodDeclaration string
}

func leadingBackslashTraitAdaptationClauseAssertUsageAt(
	t *testing.T,
	label string,
	usages []store.UsageInfo,
	path, src, marker, token string,
	nth int,
	wantSymbol string,
) {
	t.Helper()

	pos := leadingBackslashTraitAdaptationTokenPosition(t, src, marker, token, nth)
	wantLine := int(pos.Line) + 1 // stored lines are 1-based
	wantCol := int(pos.Character)
	wantEndLine := wantLine
	wantEndCol := wantCol + len(token)

	var matches []store.UsageInfo
	for _, usage := range usages {
		if filepath.Clean(usage.FilePath) != filepath.Clean(path) {
			continue
		}
		if usage.Line == wantLine && usage.Col == wantCol {
			matches = append(matches, usage)
		}
	}
	if len(matches) != 1 {
		t.Errorf("%s: usages at %s:%d:%d = %d, want exactly 1 (all usages: %+v)",
			label, filepath.Base(path), wantLine, wantCol, len(matches), usages)
		return
	}
	usage := matches[0]
	if usage.SymbolName != wantSymbol {
		t.Errorf("%s: usage symbol at %s:%d:%d = %q, want %q",
			label, filepath.Base(path), wantLine, wantCol, usage.SymbolName, wantSymbol)
	}
	if usage.EndLine != wantEndLine || usage.EndCol != wantEndCol {
		t.Errorf("%s: usage range at %s:%d:%d = %d:%d-%d:%d, want %d:%d-%d:%d",
			label, filepath.Base(path), wantLine, wantCol,
			usage.Line, usage.Col, usage.EndLine, usage.EndCol,
			wantLine, wantCol, wantEndLine, wantEndCol)
	}
}

func leadingBackslashTraitAdaptationClauseReferencesAt(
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

func leadingBackslashTraitAdaptationClauseNormalizeLocations(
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

func leadingBackslashTraitAdaptationClauseAssertLocationsExact(
	t *testing.T,
	label string,
	got, want []protocol.Location,
) {
	t.Helper()

	gotNormalized := leadingBackslashTraitAdaptationClauseNormalizeLocations(t, got)
	wantNormalized := leadingBackslashTraitAdaptationClauseNormalizeLocations(t, want)
	if strings.Join(gotNormalized, "\n") != strings.Join(wantNormalized, "\n") {
		t.Fatalf("%s: locations =\n%v\nwant:\n%v", label, gotNormalized, wantNormalized)
	}
}

func leadingBackslashTraitAdaptationClauseAssertFixture(
	t *testing.T,
	fx *leadingBackslashTraitAdaptationClauseFixture,
) {
	t.Helper()

	usages, err := fx.idx.FindUsagesByFile(fx.cPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile(C.php) failed: %v", err)
	}

	t1DeclLoc := leadingBackslashTraitAdaptationLocation(
		t, fx.t1Path, fx.t1Src, "trait T1 {", "T1", 1)
	t1FooDeclLoc := leadingBackslashTraitAdaptationLocation(
		t, fx.t1Path, fx.t1Src, "public function foo(): void {}", "foo", 1)
	callerFooLoc := leadingBackslashTraitAdaptationLocation(
		t, fx.callerPath, fx.callerSrc, "$c->foo();", "foo", 1)

	t.Run("UsageRows", func(t *testing.T) {
		leadingBackslashTraitAdaptationClauseAssertUsageAt(
			t, "clause target trait", usages,
			fx.cPath, fx.cSrc, fx.clauseMarker, fx.targetTraitToken, 1,
			fx.targetTraitSymbol)
		leadingBackslashTraitAdaptationClauseAssertUsageAt(
			t, "clause method", usages,
			fx.cPath, fx.cSrc, fx.clauseMarker, "foo", 1,
			fx.targetMethodSymbol)
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		t.Run("ClauseTargetTrait", func(t *testing.T) {
			got := leadingBackslashTraitAdaptationDefinitionAt(
				t, fx.ts, fx.cPath, fx.cSrc, fx.clauseMarker, fx.targetTraitToken, 1)
			leadingBackslashTraitAdaptationAssertLocation(
				t, "HandleDefinition(clause target trait)", got, t1DeclLoc)
		})
		t.Run("ClauseMethod", func(t *testing.T) {
			got := leadingBackslashTraitAdaptationDefinitionAt(
				t, fx.ts, fx.cPath, fx.cSrc, fx.clauseMarker, "foo", 1)
			leadingBackslashTraitAdaptationAssertLocation(
				t, "HandleDefinition(clause method)", got, t1FooDeclLoc)
		})
	})

	t.Run("HandleReferences", func(t *testing.T) {
		t.Run("TraitDeclaration", func(t *testing.T) {
			pos := leadingBackslashTraitAdaptationTokenPosition(
				t, fx.t1Src, "trait T1 {", "T1", 1)
			got := leadingBackslashTraitAdaptationClauseReferencesAt(
				t, fx.ts, fx.t1Path, pos)
			want := []protocol.Location{
				leadingBackslashTraitAdaptationLocation(
					t, fx.cPath, fx.cSrc, fx.useListMarker, fx.targetTraitToken, 1),
				leadingBackslashTraitAdaptationLocation(
					t, fx.cPath, fx.cSrc, fx.clauseMarker, fx.targetTraitToken, 1),
			}
			leadingBackslashTraitAdaptationClauseAssertLocationsExact(
				t, "T1 declaration references", got, want)
		})
		t.Run("MethodDeclaration", func(t *testing.T) {
			pos := leadingBackslashTraitAdaptationTokenPosition(
				t, fx.t1Src, "public function foo(): void {}", "foo", 1)
			got := leadingBackslashTraitAdaptationClauseReferencesAt(
				t, fx.ts, fx.t1Path, pos)
			want := []protocol.Location{
				leadingBackslashTraitAdaptationLocation(
					t, fx.cPath, fx.cSrc, fx.clauseMarker, "foo", 1),
				callerFooLoc,
			}
			leadingBackslashTraitAdaptationClauseAssertLocationsExact(
				t, "T1::foo declaration references", got, want)
		})
	})

	t.Run("HandleRenameTraitDeclaration", func(t *testing.T) {
		known := leadingBackslashTraitAdaptationKnownPaths(fx.knownPaths...)
		wantEdits := []string{
			leadingBackslashTraitAdaptationEditKey(
				t, fx.t1Path, fx.t1Src, "trait T1 {", "T1", 1, "T1Renamed"),
			leadingBackslashTraitAdaptationEditKey(
				t, fx.cPath, fx.cSrc, fx.useListMarker, fx.targetTraitToken, 1,
				fx.renamedTraitUseText),
			leadingBackslashTraitAdaptationEditKey(
				t, fx.cPath, fx.cSrc, fx.clauseMarker, fx.targetTraitToken, 1,
				fx.renamedTraitClauseText),
		}
		edit := leadingBackslashTraitAdaptationHandleRename(
			t, fx.ts, fx.t1Path, fx.t1Src, "trait T1 {", "T1", 1, "T1Renamed")
		leadingBackslashTraitAdaptationAssertEdits(
			t, "trait T1 declaration rename", edit, wantEdits, known)

		for _, other := range fx.otherTraits {
			leadingBackslashTraitAdaptationAssertTokenUntouched(
				t, "trait T1 declaration rename", edit,
				other.path, other.src, other.declMarker, other.declToken, 1)
			leadingBackslashTraitAdaptationAssertTokenUntouched(
				t, "trait T1 declaration rename", edit,
				fx.cPath, fx.cSrc, fx.useListMarker, other.useListToken, 1)
		}
		leadingBackslashTraitAdaptationAssertTokenUntouched(
			t, "trait T1 declaration rename", edit,
			fx.cPath, fx.cSrc, fx.clauseMarker, "foo", 1)
	})

	t.Run("HandleRenameMethodDeclaration", func(t *testing.T) {
		known := leadingBackslashTraitAdaptationKnownPaths(fx.knownPaths...)
		wantEdits := []string{
			leadingBackslashTraitAdaptationEditKey(
				t, fx.t1Path, fx.t1Src, "public function foo(): void {}", "foo", 1,
				fx.renamedMethodDeclaration),
			leadingBackslashTraitAdaptationEditKey(
				t, fx.cPath, fx.cSrc, fx.clauseMarker, "foo", 1,
				fx.renamedMethodDeclaration),
			leadingBackslashTraitAdaptationEditKey(
				t, fx.callerPath, fx.callerSrc, "$c->foo();", "foo", 1,
				fx.renamedMethodDeclaration),
		}
		edit := leadingBackslashTraitAdaptationHandleRename(
			t, fx.ts, fx.t1Path, fx.t1Src, "public function foo(): void {}", "foo", 1,
			fx.renamedMethodDeclaration)
		leadingBackslashTraitAdaptationAssertEdits(
			t, "method foo declaration rename", edit, wantEdits, known)

		// A method rename must not rewrite the clause's trait qualifier.
		leadingBackslashTraitAdaptationAssertTokenUntouched(
			t, "method foo declaration rename", edit,
			fx.cPath, fx.cSrc, fx.clauseMarker, fx.targetTraitToken, 1)
	})
}

// TestLeadingBackslashTraitAdaptationClauseReferencesInsteadofLeadingBackslash
// pins NEW-1: a recovered `insteadof` clause whose target trait uses a leading
// backslash must keep exact usage rows for the clause target trait and method,
// resolve definitions/references from those clause tokens, and include both
// the use-list token and the clause target token in trait/method renames.
func TestLeadingBackslashTraitAdaptationClauseReferencesInsteadofLeadingBackslash(t *testing.T) {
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

	leadingBackslashTraitAdaptationClauseAssertFixture(t, &leadingBackslashTraitAdaptationClauseFixture{
		ts:  ts,
		idx: idx,

		t1Path:     t1Path,
		t1Src:      t1Src,
		cPath:      cPath,
		cSrc:       cSrc,
		callerPath: callerPath,
		callerSrc:  callerSrc,

		otherTraits: []leadingBackslashTraitAdaptationClauseTrait{
			{
				path:         t2Path,
				src:          t2Src,
				declMarker:   "trait T2 {",
				declToken:    "T2",
				useListToken: `\Vendor\T2`,
			},
		},
		knownPaths: []string{t1Path, t2Path, cPath, callerPath},

		useListMarker:            `use \Vendor\T1, \Vendor\T2 {`,
		clauseMarker:             `\Vendor\T1::foo insteadof \Vendor\T2;`,
		targetTraitToken:         `\Vendor\T1`,
		targetTraitSymbol:        `\Vendor\T1`,
		targetMethodSymbol:       `\Vendor\T1::foo`,
		renamedTraitUseText:      `\Vendor\T1Renamed`,
		renamedTraitClauseText:   `\Vendor\T1Renamed`,
		renamedMethodDeclaration: "renamed",
	})
}

// TestLeadingBackslashTraitAdaptationClauseReferencesInsteadofMultiTarget
// pins NEW-2: a recovered unqualified multi-target `insteadof` clause must
// keep exact usage rows for the clause target trait and method, resolve
// definitions/references from those clause tokens, and include both the
// use-list token and the clause target token in trait/method renames.
func TestLeadingBackslashTraitAdaptationClauseReferencesInsteadofMultiTarget(t *testing.T) {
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

	leadingBackslashTraitAdaptationClauseAssertFixture(t, &leadingBackslashTraitAdaptationClauseFixture{
		ts:  ts,
		idx: idx,

		t1Path:     t1Path,
		t1Src:      t1Src,
		cPath:      cPath,
		cSrc:       cSrc,
		callerPath: callerPath,
		callerSrc:  callerSrc,

		otherTraits: []leadingBackslashTraitAdaptationClauseTrait{
			{
				path:         t2Path,
				src:          t2Src,
				declMarker:   "trait T2 {",
				declToken:    "T2",
				useListToken: "T2",
			},
			{
				path:         t3Path,
				src:          t3Src,
				declMarker:   "trait T3 {",
				declToken:    "T3",
				useListToken: "T3",
			},
		},
		knownPaths: []string{t1Path, t2Path, t3Path, cPath, callerPath},

		useListMarker:            `use T1, T2, T3 {`,
		clauseMarker:             `T1::foo insteadof T2, T3;`,
		targetTraitToken:         "T1",
		targetTraitSymbol:        `App\T1`,
		targetMethodSymbol:       `App\T1::foo`,
		renamedTraitUseText:      "T1Renamed",
		renamedTraitClauseText:   "T1Renamed",
		renamedMethodDeclaration: "renamed",
	})
}
