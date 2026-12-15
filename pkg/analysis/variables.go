package analysis

import (
	"errors"
	"fmt"
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// ErrNoVariableAtPosition reports that the offset is not on a variable.
var ErrNoVariableAtPosition = errors.New("no variable at position")

// ErrVariableNotRenameable reports $this or a superglobal.
var ErrVariableNotRenameable = errors.New("variable cannot be renamed")

// RangeEdit replaces a byte range with text.
type RangeEdit struct {
	Start int
	End   int
	Text  string
}

// IsValidPHPIdentifier reports whether name matches PHP's identifier grammar
// (ASCII plus non-ASCII bytes, which PHP accepts in identifiers).
func IsValidPHPIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		valid := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
		if i > 0 {
			valid = valid || (c >= '0' && c <= '9')
		}
		if !valid {
			return false
		}
	}
	return true
}

var phpSuperglobals = map[string]bool{
	"GLOBALS": true, "_SERVER": true, "_GET": true, "_POST": true,
	"_FILES": true, "_COOKIE": true, "_SESSION": true, "_REQUEST": true, "_ENV": true,
}

// IsRenameableVariable reports whether a variable name (without "$") can be
// renamed. $this and superglobals cannot.
func IsRenameableVariable(name string) bool {
	if !IsValidPHPIdentifier(name) {
		return false
	}
	if name == "this" || phpSuperglobals[name] {
		return false
	}
	return true
}

func isScopeKind(kind string) bool {
	switch kind {
	case "function_definition", "method_declaration", "anonymous_function", "arrow_function":
		return true
	}
	return false
}

func isNamedScopeKind(kind string) bool {
	return kind == "function_definition" || kind == "method_declaration"
}

func nodeIsAncestor(ancestor, node *treesitter.Node) bool {
	start, end := ancestor.StartByte(), ancestor.EndByte()
	return node.StartByte() >= start && node.EndByte() <= end
}

func nodeTextBytes(n *treesitter.Node, content []byte) string {
	if n == nil {
		return ""
	}
	start, end := n.StartByte(), n.EndByte()
	if int(end) > len(content) {
		return ""
	}
	return string(content[start:end])
}

func closureUseContains(scope *treesitter.Node, name string, content []byte) bool {
	var useClause *treesitter.Node
	for i := uint(0); i < scope.NamedChildCount(); i++ {
		ch := scope.NamedChild(i)
		if ch != nil && ch.Kind() == "anonymous_function_use_clause" {
			useClause = ch
			break
		}
	}
	if useClause == nil {
		return false
	}
	var walk func(n *treesitter.Node) bool
	walk = func(n *treesitter.Node) bool {
		if n == nil {
			return false
		}
		if n.Kind() == "variable_name" {
			return strings.TrimPrefix(nodeTextBytes(n, content), "$") == name
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if walk(n.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	return walk(useClause)
}

func scopeDeclaresParameter(scope *treesitter.Node, name string, content []byte) bool {
	params := scope.ChildByFieldName("parameters")
	if params == nil {
		for i := uint(0); i < scope.NamedChildCount(); i++ {
			ch := scope.NamedChild(i)
			if ch != nil && ch.Kind() == "formal_parameters" {
				params = ch
				break
			}
		}
	}
	if params == nil {
		return false
	}
	return parameterNameMatches(params, name, content)
}

func parameterNameMatches(params *treesitter.Node, name string, content []byte) bool {
	for i := uint(0); i < params.NamedChildCount(); i++ {
		param := params.NamedChild(i)
		if param == nil {
			continue
		}
		var walk func(n *treesitter.Node) bool
		walk = func(n *treesitter.Node) bool {
			if n == nil {
				return false
			}
			if n.Kind() == "variable_name" {
				return strings.TrimPrefix(nodeTextBytes(n, content), "$") == name
			}
			for j := uint(0); j < n.NamedChildCount(); j++ {
				if walk(n.NamedChild(j)) {
					return true
				}
			}
			return false
		}
		if walk(param) {
			return true
		}
	}
	return false
}

// VariableAt returns the variable at offset: its name without "$" and its
// byte range.
func VariableAt(doc *Document, offset int) (string, int, int, error) {
	_, selected, err := variablePathAt(doc, offset)
	if err != nil {
		return "", 0, 0, err
	}
	name := strings.TrimPrefix(nodeTextBytes(selected, doc.Content), "$")
	if name == "" {
		return "", 0, 0, ErrNoVariableAtPosition
	}
	return name, int(selected.StartByte()), int(selected.EndByte()), nil
}

// variablePathAt returns the node path to offset and the innermost variable.
func variablePathAt(doc *Document, offset int) ([]*treesitter.Node, *treesitter.Node, error) {
	if doc == nil || doc.Tree == nil || doc.Tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("document is not parsed")
	}
	root := doc.Tree.RootNode()
	off := uint(offset)
	if offset < 0 || off > root.EndByte() {
		return nil, nil, fmt.Errorf("offset out of range")
	}

	var path []*treesitter.Node
	var findPath func(n *treesitter.Node) bool
	findPath = func(n *treesitter.Node) bool {
		if n == nil || off < n.StartByte() || off > n.EndByte() {
			return false
		}
		path = append(path, n)
		if n.NamedChildCount() == 0 {
			return true
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch != nil && off >= ch.StartByte() && off <= ch.EndByte() {
				if findPath(ch) {
					return true
				}
				break
			}
		}
		return true
	}
	findPath(root)

	for idx := len(path) - 1; idx >= 0; idx-- {
		if path[idx].Kind() == "variable_name" {
			return path, path[idx], nil
		}
	}
	return path, nil, ErrNoVariableAtPosition
}

// CollectVariableRenameEdits returns edits renaming the variable at offset
// within its lexical scope. It follows closure `use` clauses, arrow-function
// inheritance, and parameter shadowing; nested named functions are independent
// scopes and are not touched.
func CollectVariableRenameEdits(doc *Document, offset int, newName string) ([]RangeEdit, error) {
	if doc == nil || doc.Tree == nil || doc.Tree.RootNode() == nil {
		return nil, fmt.Errorf("document is not parsed")
	}
	newName = strings.TrimPrefix(strings.TrimSpace(newName), "$")
	if !IsRenameableVariable(newName) {
		return nil, fmt.Errorf("invalid variable name %q", newName)
	}

	path, selected, err := variablePathAt(doc, offset)
	if err != nil {
		return nil, err
	}
	oldName := strings.TrimPrefix(nodeTextBytes(selected, doc.Content), "$")
	if oldName == "" {
		return nil, ErrNoVariableAtPosition
	}
	if !IsRenameableVariable(oldName) {
		return nil, fmt.Errorf("%w: %s", ErrVariableNotRenameable, "$"+oldName)
	}

	// Innermost enclosing scope.
	scopeIdx := -1
	for idx := len(path) - 1; idx >= 0; idx-- {
		if isScopeKind(path[idx].Kind()) {
			scopeIdx = idx
			break
		}
	}
	if scopeIdx < 0 {
		scopeIdx = 0 // top-level scope
	}

	// A variable in a closure `use` clause belongs to the outer binding.
	inUseClause := false
	for _, node := range path[scopeIdx:] {
		if node.Kind() == "anonymous_function_use_clause" {
			inUseClause = true
			break
		}
	}
	linkedByUse := inUseClause
	if !linkedByUse && scopeIdx >= 0 && path[scopeIdx].Kind() == "anonymous_function" {
		// A variable inside a closure body bound by `use ($x)` belongs to the
		// outer binding; rename the outer scope and every inner use.
		if !scopeDeclaresParameter(path[scopeIdx], oldName, doc.Content) &&
			closureUseContains(path[scopeIdx], oldName, doc.Content) {
			linkedByUse = true
		}
	}
	if linkedByUse {
		for idx := scopeIdx - 1; idx >= 0; idx-- {
			if isScopeKind(path[idx].Kind()) {
				scopeIdx = idx
				break
			}
		}
		if scopeIdx >= 0 && !isScopeKind(path[scopeIdx].Kind()) {
			scopeIdx = 0
		}
	}

	scope := path[scopeIdx]
	var edits []RangeEdit
	var walk func(n *treesitter.Node, isRoot bool)
	walk = func(n *treesitter.Node, isRoot bool) {
		if n == nil {
			return
		}
		if !isRoot {
			if isNamedScopeKind(n.Kind()) {
				return
			}
			if n.Kind() == "anonymous_function" || n.Kind() == "arrow_function" {
				if scopeDeclaresParameter(n, oldName, doc.Content) {
					return
				}
			}
		}
		if n.Kind() == "variable_name" {
			if strings.TrimPrefix(nodeTextBytes(n, doc.Content), "$") == oldName {
				edits = append(edits, RangeEdit{
					Start: int(n.StartByte()),
					End:   int(n.EndByte()),
					Text:  "$" + newName,
				})
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), false)
		}
	}
	walk(scope, true)

	if len(edits) == 0 {
		return nil, fmt.Errorf("no occurrences found")
	}
	return edits, nil
}
