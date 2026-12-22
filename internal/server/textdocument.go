package server

import (
	"fmt"
	"time"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/lsp"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func (s *Server) HandleDidOpen(ctx *glsp.Context, params *protocol.DidOpenTextDocumentParams) error {
	s.docMgr.Set(params.TextDocument.URI, []byte(params.TextDocument.Text))

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err == nil {
		s.changeThrottle.Add(filePath)
	}

	return nil
}

func (s *Server) HandleDidChange(ctx *glsp.Context, params *protocol.DidChangeTextDocumentParams) error {
	logger.Debug("document changed", "uri", params.TextDocument.URI)
	s.docMgr.ApplyChanges(params.TextDocument.URI, params.ContentChanges)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err == nil {
		s.changeThrottle.Add(filePath)
	}

	return nil
}

func (s *Server) HandleDidSave(ctx *glsp.Context, params *protocol.DidSaveTextDocumentParams) error {
	logger.Info("document saved", "uri", params.TextDocument.URI)

	// IncludeText is advertised, so saved text is authoritative even without a prior didChange.
	if params.Text != nil {
		s.docMgr.Set(params.TextDocument.URI, []byte(*params.Text))
	}

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		logger.Error("failed to convert URI to path", "uri", params.TextDocument.URI, "error", err)
		return nil
	}

	s.changeThrottle.Add(filePath)
	return nil
}

func (s *Server) HandleDidClose(ctx *glsp.Context, params *protocol.DidCloseTextDocumentParams) error {
	s.docMgr.Delete(params.TextDocument.URI)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		logger.Error("failed to convert URI to path", "uri", params.TextDocument.URI, "error", err)
		return nil
	}

	s.codeLensCache.invalidate(filePath)
	// Reconcile against disk now that the editor buffer is no longer canonical.
	s.changeThrottle.Add(filePath)
	return nil
}

func (s *Server) HandleCodeLens(ctx *glsp.Context, params *protocol.CodeLensParams) ([]protocol.CodeLens, error) {
	start := time.Now()

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	// Reconcile pending document/watcher changes before serving (or repopulating) the code lens
	// cache so a stale cached lens can never be returned.
	s.syncPendingChanges(filePath)

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	s.waitForDependentsOfFile(idx, filePath)

	content, err := s.docMgr.GetContent(params.TextDocument.URI, filePath)
	if err != nil {
		logger.Error("failed to read file for code lens", "path", filePath, "error", err)
		return nil, nil
	}

	if cached, ok := s.codeLensCache.get(filePath); ok {
		logger.Debug("code lens cache hit", "file", filePath, "count", len(cached), "durationMs", time.Since(start).Milliseconds())
		return cached, nil
	}

	result, err := lsp.BuildCodeLens(idx, filePath, content)
	if err == nil {
		s.codeLensCache.set(filePath, result)
	}
	logger.Debug("code lens built", "file", filePath, "count", len(result), "durationMs", time.Since(start).Milliseconds())
	return result, err
}

func (s *Server) HandleDefinition(ctx *glsp.Context, params *protocol.DefinitionParams) (any, error) {
	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	s.syncPendingChanges(filePath)

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := idx.GetSymbolAtExactPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		logger.Debug("failed to get symbol at position", "error", err)
		return nil, nil
	}
	s.waitForDependentsOfSymbol(idx, symbol.Name)

	location := protocol.Location{
		URI: util.PathToURI(symbol.FilePath),
		Range: protocol.Range{
			Start: protocol.Position{
				Line:      uint32(symbol.Line - 1), //nolint:gosec // LSP positions are non-negative
				Character: uint32(symbol.Col),      //nolint:gosec // LSP positions are non-negative
			},
			End: protocol.Position{
				Line:      uint32(symbol.EndLine - 1), //nolint:gosec // LSP positions are non-negative
				Character: uint32(symbol.EndCol),      //nolint:gosec // LSP positions are non-negative
			},
		},
	}

	return location, nil
}

func (s *Server) HandleReferences(ctx *glsp.Context, params *protocol.ReferenceParams) ([]protocol.Location, error) {
	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	s.syncPendingChanges(filePath)

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := idx.GetSymbolAtExactPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		logger.Debug("failed to get symbol at position", "error", err)
		return nil, nil
	}
	s.waitForDependentsOfSymbol(idx, symbol.Name)

	references, err := idx.FindAllReferences(symbol.Name)
	if err != nil {
		logger.Debug("failed to find references", "error", err)
		return nil, nil
	}

	locations := make([]protocol.Location, 0, len(references))
	for _, ref := range references {
		location := protocol.Location{
			URI: util.PathToURI(ref.FilePath),
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(ref.Line - 1), //nolint:gosec // LSP positions are non-negative
					Character: uint32(ref.Col),      //nolint:gosec // LSP positions are non-negative
				},
				End: protocol.Position{
					Line:      uint32(ref.EndLine - 1), //nolint:gosec // LSP positions are non-negative
					Character: uint32(ref.EndCol),      //nolint:gosec // LSP positions are non-negative
				},
			},
		}
		locations = append(locations, location)
	}

	return locations, nil
}

func (s *Server) HandleImplementation(ctx *glsp.Context, params *protocol.ImplementationParams) (any, error) {
	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	s.syncPendingChanges(filePath)

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := idx.GetSymbolAtExactPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		logger.Debug("failed to get symbol at position", "error", err)
		return nil, nil
	}
	s.waitForDependentsOfSymbol(idx, symbol.Name)

	implementations, err := idx.FindImplementations(symbol.Name)
	if err != nil {
		logger.Debug("failed to find implementations", "error", err)
		return nil, nil
	}

	locations := make([]protocol.Location, 0, len(implementations))
	for _, impl := range implementations {
		location := protocol.Location{
			URI: util.PathToURI(impl.FilePath),
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(impl.Line - 1), //nolint:gosec // LSP positions are non-negative
					Character: uint32(impl.Col),      //nolint:gosec // LSP positions are non-negative
				},
				End: protocol.Position{
					Line:      uint32(impl.EndLine - 1), //nolint:gosec // LSP positions are non-negative
					Character: uint32(impl.EndCol),      //nolint:gosec // LSP positions are non-negative
				},
			},
		}
		locations = append(locations, location)
	}

	return locations, nil
}
