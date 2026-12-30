package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// This file is the single variable-scope model shared by the rename walker
// (variables.go) and the type-inference walker (var_types.go). Both walkers
// must agree on which nodes open a scope, how closure `use` clauses capture
// variables, when a function-like scope is static, and how `$this` is bound.

// isScopeKind reports whether kind opens a new variable scope.
func isScopeKind(kind string) bool {
	switch kind {
	case "function_definition", "method_declaration", "anonymous_function", "arrow_function":
		return true
	}
	return false
}

// isNamedScopeKind reports whether kind is a named function or method. Named
// scopes are independent: rename never edits across them.
func isNamedScopeKind(kind string) bool {
	return kind == "function_definition" || kind == "method_declaration"
}

// isClosureKind reports whether kind is a closure (anonymous function) or an
// arrow function.
func isClosureKind(kind string) bool {
	return kind == "anonymous_function" || kind == "arrow_function"
}

// normalizedVariableName returns the variable name inside an optional by_ref
// wrapper, e.g. "&$value" is keyed as "$value".
func normalizedVariableName(n *treesitter.Node, content []byte) string {
	if n == nil {
		return ""
	}
	kindID := n.KindId()
	if kindID == kindIDByRef {
		if n.NamedChildCount() == 0 {
			return ""
		}
		n = n.NamedChild(0)
		kindID = n.KindId()
	}
	if kindID != kindIDVariableName {
		return ""
	}
	return nodeText(n, content)
}

// closureUseClause returns the anonymous_function_use_clause child of scope,
// or nil when scope has no use clause.
func closureUseClause(scope *treesitter.Node) *treesitter.Node {
	if scope == nil {
		return nil
	}
	count := scope.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := scope.NamedChild(i)
		if ch != nil && ch.KindId() == kindIDAnonymousFunctionUseClause {
			return ch
		}
	}
	return nil
}

// closureUseVariableNames enumerates the variables captured by a closure use
// clause in declaration order. Names keep their "$" and by-reference captures
// are unwrapped ("&$x" becomes "$x").
func closureUseVariableNames(useClause *treesitter.Node, content []byte) []string {
	if useClause == nil {
		return nil
	}
	var names []string
	count := useClause.NamedChildCount()
	for i := uint(0); i < count; i++ {
		if name := normalizedVariableName(useClause.NamedChild(i), content); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// closureUseContains reports whether scope captures name (without "$") in its
// use clause.
func closureUseContains(scope *treesitter.Node, name string, content []byte) bool {
	for _, captured := range closureUseVariableNames(closureUseClause(scope), content) {
		if strings.TrimPrefix(captured, "$") == name {
			return true
		}
	}
	return false
}

// scopeIsStatic reports whether a function-like scope is declared static.
func scopeIsStatic(scope *treesitter.Node) bool {
	if scope == nil {
		return false
	}
	// `static` is an anonymous-only token in the PHP grammar, so a named child
	// can only ever be declared static through a static_modifier node.
	count := scope.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := scope.NamedChild(i)
		if ch != nil && ch.KindId() == kindIDStaticModifier {
			return true
		}
	}
	return false
}

// thisBinding describes where `$this` inside a function-like scope comes from.
type thisBinding int

const (
	// thisUnbound means `$this` is not available (static scope, or no class
	// context).
	thisUnbound thisBinding = iota
	// thisInherited means a closure inherits the enclosing `$this`, if any.
	thisInherited
	// thisFromClass means a method-like scope binds `$this` to its class.
	thisFromClass
)

// thisBindingFor returns the `$this` binding rule for scope. Static scopes
// never bind `$this`, closures inherit it from where they are created, methods
// declared in a class bind it to that class, and named functions never bind it
// (even when nested inside a class method).
func thisBindingFor(scope *treesitter.Node, inClass bool) thisBinding {
	if scope == nil {
		return thisUnbound
	}
	kindID := scope.KindId()
	switch {
	case scopeIsStatic(scope):
		return thisUnbound
	case isClosureKindID(kindID):
		return thisInherited
	case kindID == kindIDMethodDeclaration && inClass:
		return thisFromClass
	default:
		return thisUnbound
	}
}
