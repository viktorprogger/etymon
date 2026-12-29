package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

type leadingBackslashGroupUseWhitespaceFixture struct {
	ts           *TestServer
	idx          *indexer.Indexer
	declPath     string
	declSrc      string
	consumerPath string
}

func newLeadingBackslashGroupUseWhitespaceFixture(
	t *testing.T,
	declNamespace string,
	declClass string,
	consumerSrc string,
) *leadingBackslashGroupUseWhitespaceFixture {
	t.Helper()

	ts := NewTestServer(t)
	declDir := strings.ReplaceAll(declNamespace, `\`, string(filepath.Separator))
	declPath := filepath.Join(ts.tmpDir, declDir, declClass+".php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	declSrc := fmt.Sprintf(`<?php
namespace %s;
class %s {
    public function run(): void {}
}
`, declNamespace, declClass)

	writeFile(t, declPath, declSrc)
	writeFile(t, consumerPath, consumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, declPath, consumerPath)

	return &leadingBackslashGroupUseWhitespaceFixture{
		ts:           ts,
		idx:          idx,
		declPath:     declPath,
		declSrc:      declSrc,
		consumerPath: consumerPath,
	}
}

// TestLeadingBackslashGroupUseWhitespaceRecovery pins the parser-recovery
// contract for valid leading-backslash group use forms whose tokens are
// separated by whitespace or comments, and for a line comment that is
// terminated by a PHP close tag before the recovered `use` declaration. Each
// form must produce canonical stored usages, resolve the type hint to the
// declaration, and rename the declaration, type hint, and group clause item
// while preserving the original statement shape outside the item token.
func TestLeadingBackslashGroupUseWhitespaceRecovery(t *testing.T) {
	cases := []struct {
		name          string
		declNamespace string
		declClass     string
		consumerSrc   string
		hintMarker    string
		callMarker    string
		clauseMarker  string
	}{
		{
			name:          "space_before_brace",
			declNamespace: "App",
			declClass:     "Foo",
			consumerSrc: `<?php
namespace App;
use \App\ {Foo};
function t(Foo $f): void {
    $f->run();
}
`,
			hintMarker:   "function t(Foo $f): void {",
			callMarker:   "$f->run();",
			clauseMarker: `use \App\ {Foo};`,
		},
		{
			name:          "block_comment_before_brace",
			declNamespace: "App",
			declClass:     "Foo",
			consumerSrc: `<?php
namespace App;
use \App\ /* c */ {Foo};
function t(Foo $f): void {
    $f->run();
}
`,
			hintMarker:   "function t(Foo $f): void {",
			callMarker:   "$f->run();",
			clauseMarker: `use \App\ /* c */ {Foo};`,
		},
		{
			name:          "newline_before_brace",
			declNamespace: "App",
			declClass:     "Foo",
			consumerSrc: `<?php
namespace App;
use \App\
{Foo};
function t(Foo $f): void {
    $f->run();
}
`,
			hintMarker:   "function t(Foo $f): void {",
			callMarker:   "$f->run();",
			clauseMarker: `{Foo};`,
		},
		{
			name:          "block_comment_between_namespace_segments",
			declNamespace: `Vendor\Pkg`,
			declClass:     "Thing",
			consumerSrc: `<?php
namespace App;
use \Vendor\ /* c */ Pkg\{Thing};
function t(Thing $t): void {
    $t->run();
}
`,
			hintMarker:   "function t(Thing $t): void {",
			callMarker:   "$t->run();",
			clauseMarker: `use \Vendor\ /* c */ Pkg\{Thing};`,
		},
		{
			name:          "line_comment_ended_by_close_tag",
			declNamespace: "App",
			declClass:     "Foo",
			consumerSrc: `<?php // comment ?> <?php use \App\{Foo}; ?>
<?php
function t(Foo $f): void {
    $f->run();
}
`,
			hintMarker:   "function t(Foo $f): void {",
			callMarker:   "$f->run();",
			clauseMarker: `use \App\{Foo};`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLeadingBackslashGroupUseWhitespaceFixture(
				t, tc.declNamespace, tc.declClass, tc.consumerSrc)

			classSymbol := tc.declNamespace + `\` + tc.declClass
			declMarker := "class " + tc.declClass
			declLoc := leadingBackslashReferenceSiteLocation(
				t, fx.declPath, fx.declSrc, declMarker, tc.declClass, 1)
			declPos := leadingBackslashReferenceSiteTokenPosition(
				t, fx.declSrc, declMarker, tc.declClass, 1)

			t.Run("StoredUsages", func(t *testing.T) {
				usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
				require.NoError(t, err)
				got := groupUseNormalizeUsages(t, usages, fx.consumerPath)

				wantHint := groupUseExpectedUsage(
					t, tc.consumerSrc, tc.hintMarker, tc.declClass, 1, classSymbol)
				wantCall := groupUseExpectedUsage(
					t, tc.consumerSrc, tc.callMarker, "run", 1, classSymbol+"::run")
				wantClause := groupUseExpectedUsage(
					t, tc.consumerSrc, tc.clauseMarker, tc.declClass, 1, classSymbol)

				groupUseAssertUsagesExact(t,
					tc.name+" Consumer stored usages", got, wantClause, wantHint, wantCall)
				assert.Len(t, got, 3,
					"%s: Consumer must have exactly the import-clause, type-hint, and call usages", tc.name)
			})

			t.Run("HandleDefinition", func(t *testing.T) {
				pos := leadingBackslashReferenceSiteTokenPosition(
					t, tc.consumerSrc, tc.hintMarker, tc.declClass, 1)
				got, err := fx.ts.HandleDefinition(nil, &protocol.DefinitionParams{
					TextDocumentPositionParams: protocol.TextDocumentPositionParams{
						TextDocument: protocol.TextDocumentIdentifier{
							URI: util.PathToURI(fx.consumerPath),
						},
						Position: pos,
					},
				})
				require.NoError(t, err)

				loc, ok := got.(protocol.Location)
				if !assert.True(t, ok,
					"%s: HandleDefinition = %#v, want protocol.Location", tc.name, got) {
					return
				}
				assert.Equal(t, declLoc, loc,
					"%s: definition from type hint must target declaration", tc.name)
			})

			t.Run("HandleRename", func(t *testing.T) {
				got := leadingBackslashReferenceSiteHandleRename(
					t, fx.ts, fx.declPath, declPos, "Baz")
				require.NotNil(t, got,
					"%s: class rename must produce a workspace edit", tc.name)

				hintLoc := leadingBackslashReferenceSiteLocation(
					t, fx.consumerPath, tc.consumerSrc,
					tc.hintMarker, tc.declClass, 1)
				clauseLoc := leadingBackslashReferenceSiteLocation(
					t, fx.consumerPath, tc.consumerSrc,
					tc.clauseMarker, tc.declClass, 1)

				want := &protocol.WorkspaceEdit{
					DocumentChanges: []any{
						leadingBackslashReferenceSiteTextDocumentEdit(
							fx.declPath,
							protocol.TextEdit{Range: declLoc.Range, NewText: "Baz"},
						),
						leadingBackslashReferenceSiteTextDocumentEdit(
							fx.consumerPath,
							protocol.TextEdit{Range: hintLoc.Range, NewText: "Baz"},
							protocol.TextEdit{Range: clauseLoc.Range, NewText: "Baz"},
						),
						protocol.RenameFile{
							Kind:   "rename",
							OldURI: util.PathToURI(fx.declPath),
							NewURI: util.PathToURI(filepath.Join(
								filepath.Dir(fx.declPath), "Baz.php")),
						},
					},
				}

				assert.Equal(t,
					leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, want),
					leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, got),
					"%s: exact rename workspace edit (declaration, type hint, group clause item, file rename)", tc.name)
			})
		})
	}
}
