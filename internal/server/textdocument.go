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
	if params == nil {
		return nil
	}

	content := []byte(params.TextDocument.Text)
	s.docMgr.Set(params.TextDocument.URI, content)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err == nil {
		s.changeThrottle.Add(filePath)
	}

	s.handleDidOpenDiagnostics(ctx, params.TextDocument.URI, filePath, params.TextDocument.Version, content)

	return nil
}

func (s *Server) HandleDidChange(ctx *glsp.Context, params *protocol.DidChangeTextDocumentParams) error {
	if params == nil {
		return nil
	}

	logger.Debug("document changed", "uri", params.TextDocument.URI)
	content := s.docMgr.ApplyChanges(params.TextDocument.URI, params.ContentChanges)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err == nil {
		s.changeThrottle.Add(filePath)
	}

	s.handleDidChangeDiagnostics(ctx, params.TextDocument.URI, filePath, params.TextDocument.Version, content)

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

	if content, ok := s.docMgr.Get(params.TextDocument.URI); ok {
		s.handleDidSaveDiagnostics(ctx, params.TextDocument.URI, filePath, content)
	}

	s.changeThrottle.Add(filePath)
	return nil
}

func (s *Server) HandleDidClose(ctx *glsp.Context, params *protocol.DidCloseTextDocumentParams) error {
	if params == nil {
		return nil
	}

	s.docMgr.Delete(params.TextDocument.URI)
	s.handleDidCloseDiagnostics(ctx, params.TextDocument.URI)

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

	conv := newPositionConverter(s)
	line, character := conv.toBytePosition(filePath, params.Position)
	symbol, err := idx.GetSymbolAtExactPosition(filePath, line, character)
	if err != nil {
		logger.Debug("failed to get symbol at position", "error", err)
		return nil, nil
	}
	s.waitForDependentsOfSymbol(idx, symbol.Name)

	return protocol.Location{
		URI:   util.PathToURI(symbol.FilePath),
		Range: conv.storedRange(symbol.FilePath, symbol.Line, symbol.Col, symbol.EndLine, symbol.EndCol),
	}, nil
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

	conv := newPositionConverter(s)
	line, character := conv.toBytePosition(filePath, params.Position)
	symbol, err := idx.GetSymbolAtExactPosition(filePath, line, character)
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
		locations = append(locations, protocol.Location{
			URI:   util.PathToURI(ref.FilePath),
			Range: conv.storedRange(ref.FilePath, ref.Line, ref.Col, ref.EndLine, ref.EndCol),
		})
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

	conv := newPositionConverter(s)
	line, character := conv.toBytePosition(filePath, params.Position)
	symbol, err := idx.GetSymbolAtExactPosition(filePath, line, character)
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
		locations = append(locations, protocol.Location{
			URI:   util.PathToURI(impl.FilePath),
			Range: conv.storedRange(impl.FilePath, impl.Line, impl.Col, impl.EndLine, impl.EndCol),
		})
	}

	return locations, nil
}
