package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestFR7DidSaveRecomputesAndClearsDiagnostics(t *testing.T) {
	fx := ws12NewFixture(t)
	typeExpr := ws12OverBudgetTypeExpr()
	first := ws12ComplexDoc(typeExpr, "😀 ")
	openMark := fx.capture.mark()
	fx.open(t, first, 5)
	ws12WaitForWarning(t, fx, openMark)

	savedWarning := ws12ComplexDoc(typeExpr, "😀😀 ")
	saveMark := fx.capture.mark()
	text := savedWarning
	require.NoError(t, fx.ts.HandleDidSave(fx.ctx, &protocol.DidSaveTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: fx.uri},
		Text:         &text,
	}))
	warning := fx.capture.waitFor(t, saveMark, "didSave warning refresh", func(params protocol.PublishDiagnosticsParams) bool {
		return params.URI == fx.uri && len(params.Diagnostics) == 1 && params.Version != nil && *params.Version == 5
	})
	ws12RequireComplexityWarning(t, warning.params.Diagnostics[0], ws12ExpectedTypeRange(t, savedWarning, typeExpr))

	clean := ws12NormalDoc()
	clearMark := fx.capture.mark()
	text = clean
	require.NoError(t, fx.ts.HandleDidSave(fx.ctx, &protocol.DidSaveTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: fx.uri},
		Text:         &text,
	}))
	cleared := ws12WaitForClear(t, fx, clearMark)
	require.NotNil(t, cleared.params.Version)
	assert.Equal(t, protocol.UInteger(5), *cleared.params.Version)
	assert.Empty(t, cleared.params.Diagnostics)
}
