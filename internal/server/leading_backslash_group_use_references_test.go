package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

const groupUseLeadingBackslashFooSrc = `<?php
namespace App;
class Foo {
    public function run(): void {}
}
`

const groupUseLeadingBackslashBarSrc = `<?php
namespace App;
class Bar {}
`

type groupUseFixture struct {
	ts           *TestServer
	idx          *indexer.Indexer
	fooPath      string
	barPath      string
	consumerPath string
	fooSrc       string
	barSrc       string
	consumerSrc  string
}

func groupUseSetup(t *testing.T, consumerSrc string) *groupUseFixture {
	t.Helper()

	ts := NewTestServer(t)
	fooPath := filepath.Join(ts.tmpDir, "Foo.php")
	barPath := filepath.Join(ts.tmpDir, "Bar.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	writeFile(t, fooPath, groupUseLeadingBackslashFooSrc)
	writeFile(t, barPath, groupUseLeadingBackslashBarSrc)
	writeFile(t, consumerPath, consumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath, consumerPath)

	return &groupUseFixture{
		ts:           ts,
		idx:          idx,
		fooPath:      fooPath,
		barPath:      barPath,
		consumerPath: consumerPath,
		fooSrc:       groupUseLeadingBackslashFooSrc,
		barSrc:       groupUseLeadingBackslashBarSrc,
		consumerSrc:  consumerSrc,
	}
}

func groupUseNormalizeUsages(t *testing.T, usages []store.UsageInfo, path string) []string {
	t.Helper()

	out := make([]string, 0, len(usages))
	for _, usage := range usages {
		if filepath.Clean(usage.FilePath) != filepath.Clean(path) {
			continue
		}
		out = append(out, fmt.Sprintf("%d:%d-%d:%d=%s",
			usage.Line, usage.Col, usage.EndLine, usage.EndCol, usage.SymbolName))
	}
	sort.Strings(out)
	return out
}

func groupUseExpectedUsage(t *testing.T, src, marker, token string, nth int, symbol string) string {
	t.Helper()

	pos := leadingBackslashReferenceSiteTokenPosition(t, src, marker, token, nth)
	line := int(pos.Line) + 1 // stored lines are 1-based
	startCol := int(pos.Character)
	return fmt.Sprintf("%d:%d-%d:%d=%s",
		line, startCol, line, startCol+len(token), symbol)
}

func groupUseAssertUsagesExact(t *testing.T, label string, got []string, want ...string) {
	t.Helper()

	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	assert.Equal(t, wantSorted, got, "%s: exact stored usages", label)
}

func groupUseHandleDefinition(t *testing.T, fx *groupUseFixture, pos protocol.Position) protocol.Location {
	t.Helper()

	got := leadingBackslashReferenceSiteHandleDefinition(t, fx.ts, fx.consumerPath, pos)
	loc, ok := got.(protocol.Location)
	require.True(t, ok, "HandleDefinition = %#v, want protocol.Location", got)
	return loc
}

func groupUseAssertRenameExact(t *testing.T, label string, fx *groupUseFixture, definitionPos protocol.Position, want *protocol.WorkspaceEdit) {
	t.Helper()

	got := leadingBackslashReferenceSiteHandleRename(t, fx.ts, fx.fooPath, definitionPos, "Baz")
	require.NotNil(t, got, "%s: class rename must produce a workspace edit", label)
	assert.Equal(t,
		leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, want),
		leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, got),
		"%s: exact rename workspace edit", label)
}

func groupUseRenameFile(fx *groupUseFixture) protocol.RenameFile {
	return protocol.RenameFile{
		Kind:   "rename",
		OldURI: util.PathToURI(fx.fooPath),
		NewURI: util.PathToURI(filepath.Join(filepath.Dir(fx.fooPath), "Baz.php")),
	}
}

// TestLeadingBackslashGroupUseReferencesAndRename pins the contract for a
// leading-backslash group use (`use \App\{Foo, Bar};`): tree-sitter currently
// collapses the rest of the file, but the checker accepts it, so usages,
// definition, references, and rename must behave like the plain group form.
func TestLeadingBackslashGroupUseReferencesAndRename(t *testing.T) {
	const consumerSrc = `<?php
namespace App;
use \App\{Foo, Bar};
function t(Foo $f): void {
    $f->run();
}
`
	fx := groupUseSetup(t, consumerSrc)

	t.Run("StoredUsages", func(t *testing.T) {
		usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
		require.NoError(t, err)
		got := groupUseNormalizeUsages(t, usages, fx.consumerPath)
		groupUseAssertUsagesExact(t, "Consumer stored usages", got,
			groupUseExpectedUsage(t, consumerSrc,
				`use \App\{Foo, Bar};`, "Foo", 1, `App\Foo`),
			groupUseExpectedUsage(t, consumerSrc,
				`use \App\{Foo, Bar};`, "Bar", 1, `App\Bar`),
			groupUseExpectedUsage(t, consumerSrc,
				"function t(Foo $f): void {", "Foo", 1, `App\Foo`),
			groupUseExpectedUsage(t, consumerSrc,
				"$f->run();", "run", 1, `App\Foo::run`),
		)
		assert.Len(t, got, 4, "Consumer must have exactly the import-clause, type-hint, and call usages")
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		fooDecl := leadingBackslashReferenceSiteLocation(
			t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, consumerSrc, "function t(Foo $f): void {", "Foo", 1)
		assert.Equal(t, fooDecl, groupUseHandleDefinition(t, fx, pos),
			"definition from Foo type hint must target Foo.php class declaration")
	})

	t.Run("HandleReferences", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, fx.fooSrc, "class Foo", "Foo", 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.fooPath, declPos)
		want := []protocol.Location{
			leadingBackslashReferenceSiteLocation(
				t, fx.consumerPath, consumerSrc,
				`use \App\{Foo, Bar};`, "Foo", 1),
			leadingBackslashReferenceSiteLocation(
				t, fx.consumerPath, consumerSrc,
				"function t(Foo $f): void {", "Foo", 1),
		}
		leadingBackslashReferenceSiteAssertLocationsExact(
			t, "Foo declaration references", got, want)
	})

	t.Run("HandleRename", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, fx.fooSrc, "class Foo", "Foo", 1)
		declLoc := leadingBackslashReferenceSiteLocation(
			t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
		hintLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			"function t(Foo $f): void {", "Foo", 1)
		clauseLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			`use \App\{Foo, Bar};`, "Foo", 1)
		want := &protocol.WorkspaceEdit{
			DocumentChanges: []any{
				leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
					protocol.TextEdit{Range: declLoc.Range, NewText: "Baz"}),
				leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
					protocol.TextEdit{Range: hintLoc.Range, NewText: "Baz"},
					protocol.TextEdit{Range: clauseLoc.Range, NewText: "Baz"}),
				groupUseRenameFile(fx),
			},
		}
		groupUseAssertRenameExact(t, "leading-backslash group use", fx, declPos, want)
	})
}

// TestLeadingBackslashGroupUseAliased pins the aliased leading-backslash group
// use contract: canonical usages and navigation resolve through the alias, but
// rename edits only the declaration and group clause target, leaving the alias
// token and its usages unchanged.
func TestLeadingBackslashGroupUseAliased(t *testing.T) {
	const consumerSrc = `<?php
namespace App;
use \App\{Bar, Foo as F};
function t(F $f): void {
    $f->run();
}
`
	fx := groupUseSetup(t, consumerSrc)

	t.Run("StoredUsages", func(t *testing.T) {
		usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
		require.NoError(t, err)
		got := groupUseNormalizeUsages(t, usages, fx.consumerPath)
		groupUseAssertUsagesExact(t, "Consumer stored usages", got,
			groupUseExpectedUsage(t, consumerSrc,
				`use \App\{Bar, Foo as F};`, "Bar", 1, `App\Bar`),
			groupUseExpectedUsage(t, consumerSrc,
				`use \App\{Bar, Foo as F};`, "Foo", 1, `App\Foo`),
			groupUseExpectedUsage(t, consumerSrc,
				"function t(F $f): void {", "F", 1, `App\Foo`),
			groupUseExpectedUsage(t, consumerSrc,
				"$f->run();", "run", 1, `App\Foo::run`),
		)
		assert.Len(t, got, 4, "aliased Consumer must have exactly the import-clause, type-hint, and call usages")
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		fooDecl := leadingBackslashReferenceSiteLocation(
			t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, consumerSrc, "function t(F $f): void {", "F", 1)
		assert.Equal(t, fooDecl, groupUseHandleDefinition(t, fx, pos),
			"definition from aliased F type hint must target Foo.php class declaration")
	})

	t.Run("HandleReferences", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, fx.fooSrc, "class Foo", "Foo", 1)
		got := leadingBackslashReferenceSiteHandleReferences(t, fx.ts, fx.fooPath, declPos)
		want := []protocol.Location{
			leadingBackslashReferenceSiteLocation(
				t, fx.consumerPath, consumerSrc,
				`use \App\{Bar, Foo as F};`, "Foo", 1),
			leadingBackslashReferenceSiteLocation(
				t, fx.consumerPath, consumerSrc,
				"function t(F $f): void {", "F", 1),
		}
		leadingBackslashReferenceSiteAssertLocationsExact(
			t, "Foo declaration references", got, want)
	})

	t.Run("HandleRename", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, fx.fooSrc, "class Foo", "Foo", 1)
		declLoc := leadingBackslashReferenceSiteLocation(
			t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
		clauseLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			`use \App\{Bar, Foo as F};`, "Foo", 1)
		want := &protocol.WorkspaceEdit{
			DocumentChanges: []any{
				leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
					protocol.TextEdit{Range: declLoc.Range, NewText: "Baz"}),
				leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
					protocol.TextEdit{Range: clauseLoc.Range, NewText: "Baz"}),
				groupUseRenameFile(fx),
			},
		}
		groupUseAssertRenameExact(t, "aliased leading-backslash group use", fx, declPos, want)
	})
}

// TestGroupUseAliasedRenameStillUpdatesClauseAndPhpDoc pins the adjacent alias
// rename gap for the plain group form: an alias usage (`F`) must not stop
// processing of the file's group clause target and PHPDoc references.
func TestGroupUseAliasedRenameStillUpdatesClauseAndPhpDoc(t *testing.T) {
	const consumerSrc = `<?php
namespace App;
use App\{Bar, Foo as F};
/** @var \App\Foo $f */
function t(F $f): void {
    $f->run();
}
`
	fx := groupUseSetup(t, consumerSrc)

	declPos := leadingBackslashReferenceSiteTokenPosition(
		t, fx.fooSrc, "class Foo", "Foo", 1)
	declLoc := leadingBackslashReferenceSiteLocation(
		t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
	clauseLoc := leadingBackslashReferenceSiteLocation(
		t, fx.consumerPath, consumerSrc,
		`use App\{Bar, Foo as F};`, "Foo", 1)
	phpdocLoc := leadingBackslashReferenceSiteLocation(
		t, fx.consumerPath, consumerSrc,
		`/** @var \App\Foo $f */`, `\App\Foo`, 1)
	want := &protocol.WorkspaceEdit{
		DocumentChanges: []any{
			leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
				protocol.TextEdit{Range: declLoc.Range, NewText: "Baz"}),
			leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
				protocol.TextEdit{Range: clauseLoc.Range, NewText: "Baz"},
				protocol.TextEdit{Range: phpdocLoc.Range, NewText: `\App\Baz`}),
			groupUseRenameFile(fx),
		},
	}
	groupUseAssertRenameExact(t, "aliased plain group use", fx, declPos, want)
}

// TestGroupUseAliasedRenameUpdatesClauseWithoutPhpDoc pins the alias rename gap
// directly: when the only reference in the file is an alias usage (`F`), the
// alias must not short-circuit group clause processing, so the group clause
// target `Foo` still becomes `Baz` while the alias, hint, and call stay intact.
func TestGroupUseAliasedRenameUpdatesClauseWithoutPhpDoc(t *testing.T) {
	const consumerSrc = `<?php
namespace App;
use App\{Bar, Foo as F};
function t(F $f): void {
    $f->run();
}
`
	fx := groupUseSetup(t, consumerSrc)

	declPos := leadingBackslashReferenceSiteTokenPosition(
		t, fx.fooSrc, "class Foo", "Foo", 1)
	declLoc := leadingBackslashReferenceSiteLocation(
		t, fx.fooPath, fx.fooSrc, "class Foo", "Foo", 1)
	clauseLoc := leadingBackslashReferenceSiteLocation(
		t, fx.consumerPath, consumerSrc,
		`use App\{Bar, Foo as F};`, "Foo", 1)
	want := &protocol.WorkspaceEdit{
		DocumentChanges: []any{
			leadingBackslashReferenceSiteTextDocumentEdit(fx.fooPath,
				protocol.TextEdit{Range: declLoc.Range, NewText: "Baz"}),
			leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
				protocol.TextEdit{Range: clauseLoc.Range, NewText: "Baz"}),
			groupUseRenameFile(fx),
		},
	}
	groupUseAssertRenameExact(t, "aliased plain group use without phpdoc", fx, declPos, want)
}
