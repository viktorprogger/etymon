package server

import (
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/internal/logger"
)

// HandleCodeAction provides code actions for the given range.
//
// TODO: Complete implementation - currently returns empty list.
// Potential code actions:
//   - Add missing use statements
//   - Fix PSR-4 violations
//   - Organize imports
//   - Extract method/variable
func (s *Server) HandleCodeAction(ctx *glsp.Context, params *protocol.CodeActionParams) (any, error) {
	logger.Debug("code action requested", "uri", params.TextDocument.URI)
	logger.Warn("code actions not yet implemented")

	// TODO: Implement code actions
	// 1. Check for PSR-4 violations and offer fix
	// 2. Check for missing use statements and offer to add them
	// 3. Check for unused imports and offer to remove them

	return []protocol.CodeAction{}, nil
}

// HandleResolveCodeAction resolves additional information for a code action.
//
// TODO: Complete implementation - currently returns action as-is.
func (s *Server) HandleResolveCodeAction(ctx *glsp.Context, params *protocol.CodeAction) (*protocol.CodeAction, error) {
	logger.Debug("code action resolve requested")
	logger.Warn("code action resolve not yet implemented")

	// TODO: Implement code action resolution
	// This is called when the client needs additional information about a code action
	// before applying it (e.g., computing the actual edits)

	return params, nil
}
