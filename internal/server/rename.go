package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func (s *Server) HandlePrepareRename(ctx *glsp.Context, params *protocol.PrepareRenameParams) (any, error) {
	logger.Debug("prepareRename called", "uri", params.TextDocument.URI, "position", params.Position)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}
	if s.isStubPath(filePath) {
		return nil, nil
	}

	s.syncPendingChanges(filePath)

	namespace, err := s.getNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Position.Line), int(params.Position.Character))
	if err == nil && namespace != "" {
		logger.Debug("cursor on namespace", "namespace", namespace)

		content, err := s.docMgr.GetContent(params.TextDocument.URI, filePath)
		if err != nil {
			return nil, err
		}

		nsStart, nsEnd, ok := analysis.ExtractNamespaceNameByteRange(content)
		if ok {
			sl, sc := util.OffsetToPoint(content, nsStart)
			el, ec := util.OffsetToPoint(content, nsEnd)

			return map[string]any{
				"range": protocol.Range{
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
				},
				"placeholder": namespace,
			}, nil
		}
	}

	if name, r, ok := s.variableAtPosition(filePath, int(params.Position.Line), int(params.Position.Character)); ok {
		if !analysis.IsRenameableVariable(name) {
			return nil, nil
		}
		return map[string]any{
			"range":       r,
			"placeholder": "$" + name,
		}, nil
	}

	idx := s.GetIndexerForFile(filePath)
	if idx != nil {
		symbol, err := s.resolveRenameSymbolAtPosition(
			idx,
			filePath,
			int(params.Position.Line),
			int(params.Position.Character),
		)
		if err == nil && symbol != nil {
			if symbol.Kind == string(analysis.SymbolKindClass) ||
				symbol.Kind == string(analysis.SymbolKindInterface) ||
				symbol.Kind == string(analysis.SymbolKindEnum) ||
				symbol.Kind == string(analysis.SymbolKindTrait) ||
				isMemberRenameKind(symbol.Kind) {
				// The resolved symbol is the declaration, which can live in
				// another file (a trait, a vendor class). prepareRename must
				// answer with the token under the cursor in this document, or
				// the client moves the cursor to the declaration.
				if content, contentErr := s.getFileContent(filePath); contentErr == nil {
					if r, text, ok := identifierRangeAtPosition(content, int(params.Position.Line), int(params.Position.Character)); ok {
						return map[string]any{"range": r, "placeholder": text}, nil
					}
				}
				return nil, nil
			}
		}
	}

	return nil, nil
}

// resolveRenameSymbolAtPosition resolves the declaration under the cursor.
// The indexer's nearest-symbol fallback is line-based, so a promoted property
// and its constructor on the same line can resolve to the constructor. When
// the cursor is on a `$name` token, prefer the matching member definition.
func (s *Server) resolveRenameSymbolAtPosition(idx *indexer.Indexer, filePath string, line, character int) (*store.SymbolInfo, error) {
	symbol, err := idx.GetSymbolAtExactPosition(filePath, line, character)

	content, contentErr := s.getFileContent(filePath)
	if contentErr != nil {
		return symbol, err
	}
	member := variableNameAtOffset(content, util.PointToOffset(content, line, character))
	if member == "" || member == "this" {
		return symbol, err
	}

	class := ""
	if symbol != nil {
		if symbol.ParentName != "" {
			class = symbol.ParentName
		} else if symbol.Kind == string(analysis.SymbolKindClass) ||
			symbol.Kind == string(analysis.SymbolKindInterface) ||
			symbol.Kind == string(analysis.SymbolKindTrait) ||
			symbol.Kind == string(analysis.SymbolKindEnum) {
			class = symbol.Name
		}
	}
	if class == "" {
		return symbol, err
	}

	// Prefer the property's canonical name: FindMemberDefinition prefers a
	// method when a class has both a method and a property with the same name.
	def, defErr := idx.FindSymbolByName(class + "::$" + member)
	if defErr != nil || def == nil {
		def, defErr = idx.FindMemberDefinition(class, member)
	}
	if defErr == nil && def != nil {
		return def, nil
	}
	return symbol, err
}

// variableNameAtOffset returns the name of the `$name` token containing offset,
// or "" when offset is not inside such a token.
func variableNameAtOffset(content []byte, offset int) string {
	if offset < 0 || offset > len(content) {
		return ""
	}
	isIdent := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c >= 0x80
	}

	start := offset
	if start < len(content) && content[start] == '$' {
		start++
	} else {
		for start > 0 && isIdent(content[start-1]) {
			start--
		}
		if start == 0 || content[start-1] != '$' {
			return ""
		}
	}
	end := start
	for end < len(content) && isIdent(content[end]) {
		end++
	}
	if end == start || offset >= end {
		return ""
	}
	return string(content[start:end])
}

// identifierRangeAtPosition returns the identifier token under the cursor and
// its text. It accepts a leading `$`, namespace separators and unicode bytes,
// so it covers variables, properties, methods and class names alike.
func identifierRangeAtPosition(content []byte, line, col int) (protocol.Range, string, bool) {
	offset := util.PointToOffset(content, line, col)
	if offset < 0 || offset > len(content) {
		return protocol.Range{}, "", false
	}
	isIdent := func(c byte) bool {
		return c == '_' || c == '\\' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c >= 0x80
	}

	// A cursor placed just after a token still belongs to it.
	if offset == len(content) || !isIdent(content[offset]) {
		if offset == 0 || !isIdent(content[offset-1]) {
			return protocol.Range{}, "", false
		}
		offset--
	}

	start := offset
	for start > 0 && isIdent(content[start-1]) {
		start--
	}
	if start > 0 && content[start-1] == '$' {
		start--
	}
	end := offset + 1
	for end < len(content) && isIdent(content[end]) {
		end++
	}
	for start < end && content[start] == '\\' {
		start++
	}
	for end > start && content[end-1] == '\\' {
		end--
	}
	if start == end {
		return protocol.Range{}, "", false
	}

	sl, sc := util.OffsetToPoint(content, start)
	el, ec := util.OffsetToPoint(content, end)
	return protocol.Range{
		Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // offsets are non-negative
		End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // offsets are non-negative
	}, string(content[start:end]), true
}

func (s *Server) HandleRename(ctx *glsp.Context, params *protocol.RenameParams) (*protocol.WorkspaceEdit, error) {
	logger.Info("rename called", "uri", params.TextDocument.URI, "position", params.Position, "newName", params.NewName)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}
	if s.isStubPath(filePath) {
		return nil, nil
	}

	s.syncPendingChanges(filePath)

	namespace, err := s.getNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Position.Line), int(params.Position.Character))
	logger.Debug("GetNamespaceAtPosition result", "namespace", namespace, "error", err)

	if err == nil && namespace != "" {
		// The flushed batch may have enqueued dependent files; wait for them before
		// computing the workspace edit so no reference is read from a half-reconciled index.
		if idx := s.GetIndexerForFile(filePath); idx != nil {
			s.waitForDependentsOfFile(idx, filePath)
		}
		logger.Info("detected namespace rename", "old", namespace, "new", params.NewName)
		cmdParams := &protocol.ExecuteCommandParams{
			Command: RenameNamespaceCommand,
			Arguments: []any{
				params.TextDocument.URI,
				float64(params.Position.Line),
				float64(params.Position.Character),
				params.NewName,
			},
		}
		resAny, err := s.executeRenameNamespace(ctx, cmdParams)
		if err != nil {
			return nil, err
		}
		if resAny == nil {
			return nil, nil
		}
		res, ok := resAny.(map[string]any)
		if !ok || res == nil {
			return nil, nil
		}
		wsEdit, wsOk := res["workspaceEdit"].(*protocol.WorkspaceEdit)
		if !wsOk {
			return nil, nil
		}
		return wsEdit, nil
	}

	logger.Debug("not a namespace rename, checking for variable/symbol rename")
	if edit, err := s.renameVariableAtPosition(filePath, int(params.Position.Line), int(params.Position.Character), params.NewName); err == nil {
		return edit, nil
	} else if !errors.Is(err, analysis.ErrNoVariableAtPosition) {
		return nil, err
	}

	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := s.resolveRenameSymbolAtPosition(
		idx,
		filePath,
		int(params.Position.Line),
		int(params.Position.Character),
	)
	if err != nil {
		return nil, nil
	}

	if isMemberRenameKind(symbol.Kind) {
		s.waitForDependentsOfSymbol(idx, symbol.Name)
		return s.handleMemberRename(ctx, idx, symbol, params.NewName)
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

	s.waitForDependentsOfSymbol(idx, symbol.Name)
	refs, err := idx.FindReferences(symbol.Name)
	if err != nil {
		return nil, nil
	}

	edit := s.buildRenameWorkspaceEdit(symbol.FilePath, symbol, refs, newFullName, newShortName)

	logger.Debug("workspace edit generated", "documentChanges", len(edit.DocumentChanges))
	for i, dc := range edit.DocumentChanges {
		logger.Debug("document change", "index", i, "type", fmt.Sprintf("%T", dc))
		if textDocEdit, ok := dc.(protocol.TextDocumentEdit); ok {
			logger.Debug("text document edit", "index", i, "uri", textDocEdit.TextDocument.URI, "edits", len(textDocEdit.Edits))
			for j, edit := range textDocEdit.Edits {
				if textEdit, ok := edit.(protocol.TextEdit); ok {
					logger.Debug("text edit", "docIndex", i, "editIndex", j,
						"range", fmt.Sprintf("%v:%v-%v:%v",
							textEdit.Range.Start.Line, textEdit.Range.Start.Character,
							textEdit.Range.End.Line, textEdit.Range.End.Character),
						"newText", fmt.Sprintf("%q", textEdit.NewText))
				}
			}
		}
	}

	logger.Debug("returning workspace edit from HandleRename", "documentChanges", len(edit.DocumentChanges))
	return edit, nil
}

func buildRenamedSymbolNames(oldFullName, requestedNewName string) (string, string, error) {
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

func (s *Server) buildRenameWorkspaceEdit(
	definitionFile string,
	definitionSymbol *store.SymbolInfo,
	references []store.UsageInfo,
	newFullName string,
	newShortName string,
) *protocol.WorkspaceEdit {
	fileContents := map[string][]byte{}
	readContent := func(path string) ([]byte, error) {
		if b, ok := fileContents[path]; ok {
			return b, nil
		}
		b, err := s.getFileContent(path)
		if err != nil {
			return nil, err
		}
		fileContents[path] = b
		return b, nil
	}

	byFile := map[string][]protocol.TextEdit{}

	// Track edits to avoid duplicates at the file level
	editTracker := make(map[string]map[string]bool) // path -> rangeKey -> exists

	addEdit := func(path string, r protocol.Range, newText string) {
		uriStr := util.PathToURI(path)

		// Create a unique key for this edit to avoid duplicates
		rangeKey := fmt.Sprintf("%d:%d-%d:%d:%s", r.Start.Line, r.Start.Character, r.End.Line, r.End.Character, newText)

		// Check if we already have this edit for this file
		if fileEdits, exists := editTracker[uriStr]; exists {
			if fileEdits[rangeKey] {
				// Duplicate edit, skip
				return
			}
		} else {
			editTracker[uriStr] = make(map[string]bool)
		}

		// Mark this edit as seen and add it
		editTracker[uriStr][rangeKey] = true
		byFile[uriStr] = append(byFile[uriStr], protocol.TextEdit{Range: r, NewText: newText})
	}

	declRange := protocol.Range{
		Start: protocol.Position{Line: uint32(definitionSymbol.Line - 1), Character: uint32(definitionSymbol.Col)},       //nolint:gosec // symbol positions from tree-sitter are non-negative
		End:   protocol.Position{Line: uint32(definitionSymbol.EndLine - 1), Character: uint32(definitionSymbol.EndCol)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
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

	// Process all references in a single loop to avoid duplicates
	processedRefs := make(map[string]struct{})

	for _, ref := range references {
		// Create a unique key for this reference to avoid processing the same reference multiple times
		refKey := fmt.Sprintf("%s:%d:%d:%d:%d", ref.FilePath, ref.Line, ref.Col, ref.EndLine, ref.EndCol)
		if _, exists := processedRefs[refKey]; exists {
			continue
		}
		processedRefs[refKey] = struct{}{}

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
		start := util.PointToOffset(content, startLine, ref.Col)
		end := util.PointToOffset(content, endLine, ref.EndCol)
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
					if oldText != shortSymbolName(definitionSymbol.Name) {
						continue
					}
				}
			}
		}

		r := protocol.Range{
			Start: protocol.Position{Line: uint32(ref.Line - 1), Character: uint32(ref.Col)},       //nolint:gosec // symbol positions from tree-sitter are non-negative
			End:   protocol.Position{Line: uint32(ref.EndLine - 1), Character: uint32(ref.EndCol)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
		}
		addEdit(path, r, replacement)

		// Also process group use clauses for this file
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range groupLocs {
			startOff := loc[0]
			endOff := loc[1]
			sl, sc := util.OffsetToPoint(content, startOff)
			el, ec := util.OffsetToPoint(content, endOff)
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
				End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
			}
			addEdit(path, r, newShortName)
		}

		// Also process PHPDoc references for this file
		phpdocEdits := analysis.FindPhpDocEditsForSymbol(content, definitionSymbol.Name, newFullName)
		for _, edit := range phpdocEdits {
			sl, sc := util.OffsetToPoint(content, edit.Start)
			el, ec := util.OffsetToPoint(content, edit.End)

			r := protocol.Range{
				Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
				End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // symbol positions from tree-sitter are non-negative
			}
			addEdit(path, r, edit.Text)
		}
	}

	docChanges := make([]any, 0, len(byFile)+1)

	// Add TextDocumentEdit operations FIRST (important for file rename compatibility)
	for uriStr, edits := range byFile {
		logger.Debug("adding TextDocumentEdit", "uri", uriStr, "edits", len(edits))
		if uriStr == util.PathToURI(definitionFile) {
			logger.Debug("main file TextDocumentEdit", "edits", len(edits))
			for i, edit := range edits {
				logger.Debug("main file edit", "index", i, "range", fmt.Sprintf("%v:%v-%v:%v",
					edit.Range.Start.Line, edit.Range.Start.Character,
					edit.Range.End.Line, edit.Range.End.Character),
					"newText", fmt.Sprintf("%q", edit.NewText))
			}
		}
		docChanges = append(docChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{
					URI: uriStr,
				},
			},
			Edits: toAnySlice(edits),
		})
	}

	// Add RenameFile operation LAST (after text edits are applied)
	if shouldRenameFile(definitionSymbol, newShortName) {
		newFilePath := generateNewFilePath(definitionFile, definitionSymbol.Name, newShortName)
		if newFilePath != "" && newFilePath != definitionFile {
			docChanges = append(docChanges, protocol.RenameFile{
				Kind:   "rename",
				OldURI: util.PathToURI(definitionFile),
				NewURI: util.PathToURI(newFilePath),
			})
		}
	}

	return &protocol.WorkspaceEdit{
		DocumentChanges: toAnySlice(docChanges),
	}
}

// shouldRenameFile determines if the file should be renamed based on the symbol name change
func shouldRenameFile(symbol *store.SymbolInfo, newShortName string) bool {
	// Only rename files for classes, interfaces, traits, and enums
	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		return false
	}

	// Extract the short name from the full symbol name
	oldShortName := shortSymbolName(symbol.Name)

	// Only rename if the short name actually changes
	return oldShortName != newShortName
}

// generateNewFilePath generates a new file path based on the new symbol name
func generateNewFilePath(currentPath, _ /*oldFullName*/, newShortName string) string {
	dir := filepath.Dir(currentPath)
	ext := filepath.Ext(currentPath)

	// For now, just use the new short name as the filename
	// In a more sophisticated implementation, we could consider PSR-4 mappings
	newFileName := newShortName + ext
	return filepath.Join(dir, newFileName)
}

func (s *Server) getNamespaceAtPosition(uri protocol.DocumentUri, filePath string, line, character int) (string, error) {
	content, err := s.docMgr.GetContent(uri, filePath)
	if err != nil {
		return "", err
	}

	return GetNamespaceAtPositionFromContent(content, line, character)
}

func GetNamespaceAtPositionFromContent(content []byte, line, character int) (string, error) {
	offset := util.PointToOffset(content, line, character)
	if offset < 0 {
		return "", fmt.Errorf("invalid position")
	}

	// Check if offset is inside namespace declaration using tree-sitter
	nsStart, nsEnd, ok := analysis.ExtractNamespaceNameByteRange(content)
	if !ok {
		return "", fmt.Errorf("no namespace found")
	}

	if offset < nsStart || offset > nsEnd {
		return "", fmt.Errorf("not inside namespace declaration")
	}

	nsInfo := analysis.ExtractNamespaceAndAliases(content)
	if nsInfo == nil || nsInfo.Namespace == "" {
		return "", fmt.Errorf("no namespace found")
	}

	return nsInfo.Namespace, nil
}

func toAnySlice[T any](slice []T) []any {
	result := make([]any, len(slice))
	for i, v := range slice {
		result[i] = v
	}
	return result
}
