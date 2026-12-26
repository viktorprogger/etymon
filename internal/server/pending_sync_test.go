package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// Fixture for the on-demand reference/code-lens flush tests.
//
// Each version of Use.php places its single `new Target()` usage on a distinct 1-based line so
// stale index/disk positions can never be confused with the open buffer position:
//
//	initial disk (indexed first): usage on 1-based line 6 (LSP line 5)
//	didOpen buffer:               usage on 1-based line 3 (LSP line 2)
//	didChange buffer (latest):    usage on 1-based line 5 (LSP line 4)
//	console disk edit:            usage on 1-based line 8 (LSP line 7)
const pendingSyncDefContent = "<?php\nnamespace App;\nclass Target {}\n"

const pendingSyncInitialUse = "<?php\n" +
	"namespace App;\n" +
	"\n" +
	"class User {\n" +
	"    public function go(): void {\n" +
	"        $x = new Target();\n" +
	"    }\n" +
	"}\n"

const pendingSyncOpenUse = "<?php\n" +
	"namespace App;\n" +
	"class User { public function go(): void { $x = new Target(); } }\n"

const pendingSyncEditedUse = "<?php\n" +
	"namespace App;\n" +
	"\n" +
	"class User {\n" +
	"    public function go(): void { $x = new Target(); }\n" +
	"}\n"

const pendingSyncConsoleUse = "<?php\n" +
	"namespace App;\n" +
	"\n" +
	"class User {\n" +
	"    public function first(): void {\n" +
	"    }\n" +
	"\n" +
	"    public function go(): void { $x = new Target(); }\n" +
	"}\n"

type pendingSyncFixture struct {
	root    string
	defPath string
	usePath string
}

// writePendingSyncFixture writes Def.php (class Target) and Use.php (a single `new Target()`
// usage) into a fresh temp workspace before any server is created.
func writePendingSyncFixture(t *testing.T) pendingSyncFixture {
	t.Helper()
	root := t.TempDir()
	defPath := filepath.Join(root, "Def.php")
	usePath := filepath.Join(root, "Use.php")
	writeFile(t, defPath, pendingSyncDefContent)
	writeFile(t, usePath, pendingSyncInitialUse)
	return pendingSyncFixture{root: root, defPath: defPath, usePath: usePath}
}

// targetUsageRange returns the LSP (0-based) range of the `Target` identifier in the first
// `new Target()` usage found in src.
func targetUsageRange(t *testing.T, src string) protocol.Range {
	t.Helper()
	for i, line := range strings.Split(src, "\n") {
		idx := strings.Index(line, "new Target()")
		if idx < 0 {
			continue
		}
		col := idx + len("new ")
		return protocol.Range{
			Start: protocol.Position{Line: uint32(i), Character: uint32(col)},                 //nolint:gosec // test fixture line numbers
			End:   protocol.Position{Line: uint32(i), Character: uint32(col + len("Target"))}, //nolint:gosec // test fixture line numbers
		}
	}
	t.Fatalf("fixture %q contains no `new Target()` usage:\n%s", src, src)
	return protocol.Range{}
}

// freezeChangeThrottle swaps the server's debounce throttle for one that cannot fire during the
// request under test, and cancels any flush already scheduled by the default throttle.
func freezeChangeThrottle(ts *TestServer) {
	ts.changeThrottle.Stop()
	ts.changeThrottle = newChangeThrottle(5*time.Second, ts.flushChangedFiles)
}

// openAndEditUseFile reproduces the reported scenario: the usage file is opened in the editor,
// changed twice through LSP, and then overwritten externally on disk (console edit).
func openAndEditUseFile(t *testing.T, ts *TestServer, usePath string) protocol.DocumentUri {
	t.Helper()
	uri := util.PathToURI(usePath)

	require.NoError(t, ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        uri,
			LanguageID: "php",
			Version:    1,
			Text:       pendingSyncOpenUse,
		},
	}))
	require.NoError(t, ts.HandleDidChange(nil, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			Version:                2,
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: pendingSyncEditedUse},
		},
	}))

	// External console edit of the same file while the editor buffer remains open.
	writeFile(t, usePath, pendingSyncConsoleUse)
	return uri
}

// waitForInitialTargetUsage waits until the initial scan has indexed `App\Target` from Def.php
// and its usage from Use.php at the fixture's initial (pre-change) position.
func waitForInitialTargetUsage(t *testing.T, ts *TestServer, fx pendingSyncFixture) {
	t.Helper()

	idx := waitForInitialSymbol(t, ts, fx.defPath, `App\Target`)
	initialRange := targetUsageRange(t, pendingSyncInitialUse)

	waitForWatchCondition(t, "initial App\\Target usage from Use.php to be indexed", func() bool {
		_ = idx.Flush()
		refs, err := idx.FindReferences(`App\Target`)
		if err != nil || len(refs) != 1 {
			return false
		}
		return refs[0].FilePath == fx.usePath &&
			refs[0].Line == int(initialRange.Start.Line)+1 &&
			refs[0].Col == int(initialRange.Start.Character)
	})
}

// usageCodeLens returns the single usage-count lens from lenses.
func usageCodeLens(t *testing.T, lenses []protocol.CodeLens) protocol.CodeLens {
	t.Helper()
	for _, l := range lenses {
		if l.Command == nil {
			continue
		}
		if strings.HasSuffix(l.Command.Title, " usage") || strings.HasSuffix(l.Command.Title, " usages") {
			return l
		}
	}
	t.Fatalf("no usage code lens found in %+v", lenses)
	return protocol.CodeLens{}
}

// codeLensLocations extracts the []protocol.Location payload carried by a usage lens.
func codeLensLocations(t *testing.T, lens protocol.CodeLens) []protocol.Location {
	t.Helper()
	require.NotNil(t, lens.Command, "usage lens must carry a command")
	require.Len(t, lens.Command.Arguments, 3, "usage lens command must carry [uri, position, locations]")
	locs, ok := lens.Command.Arguments[2].([]protocol.Location)
	require.True(t, ok, "usage lens argument[2] must be []protocol.Location, got %T", lens.Command.Arguments[2])
	return locs
}

// usageLensTitle formats the usage count exactly as the code lens builder does.
func usageLensTitle(count int) string {
	if count == 1 {
		return "1 usage"
	}
	return fmt.Sprintf("%d usages", count)
}

// TestReferences_FlushesPendingDocumentChanges pins the contract that an on-demand references
// request observes pending LSP document changes (the open buffer being canonical over disk)
// without waiting for the change throttle's debounce timer.
func TestReferences_FlushesPendingDocumentChanges(t *testing.T) {
	fx := writePendingSyncFixture(t)

	ts := initializeWatchTestServer(t, fx.root)
	waitForInitialTargetUsage(t, ts, fx)

	initialRange := targetUsageRange(t, pendingSyncInitialUse)
	openRange := targetUsageRange(t, pendingSyncEditedUse)
	consoleRange := targetUsageRange(t, pendingSyncConsoleUse)
	require.NotEqual(t, initialRange.Start.Line, openRange.Start.Line,
		"fixture bug: didChange buffer must move the usage off the initially indexed line")
	require.NotEqual(t, consoleRange.Start.Line, openRange.Start.Line,
		"fixture bug: console disk edit must move the usage off the open buffer line")

	// Deterministic: no debounce flush can fire while the request below runs.
	freezeChangeThrottle(ts)
	useURI := openAndEditUseFile(t, ts, fx.usePath)

	// Ask immediately, without waiting for any debounce/reindex.
	locs, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.defPath)},
			Position:     protocol.Position{Line: 2, Character: 6}, // `Target` in `class Target {}`
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: false},
	})
	require.NoError(t, err)

	useLocs := make([]protocol.Location, 0, len(locs))
	for _, loc := range locs {
		if loc.URI == useURI {
			useLocs = append(useLocs, loc)
		}
	}

	require.Len(t, useLocs, 1,
		"expected exactly one App\\Target reference in the open usage file, got locations %+v", locs)
	assert.Equal(t, openRange, useLocs[0].Range,
		"references must report the open editor buffer's latest usage range (LSP line %d), not the stale indexed (line %d) or console disk (line %d) positions; got %+v",
		openRange.Start.Line, initialRange.Start.Line, consoleRange.Start.Line, useLocs[0])
	assert.NotEqual(t, initialRange.Start.Line, useLocs[0].Range.Start.Line,
		"stale initially indexed usage line must not be reported")
	assert.NotEqual(t, consoleRange.Start.Line, useLocs[0].Range.Start.Line,
		"console disk usage line must not override the open editor buffer")
}

// TestCodeLens_FlushesPendingChangesAndInvalidatesStaleCache pins the contract that an on-demand
// code lens request observes pending LSP document changes and does not serve a code lens cached
// before those changes, without waiting for the change throttle's debounce timer.
func TestCodeLens_FlushesPendingChangesAndInvalidatesStaleCache(t *testing.T) {
	fx := writePendingSyncFixture(t)

	ts := initializeWatchTestServer(t, fx.root)
	waitForInitialTargetUsage(t, ts, fx)

	initialRange := targetUsageRange(t, pendingSyncInitialUse)
	openRange := targetUsageRange(t, pendingSyncEditedUse)
	consoleRange := targetUsageRange(t, pendingSyncConsoleUse)
	require.NotEqual(t, initialRange.Start.Line, openRange.Start.Line,
		"fixture bug: didChange buffer must move the usage off the initially indexed line")
	require.NotEqual(t, consoleRange.Start.Line, openRange.Start.Line,
		"fixture bug: console disk edit must move the usage off the open buffer line")

	defURI := util.PathToURI(fx.defPath)
	lensParams := &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: defURI},
	}

	// Populate the code lens cache with the pre-change usage location.
	initialLenses, err := ts.HandleCodeLens(nil, lensParams)
	require.NoError(t, err)
	initialLens := usageCodeLens(t, initialLenses)
	initialLocs := codeLensLocations(t, initialLens)
	require.Len(t, initialLocs, 1, "expected one initial usage location, got %+v", initialLocs)
	require.Equal(t, initialRange, initialLocs[0].Range,
		"initial code lens must report the initially indexed usage range")
	assert.Equal(t, usageLensTitle(len(initialLocs)), initialLens.Command.Title,
		"initial lens title must match the number of reported locations")
	if cached, ok := ts.codeLensCache.get(fx.defPath); !ok || len(cached) == 0 {
		t.Fatalf("expected the code lens for %s to be cached after the first request", fx.defPath)
	}

	// Deterministic: no debounce flush can fire while the request below runs.
	freezeChangeThrottle(ts)
	useURI := openAndEditUseFile(t, ts, fx.usePath)

	// Ask again immediately, without waiting for any debounce/reindex.
	lenses, err := ts.HandleCodeLens(nil, lensParams)
	require.NoError(t, err)
	lens := usageCodeLens(t, lenses)
	locs := codeLensLocations(t, lens)

	require.Len(t, locs, 1, "expected one App\\Target usage in the code lens, got %+v", locs)
	assert.Equal(t, usageLensTitle(len(locs)), lens.Command.Title,
		"lens title count must match the number of reported usage locations")
	assert.Equal(t, useURI, locs[0].URI, "usage lens must point at the open usage file")
	assert.Equal(t, openRange, locs[0].Range,
		"code lens must report the open editor buffer's latest usage range (LSP line %d), not the stale cached (line %d) or console disk (line %d) positions; got %+v",
		openRange.Start.Line, initialRange.Start.Line, consoleRange.Start.Line, locs[0])
	assert.NotEqual(t, initialRange.Start.Line, locs[0].Range.Start.Line,
		"stale cached/initial usage line must not remain in the code lens")
	assert.NotEqual(t, consoleRange.Start.Line, locs[0].Range.Start.Line,
		"console disk usage line must not override the open editor buffer")
}

// TestRename_WaitsForPendingDependentChanges pins the contract that an on-demand rename waits for
// dependent files enqueued by the flushed change batch, so FindReferences never reads the index
// while a dependent file with unsaved editor changes is still being reconciled.
func TestRename_WaitsForPendingDependentChanges(t *testing.T) {
	fx := writePendingSyncFixture(t)

	ts := initializeWatchTestServer(t, fx.root)
	waitForInitialTargetUsage(t, ts, fx)

	initialRange := targetUsageRange(t, pendingSyncInitialUse)
	openRange := targetUsageRange(t, pendingSyncEditedUse)
	consoleRange := targetUsageRange(t, pendingSyncConsoleUse)
	require.NotEqual(t, initialRange.Start.Line, openRange.Start.Line,
		"fixture bug: didChange buffer must move the usage off the initially indexed line")
	require.NotEqual(t, consoleRange.Start.Line, openRange.Start.Line,
		"fixture bug: console disk edit must move the usage off the open buffer line")

	// Deterministic: no debounce flush can fire while the request below runs.
	freezeChangeThrottle(ts)
	openAndEditUseFile(t, ts, fx.usePath)

	// Ask immediately, without waiting for any debounce/reindex.
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(fx.defPath)},
			Position:     protocol.Position{Line: 2, Character: 6}, // `Target` in `class Target {}`
		},
		NewName: "Renamed",
	})
	require.NoError(t, err)

	useEdits := collectRenameEdits(t, edit)[fx.usePath]
	require.Len(t, useEdits, 1,
		"expected exactly one rename edit in the open usage file, got %+v", useEdits)
	assert.Equal(t, openRange, useEdits[0].Range,
		"rename must see the open editor buffer's latest usage range (LSP line %d), not the stale indexed (line %d) or console disk (line %d) positions; got %+v",
		openRange.Start.Line, initialRange.Start.Line, consoleRange.Start.Line, useEdits[0])
	assert.Equal(t, "Renamed", useEdits[0].NewText)
}
