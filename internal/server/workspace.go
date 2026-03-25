package server

import (
	"fmt"
	"os"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/fileops"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func (s *Server) HandleWillRenameFiles(ctx *glsp.Context, params *protocol.RenameFilesParams) (*protocol.WorkspaceEdit, error) {
	logger.Info("workspace/willRenameFiles called", "fileCount", len(params.Files))

	if params == nil {
		return nil, fmt.Errorf("params cannot be nil")
	}

	if len(params.Files) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	var allDocumentChanges []any
	processedFiles := make(map[string]bool)

	for _, fileOp := range params.Files {
		oldURI := string(fileOp.OldURI)
		newURI := string(fileOp.NewURI)

		if oldURI == "" || newURI == "" {
			logger.Warn("skipping file operation with empty URI", "old", oldURI, "new", newURI)
			continue
		}

		if processedFiles[oldURI] {
			continue
		}
		processedFiles[oldURI] = true

		oldPath, err := util.URIToPath(fileOp.OldURI)
		if err != nil {
			logger.Error("failed to parse old URI", "uri", fileOp.OldURI, "error", err)
			continue
		}

		newPath, err := util.URIToPath(fileOp.NewURI)
		if err != nil {
			logger.Error("failed to parse new URI", "uri", fileOp.NewURI, "error", err)
			continue
		}

		logger.Debug("processing rename", "old", oldPath, "new", newPath)

		if _, err := os.Stat(oldPath); os.IsNotExist(err) {
			logger.Warn("old file does not exist", "path", oldPath)
			continue
		}

		info, err := os.Stat(oldPath)
		if err != nil {
			logger.Error("failed to stat file", "path", oldPath, "error", err)
			continue
		}

		isDir := info.IsDir()
		logger.Debug("rename operation", "path", oldPath, "isDirectory", isDir)

		idx := s.GetIndexerForFile(oldPath)
		if idx == nil {
			logger.Error("indexer not initialized for file", "path", oldPath)
			continue
		}

		fileOps := fileops.New(s.config.RootPath, idx, s.getFileContent, s.psr4Cache)

		var edit *protocol.WorkspaceEdit
		if isDir {
			edit, err = fileOps.HandleFolderRename(oldPath, newPath)
		} else {
			edit, err = fileOps.HandleFileRename(oldPath, newPath)
		}

		if err != nil {
			logger.Error("failed to handle rename", "path", oldPath, "error", err)
			continue
		}

		if edit != nil && len(edit.DocumentChanges) > 0 {
			allDocumentChanges = append(allDocumentChanges, edit.DocumentChanges...)
		}
	}

	// Filter to only include TextDocumentEdit (no resource operations)
	// Resource operations would cause recursive rename events
	var filtered []any
	for _, dc := range allDocumentChanges {
		switch dc.(type) {
		case protocol.TextDocumentEdit:
			filtered = append(filtered, dc)
		default:
			continue
		}
	}

	result := &protocol.WorkspaceEdit{DocumentChanges: filtered}
	logger.Info("returning workspace edit", "documentChanges", len(result.DocumentChanges))

	return result, nil
}

func (s *Server) HandleDidRenameFiles(ctx *glsp.Context, params *protocol.RenameFilesParams) error {
	logger.Info("workspace/didRenameFiles called", "fileCount", len(params.Files))

	if params == nil {
		return fmt.Errorf("params cannot be nil")
	}

	var reindexErrors []error

	for _, fileOp := range params.Files {
		oldURI := string(fileOp.OldURI)
		newURI := string(fileOp.NewURI)

		if oldURI == "" || newURI == "" {
			logger.Warn("skipping file operation with empty URI", "old", oldURI, "new", newURI)
			continue
		}

		newPath, err := util.URIToPath(fileOp.NewURI)
		if err != nil {
			logger.Error("failed to convert new URI to path", "error", err)
			continue
		}

		if !isPathWithinWorkspace(newPath, s.config.RootPath) {
			logger.Warn("new path is outside workspace", "path", newPath)
			continue
		}

		info, err := os.Stat(newPath)
		if err != nil {
			logger.Error("failed to stat new path", "path", newPath, "error", err)
			continue
		}

		if info.IsDir() {
			logger.Debug("reindexing directory", "path", newPath)
			if err := s.reindexDirectory(newPath); err != nil {
				logger.Error("failed to reindex directory", "path", newPath, "error", err)
				reindexErrors = append(reindexErrors, err)
			}
		} else {
			logger.Debug("reindexing file", "path", newPath)
			idx := s.GetIndexerForFile(newPath)
			if idx == nil {
				logger.Warn("no indexer for file", "path", newPath)
				continue
			}
			if err := idx.ReindexFile(newPath); err != nil {
				logger.Error("failed to reindex file", "path", newPath, "error", err)
				reindexErrors = append(reindexErrors, err)
			}
		}
	}

	if len(reindexErrors) > 0 {
		logger.Warn("some files failed to reindex", "errorCount", len(reindexErrors))
	}

	return nil
}

func (s *Server) reindexDirectory(dirPath string) error {
	return s.walkAndReindex(dirPath)
}

func (s *Server) walkAndReindex(dirPath string) error {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		fullPath := dirPath + string(os.PathSeparator) + entry.Name()

		if entry.IsDir() {
			if shouldSkipDirectory(entry.Name()) {
				continue
			}
			if err := s.walkAndReindex(fullPath); err != nil {
				logger.Error("failed to walk directory", "path", fullPath, "error", err)
			}
		} else if entry.Name()[len(entry.Name())-4:] == ".php" {
			idx := s.GetIndexerForFile(fullPath)
			if idx == nil {
				logger.Warn("no indexer for file", "path", fullPath)
				continue
			}
			if err := idx.ReindexFile(fullPath); err != nil {
				logger.Error("failed to reindex file", "path", fullPath, "error", err)
			}
		}
	}

	return nil
}

func shouldSkipDirectory(name string) bool {
	skipDirs := []string{"vendor", ".git", ".idea", ".vscode", "node_modules"}
	for _, skip := range skipDirs {
		if name == skip {
			return true
		}
	}
	return false
}

func isPathWithinWorkspace(path, workspaceRoot string) bool {
	if workspaceRoot == "" {
		return false
	}
	// Simple prefix check - could be improved with filepath.Rel
	return len(path) >= len(workspaceRoot) && path[:len(workspaceRoot)] == workspaceRoot
}
