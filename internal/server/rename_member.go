package server

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

type renameMode int

const (
	renameSingle renameMode = iota
	renameFamily
	renameDismiss
)

func memberShortName(full string) string {
	if i := strings.LastIndex(full, "::"); i >= 0 {
		return full[i+2:]
	}
	return full
}

func isMemberRenameKind(kind string) bool {
	switch kind {
	case string(analysis.SymbolKindMethod), string(analysis.SymbolKindProperty), string(analysis.SymbolKindFunction):
		return true
	}
	return false
}

// renameOccurrence is one text replacement in one file.
type renameOccurrence struct {
	path  string
	start protocol.Position
	end   protocol.Position
	text  string
}

func positionAt(content []byte, offset int) protocol.Position {
	line, col := util.OffsetToPoint(content, offset)
	return protocol.Position{Line: uint32(line), Character: uint32(col)} //nolint:gosec // offsets are non-negative
}

func symbolNameRange(symbol *store.SymbolInfo) (protocol.Position, protocol.Position) {
	start := protocol.Position{Line: uint32(symbol.Line - 1), Character: uint32(symbol.Col)}     //nolint:gosec // symbol positions are non-negative
	end := protocol.Position{Line: uint32(symbol.EndLine - 1), Character: uint32(symbol.EndCol)} //nolint:gosec // symbol positions are non-negative
	return start, end
}

// buildRenameWorkspaceEdit groups occurrences by file, sorts them descending,
// drops duplicates, and rejects overlapping edits.
func buildRenameWorkspaceEdit(occurrences []renameOccurrence) (*protocol.WorkspaceEdit, error) {
	byFile := make(map[string][]protocol.TextEdit)
	seen := make(map[string]bool)
	for _, occ := range occurrences {
		key := fmt.Sprintf("%s:%d:%d-%d:%d:%s", occ.path, occ.start.Line, occ.start.Character, occ.end.Line, occ.end.Character, occ.text)
		if seen[key] {
			continue
		}
		seen[key] = true
		byFile[occ.path] = append(byFile[occ.path], protocol.TextEdit{
			Range:   protocol.Range{Start: occ.start, End: occ.end},
			NewText: occ.text,
		})
	}

	paths := make([]string, 0, len(byFile))
	for path := range byFile {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	docChanges := make([]any, 0, len(paths))
	for _, path := range paths {
		edits := byFile[path]
		sort.Slice(edits, func(a, b int) bool {
			if edits[a].Range.Start.Line != edits[b].Range.Start.Line {
				return edits[a].Range.Start.Line > edits[b].Range.Start.Line
			}
			return edits[a].Range.Start.Character > edits[b].Range.Start.Character
		})
		for i := 1; i < len(edits); i++ {
			// Descending order: edits[i] is earlier in the file than edits[i-1].
			if !positionBeforeOrEqual(edits[i].Range.End, edits[i-1].Range.Start) {
				return nil, fmt.Errorf("overlapping rename edits in %s", path)
			}
		}
		docChanges = append(docChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			},
			Edits: toAnySlice(edits),
		})
	}

	return &protocol.WorkspaceEdit{DocumentChanges: docChanges}, nil
}

func positionBeforeOrEqual(a, b protocol.Position) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Character <= b.Character
}

// askRenameMode asks whether to rename one declaration or the whole override
// family. nil context or a client without Call falls back to a single rename.
func (s *Server) askRenameMode(ctx *glsp.Context, member string, declarations int) renameMode {
	if ctx == nil || ctx.Call == nil {
		return renameSingle
	}
	params := protocol.ShowMessageRequestParams{
		Type:    protocol.MessageTypeInfo,
		Message: fmt.Sprintf("Rename %q in %d declarations?", member, declarations),
		Actions: []protocol.MessageActionItem{
			{Title: "Rename this method only"},
			{Title: "Rename method and all overrides"},
		},
	}
	var result *protocol.MessageActionItem
	ctx.Call(string(protocol.ServerWindowShowMessageRequest), params, &result)
	if result == nil {
		// The protocol cannot distinguish dismissal from a failed call here;
		// prefer the safe single-declaration rename.
		logger.Warn("rename mode dialog returned no choice; renaming one declaration", "member", member)
		return renameSingle
	}
	switch result.Title {
	case "Rename method and all overrides":
		return renameFamily
	case "Rename this method only":
		return renameSingle
	default:
		return renameDismiss
	}
}

// declarationIsPrivate reads the declaration line and reports an explicit
// private modifier. The index does not store member visibility.
func (s *Server) declarationIsPrivate(decl store.SymbolInfo) bool {
	content, err := s.getFileContent(decl.FilePath)
	if err != nil {
		return false
	}
	lines := strings.Split(string(content), "\n")
	if decl.Line < 1 || decl.Line > len(lines) {
		return false
	}
	line := lines[decl.Line-1]
	if decl.Col >= 0 && decl.Col < len(line) {
		line = line[:decl.Col]
	}
	for _, field := range strings.Fields(line) {
		if strings.EqualFold(field, "private") {
			return true
		}
	}
	return false
}

// handleMemberRename renames a method, property, or function declaration and
// its references. The override family is only edited when the client chooses it.
func (s *Server) handleMemberRename(ctx *glsp.Context, idx *indexer.Indexer, symbol *store.SymbolInfo, newName string) (*protocol.WorkspaceEdit, error) {
	newName = strings.TrimSpace(newName)
	isProperty := symbol.Kind == string(analysis.SymbolKindProperty)
	if isProperty {
		newName = strings.TrimPrefix(newName, "$")
	}
	if !analysis.IsValidPHPIdentifier(newName) {
		return nil, fmt.Errorf("invalid member name %q", newName)
	}

	member := memberShortName(symbol.Name)
	isFunction := symbol.Kind == string(analysis.SymbolKindFunction)

	var family []store.SymbolInfo
	if isFunction {
		family = []store.SymbolInfo{*symbol}
	} else {
		var err error
		family, err = idx.MemberFamily(symbol.ParentName, member)
		if err != nil {
			return nil, err
		}
		filtered := family[:0]
		for _, decl := range family {
			if decl.Name == symbol.Name && decl.FilePath == symbol.FilePath {
				filtered = append(filtered, decl)
				continue
			}
			if s.declarationIsPrivate(decl) {
				continue
			}
			filtered = append(filtered, decl)
		}
		family = filtered
	}
	if len(family) == 0 {
		family = []store.SymbolInfo{*symbol}
	}

	mode := renameSingle
	if len(family) > 1 {
		mode = s.askRenameMode(ctx, member, len(family))
	}
	if mode == renameDismiss {
		return &protocol.WorkspaceEdit{}, nil
	}

	declarations := family
	if mode == renameSingle {
		declarations = []store.SymbolInfo{*symbol}
	}

	var occurrences []renameOccurrence
	declSeen := make(map[string]bool)
	for _, decl := range declarations {
		key := decl.FilePath + ":" + decl.Name
		if declSeen[key] {
			continue
		}
		declSeen[key] = true
		start, end := symbolNameRange(&decl)
		text := newName
		if isProperty && strings.HasPrefix(memberShortName(decl.Name), "$") {
			text = "$" + newName
		}
		occurrences = append(occurrences, renameOccurrence{
			path:  decl.FilePath,
			start: start,
			end:   end,
			text:  text,
		})
	}

	refSeen := make(map[string]bool)
	for _, decl := range declarations {
		var refs []store.UsageInfo
		var err error
		if mode == renameFamily {
			refs, err = idx.FindAllReferences(decl.Name)
		} else {
			refs, err = idx.FindReferences(decl.Name)
		}
		if err != nil {
			// A partial workspace edit would silently miss references, so
			// abort the whole rename and surface the failure to the client.
			return nil, fmt.Errorf("failed to find references for %s: %w", decl.Name, err)
		}
		for _, ref := range refs {
			key := fmt.Sprintf("%s:%d:%d:%d:%d", ref.FilePath, ref.Line, ref.Col, ref.EndLine, ref.EndCol)
			if refSeen[key] {
				continue
			}
			refSeen[key] = true
			occurrences = append(occurrences, renameOccurrence{
				path:  ref.FilePath,
				start: protocol.Position{Line: uint32(ref.Line - 1), Character: uint32(ref.Col)},       //nolint:gosec // usage positions are non-negative
				end:   protocol.Position{Line: uint32(ref.EndLine - 1), Character: uint32(ref.EndCol)}, //nolint:gosec // usage positions are non-negative
				text:  newName,
			})
		}
	}

	// PHPDoc mentions in every touched file.
	touched := make(map[string]bool)
	for _, occ := range occurrences {
		touched[occ.path] = true
	}
	var memberOwners []string
	if !isFunction {
		seenOwner := make(map[string]bool)
		for _, decl := range declarations {
			key := strings.ToLower(decl.ParentName)
			if decl.ParentName == "" || seenOwner[key] {
				continue
			}
			seenOwner[key] = true
			memberOwners = append(memberOwners, decl.ParentName)
		}
		if len(memberOwners) == 0 && symbol.ParentName != "" {
			memberOwners = append(memberOwners, symbol.ParentName)
		}
	}
	for path := range touched {
		content, err := s.getFileContent(path)
		if err != nil {
			continue
		}
		if isFunction {
			for _, edit := range analysis.FindPhpDocEditsForSymbol(content, symbol.Name, newName) {
				occurrences = append(occurrences, renameOccurrence{
					path:  path,
					start: positionAt(content, edit.Start),
					end:   positionAt(content, edit.End),
					text:  edit.Text,
				})
			}
			continue
		}
		for _, owner := range memberOwners {
			for _, edit := range analysis.FindPhpDocEditsForMember(content, owner, strings.TrimPrefix(member, "$"), newName) {
				occurrences = append(occurrences, renameOccurrence{
					path:  path,
					start: positionAt(content, edit.Start),
					end:   positionAt(content, edit.End),
					text:  edit.Text,
				})
			}
		}
	}

	return buildRenameWorkspaceEdit(occurrences)
}

// variableAtPosition returns the variable name and range under the cursor.
func (s *Server) variableAtPosition(filePath string, line, col int) (string, protocol.Range, bool) {
	content, err := s.getFileContent(filePath)
	if err != nil {
		return "", protocol.Range{}, false
	}
	offset := util.PointToOffset(content, line, col)
	if offset < 0 {
		return "", protocol.Range{}, false
	}
	doc, err := analysis.Parse(context.Background(), content, filePath)
	if err != nil {
		return "", protocol.Range{}, false
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}
	name, start, end, err := analysis.VariableAt(doc, offset)
	if err != nil {
		return "", protocol.Range{}, false
	}
	return name, protocol.Range{Start: positionAt(content, start), End: positionAt(content, end)}, true
}

// renameVariableAtPosition renames one variable within its lexical scope.
func (s *Server) renameVariableAtPosition(filePath string, line, col int, newName string) (*protocol.WorkspaceEdit, error) {
	content, err := s.getFileContent(filePath)
	if err != nil {
		return nil, err
	}
	offset := util.PointToOffset(content, line, col)
	if offset < 0 {
		return nil, fmt.Errorf("position out of range")
	}
	doc, err := analysis.Parse(context.Background(), content, filePath)
	if err != nil {
		return nil, err
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}
	edits, err := analysis.CollectVariableRenameEdits(doc, offset, newName)
	if err != nil {
		return nil, err
	}

	occurrences := make([]renameOccurrence, 0, len(edits))
	for _, edit := range edits {
		occurrences = append(occurrences, renameOccurrence{
			path:  filePath,
			start: positionAt(content, edit.Start),
			end:   positionAt(content, edit.End),
			text:  edit.Text,
		})
	}
	return buildRenameWorkspaceEdit(occurrences)
}
