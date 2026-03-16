package server

import (
	"path/filepath"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
)

type TestServer struct {
	*Server
	t       *testing.T
	tmpDir  string
	cleanup func()
}

func NewTestServer(t *testing.T) *TestServer {
	logger.Init()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	cfg, err := config.New(tmpDir, map[string]any{
		"dbPath": dbPath,
	})
	if err != nil {
		t.Fatalf("Failed to create config: %v", err)
	}

	srv := New(cfg)
	ctx := &glsp.Context{}
	srv.SetContext(ctx)

	return &TestServer{
		Server: srv,
		t:      t,
		tmpDir: tmpDir,
	}
}

func (ts *TestServer) InitIndexer() *indexer.Indexer {
	cfg := ts.GetConfig()

	mode := indexer.ModePerFolder
	if cfg.MultiRootMode == "shared" {
		mode = indexer.ModeShared
	}

	mgr, err := indexer.NewManager(indexer.ManagerConfig{
		Mode:              mode,
		WorkspaceRoots:    cfg.WorkspaceRoots,
		RootPath:          cfg.RootPath,
		DBPath:            cfg.DBPath,
		FileContentReader: ts.getFileContent,
	})
	if err != nil {
		ts.t.Fatalf("Failed to create indexer manager: %v", err)
	}

	ts.SetIndexerManager(mgr)
	indexers := mgr.GetAllIndexers()
	if len(indexers) == 0 {
		ts.t.Fatal("No indexers created")
	}
	return indexers[0]
}

func (ts *TestServer) StartIndexer() {
	idx := ts.GetIndexer()
	if idx == nil {
		ts.t.Fatal("Indexer not initialized")
	}

	if err := idx.Start(); err != nil {
		ts.t.Fatalf("Failed to start indexer: %v", err)
	}
}

func (ts *TestServer) TmpDir() string {
	return ts.tmpDir
}

func (ts *TestServer) OpenDocument(uri protocol.DocumentUri, content string) {
	ts.docMgr.Set(uri, []byte(content))
}

func (ts *TestServer) CloseDocument(uri protocol.DocumentUri) {
	ts.docMgr.Delete(uri)
}

func (ts *TestServer) GetDocumentContent(uri protocol.DocumentUri) (string, bool) {
	content, ok := ts.docMgr.Get(uri)
	return string(content), ok
}
