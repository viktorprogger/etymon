package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/tliron/glsp/server"
	treesitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/viktorprogger/etymon/internal/indexer"
	"github.com/viktorprogger/etymon/internal/lsp"
	"github.com/viktorprogger/etymon/internal/store"
	"github.com/viktorprogger/etymon/pkg/analysis"
)

const serverName = "php-lsp-go"
const reindexCommand = "php-lsp.internal.reindexProject"
const getMoveClassInfoCommand = "php-lsp.internal.getMoveClassInfo"
const moveClassCommand = "php-lsp.internal.moveClass"
const renameNamespaceCommand = "php-lsp.internal.renameNamespace"

var (
	indexerInstance *indexer.Indexer
	lspContext      *glsp.Context
	workspaceRoot   string

	openDocsMu sync.RWMutex
	openDocs   = map[string][]byte{}

	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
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

	// Setup graceful shutdown
	shutdownCtx, shutdownCancel = context.WithCancel(context.Background())
	defer shutdownCancel()

	// Signal handling for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		sig := <-sigChan
		log.Printf("Received shutdown signal: %v", sig)
		log.Println("Initiating graceful shutdown...")
		shutdownCancel()
	}()

	handler := protocol.Handler{
		Initialize:  initialize,
		Initialized: initialized,
		Shutdown:    shutdown,

		TextDocumentDidOpen:   didOpen,
		TextDocumentDidChange: didChange,
		TextDocumentDidSave:   didSave,
		TextDocumentDidClose:  didClose,

		TextDocumentDefinition:     definition,
		TextDocumentReferences:     references,
		TextDocumentImplementation: implementation,
		TextDocumentPrepareRename:  prepareRename,
		TextDocumentRename:         rename,
		TextDocumentCodeAction:     codeAction,
		CodeActionResolve:          resolveCodeAction,
		WorkspaceExecuteCommand:    executeCommand,
		WorkspaceWillRenameFiles:   WorkspaceWillRenameFiles,
		WorkspaceDidRenameFiles:    WorkspaceDidRenameFiles,
		TextDocumentCodeLens: func(ctx *glsp.Context, params *protocol.CodeLensParams) ([]protocol.CodeLens, error) {
			if indexerInstance == nil {
				return nil, fmt.Errorf("indexer not initialized")
			}

			filePath, err := uriToPath(params.TextDocument.URI)
			if err != nil {
				return nil, fmt.Errorf("failed to convert URI to path: %w", err)
			}

			content, err := readCurrentDocumentContent(params.TextDocument.URI, filePath)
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
	workspaceRoot = rootPath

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

	lspContext = context
	autoIndexProgressToken := "php-lsp-index"
	var autoIndexBeginOnce sync.Once
	var autoIndexEndOnce sync.Once

	config := indexer.IndexerConfig{
		RootPath: rootPath,
		DBPath:   dbPath,
		StartupProgressCallback: func(current, total int, message string) {
			autoIndexBeginOnce.Do(func() {
				context.Notify(protocol.MethodProgress, protocol.ProgressParams{
					Token: protocol.ProgressToken{Value: autoIndexProgressToken},
					Value: protocol.WorkDoneProgressBegin{
						Kind:        "begin",
						Title:       "Indexing PHP project",
						Cancellable: boolPtr(false),
						Message:     stringPtr("Scanning files..."),
						Percentage:  uintPtr(0),
					},
				})
			})

			percentage := uint32(0)
			if total > 0 {
				percentage = uint32((current * 100) / total)
			}
			context.Notify(protocol.MethodProgress, protocol.ProgressParams{
				Token: protocol.ProgressToken{Value: autoIndexProgressToken},
				Value: protocol.WorkDoneProgressReport{
					Kind:       "report",
					Message:    stringPtr(fmt.Sprintf("%d/%d: %s", current, total, message)),
					Percentage: &percentage,
				},
			})

			if total <= 0 || current >= total {
				autoIndexEndOnce.Do(func() {
					context.Notify(protocol.MethodProgress, protocol.ProgressParams{
						Token: protocol.ProgressToken{Value: autoIndexProgressToken},
						Value: protocol.WorkDoneProgressEnd{
							Kind:    "end",
							Message: stringPtr("Indexing completed"),
						},
					})
				})
			}
		},
		FileContentReader: getFileContent,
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
		RenameProvider: protocol.RenameOptions{
			PrepareProvider: boolPtr(true),
		},
		CodeLensProvider: &protocol.CodeLensOptions{},
		ExecuteCommandProvider: &protocol.ExecuteCommandOptions{
			Commands: []string{reindexCommand, getMoveClassInfoCommand, moveClassCommand, renameNamespaceCommand},
		},
		CodeActionProvider: &protocol.CodeActionOptions{
			CodeActionKinds: []protocol.CodeActionKind{"refactor.move", "refactor.rename"},
			ResolveProvider: boolPtr(true),
		},
		Workspace: &protocol.ServerCapabilitiesWorkspace{
			FileOperations: &protocol.ServerCapabilitiesWorkspaceFileOperations{
				WillRename: &protocol.FileOperationRegistrationOptions{
					Filters: []protocol.FileOperationFilter{
						{
							Scheme: stringPtr("file"),
							Pattern: protocol.FileOperationPattern{
								Glob: "**/*.php",
							},
						},
					},
				},
				DidRename: &protocol.FileOperationRegistrationOptions{
					Filters: []protocol.FileOperationFilter{
						{
							Scheme: stringPtr("file"),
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
			Name:    serverName,
			Version: stringPtr("1.0.0"),
		},
	}, nil
}

func initialized(context *glsp.Context, params *protocol.InitializedParams) error {
	log.Println("PHP LSP server initialized")
	return nil
}

func shutdown(glspContext *glsp.Context) error {
	log.Println("Shutting down PHP LSP server")

	// Create shutdown context with timeout
	shutdownTimeout := 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	// Channel to signal completion
	done := make(chan struct{})

	go func() {
		defer close(done)

		// Stop indexer and flush pending operations
		if indexerInstance != nil {
			log.Println("Stopping indexer...")
			indexerInstance.Stop()

			// Flush any pending batch operations
			log.Println("Flushing indexer batch...")
			if err := indexerInstance.Flush(); err != nil {
				log.Printf("Error flushing indexer batch: %v", err)
			}
		}

		log.Println("Shutdown complete")
	}()

	// Wait for shutdown to complete or timeout
	select {
	case <-done:
		log.Println("Graceful shutdown completed successfully")
		return nil
	case <-ctx.Done():
		log.Printf("Shutdown timeout exceeded (%v), forcing exit", shutdownTimeout)
		return fmt.Errorf("shutdown timeout exceeded")
	}
}

func didOpen(context *glsp.Context, params *protocol.DidOpenTextDocumentParams) error {
	openDocsMu.Lock()
	openDocs[string(params.TextDocument.URI)] = []byte(params.TextDocument.Text)
	openDocsMu.Unlock()

	// Индексируем файл при открытии, чтобы символы были доступны для рефакторинга
	if indexerInstance != nil {
		filePath, err := uriToPath(params.TextDocument.URI)
		if err == nil {
			go func() {
				if err := indexerInstance.ReindexFile(filePath); err != nil {
					log.Printf("Failed to reindex opened file %s: %v", filePath, err)
				}
			}()
		}
	}

	return nil
}

func didChange(context *glsp.Context, params *protocol.DidChangeTextDocumentParams) error {
	log.Printf("Document changed: %s", params.TextDocument.URI)

	uriStr := string(params.TextDocument.URI)
	openDocsMu.RLock()
	content, ok := openDocs[uriStr]
	openDocsMu.RUnlock()
	if !ok {
		// If we somehow missed didOpen, do not try to read from disk here.
		return nil
	}

	for _, change := range params.ContentChanges {
		evt, ok := change.(protocol.TextDocumentContentChangeEvent)
		if !ok {
			continue
		}
		// Full sync update
		if evt.Range == nil {
			content = []byte(evt.Text)
			continue
		}
		start := pointToOffset(content, int(evt.Range.Start.Line), int(evt.Range.Start.Character))
		end := pointToOffset(content, int(evt.Range.End.Line), int(evt.Range.End.Character))
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}
		updated := make([]byte, 0, len(content)-(end-start)+len(evt.Text))
		updated = append(updated, content[:start]...)
		updated = append(updated, []byte(evt.Text)...)
		updated = append(updated, content[end:]...)
		content = updated
	}

	openDocsMu.Lock()
	openDocs[uriStr] = content
	openDocsMu.Unlock()
	return nil
}

func didClose(context *glsp.Context, params *protocol.DidCloseTextDocumentParams) error {
	openDocsMu.Lock()
	delete(openDocs, string(params.TextDocument.URI))
	openDocsMu.Unlock()

	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		log.Printf("Failed to convert URI to path: %v", err)
		return nil
	}

	lsp.InvalidateCodeLensCache(filePath)
	return nil
}

func readCurrentDocumentContent(uri protocol.DocumentUri, filePath string) ([]byte, error) {
	openDocsMu.RLock()
	if b, ok := openDocs[string(uri)]; ok {
		openDocsMu.RUnlock()
		return b, nil
	}
	openDocsMu.RUnlock()

	return os.ReadFile(filePath)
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
			if err := indexerInstance.Flush(); err != nil {
				log.Printf("Failed to flush indexer after reindexing %s: %v", filePath, err)
			}

			lsp.InvalidateDependentCodeLensCache(indexerInstance, filePath)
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

func prepareRename(context *glsp.Context, params *protocol.PrepareRenameParams) (any, error) {
	log.Printf("prepareRename called: URI=%s, Position=%v", params.TextDocument.URI, params.Position)

	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	// Check if cursor is on namespace declaration
	namespace, err := GetNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Position.Line), int(params.Position.Character))
	if err == nil && namespace != "" {
		log.Printf("Cursor on namespace: %s", namespace)

		// Find the full range of the namespace declaration
		content, err := readCurrentDocumentContent(params.TextDocument.URI, filePath)
		if err != nil {
			return nil, err
		}

		nsStart, nsEnd, ok := analysis.ExtractNamespaceNameByteRange(content)
		if ok {

			offsetToPoint := func(b []byte, off int) (int, int) {
				if off < 0 {
					off = 0
				}
				if off > len(b) {
					off = len(b)
				}
				before := b[:off]
				line := bytes.Count(before, []byte("\n"))
				col := off
				if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
					col = off - lastNL - 1
				}
				return line, col
			}

			sl, sc := offsetToPoint(content, nsStart)
			el, ec := offsetToPoint(content, nsEnd)

			// Return the range of the entire namespace
			return map[string]any{
				"range": protocol.Range{
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
				},
				"placeholder": namespace,
			}, nil
		}
	}

	// VS Code will block rename if prepareRename returns nil while server advertises PrepareProvider.
	// So for class-like symbols we must return a valid range.
	if indexerInstance != nil {
		symbol, err := indexerInstance.GetSymbolAtPosition(
			filePath,
			int(params.Position.Line),
			int(params.Position.Character),
		)
		if err == nil && symbol != nil {
			if symbol.Kind == string(analysis.SymbolKindClass) ||
				symbol.Kind == string(analysis.SymbolKindInterface) ||
				symbol.Kind == string(analysis.SymbolKindEnum) ||
				symbol.Kind == string(analysis.SymbolKindTrait) {
				return buildPrepareRenameResponseForSymbol(symbol), nil
			}
		}
	}

	// For other symbols, return nil to use default behavior
	return nil, nil
}

func buildPrepareRenameResponseForSymbol(symbol *store.SymbolInfo) any {
	if symbol == nil {
		return nil
	}

	placeholder := shortSymbolName(symbol.Name)
	return map[string]any{
		"range": protocol.Range{
			Start: protocol.Position{Line: uint32(symbol.Line - 1), Character: uint32(symbol.Col)},
			End:   protocol.Position{Line: uint32(symbol.EndLine - 1), Character: uint32(symbol.EndCol)},
		},
		"placeholder": placeholder,
	}
}

func rename(context *glsp.Context, params *protocol.RenameParams) (*protocol.WorkspaceEdit, error) {
	log.Printf("rename called: URI=%s, Position=%v, NewName=%s", params.TextDocument.URI, params.Position, params.NewName)

	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	// Check if cursor is on namespace declaration
	namespace, err := GetNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Position.Line), int(params.Position.Character))
	log.Printf("GetNamespaceAtPosition result: namespace=%s, err=%v", namespace, err)

	if err == nil && namespace != "" {
		log.Printf("Detected namespace rename: %s -> %s", namespace, params.NewName)
		// This is a namespace rename
		cmdParams := &protocol.ExecuteCommandParams{
			Command:   renameNamespaceCommand,
			Arguments: []any{string(params.TextDocument.URI), float64(params.Position.Line), float64(params.Position.Character), params.NewName},
		}
		resAny, err := executeRenameNamespaceCommand(cmdParams)
		if err != nil {
			log.Printf("executeRenameNamespaceCommand failed: %v", err)
			return nil, err
		}
		if resAny == nil {
			log.Printf("executeRenameNamespaceCommand returned nil")
			return nil, nil
		}
		res, _ := resAny.(map[string]any)
		if res == nil {
			log.Printf("executeRenameNamespaceCommand result is not a map")
			return nil, nil
		}
		wsEdit, _ := res["workspaceEdit"].(*protocol.WorkspaceEdit)
		log.Printf("Returning workspace edit with %d document changes", len(wsEdit.DocumentChanges))
		return wsEdit, nil
	}

	log.Printf("Not a namespace rename, checking for symbol rename")
	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		return nil, nil
	}

	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		return nil, nil
	}

	newFullName, newShortName, err := buildRenamedSymbolNames(symbol.Name, params.NewName)
	if err != nil {
		return nil, err
	}

	refs, err := indexerInstance.FindReferences(symbol.Name)
	if err != nil {
		return nil, nil
	}

	edit, err := buildRenameWorkspaceEdit(symbol.FilePath, symbol, refs, newFullName, newShortName)
	if err != nil {
		return nil, err
	}

	return edit, nil
}

func buildRenamedSymbolNames(oldFullName string, requestedNewName string) (string, string, error) {
	newName := strings.TrimSpace(requestedNewName)
	if newName == "" {
		return "", "", fmt.Errorf("new name is empty")
	}

	if strings.Contains(newName, "\\") {
		return newName, shortSymbolName(newName), nil
	}

	if strings.Contains(oldFullName, "\\") {
		idx := strings.LastIndex(oldFullName, "\\")
		if idx >= 0 {
			return oldFullName[:idx+1] + newName, newName, nil
		}
	}

	return newName, newName, nil
}

func shortSymbolName(fullName string) string {
	if i := strings.LastIndex(fullName, "\\"); i >= 0 {
		return fullName[i+1:]
	}
	return fullName
}

func buildRenameWorkspaceEdit(
	definitionFile string,
	definitionSymbol *store.SymbolInfo,
	references []store.UsageInfo,
	newFullName string,
	newShortName string,
) (*protocol.WorkspaceEdit, error) {
	fileContents := map[string][]byte{}
	readContent := func(path string) ([]byte, error) {
		if b, ok := fileContents[path]; ok {
			return b, nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		fileContents[path] = b
		return b, nil
	}

	byFile := map[string][]protocol.TextEdit{}

	addEdit := func(path string, r protocol.Range, newText string) {
		uri := protocol.DocumentUri(pathToURI(path))
		byFile[string(uri)] = append(byFile[string(uri)], protocol.TextEdit{Range: r, NewText: newText})
	}

	declRange := protocol.Range{
		Start: protocol.Position{Line: uint32(definitionSymbol.Line - 1), Character: uint32(definitionSymbol.Col)},
		End:   protocol.Position{Line: uint32(definitionSymbol.EndLine - 1), Character: uint32(definitionSymbol.EndCol)},
	}
	addEdit(definitionFile, declRange, newShortName)

	aliasByFile := map[string]map[string]string{}
	getAliasMap := func(path string) map[string]string {
		if m, ok := aliasByFile[path]; ok {
			return m
		}
		m := map[string]string{}
		content, err := readContent(path)
		if err == nil {
			ns := analysis.ExtractNamespaceAndAliases(content)
			if ns != nil {
				for alias, full := range ns.Aliases {
					m[alias] = full
				}
			}
		}
		aliasByFile[path] = m
		return m
	}

	for _, ref := range references {
		path := ref.FilePath
		content, err := readContent(path)
		if err != nil {
			continue
		}
		aliasMap := getAliasMap(path)

		startLine := ref.Line - 1
		endLine := ref.EndLine - 1
		if startLine < 0 || endLine < startLine {
			continue
		}
		start := pointToOffset(content, startLine, ref.Col)
		end := pointToOffset(content, endLine, ref.EndCol)
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}

		oldText := string(content[start:end])
		replacement := newShortName
		if strings.Contains(oldText, "\\") {
			replacement = newFullName
			if strings.HasPrefix(oldText, "\\") {
				replacement = "\\" + replacement
			}
		} else {
			if resolved, ok := aliasMap[oldText]; ok && resolved != "" {
				if resolved == definitionSymbol.Name {
					// If oldText is an explicit alias (use A\Foo as X), we must not rename X usages.
					// But if oldText is the natural short name imported by `use A\Foo;`, it should be renamed.
					if oldText != shortSymbolName(definitionSymbol.Name) {
						continue
					}
				}
			}
		}

		r := protocol.Range{
			Start: protocol.Position{Line: uint32(ref.Line - 1), Character: uint32(ref.Col)},
			End:   protocol.Position{Line: uint32(ref.EndLine - 1), Character: uint32(ref.EndCol)},
		}
		addEdit(path, r, replacement)
	}

	// Also handle group use clauses - replace short name with new short name
	for _, ref := range references {
		path := ref.FilePath
		content, err := readContent(path)
		if err != nil {
			continue
		}
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range groupLocs {
			// Reuse offset->range conversion via local pointToOffset
			start := loc[0]
			end := loc[1]
			before := content[:start]
			line := bytes.Count(before, []byte("\n"))
			col := start
			if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
				col = start - lastNL - 1
			}
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(line), Character: uint32(col)},
				End:   protocol.Position{Line: uint32(line), Character: uint32(col + (end - start))},
			}
			addEdit(path, r, newShortName)
		}
	}

	// PHPDoc edits for affected files (resolvable refs only)
	affectedFiles := map[string]struct{}{}
	affectedFiles[definitionFile] = struct{}{}
	for _, ref := range references {
		affectedFiles[ref.FilePath] = struct{}{}
	}
	_ = filepath.WalkDir(workspaceRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(path), ".php") {
			return nil
		}
		if _, ok := affectedFiles[path]; ok {
			return nil
		}
		content, err := readContent(path)
		if err != nil {
			return nil
		}
		if analysis.PhpDocHasTypeReference(content, definitionSymbol.Name) {
			affectedFiles[path] = struct{}{}
		}
		return nil
	})
	for path := range affectedFiles {
		content, err := readContent(path)
		if err != nil {
			continue
		}
		edits := analysis.FindPhpDocEditsForSymbol(content, definitionSymbol.Name, newFullName)
		for _, e := range edits {
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(0), Character: uint32(0)},
				End:   protocol.Position{Line: uint32(0), Character: uint32(0)},
			}
			// reuse local helper
			offsetToPoint := func(b []byte, off int) (int, int) {
				if off < 0 {
					off = 0
				}
				if off > len(b) {
					off = len(b)
				}
				before := b[:off]
				line := bytes.Count(before, []byte("\n"))
				col := off
				if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
					col = off - lastNL - 1
				}
				return line, col
			}
			sl, sc := offsetToPoint(content, e.Start)
			el, ec := offsetToPoint(content, e.End)
			r = protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}
			addEdit(path, r, e.Text)
		}
	}

	var documentChanges []any
	for uriStr, edits := range byFile {
		sort.Slice(edits, func(i, j int) bool {
			ai := edits[i].Range.Start
			aj := edits[j].Range.Start
			if ai.Line != aj.Line {
				return ai.Line < aj.Line
			}
			return ai.Character < aj.Character
		})

		editsAny := make([]any, 0, len(edits))
		for _, e := range edits {
			editsAny = append(editsAny, e)
		}

		documentChanges = append(documentChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri(uriStr)},
				Version:                nil,
			},
			Edits: editsAny,
		})
	}

	oldBase := filepath.Base(definitionFile)
	if strings.EqualFold(oldBase, shortSymbolName(definitionSymbol.Name)+".php") {
		newPath := filepath.Join(filepath.Dir(definitionFile), newShortName+".php")
		documentChanges = append(documentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(pathToURI(definitionFile)),
			NewURI: protocol.DocumentUri(pathToURI(newPath)),
		})
	}

	if len(documentChanges) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}
	return &protocol.WorkspaceEdit{DocumentChanges: documentChanges}, nil
}

func pointToOffset(content []byte, line int, character int) int {
	if line < 0 || character < 0 {
		return -1
	}
	if line == 0 {
		if character > len(content) {
			return -1
		}
		return character
	}

	currentLine := 0
	idx := 0
	for idx < len(content) {
		if currentLine == line {
			break
		}
		if content[idx] == '\n' {
			currentLine++
		}
		idx++
	}
	if currentLine != line {
		return -1
	}
	if idx+character > len(content) {
		return -1
	}
	return idx + character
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

func GetNamespaceFromFileContent(content []byte) (string, error) {
	// Find namespace declaration
	nsStart, nsEnd, ok := analysis.ExtractNamespaceNameByteRange(content)
	if !ok {
		return "", fmt.Errorf("no namespace declaration found")
	}

	namespace := strings.Trim(strings.TrimSpace(string(content[nsStart:nsEnd])), "\\")
	return namespace, nil
}

func GetNamespaceAtPositionFromContent(content []byte, line int, character int) (string, error) {
	// Find namespace declaration
	nsStart, nsEnd, ok := analysis.ExtractNamespaceNameByteRange(content)
	if !ok {
		return "", fmt.Errorf("no namespace declaration found")
	}

	offsetToPoint := func(b []byte, off int) (int, int) {
		if off < 0 {
			off = 0
		}
		if off > len(b) {
			off = len(b)
		}
		before := b[:off]
		line := bytes.Count(before, []byte("\n"))
		col := off
		if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
			col = off - lastNL - 1
		}
		return line, col
	}

	sl, sc := offsetToPoint(content, nsStart)
	el, ec := offsetToPoint(content, nsEnd)

	// Check if cursor is within namespace range
	inRange := false
	if line > sl && line < el {
		inRange = true
	} else if line == sl && line == el {
		inRange = character >= sc && character <= ec
	} else if line == sl {
		inRange = character >= sc
	} else if line == el {
		inRange = character <= ec
	}

	if !inRange {
		return "", fmt.Errorf("cursor not on namespace")
	}

	namespace := strings.Trim(strings.TrimSpace(string(content[nsStart:nsEnd])), "\\")
	return namespace, nil
}

func GetNamespaceAtPosition(uri protocol.DocumentUri, filePath string, line int, character int) (string, error) {
	content, err := readCurrentDocumentContent(uri, filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}

	return GetNamespaceAtPositionFromContent(content, line, character)
}

func codeAction(context *glsp.Context, params *protocol.CodeActionParams) (any, error) {
	log.Printf("codeAction called: URI=%s, Range=%v, Only=%v",
		params.TextDocument.URI, params.Range, params.Context.Only)

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	filePath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	var actions []protocol.CodeAction

	// Check if any of the requested kinds includes refactor.move, or if Only is empty (return all)
	shouldIncludeMove := false
	shouldIncludeRename := false
	if len(params.Context.Only) == 0 {
		shouldIncludeMove = true
		shouldIncludeRename = true
	} else {
		for _, kind := range params.Context.Only {
			if kind == "refactor.move" {
				shouldIncludeMove = true
			}
			if kind == "refactor.rename" {
				shouldIncludeRename = true
			}
		}
	}

	if shouldIncludeMove {
		// Check if cursor is on a class/interface/trait/enum
		symbol, err := indexerInstance.GetSymbolAtPosition(
			filePath,
			int(params.Range.Start.Line),
			int(params.Range.Start.Character),
		)
		if err != nil || symbol == nil {
			log.Printf("No symbol found at position")
			return actions, nil
		}

		if symbol.Kind != string(analysis.SymbolKindClass) &&
			symbol.Kind != string(analysis.SymbolKindInterface) &&
			symbol.Kind != string(analysis.SymbolKindTrait) &&
			symbol.Kind != string(analysis.SymbolKindEnum) {
			log.Printf("Symbol kind not supported for move: %s", symbol.Kind)
			return actions, nil
		}

		// Check if class follows PSR-4
		mappings, err := parsePSR4Mappings(workspaceRoot)
		if err != nil {
			log.Printf("Failed to parse PSR-4 mappings: %v", err)
			return actions, nil
		}
		expected, ok := psr4ExpectedPath(workspaceRoot, mappings, symbol.Name)
		if !ok {
			log.Printf("Class does not follow PSR-4: expected=%s, actual=%s", expected, symbol.FilePath)
			return actions, nil
		}
		cleanActual := filepath.Clean(symbol.FilePath)
		if cleanActual != expected {
			// Allow transient mismatch after a file move when the namespace is still old.
			// Example: expected=/.../v3/PropertyController.php, actual=/.../v3/Property/PropertyController.php
			expectedDir := filepath.Dir(expected)
			actualDir := filepath.Dir(cleanActual)
			if filepath.Base(expected) != filepath.Base(cleanActual) ||
				!(actualDir == expectedDir || strings.HasPrefix(actualDir+string(filepath.Separator), expectedDir+string(filepath.Separator))) {
				log.Printf("Class does not follow PSR-4: expected=%s, actual=%s", expected, symbol.FilePath)
				return actions, nil
			}
		}

		// Create move class code action
		action := protocol.CodeAction{
			Title: "Move Class",
			Kind:  &[]protocol.CodeActionKind{"refactor.move"}[0],
			Data: map[string]any{
				"uri":       params.TextDocument.URI,
				"line":      params.Range.Start.Line,
				"character": params.Range.Start.Character,
				"command":   "php-lsp.internal.moveClass",
			},
		}
		actions = append(actions, action)
		log.Printf("Added move class action")
	}

	// Handle refactor.rename - namespace renaming
	if shouldIncludeRename {
		// Check if cursor is on a namespace declaration
		namespace, err := GetNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Range.Start.Line), int(params.Range.Start.Character))
		if err == nil && namespace != "" {
			log.Printf("Found namespace at position: %s", namespace)

			// Create rename namespace code action
			action := protocol.CodeAction{
				Title: "Rename Namespace",
				Kind:  &[]protocol.CodeActionKind{"refactor.rename"}[0],
				Data: map[string]any{
					"uri":       params.TextDocument.URI,
					"line":      params.Range.Start.Line,
					"character": params.Range.Start.Character,
					"command":   "php-lsp.internal.renameNamespace",
					"namespace": namespace,
				},
			}
			actions = append(actions, action)
			log.Printf("Added rename namespace action")
		} else {
			log.Printf("No namespace found at position: %v", err)
		}
	}

	log.Printf("Returning %d actions", len(actions))
	return actions, nil
}

func resolveCodeAction(context *glsp.Context, params *protocol.CodeAction) (*protocol.CodeAction, error) {
	log.Printf("resolveCodeAction called: Title=%s, Kind=%v", params.Title, params.Kind)

	if params.Data == nil {
		log.Printf("No data in code action")
		return params, nil
	}

	data, ok := params.Data.(map[string]any)
	if !ok {
		log.Printf("Data is not a map")
		return params, nil
	}

	command, hasCommand := data["command"].(string)
	if !hasCommand {
		log.Printf("No command found in data")
		return params, nil
	}

	switch command {
	case "php-lsp.internal.moveClass":
		log.Printf("Returning command for php-lsp.moveClass")
		return &protocol.CodeAction{
			Title: "Move Class",
			Kind:  params.Kind,
			Command: &protocol.Command{
				Title:   "Move Class",
				Command: "php-lsp.moveClass",
			},
		}, nil
	case "php-lsp.internal.renameNamespace":
		log.Printf("Returning command for php-lsp.renameNamespace")
		return &protocol.CodeAction{
			Title: "Rename Namespace",
			Kind:  params.Kind,
			Command: &protocol.Command{
				Title:   "Rename Namespace",
				Command: "php-lsp.renameNamespace",
			},
		}, nil
	default:
		log.Printf("Unknown command: %s", command)
		return params, nil
	}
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
	case getMoveClassInfoCommand:
		return executeGetMoveClassInfoCommand(params)
	case moveClassCommand:
		return executeMoveClassCommand(params)
	case renameNamespaceCommand:
		return executeRenameNamespaceCommand(params)
	default:
		return nil, fmt.Errorf("unknown command: %s", params.Command)
	}
}

func executeReindexCommand(ctx *glsp.Context) (any, error) {
	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	lspContext = ctx
	lsp.ClearCodeLensCache()
	progressToken := "php-lsp-index"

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

type composerJSON struct {
	Autoload struct {
		PSR4 map[string]any `json:"psr-4"`
	} `json:"autoload"`
	AutoloadDev struct {
		PSR4 map[string]any `json:"psr-4"`
	} `json:"autoload-dev"`
}

type psr4Mapping struct {
	Prefix string
	Dirs   []string
}

func parsePSR4Mappings(root string) ([]psr4Mapping, error) {
	path := filepath.Join(root, "composer.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var c composerJSON
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}

	psr4 := map[string]any{}
	for k, v := range c.Autoload.PSR4 {
		psr4[k] = v
	}
	for k, v := range c.AutoloadDev.PSR4 {
		if _, exists := psr4[k]; !exists {
			psr4[k] = v
		}
	}

	out := make([]psr4Mapping, 0, len(psr4))
	for prefix, raw := range psr4 {
		p := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(prefix), "\\"), "\\")
		if p != "" {
			p += "\\"
		}

		var dirs []string
		switch v := raw.(type) {
		case string:
			dirs = []string{v}
		case []any:
			for _, it := range v {
				s, ok := it.(string)
				if !ok {
					continue
				}
				dirs = append(dirs, s)
			}
		}

		clean := make([]string, 0, len(dirs))
		for _, d := range dirs {
			d = filepath.Clean(strings.TrimSpace(d))
			if d == "." || d == "" {
				clean = append(clean, "")
				continue
			}
			clean = append(clean, d)
		}
		if len(clean) == 0 {
			continue
		}
		out = append(out, psr4Mapping{Prefix: p, Dirs: clean})
	}

	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Prefix) != len(out[j].Prefix) {
			return len(out[i].Prefix) > len(out[j].Prefix)
		}
		return out[i].Prefix < out[j].Prefix
	})

	return out, nil
}

func namespaceOf(fullName string) string {
	if i := strings.LastIndex(fullName, "\\"); i >= 0 {
		return fullName[:i]
	}
	return ""
}

func psr4ExpectedPath(root string, mappings []psr4Mapping, fullName string) (string, bool) {
	for _, m := range mappings {
		if !strings.HasPrefix(fullName, m.Prefix) {
			continue
		}
		rest := strings.TrimPrefix(fullName, m.Prefix)
		rel := strings.ReplaceAll(rest, "\\", string(filepath.Separator)) + ".php"
		dir := ""
		if len(m.Dirs) > 0 {
			dir = m.Dirs[0]
		}
		expected := filepath.Join(root, dir, rel)
		return filepath.Clean(expected), true
	}
	return "", false
}

func psr4ExpectedPaths(root string, mappings []psr4Mapping, fullName string) []string {
	var paths []string
	for _, m := range mappings {
		if !strings.HasPrefix(fullName, m.Prefix) {
			continue
		}
		rest := strings.TrimPrefix(fullName, m.Prefix)
		rel := strings.ReplaceAll(rest, "\\", string(filepath.Separator)) + ".php"
		for _, dir := range m.Dirs {
			expected := filepath.Join(root, dir, rel)
			paths = append(paths, filepath.Clean(expected))
		}
	}
	return paths
}

func executeGetMoveClassInfoCommand(params *protocol.ExecuteCommandParams) (any, error) {
	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	if len(params.Arguments) < 3 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, _ := params.Arguments[0].(string)
	lineAny := params.Arguments[1]
	charAny := params.Arguments[2]
	line, lok := lineAny.(float64)
	ch, cok := charAny.(float64)
	if !lok || !cok {
		return nil, fmt.Errorf("invalid position")
	}

	filePath, err := uriToPath(uri)
	if err != nil {
		return nil, err
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(filePath, int(line), int(ch))
	if err != nil || symbol == nil {
		return nil, nil
	}

	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		return nil, nil
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		return nil, nil
	}
	expected, ok := psr4ExpectedPath(workspaceRoot, mappings, symbol.Name)
	if !ok {
		return nil, nil
	}
	if filepath.Clean(symbol.FilePath) != expected {
		return nil, nil
	}

	return map[string]any{
		"fullName":         symbol.Name,
		"currentNamespace": namespaceOf(symbol.Name),
		"filePath":         symbol.FilePath,
	}, nil
}

func executeMoveClassCommand(params *protocol.ExecuteCommandParams) (any, error) {
	log.Printf("executeMoveClassCommand called with %d arguments", len(params.Arguments))

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	if len(params.Arguments) < 4 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, _ := params.Arguments[0].(string)
	lineAny := params.Arguments[1]
	charAny := params.Arguments[2]
	newNS, _ := params.Arguments[3].(string)
	line, lok := lineAny.(float64)
	ch, cok := charAny.(float64)
	if !lok || !cok {
		return nil, fmt.Errorf("invalid position")
	}

	log.Printf("Arguments: uri=%s, line=%d, char=%d, newNS='%s'", uri, int(line), int(ch), newNS)

	filePath, err := uriToPath(uri)
	if err != nil {
		return nil, err
	}

	// Not supported: multiple namespace blocks in a single file.
	if b, err := getFileContent(filePath); err == nil {
		if analysis.CountNamespaceDefinitions(b) > 1 {
			return nil, fmt.Errorf("move class not supported for files with multiple namespace blocks")
		}
	}

	symbol, err := indexerInstance.GetSymbolAtPosition(filePath, int(line), int(ch))
	if err != nil || symbol == nil {
		log.Printf("Failed to get symbol at position: %v", err)
		return nil, nil
	}

	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		log.Printf("Symbol kind not supported for move: %s", symbol.Kind)
		return nil, nil
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		log.Printf("Failed to parse PSR-4 mappings: %v", err)
		return nil, nil
	}
	expected, ok := psr4ExpectedPath(workspaceRoot, mappings, symbol.Name)
	if !ok {
		log.Printf("Cannot determine expected path for symbol: %s", symbol.Name)
		return nil, nil
	}
	if filepath.Clean(symbol.FilePath) != expected {
		log.Printf("Class does not follow PSR-4: expected=%s, actual=%s", expected, symbol.FilePath)
		return nil, nil
	}

	short := shortSymbolName(symbol.Name)
	cleanNS := strings.Trim(strings.TrimSpace(newNS), "\\")

	// If namespace is empty, return error that indicates user input is required
	if cleanNS == "" {
		log.Printf("Empty namespace provided, user input required")
		return nil, fmt.Errorf("move class requires a target namespace. Please provide a namespace for class %s", short)
	}

	newFullName := cleanNS + "\\" + short

	log.Printf("Moving from %s to %s", symbol.Name, newFullName)

	newPath, ok := psr4ExpectedPath(workspaceRoot, mappings, newFullName)
	if !ok {
		log.Printf("Cannot determine new path for: %s", newFullName)
		return nil, nil
	}

	log.Printf("New path will be: %s", newPath)

	refs, err := indexerInstance.FindReferences(symbol.Name)
	if err != nil {
		log.Printf("Failed to find references: %v", err)
		return nil, nil
	}

	log.Printf("Found %d references", len(refs))

	edit, err := buildMoveClassWorkspaceEdit(symbol.FilePath, newPath, symbol, refs, newFullName, cleanNS)
	if err != nil {
		log.Printf("Failed to build workspace edit: %v", err)
		return nil, err
	}

	log.Printf("Built workspace edit successfully")

	return map[string]any{
		"newPath":       newPath,
		"workspaceEdit": edit,
	}, nil
}

func executeRenameNamespaceCommand(params *protocol.ExecuteCommandParams) (any, error) {
	log.Printf("executeRenameNamespaceCommand called with %d arguments", len(params.Arguments))

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	if len(params.Arguments) < 4 {
		return nil, fmt.Errorf("not enough arguments")
	}

	uri, _ := params.Arguments[0].(string)
	lineAny := params.Arguments[1]
	charAny := params.Arguments[2]
	newNSRaw, _ := params.Arguments[3].(string)
	line, lok := lineAny.(float64)
	ch, cok := charAny.(float64)
	if !lok || !cok {
		return nil, fmt.Errorf("invalid position")
	}

	filePath, err := uriToPath(uri)
	if err != nil {
		return nil, err
	}

	content, err := os.ReadFile(filePath)
	if err != nil {
		log.Printf("Failed to read file: %v", err)
		return nil, nil
	}
	info := analysis.ExtractNamespaceAndAliases(content)
	if info == nil {
		log.Printf("No namespace info extracted")
		return nil, nil
	}
	oldNS := strings.Trim(strings.TrimSpace(info.Namespace), "\\")
	newNS := strings.Trim(strings.TrimSpace(newNSRaw), "\\")
	log.Printf("Namespace rename: oldNS='%s', newNS='%s'", oldNS, newNS)

	if oldNS == "" {
		log.Printf("oldNS is empty")
		return nil, nil
	}
	if newNS == "" {
		log.Printf("newNS is empty")
		return nil, nil
	}
	if oldNS == newNS {
		log.Printf("oldNS == newNS")
		return nil, nil
	}

	// Find the common prefix and determine which part changed
	oldParts := strings.Split(oldNS, "\\")
	newParts := strings.Split(newNS, "\\")
	log.Printf("oldParts=%v, newParts=%v", oldParts, newParts)

	// Find the first differing segment
	diffIdx := -1
	minLen := len(oldParts)
	if len(newParts) < minLen {
		minLen = len(newParts)
	}
	for i := 0; i < minLen; i++ {
		if oldParts[i] != newParts[i] {
			diffIdx = i
			break
		}
	}

	// If no difference found in common parts, the difference is in length
	if diffIdx == -1 {
		diffIdx = minLen
	}

	log.Printf("diffIdx=%d (first differing segment)", diffIdx)

	var oldBase, newBase string

	// Determine the type of rename:
	// 1. If lengths are the same, it's a partial rename (e.g., A\B\C -> A\Bb\C)
	//    In this case, rename only the changed segment (A\B -> A\Bb)
	// 2. If lengths differ, it's a full replacement (e.g., App\Foo -> App\Foo1\Bar)
	//    In this case, replace the entire old namespace with the new one
	if len(oldParts) == len(newParts) {
		// Partial rename: replace only the changed segment
		oldBaseLen := diffIdx + 1
		if oldBaseLen > len(oldParts) {
			oldBaseLen = len(oldParts)
		}

		newBaseLen := diffIdx + 1
		if newBaseLen > len(newParts) {
			newBaseLen = len(newParts)
		}

		oldBase = strings.Join(oldParts[:oldBaseLen], "\\")
		newBase = strings.Join(newParts[:newBaseLen], "\\")

		log.Printf("Partial rename: '%s' -> '%s' (will affect all child namespaces)", oldBase, newBase)
	} else {
		// Full replacement: replace the entire old namespace with the new one
		oldBase = oldNS
		newBase = newNS

		log.Printf("Full replacement: '%s' -> '%s'", oldBase, newBase)
	}

	if oldBase == "" || newBase == "" {
		log.Printf("oldBase or newBase is empty, returning nil")
		return nil, nil
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		return nil, nil
	}

	type filePlan struct {
		Path      string
		OldNS     string
		NewNS     string
		ClassName string
		OldFull   string
		NewFull   string
		OldExp    string
		NewExp    string
		MoveFile  bool
	}

	plans := map[string]*filePlan{}
	allPHP := []string{}
	multiNamespaceFiles := []string{}
	// Collect text edits keyed by original on-disk path. We'll remap them to final URIs
	// after we decide which directories/files are renamed.
	byPath := map[string][]protocol.TextEdit{}

	shouldSkipDir := func(name string) bool {
		return name == "vendor" || name == ".git" || name == ".idea" || name == ".vscode" || name == "node_modules"
	}

	var walkErr error
	filepath.WalkDir(workspaceRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			walkErr = err
			return err
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".php") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if analysis.CountNamespaceDefinitions(b) > 1 {
			multiNamespaceFiles = append(multiNamespaceFiles, path)
			return nil
		}
		allPHP = append(allPHP, path)
		nsInfo := analysis.ExtractNamespaceAndAliases(b)
		if nsInfo == nil {
			return nil
		}
		ns := strings.Trim(strings.TrimSpace(nsInfo.Namespace), "\\")
		if ns == "" {
			return nil
		}
		if ns != oldBase && !strings.HasPrefix(ns, oldBase+"\\") {
			return nil
		}
		relTail := strings.TrimPrefix(ns, oldBase)
		relTail = strings.TrimPrefix(relTail, "\\")
		newNsForFile := newBase
		if relTail != "" {
			newNsForFile = newNsForFile + "\\" + relTail
		}

		base := strings.TrimSuffix(filepath.Base(path), ".php")
		className := analysis.ExtractFirstClassLikeName(b)
		if className == "" {
			className = base
		}
		oldFull := ns + "\\" + className
		newFull := newNsForFile + "\\" + className
		oldExpected, okOld := psr4ExpectedPath(workspaceRoot, mappings, oldFull)
		newExpected, okNew := psr4ExpectedPath(workspaceRoot, mappings, newFull)
		move := okOld && okNew && filepath.Clean(oldExpected) == filepath.Clean(path)

		plans[path] = &filePlan{
			Path:      path,
			OldNS:     ns,
			NewNS:     newNsForFile,
			ClassName: className,
			OldFull:   oldFull,
			NewFull:   newFull,
			OldExp:    oldExpected,
			NewExp:    newExpected,
			MoveFile:  move,
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}

	addEdit := func(path string, r protocol.Range, newText string) {
		byPath[filepath.Clean(path)] = append(byPath[filepath.Clean(path)], protocol.TextEdit{Range: r, NewText: newText})
	}

	offsetToPoint := func(b []byte, off int) (int, int) {
		if off < 0 {
			off = 0
		}
		if off > len(b) {
			off = len(b)
		}
		before := b[:off]
		line := bytes.Count(before, []byte("\n"))
		col := off
		if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
			col = off - lastNL - 1
		}
		return line, col
	}

	addDeleteLineEdit := func(path string, startOffset int, endOffset int) {
		if startOffset < 0 || endOffset < startOffset {
			return
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return
		}
		sl, sc := offsetToPoint(content, startOffset)
		el, ec := offsetToPoint(content, endOffset)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
			End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
		}
		addEdit(path, r, "")
	}
	addInsertOffsetEdit := func(path string, off int, newText string) {
		content, err := os.ReadFile(path)
		if err != nil {
			return
		}
		sl, sc := offsetToPoint(content, off)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
			End:   protocol.Position{Line: uint32(sl), Character: uint32(sc)},
		}
		addEdit(path, r, newText)
	}

	// Update declarations and usages in all PHP files
	for _, p := range allPHP {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}

		locs := analysis.FindNamespaceBaseReplacements(b, oldBase)
		for _, loc := range locs {
			start := loc[0]
			end := loc[1]
			sl, sc := offsetToPoint(b, start)
			el, ec := offsetToPoint(b, end)
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}
			addEdit(p, r, newBase)
		}

		relLocs, newRel := analysis.FindGroupUseClauseRelativeBaseRanges(b, oldBase, newBase)
		if len(relLocs) > 0 && newRel != "" {
			for _, loc := range relLocs {
				start := loc[0]
				end := loc[1]
				sl, sc := offsetToPoint(b, start)
				el, ec := offsetToPoint(b, end)
				r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}
				addEdit(p, r, newRel)
			}
		}

		phpDocEdits := analysis.FindPhpDocEditsForNamespaceBase(b, oldBase, newBase)
		for _, e := range phpDocEdits {
			sl, sc := offsetToPoint(b, e.Start)
			el, ec := offsetToPoint(b, e.End)
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}
			addEdit(p, r, e.Text)
		}
	}

	// Multi-namespace files are skipped (not renamed/moved), but moved files may still reference their symbols.
	// When a file is moved to a different namespace, short references to skipped symbols must become imported via `use`.
	if indexerInstance != nil && len(multiNamespaceFiles) > 0 {
		untouchedSymbols := map[string]struct{}{}
		for _, mf := range multiNamespaceFiles {
			b, err := os.ReadFile(mf)
			if err != nil {
				continue
			}
			nsInfo := analysis.ExtractNamespaceAndAliases(b)
			if nsInfo == nil {
				continue
			}
			ns := strings.Trim(strings.TrimSpace(nsInfo.Namespace), "\\")
			if ns == "" {
				continue
			}
			if ns != oldBase && !strings.HasPrefix(ns, oldBase+"\\") {
				continue
			}
			symbols, err := indexerInstance.FindSymbolsByFile(mf)
			if err != nil {
				continue
			}
			for _, s := range symbols {
				if s.Kind != string(analysis.SymbolKindClass) &&
					s.Kind != string(analysis.SymbolKindInterface) &&
					s.Kind != string(analysis.SymbolKindTrait) &&
					s.Kind != string(analysis.SymbolKindEnum) {
					continue
				}
				full := strings.Trim(strings.TrimSpace(s.Name), "\\")
				if full == "" {
					continue
				}
				sNS := strings.Trim(strings.TrimSpace(namespaceOf(full)), "\\")
				if sNS == "" {
					continue
				}
				if sNS != oldBase && !strings.HasPrefix(sNS, oldBase+"\\") {
					continue
				}
				untouchedSymbols[full] = struct{}{}
			}
		}

		neededImportsByFile := map[string]map[string]struct{}{}
		for full := range untouchedSymbols {
			refs, err := indexerInstance.FindReferences(full)
			if err != nil {
				continue
			}
			depNS := strings.Trim(strings.TrimSpace(namespaceOf(full)), "\\")
			if depNS == "" {
				continue
			}
			for _, r := range refs {
				pl, ok := plans[r.FilePath]
				if !ok {
					continue
				}
				if !pl.MoveFile {
					continue
				}
				fileNS := strings.Trim(strings.TrimSpace(pl.NewNS), "\\")
				if fileNS == "" {
					continue
				}
				if fileNS == depNS {
					continue
				}
				m, ok := neededImportsByFile[pl.Path]
				if !ok {
					m = map[string]struct{}{}
					neededImportsByFile[pl.Path] = m
				}
				m[full] = struct{}{}
			}
		}

		for path, deps := range neededImportsByFile {
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}

			// Find insertion offset: after namespace declaration and after last existing use line.
			off := 0
			lines := bytes.SplitAfter(b, []byte("\n"))
			pos := 0
			afterNamespace := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("namespace ")) {
					afterNamespace = pos + len(ln)
				}
				pos += len(ln)
			}
			if afterNamespace > 0 {
				off = afterNamespace
			}
			pos = 0
			lastUseEnd := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("use ")) {
					lastUseEnd = pos + len(ln)
				}
				pos += len(ln)
			}
			if lastUseEnd > off {
				off = lastUseEnd
			}

			toInsert := make([]string, 0, len(deps))
			for full := range deps {
				if len(analysis.FindUseClauseNameRanges(b, full)) > 0 {
					continue
				}
				toInsert = append(toInsert, full)
			}
			sort.Strings(toInsert)
			for _, full := range toInsert {
				addInsertOffsetEdit(path, off, "use "+full+";\n")
				off += len("use " + full + ";\n")
			}
		}
	}

	// Remove redundant simple `use` statements when the imported symbol is in the same namespace
	// as the file after the rename (common when moving a file into another namespace).
	for p, pl := range plans {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		info := analysis.ExtractNamespaceAndAliases(b)
		if info == nil {
			continue
		}
		fileNS := strings.Trim(strings.TrimSpace(pl.NewNS), "\\")
		if fileNS == "" {
			continue
		}
		for _, full := range info.Aliases {
			cleanFull := strings.Trim(strings.TrimSpace(full), "\\")
			if cleanFull == "" {
				continue
			}
			if strings.Trim(strings.TrimSpace(namespaceOf(cleanFull)), "\\") != fileNS {
				continue
			}
			locs := analysis.FindSimpleUseDeclarationByteRanges(b, cleanFull)
			for _, loc := range locs {
				addDeleteLineEdit(p, loc[0], loc[1])
			}
		}
	}

	var documentChanges []any

	// Collect old directories that will become empty after file moves
	oldDirs := make(map[string]bool)

	// Build a set of PSR-4 root directories to avoid renaming/deleting them
	psr4Roots := make(map[string]bool)
	for _, m := range mappings {
		for _, dir := range m.Dirs {
			rootPath := filepath.Join(workspaceRoot, dir)
			psr4Roots[filepath.Clean(rootPath)] = true
		}
	}

	movedFiles := map[string]string{}
	for _, pl := range plans {
		if !pl.MoveFile {
			continue
		}
		if filepath.Clean(pl.OldExp) == filepath.Clean(pl.NewExp) {
			continue
		}
		movedFiles[filepath.Clean(pl.OldExp)] = filepath.Clean(pl.NewExp)
	}

	// Directory renames (when safe) to avoid leaving old folder structure behind.
	// Build a map oldDir->newDir for later URI remapping.
	dirRenameMap := map[string]string{}

	coveredByDirRename := map[string]bool{}
	dirRenames := make([]protocol.RenameFile, 0)
	if len(movedFiles) > 0 {
		isUnder := func(path string, dir string) bool {
			dir = filepath.Clean(dir)
			path = filepath.Clean(path)
			if dir == "." || dir == "" {
				return false
			}
			if path == dir {
				return true
			}
			prefix := dir + string(filepath.Separator)
			return strings.HasPrefix(path, prefix)
		}

		isDirRenameSafe := func(oldDir string, newDir string) bool {
			oldDir = filepath.Clean(oldDir)
			newDir = filepath.Clean(newDir)
			if oldDir == "" || oldDir == "." || oldDir == workspaceRoot {
				return false
			}
			if oldDir == newDir {
				return false
			}
			if psr4Roots[oldDir] || psr4Roots[newDir] {
				return false
			}

			// If target directory already exists, do not attempt a directory rename.
			// Workspace edits typically can't "merge" directories; fall back to per-file renames.
			if st, err := os.Stat(newDir); err == nil && st.IsDir() {
				return false
			}

			// Verify that oldDir contains only moved files (no extra files).
			var bad bool
			_ = filepath.WalkDir(oldDir, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					bad = true
					return err
				}
				if d.IsDir() {
					return nil
				}
				cp := filepath.Clean(p)
				if _, ok := movedFiles[cp]; !ok {
					bad = true
					return fmt.Errorf("extra file in dir")
				}
				return nil
			})
			if bad {
				return false
			}
			return true
		}

		// Build candidate set from moved files' directories and their parents.
		candidates := map[string]string{}
		for oldFile, newFile := range movedFiles {
			oldDir := filepath.Dir(oldFile)
			if oldDir == "" || oldDir == "." {
				continue
			}
			current := oldDir
			for current != "" && current != "." && current != workspaceRoot {
				if psr4Roots[filepath.Clean(current)] {
					break
				}
				rel := strings.TrimPrefix(oldFile, filepath.Clean(current)+string(filepath.Separator))
				if rel == oldFile {
					break
				}
				candNewDir := strings.TrimSuffix(newFile, rel)
				candNewDir = filepath.Clean(candNewDir)
				if prev, ok := candidates[filepath.Clean(current)]; ok {
					if prev != candNewDir {
						candidates[filepath.Clean(current)] = ""
					}
				} else {
					candidates[filepath.Clean(current)] = candNewDir
				}
				current = filepath.Dir(current)
			}
		}

		// Evaluate candidates (deepest first) and pick non-overlapping renames.
		candDirs := make([]string, 0, len(candidates))
		for dir := range candidates {
			candDirs = append(candDirs, dir)
		}
		// Prefer higher-level directory renames first.
		// This helps avoid cases where we rename a nested directory (e.g. .../Persistence/Legacy)
		// but still need to move a file into a parent directory (e.g. .../Persistence) that would
		// not exist in the target location, causing VSCode to fail applying the workspace edit.
		sort.Slice(candDirs, func(i, j int) bool {
			return strings.Count(candDirs[i], string(filepath.Separator)) < strings.Count(candDirs[j], string(filepath.Separator))
		})

		chosenOldDirs := make([]string, 0)
		for _, oldDir := range candDirs {
			newDir := candidates[oldDir]
			if newDir == "" {
				continue
			}
			// Verify mapping consistency for all moved files under oldDir.
			ok := true
			for oldFile, newFile := range movedFiles {
				if !isUnder(oldFile, oldDir) {
					continue
				}
				rel := strings.TrimPrefix(oldFile, filepath.Clean(oldDir)+string(filepath.Separator))
				if filepath.Clean(filepath.Join(newDir, rel)) != filepath.Clean(newFile) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			// Avoid overlapping directory renames.
			for _, ch := range chosenOldDirs {
				if isUnder(oldDir, ch) || isUnder(ch, oldDir) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			if !isDirRenameSafe(oldDir, newDir) {
				continue
			}

			dirRenames = append(dirRenames, protocol.RenameFile{
				Kind:   "rename",
				OldURI: protocol.DocumentUri(pathToURI(oldDir)),
				NewURI: protocol.DocumentUri(pathToURI(newDir)),
			})
			dirRenameMap[filepath.Clean(oldDir)] = filepath.Clean(newDir)
			chosenOldDirs = append(chosenOldDirs, oldDir)

			for oldFile := range movedFiles {
				if isUnder(oldFile, oldDir) {
					coveredByDirRename[oldFile] = true
				}
			}
		}
	}

	// IMPORTANT: Emit renames first, then text edits.
	// VSCode can treat the triggering (open) file specially and may fail to apply
	// text edits if they target an old URI that has already been renamed.
	for _, dr := range dirRenames {
		documentChanges = append(documentChanges, dr)

		oldDir, err := uriToPath(string(dr.OldURI))
		if err == nil && oldDir != "" && oldDir != "." && oldDir != workspaceRoot {
			oldDirs[oldDir] = true
		}
	}

	fileRenames := make([]protocol.RenameFile, 0)
	for _, pl := range plans {
		if !pl.MoveFile {
			continue
		}
		if filepath.Clean(pl.OldExp) == filepath.Clean(pl.NewExp) {
			continue
		}
		if coveredByDirRename[filepath.Clean(pl.OldExp)] {
			continue
		}
		fileRenames = append(fileRenames, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(pathToURI(pl.OldExp)),
			NewURI: protocol.DocumentUri(pathToURI(pl.NewExp)),
		})

		oldDir := filepath.Dir(pl.OldExp)
		if oldDir != "" && oldDir != "." && oldDir != workspaceRoot {
			oldDirs[oldDir] = true
		}
	}
	for _, rf := range fileRenames {
		documentChanges = append(documentChanges, rf)
	}

	mapPathAfterRenames := func(p string) string {
		p = filepath.Clean(p)
		if newP, ok := movedFiles[p]; ok && !coveredByDirRename[p] {
			return filepath.Clean(newP)
		}
		bestOld := ""
		bestNew := ""
		for oldDir, newDir := range dirRenameMap {
			oldDir = filepath.Clean(oldDir)
			prefix := oldDir + string(filepath.Separator)
			if strings.HasPrefix(p, prefix) {
				if len(oldDir) > len(bestOld) {
					bestOld = oldDir
					bestNew = newDir
				}
			}
		}
		if bestOld != "" {
			rel := strings.TrimPrefix(p, bestOld+string(filepath.Separator))
			return filepath.Clean(filepath.Join(bestNew, rel))
		}
		return p
	}

	// Emit text edits targeting final URIs.
	for p, edits := range byPath {
		finalPath := mapPathAfterRenames(p)
		uriStr := pathToURI(finalPath)
		editsAny := make([]any, 0, len(edits))
		sort.Slice(edits, func(i, j int) bool {
			ai := edits[i].Range.Start
			aj := edits[j].Range.Start
			if ai.Line != aj.Line {
				return ai.Line < aj.Line
			}
			return ai.Character < aj.Character
		})
		for _, e := range edits {
			editsAny = append(editsAny, e)
		}
		documentChanges = append(documentChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri(uriStr)},
				Version:                nil,
			},
			Edits: editsAny,
		})
	}

	// Add delete operations for empty directories
	// We need to check from deepest to shallowest to handle nested empty dirs
	dirsToCheck := make([]string, 0, len(oldDirs))
	for dir := range oldDirs {
		dirsToCheck = append(dirsToCheck, dir)
	}

	// Sort by depth (deepest first)
	sort.Slice(dirsToCheck, func(i, j int) bool {
		return strings.Count(dirsToCheck[i], string(filepath.Separator)) > strings.Count(dirsToCheck[j], string(filepath.Separator))
	})

	checkedDirs := make(map[string]bool)
	// When checking whether an existing directory entry will disappear after applying the workspace edit,
	// only treat directory entries as moved if we have an explicit directory rename for them.
	// Per-file renames do not necessarily make the containing directory empty.
	dirRenameOldDirs := make(map[string]bool, len(dirRenames))
	for _, dr := range dirRenames {
		p, err := uriToPath(string(dr.OldURI))
		if err == nil {
			dirRenameOldDirs[filepath.Clean(p)] = true
		}
	}

	movedOldFiles := make(map[string]bool, len(movedFiles))
	for oldPath := range movedFiles {
		movedOldFiles[filepath.Clean(oldPath)] = true
	}

	dirEmptyMemo := map[string]bool{}
	dirEmptySeen := map[string]bool{}
	var dirBecomesEmpty func(dir string) bool
	dirBecomesEmpty = func(dir string) bool {
		dir = filepath.Clean(dir)
		if v, ok := dirEmptyMemo[dir]; ok {
			return v
		}
		if dirEmptySeen[dir] {
			return false
		}
		dirEmptySeen[dir] = true

		entries, err := os.ReadDir(dir)
		if err != nil {
			dirEmptyMemo[dir] = false
			return false
		}
		for _, entry := range entries {
			entryPath := filepath.Join(dir, entry.Name())
			entryPath = filepath.Clean(entryPath)
			if entry.IsDir() {
				if dirRenameOldDirs[entryPath] {
					continue
				}
				if dirBecomesEmpty(entryPath) {
					continue
				}
				dirEmptyMemo[dir] = false
				return false
			}
			if movedOldFiles[entryPath] {
				continue
			}
			dirEmptyMemo[dir] = false
			return false
		}

		dirEmptyMemo[dir] = true
		return true
	}
	for _, dir := range dirsToCheck {
		// Check this directory and all parent directories up to workspace root
		currentDir := dir
		for currentDir != "" && currentDir != "." && currentDir != workspaceRoot {
			if checkedDirs[currentDir] {
				break
			}
			checkedDirs[currentDir] = true

			// Don't delete PSR-4 root directories
			if psr4Roots[filepath.Clean(currentDir)] {
				log.Printf("Skipping PSR-4 root directory: %s", currentDir)
				break
			}

			// Check if directory is empty (or will be empty after the rename operations)
			if dirBecomesEmpty(currentDir) {
				log.Printf("Scheduling deletion of empty directory: %s", currentDir)
				documentChanges = append(documentChanges, protocol.DeleteFile{
					Kind: "delete",
					URI:  protocol.DocumentUri(pathToURI(currentDir)),
					Options: &protocol.DeleteFileOptions{
						Recursive:         boolPtr(false),
						IgnoreIfNotExists: boolPtr(true),
					},
				})
			} else {
				// If this directory is not empty, no need to check parent directories
				break
			}

			currentDir = filepath.Dir(currentDir)
		}
	}

	if len(documentChanges) == 0 {
		return nil, nil
	}

	// Debug: log workspace edit changes to diagnose VSCode applyEdit failures.
	for idx, dc := range documentChanges {
		switch c := dc.(type) {
		case protocol.RenameFile:
			log.Printf("WorkspaceEdit[%d]: rename %s -> %s", idx, c.OldURI, c.NewURI)
		case protocol.DeleteFile:
			log.Printf("WorkspaceEdit[%d]: delete %s", idx, c.URI)
		case protocol.TextDocumentEdit:
			log.Printf("WorkspaceEdit[%d]: textEdit %s", idx, c.TextDocument.URI)
		default:
			log.Printf("WorkspaceEdit[%d]: %T", idx, dc)
		}
	}

	_ = line
	_ = ch

	return map[string]any{
		"oldBase":       oldBase,
		"newBase":       newBase,
		"workspaceEdit": &protocol.WorkspaceEdit{DocumentChanges: documentChanges},
	}, nil
}

func buildMoveClassWorkspaceEdit(
	oldDefinitionFile string,
	newDefinitionFile string,
	definitionSymbol *store.SymbolInfo,
	references []store.UsageInfo,
	newFullName string,
	newNamespace string,
) (*protocol.WorkspaceEdit, error) {
	fileContents := map[string][]byte{}
	oldFullName := ""
	if definitionSymbol != nil {
		oldFullName = definitionSymbol.Name
	}
	readContent := func(path string) ([]byte, error) {
		if b, ok := fileContents[path]; ok {
			return b, nil
		}
		b, err := getFileContent(path)
		if err != nil {
			return nil, err
		}
		fileContents[path] = b
		return b, nil
	}

	byFile := map[string][]protocol.TextEdit{}
	addEdit := func(path string, r protocol.Range, newText string) {
		uri := protocol.DocumentUri(pathToURI(path))
		byFile[string(uri)] = append(byFile[string(uri)], protocol.TextEdit{Range: r, NewText: newText})
	}

	defContent, err := readContent(oldDefinitionFile)
	if err == nil {
		shouldUpdateNamespace := false
		if oldFullName != "" {
			// Update namespace only for PSR-4 compliant files with a single namespace block.
			if analysis.CountNamespaceDefinitions(defContent) == 1 {
				if valid, _ := validatePSR4Compliance(oldDefinitionFile, oldFullName); valid {
					shouldUpdateNamespace = true
				}
			}
		}

		if shouldUpdateNamespace {
			// For move class operations, we update namespace in the old file
			// before the file gets moved
			start, end, ok := analysis.ExtractNamespaceNameByteRange(defContent)
			if ok {
				before := defContent[:start]
				line := bytes.Count(before, []byte("\n"))
				col := start
				if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
					col = start - lastNL - 1
				}
				r := protocol.Range{
					Start: protocol.Position{Line: uint32(line), Character: uint32(col)},
					End:   protocol.Position{Line: uint32(line), Character: uint32(col + (end - start))},
				}
				addEdit(oldDefinitionFile, r, newNamespace)
			}
		}
	}

	aliasByFile := map[string]map[string]string{}
	namespaceByFile := map[string]string{}
	getAliasMap := func(path string) map[string]string {
		if m, ok := aliasByFile[path]; ok {
			return m
		}
		m := map[string]string{}
		content, err := readContent(path)
		if err == nil {
			ns := analysis.ExtractNamespaceAndAliases(content)
			if ns != nil {
				for alias, full := range ns.Aliases {
					m[alias] = full
				}
			}
		}
		aliasByFile[path] = m
		return m
	}
	getNamespace := func(path string) string {
		if ns, ok := namespaceByFile[path]; ok {
			return ns
		}
		ns := ""
		content, err := readContent(path)
		if err == nil {
			info := analysis.ExtractNamespaceAndAliases(content)
			if info != nil {
				ns = strings.TrimSpace(info.Namespace)
			}
		}
		namespaceByFile[path] = ns
		return ns
	}

	addReplaceOffsetEdit := func(path string, startOffset int, endOffset int, newText string) {
		if startOffset < 0 || endOffset < startOffset {
			return
		}
		content, err := readContent(path)
		if err != nil {
			return
		}
		offsetToPoint := func(b []byte, off int) (int, int) {
			if off < 0 {
				off = 0
			}
			if off > len(b) {
				off = len(b)
			}
			before := b[:off]
			line := bytes.Count(before, []byte("\n"))
			col := off
			if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
				col = off - lastNL - 1
			}
			return line, col
		}
		sl, sc := offsetToPoint(content, startOffset)
		el, ec := offsetToPoint(content, endOffset)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
			End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
		}
		addEdit(path, r, newText)
	}

	oldFullName = definitionSymbol.Name
	oldShortName := shortSymbolName(oldFullName)
	newShortName := shortSymbolName(newFullName)
	if oldShortName != "" && newShortName != "" && oldShortName != newShortName {
		if defContent, err := readContent(oldDefinitionFile); err == nil {
			start, end, ok := analysis.ExtractFirstClassNameByteRange(defContent)
			if ok {
				before := defContent[:start]
				line := bytes.Count(before, []byte("\n"))
				col := start
				if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
					col = start - lastNL - 1
				}
				r := protocol.Range{
					Start: protocol.Position{Line: uint32(line), Character: uint32(col)},
					End:   protocol.Position{Line: uint32(line), Character: uint32(col + (end - start))},
				}
				addEdit(oldDefinitionFile, r, newShortName)
			}
		}
	}
	noOpMove := strings.TrimSpace(namespaceOf(oldFullName)) == strings.TrimSpace(newNamespace)
	oldNamespace := strings.TrimSpace(namespaceOf(oldFullName))
	type shortUsage struct {
		full   string
		alias  string
		ranges [][2]int
	}
	oldShortToFullFromMovedFile := map[string]shortUsage{}
	collectOldNamespaceShortUsagesFromMovedFile := func() {
		if noOpMove {
			return
		}
		if strings.TrimSpace(oldNamespace) == "" || strings.TrimSpace(newNamespace) == "" {
			return
		}
		if strings.TrimSpace(oldNamespace) == strings.TrimSpace(newNamespace) {
			return
		}
		content, err := readContent(oldDefinitionFile)
		if err != nil {
			return
		}
		if analysis.CountNamespaceDefinitions(content) > 1 {
			return
		}
		doc, err := analysis.Parse(context.Background(), content, oldDefinitionFile)
		if err != nil || doc == nil || doc.Tree == nil {
			return
		}
		defer doc.Tree.Close()
		syms, err := analysis.ExtractSymbolsTreeSitter(doc)
		if err != nil {
			return
		}
		defined := map[string]struct{}{}
		for _, s := range syms {
			kind := s.Kind
			if kind == analysis.SymbolKindClass || kind == analysis.SymbolKindInterface || kind == analysis.SymbolKindTrait || kind == analysis.SymbolKindEnum {
				fullDef := strings.TrimPrefix(strings.TrimSpace(s.Name), "\\")
				if fullDef != "" {
					defined[fullDef] = struct{}{}
				}
			}
		}
		for _, s := range syms {
			if s.Kind != analysis.SymbolKindUsage {
				continue
			}
			full := strings.TrimPrefix(strings.TrimSpace(s.Name), "\\")
			if full == "" {
				continue
			}
			if _, ok := defined[full]; ok {
				continue
			}
			if strings.TrimSpace(namespaceOf(full)) != strings.TrimSpace(oldNamespace) {
				continue
			}
			short := shortSymbolName(full)
			if short == "" {
				continue
			}
			if strings.Contains(full, "::") || strings.Contains(short, "::") {
				continue
			}
			// Skip self-reference.
			if full == oldFullName {
				continue
			}
			rng := [2]int{int(s.Range.StartByte), int(s.Range.EndByte)}
			entry := oldShortToFullFromMovedFile[short]
			if entry.full == "" {
				entry.full = full
				entry.alias = short
			}
			if entry.full != full {
				continue
			}
			entry.ranges = append(entry.ranges, rng)
			oldShortToFullFromMovedFile[short] = entry
		}
	}
	collectOldNamespaceShortUsagesFromMovedFile()

	ensureGroupUseEdits := func(path string) {
		content, err := readContent(path)
		if err != nil {
			return
		}
		oldNS := namespaceOf(oldFullName)
		newNS := namespaceOf(newFullName)

		ranges := analysis.FindGroupUseBaseRanges(content, oldNS, oldFullName)
		for _, rg := range ranges {
			addReplaceOffsetEdit(path, rg[0], rg[1], newNS)
		}
	}

	ensureGroupUseEdits(oldDefinitionFile)

	ensureUseForMovedFileOldNamespaceShortDeps := func() {
		if noOpMove {
			return
		}
		if strings.TrimSpace(oldNamespace) == "" || strings.TrimSpace(newNamespace) == "" {
			return
		}
		if strings.TrimSpace(oldNamespace) == strings.TrimSpace(newNamespace) {
			return
		}
		if len(oldShortToFullFromMovedFile) == 0 {
			return
		}
		content, err := readContent(oldDefinitionFile)
		if err != nil {
			return
		}
		hasIdentTokenLocal := func(b []byte, tok string) bool {
			if tok == "" {
				return false
			}
			t := []byte(tok)
			isIdent := func(c byte) bool {
				if c >= 'a' && c <= 'z' {
					return true
				}
				if c >= 'A' && c <= 'Z' {
					return true
				}
				if c >= '0' && c <= '9' {
					return true
				}
				return c == '_' || c == '\\'
			}
			for i := 0; i+len(t) <= len(b); i++ {
				if !bytes.Equal(b[i:i+len(t)], t) {
					continue
				}
				if i > 0 && isIdent(b[i-1]) {
					continue
				}
				j := i + len(t)
				if j < len(b) && isIdent(b[j]) {
					continue
				}
				return true
			}
			return false
		}
		aliasMap := getAliasMap(oldDefinitionFile)
		for short, info := range oldShortToFullFromMovedFile {
			full := info.full
			if len(analysis.FindUseClauseNameRanges(content, full)) > 0 {
				continue
			}
			if !hasIdentTokenLocal(content, short) {
				continue
			}
			aliasToUse := short
			if resolved, ok := aliasMap[short]; ok && strings.TrimSpace(resolved) != "" && strings.TrimSpace(resolved) != strings.TrimSpace(full) {
				base := short + "Alias"
				alias := base
				for i := 2; ; i++ {
					if _, exists := aliasMap[alias]; !exists {
						break
					}
					alias = fmt.Sprintf("%s%d", base, i)
				}
				aliasToUse = alias
			}
			off := 0
			lines := bytes.SplitAfter(content, []byte("\n"))
			pos := 0
			afterNamespace := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("namespace ")) {
					afterNamespace = pos + len(ln)
				}
				pos += len(ln)
			}
			if afterNamespace > 0 {
				off = afterNamespace
			}
			pos = 0
			lastUseEnd := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("use ")) {
					lastUseEnd = pos + len(ln)
				}
				pos += len(ln)
			}
			if lastUseEnd > off {
				off = lastUseEnd
			}
			insertText := "use " + full
			if aliasToUse != short {
				insertText += " as " + aliasToUse
			}
			insertText += ";\n"
			addReplaceOffsetEdit(oldDefinitionFile, off, off, insertText)
			aliasMap[aliasToUse] = full
			info.alias = aliasToUse
			if aliasToUse != short {
				for _, rg := range info.ranges {
					addReplaceOffsetEdit(oldDefinitionFile, rg[0], rg[1], aliasToUse)
				}
			}
			oldShortToFullFromMovedFile[short] = info
		}
	}
	ensureUseForMovedFileOldNamespaceShortDeps()

	updateSimpleUse := func(path string) {
		content, err := readContent(path)
		if err != nil {
			return
		}
		locs := analysis.FindUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range locs {
			addReplaceOffsetEdit(path, loc[0], loc[1], newFullName)
		}
		// Also handle group use clauses - replace short name with new short name
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range groupLocs {
			addReplaceOffsetEdit(path, loc[0], loc[1], newShortName)
		}
	}
	updateFullyQualified := func(path string) {
		content, err := readContent(path)
		if err != nil {
			return
		}
		locs := analysis.FindFullyQualifiedNameRanges(content, definitionSymbol.Name)
		for _, loc := range locs {
			addReplaceOffsetEdit(path, loc[0], loc[1], newFullName)
		}
	}
	removeRedundantUseInTargetNamespace := func(path string) {
		// If a file is already in the target namespace, it should use short names and not import itself.
		if noOpMove {
			return
		}
		if strings.TrimSpace(newNamespace) == "" {
			return
		}
		fileNS := strings.TrimSpace(getNamespace(path))
		if filepath.Clean(path) == filepath.Clean(oldDefinitionFile) {
			fileNS = strings.TrimSpace(newNamespace)
		}
		if fileNS != strings.TrimSpace(newNamespace) {
			return
		}
		content, err := readContent(path)
		if err != nil {
			return
		}
		// Compute ranges against original content: at this stage the import might still be the *old* FQN.
		candidates := []string{}
		if oldFullName != "" {
			candidates = append(candidates, oldFullName)
		}
		if newFullName != "" && newFullName != oldFullName {
			candidates = append(candidates, newFullName)
		}
		trimStart := func(start int) int {
			if start <= 0 {
				return 0
			}
			i := start - 1
			for i >= 0 && (content[i] == ' ' || content[i] == '\t') {
				i--
			}
			if i >= 0 && (content[i] == '\n' || content[i] == '\r') {
				newStart := i
				if content[i] == '\n' && i > 0 && content[i-1] == '\r' {
					newStart = i - 1
				}
				return newStart
			}
			return start
		}
		shouldTrim := filepath.Clean(path) == filepath.Clean(oldDefinitionFile)
		for _, full := range candidates {
			locs := analysis.FindSimpleUseDeclarationByteRanges(content, full)
			for _, loc := range locs {
				start := loc[0]
				if shouldTrim {
					start = trimStart(loc[0])
				}
				addReplaceOffsetEdit(path, start, loc[1], "")
			}
		}
		// Remove imports from the same namespace entirely.
		sameNamespaceUseLocs := analysis.FindUseStatementsByNamespace(content, fileNS)
		for _, loc := range sameNamespaceUseLocs {
			start := loc[0]
			if shouldTrim {
				start = trimStart(loc[0])
			}
			addReplaceOffsetEdit(path, start, loc[1], "")
		}
	}

	affected := map[string]struct{}{}
	affected[oldDefinitionFile] = struct{}{}
	for _, ref := range references {
		affected[ref.FilePath] = struct{}{}
	}
	aliasedPhpDocByFile := map[string]string{}
	phpDocInsertedUseByFile := map[string]bool{}
	// Include phpdoc-only files: if phpdoc contains a resolvable short type reference to the symbol,
	// it participates in import/update decisions.
	for path := range affected {
		// already included
		_ = path
	}
	// Expand via scanning other files in workspace root for phpdoc-only references.
	// Keep it conservative: only add files that have resolvable short type refs.
	// This enables updating/adding use statements for phpdoc-only usages.
	_ = filepath.WalkDir(workspaceRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d == nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == ".git" || name == ".idea" || name == ".vscode" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".php") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if analysis.PhpDocHasTypeReference(b, oldFullName) {
			affected[path] = struct{}{}
		}
		return nil
	})

	ensureUseForPhpDocShort := func(path string) {
		if noOpMove {
			return
		}
		if strings.TrimSpace(newNamespace) == "" {
			return
		}
		content, err := readContent(path)
		if err != nil {
			return
		}
		info := analysis.ExtractNamespaceAndAliases(content)
		if info == nil {
			return
		}
		fileNS := strings.Trim(strings.TrimSpace(info.Namespace), "\\")
		if strings.TrimSpace(fileNS) == strings.TrimSpace(newNamespace) {
			return
		}
		// If the file already imports the new target, nothing to do.
		for _, loc := range analysis.FindUseClauseNameRanges(content, newFullName) {
			_ = loc
			return
		}
		aliasMap := getAliasMap(path)

		// If short name is occupied by another symbol, add an aliased import and rewrite phpdoc FQN to the alias.
		if resolved, ok := aliasMap[newShortName]; ok && resolved != "" && resolved != oldFullName {
			// Only do this if the phpdoc has a fully-qualified reference to the moved symbol.
			if !analysis.PhpDocHasTypeReference(content, oldFullName) {
				return
			}
			base := newShortName + "Alias"
			alias := base
			if _, ok := aliasMap[alias]; ok {
				for i := 2; ; i++ {
					cand := fmt.Sprintf("%s%d", base, i)
					if _, exists := aliasMap[cand]; !exists {
						alias = cand
						break
					}
				}
			}

			insertText := "use " + newFullName + " as " + alias + ";\n"
			off := 0
			lines := bytes.SplitAfter(content, []byte("\n"))
			pos := 0
			afterNamespace := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("namespace ")) {
					afterNamespace = pos + len(ln)
				}
				pos += len(ln)
			}
			if afterNamespace > 0 {
				off = afterNamespace
			}
			pos = 0
			lastUseEnd := 0
			for _, ln := range lines {
				trim := bytes.TrimLeft(ln, " \t\r")
				if bytes.HasPrefix(trim, []byte("use ")) {
					lastUseEnd = pos + len(ln)
				}
				pos += len(ln)
			}
			if lastUseEnd > off {
				off = lastUseEnd
			}
			addReplaceOffsetEdit(path, off, off, insertText)

			// Rewrite PHPDoc fully-qualified ref to the alias token.
			aliasedPhpDocByFile[path] = alias
			phpDocAliasEdits := analysis.FindPhpDocEditsForFullyQualifiedSymbolReplacement(content, oldFullName, alias)
			for _, e := range phpDocAliasEdits {
				addReplaceOffsetEdit(path, e.Start, e.End, e.Text)
			}
			return
		}

		// Only add non-aliased import if phpdoc contains resolvable short reference.
		if !analysis.PhpDocHasResolvableShortTypeReference(content, oldFullName) {
			return
		}
		// Insert `use <newFullName>;` after namespace declaration and after any existing use declarations.
		// We do a simple line-based scan to find the last `use` line.
		off := 0
		lines := bytes.SplitAfter(content, []byte("\n"))
		pos := 0
		afterNamespace := 0
		for _, ln := range lines {
			trim := bytes.TrimLeft(ln, " \t\r")
			if bytes.HasPrefix(trim, []byte("namespace ")) {
				afterNamespace = pos + len(ln)
			}
			pos += len(ln)
		}
		if afterNamespace > 0 {
			off = afterNamespace
		}
		pos = 0
		lastUseEnd := 0
		for _, ln := range lines {
			trim := bytes.TrimLeft(ln, " \t\r")
			if bytes.HasPrefix(trim, []byte("use ")) {
				lastUseEnd = pos + len(ln)
			}
			pos += len(ln)
		}
		if lastUseEnd > off {
			off = lastUseEnd
		}
		// Ensure we insert at a line boundary.
		insertText := "use " + newFullName + ";\n"
		addReplaceOffsetEdit(path, off, off, insertText)
		phpDocInsertedUseByFile[path] = true
	}

	ensureUseForShortRefsAfterMove := func(path string) {
		if noOpMove {
			return
		}
		if phpDocInsertedUseByFile[path] {
			return
		}
		if strings.TrimSpace(newNamespace) == "" {
			return
		}
		content, err := readContent(path)
		if err != nil {
			return
		}
		fileNS := strings.Trim(strings.TrimSpace(getNamespace(path)), "\\")
		// Only applies to files that were previously in the old namespace and now need an import.
		if strings.TrimSpace(fileNS) == "" || strings.TrimSpace(oldNamespace) == "" {
			return
		}
		if strings.TrimSpace(fileNS) != strings.TrimSpace(oldNamespace) {
			return
		}
		if strings.TrimSpace(fileNS) == strings.TrimSpace(newNamespace) {
			return
		}
		// If already imports the new full name, nothing to do.
		if len(analysis.FindUseClauseNameRanges(content, newFullName)) > 0 {
			return
		}

		aliasMap := getAliasMap(path)
		// If short name is already used for something else, don't insert a conflicting import.
		if resolved, ok := aliasMap[newShortName]; ok && resolved != "" && resolved != oldFullName {
			return
		}

		// Insert after namespace declaration and after any existing use declarations.
		off := 0
		lines := bytes.SplitAfter(content, []byte("\n"))
		pos := 0
		afterNamespace := 0
		for _, ln := range lines {
			trim := bytes.TrimLeft(ln, " \t\r")
			if bytes.HasPrefix(trim, []byte("namespace ")) {
				afterNamespace = pos + len(ln)
			}
			pos += len(ln)
		}
		if afterNamespace > 0 {
			off = afterNamespace
		}
		pos = 0
		lastUseEnd := 0
		for _, ln := range lines {
			trim := bytes.TrimLeft(ln, " \t\r")
			if bytes.HasPrefix(trim, []byte("use ")) {
				lastUseEnd = pos + len(ln)
			}
			pos += len(ln)
		}
		if lastUseEnd > off {
			off = lastUseEnd
		}
		insertText := "use " + newFullName + ";\n"
		addReplaceOffsetEdit(path, off, off, insertText)
	}

	addUseStatementsForSameFileClasses := func(path string) {
		content, err := readContent(path)
		if err != nil {
			return
		}

		// Находим все классы в перемещаемом файле
		movedFileContent, err := readContent(oldDefinitionFile)
		if err != nil {
			return
		}

		doc, parseErr := analysis.Parse(context.Background(), movedFileContent, "")
		if parseErr != nil || doc == nil || doc.Tree == nil {
			return
		}
		defer doc.Tree.Close()

		root := doc.Tree.RootNode()
		if root == nil {
			return
		}

		// Собираем все классы в перемещаемом файле, кроме главного класса
		var classesInMovedFile []string
		var walk func(n *treesitter.Node)
		walk = func(n *treesitter.Node) {
			if n == nil {
				return
			}
			if n.Kind() == "class_declaration" || n.Kind() == "interface_declaration" || n.Kind() == "trait_declaration" {
				// Получаем имя класса
				for i := uint(0); i < n.ChildCount(); i++ {
					child := n.Child(i)
					if child.Kind() == "name" {
						r := child.Range()
						className := string(movedFileContent[r.StartByte:r.EndByte])
						if className != shortSymbolName(definitionSymbol.Name) {
							classesInMovedFile = append(classesInMovedFile, className)
						}
						break
					}
				}
			}
			for i := uint(0); i < n.ChildCount(); i++ {
				walk(n.Child(i))
			}
		}

		walk(root)

		// Для каждого класса в перемещаемом файле, добавляем use statement в текущем файле если он используется
		for _, className := range classesInMovedFile {
			// If this short name is already imported (even from the old namespace), don't add another import.
			aliasMap := getAliasMap(path)
			if resolved, ok := aliasMap[className]; ok && resolved != "" {
				continue
			}
			// Проверяем, используется ли класс в текущем файле
			if bytes.Contains(content, []byte("new "+className)) ||
				bytes.Contains(content, []byte(className+"::")) {

				// Добавляем use statement для классов из того же файла, если они используются в главном классе
				// или для классов из других файлов
				// Добавляем use statement
				fullClassName := newNamespace + "\\" + className
				insertText := "use " + fullClassName + ";\n"

				// Находим место для вставки после namespace
				lines := bytes.SplitAfter(content, []byte("\n"))
				off := 0
				pos := 0
				afterNamespace := 0
				for _, ln := range lines {
					trim := bytes.TrimLeft(ln, " \t\r")
					if bytes.HasPrefix(trim, []byte("namespace ")) {
						afterNamespace = pos + len(ln)
					}
					pos += len(ln)
				}
				if afterNamespace > 0 {
					off = afterNamespace
				}
				pos = 0
				lastUseEnd := 0
				for _, ln := range lines {
					trim := bytes.TrimLeft(ln, " \t\r")
					if bytes.HasPrefix(trim, []byte("use ")) {
						lastUseEnd = pos + len(ln)
					}
					pos += len(ln)
				}
				if lastUseEnd > off {
					off = lastUseEnd
				}

				addReplaceOffsetEdit(path, off, off, insertText)
			}
		}
	}

	for path := range affected {
		updateSimpleUse(path)
		updateFullyQualified(path)
		removeRedundantUseInTargetNamespace(path)
		addUseStatementsForSameFileClasses(path)
		ensureGroupUseEdits(path)
		ensureUseForPhpDocShort(path)
	}

	needsShortRefUse := map[string]bool{}
	hasIdentToken := func(b []byte, tok string) bool {
		if tok == "" {
			return false
		}
		t := []byte(tok)
		isIdent := func(c byte) bool {
			if c >= 'a' && c <= 'z' {
				return true
			}
			if c >= 'A' && c <= 'Z' {
				return true
			}
			if c >= '0' && c <= '9' {
				return true
			}
			return c == '_' || c == '\\'
		}
		for i := 0; i+len(t) <= len(b); i++ {
			if !bytes.Equal(b[i:i+len(t)], t) {
				continue
			}
			if i > 0 && isIdent(b[i-1]) {
				continue
			}
			j := i + len(t)
			if j < len(b) && isIdent(b[j]) {
				continue
			}
			return true
		}
		return false
	}

	for _, ref := range references {
		path := ref.FilePath
		content, err := readContent(path)
		if err != nil {
			continue
		}
		// If the file is already in the target namespace, keep short usages as-is.
		inTargetNamespace := strings.TrimSpace(newNamespace) != "" && strings.TrimSpace(getNamespace(path)) == strings.TrimSpace(newNamespace)
		aliasMap := getAliasMap(path)
		fileNS := strings.TrimSpace(getNamespace(path))

		startLine := ref.Line - 1
		endLine := ref.EndLine - 1
		if startLine < 0 || endLine < startLine {
			continue
		}
		start := pointToOffset(content, startLine, ref.Col)
		end := pointToOffset(content, endLine, ref.EndCol)
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}

		oldText := string(content[start:end])
		// Avoid overlapping edits in import lines; imports are handled by updateSimpleUse / ensureGroupUseEdits.
		lineStart := bytes.LastIndex(content[:start], []byte("\n")) + 1
		lineEnd := bytes.Index(content[start:], []byte("\n"))
		if lineEnd < 0 {
			lineEnd = len(content)
		} else {
			lineEnd = start + lineEnd
		}
		trimLine := bytes.TrimLeft(content[lineStart:lineEnd], " \t\r")
		if bytes.HasPrefix(trimLine, []byte("use ")) {
			continue
		}
		if analysis.IsOffsetInsideUseDeclaration(content, start) {
			continue
		}
		if inTargetNamespace {
			// Qualified occurrences were already handled by updateFullyQualified.
			continue
		}

		// If DB coordinates are slightly off (index stale), rely on namespace+token presence to decide `use` insertion.
		if !noOpMove && strings.TrimSpace(fileNS) == strings.TrimSpace(oldNamespace) {
			if resolved, ok := aliasMap[oldShortName]; !ok || strings.TrimSpace(resolved) == "" {
				if oldText != oldShortName && hasIdentToken(content, oldShortName) {
					needsShortRefUse[path] = true
				}
			}
		}

		// If this is a short-name reference from a file that used to be in the old namespace,
		// and there is no explicit import/alias for it, we need to add a new `use newFullName;`.
		if !noOpMove && strings.TrimSpace(fileNS) != "" && strings.TrimSpace(oldNamespace) != "" {
			if strings.TrimSpace(fileNS) == strings.TrimSpace(oldNamespace) {
				if oldText == oldShortName {
					if resolved, ok := aliasMap[oldShortName]; !ok || strings.TrimSpace(resolved) == "" {
						needsShortRefUse[path] = true
					}
				}
			}
		}

		replacement := newShortName
		if strings.Contains(oldText, "\\") {
			replacement = newFullName
			if strings.HasPrefix(oldText, "\\") {
				replacement = "\\" + replacement
			}
		} else {
			if oldShortName == newShortName {
				// Namespace-only move: keep short usages untouched and rely on updated imports.
				continue
			}
			if resolved, ok := aliasMap[oldText]; ok && resolved != "" {
				if resolved == oldFullName {
					// If oldText is an explicit alias (use A\Foo as X), we must not rename X usages.
					// But if oldText is the natural short name imported by `use A\Foo;`, it should be renamed.
					if oldText != shortSymbolName(oldFullName) {
						continue
					}
				}
			}
		}

		r := protocol.Range{
			Start: protocol.Position{Line: uint32(ref.Line - 1), Character: uint32(ref.Col)},
			End:   protocol.Position{Line: uint32(ref.EndLine - 1), Character: uint32(ref.EndCol)},
		}
		addEdit(path, r, replacement)
	}

	for path, need := range needsShortRefUse {
		if !need {
			continue
		}
		ensureUseForShortRefsAfterMove(path)
	}

	// PHPDoc edits for affected files (resolvable refs only)
	for path := range affected {
		if _, ok := aliasedPhpDocByFile[path]; ok {
			// Already handled via explicit alias rewrite; do not rewrite to new FQN.
			continue
		}
		content, err := readContent(path)
		if err != nil {
			continue
		}
		edits := analysis.FindPhpDocEditsForSymbol(content, oldFullName, newFullName)
		for _, e := range edits {
			addReplaceOffsetEdit(path, e.Start, e.End, e.Text)
		}
	}

	var documentChanges []any
	for uriStr, edits := range byFile {
		sort.Slice(edits, func(i, j int) bool {
			ai := edits[i].Range.Start
			aj := edits[j].Range.Start
			if ai.Line != aj.Line {
				return ai.Line < aj.Line
			}
			return ai.Character < aj.Character
		})

		editsAny := make([]any, 0, len(edits))
		for _, e := range edits {
			editsAny = append(editsAny, e)
		}

		documentChanges = append(documentChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri(uriStr)},
				Version:                nil,
			},
			Edits: editsAny,
		})
	}

	if filepath.Clean(oldDefinitionFile) != filepath.Clean(newDefinitionFile) {
		documentChanges = append(documentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(pathToURI(oldDefinitionFile)),
			NewURI: protocol.DocumentUri(pathToURI(newDefinitionFile)),
		})

		mappings, err := parsePSR4Mappings(workspaceRoot)
		if err == nil {
			psr4Roots := make(map[string]bool)
			for _, m := range mappings {
				for _, dir := range m.Dirs {
					rootPath := filepath.Join(workspaceRoot, dir)
					psr4Roots[filepath.Clean(rootPath)] = true
				}
			}

			movedFileName := filepath.Base(oldDefinitionFile)
			curDir := filepath.Dir(oldDefinitionFile)
			for curDir != "" && curDir != "." && curDir != workspaceRoot {
				if psr4Roots[filepath.Clean(curDir)] {
					break
				}

				entries, err := os.ReadDir(curDir)
				if err != nil {
					break
				}
				isEmptyAfterMove := true
				for _, e := range entries {
					if e.Name() == movedFileName {
						continue
					}
					// Any other entry means directory will not be empty.
					isEmptyAfterMove = false
					break
				}

				if !isEmptyAfterMove {
					break
				}

				documentChanges = append(documentChanges, protocol.DeleteFile{
					Kind: "delete",
					URI:  protocol.DocumentUri(pathToURI(curDir)),
					Options: &protocol.DeleteFileOptions{
						Recursive:         boolPtr(false),
						IgnoreIfNotExists: boolPtr(true),
					},
				})

				curDir = filepath.Dir(curDir)
			}
		}
	}

	if len(documentChanges) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	return &protocol.WorkspaceEdit{DocumentChanges: documentChanges}, nil
}
