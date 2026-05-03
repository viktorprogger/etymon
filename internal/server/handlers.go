package server

import (
	"fmt"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/logger"
)

func (s *Server) HandleInitialize(ctx *glsp.Context, params *protocol.InitializeParams) (any, error) {
	logger.Info("initializing PHP Etymon server", "workspace", params.RootURI)

	disableExecuteCommandProvider := false

	// Debug logging for initialization options
	if params.InitializationOptions != nil {
		logger.Info("Initialization options received", "options", params.InitializationOptions)

		// Update config with initialization options
		if initOpts, ok := params.InitializationOptions.(map[string]interface{}); ok {
			if v, ok := initOpts["disableExecuteCommandProvider"].(bool); ok {
				disableExecuteCommandProvider = v
				logger.Info("Updated disableExecuteCommandProvider from initialization options", "value", v)
			}

			// Update workspace roots if provided
			if wsRoots, ok := initOpts["workspaceRoots"].([]interface{}); ok {
				roots := make([]string, 0, len(wsRoots))
				for _, root := range wsRoots {
					if rootStr, ok := root.(string); ok && rootStr != "" {
						roots = append(roots, rootStr)
					}
				}
				if len(roots) > 0 {
					s.config.WorkspaceRoots = roots
					logger.Info("Updated workspace roots from initialization options", "roots", roots)
				}
			}

			// Update DB path if provided
			if dbPath, ok := initOpts["dbPath"].(string); ok && dbPath != "" {
				s.config.DBPath = dbPath
				logger.Info("Updated DB path from initialization options", "path", dbPath)
			}

			// Update multi-root mode if provided
			if mode, ok := initOpts["multiRootMode"].(string); ok && mode != "" {
				s.config.MultiRootMode = mode
				logger.Info("Updated multi-root mode from initialization options", "mode", mode)
			}
		}
	} else {
		logger.Info("No initialization options received")
	}

	rootPath, err := getRootPath(params)
	if err != nil {
		return nil, fmt.Errorf("failed to get root path: %w", err)
	}

	logger.Info("Root path resolved", "path", rootPath)

	s.config.RootPath = rootPath
	s.SetContext(ctx)

	progressToken := "php-etymon-index" //nolint:gosec // progress token is a constant, not a credential
	progressCallback := CreateProgressCallback(ctx, progressToken)

	if err := s.InitializeIndexer(ctx, progressCallback); err != nil {
		return nil, fmt.Errorf("failed to create indexer: %w", err)
	}

	capabilities := protocol.ServerCapabilities{
		TextDocumentSync: protocol.TextDocumentSyncOptions{
			OpenClose: BoolPtr(true),
			Change:    TextDocumentSyncKindPtr(protocol.TextDocumentSyncKindIncremental),
			Save: protocol.SaveOptions{
				IncludeText: BoolPtr(true),
			},
		},
		DefinitionProvider:     true,
		ReferencesProvider:     true,
		ImplementationProvider: true,
		RenameProvider: protocol.RenameOptions{
			PrepareProvider: BoolPtr(true),
		},
		CodeLensProvider: &protocol.CodeLensOptions{},
		ExecuteCommandProvider: func() *protocol.ExecuteCommandOptions {
			if disableExecuteCommandProvider {
				return nil
			}
			return &protocol.ExecuteCommandOptions{
				Commands: []string{ReindexCommand, GetMoveClassInfoCommand, MoveClassCommand, RenameNamespaceCommand},
			}
		}(),
		CodeActionProvider: &protocol.CodeActionOptions{
			CodeActionKinds: []protocol.CodeActionKind{"refactor.move", "refactor.rename"},
			ResolveProvider: BoolPtr(true),
		},
		Workspace: &protocol.ServerCapabilitiesWorkspace{
			FileOperations: &protocol.ServerCapabilitiesWorkspaceFileOperations{
				WillRename: &protocol.FileOperationRegistrationOptions{
					Filters: []protocol.FileOperationFilter{
						{
							Scheme: StringPtr("file"),
							Pattern: protocol.FileOperationPattern{
								Glob: "**/*.php",
							},
						},
					},
				},
				DidRename: &protocol.FileOperationRegistrationOptions{
					Filters: []protocol.FileOperationFilter{
						{
							Scheme: StringPtr("file"),
							Pattern: protocol.FileOperationPattern{
								Glob: "**/*.php",
							},
						},
					},
				},
			},
		},
	}

	return protocol.InitializeResult{
		Capabilities: capabilities,
		ServerInfo: &protocol.InitializeResultServerInfo{
			Name:    s.config.ServerName,
			Version: StringPtr(s.config.ServerVersion),
		},
	}, nil
}

func (s *Server) HandleInitialized(ctx *glsp.Context, params *protocol.InitializedParams) error {
	logger.Info("PHP Etymon server initialized")
	return nil
}

func (s *Server) HandleShutdown(ctx *glsp.Context) error {
	return s.Shutdown()
}

func getRootPath(params *protocol.InitializeParams) (string, error) {
	if params.RootPath != nil && *params.RootPath != "" {
		return *params.RootPath, nil
	}

	if params.RootURI != nil {
		uriStr := *params.RootURI
		if uriStr != "" {
			path := uriStr
			if len(path) > 7 && path[:7] == "file://" {
				path = path[7:]
			}
			return path, nil
		}
	}

	return "", fmt.Errorf("no root path or root URI provided")
}

func (s *Server) CreateHandler() protocol.Handler {
	return protocol.Handler{
		Initialize:  s.HandleInitialize,
		Initialized: s.HandleInitialized,
		Shutdown:    s.HandleShutdown,

		TextDocumentDidOpen:   s.HandleDidOpen,
		TextDocumentDidChange: s.HandleDidChange,
		TextDocumentDidSave:   s.HandleDidSave,
		TextDocumentDidClose:  s.HandleDidClose,

		TextDocumentDefinition:     s.HandleDefinition,
		TextDocumentReferences:     s.HandleReferences,
		TextDocumentImplementation: s.HandleImplementation,
		TextDocumentPrepareRename:  s.HandlePrepareRename,
		TextDocumentRename:         s.HandleRename,
		TextDocumentCodeLens:       s.HandleCodeLens,

		WorkspaceWillRenameFiles: s.HandleWillRenameFiles,
		WorkspaceDidRenameFiles:  s.HandleDidRenameFiles,

		TextDocumentCodeAction:  s.HandleCodeAction,
		CodeActionResolve:       s.HandleResolveCodeAction,
		WorkspaceExecuteCommand: s.HandleExecuteCommand,
	}
}
