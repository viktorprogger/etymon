package server

import (
	"fmt"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/internal/logger"
)

func (s *Server) HandleInitialize(ctx *glsp.Context, params *protocol.InitializeParams) (any, error) {
	logger.Info("initializing PHP LSP server", "workspace", params.RootURI)

	rootPath, err := getRootPath(params)
	if err != nil {
		return nil, fmt.Errorf("failed to get root path: %w", err)
	}

	s.config.RootPath = rootPath
	s.SetContext(ctx)

	progressToken := "php-lsp-index"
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
		ExecuteCommandProvider: &protocol.ExecuteCommandOptions{
			Commands: []string{ReindexCommand, GetMoveClassInfoCommand, MoveClassCommand, RenameNamespaceCommand},
		},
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
	logger.Info("PHP LSP server initialized")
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
		uriStr := string(*params.RootURI)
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
