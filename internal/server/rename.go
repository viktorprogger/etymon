package server

import (
	"fmt"
	"os"
	"strings"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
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
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
				},
				"placeholder": namespace,
			}, nil
		}
	}

	idx := s.GetIndexerForFile(filePath)
	if idx != nil {
		symbol, err := idx.GetSymbolAtPosition(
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

func (s *Server) HandleRename(ctx *glsp.Context, params *protocol.RenameParams) (*protocol.WorkspaceEdit, error) {
	logger.Info("rename called", "uri", params.TextDocument.URI, "position", params.Position, "newName", params.NewName)

	filePath, err := util.URIToPath(params.TextDocument.URI)
	if err != nil {
		return nil, fmt.Errorf("failed to convert URI to path: %w", err)
	}

	namespace, err := s.getNamespaceAtPosition(params.TextDocument.URI, filePath, int(params.Position.Line), int(params.Position.Character))
	logger.Debug("GetNamespaceAtPosition result", "namespace", namespace, "error", err)

	if err == nil && namespace != "" {
		logger.Info("detected namespace rename", "old", namespace, "new", params.NewName)
		cmdParams := &protocol.ExecuteCommandParams{
			Command: RenameNamespaceCommand,
			Arguments: []any{
				string(params.TextDocument.URI),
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
		res, _ := resAny.(map[string]any)
		if res == nil {
			return nil, nil
		}
		wsEdit, _ := res["workspaceEdit"].(*protocol.WorkspaceEdit)
		return wsEdit, nil
	}

	logger.Debug("not a namespace rename, checking for symbol rename")
	idx := s.GetIndexerForFile(filePath)
	if idx == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	symbol, err := idx.GetSymbolAtPosition(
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

	refs, err := idx.FindReferences(symbol.Name)
	if err != nil {
		return nil, nil
	}

	edit, err := s.buildRenameWorkspaceEdit(symbol.FilePath, symbol, refs, newFullName, newShortName)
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

func (s *Server) buildRenameWorkspaceEdit(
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
		uri := util.PathToURI(path)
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
			Start: protocol.Position{Line: uint32(ref.Line - 1), Character: uint32(ref.Col)},
			End:   protocol.Position{Line: uint32(ref.EndLine - 1), Character: uint32(ref.EndCol)},
		}
		addEdit(path, r, replacement)
	}

	for _, ref := range references {
		path := ref.FilePath
		content, err := readContent(path)
		if err != nil {
			continue
		}
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range groupLocs {
			startOff := loc[0]
			endOff := loc[1]
			sl, sc := util.OffsetToPoint(content, startOff)
			el, ec := util.OffsetToPoint(content, endOff)
			r := protocol.Range{
				Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
				End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
			}
			addEdit(path, r, newShortName)
		}
	}

	// PHPDoc references handling
	for _, ref := range references {
		path := ref.FilePath
		content, err := readContent(path)
		if err != nil {
			continue
		}

		phpdocEdits := analysis.FindPhpDocEditsForSymbol(content, definitionSymbol.Name, newFullName)
		for _, edit := range phpdocEdits {
			sl, sc := util.OffsetToPoint(content, edit.Start)
			el, ec := util.OffsetToPoint(content, edit.End)

			r := protocol.Range{
				Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)},
				End:   protocol.Position{Line: uint32(el), Character: uint32(ec)},
			}
			addEdit(path, r, edit.Text)
		}
	}

	var docChanges []protocol.TextDocumentEdit
	for uriStr, edits := range byFile {
		docChanges = append(docChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{
					URI: protocol.DocumentUri(uriStr),
				},
			},
			Edits: toAnySlice(edits),
		})
	}

	return &protocol.WorkspaceEdit{
		DocumentChanges: toAnySlice(docChanges),
	}, nil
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
