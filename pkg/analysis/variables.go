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

func scopeDeclaresParameter(scope *treesitter.Node, name string, content []byte) bool {
	params := childByFieldID(scope, fieldIDParameters)
	if params == nil {
		count := scope.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := scope.NamedChild(i)
			if ch != nil && ch.KindId() == kindIDFormalParameters {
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
	count := params.NamedChildCount()
	for i := uint(0); i < count; i++ {
		param := params.NamedChild(i)
		if param == nil {
			continue
		}
		var walk func(n *treesitter.Node) bool
		walk = func(n *treesitter.Node) bool {
			if n == nil {
				return false
			}
			if n.KindId() == kindIDVariableName {
				return strings.TrimPrefix(nodeTextBytes(n, content), "$") == name
			}
			childCount := n.NamedChildCount()
			for j := uint(0); j < childCount; j++ {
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

// isPropertyDeclarationVariable reports whether n is the name of a property
// declaration or a promoted constructor property. Those positions belong to
// the member-rename path, not the local-variable path.
func isPropertyDeclarationVariable(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	parent := n.Parent()
	for parent != nil && parent.KindId() == kindIDByRef {
		parent = parent.Parent()
	}
	if parent == nil {
		return false
	}
	switch parent.KindId() {
	case kindIDPropertyElement, kindIDPropertyPromotionParameter:
		return true
	}
	return false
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
		count := n.NamedChildCount()
		if count == 0 {
			return true
		}
		for i := uint(0); i < count; i++ {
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
		if path[idx].KindId() == kindIDVariableName {
			if isPropertyDeclarationVariable(path[idx]) {
				return path, nil, ErrNoVariableAtPosition
			}
			return path, path[idx], nil
		}
	}
	return path, nil, ErrNoVariableAtPosition
}

// scopeDeclaresGlobal reports whether scope contains a global declaration for
// name. Nested function-like scopes are deliberately not inspected.
func scopeDeclaresGlobal(scope *treesitter.Node, name string, content []byte) bool {
	if scope == nil {
		return false
	}
	var walk func(*treesitter.Node) bool
	walk = func(n *treesitter.Node) bool {
		if n == nil {
			return false
		}
		if n != scope && isScopeKindID(n.KindId()) {
			return false
		}
		if n.Kind() == "global_declaration" {
			var hasName func(*treesitter.Node) bool
			hasName = func(child *treesitter.Node) bool {
				if child == nil {
					return false
				}
				if child.KindId() == kindIDVariableName {
					return strings.TrimPrefix(nodeTextBytes(child, content), "$") == name
				}
				for i := uint(0); i < child.NamedChildCount(); i++ {
					if hasName(child.NamedChild(i)) {
						return true
					}
				}
				return false
			}
			if hasName(n) {
				return true
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if walk(n.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	return walk(scope)
}

func hasTopLevelVariable(root *treesitter.Node, name string, content []byte) bool {
	var walk func(*treesitter.Node) bool
	walk = func(n *treesitter.Node) bool {
		if n == nil {
			return false
		}
		if n != root && isScopeKindID(n.KindId()) {
			return false
		}
		if n.KindId() == kindIDVariableName && !isPropertyDeclarationVariable(n) {
			return strings.TrimPrefix(nodeTextBytes(n, content), "$") == name
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if walk(n.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

// globalRenameEdits collects a document-level binding and the scopes that
// explicitly alias it. It is only used when a top-level binding exists.
func globalRenameEdits(root *treesitter.Node, name, newName string, content []byte) []RangeEdit {
	var edits []RangeEdit
	var walk func(*treesitter.Node, bool)
	walk = func(n *treesitter.Node, linked bool) {
		if n == nil {
			return
		}
		if n != root && isScopeKindID(n.KindId()) {
			allowed := scopeDeclaresGlobal(n, name, content)
			if !allowed && linked && isClosureKindID(n.KindId()) {
				allowed = closureCaptures(n, name, content)
			}
			linked = allowed
		}
		if linked && n.KindId() == kindIDVariableName {
			if strings.TrimPrefix(nodeTextBytes(n, content), "$") == name && !isPropertyDeclarationVariable(n) {
				edits = append(edits, RangeEdit{Start: int(n.StartByte()), End: int(n.EndByte()), Text: "$" + newName})
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), linked)
		}
	}
	walk(root, true)
	return edits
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

	// Enclosing function-like scopes, outermost to innermost.
	var scopes []*treesitter.Node
	for _, node := range path {
		if isScopeKindID(node.KindId()) {
			scopes = append(scopes, node)
		}
	}

	// An explicit global aliases a document-level binding when one is present.
	// Only closure layers that already capture the name may connect the
	// selection to an enclosing global scope.
	globalScope := -1
	for i := len(scopes) - 1; i >= 0; i-- {
		if scopeDeclaresGlobal(scopes[i], oldName, doc.Content) {
			linked := true
			for j := i + 1; j < len(scopes); j++ {
				if !closureCaptures(scopes[j], oldName, doc.Content) {
					linked = false
					break
				}
			}
			if linked {
				globalScope = i
			}
			break
		}
	}
	if (len(scopes) == 0 || globalScope >= 0) && hasTopLevelVariable(doc.Tree.RootNode(), oldName, doc.Content) {
		if len(scopes) == 0 || globalScope >= 0 {
			edits := globalRenameEdits(doc.Tree.RootNode(), oldName, newName, doc.Content)
			if len(edits) > 0 {
				return edits, nil
			}
		}
	}

	// A variable captured by a closure `use` clause or implicitly by an arrow
	// function belongs to the scope that provides the binding. Climb through
	// every linked closure layer, stopping at a shadowing parameter, an
	// uncaptured closure-local binding, or the top-level scope.
	scope := path[0]
	if len(scopes) > 0 {
		idx := len(scopes) - 1
		for closureCaptures(scopes[idx], oldName, doc.Content) {
			if idx == 0 {
				idx = -1
				break
			}
			idx--
		}
		if idx >= 0 {
			scope = scopes[idx]
		}
	}

	var edits []RangeEdit
	var walk func(n *treesitter.Node, isRoot bool)
	walk = func(n *treesitter.Node, isRoot bool) {
		if n == nil {
			return
		}
		if !isRoot {
			kindID := n.KindId()
			if isNamedScopeKindID(kindID) {
				return
			}
			if isClosureKindID(kindID) && !closureCaptures(n, oldName, doc.Content) {
				return
			}
		}
		if n.KindId() == kindIDVariableName {
			if strings.TrimPrefix(nodeTextBytes(n, doc.Content), "$") == oldName {
				edits = append(edits, RangeEdit{
					Start: int(n.StartByte()),
					End:   int(n.EndByte()),
					Text:  "$" + newName,
				})
			}
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			walk(n.NamedChild(i), false)
		}
	}
	walk(scope, true)

	if len(edits) == 0 {
		return nil, fmt.Errorf("no occurrences found")
	}
	return edits, nil
}

// closureCaptures reports whether occurrences of name inside scope refer to
// the enclosing binding. Anonymous functions import it in `use (...)`; arrow
// functions capture implicitly. A parameter with the same name shadows the
// outer binding in both closure kinds.
func closureCaptures(scope *treesitter.Node, name string, content []byte) bool {
	if scope == nil || scopeDeclaresParameter(scope, name, content) {
		return false
	}
	switch scope.KindId() {
	case kindIDAnonymousFunction:
		return closureUseContains(scope, name, content)
	case kindIDArrowFunction:
		return true
	default:
		return false
	}
}
