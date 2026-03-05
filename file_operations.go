package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	treesitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
	"github.com/viktorprogger/php-lsp-go/pkg/store"
)

// Константы для файловых операций
const (
	PHPFileExtension   = ".php"
	FileURIScheme      = "file://"
	NamespaceSeparator = "\\"
	OperationTimeout   = 30 * time.Second // Таймаут для долгих операций
)

// Имена директорий, которые следует пропускать при сканировании
var SkipDirectories = []string{
	"vendor",
	".git",
	".idea",
	".vscode",
	"node_modules",
}

// logAndSkipError логирует ошибку и возвращает nil для продолжения выполнения
func logAndSkipError(operation string, err error) {
	if err != nil {
		log.Printf("Skipping %s due to error: %v", operation, err)
	}
}

// logAndReturnError логирует ошибку и возвращает ее
func logAndReturnError(operation string, err error) error {
	if err != nil {
		log.Printf("Error in %s: %v", operation, err)
	}
	return err
}

// isPathWithinWorkspace проверяет, что путь находится внутри workspace root с защитой от path traversal
func isPathWithinWorkspace(path, workspaceRoot string) bool {
	if workspaceRoot == "" {
		return false
	}

	// Нормализуем пути
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(workspaceRoot)

	// Используем filepath.Rel для безопасной проверки
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}

	// Путь не должен выходить за пределы root (не должен начинаться с "..")
	return !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// validatePSR4Compliance проверяет, что файл соответствует PSR-4 автозагрузке
func validatePSR4Compliance(filePath, fullName string) (bool, error) {
	if workspaceRoot == "" {
		return false, fmt.Errorf("workspace root is not set")
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		return false, fmt.Errorf("failed to parse PSR-4 mappings: %w", err)
	}

	// Получаем все возможные PSR-4 пути для этого имени класса
	expectedPaths := psr4ExpectedPaths(workspaceRoot, mappings, fullName)
	if len(expectedPaths) == 0 {
		return false, fmt.Errorf("cannot determine PSR-4 path for %s", fullName)
	}

	cleanFilePath := filepath.Clean(filePath)
	log.Printf("PSR-4 validation for %s:", fullName)
	log.Printf("  Current path: %s", cleanFilePath)
	log.Printf("  Expected paths: %v", expectedPaths)

	// Проверяем, совпадает ли текущий путь с одним из ожидаемых
	for _, expectedPath := range expectedPaths {
		cleanExpectedPath := filepath.Clean(expectedPath)
		if cleanFilePath == cleanExpectedPath {
			log.Printf("  ✓ Path matches PSR-4: %s", cleanExpectedPath)
			return true, nil
		}
	}

	// Если ни один путь не совпал, возвращаем ошибку со всеми возможными вариантами
	var expectedPathsStr []string
	for _, path := range expectedPaths {
		expectedPathsStr = append(expectedPathsStr, path)
	}
	errMsg := fmt.Sprintf("file %s does not follow PSR-4 (expected one of: %s)", filePath, strings.Join(expectedPathsStr, ", "))
	log.Printf("  ✗ PSR-4 validation failed: %s", errMsg)
	return false, fmt.Errorf("file %s does not follow PSR-4 (expected one of: %s)", filePath, strings.Join(expectedPathsStr, ", "))
}

func WorkspaceWillRenameFiles(context *glsp.Context, params *protocol.RenameFilesParams) (*protocol.WorkspaceEdit, error) {
	log.Printf("workspaceWillRenameFiles called with %d file operations", len(params.Files))

	// Валидация входных параметров
	if params == nil {
		return nil, fmt.Errorf("params cannot be nil")
	}

	if len(params.Files) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	if indexerInstance == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	var allDocumentChanges []any
	processedFiles := make(map[string]bool)

	for _, fileOp := range params.Files {
		oldURI := string(fileOp.OldURI)
		newURI := string(fileOp.NewURI)

		// Валидация URI
		if oldURI == "" || newURI == "" {
			log.Printf("Skipping file operation with empty URI: old=%s, new=%s", oldURI, newURI)
			continue
		}

		if processedFiles[oldURI] {
			continue
		}
		processedFiles[oldURI] = true

		oldPath, err := uriToPath(oldURI)
		if err != nil {
			log.Printf("failed to parse old URI %s: %v", fileOp.OldURI, err)
			continue
		}

		newPath, err := uriToPath(newURI)
		if err != nil {
			log.Printf("failed to parse new URI %s: %v", fileOp.NewURI, err)
			continue
		}

		log.Printf("Processing rename: %s -> %s", oldPath, newPath)

		// Проверяем, существует ли старый файл
		if _, err := os.Stat(oldPath); os.IsNotExist(err) {
			log.Printf("Old file does not exist: %s", oldPath)
			continue
		}

		// Определяем, это файл или директория
		info, err := os.Stat(oldPath)
		if err != nil {
			log.Printf("Failed to stat %s: %v", oldPath, err)
			continue
		}

		isDir := info.IsDir()
		log.Printf("Path %s is directory: %v", oldPath, isDir)

		var edit *protocol.WorkspaceEdit
		if isDir {
			edit, err = handleFolderRename(oldPath, newPath)
		} else {
			edit, err = handleFileRename(oldPath, newPath)
		}

		if err != nil {
			log.Printf("Failed to handle rename of %s: %v", oldPath, err)
			continue
		}

		if edit != nil && len(edit.DocumentChanges) > 0 {
			allDocumentChanges = append(allDocumentChanges, edit.DocumentChanges...)
		} else {
		}
	}

	// IMPORTANT: In workspace/willRenameFiles the client (VS Code) performs the actual rename.
	// Returning resource operations (RenameFile/DeleteFile/CreateFile) here can cause recursive
	// rename events. We only return text edits.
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
	log.Printf("Returning WorkspaceEdit with %d document changes", len(result.DocumentChanges))

	// Отладочный лог структуры
	for i, dc := range result.DocumentChanges {
		switch v := dc.(type) {
		case protocol.TextDocumentEdit:
			log.Printf("Change %d: TextDocumentEdit for %s with %d edits", i, v.TextDocument.URI, len(v.Edits))
		case protocol.RenameFile:
			log.Printf("Change %d: RenameFile %s -> %s", i, v.OldURI, v.NewURI)
		default:
			log.Printf("Change %d: Unknown type %T", i, v)
		}
	}

	return result, nil
}

func WorkspaceDidRenameFiles(context *glsp.Context, params *protocol.RenameFilesParams) error {
	log.Printf("workspaceDidRenameFiles called with %d file operations", len(params.Files))

	// Валидация входных параметров
	if params == nil {
		return fmt.Errorf("params cannot be nil")
	}

	if indexerInstance == nil {
		return nil
	}

	var reindexErrors []error

	for _, fileOp := range params.Files {
		oldURI := string(fileOp.OldURI)
		newURI := string(fileOp.NewURI)

		// Валидация URI
		if oldURI == "" || newURI == "" {
			log.Printf("Skipping file operation with empty URI: old=%s, new=%s", oldURI, newURI)
			continue
		}

		oldPath, err := uriToPath(oldURI)
		if err != nil {
			log.Printf("Failed to convert old URI to path: %v", err)
			continue
		}

		newPath, err := uriToPath(newURI)
		if err != nil {
			log.Printf("Failed to convert new URI to path: %v", err)
			continue
		}

		// Валидация путей
		if oldPath == "" || newPath == "" {
			log.Printf("Skipping file operation with empty path: old=%s, new=%s", oldPath, newPath)
			continue
		}

		if oldPath == newPath {
			log.Printf("Skipping file operation where old and new paths are identical: %s", oldPath)
			continue
		}

		oldPath = filepath.Clean(oldPath)
		newPath = filepath.Clean(newPath)

		// Проверяем, что новый путь находится в workspace
		if !isPathWithinWorkspace(newPath, workspaceRoot) {
			log.Printf("New path %s is outside workspace root %s, skipping", newPath, workspaceRoot)
			continue
		}

		isDir := isDirectory(newPath)

		if isDir {
			phpFiles, err := listPhpFilesRecursively(newPath)
			if err != nil {
				log.Printf("Failed to list PHP files in %s: %v", newPath, err)
				reindexErrors = append(reindexErrors, fmt.Errorf("failed to list PHP files in %s: %w", newPath, err))
				continue
			}

			for _, phpFile := range phpFiles {
				if err := indexerInstance.ReindexFile(phpFile); err != nil {
					log.Printf("Failed to reindex file %s: %v", phpFile, err)
					reindexErrors = append(reindexErrors, fmt.Errorf("failed to reindex file %s: %w", phpFile, err))
				}
			}
		} else {
			if strings.HasSuffix(strings.ToLower(newPath), PHPFileExtension) {
				if err := indexerInstance.ReindexFile(newPath); err != nil {
					log.Printf("Failed to reindex file %s: %v", newPath, err)
					reindexErrors = append(reindexErrors, fmt.Errorf("failed to reindex file %s: %w", newPath, err))
				}
			}
		}
	}

	// Если были ошибки реиндексации, возвращаем агрегированную ошибку
	if len(reindexErrors) > 0 {
		return fmt.Errorf("reindex failed for %d files: %w", len(reindexErrors), reindexErrors[0])
	}

	return nil
}

// getFileContent получает актуальное содержимое файла из редактора или с диска
func getFileContent(filePath string) ([]byte, error) {
	uri := protocol.DocumentUri(pathToURI(filePath))
	return readCurrentDocumentContent(uri, filePath)
}

// findUseStatementReplacements находит замены только в use statements, не в namespace_definition
func findUseStatementReplacements(content []byte, oldBase string) [][2]int {
	oldBase = strings.Trim(oldBase, "\\")
	if len(content) == 0 || oldBase == "" {
		return nil
	}

	doc, err := analysis.Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	seen := map[[2]int]struct{}{}
	out := make([][2]int, 0, 16)
	add := func(start, end int) {
		if start < 0 || end < start || end > len(content) {
			return
		}
		key := [2]int{start, end}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}

	matchNode := func(n *treesitter.Node) {
		if n == nil {
			return
		}
		r := n.Range()
		nStart := int(r.StartByte)
		nEnd := int(r.EndByte)
		if nStart < 0 || nEnd > len(content) || nEnd <= nStart {
			return
		}
		text := strings.TrimPrefix(strings.TrimSpace(string(content[nStart:nEnd])), "\\")
		if len(text) < len(oldBase) {
			return
		}
		if text[:len(oldBase)] != oldBase {
			return
		}
		if len(text) > len(oldBase) {
			next := text[len(oldBase)]
			if next != '\\' {
				return
			}
		}
		add(nStart, nStart+len(oldBase))
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}

		// Ищем только use statements, не namespace definitions
		if n.Kind() == "namespace_use_declaration" {
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
					matchNode(c)
				}
			}
		}

		// Рекурсивно обходим дочерние узлы
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}

	walk(root)
	return out
}

// findUseStatementReplacementsForClass находит замены для конкретного класса в use statements
func findUseStatementReplacementsForClass(content []byte, oldFullName, newFullName string) [][2]int {
	if len(content) == 0 || oldFullName == "" {
		return nil
	}

	doc, err := analysis.Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	seen := map[[2]int]struct{}{}
	out := make([][2]int, 0, 16)
	add := func(start, end int) {
		if start < 0 || end < start || end > len(content) {
			return
		}
		key := [2]int{start, end}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}

	matchNode := func(n *treesitter.Node) {
		if n == nil {
			return
		}
		r := n.Range()
		nStart := int(r.StartByte)
		nEnd := int(r.EndByte)
		if nStart < 0 || nEnd > len(content) || nEnd <= nStart {
			return
		}
		text := strings.TrimSpace(string(content[nStart:nEnd]))
		// Сравниваем полное имя класса (без начального \)
		text = strings.TrimPrefix(text, "\\")

		if text == oldFullName {
			add(nStart, nEnd)
		}
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}

		// Ищем только use statements, не namespace definitions
		if n.Kind() == "namespace_use_declaration" {
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "namespace_use_clause" || c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
					matchNode(c)
				}
			}
		}

		// Рекурсивно обходим дочерние узлы
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}

	walk(root)
	return out
}

func isDirectory(path string) bool {
	info, err := os.Lstat(path) // Используем Lstat для проверки символических ссылок
	if err != nil {
		return false
	}

	// Если это символическая ссылка, не следуем ей
	if info.Mode()&os.ModeSymlink != 0 {
		return false
	}

	return info.IsDir()
}

func listPhpFilesRecursively(root string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), OperationTimeout)
	defer cancel()

	var phpFiles []string

	// Проверяем, что root существует и является директорией
	rootInfo, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("failed to stat root directory %s: %w", root, err)
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("root path %s is not a directory", root)
	}

	done := make(chan error, 1)

	go func() {
		err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			// Проверяем контекст
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			if err != nil {
				// Логируем ошибку, но продолжаем обход
				log.Printf("Error accessing path %s: %v", path, err)
				return nil
			}

			// Проверка на символические ссылки для предотвращения зацикливания
			if d.Type()&os.ModeSymlink != 0 {
				log.Printf("Skipping symbolic link: %s", path)
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			if d.IsDir() {
				if shouldSkipDirectory(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}

			if strings.HasSuffix(strings.ToLower(d.Name()), PHPFileExtension) {
				phpFiles = append(phpFiles, path)
			}

			return nil
		})
		done <- err
	}()

	// Ждем завершения или таймаута
	select {
	case err := <-done:
		return phpFiles, err
	case <-ctx.Done():
		return phpFiles, fmt.Errorf("operation timed out after %v", OperationTimeout)
	}
}

func shouldSkipDirectory(name string) bool {
	for _, skipDir := range SkipDirectories {
		if name == skipDir {
			return true
		}
	}
	return false
}

func handleFileRename(oldPath, newPath string) (*protocol.WorkspaceEdit, error) {
	oldDir := filepath.Dir(oldPath)
	newDir := filepath.Dir(newPath)
	oldBase := strings.TrimSuffix(filepath.Base(oldPath), PHPFileExtension)
	newBase := strings.TrimSuffix(filepath.Base(newPath), PHPFileExtension)

	isSameDir := filepath.Clean(oldDir) == filepath.Clean(newDir)
	isRename := oldBase != newBase

	if isSameDir && isRename {
		return handleFileRenameInPlace(oldPath, newPath, oldBase, newBase)
	} else if !isSameDir {
		return handleFileMove(oldPath, newPath, oldBase, newBase)
	}

	return &protocol.WorkspaceEdit{}, nil
}

func handleFileRenameInPlace(oldPath, newPath, oldClassName, newClassName string) (*protocol.WorkspaceEdit, error) {
	content, err := getFileContent(oldPath)
	if err != nil {
		return nil, err
	}

	if analysis.CountNamespaceDefinitions(content) > 1 {
		log.Printf("File %s has multiple namespace blocks, skipping", oldPath)
		return &protocol.WorkspaceEdit{}, nil
	}

	nsInfo := analysis.ExtractNamespaceAndAliases(content)
	if nsInfo == nil {
		log.Printf("No namespace info for %s, skipping", oldPath)
		return &protocol.WorkspaceEdit{}, nil
	}

	ns := strings.Trim(strings.TrimSpace(nsInfo.Namespace), NamespaceSeparator)

	oldFullName := oldClassName
	if ns != "" {
		oldFullName = ns + NamespaceSeparator + oldClassName
	}

	newFullName := newClassName
	if ns != "" {
		newFullName = ns + NamespaceSeparator + newClassName
	}

	// Проверяем PSR-4 соответствие для старого файла
	if valid, err := validatePSR4Compliance(oldPath, oldFullName); !valid {
		log.Printf("PSR-4 validation failed for old file: %v", err)
		return &protocol.WorkspaceEdit{}, nil
	}

	// Проверяем PSR-4 соответствие для нового файла
	if valid, err := validatePSR4Compliance(newPath, newFullName); !valid {
		log.Printf("PSR-4 validation failed for new file: %v", err)
		return &protocol.WorkspaceEdit{}, nil
	}

	symbol, err := indexerInstance.FindSymbolByName(oldFullName)
	if err != nil || symbol == nil {
		// Index can be stale when the user moves files manually without reindexing.
		// Still proceed with namespace/use updates using a synthesized symbol, but references may be incomplete.
		log.Printf("Symbol %s not found in index; proceeding with synthesized symbol", oldFullName)
		symbol = &store.SymbolInfo{Name: oldFullName}
	}

	refs, err := indexerInstance.FindReferences(oldFullName)
	if err != nil {
		log.Printf("Failed to find references for %s: %v", oldFullName, err)
		refs = []store.UsageInfo{}
	}

	return buildRenameWorkspaceEdit(oldPath, symbol, refs, newFullName, newClassName)
}

func handleFileMove(oldPath, newPath, oldClassName, newClassName string) (*protocol.WorkspaceEdit, error) {
	content, err := getFileContent(oldPath)
	if err != nil {
		return nil, err
	}

	if analysis.CountNamespaceDefinitions(content) > 1 {
		log.Printf("File %s has multiple namespace blocks, skipping", oldPath)
		return &protocol.WorkspaceEdit{}, nil
	}

	nsInfo := analysis.ExtractNamespaceAndAliases(content)
	if nsInfo == nil {
		log.Printf("No namespace info for %s, skipping", oldPath)
		return &protocol.WorkspaceEdit{}, nil
	}

	oldNS := strings.Trim(strings.TrimSpace(nsInfo.Namespace), NamespaceSeparator)

	log.Printf("File move analysis:")
	log.Printf("  Old path: %s", oldPath)
	log.Printf("  New path: %s", newPath)
	log.Printf("  Old class name: %s", oldClassName)
	log.Printf("  New class name: %s", newClassName)
	log.Printf("  Namespace from file: '%s'", oldNS)

	oldFullName := oldClassName
	if oldNS != "" {
		oldFullName = oldNS + NamespaceSeparator + oldClassName
	}
	log.Printf("  Computed old full name: '%s'", oldFullName)

	// Проверяем PSR-4 соответствие для старого файла
	if valid, err := validatePSR4Compliance(oldPath, oldFullName); !valid {
		log.Printf("PSR-4 validation failed for old file: %v", err)
		return &protocol.WorkspaceEdit{}, nil
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		return &protocol.WorkspaceEdit{}, nil
	}

	newFullName, newNS, err := inferNewFullNameFromPath(newPath, newClassName, mappings)
	if err != nil {
		log.Printf("Cannot infer new namespace for %s: %v", newPath, err)
		return &protocol.WorkspaceEdit{}, nil
	}
	log.Printf("  Inferred new full name: '%s'", newFullName)
	log.Printf("  Inferred new namespace: '%s'", newNS)

	// Сравниваем неймспейсы
	if oldNS == newNS {
		log.Printf("  Namespaces are the same, no namespace update needed")
	} else {
		log.Printf("  Namespaces differ: '%s' -> '%s'", oldNS, newNS)
	}

	// Проверяем PSR-4 соответствие для нового файла
	if valid, err := validatePSR4Compliance(newPath, newFullName); !valid {
		log.Printf("PSR-4 validation failed for new file: %v", err)
		return &protocol.WorkspaceEdit{}, nil
	}

	symbol, err := indexerInstance.FindSymbolByName(oldFullName)
	if err != nil || symbol == nil {
		// Index can be stale when the user moves files manually without reindexing.
		// Still proceed with namespace/use updates using a synthesized symbol, but references may be incomplete.
		log.Printf("Symbol %s not found in index; proceeding with synthesized symbol", oldFullName)
		symbol = &store.SymbolInfo{Name: oldFullName}
	}

	refs, err := indexerInstance.FindReferences(oldFullName)
	if err != nil {
		log.Printf("Failed to find references for %s: %v", oldFullName, err)
		refs = []store.UsageInfo{}
	}

	// Если неймспейс изменился, всегда используем buildMoveClassWorkspaceEdit для обновления неймспейса
	if oldNS != newNS {
		edit, err := buildMoveClassWorkspaceEdit(oldPath, newPath, symbol, refs, newFullName, newNS)
		if err != nil {
			return &protocol.WorkspaceEdit{}, err
		}

		// Добавляем RenameFile операцию для перемещения файла
		if edit != nil {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(pathToURI(oldPath)),
					NewURI: protocol.DocumentUri(pathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		return edit, nil
	}

	// Если неймспейс не изменился, но имя класса изменилось, обрабатываем переименование
	if oldClassName != newClassName {
		// Получаем workspace edit для перемещения (без изменения неймспейса)
		moveEdit, err := buildMoveClassWorkspaceEdit(oldPath, newPath, symbol, refs, newFullName, newNS)
		if err != nil {
			return &protocol.WorkspaceEdit{}, err
		}

		// Добавляем текстовый редакт для переименования класса в новом файле
		foundTextEdit := false
		if moveEdit != nil && len(moveEdit.DocumentChanges) > 0 {
			// Ищем TextDocumentEdit для нового файла
			for i, change := range moveEdit.DocumentChanges {
				if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
					if string(textEdit.TextDocument.URI) == pathToURI(newPath) {
						// Добавляем редакт для переименования класса
						declRange := protocol.Range{
							Start: protocol.Position{Line: uint32(symbol.Line - 1), Character: uint32(symbol.Col)},
							End:   protocol.Position{Line: uint32(symbol.EndLine - 1), Character: uint32(symbol.EndCol)},
						}

						// Конвертируем edits в правильный формат
						edits := make([]any, len(textEdit.Edits))
						copy(edits, textEdit.Edits)

						// Добавляем редакт для имени класса
						edits = append(edits, protocol.TextEdit{
							Range:   declRange,
							NewText: newClassName,
						})

						// Обновляем TextDocumentEdit
						moveEdit.DocumentChanges[i] = protocol.TextDocumentEdit{
							TextDocument: textEdit.TextDocument,
							Edits:        edits,
						}
						foundTextEdit = true
						break
					}
				}
			}
		}

		// Если TextDocumentEdit для нового файла не найден, создаем его
		if !foundTextEdit {
			declRange := protocol.Range{
				Start: protocol.Position{Line: uint32(symbol.Line - 1), Character: uint32(symbol.Col)},
				End:   protocol.Position{Line: uint32(symbol.EndLine - 1), Character: uint32(symbol.EndCol)},
			}

			// Создаем новый TextDocumentEdit только с редактом для имени класса
			moveEdit.DocumentChanges = append(moveEdit.DocumentChanges, protocol.TextDocumentEdit{
				TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
					TextDocumentIdentifier: protocol.TextDocumentIdentifier{
						URI: protocol.DocumentUri(pathToURI(newPath)),
					},
					Version: nil,
				},
				Edits: []any{
					protocol.TextEdit{
						Range:   declRange,
						NewText: newClassName,
					},
				},
			})
		}

		return moveEdit, nil
	}

	// Если ни неймспейс, ни имя класса не изменились, возвращаем пустой edit
	return &protocol.WorkspaceEdit{}, nil
}

func inferNewFullNameFromPath(newPath, className string, mappings []psr4Mapping) (string, string, error) {
	newPath = filepath.Clean(newPath)

	for _, m := range mappings {
		for _, dir := range m.Dirs {
			rootDir := filepath.Join(workspaceRoot, dir)
			rootDir = filepath.Clean(rootDir)

			if !strings.HasPrefix(newPath, rootDir+string(filepath.Separator)) {
				continue
			}

			relPath := strings.TrimPrefix(newPath, rootDir+string(filepath.Separator))
			relPath = strings.TrimSuffix(relPath, ".php")

			nsParts := strings.Split(filepath.ToSlash(filepath.Dir(relPath)), "/")
			var validParts []string
			for _, part := range nsParts {
				if part != "" && part != "." {
					validParts = append(validParts, part)
				}
			}

			ns := m.Prefix
			if len(validParts) > 0 {
				ns = strings.TrimSuffix(m.Prefix, NamespaceSeparator) + NamespaceSeparator + strings.Join(validParts, NamespaceSeparator)
			}
			ns = strings.Trim(ns, NamespaceSeparator)

			fullName := className
			if ns != "" {
				fullName = ns + NamespaceSeparator + className
			}

			return fullName, ns, nil
		}
	}

	return "", "", fmt.Errorf("no PSR-4 mapping found for path %s", newPath)
}

func handleFolderRename(oldPath, newPath string) (*protocol.WorkspaceEdit, error) {
	// Получаем все PHP файлы в папке
	allPhpFiles, err := listPhpFilesRecursively(oldPath)
	if err != nil {
		return nil, err
	}

	if len(allPhpFiles) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	mappings, err := parsePSR4Mappings(workspaceRoot)
	if err != nil {
		return &protocol.WorkspaceEdit{}, nil
	}

	// Создаем операции переименования для ВСЕХ файлов (включая non-PSR4 и multi-namespace)
	var documentChanges []any
	for _, oldFilePath := range allPhpFiles {
		relPath := strings.TrimPrefix(oldFilePath, oldPath)
		relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
		newFilePath := filepath.Join(newPath, relPath)

		// Добавляем операцию переименования файла
		documentChanges = append(documentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(pathToURI(oldFilePath)),
			NewURI: protocol.DocumentUri(pathToURI(newFilePath)),
		})
	}

	// Теперь обрабатываем только PSR4 файлы для обновления неймспейсов
	type fileInfo struct {
		OldPath   string
		NewPath   string
		OldNS     string
		NewNS     string
		ClassName string
		OldFull   string
		NewFull   string
	}

	var filesToProcess []fileInfo
	for _, oldFilePath := range allPhpFiles {
		content, err := getFileContent(oldFilePath)
		if err != nil {
			continue
		}

		// Пропускаем multi-namespace файлы для обновления неймспейсов
		if analysis.CountNamespaceDefinitions(content) > 1 {
			continue
		}

		nsInfo := analysis.ExtractNamespaceAndAliases(content)
		if nsInfo == nil {
			continue
		}

		oldNS := strings.Trim(strings.TrimSpace(nsInfo.Namespace), NamespaceSeparator)
		if oldNS == "" {
			continue
		}

		className := analysis.ExtractFirstClassLikeName(content)
		if className == "" {
			className = strings.TrimSuffix(filepath.Base(oldFilePath), PHPFileExtension)
		}

		oldFullName := oldNS + NamespaceSeparator + className

		// Проверяем PSR-4 валидность для старого файла
		expectedOld, okOld := psr4ExpectedPath(workspaceRoot, mappings, oldFullName)
		if !okOld || filepath.Clean(oldFilePath) != expectedOld {
			continue
		}

		relPath := strings.TrimPrefix(oldFilePath, oldPath)
		relPath = strings.TrimPrefix(relPath, string(filepath.Separator))
		newFilePath := filepath.Join(newPath, relPath)

		newFullName, newNS, err := inferNewFullNameFromPath(newFilePath, className, mappings)
		if err != nil {
			continue
		}

		// Не проверяем PSR-4 для нового файла - мы же собираемся обновить его неймспейс
		// PSR-4 валидность будет обеспечена после обновления неймспейса

		filesToProcess = append(filesToProcess, fileInfo{
			OldPath:   oldFilePath,
			NewPath:   newFilePath,
			OldNS:     oldNS,
			NewNS:     newNS,
			ClassName: className,
			OldFull:   oldFullName,
			NewFull:   newFullName,
		})
	}

	// Если есть PSR4 файлы для обработки, добавляем текстовые редакты для обновления неймспейсов
	if len(filesToProcess) > 0 {
		byPath := map[string][]protocol.TextEdit{}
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

		// Обновляем неймспейсы в каждом перемещенном PSR4 файле
		for _, file := range filesToProcess {
			// Читаем содержимое нового файла (куда перемещаем)
			content, err := getFileContent(file.NewPath)
			if err != nil {
				// Если новый файл еще не существует, читаем из старого и будем применять к новому
				content, err = getFileContent(file.OldPath)
				if err != nil {
					continue
				}
			}

			replacements := analysis.FindNamespaceBaseReplacements(content, file.OldNS)
			for _, r := range replacements {
				sl, sc := offsetToPoint(content, r[0])
				el, ec := offsetToPoint(content, r[1])
				addEdit(file.NewPath, protocol.Range{
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
				}, file.NewNS)
			}
		}

		// Обновляем ссылки во всех PHP файлах проекта (кроме перемещенных)
		allPHP, err := listPhpFilesRecursively(workspaceRoot)
		if err == nil {
			for _, path := range allPHP {
				// Пропускаем перемещенные файлы
				isProcessed := false
				for _, file := range filesToProcess {
					if path == file.NewPath {
						isProcessed = true
						break
					}
				}
				if isProcessed {
					continue
				}

				content, err := getFileContent(path)
				if err != nil {
					continue
				}

				// Пропускаем multi-namespace файлы
				if analysis.CountNamespaceDefinitions(content) > 1 {
					continue
				}

				// Обновляем use statements для всех перемещенных классов
				for _, file := range filesToProcess {
					replacements := findUseStatementReplacementsForClass(content, file.OldFull, file.NewFull)
					for _, r := range replacements {
						sl, sc := offsetToPoint(content, r[0])
						el, ec := offsetToPoint(content, r[1])
						addEdit(path, protocol.Range{
							Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
							End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
						}, file.NewFull)
					}
				}
			}
		}

		for path, edits := range byPath {
			if len(edits) == 0 {
				continue
			}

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
					TextDocumentIdentifier: protocol.TextDocumentIdentifier{
						URI: protocol.DocumentUri(pathToURI(path)),
					},
					Version: nil,
				},
				Edits: editsAny,
			})
		}
	}

	if len(documentChanges) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	return &protocol.WorkspaceEdit{DocumentChanges: documentChanges}, nil
}

// buildMoveAndRenameClass обрабатывает перемещение файла с переименованием класса
func buildMoveAndRenameClass(
	oldPath string,
	newPath string,
	symbol *store.SymbolInfo,
	references []store.UsageInfo,
	oldFullName string,
	newFullName string,
	newNamespace string,
	newClassName string,
) (*protocol.WorkspaceEdit, error) {
	fileContents := map[string][]byte{}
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

	// 1. Обновляем неймспейс в старом файле
	defContent, err := readContent(oldPath)
	if err == nil {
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
			addEdit(oldPath, r, newNamespace)
		}

		// 2. Обновляем имя класса в старом файле
		declRange := protocol.Range{
			Start: protocol.Position{Line: uint32(symbol.Line - 1), Character: uint32(symbol.Col)},
			End:   protocol.Position{Line: uint32(symbol.EndLine - 1), Character: uint32(symbol.EndCol)},
		}
		addEdit(oldPath, declRange, newClassName)
	}

	// 3. Обновляем все ссылки на новый полный неймспейс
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
		content, err := readContent(ref.FilePath)
		if err != nil {
			continue
		}

		// Проверяем, является ли ссылка use statement
		aliasMap := getAliasMap(ref.FilePath)
		if _, ok := aliasMap[oldFullName]; ok {
			// Это aliased use statement, обновляем на новый полный неймспейс
			before := content[:ref.Col]
			line := bytes.Count(before, []byte("\n"))
			col := ref.Col
			if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
				col = ref.Col - lastNL - 1
			}
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(line), Character: uint32(col)},
				End:   protocol.Position{Line: uint32(line), Character: uint32(col + (ref.EndCol - ref.Col))},
			}
			addEdit(ref.FilePath, r, newFullName)
		} else {
			// Обычная ссылка, заменяем на новый полный неймспейс
			before := content[:ref.Col]
			line := bytes.Count(before, []byte("\n"))
			col := ref.Col
			if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
				col = ref.Col - lastNL - 1
			}
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(line), Character: uint32(col)},
				End:   protocol.Position{Line: uint32(line), Character: uint32(col + (ref.EndCol - ref.Col))},
			}
			addEdit(ref.FilePath, r, newFullName)
		}
	}

	// 4. Создаем TextDocumentEdit для всех изменений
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
			},
			Edits: editsAny,
		})
	}

	// 5. Добавляем операцию переименования файла
	documentChanges = append(documentChanges, protocol.RenameFile{
		Kind:   "rename",
		OldURI: protocol.DocumentUri(pathToURI(oldPath)),
		NewURI: protocol.DocumentUri(pathToURI(newPath)),
	})

	if len(documentChanges) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	return &protocol.WorkspaceEdit{DocumentChanges: documentChanges}, nil
}
