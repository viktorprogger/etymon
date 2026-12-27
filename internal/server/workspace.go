package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/fileops"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func (s *Server) HandleWillRenameFiles(ctx *glsp.Context, params *protocol.RenameFilesParams) (*protocol.WorkspaceEdit, error) {
	if params == nil {
		return nil, fmt.Errorf("params cannot be nil")
	}

	logger.Info("workspace/willRenameFiles called", "fileCount", len(params.Files))

	if len(params.Files) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	renamePaths := make([]string, 0, len(params.Files)*2)
	for _, fileOp := range params.Files {
		if oldPath, err := util.URIToPath(fileOp.OldURI); err == nil {
			renamePaths = append(renamePaths, oldPath)
		}
		if newPath, err := util.URIToPath(fileOp.NewURI); err == nil {
			renamePaths = append(renamePaths, newPath)
		}
	}
	s.syncPendingChanges(renamePaths...)

	var allDocumentChanges []any
	processedFiles := make(map[string]bool)

	for _, fileOp := range params.Files {
		oldURI := fileOp.OldURI
		newURI := fileOp.NewURI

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

		root := s.GetRootForFile(oldPath)
		fileOps := fileops.New(root, idx, s.getFileContent, s.psr4Cache)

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

// HandleDidRenameFiles feeds a rename into the same change throttle and per-file reindex
// queue that OS watcher and LSP document events use, so a bulk rename cannot reindex files
// inline or race a queued reconcile for the same path. A rename is modelled as a removal of the
// old path plus a change of the new path.
func (s *Server) HandleDidRenameFiles(ctx *glsp.Context, params *protocol.RenameFilesParams) error {
	if params == nil {
		return fmt.Errorf("params cannot be nil")
	}

	logger.Info("workspace/didRenameFiles called", "fileCount", len(params.Files))

	for _, fileOp := range params.Files {
		oldURI := fileOp.OldURI
		newURI := fileOp.NewURI

		if oldURI == "" || newURI == "" {
			logger.Warn("skipping file operation with empty URI", "old", oldURI, "new", newURI)
			continue
		}

		oldPath, err := util.URIToPath(oldURI)
		if err != nil {
			logger.Error("failed to convert old URI to path", "error", err)
			continue
		}

		newPath, err := util.URIToPath(newURI)
		if err != nil {
			logger.Error("failed to convert new URI to path", "error", err)
			continue
		}

		if s.GetIndexerForFile(oldPath) == nil && s.GetIndexerForFile(newPath) == nil {
			logger.Warn("rename is outside workspace", "old", oldPath, "new", newPath)
			continue
		}

		// The old path is reconciled first: if it is gone from disk, its stale symbols are
		// removed; if it still exists (e.g. a copy), it is reindexed from disk.
		s.enqueueChangedPath(oldPath)

		info, err := os.Stat(newPath)
		if err != nil {
			logger.Warn("failed to stat new path", "path", newPath, "error", err)
			// The path still gets reconciled: the flush decides from disk state whether it
			// must be indexed or removed.
			s.enqueueChangedPath(newPath)
			continue
		}

		if info.IsDir() {
			s.enqueueDirectoryFiles(newPath)
			continue
		}
		s.enqueueChangedPath(newPath)
	}

	return nil
}

// enqueueChangedPath schedules one path for reconciliation through the shared change
// throttle. It is the rename counterpart of a watcher or document event.
func (s *Server) enqueueChangedPath(path string) {
	if path == "" || s.changeThrottle == nil {
		return
	}
	s.changeThrottle.Add(path)
}

// enqueueDirectoryFiles schedules every PHP file below dirPath for reconciliation. Old files
// that are no longer on disk cannot be enumerated here; the OS watcher reports their removal
// when it is available.
func (s *Server) enqueueDirectoryFiles(dirPath string) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		logger.Error("failed to read renamed directory", "path", dirPath, "error", err)
		return
	}

	for _, entry := range entries {
		fullPath := filepath.Join(dirPath, entry.Name())

		if entry.IsDir() {
			if shouldSkipDirectory(entry.Name()) {
				continue
			}
			s.enqueueDirectoryFiles(fullPath)
		} else if strings.HasSuffix(entry.Name(), ".php") {
			s.enqueueChangedPath(fullPath)
		}
	}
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
	rel, err := filepath.Rel(workspaceRoot, path)
	return err == nil && !strings.HasPrefix(rel, "..")
}
