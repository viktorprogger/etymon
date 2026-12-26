package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

// leadingBackslashClause fixture places the real interface declaration later
// in line order than the Child clause that implements it. FindDefinition orders
// matches by line, col (ignoring file path), so a spurious SymbolKindInterface
// captured at the `implements \App\I` usage site would win over I.php.
const leadingBackslashClauseBaseSrc = `<?php
namespace App;
class Base {}
`

const leadingBackslashClauseTraitSrc = `<?php
namespace App;
trait T {
    public function work(): void {}
}
`

const leadingBackslashClauseInterfaceSrc = `<?php
namespace App;






interface I {
    public function save(): void;
}
`

const leadingBackslashClauseChildSrc = `<?php
namespace App;
class Child extends \App\Base implements \App\I {
    use \App\T;
}
`

const leadingBackslashClauseCallerSrc = `<?php
namespace App;
function check(mixed $x): void {
    $ok = $x instanceof \App\Base;
}
`

type leadingBackslashClauseFixture struct {
	ts         *TestServer
	basePath   string
	traitPath  string
	ifacePath  string
	childPath  string
	callerPath string
}

func leadingBackslashClauseSetup(t *testing.T) *leadingBackslashClauseFixture {
	t.Helper()

	ts := NewTestServer(t)
	basePath := filepath.Join(ts.tmpDir, "Base.php")
	traitPath := filepath.Join(ts.tmpDir, "T.php")
	ifacePath := filepath.Join(ts.tmpDir, "I.php")
	childPath := filepath.Join(ts.tmpDir, "Child.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	writeFile(t, basePath, leadingBackslashClauseBaseSrc)
	writeFile(t, traitPath, leadingBackslashClauseTraitSrc)
	writeFile(t, ifacePath, leadingBackslashClauseInterfaceSrc)
	writeFile(t, childPath, leadingBackslashClauseChildSrc)
	writeFile(t, callerPath, leadingBackslashClauseCallerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, basePath, traitPath, ifacePath, childPath, callerPath)

	return &leadingBackslashClauseFixture{
		ts:         ts,
		basePath:   basePath,
		traitPath:  traitPath,
		ifacePath:  ifacePath,
		childPath:  childPath,
		callerPath: callerPath,
	}
}

func leadingBackslashClauseAssertDefinitionLocation(t *testing.T, label string, got any, want protocol.Location) {
	t.Helper()

	loc, ok := got.(protocol.Location)
	if !ok {
		t.Fatalf("%s: HandleDefinition = %#v, want protocol.Location %s %d:%d-%d:%d",
			label, got, want.URI,
			want.Range.Start.Line, want.Range.Start.Character,
			want.Range.End.Line, want.Range.End.Character)
	}
	if loc != want {
		t.Fatalf("%s: HandleDefinition = %s %d:%d-%d:%d, want %s %d:%d-%d:%d",
			label,
			loc.URI, loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character,
			want.URI, want.Range.Start.Line, want.Range.Start.Character,
			want.Range.End.Line, want.Range.End.Character)
	}
}

// TestLeadingBackslashClauseDefinition pins go-to-definition from each
// leading-backslash token in Child's declaration clauses and from the
// instanceof reference to the real declarations in Base.php/T.php/I.php.
func TestLeadingBackslashClauseDefinition(t *testing.T) {
	fx := leadingBackslashClauseSetup(t)

	baseDecl := leadingBackslashReferenceSiteLocation(
		t, fx.basePath, leadingBackslashClauseBaseSrc, "class Base", "Base", 1)
	traitDecl := leadingBackslashReferenceSiteLocation(
		t, fx.traitPath, leadingBackslashClauseTraitSrc, "trait T", "T", 1)
	ifaceDecl := leadingBackslashReferenceSiteLocation(
		t, fx.ifacePath, leadingBackslashClauseInterfaceSrc, "interface I", "I", 1)

	t.Run("extends leading-backslash class", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseChildSrc, `extends \App\Base`, "Base", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.childPath, pos)
		leadingBackslashClauseAssertDefinitionLocation(t, "extends \\App\\Base", got, baseDecl)
	})

	t.Run("implements leading-backslash interface", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseChildSrc, `implements \App\I`, "I", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.childPath, pos)
		leadingBackslashClauseAssertDefinitionLocation(t, "implements \\App\\I", got, ifaceDecl)
	})

	t.Run("use leading-backslash trait", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseChildSrc, `use \App\T`, "T", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.childPath, pos)
		leadingBackslashClauseAssertDefinitionLocation(t, "use \\App\\T", got, traitDecl)
	})

	t.Run("instanceof leading-backslash class", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseCallerSrc, `instanceof \App\Base`, "Base", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.callerPath, pos)
		leadingBackslashClauseAssertDefinitionLocation(t, "instanceof \\App\\Base", got, baseDecl)
	})
}

// TestLeadingBackslashClauseReferences pins references from Base/I/T
// declarations: the leading-backslash clause tokens are exact usages whose
// ranges cover the fully-qualified name.
func TestLeadingBackslashClauseReferences(t *testing.T) {
	fx := leadingBackslashClauseSetup(t)

	t.Run("Base declaration references", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseBaseSrc, "class Base", "Base", 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.basePath, pos)
		want := []protocol.Location{
			leadingBackslashReferenceSiteRangeLocation(
				t, fx.childPath, leadingBackslashClauseChildSrc, `\App\Base`, 1),
			leadingBackslashReferenceSiteRangeLocation(
				t, fx.callerPath, leadingBackslashClauseCallerSrc, `\App\Base`, 1),
		}
		leadingBackslashReferenceSiteAssertLocationsExact(
			t, "Base declaration references", got, want)
	})

	t.Run("I declaration references", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseInterfaceSrc, "interface I", "I", 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.ifacePath, pos)
		want := []protocol.Location{
			leadingBackslashReferenceSiteRangeLocation(
				t, fx.childPath, leadingBackslashClauseChildSrc, `\App\I`, 1),
		}
		leadingBackslashReferenceSiteAssertLocationsExact(
			t, "I declaration references", got, want)
	})

	t.Run("T declaration references", func(t *testing.T) {
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, leadingBackslashClauseTraitSrc, "trait T", "T", 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.traitPath, pos)
		want := []protocol.Location{
			leadingBackslashReferenceSiteRangeLocation(
				t, fx.childPath, leadingBackslashClauseChildSrc, `\App\T`, 1),
		}
		leadingBackslashReferenceSiteAssertLocationsExact(
			t, "T declaration references", got, want)
	})
}
