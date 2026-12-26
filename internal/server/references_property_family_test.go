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

// referencesPropertyFamilyFixture holds one combined workspace fixture for
// property-family HandleReferences coverage.
type referencesPropertyFamilyFixture struct {
	ts      *TestServer
	paths   map[string]string
	sources map[string]string
}

// referencesPropertyFamilyValuePosition locates marker occurrence nth in src
// and moves the cursor onto the trailing `value` identifier token inside that
// marker, never onto `$` or `->`.
func referencesPropertyFamilyValuePosition(t *testing.T, src, marker string, nth int) protocol.Position {
	t.Helper()

	pos := positionOf(t, src, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain the target value identifier", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions

	lines := strings.Split(src, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside source for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], "value") {
		t.Fatalf("position %+v targets %q, want the value identifier in line %q (marker %q)",
			pos, line[start:], line, marker)
	}
	end := start + len("value")
	if end < len(line) {
		next := line[end]
		if next == '_' ||
			(next >= 'a' && next <= 'z') ||
			(next >= 'A' && next <= 'Z') ||
			(next >= '0' && next <= '9') {
			t.Fatalf("position %+v targets inside a longer identifier in line %q (marker %q)",
				pos, line, marker)
		}
	}
	return pos
}

// referencesPropertyFamilyValueLocation builds the exact usage-only LSP
// location for the `value` identifier at marker occurrence nth in src.
func referencesPropertyFamilyValueLocation(t *testing.T, path, src, marker string, nth int) protocol.Location {
	t.Helper()

	pos := referencesPropertyFamilyValuePosition(t, src, marker, nth)
	return protocol.Location{
		URI: util.PathToURI(path),
		Range: protocol.Range{
			Start: pos,
			End: protocol.Position{
				Line:      pos.Line,
				Character: pos.Character + uint32(len("value")), //nolint:gosec // ASCII fixture token
			},
		},
	}
}

// referencesPropertyFamilySetup writes the combined fixture, starts a
// synchronous indexer, and indexes declarations before the call site.
func referencesPropertyFamilySetup(t *testing.T) *referencesPropertyFamilyFixture {
	t.Helper()

	ts := NewTestServer(t)
	root := ts.tmpDir

	sources := map[string]string{
		"I": `<?php
namespace App;
interface I {}
`,
		"D": `<?php
namespace App;
class D implements I {
    public int $value = 0;
    public function readD(): int {
        return $this->value;
    }
}
`,
		"P": `<?php
namespace App;
class P {
    public int $value = 0;
    public function value(): void {}
    public function readP(): int {
        return $this->value;
    }
}
`,
		"T": `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`,
		"C": `<?php
namespace App;
class C extends P {
    use T;
    public function readC(): int {
        return $this->value;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function readG(): int {
        return $this->value;
    }
}
`,
		"Other": `<?php
namespace App;
class Other {
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(P $p, C $c, G $g, Other $o, $u): void {
    echo $p->value;
    echo $c->value;
    echo $g->value;
    $p->value();
    echo $u->value;
}
`,
	}

	paths := make(map[string]string, len(sources))
	order := []string{"I", "D", "P", "T", "C", "G", "Other", "Caller"}
	indexPaths := make([]string, 0, len(order))
	for _, name := range order {
		path := filepath.Join(root, name+".php")
		paths[name] = path
		writeFile(t, path, sources[name])
		indexPaths = append(indexPaths, path)
	}

	idx := startServerIndexer(t, ts)
	// Declarations (including interfaces and traits) index before call sites.
	indexFiles(t, idx, indexPaths...)

	return &referencesPropertyFamilyFixture{
		ts:      ts,
		paths:   paths,
		sources: sources,
	}
}

// referencesPropertyFamilyHandle invokes HandleReferences with
// IncludeDeclaration false, matching the usage-only contract under test.
func referencesPropertyFamilyHandle(t *testing.T, ts *TestServer, path string, pos protocol.Position) []protocol.Location {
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

// referencesPropertyFamilyNormalize flattens exact locations into sorted,
// path-independent entries while validating every URI decodes to a path.
func referencesPropertyFamilyNormalize(t *testing.T, locs []protocol.Location) []string {
	t.Helper()

	out := make([]string, 0, len(locs))
	for _, loc := range locs {
		path, err := util.URIToPath(loc.URI)
		require.NoError(t, err, "location URI must decode to a path: %+v", loc)
		out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d",
			filepath.Base(path),
			loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character))
	}
	sort.Strings(out)
	return out
}

// referencesPropertyFamilyAssertExact asserts the complete sorted normalized
// location set and the exact full location set.
func referencesPropertyFamilyAssertExact(t *testing.T, label string, got, want []protocol.Location) {
	t.Helper()

	gotNorm := referencesPropertyFamilyNormalize(t, got)
	wantNorm := referencesPropertyFamilyNormalize(t, want)
	assert.Equal(t, wantNorm, gotNorm, "%s: normalized usage location set", label)

	gotSorted := append([]protocol.Location(nil), got...)
	wantSorted := append([]protocol.Location(nil), want...)
	sort.Slice(gotSorted, func(i, j int) bool {
		return referencesPropertyFamilyLocationLess(gotSorted[i], gotSorted[j])
	})
	sort.Slice(wantSorted, func(i, j int) bool {
		return referencesPropertyFamilyLocationLess(wantSorted[i], wantSorted[j])
	})
	assert.Equal(t, wantSorted, gotSorted, "%s: exact URI and range location set", label)
}

// referencesPropertyFamilyLocationLess orders locations by URI then range.
func referencesPropertyFamilyLocationLess(a, b protocol.Location) bool {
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

// referencesPropertyFamilyAssertExcludes asserts none of the forbidden
// locations appear in got.
func referencesPropertyFamilyAssertExcludes(t *testing.T, label string, got, forbidden []protocol.Location) {
	t.Helper()

	gotNorm := referencesPropertyFamilyNormalize(t, got)
	forbiddenNorm := referencesPropertyFamilyNormalize(t, forbidden)
	gotSet := make(map[string]bool, len(gotNorm))
	for _, key := range gotNorm {
		gotSet[key] = true
	}
	for _, key := range forbiddenNorm {
		assert.False(t, gotSet[key], "%s: forbidden location %s leaked into got %v", label, key, gotNorm)
	}
}

// TestHandleReferencesPropertyFamilyUsageOnlyFromEveryLevel pins the
// usage-only property-family reference contract from every callable level:
// P/C/G declarations and `$this->value` reads, both reader-only trait T and
// consumer C, and typed call sites. The exact family is the seven usages in
// P, T, C, G, and Caller; declarations are not returned, D and Other families
// stay isolated, interface I does not bridge them, and untyped `$u->value`
// resolves to nothing.
func TestHandleReferencesPropertyFamilyUsageOnlyFromEveryLevel(t *testing.T) {
	fx := referencesPropertyFamilySetup(t)

	pPath := fx.paths["P"]
	tPath := fx.paths["T"]
	cPath := fx.paths["C"]
	gPath := fx.paths["G"]
	dPath := fx.paths["D"]
	otherPath := fx.paths["Other"]
	callerPath := fx.paths["Caller"]
	iPath := fx.paths["I"]

	pSrc := fx.sources["P"]
	tSrc := fx.sources["T"]
	cSrc := fx.sources["C"]
	gSrc := fx.sources["G"]
	dSrc := fx.sources["D"]
	otherSrc := fx.sources["Other"]
	callerSrc := fx.sources["Caller"]

	// Expected exact property-family usage locations: P readP, T readT,
	// C readC, G readG, and Caller typed `$p`, `$c`, `$g` accesses.
	wantFamily := []protocol.Location{
		referencesPropertyFamilyValueLocation(t, pPath, pSrc, "$this->value", 1),
		referencesPropertyFamilyValueLocation(t, tPath, tSrc, "$this->value", 1),
		referencesPropertyFamilyValueLocation(t, cPath, cSrc, "$this->value", 1),
		referencesPropertyFamilyValueLocation(t, gPath, gSrc, "$this->value", 1),
		referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$p->value;", 1),
		referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$c->value;", 1),
		referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$g->value;", 1),
	}
	require.Len(t, wantFamily, 7, "fixture bug: property family must contain exactly seven usage locations")

	// Exact locations that belong to isolated families or are not property
	// usage references at all. Family results must exclude all of these.
	pDeclLoc := referencesPropertyFamilyValueLocation(t, pPath, pSrc, "public int $value", 1)
	gDeclLoc := referencesPropertyFamilyValueLocation(t, gPath, gSrc, "public int $value", 1)
	dDeclLoc := referencesPropertyFamilyValueLocation(t, dPath, dSrc, "public int $value", 1)
	dReadLoc := referencesPropertyFamilyValueLocation(t, dPath, dSrc, "$this->value", 1)
	otherDeclLoc := referencesPropertyFamilyValueLocation(t, otherPath, otherSrc, "public int $value", 1)
	otherReadLoc := referencesPropertyFamilyValueLocation(t, otherPath, otherSrc, "$this->value", 1)
	untypedLoc := referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$u->value;", 1)
	methodCallLoc := referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$p->value()", 1)

	familyForbidden := []protocol.Location{
		pDeclLoc, gDeclLoc, dDeclLoc, dReadLoc, otherDeclLoc, otherReadLoc, untypedLoc, methodCallLoc,
	}

	invocations := []struct {
		name   string
		path   string
		src    string
		marker string
		nth    int
	}{
		{name: "P declaration $value", path: pPath, src: pSrc, marker: "public int $value", nth: 1},
		{name: "T $this->value", path: tPath, src: tSrc, marker: "$this->value", nth: 1},
		{name: "C $this->value", path: cPath, src: cSrc, marker: "$this->value", nth: 1},
		{name: "G declaration $value", path: gPath, src: gSrc, marker: "public int $value", nth: 1},
		{name: "G $this->value", path: gPath, src: gSrc, marker: "$this->value", nth: 1},
		{name: "Caller $p->value", path: callerPath, src: callerSrc, marker: "$p->value;", nth: 1},
		{name: "Caller $c->value", path: callerPath, src: callerSrc, marker: "$c->value;", nth: 1},
		{name: "Caller $g->value", path: callerPath, src: callerSrc, marker: "$g->value;", nth: 1},
	}

	for _, inv := range invocations {
		inv := inv
		t.Run("family "+inv.name, func(t *testing.T) {
			pos := referencesPropertyFamilyValuePosition(t, inv.src, inv.marker, inv.nth)
			got := referencesPropertyFamilyHandle(t, fx.ts, inv.path, pos)
			require.Len(t, got, len(wantFamily), "family reference count from %s; got %v", inv.name, got)
			referencesPropertyFamilyAssertExact(t, inv.name, got, wantFamily)
			referencesPropertyFamilyAssertExcludes(t, inv.name, got, familyForbidden)

			for _, loc := range got {
				thisPath, err := util.URIToPath(loc.URI)
				require.NoError(t, err)
				assert.NotEqual(t, filepath.Clean(iPath), filepath.Clean(thisPath),
					"%s: interface I.php must not appear in property references", inv.name)
				assert.NotEqual(t, filepath.Clean(dPath), filepath.Clean(thisPath),
					"%s: interface sibling D.php must not join P family", inv.name)
				assert.NotEqual(t, filepath.Clean(otherPath), filepath.Clean(thisPath),
					"%s: unrelated Other.php must not join P family", inv.name)
			}
		})
	}

	t.Run("method call $p->value returns method refs only", func(t *testing.T) {
		pos := referencesPropertyFamilyValuePosition(t, callerSrc, "$p->value()", 1)
		got := referencesPropertyFamilyHandle(t, fx.ts, callerPath, pos)

		// Usage-only method references for App\P::value: the single call site,
		// not any property usage in the P/C/G property family.
		referencesPropertyFamilyAssertExact(t, "Caller $p->value()", got, []protocol.Location{methodCallLoc})
		referencesPropertyFamilyAssertExcludes(t, "Caller $p->value()", got, wantFamily)
		referencesPropertyFamilyAssertExcludes(t, "Caller $p->value()", got,
			[]protocol.Location{pDeclLoc, gDeclLoc, dDeclLoc, dReadLoc, otherDeclLoc, otherReadLoc, untypedLoc})
	})

	t.Run("unrelated Other declaration and usage isolated", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			marker string
		}{
			{name: "Other declaration $value", marker: "public int $value"},
			{name: "Other $this->value", marker: "$this->value"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pos := referencesPropertyFamilyValuePosition(t, otherSrc, tc.marker, 1)
				got := referencesPropertyFamilyHandle(t, fx.ts, otherPath, pos)
				referencesPropertyFamilyAssertExact(t, tc.name, got, []protocol.Location{otherReadLoc})
				referencesPropertyFamilyAssertExcludes(t, tc.name, got, wantFamily)
				referencesPropertyFamilyAssertExcludes(t, tc.name, got,
					[]protocol.Location{otherDeclLoc, pDeclLoc, gDeclLoc, dDeclLoc, dReadLoc, untypedLoc, methodCallLoc})
			})
		}
	})

	t.Run("interface sibling D declaration and usage isolated", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			marker string
		}{
			{name: "D declaration $value", marker: "public int $value"},
			{name: "D $this->value", marker: "$this->value"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pos := referencesPropertyFamilyValuePosition(t, dSrc, tc.marker, 1)
				got := referencesPropertyFamilyHandle(t, fx.ts, dPath, pos)
				referencesPropertyFamilyAssertExact(t, tc.name, got, []protocol.Location{dReadLoc})
				referencesPropertyFamilyAssertExcludes(t, tc.name, got, wantFamily)
				referencesPropertyFamilyAssertExcludes(t, tc.name, got,
					[]protocol.Location{dDeclLoc, pDeclLoc, gDeclLoc, otherDeclLoc, otherReadLoc, untypedLoc, methodCallLoc})
				for _, loc := range got {
					path, err := util.URIToPath(loc.URI)
					require.NoError(t, err)
					assert.NotEqual(t, filepath.Clean(iPath), filepath.Clean(path),
						"%s: interface I.php must not bridge property families", tc.name)
					assert.NotEqual(t, filepath.Clean(pPath), filepath.Clean(path),
						"%s: D family must not leak into P.php via interface I", tc.name)
				}
			})
		}
	})

	t.Run("untyped receiver returns no references", func(t *testing.T) {
		pos := referencesPropertyFamilyValuePosition(t, callerSrc, "$u->value;", 1)
		got := referencesPropertyFamilyHandle(t, fx.ts, callerPath, pos)
		assert.Empty(t, got, "untyped $u->value must not resolve to a property family")
		referencesPropertyFamilyAssertExcludes(t, "untyped $u->value", got,
			append(append([]protocol.Location{}, wantFamily...), untypedLoc,
				pDeclLoc, gDeclLoc, dDeclLoc, dReadLoc, otherDeclLoc, otherReadLoc, methodCallLoc))
	})
}
