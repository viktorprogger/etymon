// Package server implements the LSP server for PHP.
//
// The server handles LSP protocol requests and coordinates between
// the indexer, storage, and analysis components to provide code
// navigation features for PHP projects.
//
// Key components:
//   - Server: Main server structure managing lifecycle and state
//   - DocumentManager: Thread-safe document state management
//   - Handlers: LSP protocol request handlers
//
// The server supports:
//   - Go to definition, find references, find implementations
//   - Symbol renaming (classes, interfaces, traits, enums)
//   - Code lens for PSR-4 violations
//   - File and folder rename operations with automatic refactoring
//
// Example usage:
//
//	cfg := config.New(rootPath, initOptions)
//	srv := server.New(cfg)
//	handler := srv.CreateHandler()
//	glspServer := glsp.NewServer(&handler, cfg.ServerName, false)
//	glspServer.RunStdio()
package server

import (
	"os"
	"sync"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/util"
)

const (
	ReindexCommand          = "php-etymon.internal.reindexProject"
	GetMoveClassInfoCommand = "php-etymon.internal.getMoveClassInfo"
	MoveClassCommand        = "php-etymon.internal.moveClass"
	RenameNamespaceCommand  = "php-etymon.internal.renameNamespace"
)

type Server struct {
	config  *config.Config
	indexer *indexer.Indexer
	docMgr  *DocumentManager
	ctx     *glsp.Context
	mu      sync.RWMutex
}

func New(cfg *config.Config) *Server {
	return &Server{
		config: cfg,
		docMgr: NewDocumentManager(),
	}
}

func (s *Server) SetContext(ctx *glsp.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
}

func (s *Server) GetContext() *glsp.Context {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ctx
}

func (s *Server) SetIndexer(idx *indexer.Indexer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexer = idx
}

func (s *Server) GetIndexer() *indexer.Indexer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.indexer
}

func (s *Server) getFileContent(filePath string) ([]byte, error) {
	uri := util.PathToURI(filePath)

	// Try to get from document manager first (open documents)
	if content, ok := s.docMgr.Get(protocol.DocumentUri(uri)); ok {
		return []byte(content), nil
	}

	// Fall back to reading from disk
	return os.ReadFile(filePath)
}

func (s *Server) GetDocumentManager() *DocumentManager {
	return s.docMgr
}

func (s *Server) GetConfig() *config.Config {
	return s.config
}

func (s *Server) Shutdown() error {
	logger.Info("shutting down server")
	if idx := s.GetIndexer(); idx != nil {
		idx.Stop()
	}
	return nil
}

func BoolPtr(b bool) *bool {
	return &b
}

func StringPtr(s string) *string {
	return &s
}

func TextDocumentSyncKindPtr(k protocol.TextDocumentSyncKind) *protocol.TextDocumentSyncKind {
	return &k
}

func UintPtr(u uint32) *uint32 {
	return &u
}

func CreateProgressCallback(ctx *glsp.Context, token string) func(current, total int, message string) {
	var beginOnce sync.Once
	var endOnce sync.Once

	return func(current, total int, message string) {
		beginOnce.Do(func() {
			ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
				Token: protocol.ProgressToken{Value: token},
				Value: protocol.WorkDoneProgressBegin{
					Kind:        "begin",
					Title:       "Indexing PHP project",
					Cancellable: BoolPtr(false),
					Message:     StringPtr("Scanning files..."),
					Percentage:  UintPtr(0),
				},
			})
		})

		percentage := uint32(0)
		if total > 0 {
			percentage = uint32((current * 100) / total)
		}
		ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
			Token: protocol.ProgressToken{Value: token},
			Value: protocol.WorkDoneProgressReport{
				Kind:       "report",
				Message:    StringPtr(message),
				Percentage: &percentage,
			},
		})

		if total <= 0 || current >= total {
			endOnce.Do(func() {
				ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
					Token: protocol.ProgressToken{Value: token},
					Value: protocol.WorkDoneProgressEnd{
						Kind:    "end",
						Message: StringPtr("Indexing completed"),
					},
				})
			})
		}
	}
}

func (s *Server) InitializeIndexer(ctx *glsp.Context, progressCallback func(int, int, string)) error {
	cfg := s.GetConfig()

	// Update config with initialization options if available
	if ctx != nil {
		// Try to get initialization options from the context
		// Note: This depends on the GLSP library implementation
		logger.Info("Checking for initialization options in context")
	}

	idxConfig := indexer.IndexerConfig{
		RootPath:                cfg.RootPath,
		WorkspaceRoots:          cfg.WorkspaceRoots,
		DBPath:                  cfg.DBPath,
		StartupProgressCallback: progressCallback,
		FileContentReader:       s.getFileContent,
	}

	idx, err := indexer.NewIndexer(idxConfig)
	if err != nil {
		return err
	}

	s.SetIndexer(idx)

	go func() {
		if err := idx.Start(); err != nil {
			logger.Error("indexer failed to start", "error", err)
		}
	}()

	return nil
}
