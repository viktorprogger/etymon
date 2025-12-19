package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/tliron/glsp/server"
	"github.com/viktorprogger/php-lsp-go/pkg/indexer"
	"github.com/viktorprogger/php-lsp-go/pkg/lsp"
)

const serverName = "php-lsp-go"
const reindexCommand = "php-lsp.internal.reindexProject"

var (
	indexerInstance *indexer.Indexer
	lspContext      *glsp.Context
)

func boolPtr(b bool) *bool {
	return &b
}

func stringPtr(s string) *string {
	return &s
}

func textDocumentSyncKindPtr(k protocol.TextDocumentSyncKind) *protocol.TextDocumentSyncKind {
	return &k
}

func main() {
	log.SetOutput(os.Stderr)

	handler := protocol.Handler{
		Initialize:  initialize,
		Initialized: initialized,
		Shutdown:    shutdown,

		TextDocumentDidOpen:   didOpen,
		TextDocumentDidChange: didChange,
		TextDocumentDidSave:   didSave,

		TextDocumentDefinition:     definition,
		TextDocumentReferences:     references,
		TextDocumentImplementation: implementation,
		WorkspaceExecuteCommand:    executeCommand,
		TextDocumentCodeLens: func(ctx *glsp.Context, params *protocol.CodeLensParams) ([]protocol.CodeLens, error) {
			if indexerInstance == nil {
				return nil, fmt.Errorf("indexer not initialized")
			}

			filePath, err := uriToPath(params.TextDocument.URI)
			if err != nil {
				return nil, fmt.Errorf("failed to convert URI to path: %w", err)
			}

			content, err := os.ReadFile(filePath)
			if err != nil {
				log.Printf("Failed to read file for code lens: %v", err)
				return nil, nil
			}

			return lsp.BuildCodeLens(indexerInstance, filePath, content)
		},
	}

	server := server.NewServer(&handler, serverName, false)
	if err := server.RunStdio(); err != nil {
		log.Fatal(err)
	}
}

func initialize(context *glsp.Context, params *protocol.InitializeParams) (any, error) {
	log.Printf("Initializing PHP LSP server for workspace: %v", params.RootURI)

	rootPath, err := getRootPath(params)
	if err != nil {
		return nil, fmt.Errorf("failed to get root path: %w", err)
	}

	dbPath := ""
	if params.InitializationOptions != nil {
		if m, ok := params.InitializationOptions.(map[string]any); ok {
			if v, ok := m["dbPath"].(string); ok {
				dbPath = v
			}
		} else if m, ok := params.InitializationOptions.(map[string]interface{}); ok {
			if v, ok := m["dbPath"].(string); ok {
				dbPath = v
			}
		}
	}
	if dbPath == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			cacheDir = os.TempDir()
		}
		h := sha1.Sum([]byte(rootPath))
		projectID := hex.EncodeToString(h[:])
		dbPath = filepath.Join(cacheDir, "php-lsp-go", projectID, "php-lsp.db")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create db directory: %w", err)
	}

	config := indexer.IndexerConfig{
		RootPath: rootPath,
		Workers:  4,
		DBPath:   dbPath,
	}

	var errInit error
	indexerInstance, errInit = indexer.NewIndexer(config)
	if errInit != nil {
		return nil, fmt.Errorf("failed to create indexer: %w", errInit)
	}

	go func() {
		if err := indexerInstance.Start(); err != nil {
			log.Printf("Indexer failed to start: %v", err)
		}
	}()

	capabilities := protocol.ServerCapabilities{
		TextDocumentSync: protocol.TextDocumentSyncOptions{
			OpenClose: boolPtr(true),
			Change:    textDocumentSyncKindPtr(protocol.TextDocumentSyncKindIncremental),
			Save: protocol.SaveOptions{
				IncludeText: boolPtr(true),
			},
		},
		DefinitionProvider:     true,
		ReferencesProvider:     true,
		ImplementationProvider: true,
		CodeLensProvider:       &protocol.CodeLensOptions{},
		ExecuteCommandProvider: &protocol.ExecuteCommandOptions{
			Commands: []string{reindexCommand},
		},
	}

	return protocol.InitializeResult{
		Capabilities: capabilities,
		ServerInfo: &protocol.InitializeResultServerInfo{
			Name:    serverName,
			Version: stringPtr("1.0.0"),
		},
	}, nil
}

func initialized(context *glsp.Context, params *protocol.InitializedParams) error {
	log.Println("PHP LSP server initialized")
	return nil
}

func shutdown(context *glsp.Context) error {
	log.Println("Shutting down PHP LSP server")
	if indexerInstance != nil {
		indexerInstance.Stop()
	}
	return nil
}

func didOpen(context *glsp.Context, params *protocol.DidOpenTextDocumentParams) error {
	log.Printf("Document opened: %s", params.TextDocument.URI)
	return nil
}

func didChange(context *glsp.Context, params *protocol.DidChangeTextDocumentParams) error {
	log.Printf("Document changed: %s", params.TextDocument.URI)
	return nil
}

func didSave(context *glsp.Context, params *protocol.DidSaveTextDocumentParams) error {
	log.Printf("Document saved: %s", params.TextDocument.URI)

	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		log.Printf("Failed to convert URI to path: %v", err)
		return nil
	}

	if indexerInstance != nil {
		go func() {
			if err := indexerInstance.ReindexFile(filePath); err != nil {
				log.Printf("Failed to reindex file %s: %v", filePath, err)
			}
		}()
	}

	return nil
}

func definition(context *glsp.Context, params *protocol.DefinitionParams) (any, error) {
	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		log.Printf("Failed to get symbol at position: %v", err)
		return nil, nil
	}

	location := protocol.Location{
		URI: pathToURI(symbol.FilePath),
		Range: protocol.Range{
			Start: protocol.Position{
				Line:      uint32(symbol.Line - 1),
				Character: uint32(symbol.Col),
			},
			End: protocol.Position{
				Line:      uint32(symbol.EndLine - 1),
				Character: uint32(symbol.EndCol),
			},
		},
	}

	return location, nil
}

func references(context *glsp.Context, params *protocol.ReferenceParams) ([]protocol.Location, error) {
	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		log.Printf("Failed to get symbol at position: %v", err)
		return nil, nil
	}

	references, err := indexerInstance.FindReferences(symbol.Name)
	if err != nil {
		log.Printf("Failed to find references: %v", err)
		return nil, nil
	}

	var locations []protocol.Location
	for _, ref := range references {
		location := protocol.Location{
			URI: pathToURI(ref.FilePath),
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(ref.Line - 1),
					Character: uint32(ref.Col),
				},
				End: protocol.Position{
					Line:      uint32(ref.EndLine - 1),
					Character: uint32(ref.EndCol),
				},
			},
		}
		locations = append(locations, location)
	}

	return locations, nil
}

func implementation(context *glsp.Context, params *protocol.ImplementationParams) (any, error) {
	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		log.Printf("Failed to get symbol at position: %v", err)
		return nil, nil
	}

	if symbol.Kind != "interface" {
		return nil, nil
	}

	implementations, err := indexerInstance.FindImplementations(symbol.Name)
	if err != nil {
		log.Printf("Failed to find implementations: %v", err)
		return nil, nil
	}

	var locations []protocol.Location
	for _, impl := range implementations {
		location := protocol.Location{
			URI: pathToURI(impl.FilePath),
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(impl.Line - 1),
					Character: uint32(impl.Col),
				},
				End: protocol.Position{
					Line:      uint32(impl.EndLine - 1),
					Character: uint32(impl.EndCol),
				},
			},
		}
		locations = append(locations, location)
	}

	return locations, nil
}

func getRootPath(params *protocol.InitializeParams) (string, error) {
	if params.RootURI != nil {
		return uriToPath(*params.RootURI)
	}
	if params.RootPath != nil {
		return *params.RootPath, nil
	}

	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return wd, nil
}

func uriToPath(uri string) (string, error) {
	if len(uri) >= 7 && uri[:7] == "file://" {
		return uri[7:], nil
	}
	return uri, nil
}

func pathToURI(path string) string {
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "file://" + path
		}
		path = abs
	}
	return "file://" + path
}

func executeCommand(ctx *glsp.Context, params *protocol.ExecuteCommandParams) (any, error) {
	log.Printf("Execute command: %s", params.Command)

	switch params.Command {
	case reindexCommand:
		return executeReindexCommand(ctx)
	default:
		return nil, fmt.Errorf("unknown command: %s", params.Command)
	}
}

func executeReindexCommand(ctx *glsp.Context) (any, error) {
	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	lspContext = ctx
	progressToken := "php-lsp-reindex"

	log.Println("Starting reindex command")

	ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
		Token: protocol.ProgressToken{Value: progressToken},
		Value: protocol.WorkDoneProgressBegin{
			Kind:        "begin",
			Title:       "Reindexing PHP project",
			Cancellable: boolPtr(false),
			Message:     stringPtr("Scanning files..."),
			Percentage:  uintPtr(0),
		},
	})

	go func() {
		log.Println("Reindex started")
		err := indexerInstance.ReindexAll(func(current, total int, message string) {
			percentage := uint32(0)
			if total > 0 {
				percentage = uint32((current * 100) / total)
			}
			ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
				Token: protocol.ProgressToken{Value: progressToken},
				Value: protocol.WorkDoneProgressReport{
					Kind:       "report",
					Message:    stringPtr(fmt.Sprintf("%d/%d: %s", current, total, message)),
					Percentage: &percentage,
				},
			})
		})

		var endMessage string
		if err != nil {
			endMessage = fmt.Sprintf("Reindex failed: %v", err)
			log.Printf("Reindex failed: %v", err)
		} else {
			endMessage = "Reindex completed successfully"
		}

		ctx.Notify(protocol.MethodProgress, protocol.ProgressParams{
			Token: protocol.ProgressToken{Value: progressToken},
			Value: protocol.WorkDoneProgressEnd{
				Kind:    "end",
				Message: stringPtr(endMessage),
			},
		})
		log.Println(endMessage)
	}()

	return nil, nil
}

func uintPtr(v uint32) *uint32 {
	return &v
}
