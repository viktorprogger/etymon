package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

const (
	ws12DiagnosticTimeout = 3 * time.Second
	ws12PathologicalDim   = 18
)

func ws12OverBudgetTypeExpr() string {
	parts := make([]string, ws12PathologicalDim)
	for i := 0; i < ws12PathologicalDim; i++ {
		parts[i] = fmt.Sprintf("(A%d|B%d)", i, i)
	}
	return strings.Join(parts, "&")
}

// ws12ComplexDoc places typeExpr inside a PHPDoc @return type. prefix is inserted
// before the tag on the same line so tests can exercise non-BMP UTF-16 columns.
func ws12ComplexDoc(typeExpr, prefix string) string {
	return "<?php\nnamespace App;\nclass DiagnosticComplexDoc {\n    /** " + prefix + "@return " + typeExpr + " */\n    public function run() {}\n}\n"
}

func ws12NormalDoc() string {
	return `<?php
namespace App;
class DiagnosticNormalDoc {
    /** @return array<int, App\Foo>|null */
    public function a() {}

    /** @return (App\Foo|App\Bar)&(App\Baz|App\Qux) */
    public function b() {}

    /** @return array{foo: int} */
    public function c() {}

    /** @return */
    public function d() {}
}
`
}

func ws12ExpectedTypeRange(t *testing.T, content, typeExpr string) protocol.Range {
	t.Helper()
	require.Equal(t, 1, strings.Count(content, typeExpr),
		"fixture must contain the type expression exactly once so its span is unambiguous")
	start := strings.Index(content, typeExpr)
	require.GreaterOrEqual(t, start, 0)
	end := start + len(typeExpr)

	contentBytes := []byte(content)
	startLine, startChar := util.OffsetToLSP(contentBytes, start)
	endLine, endChar := util.OffsetToLSP(contentBytes, end)
	return protocol.Range{
		Start: protocol.Position{Line: uint32(startLine), Character: uint32(startChar)}, //nolint:gosec // fixture positions
		End:   protocol.Position{Line: uint32(endLine), Character: uint32(endChar)},     //nolint:gosec // fixture positions
	}
}

func ws12ContainsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

type ws12Publish struct {
	seq    int
	params protocol.PublishDiagnosticsParams
}

type ws12DiagnosticsCapture struct {
	mu         sync.Mutex
	seq        int
	publishes  []ws12Publish
	decodeErrs []string
}

func (c *ws12DiagnosticsCapture) context() *glsp.Context {
	return &glsp.Context{
		Notify: func(method string, params any) {
			if method != string(protocol.ServerTextDocumentPublishDiagnostics) {
				return
			}
			decoded, err := ws12DecodePublishDiagnostics(params)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.seq++
			if err != nil {
				c.decodeErrs = append(c.decodeErrs, fmt.Sprintf("publishDiagnostics #%d: %v", c.seq, err))
				return
			}
			c.publishes = append(c.publishes, ws12Publish{seq: c.seq, params: decoded})
		},
		Call: func(_ string, _ any, _ any) {},
	}
}

func ws12DecodePublishDiagnostics(params any) (protocol.PublishDiagnosticsParams, error) {
	switch value := params.(type) {
	case protocol.PublishDiagnosticsParams:
		return value, nil
	case *protocol.PublishDiagnosticsParams:
		if value == nil {
			return protocol.PublishDiagnosticsParams{}, fmt.Errorf("nil *PublishDiagnosticsParams")
		}
		return *value, nil
	}

	raw, err := json.Marshal(params)
	if err != nil {
		return protocol.PublishDiagnosticsParams{}, fmt.Errorf("marshal params %T: %w", params, err)
	}
	if string(raw) == "null" {
		return protocol.PublishDiagnosticsParams{}, fmt.Errorf("nil params")
	}
	var decoded protocol.PublishDiagnosticsParams
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return protocol.PublishDiagnosticsParams{}, fmt.Errorf("unmarshal params %T (%s): %w", params, raw, err)
	}
	return decoded, nil
}

func (c *ws12DiagnosticsCapture) mark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq
}

func (c *ws12DiagnosticsCapture) snapshot() ([]ws12Publish, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ws12Publish(nil), c.publishes...), append([]string(nil), c.decodeErrs...)
}

func (c *ws12DiagnosticsCapture) after(seq int) []ws12Publish {
	publishes, _ := c.snapshot()
	var out []ws12Publish
	for _, publish := range publishes {
		if publish.seq > seq {
			out = append(out, publish)
		}
	}
	return out
}

func (c *ws12DiagnosticsCapture) waitFor(
	t *testing.T,
	since int,
	description string,
	predicate func(protocol.PublishDiagnosticsParams) bool,
) ws12Publish {
	t.Helper()
	deadline := time.Now().Add(ws12DiagnosticTimeout)
	for {
		publishes, decodeErrs := c.snapshot()
		if len(decodeErrs) > 0 {
			t.Fatalf("malformed textDocument/publishDiagnostics notification(s): %v", decodeErrs)
		}
		for _, publish := range publishes {
			if publish.seq > since && predicate(publish.params) {
				return publish
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s; captured publishDiagnostics: %s",
				ws12DiagnosticTimeout, description, ws12SummarizePublishes(publishes))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func ws12SummarizePublishes(publishes []ws12Publish) string {
	if len(publishes) == 0 {
		return "<none>"
	}
	parts := make([]string, 0, len(publishes))
	for _, publish := range publishes {
		parts = append(parts, fmt.Sprintf("{seq=%d uri=%q diagnostics=%d}",
			publish.seq, publish.params.URI, len(publish.params.Diagnostics)))
	}
	return strings.Join(parts, ", ")
}

type ws12ServerFixture struct {
	ts      *TestServer
	ctx     *glsp.Context
	capture *ws12DiagnosticsCapture
	root    string
	path    string
	uri     protocol.DocumentUri
}

// ws12NewFixture starts a workspace with a sentinel and an openable document.
// The capture context is both passed to handlers and stored on the server so
// diagnostics publication is observable regardless of which context path is used.
func ws12NewFixture(t *testing.T) *ws12ServerFixture {
	t.Helper()

	root := t.TempDir()
	sentinelPath := filepath.Join(root, "Sentinel.php")
	writeFile(t, sentinelPath, "<?php\nnamespace App;\nclass DiagnosticSentinel {}\n")

	path := filepath.Join(root, "Document.php")
	writeFile(t, path, ws12NormalDoc())

	ts := newTestServerForRoot(t, root)
	capture := &ws12DiagnosticsCapture{}
	ctx := capture.context()
	ts.SetContext(ctx)

	rootURI := util.PathToURI(root)
	raw, err := ts.HandleInitialize(ctx, &protocol.InitializeParams{
		RootURI: &rootURI,
		WorkspaceFolders: []protocol.WorkspaceFolder{
			{URI: rootURI, Name: filepath.Base(root)},
		},
		InitializationOptions: map[string]any{
			"dbPath": filepath.Join(root, "test.db"),
		},
	})
	require.NoError(t, err)
	_, ok := raw.(protocol.InitializeResult)
	require.True(t, ok, "HandleInitialize must return protocol.InitializeResult, got %T", raw)
	t.Cleanup(func() { _ = ts.Shutdown() })

	waitForInitialSymbol(t, ts, sentinelPath, `App\DiagnosticSentinel`)

	return &ws12ServerFixture{
		ts:      ts,
		ctx:     ctx,
		capture: capture,
		root:    root,
		path:    path,
		uri:     util.PathToURI(path),
	}
}

func (fx *ws12ServerFixture) open(t *testing.T, content string, version int32) {
	t.Helper()
	require.NoError(t, fx.ts.HandleDidOpen(fx.ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        fx.uri,
			LanguageID: "php",
			Version:    version,
			Text:       content,
		},
	}))
}

func (fx *ws12ServerFixture) change(t *testing.T, content string, version int32) {
	t.Helper()
	require.NoError(t, fx.ts.HandleDidChange(fx.ctx, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: fx.uri},
			Version:                version,
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: content},
		},
	}))
}

func (fx *ws12ServerFixture) close(t *testing.T) {
	t.Helper()
	require.NoError(t, fx.ts.HandleDidClose(fx.ctx, &protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: fx.uri},
	}))
}

func ws12WaitForWarning(t *testing.T, fx *ws12ServerFixture, since int) ws12Publish {
	t.Helper()
	return fx.capture.waitFor(t, since, "Warning diagnostic for complex PHPDoc type",
		func(params protocol.PublishDiagnosticsParams) bool {
			return params.URI == fx.uri && len(params.Diagnostics) > 0
		})
}

func ws12WaitForClear(t *testing.T, fx *ws12ServerFixture, since int) ws12Publish {
	t.Helper()
	return fx.capture.waitFor(t, since, "empty diagnostics clearing the warning",
		func(params protocol.PublishDiagnosticsParams) bool {
			return params.URI == fx.uri && len(params.Diagnostics) == 0
		})
}

func ws12RequireComplexityWarning(t *testing.T, diagnostic protocol.Diagnostic, wantRange protocol.Range) {
	t.Helper()
	require.NotNil(t, diagnostic.Severity, "diagnostic severity must be set")
	assert.Equal(t, protocol.DiagnosticSeverityWarning, *diagnostic.Severity,
		"over-complex PHPDoc type diagnostic must have Warning severity")
	assert.Equal(t, wantRange, diagnostic.Range,
		"diagnostic must cover the exact UTF-16 PHPDoc type definition range")

	message := strings.ToLower(diagnostic.Message)
	assert.NotEmpty(t, diagnostic.Message, "diagnostic message must explain the conservative unknown")
	assert.True(t,
		ws12ContainsAny(message, "complex", "budget", "too large", "expensive", "expansion", "exceed"),
		"diagnostic message must explain type complexity/budget, got %q", diagnostic.Message)
	assert.True(t,
		ws12ContainsAny(message, "unknown", "conservative", "fallback", "fall back", "degrade", "approximat"),
		"diagnostic message must explain conservative unknown degradation, got %q", diagnostic.Message)
}

// TYPE-1 / #11: opening a document with an over-budget PHPDoc type must publish
// a single Warning over the exact PHPDoc type byte span converted to UTF-16 LSP
// positions, with a message explaining the conservative unknown degradation and
// without workspace-wide publication.
func TestWS12Diagnostics_DidOpenPublishesComplexTypeWarningOnExactRange(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	content := ws12ComplexDoc(typeExpr, "😀 ")
	wantRange := ws12ExpectedTypeRange(t, content, typeExpr)

	// The fixture must actually exercise UTF-16 conversion: the type starts after
	// a non-BMP emoji on the same line so UTF-16 columns differ from byte columns.
	startByte := strings.Index(content, typeExpr)
	lineStart := strings.LastIndex(content[:startByte], "\n") + 1
	byteCol := startByte - lineStart
	require.NotEqual(t, uint32(byteCol), wantRange.Start.Character, //nolint:gosec // fixture positions
		"fixture must place the type after a non-BMP prefix so UTF-16 conversion is observable")

	mark := fx.capture.mark()
	fx.open(t, content, 7)

	published := ws12WaitForWarning(t, fx, mark)
	require.Len(t, published.params.Diagnostics, 1,
		"exactly one warning is expected for the single over-budget type span, got %+v", published.params.Diagnostics)
	diagnostic := published.params.Diagnostics[0]
	ws12RequireComplexityWarning(t, diagnostic, wantRange)

	require.NotNil(t, published.params.Version, "didOpen diagnostics must carry the document version")
	assert.Equal(t, protocol.UInteger(7), *published.params.Version,
		"didOpen diagnostics version must match the opened document version")

	fx.ts.syncPendingChanges(fx.path)
	for _, notification := range fx.capture.after(mark) {
		assert.Equal(t, fx.uri, notification.params.URI,
			"diagnostics must only be published for the open document, never workspace-wide")
	}
}

// TYPE-1 / #11: didChange must republish/update the warning at the moved type
// range (and version, when supported), and a didChange that replaces the
// complex type with a normal type must clear diagnostics with an empty list.
func TestWS12Diagnostics_DidChangeUpdatesAndFixClears(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()

	firstContent := ws12ComplexDoc(typeExpr, "😀 ")
	firstRange := ws12ExpectedTypeRange(t, firstContent, typeExpr)
	openMark := fx.capture.mark()
	fx.open(t, firstContent, 1)
	firstWarning := ws12WaitForWarning(t, fx, openMark)
	require.Len(t, firstWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, firstWarning.params.Diagnostics[0], firstRange)

	secondContent := ws12ComplexDoc(typeExpr, "😀😀 ")
	secondRange := ws12ExpectedTypeRange(t, secondContent, typeExpr)
	require.NotEqual(t, firstRange, secondRange,
		"fixture must move the type span on didChange so an updated diagnostic is distinguishable")

	changeMark := fx.capture.mark()
	fx.change(t, secondContent, 2)
	secondWarning := ws12WaitForWarning(t, fx, changeMark)
	require.Len(t, secondWarning.params.Diagnostics, 1)
	ws12RequireComplexityWarning(t, secondWarning.params.Diagnostics[0], secondRange)
	require.NotNil(t, secondWarning.params.Version, "didChange diagnostics must carry the document version")
	assert.Equal(t, protocol.UInteger(2), *secondWarning.params.Version,
		"didChange diagnostics version must match the changed document version")

	fixMark := fx.capture.mark()
	fx.change(t, ws12NormalDoc(), 3)
	cleared := ws12WaitForClear(t, fx, fixMark)
	assert.Empty(t, cleared.params.Diagnostics)
	require.NotNil(t, cleared.params.Version, "didChange clear diagnostics must carry the document version")
	assert.Equal(t, protocol.UInteger(3), *cleared.params.Version,
		"clear publication version must match the changed document version")
}

// TYPE-1 / #11: closing an open document must clear its diagnostics with an
// empty diagnostics publication.
func TestWS12Diagnostics_DidCloseClearsWarning(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	content := ws12ComplexDoc(typeExpr, "😀 ")

	openMark := fx.capture.mark()
	fx.open(t, content, 1)
	_ = ws12WaitForWarning(t, fx, openMark)

	closeMark := fx.capture.mark()
	fx.close(t)
	cleared := ws12WaitForClear(t, fx, closeMark)
	assert.Empty(t, cleared.params.Diagnostics)
}

// TYPE-1 / #11: removing the workspace root containing an open document must
// clear that document's diagnostics instead of leaving a persisted warning.
func TestWS12Diagnostics_WorkspaceRootRemovalClearsWarning(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	content := ws12ComplexDoc(typeExpr, "😀 ")

	openMark := fx.capture.mark()
	fx.open(t, content, 1)
	_ = ws12WaitForWarning(t, fx, openMark)

	removeMark := fx.capture.mark()
	rootURI := util.PathToURI(fx.root)
	require.NoError(t, fx.ts.HandleDidChangeWorkspaceFolders(fx.ctx, &protocol.DidChangeWorkspaceFoldersParams{
		Event: protocol.WorkspaceFoldersChangeEvent{
			Removed: []protocol.WorkspaceFolder{
				{URI: rootURI, Name: filepath.Base(fx.root)},
			},
		},
	}))

	cleared := ws12WaitForClear(t, fx, removeMark)
	assert.Empty(t, cleared.params.Diagnostics)
}

// TYPE-1 / #11: normal types, including uncached DNF within budget and
// unsupported array-shape syntax, must not produce a complexity warning.
func TestWS12Diagnostics_NormalTypesProduceNoWarning(t *testing.T) {
	fx := ws12NewFixture(t)

	mark := fx.capture.mark()
	fx.open(t, ws12NormalDoc(), 1)
	fx.ts.syncPendingChanges(fx.path)
	fx.change(t, ws12NormalDoc()+"\n", 2)
	fx.ts.syncPendingChanges(fx.path)
	// Give any debounced/asynchronous diagnostics publication time to settle.
	time.Sleep(250 * time.Millisecond)

	for _, notification := range fx.capture.after(mark) {
		assert.Equal(t, fx.uri, notification.params.URI,
			"normal workspace files must not receive diagnostics notifications")
		assert.Empty(t, notification.params.Diagnostics,
			"normal or unsupported-but-not-over-budget PHPDoc types must not emit diagnostics")
	}
	_, decodeErrs := fx.capture.snapshot()
	assert.Empty(t, decodeErrs, "publishDiagnostics notifications must carry decodable params")
}

// TYPE-1 / #11: diagnostics publication must be safe with nil/empty LSP
// contexts, empty documents, and nil/empty workspace-folder params.
func TestWS12Diagnostics_NilAndEmptyContextSafe(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "NoContext.php")
	writeFile(t, path, ws12NormalDoc())
	ts := newTestServerForRoot(t, root)
	t.Cleanup(func() { _ = ts.Shutdown() })

	uri := util.PathToURI(path)
	typeExpr := ws12OverBudgetTypeExpr()
	complex := ws12ComplexDoc(typeExpr, "")

	var err error
	require.NotPanics(t, func() {
		err = ts.HandleDidOpen(nil, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI:        uri,
				LanguageID: "php",
				Version:    1,
				Text:       complex,
			},
		})
	})
	require.NoError(t, err)

	require.NotPanics(t, func() {
		err = ts.HandleDidChange(&glsp.Context{}, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
				Version:                2,
			},
			ContentChanges: []any{
				protocol.TextDocumentContentChangeEventWhole{Text: ws12NormalDoc()},
			},
		})
	})
	require.NoError(t, err)

	emptyURI := util.PathToURI(filepath.Join(root, "Empty.php"))
	require.NotPanics(t, func() {
		err = ts.HandleDidOpen(&glsp.Context{}, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI:        emptyURI,
				LanguageID: "php",
				Version:    1,
				Text:       "",
			},
		})
	})
	require.NoError(t, err)

	require.NotPanics(t, func() {
		err = ts.HandleDidClose(nil, &protocol.DidCloseTextDocumentParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: emptyURI},
		})
	})
	require.NoError(t, err)

	require.NotPanics(t, func() {
		err = ts.HandleDidChangeWorkspaceFolders(nil, nil)
	})
	require.NoError(t, err)

	require.NotPanics(t, func() {
		err = ts.HandleDidChangeWorkspaceFolders(nil, &protocol.DidChangeWorkspaceFoldersParams{})
	})
	require.NoError(t, err)
}
