package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestMoveClassCommentedImportSpanReplaced pins the contract that moving a
// class referenced through an import whose qualified name embeds a comment
// replaces the full raw import name span. The canonical name (`App\Foo`) is
// shorter than the raw source text (`App\ /* c */ Foo`), so using the canonical
// length as an edit range corrupts the clause and leaves stray comment bytes.
func TestMoveClassCommentedImportSpanReplaced(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace Other;\nuse App\\ /* c */ Foo as X;\nfunction f(X $a): X { return new X(); }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	newPath, _ := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")
	wantNewPath := filepath.Join(root, "src2", "Foo.php")
	if filepath.Clean(newPath) != filepath.Clean(wantNewPath) {
		t.Fatalf("expected moved class at %s, got %q", wantNewPath, newPath)
	}

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo as X;") {
		t.Fatalf("expected valid updated aliased import, got: %q", got)
	}
	if strings.Contains(got, "c */") || strings.Contains(got, "App2\\Foo Foo") {
		t.Fatalf("expected full raw import name span replaced without stray comment corruption, got: %q", got)
	}
	if !strings.Contains(got, "function f(X $a): X") {
		t.Fatalf("expected typed param/return hint to stay on the alias, got: %q", got)
	}
	if !strings.Contains(got, "return new X();") {
		t.Fatalf("expected aliased usage new X() to be preserved, got: %q", got)
	}
}

// TestRenameNamespaceCommentedDeclarationAndImportUpdated pins the contract
// that renaming a namespace whose declaration and imports embed comments moves
// the file to the new PSR-4 path and rewrites both the namespace declaration
// and consumer imports using canonical namespace identities.
func TestRenameNamespaceCommentedDeclarationAndImportUpdated(t *testing.T) {
	cases := []struct {
		name        string
		consumerSrc string
		wantImport  string
	}{
		{
			name:        "simple_use",
			consumerSrc: "<?php\nnamespace Other;\nuse App\\ /* c */ Pkg\\Foo;\n",
			wantImport:  "use App\\NewPkg\\Foo;",
		},
		{
			name:        "group_use",
			consumerSrc: "<?php\nnamespace Other;\nuse App\\ /* c */ Pkg\\{Foo};\n",
			wantImport:  "use App\\NewPkg\\{Foo};",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ts := newTestServerForRoot(t, root)
			writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\Pkg\\":"src/App/","App\\NewPkg\\":"src/NewPkg/"}}}`)

			oldPath := filepath.Join(root, "src", "App", "Foo.php")
			consumerPath := filepath.Join(root, "src", "Consumer.php")
			writeFile(t, oldPath, "<?php\nnamespace App\\ /* c */ Pkg;\nclass Foo {}\n")
			writeFile(t, consumerPath, tc.consumerSrc)

			idx := startServerIndexer(t, ts)
			indexFiles(t, idx, oldPath, consumerPath)

			renameNamespaceAndApply(t, ts, oldPath, float64(1), float64(14), "App\\NewPkg")

			newPath := filepath.Join(root, "src", "NewPkg", "Foo.php")
			if _, err := os.Stat(newPath); err != nil {
				t.Fatalf("expected moved file at %s: %v", newPath, err)
			}
			if _, err := os.Stat(oldPath); err == nil {
				t.Fatalf("expected old file path to not exist: %s", oldPath)
			}

			declBytes, err := os.ReadFile(newPath)
			if err != nil {
				t.Fatalf("read moved declaration: %v", err)
			}
			decl := string(declBytes)
			if !strings.Contains(decl, "namespace App\\NewPkg;") {
				t.Fatalf("expected updated namespace declaration, got: %q", decl)
			}
			if strings.Contains(decl, "App\\ /* c */ Pkg") {
				t.Fatalf("expected no old commented namespace declaration left, got: %q", decl)
			}

			consumerBytes, err := os.ReadFile(consumerPath)
			if err != nil {
				t.Fatalf("read consumer: %v", err)
			}
			consumer := string(consumerBytes)
			if !strings.Contains(consumer, tc.wantImport) {
				t.Fatalf("expected updated consumer import %q, got: %q", tc.wantImport, consumer)
			}
			if strings.Contains(consumer, "App\\ /* c */ Pkg") {
				t.Fatalf("expected no old commented namespace import left, got: %q", consumer)
			}
		})
	}
}

// TestLeadingBackslashGroupUseInlineHTMLRecovery pins parser recovery for a
// leading-backslash group use that follows inline HTML containing characters
// that look like PHP string delimiters or line comments. The HTML text must
// not swallow the later PHP block, so usages, definition, and rename behave
// like the plain leading-backslash group-use form while preserving `\App\`.
func TestLeadingBackslashGroupUseInlineHTMLRecovery(t *testing.T) {
	cases := []struct {
		name        string
		consumerSrc string
	}{
		{
			name: "apostrophe_in_html",
			consumerSrc: `<?php namespace App; ?>
<p>Don't panic</p>
<?php use \App\{Foo}; function t(Foo $f): void { $f->run(); } ?>
`,
		},
		{
			name: "double_slash_in_html",
			consumerSrc: `<?php namespace App; ?>
<p>see http://example.com</p>
<?php use \App\{Foo}; function t(Foo $f): void { $f->run(); } ?>
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLeadingBackslashGroupUseWhitespaceFixture(
				t, "App", "Foo", tc.consumerSrc)

			classSymbol := `App\Foo`
			declMarker := "class Foo"
			declLoc := leadingBackslashReferenceSiteLocation(
				t, fx.declPath, fx.declSrc, declMarker, "Foo", 1)
			declPos := leadingBackslashReferenceSiteTokenPosition(
				t, fx.declSrc, declMarker, "Foo", 1)

			const (
				hintMarker   = "function t(Foo $f): void {"
				callMarker   = "$f->run();"
				clauseMarker = `use \App\{Foo};`
			)

			t.Run("StoredUsages", func(t *testing.T) {
				usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
				require.NoError(t, err)
				got := groupUseNormalizeUsages(t, usages, fx.consumerPath)

				wantHint := groupUseExpectedUsage(
					t, tc.consumerSrc, hintMarker, "Foo", 1, classSymbol)
				wantCall := groupUseExpectedUsage(
					t, tc.consumerSrc, callMarker, "run", 1, classSymbol+"::run")
				wantClause := groupUseExpectedUsage(
					t, tc.consumerSrc, clauseMarker, "Foo", 1, classSymbol)

				groupUseAssertUsagesExact(t,
					tc.name+" Consumer stored usages", got, wantClause, wantHint, wantCall)
				assert.Len(t, got, 3,
					"%s: Consumer must have exactly the import-clause, type-hint, and call usages", tc.name)
			})

			t.Run("HandleDefinition", func(t *testing.T) {
				pos := leadingBackslashReferenceSiteTokenPosition(
					t, tc.consumerSrc, hintMarker, "Foo", 1)
				got := leadingBackslashReferenceSiteHandleDefinition(
					t, fx.ts, fx.consumerPath, pos)
				loc, ok := got.(protocol.Location)
				if !assert.True(t, ok,
					"%s: HandleDefinition = %#v, want protocol.Location", tc.name, got) {
					return
				}
				assert.Equal(t, declLoc, loc,
					"%s: definition from type hint must target Foo declaration", tc.name)
			})

			t.Run("HandleRename", func(t *testing.T) {
				got := leadingBackslashReferenceSiteHandleRename(
					t, fx.ts, fx.declPath, declPos, "Baz")
				require.NotNil(t, got,
					"%s: class rename must produce a workspace edit", tc.name)

				hintLoc := leadingBackslashReferenceSiteLocation(
					t, fx.consumerPath, tc.consumerSrc,
					hintMarker, "Foo", 1)
				clauseLoc := leadingBackslashReferenceSiteLocation(
					t, fx.consumerPath, tc.consumerSrc,
					clauseMarker, "Foo", 1)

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
