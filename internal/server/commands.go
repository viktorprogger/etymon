package server

import (
	"fmt"
	"math"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/fileops"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// HandleExecuteCommand executes a custom LSP command.
//
// Supported commands:
//   - php-etymon.internal.reindexProject: Reindex the entire project
//   - php-etymon.internal.getMoveClassInfo: Get information for moving a class
//   - php-etymon.internal.moveClass: Move a class to a new location
//   - php-etymon.internal.renameNamespace: Rename a namespace
func (s *Server) HandleExecuteCommand(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Info("execute command requested", "command", params.Command)

	s.syncPendingChanges()

	switch params.Command {
	case ReindexCommand:
		return s.executeReindexProject(ctx, params)

	case GetMoveClassInfoCommand:
		return s.executeGetMoveClassInfo(ctx, params)

	case MoveClassCommand:
		return s.executeMoveClass(ctx, params)

	case RenameNamespaceCommand:
		return s.executeRenameNamespace(ctx, params)

	default:
		logger.Warn("unknown command", "command", params.Command)
		return nil, fmt.Errorf("unknown command: %s", params.Command)
	}
}

func (s *Server) executeReindexProject(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Info("reindexing project")

	mgr := s.GetIndexerManager()
	if mgr == nil {
		return nil, fmt.Errorf("indexer manager not initialized")
	}

	progressToken := "php-etymon-reindex" //nolint:gosec // progress token is a constant, not a credential
	progressCallback := CreateProgressCallback(ctx, progressToken)

	var targetRoot string
	if len(params.Arguments) > 0 {
		if argMap, ok := params.Arguments[0].(map[string]interface{}); ok {
			if root, ok := argMap["root"].(string); ok {
				targetRoot = root
			}
		}
	}

	var err error
	if targetRoot != "" {
		logger.Info("reindexing specific root", "root", targetRoot)
		err = mgr.ReindexRoot(targetRoot, progressCallback)
	} else {
		logger.Info("reindexing all roots")
		err = mgr.ReindexAll(progressCallback)
	}

	if err != nil {
		logger.Error("reindex failed", "error", err)
		return nil, err
	}

	return map[string]any{"status": "success"}, nil
}

// parsePositionArguments validates the LSP line/character arguments of an
// executeCommand request and narrows them to uint32. NaN, infinities, negative
// values and values that do not fit in uint32 are rejected instead of being
// silently converted (e.g. uint32(-1) would become 4294967295) and used as a
// position.
func parsePositionArguments(line, ch float64) (uint32, uint32, error) {
	line32, err := narrowPositionValue(line)
	if err != nil {
		return 0, 0, err
	}
	ch32, err := narrowPositionValue(ch)
	if err != nil {
		return 0, 0, err
	}
	return line32, ch32, nil
}

func narrowPositionValue(v float64) (uint32, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > math.MaxUint32 {
		return 0, fmt.Errorf("invalid position arguments")
	}
	return uint32(v), nil
}

func (s *Server) executeGetMoveClassInfo(_ *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("get move class info requested")

	if len(params.Arguments) < 3 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, uok := params.Arguments[0].(string)
	line, lok := params.Arguments[1].(float64)
	ch, cok := params.Arguments[2].(float64)
	if !uok || !lok || !cok {
		return nil, fmt.Errorf("invalid position arguments")
	}

	line32, ch32, err := parsePositionArguments(line, ch)
	if err != nil {
		return nil, err
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}
	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	fo := fileops.New(s.GetRootForFile(filePath), idx, s.getFileContent, s.psr4Cache)
	byteLine, byteCol := newPositionConverter(s).toBytePosition(filePath, protocol.Position{
		Line:      line32,
		Character: ch32,
	})
	return fo.GetMoveClassInfo(uri, byteLine, byteCol)
}

func (s *Server) executeMoveClass(_ *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("move class requested")

	if len(params.Arguments) < 4 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, uok := params.Arguments[0].(string)
	line, lok := params.Arguments[1].(float64)
	ch, cok := params.Arguments[2].(float64)
	newNS, nsok := params.Arguments[3].(string)
	if !uok || !lok || !cok || !nsok {
		return nil, fmt.Errorf("invalid position arguments")
	}

	line32, ch32, err := parsePositionArguments(line, ch)
	if err != nil {
		return nil, err
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}
	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	fo := fileops.New(s.GetRootForFile(filePath), idx, s.getFileContent, s.psr4Cache)
	byteLine, byteCol := newPositionConverter(s).toBytePosition(filePath, protocol.Position{
		Line:      line32,
		Character: ch32,
	})
	return fo.MoveClass(uri, byteLine, byteCol, newNS)
}

func (s *Server) executeRenameNamespace(_ *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("rename namespace requested")

	if len(params.Arguments) < 4 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, uok := params.Arguments[0].(string)
	line, lok := params.Arguments[1].(float64)
	ch, cok := params.Arguments[2].(float64)
	newNS, nsok := params.Arguments[3].(string)
	if !uok || !lok || !cok || !nsok {
		return nil, fmt.Errorf("invalid position arguments")
	}

	line32, ch32, err := parsePositionArguments(line, ch)
	if err != nil {
		return nil, err
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}
	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	fo := fileops.New(s.GetRootForFile(filePath), idx, s.getFileContent, s.psr4Cache)
	byteLine, byteCol := newPositionConverter(s).toBytePosition(filePath, protocol.Position{
		Line:      line32,
		Character: ch32,
	})
	return fo.RenameNamespace(uri, byteLine, byteCol, newNS)
}
