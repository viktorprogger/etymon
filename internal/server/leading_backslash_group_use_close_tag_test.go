package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

const leadingBackslashCloseTagDeclSrc = `<?php
namespace A;
class B {
    public function run(): void {}
}
`

type leadingBackslashCloseTagFile struct {
	relPath string
	src     string
}

type leadingBackslashCloseTagFixture struct {
	ts           *TestServer
	idx          *indexer.Indexer
	consumerPath string
}

func newLeadingBackslashCloseTagFixture(t *testing.T, consumerSrc string, decls ...leadingBackslashCloseTagFile) *leadingBackslashCloseTagFixture {
	t.Helper()

	ts := NewTestServer(t)
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")
	writeFile(t, consumerPath, consumerSrc)

	paths := make([]string, 0, len(decls)+1)
	paths = append(paths, consumerPath)
	for _, decl := range decls {
		p := filepath.Join(ts.tmpDir, filepath.FromSlash(decl.relPath))
		writeFile(t, p, decl.src)
		paths = append(paths, p)
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, paths...)

	return &leadingBackslashCloseTagFixture{
		ts:           ts,
		idx:          idx,
		consumerPath: consumerPath,
	}
}

// TestLeadingBackslashGroupUseCloseTagRecovery pins the scanner contract for a
// leading-backslash group use terminated by a PHP close tag without a
// semicolon: the `?>` must return the scanner to inline-HTML mode so a fake
// `use` inside HTML is never rewritten and the following PHP block is still
// indexed.
func TestLeadingBackslashGroupUseCloseTagRecovery(t *testing.T) {
	const consumerSrc = `<?php use \A\{B} ?>
<p>use \C\{D};</p>
<?php
function t(B $b): void { $b->run(); }`

	declSrc := leadingBackslashCloseTagDeclSrc
	fx := newLeadingBackslashCloseTagFixture(t, consumerSrc,
		leadingBackslashCloseTagFile{relPath: "A/B.php", src: declSrc})
	declPath := filepath.Join(fx.ts.tmpDir, "A", "B.php")

	t.Run("StoredUsages", func(t *testing.T) {
		usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
		require.NoError(t, err)
		got := groupUseNormalizeUsages(t, usages, fx.consumerPath)
		groupUseAssertUsagesExact(t, "Consumer stored usages", got,
			groupUseExpectedUsage(t, consumerSrc,
				`use \A\{B} ?>`, "B", 1, `A\B`),
			groupUseExpectedUsage(t, consumerSrc,
				"function t(B $b): void {", "B", 1, `A\B`),
			groupUseExpectedUsage(t, consumerSrc,
				"$b->run();", "run", 1, `A\B::run`),
		)
		assert.Len(t, got, 3, "Consumer must have exactly the import-clause, type-hint, and call usages")
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		declLoc := leadingBackslashReferenceSiteLocation(
			t, declPath, declSrc, "class B", "B", 1)
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, consumerSrc, "function t(B $b): void {", "B", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(
			t, fx.ts, fx.consumerPath, pos)
		loc, ok := got.(protocol.Location)
		if !assert.True(t, ok,
			"HandleDefinition = %#v, want protocol.Location", got) {
			return
		}
		assert.Equal(t, declLoc, loc,
			"definition from B type hint must target A/B.php class declaration")
	})

	t.Run("HandleRename", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, declSrc, "class B", "B", 1)
		got := leadingBackslashReferenceSiteHandleRename(
			t, fx.ts, declPath, declPos, "Renamed")
		require.NotNil(t, got,
			"class rename must produce a workspace edit")

		declLoc := leadingBackslashReferenceSiteLocation(
			t, declPath, declSrc, "class B", "B", 1)
		hintLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			"function t(B $b): void {", "B", 1)
		clauseLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			`use \A\{B} ?>`, "B", 1)

		want := &protocol.WorkspaceEdit{
			DocumentChanges: []any{
				leadingBackslashReferenceSiteTextDocumentEdit(declPath,
					protocol.TextEdit{Range: declLoc.Range, NewText: "Renamed"}),
				leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
					protocol.TextEdit{Range: hintLoc.Range, NewText: "Renamed"},
					protocol.TextEdit{Range: clauseLoc.Range, NewText: "Renamed"}),
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: util.PathToURI(declPath),
					NewURI: util.PathToURI(filepath.Join(
						filepath.Dir(declPath), "Renamed.php")),
				},
			},
		}
		wantNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, want)
		gotNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, got)
		if !assert.Equal(t, wantNorm, gotNorm,
			"exact rename workspace edit (declaration, type hint, group clause item, file rename)") {
			return
		}

		applyWorkspaceEditOnDisk(t, got)
		updatedBytes, err := os.ReadFile(fx.consumerPath)
		require.NoError(t, err)
		updated := string(updatedBytes)

		assert.Contains(t, updated, `use \A\{Renamed} ?>`,
			"rename must preserve the leading-backslash base use \\A\\")
		assert.Contains(t, updated, `<p>use \C\{D};</p>`,
			"inline HTML fake group use must remain byte-identical untouched")

		wantUpdated := strings.Replace(consumerSrc,
			`use \A\{B} ?>`, `use \A\{Renamed} ?>`, 1)
		wantUpdated = strings.Replace(wantUpdated,
			"function t(B $b)", "function t(Renamed $b)", 1)
		assert.Equal(t, wantUpdated, updated,
			"only declaration, type hint, and group clause item may change")
	})
}

// TestLeadingBackslashGroupUseManyCloseTagBlocks pins recovery across many
// close-tag-terminated leading-backslash group uses: each `?>` must exit PHP
// mode cleanly so every subsequent PHP block is scanned, all 17 declarations
// recover within the parser pass budget, and the final class is navigable and
// renameable without touching the intervening HTML.
func TestLeadingBackslashGroupUseManyCloseTagBlocks(t *testing.T) {
	const blockCount = 17

	var consumerBuilder strings.Builder
	consumerBuilder.WriteString("<?php\n")
	// Each HTML marker intentionally has an unclosed `/*`: if `?>` leaves the
	// scanner stuck in PHP mode, the marker starts a block comment that swallows
	// every later block. Returning to inline-HTML mode must keep all 17 readable.
	for i := 0; i < blockCount; i++ {
		fmt.Fprintf(&consumerBuilder,
			"use \\N%d\\{C%d} ?>\n<div>/* block %d</div>\n<?php\n",
			i, i, i)
	}
	consumerBuilder.WriteString("function t(C16 $c): void { $c->run(); }\n?>")
	consumerSrc := consumerBuilder.String()

	decls := make([]leadingBackslashCloseTagFile, 0, blockCount)
	for i := 0; i < blockCount; i++ {
		decls = append(decls, leadingBackslashCloseTagFile{
			relPath: fmt.Sprintf("N%d/C%d.php", i, i),
			src:     fmt.Sprintf("<?php\nnamespace N%d;\nclass C%d {\n    public function run(): void {}\n}\n", i, i),
		})
	}
	fx := newLeadingBackslashCloseTagFixture(t, consumerSrc, decls...)

	const declSrc = `<?php
namespace N16;
class C16 {
    public function run(): void {}
}
`
	declPath := filepath.Join(fx.ts.tmpDir, "N16", "C16.php")

	t.Run("StoredUsages", func(t *testing.T) {
		usages, err := fx.idx.FindUsagesByFile(fx.consumerPath)
		require.NoError(t, err)
		got := groupUseNormalizeUsages(t, usages, fx.consumerPath)
		want := []string{
			groupUseExpectedUsage(t, consumerSrc,
				"function t(C16 $c): void {", "C16", 1, `N16\C16`),
			groupUseExpectedUsage(t, consumerSrc,
				"$c->run();", "run", 1, `N16\C16::run`),
		}
		for i := 0; i < blockCount; i++ {
			want = append(want, groupUseExpectedUsage(t, consumerSrc,
				fmt.Sprintf("use \\N%d\\{C%d} ?>", i, i),
				fmt.Sprintf("C%d", i), 1,
				fmt.Sprintf(`N%d\C%d`, i, i)))
		}
		groupUseAssertUsagesExact(t, "Consumer stored usages", got, want...)
		assert.Len(t, got, blockCount+2,
			"Consumer must have exactly the import-clause, final type-hint, and call usages")
	})

	t.Run("HandleDefinition", func(t *testing.T) {
		declLoc := leadingBackslashReferenceSiteLocation(
			t, declPath, declSrc, "class C16", "C16", 1)
		pos := leadingBackslashReferenceSiteTokenPosition(
			t, consumerSrc, "function t(C16 $c): void {", "C16", 1)
		got := leadingBackslashReferenceSiteHandleDefinition(
			t, fx.ts, fx.consumerPath, pos)
		loc, ok := got.(protocol.Location)
		if !assert.True(t, ok,
			"HandleDefinition = %#v, want protocol.Location", got) {
			return
		}
		assert.Equal(t, declLoc, loc,
			"definition from C16 type hint must target N16/C16.php class declaration")
	})

	t.Run("HandleRename", func(t *testing.T) {
		declPos := leadingBackslashReferenceSiteTokenPosition(
			t, declSrc, "class C16", "C16", 1)
		got := leadingBackslashReferenceSiteHandleRename(
			t, fx.ts, declPath, declPos, "Renamed")
		require.NotNil(t, got,
			"class rename must produce a workspace edit")

		declLoc := leadingBackslashReferenceSiteLocation(
			t, declPath, declSrc, "class C16", "C16", 1)
		hintLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			"function t(C16 $c): void {", "C16", 1)
		clauseLoc := leadingBackslashReferenceSiteLocation(
			t, fx.consumerPath, consumerSrc,
			`use \N16\{C16} ?>`, "C16", 1)

		want := &protocol.WorkspaceEdit{
			DocumentChanges: []any{
				leadingBackslashReferenceSiteTextDocumentEdit(declPath,
					protocol.TextEdit{Range: declLoc.Range, NewText: "Renamed"}),
				leadingBackslashReferenceSiteTextDocumentEdit(fx.consumerPath,
					protocol.TextEdit{Range: hintLoc.Range, NewText: "Renamed"},
					protocol.TextEdit{Range: clauseLoc.Range, NewText: "Renamed"}),
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: util.PathToURI(declPath),
					NewURI: util.PathToURI(filepath.Join(
						filepath.Dir(declPath), "Renamed.php")),
				},
			},
		}
		wantNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, want)
		gotNorm := leadingBackslashReferenceSiteNormalizeWorkspaceEdit(t, got)
		if !assert.Equal(t, wantNorm, gotNorm,
			"exact rename workspace edit (declaration, type hint, last group clause item, file rename)") {
			return
		}

		applyWorkspaceEditOnDisk(t, got)
		updatedBytes, err := os.ReadFile(fx.consumerPath)
		require.NoError(t, err)
		updated := string(updatedBytes)

		for i := 0; i < blockCount; i++ {
			assert.Contains(t, updated,
				fmt.Sprintf("<div>/* block %d</div>", i),
				"HTML marker %d must remain byte-identical untouched", i)
		}
		assert.Contains(t, updated, `use \N16\{Renamed} ?>`,
			"rename must preserve the leading-backslash base use \\N16\\")

		wantUpdated := strings.Replace(consumerSrc,
			"function t(C16 $c)", "function t(Renamed $c)", 1)
		wantUpdated = strings.Replace(wantUpdated,
			`use \N16\{C16} ?>`, `use \N16\{Renamed} ?>`, 1)
		assert.Equal(t, wantUpdated, updated,
			"only the last group clause item and final type hint may change")
	})
}
