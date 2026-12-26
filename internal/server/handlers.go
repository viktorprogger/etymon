package server

import (
	"fmt"
	"path/filepath"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func (s *Server) HandleInitialize(ctx *glsp.Context, params *protocol.InitializeParams) (any, error) {
	logger.Info("initializing PHP Etymon server", "workspace", params.RootURI)

	disableExecuteCommandProvider := false

	if params.InitializationOptions != nil {
		if initOpts, ok := params.InitializationOptions.(map[string]interface{}); ok {
			if v, ok := initOpts["disableExecuteCommandProvider"].(bool); ok {
				disableExecuteCommandProvider = v
			}
			if dbPath, ok := initOpts["dbPath"].(string); ok && dbPath != "" {
				s.config.DBPath = dbPath
			}
			if mode, ok := initOpts["multiRootMode"].(string); ok && mode != "" {
				s.config.MultiRootMode = mode
			}
		}
	}

	if len(params.WorkspaceFolders) > 0 {
		roots := make([]string, 0, len(params.WorkspaceFolders))
		for _, folder := range params.WorkspaceFolders {
			path, err := util.URIToPath(folder.URI)
			if err != nil {
				logger.Warn("failed to convert workspace folder URI to path", "uri", folder.URI, "error", err)
				continue
			}
			roots = append(roots, path)
		}
		if len(roots) > 0 {
			s.config.WorkspaceRoots = roots
			s.config.RootPath = roots[0]
			logger.Info("workspace roots set from workspaceFolders", "roots", roots)
		}
	}

	if s.config.RootPath == "" {
		rootPath, err := getRootPath(params)
		if err != nil {
			return nil, fmt.Errorf("failed to get root path: %w", err)
		}
		s.config.RootPath = rootPath
		if len(s.config.WorkspaceRoots) == 0 {
			s.config.WorkspaceRoots = []string{rootPath}
		}
	}

	logger.Info("workspace configured", "rootPath", s.config.RootPath, "roots", s.config.WorkspaceRoots)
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
			WorkspaceFolders: &protocol.WorkspaceFoldersServerCapabilities{
				Supported:           BoolPtr(true),
				ChangeNotifications: &protocol.BoolOrString{Value: true},
			},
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

func (s *Server) HandleDidChangeWorkspaceFolders(ctx *glsp.Context, params *protocol.DidChangeWorkspaceFoldersParams) error {
	if params == nil {
		return nil
	}

	mgr := s.GetIndexerManager()

	removedPaths := make([]string, 0, len(params.Event.Removed))
	for _, folder := range params.Event.Removed {
		path, err := util.URIToPath(folder.URI)
		if err != nil {
			logger.Warn("failed to convert removed folder URI", "uri", folder.URI, "error", err)
			continue
		}
		removedPaths = append(removedPaths, path)
	}

	if len(removedPaths) > 0 {
		var currentRoots []string
		if mgr != nil {
			currentRoots = mgr.GetRoots()
		} else if s.config != nil {
			currentRoots = s.config.WorkspaceRoots
		}
		// Only documents that were under a removed root and are not covered by
		// any remaining root lose their diagnostics; tracking is preserved so the
		// still-open document keeps managing later didChange/didClose events.
		s.clearDocumentDiagnosticsForRemovedRoots(ctx, removedPaths, workspaceRootsExcluding(currentRoots, removedPaths))
	}

	removedAny := false
	for _, path := range removedPaths {
		if mgr == nil {
			continue
		}
		s.removeWatchedRoot(path)
		s.invalidateCodeLensCacheUnderRoot(path)
		// Stop and unregister the removed root before draining queued work so
		// tasks blocked in WaitForReady are released and late work for this root
		// cannot write to its closed storage.
		mgr.RemoveRoot(path)
		removedAny = true
		logger.Info("workspace folder removed", "path", path)
	}

	if removedAny {
		// Flush pending changes (a no-op once stopping), then drain queued
		// reindex and cascade work, including work submitted while waiting.
		s.syncPendingChanges()
		if s.reindexQueue != nil {
			s.reindexQueue.Wait()
		}
	}

	if mgr == nil {
		return nil
	}

	for _, folder := range params.Event.Added {
		path, err := util.URIToPath(folder.URI)
		if err != nil {
			logger.Warn("failed to convert added folder URI", "uri", folder.URI, "error", err)
			continue
		}
		if err := mgr.AddRoot(path, s.getFileContent); err != nil {
			logger.Error("failed to add workspace folder", "path", path, "error", err)
			continue
		}
		s.addWatchedRoot(path)
		logger.Info("workspace folder added", "path", path)
	}

	return nil
}

// workspaceRootsExcluding returns roots that are not equal to any removed root,
// comparing cleaned paths so equivalent spellings match.
func workspaceRootsExcluding(roots, removed []string) []string {
	if len(roots) == 0 {
		return nil
	}
	removedSet := make(map[string]struct{}, len(removed))
	for _, root := range removed {
		if root == "" {
			continue
		}
		removedSet[filepath.Clean(root)] = struct{}{}
	}
	remaining := make([]string, 0, len(roots))
	for _, root := range roots {
		if root == "" {
			continue
		}
		if _, gone := removedSet[filepath.Clean(root)]; gone {
			continue
		}
		remaining = append(remaining, root)
	}
	return remaining
}

func getRootPath(params *protocol.InitializeParams) (string, error) {
	if params.RootPath != nil && *params.RootPath != "" {
		return *params.RootPath, nil
	}

	if params.RootURI != nil {
		uriStr := *params.RootURI
		if uriStr != "" {
			return util.URIToPath(uriStr)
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

		WorkspaceDidChangeWorkspaceFolders: s.HandleDidChangeWorkspaceFolders,

		WorkspaceWillRenameFiles: s.HandleWillRenameFiles,
		WorkspaceDidRenameFiles:  s.HandleDidRenameFiles,

		TextDocumentCodeAction:  s.HandleCodeAction,
		CodeActionResolve:       s.HandleResolveCodeAction,
		WorkspaceExecuteCommand: s.HandleExecuteCommand,
	}
}
