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

func symbolNameRange(conv *positionConverter, symbol *store.SymbolInfo) (protocol.Position, protocol.Position) {
	r := conv.storedRange(symbol.FilePath, symbol.Line, symbol.Col, symbol.EndLine, symbol.EndCol)
	return r.Start, r.End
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

// declarationIsPrivate parses the declaration header and reports an explicit
// private visibility modifier. Parsing the header (rather than splitting the
// declaration name's own source line) handles multi-line declarations and
// ignores comments, strings, and attributes that merely mention "private".
func (s *Server) declarationIsPrivate(decl store.SymbolInfo) bool {
	content, err := s.getFileContent(decl.FilePath)
	if err != nil || len(content) == 0 || decl.Line < 1 {
		return false
	}
	offset := util.PointToOffset(content, decl.Line-1, decl.Col)
	if offset < 0 || offset >= len(content) {
		return false
	}

	doc, err := analysis.Parse(context.Background(), content, decl.FilePath)
	if err != nil || doc == nil || doc.Tree == nil {
		return false
	}
	defer doc.Tree.Close()
	root := doc.Tree.RootNode()
	if root == nil {
		return false
	}

	node := root.NamedDescendantForByteRange(uint(offset), uint(offset+1)) //nolint:gosec // offset validated non-negative
	if node == nil && offset > 0 {
		node = root.NamedDescendantForByteRange(uint(offset-1), uint(offset)) //nolint:gosec // offset validated non-negative
	}
	for n := node; n != nil; n = n.Parent() {
		switch n.Kind() {
		case "method_declaration", "property_declaration", "property_promotion_parameter":
			for i := uint(0); i < n.ChildCount(); i++ {
				child := n.Child(i)
				if child == nil || child.Kind() != "visibility_modifier" {
					continue
				}
				r := child.Range()
				start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
				end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
				if start >= 0 && end > start && end <= len(content) {
					return strings.EqualFold(strings.TrimSpace(string(content[start:end])), "private")
				}
			}
			return false
		}
	}
	return false
}

// handleMemberRename renames a method, property, or function declaration and
// its references. The override family is only edited when the client chooses it.
func (s *Server) handleMemberRename(ctx *glsp.Context, idx *indexer.Indexer, symbol *store.SymbolInfo, newName string, conv *positionConverter) (*protocol.WorkspaceEdit, error) {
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
	newFullName, newShortName := newName, newName
	if isFunction {
		var err error
		newFullName, newShortName, err = buildRenamedSymbolNames(symbol.Name, newName)
		if err != nil {
			return nil, err
		}
	}

	var family []store.SymbolInfo
	if isFunction {
		family = []store.SymbolInfo{*symbol}
	} else if s.declarationIsPrivate(*symbol) {
		// A private member cannot be overridden, so same-named members in the
		// inheritance closure are unrelated declarations. Family mode must not
		// pull them in; keep the private declaration on its own.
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
		start, end := symbolNameRange(conv, &decl)
		text := newShortName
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
	referenceFiles := make(map[string]bool)
	contextByFile := map[string]*analysis.ReferenceContextIndex{}
	declFullName := strings.TrimPrefix(symbol.Name, "\\")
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
			text := newShortName
			content := conv.content(ref.FilePath)
			if isFunction {
				// Function reference lookup falls back to the bare short name,
				// which belongs to an unrelated (global or differently scoped)
				// function. Only edit references resolved to this declaration.
				if !strings.EqualFold(strings.TrimPrefix(ref.SymbolName, "\\"), declFullName) {
					continue
				}
				// Keep the file in the supplemental pass even when every code
				// reference is skipped: PHPDoc function links may still need edits.
				referenceFiles[ref.FilePath] = true
				// Renaming a function must not rewrite same-named class-like
				// usages (type hints, `new`, static scope, class imports, ...) or
				// constant imports. PHPDoc references are handled kind-aware in
				// the supplemental pass below, never as raw comment tokens.
				switch storedReferenceContext(content, ref, contextByFile) {
				case analysis.ReferenceContextClassLike, analysis.ReferenceContextConstImport, analysis.ReferenceContextComment:
					continue
				}
				// Qualified call tokens must keep their qualification style
				// instead of collapsing to the bare short name.
				text = functionReferenceReplacement(
					content,
					ref.Line, ref.Col, ref.EndLine, ref.EndCol,
					newFullName, newShortName,
				)
			}
			r := conv.storedRange(ref.FilePath, ref.Line, ref.Col, ref.EndLine, ref.EndCol)
			occurrences = append(occurrences, renameOccurrence{
				path:  ref.FilePath,
				start: r.Start,
				end:   r.End,
				text:  text,
			})
		}
	}

	// PHPDoc mentions in every touched file.
	touched := make(map[string]bool)
	for _, occ := range occurrences {
		touched[occ.path] = true
	}
	if isFunction {
		for path := range referenceFiles {
			touched[path] = true
		}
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
			for _, loc := range analysis.FindFunctionUseClauseNameRanges(content, symbol.Name) {
				rawText := string(content[loc[0]:loc[1]])
				r := conv.offsetRange(path, loc[0], loc[1])
				occurrences = append(occurrences, renameOccurrence{
					path:  path,
					start: r.Start,
					end:   r.End,
					text:  functionTokenReplacement(rawText, newFullName, newShortName),
				})
			}
			for _, edit := range analysis.FindPhpDocEditsForFunctionWithLookup(content, symbol.Name, newFullName, idx.FunctionExists) {
				r := conv.offsetRange(path, edit.Start, edit.End)
				occurrences = append(occurrences, renameOccurrence{
					path:  path,
					start: r.Start,
					end:   r.End,
					text:  edit.Text,
				})
			}
			continue
		}
		for _, owner := range memberOwners {
			for _, edit := range analysis.FindPhpDocEditsForMemberKind(content, owner, strings.TrimPrefix(member, "$"), newName, isProperty) {
				r := conv.offsetRange(path, edit.Start, edit.End)
				occurrences = append(occurrences, renameOccurrence{
					path:  path,
					start: r.Start,
					end:   r.End,
					text:  edit.Text,
				})
			}
		}
	}

	return buildRenameWorkspaceEdit(occurrences)
}

// storedReferenceContext resolves a stored reference to byte offsets in
// content and returns its AST usage context, parsing each file at most once.
func storedReferenceContext(content []byte, ref store.UsageInfo, indexes map[string]*analysis.ReferenceContextIndex) analysis.ReferenceContextKind {
	if content == nil || ref.Line < 1 || ref.EndLine < ref.Line {
		return analysis.ReferenceContextUnknown
	}
	start := util.PointToOffset(content, ref.Line-1, ref.Col)
	end := util.PointToOffset(content, ref.EndLine-1, ref.EndCol)
	if start < 0 || end <= start || end > len(content) {
		return analysis.ReferenceContextUnknown
	}
	index, ok := indexes[ref.FilePath]
	if !ok {
		index = analysis.BuildReferenceContextIndex(content)
		indexes[ref.FilePath] = index
	}
	return index.ContextAt(start, end)
}

// functionReferenceReplacement returns the text replacing a function
// reference token while keeping its qualification style: a fully qualified
// token keeps its leading backslash, a qualified token keeps the full renamed
// name, and a bare token gets the short renamed name.
func functionReferenceReplacement(content []byte, line, col, endLine, endCol int, newFullName, newShortName string) string {
	if content == nil || line < 1 || endLine < line {
		return newShortName
	}
	start := util.PointToOffset(content, line-1, col)
	end := util.PointToOffset(content, endLine-1, endCol)
	if start < 0 || end < 0 || start >= end || end > len(content) {
		return newShortName
	}
	oldText := string(content[start:end])
	return functionTokenReplacement(oldText, newFullName, newShortName)
}

// functionTokenReplacement rewrites a function reference token while keeping
// its qualification style: a fully qualified token keeps its leading
// backslash, a qualified token keeps the full renamed name, and a bare token
// gets the short renamed name.
func functionTokenReplacement(oldText, newFullName, newShortName string) string {
	if !strings.Contains(oldText, "\\") {
		return newShortName
	}
	// Preserve the qualification written at the call site. Only the final
	// segment is renamed; aliases and relative prefixes must not be expanded.
	prefix := oldText[:strings.LastIndex(oldText, "\\")+1]
	if strings.HasPrefix(oldText, "\\") {
		full := strings.TrimPrefix(newFullName, "\\")
		if i := strings.LastIndex(full, "\\"); i >= 0 {
			return "\\" + full[:i+1] + newShortName
		}
		return "\\" + newShortName
	}
	return prefix + newShortName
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
func (s *Server) renameVariableAtPosition(conv *positionConverter, filePath string, line, col int, newName string) (*protocol.WorkspaceEdit, error) {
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
		r := conv.offsetRange(filePath, edit.Start, edit.End)
		occurrences = append(occurrences, renameOccurrence{
			path:  filePath,
			start: r.Start,
			end:   r.End,
			text:  edit.Text,
		})
	}
	return buildRenameWorkspaceEdit(occurrences)
}
