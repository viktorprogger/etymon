package server

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/fileops"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// HandleCodeAction provides code actions for the given range.
func (s *Server) HandleCodeAction(ctx *glsp.Context, params *protocol.CodeActionParams) (any, error) {
	start := time.Now()
	logger.Debug("code action requested", "uri", params.TextDocument.URI)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return []protocol.CodeAction{}, nil
	}

	s.syncPendingChanges()

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return []protocol.CodeAction{}, nil
	}

	shouldIncludeMove := false
	shouldIncludeRename := false
	if len(params.Context.Only) == 0 {
		shouldIncludeMove = true
		shouldIncludeRename = true
	} else {
		for _, kind := range params.Context.Only {
			if kind == "refactor.move" {
				shouldIncludeMove = true
			}
			if kind == "refactor.rename" {
				shouldIncludeRename = true
			}
		}
	}

	var (
		moveAction   *protocol.CodeAction
		renameAction *protocol.CodeAction
		wg           sync.WaitGroup
	)

	if shouldIncludeMove {
		wg.Add(1)
		go func() {
			defer wg.Done()
			symbol, err := idx.GetSymbolAtPosition(
				filePath,
				int(params.Range.Start.Line),
				int(params.Range.Start.Character),
			)
			if err != nil || symbol == nil {
				return
			}
			if symbol.Kind != string(analysis.SymbolKindClass) &&
				symbol.Kind != string(analysis.SymbolKindInterface) &&
				symbol.Kind != string(analysis.SymbolKindTrait) &&
				symbol.Kind != string(analysis.SymbolKindEnum) {
				return
			}
			fo := fileops.New(s.GetRootForFile(filePath), idx, s.getFileContent, s.psr4Cache)
			expected, ok := fo.ExpectedPathForClass(symbol.Name)
			if !ok {
				return
			}
			cleanActual := filepath.Clean(symbol.FilePath)
			if cleanActual != expected {
				expectedDir := filepath.Dir(expected)
				actualDir := filepath.Dir(cleanActual)
				if filepath.Base(expected) != filepath.Base(cleanActual) ||
					!(actualDir == expectedDir || strings.HasPrefix(actualDir+string(filepath.Separator), expectedDir+string(filepath.Separator))) {
					return
				}
			}
			a := protocol.CodeAction{
				Title: "Move Class",
				Kind:  &[]protocol.CodeActionKind{"refactor.move"}[0],
				Data: map[string]any{
					"uri":       params.TextDocument.URI,
					"line":      params.Range.Start.Line,
					"character": params.Range.Start.Character,
					"command":   internalMoveClassAction,
				},
			}
			moveAction = &a
		}()
	}

	if shouldIncludeRename {
		wg.Add(1)
		go func() {
			defer wg.Done()
			namespace, err := s.getNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Range.Start.Line), int(params.Range.Start.Character))
			if err != nil || namespace == "" {
				return
			}
			a := protocol.CodeAction{
				Title: "Rename Namespace",
				Kind:  &[]protocol.CodeActionKind{"refactor.rename"}[0],
				Data: map[string]any{
					"uri":       params.TextDocument.URI,
					"line":      params.Range.Start.Line,
					"character": params.Range.Start.Character,
					"command":   internalRenameNamespaceAction,
					"namespace": namespace,
				},
			}
			renameAction = &a
		}()
	}

	wg.Wait()

	var actions []protocol.CodeAction
	if moveAction != nil {
		actions = append(actions, *moveAction)
	}
	if renameAction != nil {
		actions = append(actions, *renameAction)
	}

	logger.Debug("code action done", "uri", params.TextDocument.URI, "count", len(actions), "durationMs", time.Since(start).Milliseconds())
	return actions, nil
}

// HandleResolveCodeAction resolves additional information for a code action.
func (s *Server) HandleResolveCodeAction(ctx *glsp.Context, params *protocol.CodeAction) (*protocol.CodeAction, error) {
	start := time.Now()
	logger.Debug("code action resolve requested")

	if params.Data == nil {
		return params, nil
	}

	data, ok := params.Data.(map[string]any)
	if !ok {
		return params, nil
	}

	command, hasCommand := data["command"].(string)
	if !hasCommand {
		return params, nil
	}

	var result *protocol.CodeAction
	switch command {
	case internalMoveClassAction:
		result = &protocol.CodeAction{
			Title: "Move Class",
			Kind:  params.Kind,
			Command: &protocol.Command{
				Title:   "Move Class",
				Command: MoveClassClientCommand,
			},
		}
	case internalRenameNamespaceAction:
		result = &protocol.CodeAction{
			Title: "Rename Namespace",
			Kind:  params.Kind,
			Command: &protocol.Command{
				Title:   "Rename Namespace",
				Command: RenameNamespaceClientCommand,
			},
		}
	default:
		result = params
	}
	logger.Debug("code action resolve done", "command", command, "durationMs", time.Since(start).Milliseconds())
	return result, nil
}
