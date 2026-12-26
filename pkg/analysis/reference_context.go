package analysis

import (
	"context"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// ReferenceContextKind classifies the AST context of a token range such as a
// stored reference. PHP keeps class-like, function, and constant names in
// separate symbol tables, so rename must distinguish a class usage from a
// same-named function call or function import even when both resolve to the
// same fully-qualified spelling.
type ReferenceContextKind uint8

const (
	// ReferenceContextUnknown is a token range that is not a known AST usage
	// context (for example a declaration or free-form comment text).
	ReferenceContextUnknown ReferenceContextKind = iota
	// ReferenceContextFunctionCall is the callee name of a function call,
	// including qualified names such as App\foo() and \App\foo().
	ReferenceContextFunctionCall
	// ReferenceContextFunctionImport is the imported name token of a
	// `use function` clause.
	ReferenceContextFunctionImport
	// ReferenceContextConstImport is the imported name token of a
	// `use const` clause (simple or group form). Renaming a class-like or a
	// function must leave constant imports untouched.
	ReferenceContextConstImport
	// ReferenceContextClassLike is a class-like code usage: type hints,
	// object creation, extends/implements, instanceof, static scope, class
	// constants, attributes, trait use, catch types, and class imports.
	ReferenceContextClassLike
	// ReferenceContextComment is a token inside an AST comment (including
	// PHPDoc).
	ReferenceContextComment
)

type referenceContextSpan struct {
	start int
	end   int
	kind  ReferenceContextKind
}

// ReferenceContextIndex classifies byte ranges in one parsed file by AST
// context. Build it once per file and query every reference range in that file
// with ContextAt.
type ReferenceContextIndex struct {
	spans []referenceContextSpan
}

// BuildReferenceContextIndex parses content once and records the AST contexts
// of its class-like usages, function calls, function imports, and comments. It
// never returns nil; an unparseable file yields an index that reports
// ReferenceContextUnknown for every range.
func BuildReferenceContextIndex(content []byte) *ReferenceContextIndex {
	idx := &ReferenceContextIndex{}
	if len(content) == 0 {
		return idx
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return idx
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return idx
	}

	contentLen := len(content)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "comment":
			r := n.Range()
			idx.addSpan(int(r.StartByte), int(r.EndByte), contentLen, ReferenceContextComment) //nolint:gosec // tree-sitter positions are non-negative
			return
		case "name", "qualified_name":
			if kind := classifyNameContext(n, content); kind != ReferenceContextUnknown {
				r := n.Range()
				idx.addSpan(int(r.StartByte), int(r.EndByte), contentLen, kind) //nolint:gosec // tree-sitter positions are non-negative
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return idx
}

func (idx *ReferenceContextIndex) addSpan(start, end, contentLen int, kind ReferenceContextKind) {
	if start < 0 || end <= start || end > contentLen {
		return
	}
	idx.spans = append(idx.spans, referenceContextSpan{start: start, end: end, kind: kind})
}

// ContextAt returns the most specific context whose AST span contains
// [start, end). Unmatched ranges report ReferenceContextUnknown.
func (idx *ReferenceContextIndex) ContextAt(start, end int) ReferenceContextKind {
	if idx == nil || start < 0 || end <= start {
		return ReferenceContextUnknown
	}
	bestKind := ReferenceContextUnknown
	bestWidth := -1
	for _, span := range idx.spans {
		if span.start > start || span.end < end {
			continue
		}
		if span.kind == ReferenceContextUnknown {
			continue
		}
		width := span.end - span.start
		if bestWidth < 0 || width < bestWidth {
			bestKind = span.kind
			bestWidth = width
		}
	}
	return bestKind
}

func classifyNameContext(n *treesitter.Node, content []byte) ReferenceContextKind {
	if n == nil {
		return ReferenceContextUnknown
	}
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		switch parent.Kind() {
		case "namespace_use_clause":
			imported := useClauseImportedNameNode(parent)
			if imported == nil || !nodeContainsNode(imported, n) {
				return ReferenceContextUnknown
			}
			switch useClauseEffectiveImportType(parent, content) {
			case "function":
				return ReferenceContextFunctionImport
			case "const":
				return ReferenceContextConstImport
			case "":
				return ReferenceContextClassLike
			default:
				return ReferenceContextUnknown
			}
		case "namespace_use_declaration":
			// Group base namespace names are not imported symbol tokens.
			return ReferenceContextUnknown
		case "function_call_expression":
			fn := parent.ChildByFieldName("function")
			if fn != nil && nodeContainsNode(fn, n) {
				return ReferenceContextFunctionCall
			}
		case "object_creation_expression":
			if classNode := objectCreationClassNameNode(parent); classNode != nil && nodeContainsNode(classNode, n) {
				return ReferenceContextClassLike
			}
		case "base_clause", "class_interface_clause", "named_type", "attribute", "use_declaration":
			return ReferenceContextClassLike
		case "binary_expression":
			op := parent.ChildByFieldName("operator")
			right := parent.ChildByFieldName("right")
			if op != nil && right != nil &&
				nodeText(op, content) == "instanceof" && nodeContainsNode(right, n) {
				return ReferenceContextClassLike
			}
		case "scoped_call_expression", "scoped_property_access_expression":
			scope := parent.ChildByFieldName("scope")
			if scope != nil && nodeContainsNode(scope, n) {
				return ReferenceContextClassLike
			}
		case "class_constant_access_expression":
			// The class/qualifier is the first named child; the second is the
			// constant name (class-constant access has no field names).
			for i := uint(0); i < parent.NamedChildCount(); i++ {
				child := parent.NamedChild(i)
				if child == nil {
					continue
				}
				if nodeContainsNode(child, n) {
					return ReferenceContextClassLike
				}
				break
			}
		}
	}
	return ReferenceContextUnknown
}

func nodeContainsNode(outer, inner *treesitter.Node) bool {
	if outer == nil || inner == nil {
		return false
	}
	or := outer.Range()
	ir := inner.Range()
	return or.StartByte <= ir.StartByte && ir.EndByte <= or.EndByte
}

func objectCreationClassNameNode(node *treesitter.Node) *treesitter.Node {
	if node == nil {
		return nil
	}
	for i := uint(0); i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.Kind() {
		case "name", "qualified_name":
			return child
		}
	}
	return nil
}
