package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

type ws12FollowupServer struct {
	ts      *TestServer
	ctx     *glsp.Context
	capture *ws12DiagnosticsCapture
}

// ws12FollowupInitServer initializes a server with the given workspace roots.
// The roots may be nested; a sentinel file per root is indexed before return so
// initial scans are complete and root ownership is deterministic.
func ws12FollowupInitServer(t *testing.T, roots ...string) *ws12FollowupServer {
	t.Helper()
	require.NotEmpty(t, roots)

	outer := roots[0]
	ts := newTestServerForRoot(t, outer)
	capture := &ws12DiagnosticsCapture{}
	ctx := capture.context()
	ts.SetContext(ctx)

	type sentinel struct {
		path   string
		symbol string
	}
	sentinels := make([]sentinel, 0, len(roots))
	folders := make([]protocol.WorkspaceFolder, 0, len(roots))
	for i, root := range roots {
		name := fmt.Sprintf("WS12FollowupSentinel%d", i)
		path := filepath.Join(root, name+".php")
		writeFile(t, path, "<?php\nnamespace App;\nclass "+name+" {}\n")
		sentinels = append(sentinels, sentinel{path: path, symbol: "App\\" + name})
		folders = append(folders, protocol.WorkspaceFolder{URI: util.PathToURI(root), Name: filepath.Base(root)})
	}

	rootURI := util.PathToURI(outer)
	raw, err := ts.HandleInitialize(ctx, &protocol.InitializeParams{
		RootURI:          &rootURI,
		WorkspaceFolders: folders,
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(outer, "test.db"),
		},
	})
	require.NoError(t, err)
	_, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must return protocol.InitializeResult, got %T", raw)
	t.Cleanup(func() { _ = ts.Shutdown() })

	for _, s := range sentinels {
		waitForInitialSymbol(t, ts, s.path, s.symbol)
	}

	return &ws12FollowupServer{ts: ts, ctx: ctx, capture: capture}
}

func ws12FollowupOpen(t *testing.T, ts *TestServer, ctx *glsp.Context, uri protocol.DocumentUri, content string, version int32) {
	t.Helper()
	require.NoError(t, ts.HandleDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        uri,
			LanguageID: "php",
			Version:    version,
			Text:       content,
		},
	}))
}

func ws12FollowupChange(t *testing.T, ts *TestServer, ctx *glsp.Context, uri protocol.DocumentUri, content string, version int32) {
	t.Helper()
	require.NoError(t, ts.HandleDidChange(ctx, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			Version:                version,
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: content},
		},
	}))
}

func ws12FollowupClose(t *testing.T, ts *TestServer, ctx *glsp.Context, uri protocol.DocumentUri) {
	t.Helper()
	require.NoError(t, ts.HandleDidClose(ctx, &protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
	}))
}

func ws12FollowupRemoveRoot(t *testing.T, ts *TestServer, ctx *glsp.Context, root string) {
	t.Helper()
	require.NoError(t, ts.HandleDidChangeWorkspaceFolders(ctx, &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Removed: []protocol.WorkspaceFolder{
				{URI: util.PathToURI(root), Name: filepath.Base(root)},
			},
		},
	}))
}

func ws12FollowupWaitForWarning(t *testing.T, capture *ws12DiagnosticsCapture, since int, uri protocol.DocumentUri) ws12Publish {
	t.Helper()
	return capture.waitFor(t, since, "Warning diagnostic for complex PHPDoc type on "+string(uri),
		func(params protocol.PublishDiagnosticsParams) bool {
			return params.URI == uri && len(params.Diagnostics) > 0
		})
}

func ws12FollowupWaitForClear(t *testing.T, capture *ws12DiagnosticsCapture, since int, uri protocol.DocumentUri) ws12Publish {
	t.Helper()
	return capture.waitFor(t, since, "empty diagnostics clearing "+string(uri),
		func(params protocol.PublishDiagnosticsParams) bool {
			return params.URI == uri && len(params.Diagnostics) == 0
		})
}

func ws12FollowupRequireVersion(t *testing.T, publish ws12Publish, want protocol.UInteger) {
	t.Helper()
	require.NotNil(t, publish.params.Version, "diagnostics publication must carry a version")
	assert.Equal(t, want, *publish.params.Version, "diagnostics publication version must match the document version")
}

func ws12FollowupNamespaceAliasDoc() (content, typeExpr string) {
	const dims = 9
	parts := make([]string, dims)
	for i := range parts {
		parts[i] = "(A|X)"
	}
	typeExpr = strings.Join(parts, "&")
	content = "<?php\nnamespace App;\n\nuse App\\X as A;\n\nclass DiagnosticNamespaceAliasDoc {\n    /** @return " + typeExpr + " */\n    public function run() {}\n}\n"
	return content, typeExpr
}

// TYPE-1 / #11 follow-up: the complexity classifier must resolve names in the
// document's namespace and alias context. `use App\X as A;` makes A and X the
// same App\X class, so nine `(A|X)` intersections deduplicate within budget.
// A namespace-blind classifier resolves A and X separately and falsely warns
// about a 2^9-branch overflow.
func TestWS12FollowupDiagnostics_NamespaceAliasOverBudgetFalsePositiveSuppressed(t *testing.T) {
	fx := ws12NewFixture(t)
	content, _ := ws12FollowupNamespaceAliasDoc()

	mark := fx.capture.mark()
	fx.open(t, content, 1)
	fx.ts.syncPendingChanges(fx.path)
	time.Sleep(250 * time.Millisecond)

	for _, notification := range fx.capture.after(mark) {
		assert.Equal(t, fx.uri, notification.params.URI,
			"diagnostics must only be published for the open document, never workspace-wide")
		assert.Empty(t, notification.params.Diagnostics,
			"namespace/alias-resolved type is within budget and must not publish any complexity warning: %+v",
			notification.params.Diagnostics)
	}
	_, decodeErrs := fx.capture.snapshot()
	assert.Empty(t, decodeErrs, "publishDiagnostics notifications must carry decodable params")
}

// TYPE-1 / #11 follow-up: removing an outer workspace root must not clear or
// drop tracking for open documents that belong to a nested workspace root.
func TestWS12FollowupDiagnostics_RootRemovalPreservesNestedRootDocAndTracking(t *testing.T) {
	outer := t.TempDir()
	nested := filepath.Join(outer, "nested")
	srv := ws12FollowupInitServer(t, outer, nested)

	typeExpr := ws12OverBudgetTypeExpr()
	outerPath := filepath.Join(outer, "OuterDoc.php")
	nestedPath := filepath.Join(nested, "NestedDoc.php")
	outerURI := util.PathToURI(outerPath)
	nestedURI := util.PathToURI(nestedPath)
	outerContent := ws12ComplexDoc(typeExpr, "😀 ")
	nestedContent := ws12ComplexDoc(typeExpr, "😀 ")
	writeFile(t, outerPath, outerContent)
	writeFile(t, nestedPath, nestedContent)
	outerRange := ws12ExpectedTypeRange(t, outerContent, typeExpr)
	nestedRange := ws12ExpectedTypeRange(t, nestedContent, typeExpr)

	mark := srv.capture.mark()
	ws12FollowupOpen(t, srv.ts, srv.ctx, outerURI, outerContent, 1)
	outerWarning := ws12FollowupWaitForWarning(t, srv.capture, mark, outerURI)
	require.Len(t, outerWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, outerWarning.params.Diagnostics[0], outerRange)

	nestedMark := srv.capture.mark()
	ws12FollowupOpen(t, srv.ts, srv.ctx, nestedURI, nestedContent, 1)
	nestedWarning := ws12FollowupWaitForWarning(t, srv.capture, nestedMark, nestedURI)
	require.Len(t, nestedWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, nestedWarning.params.Diagnostics[0], nestedRange)

	removeMark := srv.capture.mark()
	ws12FollowupRemoveRoot(t, srv.ts, srv.ctx, outer)
	ws12FollowupWaitForClear(t, srv.capture, removeMark, outerURI)

	// Give any asynchronous publications a chance to arrive; the nested root doc
	// must not be cleared (no empty or warning notification for it).
	time.Sleep(200 * time.Millisecond)
	for _, notification := range srv.capture.after(removeMark) {
		assert.NotEqual(t, nestedURI, notification.params.URI,
			"removing the outer root must not publish any diagnostics for the nested root's doc, got %+v",
			notification.params.Diagnostics)
	}

	// The nested doc's tracking must survive the outer root removal, so a later
	// didChange republishes an updated warning at the moved range/version.
	movedContent := ws12ComplexDoc(typeExpr, "😀😀 ")
	movedRange := ws12ExpectedTypeRange(t, movedContent, typeExpr)
	require.NotEqual(t, nestedRange, movedRange)
	changeMark := srv.capture.mark()
	ws12FollowupChange(t, srv.ts, srv.ctx, nestedURI, movedContent, 2)
	updated := ws12FollowupWaitForWarning(t, srv.capture, changeMark, nestedURI)
	require.Len(t, updated.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, updated.params.Diagnostics[0], movedRange)
	ws12FollowupRequireVersion(t, updated, 2)
}

// TYPE-1 / #11 follow-up: removing a workspace root clears the open document's
// warning but must not delete its tracking; a later didChange republishes an
// updated warning and didClose still clears it.
func TestWS12FollowupDiagnostics_RemovedRootStillOpenDocTracksChanges(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	initialContent := ws12ComplexDoc(typeExpr, "😀 ")
	initialRange := ws12ExpectedTypeRange(t, initialContent, typeExpr)

	openMark := fx.capture.mark()
	fx.open(t, initialContent, 1)
	first := ws12WaitForWarning(t, fx, openMark)
	require.Len(t, first.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, first.params.Diagnostics[0], initialRange)

	removeMark := fx.capture.mark()
	ws12FollowupRemoveRoot(t, fx.ts, fx.ctx, fx.root)
	ws12WaitForClear(t, fx, removeMark)

	movedContent := ws12ComplexDoc(typeExpr, "😀😀 ")
	movedRange := ws12ExpectedTypeRange(t, movedContent, typeExpr)
	require.NotEqual(t, initialRange, movedRange)
	changeMark := fx.capture.mark()
	fx.change(t, movedContent, 2)
	updated := ws12WaitForWarning(t, fx, changeMark)
	require.Len(t, updated.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, updated.params.Diagnostics[0], movedRange)
	ws12FollowupRequireVersion(t, updated, 2)

	closeMark := fx.capture.mark()
	fx.close(t)
	cleared := ws12WaitForClear(t, fx, closeMark)
	assert.Empty(t, cleared.params.Diagnostics)
}

// TYPE-1 / #11 follow-up: a path that merely shares the removed root's string
// prefix (`root` vs `root-sibling`) is outside the removed root and must not be
// cleared.
func TestWS12FollowupDiagnostics_RootRemovalDoesNotClearSiblingPrefixDoc(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	sibling := filepath.Join(parent, "workspace-sibling")
	srv := ws12FollowupInitServer(t, root)

	typeExpr := ws12OverBudgetTypeExpr()
	rootPath := filepath.Join(root, "RootDoc.php")
	siblingPath := filepath.Join(sibling, "Doc.php")
	rootURI := util.PathToURI(rootPath)
	siblingURI := util.PathToURI(siblingPath)
	rootContent := ws12ComplexDoc(typeExpr, "😀 ")
	siblingContent := ws12ComplexDoc(typeExpr, "😀 ")
	writeFile(t, rootPath, rootContent)
	writeFile(t, siblingPath, siblingContent)
	rootRange := ws12ExpectedTypeRange(t, rootContent, typeExpr)
	siblingRange := ws12ExpectedTypeRange(t, siblingContent, typeExpr)

	mark := srv.capture.mark()
	ws12FollowupOpen(t, srv.ts, srv.ctx, rootURI, rootContent, 1)
	rootWarning := ws12FollowupWaitForWarning(t, srv.capture, mark, rootURI)
	require.Len(t, rootWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, rootWarning.params.Diagnostics[0], rootRange)

	siblingMark := srv.capture.mark()
	ws12FollowupOpen(t, srv.ts, srv.ctx, siblingURI, siblingContent, 1)
	siblingWarning := ws12FollowupWaitForWarning(t, srv.capture, siblingMark, siblingURI)
	require.Len(t, siblingWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, siblingWarning.params.Diagnostics[0], siblingRange)

	removeMark := srv.capture.mark()
	ws12FollowupRemoveRoot(t, srv.ts, srv.ctx, root)
	ws12FollowupWaitForClear(t, srv.capture, removeMark, rootURI)

	time.Sleep(200 * time.Millisecond)
	for _, notification := range srv.capture.after(removeMark) {
		assert.NotEqual(t, siblingURI, notification.params.URI,
			"sibling-prefix path is outside the removed root and must not be cleared, got %+v",
			notification.params.Diagnostics)
	}
}

// TYPE-1 / #11 follow-up: removing a root clears every open document under it.
func TestWS12FollowupDiagnostics_RootRemovalClearsAllOpenDocsInRoot(t *testing.T) {
	root := t.TempDir()
	srv := ws12FollowupInitServer(t, root)
	typeExpr := ws12OverBudgetTypeExpr()

	type doc struct {
		uri  protocol.DocumentUri
		path string
	}
	docs := []doc{
		{path: filepath.Join(root, "DocA.php"), uri: util.PathToURI(filepath.Join(root, "DocA.php"))},
		{path: filepath.Join(root, "DocB.php"), uri: util.PathToURI(filepath.Join(root, "DocB.php"))},
	}
	contents := []string{
		ws12ComplexDoc(typeExpr, "😀 "),
		ws12ComplexDoc(typeExpr, "😀😀 "),
	}

	for i, d := range docs {
		writeFile(t, d.path, contents[i])
		mark := srv.capture.mark()
		ws12FollowupOpen(t, srv.ts, srv.ctx, d.uri, contents[i], int32(i+1)) //nolint:gosec // fixture version
		warning := ws12FollowupWaitForWarning(t, srv.capture, mark, d.uri)
		require.Len(t, warning.params.Diagnostics, 1)
		wantRange := ws12ExpectedTypeRange(t, contents[i], typeExpr)
		ws12RequireComplexityWarning(t, warning.params.Diagnostics[0], wantRange)
	}

	removeMark := srv.capture.mark()
	ws12FollowupRemoveRoot(t, srv.ts, srv.ctx, root)

	for _, d := range docs {
		cleared := ws12FollowupWaitForClear(t, srv.capture, removeMark, d.uri)
		assert.Empty(t, cleared.params.Diagnostics)
	}
}

// TYPE-1 / #11 follow-up: root removal must be safe with no initialized indexer
// manager and still clear tracked open-document diagnostics.
func TestWS12FollowupDiagnostics_RootRemovalNilManagerSafeAndClears(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Doc.php")
	typeExpr := ws12OverBudgetTypeExpr()
	content := ws12ComplexDoc(typeExpr, "😀 ")
	writeFile(t, path, content)
	uri := util.PathToURI(path)
	wantRange := ws12ExpectedTypeRange(t, content, typeExpr)

	ts := newTestServerForRoot(t, root)
	capture := &ws12DiagnosticsCapture{}
	ts.SetContext(capture.context())
	t.Cleanup(func() { _ = ts.Shutdown() })
	require.Nil(t, ts.GetIndexerManager(), "fixture must not have an initialized indexer manager")

	mark := capture.mark()
	ws12FollowupOpen(t, ts, nil, uri, content, 1)
	warning := ws12FollowupWaitForWarning(t, capture, mark, uri)
	require.Len(t, warning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, warning.params.Diagnostics[0], wantRange)

	removeMark := capture.mark()
	require.NotPanics(t, func() {
		require.NoError(t, ts.HandleDidChangeWorkspaceFolders(nil, &protocol.DidChangeWorkspaceFoldersParams{
			Event: protocol.WorkspaceFoldersChangeEvent{
				Removed: []protocol.WorkspaceFolder{
					{URI: util.PathToURI(root), Name: filepath.Base(root)},
				},
			},
		}))
	})
	cleared := ws12FollowupWaitForClear(t, capture, removeMark, uri)
	assert.Empty(t, cleared.params.Diagnostics)
}

// TYPE-1 / #11 follow-up: diagnostics publications carry the current document
// version on didOpen, didChange, and didChange-clear (didClose may omit it).
func TestWS12FollowupDiagnostics_VersionPresentAcrossLifecycle(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	initialContent := ws12ComplexDoc(typeExpr, "😀 ")
	initialRange := ws12ExpectedTypeRange(t, initialContent, typeExpr)

	openMark := fx.capture.mark()
	fx.open(t, initialContent, 7)
	opened := ws12WaitForWarning(t, fx, openMark)
	require.Len(t, opened.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, opened.params.Diagnostics[0], initialRange)
	ws12FollowupRequireVersion(t, opened, 7)

	movedContent := ws12ComplexDoc(typeExpr, "😀😀 ")
	movedRange := ws12ExpectedTypeRange(t, movedContent, typeExpr)
	changeMark := fx.capture.mark()
	fx.change(t, movedContent, 8)
	changed := ws12WaitForWarning(t, fx, changeMark)
	require.Len(t, changed.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, changed.params.Diagnostics[0], movedRange)
	ws12FollowupRequireVersion(t, changed, 8)

	fixMark := fx.capture.mark()
	fx.change(t, ws12NormalDoc(), 9)
	cleared := ws12WaitForClear(t, fx, fixMark)
	assert.Empty(t, cleared.params.Diagnostics)
	ws12FollowupRequireVersion(t, cleared, 9)

	closeMark := fx.capture.mark()
	fx.close(t)
	closed := ws12WaitForClear(t, fx, closeMark)
	assert.Empty(t, closed.params.Diagnostics)
}
