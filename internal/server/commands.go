package server

import (
	"fmt"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/logger"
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

	progressToken := "php-etymon-reindex"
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

func (s *Server) executeGetMoveClassInfo(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("get move class info requested")

	// TODO: Implement get move class info
	// This should return information about:
	// 1. Current class location
	// 2. Possible target locations based on PSR-4
	// 3. Impact analysis (number of references, etc.)

	logger.Warn("get move class info not yet implemented")
	return map[string]any{"status": "not_implemented"}, nil
}

func (s *Server) executeMoveClass(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("move class requested")

	// TODO: Implement move class
	// This should:
	// 1. Validate the move is PSR-4 compliant
	// 2. Update the class file location
	// 3. Update namespace in the file
	// 4. Update all references across the codebase
	// 5. Return workspace edit for the client to apply

	logger.Warn("move class not yet implemented")
	return map[string]any{"status": "not_implemented"}, nil
}

func (s *Server) executeRenameNamespace(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	logger.Debug("rename namespace requested")

	// TODO: Implement rename namespace
	// This should:
	// 1. Find all files in the namespace
	// 2. Update namespace declarations
	// 3. Update all use statements
	// 4. Update all references
	// 5. Return workspace edit for the client to apply

	logger.Warn("rename namespace not yet implemented")
	return map[string]any{"status": "not_implemented"}, nil
}
