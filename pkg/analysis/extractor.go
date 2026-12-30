package analysis

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

//go:embed queries/definitions.scm
var queryFS embed.FS

type SymbolKind string

const (
	SymbolKindClass     SymbolKind = "class"
	SymbolKindInterface SymbolKind = "interface"
	SymbolKindTrait     SymbolKind = "trait"
	SymbolKindEnum      SymbolKind = "enum"
	SymbolKindFunction  SymbolKind = "function"
	SymbolKindMethod    SymbolKind = "method"
	SymbolKindProperty  SymbolKind = "property"
	SymbolKindUsage     SymbolKind = "usage"
	// SymbolKindTraitUse is an index edge, not a declaration: Name is the class
	// using the trait and ParentName is the trait FQCN.
	SymbolKindTraitUse SymbolKind = "trait_use"
	// SymbolKindTraitAlias records one trait adaptation row: Name is the class
	// containing the use statement, ParentName the trait, MethodName the
	// original method, and AliasName/Visibility/Excluded the adaptation.
	SymbolKindTraitAlias SymbolKind = "trait_alias"
)

type Symbol struct {
	Name         string
	Kind         SymbolKind
	ParentName   string
	Interfaces   []string
	Range        Range
	FilePath     string
	ReturnType   Type
	DeclaredType Type

	// FunctionCandidates records ordered PHPDoc function-link candidates for
	// index-time declaration proving. It is not persisted to storage.
	FunctionCandidates []string

	// TemplateParams holds @template declarations attached to a class-like,
	// function, or method symbol. TemplateArgs holds canonical
	// @extends/@implements parent types for class-like symbols.
	TemplateParams TemplateParams
	TemplateArgs   string
	// ParamTypes encodes formal parameters as "$name=Type;...".
	ParamTypes string

	// Trait adaptation metadata, used by SymbolKindTraitAlias.
	MethodName string
	AliasName  string
	Visibility string
	Excluded   bool
}

func IsOffsetInsideUseDeclaration(content []byte, offset int) bool {
	if len(content) == 0 || offset < 0 || offset > len(content) {
		return false
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return false
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return false
	}

	found := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			r := n.Range()
			start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
			end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
			if start <= offset && offset <= end {
				found = true
				return
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
			if found {
				return
			}
		}
	}

	walk(root)
	return found
}

func FindUseClauseNameRanges(content []byte, fullName string) [][2]int {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 8)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_clause" {
			nameNode := n.ChildByFieldName("name")
			if nameNode == nil {
				for i := uint(0); i < n.NamedChildCount(); i++ {
					c := n.NamedChild(i)
					if c == nil {
						continue
					}
					if c.Kind() == "qualified_name" || c.Kind() == "name" || c.Kind() == "namespace_name" {
						nameNode = c
						break
					}
				}
			}
			if nameNode != nil {
				text := canonicalNamespaceText(nodeText(nameNode, content))
				if text == fullName {
					r := nameNode.Range()
					start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
					end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
					if start >= 0 && end > start && end <= len(content) {
						if content[start] == '\\' {
							start++
						}
						// Replace the whole raw name span: the canonical text may be
						// shorter than the source when it embeds comments or whitespace.
						if start < end {
							out = append(out, [2]int{start, end})
						}
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

// FindFunctionUseClauseNameRanges returns the raw source spans of the imported
// function name tokens in `use function` clauses that target fullName. Both
// simple clauses (`use function Foo\bar;`, `use function bar as baz;`) and
// group clauses (`use function Foo\{bar};`) are included; aliases are never
// part of the returned spans.
func FindFunctionUseClauseNameRanges(content []byte, fullName string) [][2]int {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 4)
	addClause := func(clause *treesitter.Node, basePrefix string) {
		if clause == nil {
			return
		}
		clauseType := useClauseEffectiveImportType(clause, content)
		if clauseType != "function" {
			return
		}
		nameNode := clause.ChildByFieldName("name")
		if nameNode == nil {
			for i := uint(0); i < clause.NamedChildCount(); i++ {
				c := clause.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" || c.Kind() == "name" {
					nameNode = c
					break
				}
			}
		}
		if nameNode == nil {
			return
		}
		imported := canonicalNamespaceText(nodeText(nameNode, content))
		if imported == "" {
			return
		}
		if basePrefix != "" {
			imported = strings.TrimPrefix(strings.TrimSuffix(basePrefix, "\\")+"\\"+strings.TrimPrefix(imported, "\\"), "\\")
		}
		if !strings.EqualFold(strings.TrimPrefix(imported, "\\"), fullName) {
			return
		}
		r := nameNode.Range()
		start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
		end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
		if start < 0 || end <= start || end > len(content) {
			return
		}
		out = append(out, [2]int{start, end})
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			groupBase := ""
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
					groupBase = canonicalNamespaceText(nodeText(c, content))
					break
				}
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				if child == nil {
					continue
				}
				switch child.Kind() {
				case "namespace_use_clause":
					addClause(child, "")
				case "namespace_use_group":
					base := groupBase
					baseNode := child.ChildByFieldName("prefix")
					if baseNode == nil {
						baseNode = child.ChildByFieldName("name")
					}
					if baseNode == nil {
						for j := uint(0); j < child.NamedChildCount(); j++ {
							c := child.NamedChild(j)
							if c == nil {
								continue
							}
							if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
								baseNode = c
								break
							}
						}
					}
					if baseNode != nil {
						if b := canonicalNamespaceText(nodeText(baseNode, content)); b != "" {
							base = b
						}
					}
					for j := uint(0); j < child.NamedChildCount(); j++ {
						clause := child.NamedChild(j)
						if clause == nil || clause.Kind() != "namespace_use_clause" {
							continue
						}
						addClause(clause, base)
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func FindUseClauseRangeCovering(content []byte, startByte, endByte int) (clauseRange [2]int, ok bool) {
	if len(content) == 0 {
		return [2]int{}, false
	}
	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return [2]int{}, false
	}
	defer doc.Tree.Close()
	root := doc.Tree.RootNode()
	if root == nil {
		return [2]int{}, false
	}
	var out [2]int
	found := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "namespace_use_clause" {
			r := n.Range()
			sb := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
			eb := int(r.EndByte)   //nolint:gosec // tree-sitter node positions are non-negative
			if sb <= startByte && endByte <= eb {
				out = [2]int{sb, eb}
				found = true
				return
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	return out, found
}

// FindGroupUseClauseRelativeBaseRanges finds ranges for the *relative* base segment inside group use clauses,
// when the group base is a prefix of oldBase.
// Example: oldBase=App\Foo, newBase=App\Bar, and file contains: use App\{Foo\Foo, Foo\Foo as X};
// It will return ranges corresponding to the leading "Foo" inside each clause name, to be replaced with "Bar".
func FindGroupUseClauseRelativeBaseRanges(content []byte, oldBase, newBase string) ([][2]int, string) {
	oldBase = strings.TrimPrefix(strings.TrimSpace(oldBase), "\\")
	newBase = strings.TrimPrefix(strings.TrimSpace(newBase), "\\")
	if len(content) == 0 || oldBase == "" || newBase == "" {
		return nil, ""
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil, ""
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil, ""
	}

	out := make([][2]int, 0, 8)
	seen := map[[2]int]struct{}{}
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

	newRel := ""

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			var group *treesitter.Node
			var baseNode *treesitter.Node
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "namespace_use_group" {
					group = c
				}
				if baseNode == nil && (c.Kind() == "namespace_name" || c.Kind() == "qualified_name") {
					baseNode = c
				}
			}
			if group != nil && baseNode != nil {
				baseText := canonicalNamespaceText(nodeText(baseNode, content))
				if baseText != "" && strings.HasPrefix(oldBase, baseText+"\\") && strings.HasPrefix(newBase, baseText+"\\") {
					oldRel := strings.TrimPrefix(oldBase, baseText+"\\")
					newRel = strings.TrimPrefix(newBase, baseText+"\\")
					if oldRel != "" && newRel != "" {
						for j := uint(0); j < group.NamedChildCount(); j++ {
							clause := group.NamedChild(j)
							if clause == nil || clause.Kind() != "namespace_use_clause" {
								continue
							}
							nameNode := clause.ChildByFieldName("name")
							if nameNode == nil {
								for k := uint(0); k < clause.NamedChildCount(); k++ {
									cc := clause.NamedChild(k)
									if cc == nil {
										continue
									}
									if cc.Kind() == "qualified_name" || cc.Kind() == "namespace_name" || cc.Kind() == "name" {
										nameNode = cc
										break
									}
								}
							}
							if nameNode == nil {
								continue
							}
							r := nameNode.Range()
							start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
							end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
							if start < 0 || end <= start || end > len(content) {
								continue
							}
							rawName := nodeText(nameNode, content)
							text := canonicalNamespaceText(rawName)
							if strings.HasPrefix(text, oldRel) {
								if len(text) == len(oldRel) || (len(text) > len(oldRel) && text[len(oldRel)] == '\\') {
									// Replace only the relative base prefix, covering any
									// comments/whitespace embedded inside it.
									if spanStart, spanEnd, ok := rawCanonicalPrefixSpan(rawName, len(oldRel)); ok {
										add(start+spanStart, start+spanEnd)
									}
								}
							}
						}
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	if len(out) == 0 {
		return nil, ""
	}
	return out, newRel
}

func FindSimpleUseDeclarationByteRanges(content []byte, fullName string) [][2]int {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 4)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			var clause *treesitter.Node
			var group *treesitter.Node
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "namespace_use_group" {
					group = c
				}
				if c.Kind() == "namespace_use_clause" {
					clause = c
				}
			}
			if group != nil || clause == nil {
				goto children
			}
			if clause.ChildByFieldName("alias") != nil {
				goto children
			}
			nameNode := clause.ChildByFieldName("name")
			if nameNode == nil {
				for i := uint(0); i < clause.NamedChildCount(); i++ {
					c := clause.NamedChild(i)
					if c == nil {
						continue
					}
					if c.Kind() == "qualified_name" || c.Kind() == "name" || c.Kind() == "namespace_name" {
						nameNode = c
						break
					}
				}
			}
			if nameNode != nil {
				text := canonicalNamespaceText(nodeText(nameNode, content))
				if text == fullName {
					r := n.Range()
					start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
					end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
					if start >= 0 && end >= start && end <= len(content) {
						for end < len(content) {
							if content[end] == '\n' {
								end++
								break
							}
							if content[end] == '\r' {
								end++
								continue
							}
							break
						}
						out = append(out, [2]int{start, end})
					}
				}
			}
		}
	children:
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func FindGroupUseClauseNameRanges(content []byte, fullName string) [][2]int {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return nil
	}

	// Extract the short name from the full name
	parts := strings.Split(fullName, "\\")
	if len(parts) == 0 {
		return nil
	}
	shortName := parts[len(parts)-1]

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 8)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			// Check if this is a group use declaration
			var group *treesitter.Node
			var baseNode *treesitter.Node
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "namespace_use_group" {
					group = c
				}
				if baseNode == nil && (c.Kind() == "namespace_name" || c.Kind() == "qualified_name") {
					baseNode = c
				}
			}

			declType := useDeclarationImportType(n, content)
			// Only process class-like group use declarations; function and
			// const imports share names in separate symbol tables.
			if group != nil && baseNode != nil && declType == "" {
				baseText := canonicalNamespaceText(nodeText(baseNode, content))

				// Check if the full name matches the base namespace + short name
				var expectedFullName string
				if baseText != "" {
					expectedFullName = baseText + "\\" + shortName
				} else {
					expectedFullName = shortName
				}

				if expectedFullName == fullName {
					// Look for the short name within the group use clauses
					for j := uint(0); j < group.NamedChildCount(); j++ {
						clause := group.NamedChild(j)
						if clause == nil || clause.Kind() != "namespace_use_clause" {
							continue
						}
						if clauseType := useDeclarationImportType(clause, content); clauseType == "function" || clauseType == "const" {
							continue
						}

						nameNode := clause.ChildByFieldName("name")
						if nameNode == nil {
							for k := uint(0); k < clause.NamedChildCount(); k++ {
								cc := clause.NamedChild(k)
								if cc == nil {
									continue
								}
								if cc.Kind() == "qualified_name" || cc.Kind() == "name" || cc.Kind() == "namespace_name" {
									nameNode = cc
									break
								}
							}
						}

						if nameNode != nil {
							text := canonicalNamespaceText(nodeText(nameNode, content))
							if text == shortName {
								r := nameNode.Range()
								start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
								end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
								if start >= 0 && end > start && end <= len(content) {
									if content[start] == '\\' {
										start++
									}
									// Replace the whole raw clause name span so embedded
									// comments/whitespace are removed with it.
									if start < end {
										out = append(out, [2]int{start, end})
									}
								}
							}
						}
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func FindGroupUseBaseRanges(content []byte, oldNS, fullName string) [][2]int {
	oldNS = strings.TrimPrefix(strings.TrimSpace(oldNS), "\\")
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || oldNS == "" || fullName == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 4)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			var baseNode *treesitter.Node
			var group *treesitter.Node
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "namespace_use_group" {
					group = c
				}
				if baseNode == nil && (c.Kind() == "namespace_name" || c.Kind() == "qualified_name") {
					baseNode = c
				}
			}
			if group == nil || baseNode == nil {
				goto children
			}
			baseText := canonicalNamespaceText(nodeText(baseNode, content))
			if baseText != oldNS {
				goto children
			}
			contains := false
			for i := uint(0); i < group.NamedChildCount(); i++ {
				clause := group.NamedChild(i)
				if clause == nil || clause.Kind() != "namespace_use_clause" {
					continue
				}
				nameNode := clause.ChildByFieldName("name")
				if nameNode == nil {
					for j := uint(0); j < clause.NamedChildCount(); j++ {
						c := clause.NamedChild(j)
						if c == nil {
							continue
						}
						if c.Kind() == "qualified_name" || c.Kind() == "name" {
							nameNode = c
							break
						}
					}
				}
				nameText := canonicalNamespaceText(nodeText(nameNode, content))
				if nameText == "" {
					continue
				}
				full := strings.TrimSuffix(baseText, "\\") + "\\" + strings.TrimPrefix(nameText, "\\")
				full = strings.TrimPrefix(full, "\\")
				if full == fullName {
					contains = true
					break
				}
			}
			if contains {
				r := baseNode.Range()
				start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
				end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
				if start >= 0 && end >= start && end <= len(content) {
					if start < len(content) && content[start] == '\\' {
						start++
					}
					out = append(out, [2]int{start, end})
				}
			}
		}
	children:
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func FindFullyQualifiedNameRanges(content []byte, fullName string) [][2]int {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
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
		nStart := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
		nEnd := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
		if nStart < 0 || nEnd > len(content) || nEnd <= nStart {
			return
		}
		rawName := bytesToString(content[nStart:nEnd])
		if !strings.HasPrefix(rawName, "\\") {
			return
		}
		canonical := canonicalNamespaceText(rawName)
		if canonical != fullName {
			return
		}
		// Exclude the leading separator and cover the full raw prefix span so
		// comments embedded in the name are replaced with the name.
		spanStart, spanEnd, ok := rawCanonicalPrefixSpan(rawName, len(fullName))
		if !ok {
			return
		}
		add(nStart+spanStart, nStart+spanEnd)
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "qualified_name" || n.Kind() == "namespace_name" {
			matchNode(n)
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

// CachedNamespaceInfo returns the namespace info already computed for doc, if
// any, without scanning the tree. Callers must treat the result as read-only.
func CachedNamespaceInfo(doc *Document) *NamespaceInfo {
	if doc == nil {
		return nil
	}
	return doc.nsInfo
}

func buildNamespaceInfoFromDoc(doc *Document) *NamespaceInfo {
	if doc == nil {
		return &NamespaceInfo{Aliases: make(map[string]string), ClassAliases: make(map[string]string), FunctionAliases: make(map[string]string), ConstAliases: make(map[string]string), explicitFunctionAliases: make(map[string]bool)}
	}
	doc.nsOnce.Do(func() {
		doc.nsInfo = scanNamespaceInfoFromDoc(doc)
	})
	return doc.nsInfo
}

func scanNamespaceInfoFromDoc(doc *Document) *NamespaceInfo {
	info := &NamespaceInfo{Aliases: make(map[string]string), ClassAliases: make(map[string]string), FunctionAliases: make(map[string]string), ConstAliases: make(map[string]string), explicitFunctionAliases: make(map[string]bool)}
	if doc == nil || doc.Tree == nil {
		return info
	}
	root := doc.Tree.RootNode()
	if root == nil {
		return info
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}

		switch n.KindId() {
		case kindIDNamespaceDefinition:
			if info.Namespace == "" {
				nameNode := childByFieldID(n, fieldIDName)
				if nameNode != nil {
					info.Namespace = canonicalNamespaceText(nodeText(nameNode, doc.Content))
				}
			}
		case kindIDNamespaceUseDeclaration:
			extractUseAliasesFromUseDeclaration(n, doc.Content, info.Aliases, info.ClassAliases, info.FunctionAliases, info.ConstAliases, info.explicitFunctionAliases)
		}

		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			walk(child)
		}
	}

	walk(root)
	return info
}

type parsedUseClause struct {
	nameNode      *treesitter.Node
	base          string
	target        string
	alias         string
	explicitAlias bool
	importType    string
}

// canonicalUseName validates and canonicalizes an imported name token. A
// single leading backslash is allowed and dropped; empty segments, trailing
// separators, repeated separators and non-identifier segments are rejected so
// malformed use declarations never invent aliases or usage rows.
func canonicalUseName(raw string) (string, bool) {
	stripped := stripNamespaceTrivia(raw)
	if stripped == "" {
		return "", false
	}
	if strings.HasPrefix(stripped, "\\") {
		stripped = stripped[1:]
		if stripped == "" || strings.HasPrefix(stripped, "\\") {
			return "", false
		}
	}
	if strings.HasSuffix(stripped, "\\") || !isPHPQualifiedName(stripped) {
		return "", false
	}
	return stripped, true
}

// useClauseHasAsToken reports whether the clause carries an `as` keyword. A
// clause with `as` but no alias node is syntactically incomplete.
func useClauseHasAsToken(clause *treesitter.Node) bool {
	if clause == nil {
		return false
	}
	count := clause.ChildCount()
	for i := uint(0); i < count; i++ {
		c := clause.Child(i)
		if c != nil && c.Kind() == "as" {
			return true
		}
	}
	return false
}

// useDeclarationGroupBase returns the namespace prefix of a group use
// declaration. The prefix is a direct named child of the declaration outside
// the group node.
func useDeclarationGroupBase(useDecl *treesitter.Node, content []byte) (string, bool) {
	if useDecl == nil {
		return "", false
	}
	count := useDecl.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c := useDecl.NamedChild(i)
		if c == nil {
			continue
		}
		switch c.KindId() {
		case kindIDNamespaceUseGroup:
			return "", false
		case kindIDQualifiedName, kindIDNamespaceName:
			if c.HasError() {
				return "", false
			}
			base, ok := canonicalUseName(nodeText(c, content))
			if !ok || base == "" {
				return "", false
			}
			return base, true
		}
	}
	return "", false
}

// parseUseClause validates one namespace_use_clause and computes its canonical
// target, implicit/explicit alias and effective import kind. Malformed clauses
// report ok=false instead of producing guessed bindings.
func parseUseClause(clause, useDecl, group *treesitter.Node, content []byte) (parsedUseClause, bool) {
	if clause == nil || clause.KindId() != kindIDNamespaceUseClause || clause.HasError() {
		return parsedUseClause{}, false
	}
	nameNode := useClauseImportedNameNode(clause)
	if nameNode == nil || nameNode.HasError() {
		return parsedUseClause{}, false
	}
	imported, ok := canonicalUseName(nodeText(nameNode, content))
	if !ok || imported == "" {
		return parsedUseClause{}, false
	}
	aliasNode := useClauseAliasNode(clause, nameNode)
	if aliasNode == nil && useClauseHasAsToken(clause) {
		return parsedUseClause{}, false
	}
	alias := ""
	explicitAlias := false
	if aliasNode != nil {
		if aliasNode.HasError() {
			return parsedUseClause{}, false
		}
		alias = strings.TrimSpace(stripNamespaceTrivia(nodeText(aliasNode, content)))
		if !isPHPIdentifier(alias) {
			return parsedUseClause{}, false
		}
		explicitAlias = true
	}
	base := ""
	if group != nil {
		if group.HasError() {
			return parsedUseClause{}, false
		}
		base, ok = useDeclarationGroupBase(useDecl, content)
		if !ok || base == "" {
			return parsedUseClause{}, false
		}
	}
	target := imported
	if base != "" {
		target = base + "\\" + imported
	}
	if strings.HasPrefix(target, "\\") || !isPHPQualifiedName(target) {
		return parsedUseClause{}, false
	}
	if alias == "" {
		if idx := strings.LastIndex(target, "\\"); idx >= 0 {
			alias = target[idx+1:]
		} else {
			alias = target
		}
	}
	if !isPHPIdentifier(alias) {
		return parsedUseClause{}, false
	}
	return parsedUseClause{
		nameNode:      nameNode,
		base:          base,
		target:        target,
		alias:         alias,
		explicitAlias: explicitAlias,
		importType:    useClauseEffectiveImportType(clause, content),
	}, true
}

func applyUseAlias(parsed parsedUseClause, out map[string]string, classOut map[string]string, functionOut map[string]string, constOut map[string]string, explicitFunctionOut map[string]bool) {
	alias := parsed.alias
	target := parsed.target
	if alias == "" || target == "" {
		return
	}
	if out != nil {
		out[alias] = target
	}
	if parsed.importType == "" && classOut != nil {
		classOut[alias] = target
	}
	if parsed.importType == "function" && functionOut != nil {
		functionOut[alias] = target
		if explicitFunctionOut != nil {
			if parsed.explicitAlias {
				explicitFunctionOut[alias] = true
			} else {
				delete(explicitFunctionOut, alias)
			}
		}
	}
	if parsed.importType == "const" && constOut != nil {
		constOut[alias] = target
	}
}

func extractUseAliasesFromUseDeclaration(useDecl *treesitter.Node, content []byte, out map[string]string, classOut map[string]string, functionOut map[string]string, constOut map[string]string, explicitFunctionOut map[string]bool) {
	if useDecl == nil || useDecl.HasError() {
		return
	}
	count := useDecl.NamedChildCount()
	for i := uint(0); i < count; i++ {
		child := useDecl.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.KindId() {
		case kindIDNamespaceUseClause:
			if parsed, ok := parseUseClause(child, useDecl, nil, content); ok {
				applyUseAlias(parsed, out, classOut, functionOut, constOut, explicitFunctionOut)
			}
		case kindIDNamespaceUseGroup:
			if child.HasError() {
				continue
			}
			groupCount := child.NamedChildCount()
			for j := uint(0); j < groupCount; j++ {
				clause := child.NamedChild(j)
				if clause == nil || clause.KindId() != kindIDNamespaceUseClause {
					continue
				}
				if parsed, ok := parseUseClause(clause, useDecl, child, content); ok {
					applyUseAlias(parsed, out, classOut, functionOut, constOut, explicitFunctionOut)
				}
			}
		}
	}
}

// useDeclarationImportType returns the `function` or `const` import type token
// attached to a use declaration or clause, or "" for a class/namespace import.
func useDeclarationImportType(n *treesitter.Node, content []byte) string {
	if n == nil {
		return ""
	}
	typeNode := childByFieldID(n, fieldIDType)
	if typeNode == nil {
		return ""
	}
	kind := strings.ToLower(nodeText(typeNode, content))
	switch kind {
	case "function", "const":
		return kind
	}
	return ""
}

// useClauseImportedNameNode returns the token node naming what a
// namespace_use_clause imports (never the alias node).
func useClauseImportedNameNode(clause *treesitter.Node) *treesitter.Node {
	if clause == nil {
		return nil
	}
	if nameNode := childByFieldID(clause, fieldIDName); nameNode != nil {
		return nameNode
	}
	count := clause.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c := clause.NamedChild(i)
		if c == nil {
			continue
		}
		switch c.KindId() {
		case kindIDQualifiedName, kindIDNamespaceName, kindIDName:
			return c
		}
	}
	return nil
}

// useClauseAliasNode returns the explicit alias token of a use clause, if any.
func useClauseAliasNode(clause, imported *treesitter.Node) *treesitter.Node {
	if clause == nil {
		return nil
	}
	if aliasNode := childByFieldID(clause, fieldIDAlias); aliasNode != nil {
		return aliasNode
	}
	count := clause.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c := clause.NamedChild(i)
		if c == nil || c.KindId() != kindIDName {
			continue
		}
		if imported != nil && c.Id() == imported.Id() {
			continue
		}
		return c
	}
	return nil
}

// useClauseEffectiveImportType returns the function/const import type for a
// clause. It falls back to the enclosing use declaration for group imports
// such as `use function App\{helper as h};`, and to the first clause of flat
// comma-separated imports such as `use const A, B;` where tree-sitter attaches
// the type only to the first clause.
func useClauseEffectiveImportType(clause *treesitter.Node, content []byte) string {
	if clause == nil {
		return ""
	}
	if t := useDeclarationImportType(clause, content); t != "" {
		return t
	}
	parent := clause.Parent()
	if parent == nil {
		return ""
	}
	switch parent.KindId() {
	case kindIDNamespaceUseGroup:
		for p := parent.Parent(); p != nil; p = p.Parent() {
			switch p.KindId() {
			case kindIDNamespaceUseGroup:
				continue
			case kindIDNamespaceUseDeclaration:
				return useDeclarationImportType(p, content)
			default:
				return ""
			}
		}
		return ""
	case kindIDNamespaceUseDeclaration:
		if t := useDeclarationImportType(parent, content); t != "" {
			return t
		}
		count := parent.NamedChildCount()
		for i := uint(0); i < count; i++ {
			c := parent.NamedChild(i)
			if c != nil && c.KindId() == kindIDNamespaceUseClause {
				return useDeclarationImportType(c, content)
			}
		}
		return ""
	default:
		return ""
	}
}

// functionImportGroupBase returns the group namespace prefix of a function
// import clause, or "" for an unqualified/global import.
func functionImportGroupBase(clause *treesitter.Node, content []byte) string {
	if clause == nil {
		return ""
	}
	for p := clause.Parent(); p != nil; p = p.Parent() {
		switch p.KindId() {
		case kindIDNamespaceUseGroup:
			baseNode := childByFieldID(p, fieldIDPrefix)
			if baseNode == nil {
				baseNode = childByFieldID(p, fieldIDName)
			}
			if baseNode == nil {
				count := p.NamedChildCount()
				for i := uint(0); i < count; i++ {
					c := p.NamedChild(i)
					if c == nil {
						continue
					}
					if c.KindId() == kindIDQualifiedName || c.KindId() == kindIDNamespaceName {
						baseNode = c
						break
					}
				}
			}
			if baseNode != nil {
				if base := canonicalNamespaceText(nodeText(baseNode, content)); base != "" {
					return base
				}
			}
		case kindIDNamespaceUseDeclaration:
			count := p.NamedChildCount()
			for i := uint(0); i < count; i++ {
				c := p.NamedChild(i)
				if c == nil {
					continue
				}
				if c.KindId() == kindIDQualifiedName || c.KindId() == kindIDNamespaceName {
					return canonicalNamespaceText(nodeText(c, content))
				}
			}
			return ""
		default:
			return ""
		}
	}
	return ""
}

// resolveFunctionImportUsageName resolves the imported name token of a
// `use function` clause to the full function name it targets. Explicit and
// implicit aliases are matched case-insensitively through NamespaceInfo, with
// group base resolution as a fallback.
func resolveFunctionImportUsageName(clause, importedNode *treesitter.Node, doc *Document, nsInfo *NamespaceInfo) string {
	if clause == nil || importedNode == nil || doc == nil {
		return ""
	}
	content := doc.Content
	imported := canonicalNamespaceText(nodeText(importedNode, content))
	if imported == "" {
		return ""
	}

	alias := ""
	if aliasNode := useClauseAliasNode(clause, importedNode); aliasNode != nil {
		alias = canonicalNamespaceText(nodeText(aliasNode, content))
	}
	if alias == "" {
		alias = imported
		if idx := strings.LastIndex(alias, "\\"); idx >= 0 {
			alias = alias[idx+1:]
		}
	}

	if nsInfo != nil && alias != "" && len(nsInfo.FunctionAliases) > 0 {
		if target, ok := nsInfo.FunctionAliases[alias]; ok {
			if resolved := canonicalNamespaceText(target); resolved != "" {
				return resolved
			}
		}
		for mapAlias, target := range nsInfo.FunctionAliases {
			if !strings.EqualFold(mapAlias, alias) {
				continue
			}
			if resolved := canonicalNamespaceText(target); resolved != "" {
				return resolved
			}
		}
	}

	if base := functionImportGroupBase(clause, content); base != "" {
		full := strings.TrimSuffix(base, "\\") + "\\" + strings.TrimPrefix(imported, "\\")
		return strings.TrimPrefix(full, "\\")
	}
	return imported
}

func extractFirstClassLikeNameFromDoc(doc *Document) string {
	if doc == nil || doc.Tree == nil {
		return ""
	}
	root := doc.Tree.RootNode()
	if root == nil {
		return ""
	}

	var found string
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found != "" {
			return
		}
		switch n.KindId() {
		case kindIDClassDeclaration, kindIDInterfaceDeclaration, kindIDTraitDeclaration, kindIDEnumDeclaration:
			nameNode := childByFieldID(n, fieldIDName)
			found = strings.TrimSpace(nodeText(nameNode, doc.Content))
			return
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			walk(n.NamedChild(i))
			if found != "" {
				return
			}
		}
	}

	walk(root)
	return found
}

type Range struct {
	StartByte  uint32
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
}

type NamespaceInfo struct {
	Namespace string
	Aliases   map[string]string // alias -> full name (all use imports)
	// ClassAliases holds ordinary class/namespace imports for qualified names.
	ClassAliases map[string]string
	// FunctionAliases holds only `use function` imports so function calls can
	// resolve their own alias table without class/const imports interfering.
	FunctionAliases map[string]string
	// ConstAliases holds only `use const` imports so constant expressions can
	// resolve their own alias table without class imports interfering.
	ConstAliases map[string]string
	// explicitFunctionAliases marks `use function ... as alias` entries whose
	// call-site alias token must not be renamed when the target changes.
	explicitFunctionAliases map[string]bool
}

var (
	cachedQuery        *treesitter.Query
	cachedCaptureNames []string
	queryOnce          sync.Once
	queryInitErr       error

	queryCursorPool = sync.Pool{New: func() any { return treesitter.NewQueryCursor() }}

	kindOnce                 sync.Once
	kindBaseClause           uint16
	kindClassInterfaceClause uint16
	kindClassDeclaration     uint16
	kindInterfaceDeclaration uint16
	kindTraitDeclaration     uint16
	kindEnumDeclaration      uint16
	kindName                 uint16
	kindNamespaceUseDecl     uint16
	kindNamespaceUseClause   uint16
)

func initKindIDs() {
	kindOnce.Do(func() {
		lang := phpLanguage()
		kindBaseClause = lang.IdForNodeKind("base_clause", true)
		kindClassInterfaceClause = lang.IdForNodeKind("class_interface_clause", true)
		kindClassDeclaration = lang.IdForNodeKind("class_declaration", true)
		kindInterfaceDeclaration = lang.IdForNodeKind("interface_declaration", true)
		kindTraitDeclaration = lang.IdForNodeKind("trait_declaration", true)
		kindEnumDeclaration = lang.IdForNodeKind("enum_declaration", true)
		kindName = lang.IdForNodeKind("name", true)
		kindNamespaceUseDecl = lang.IdForNodeKind("namespace_use_declaration", true)
		kindNamespaceUseClause = lang.IdForNodeKind("namespace_use_clause", true)
	})
}

func init() {
	log.Println("Using tree-sitter-based parsing for symbol extraction")
}

func ExtractSymbols(doc *Document) ([]Symbol, error) {
	return ExtractSymbolsTreeSitter(doc)
}

func initQueries() error {
	queryOnce.Do(func() {
		data, err := queryFS.ReadFile("queries/definitions.scm")
		if err != nil {
			queryInitErr = err
			return
		}

		q, qerr := treesitter.NewQuery(phpLanguage(), string(data))
		if qerr != nil {
			queryInitErr = fmt.Errorf("query error: %v", qerr)
			return
		}

		cachedQuery = q
		cachedCaptureNames = cachedQuery.CaptureNames()
	})

	return queryInitErr
}

func buildNamespaceInfoFromContent(content []byte) *NamespaceInfo {
	if len(content) == 0 {
		return &NamespaceInfo{Aliases: map[string]string{}, ClassAliases: map[string]string{}, FunctionAliases: map[string]string{}, ConstAliases: map[string]string{}, explicitFunctionAliases: map[string]bool{}}
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return &NamespaceInfo{Aliases: map[string]string{}, ClassAliases: map[string]string{}, FunctionAliases: map[string]string{}, ConstAliases: map[string]string{}, explicitFunctionAliases: map[string]bool{}}
	}
	defer doc.Tree.Close()

	return buildNamespaceInfoFromDoc(doc)
}

func ExtractNamespaceAndAliases(content []byte) *NamespaceInfo {
	return buildNamespaceInfoFromContent(content)
}

// phpDocNamespaceContext describes the namespace and imports that apply to a
// byte range of a document. PHPDoc blocks are resolved against the context of
// their enclosing namespace block rather than a merged document-wide map.
type phpDocNamespaceContext struct {
	Start int
	End   int
	Info  *NamespaceInfo
}

// NamespaceContext is one byte range with the namespace and imports that apply
// to it. Consumers such as diagnostics resolve each PHPDoc span against its own
// enclosing context instead of a merged document-wide map.
type NamespaceContext = phpDocNamespaceContext

func ExtractNamespaceContexts(content []byte) []NamespaceContext {
	return phpDocNamespaceContextsFromContent(content)
}

func NamespaceContextInfoAt(contexts []NamespaceContext, offset int) *NamespaceInfo {
	return phpDocNamespaceContextAt(contexts, offset)
}

func newEmptyNamespaceInfo() *NamespaceInfo {
	return &NamespaceInfo{
		Aliases:                 make(map[string]string),
		ClassAliases:            make(map[string]string),
		FunctionAliases:         make(map[string]string),
		ConstAliases:            make(map[string]string),
		explicitFunctionAliases: make(map[string]bool),
	}
}

func phpDocNamespaceContextsFromContent(content []byte) []phpDocNamespaceContext {
	if len(content) == 0 {
		return []phpDocNamespaceContext{{Start: 0, End: 0, Info: newEmptyNamespaceInfo()}}
	}
	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return []phpDocNamespaceContext{{Start: 0, End: len(content), Info: newEmptyNamespaceInfo()}}
	}
	defer doc.Tree.Close()
	return phpDocNamespaceContextsFromDoc(doc)
}

// phpDocNamespaceContextsFromScopes builds the immutable context slice for a
// document from its namespace scope index. The full-document global context is
// first when content is non-empty, followed by each non-empty scope in index
// order; the global context is the sole fallback when no range is emitted.
func phpDocNamespaceContextsFromScopes(scopes *namespaceScopeIndex, contentLen int) []phpDocNamespaceContext {
	global := (*NamespaceInfo)(nil)
	var ranges []namespaceScopeRange
	if scopes != nil {
		global = scopes.global
		ranges = scopes.scopes
	}
	if global == nil {
		global = newEmptyNamespaceInfo()
	}
	contexts := make([]phpDocNamespaceContext, 0, len(ranges)+1)
	if contentLen > 0 {
		contexts = append(contexts, phpDocNamespaceContext{Start: 0, End: contentLen, Info: global})
	}
	for _, sc := range ranges {
		if sc.end > sc.start {
			contexts = append(contexts, phpDocNamespaceContext{Start: sc.start, End: sc.end, Info: sc.info})
		}
	}
	if len(contexts) == 0 {
		contexts = append(contexts, phpDocNamespaceContext{Start: 0, End: contentLen, Info: global})
	}
	return contexts
}

// phpDocNamespaceContextsFromDoc returns the per-document cached namespace
// contexts. The first caller populates them from extraction's query-derived
// scopes or from the full-tree fallback scan, and every later caller reuses that
// result; sync.Once makes concurrent first callers race-free and preserves the
// first result.
func phpDocNamespaceContextsFromDoc(doc *Document) []phpDocNamespaceContext {
	if doc == nil {
		return []phpDocNamespaceContext{{Start: 0, End: 0, Info: newEmptyNamespaceInfo()}}
	}
	doc.nsContextsOnce.Do(func() {
		doc.nsContextsCache = scanPhpDocNamespaceContextsFromDoc(doc)
	})
	return doc.nsContextsCache
}

// scanPhpDocNamespaceContextsFromDoc is the fallback context builder used when
// extraction has not populated the document cache yet.
func scanPhpDocNamespaceContextsFromDoc(doc *Document) []phpDocNamespaceContext {
	content := doc.Content
	if doc.Tree == nil || doc.Tree.RootNode() == nil {
		return phpDocNamespaceContextsFromScopes(nil, len(content))
	}

	var defs []treesitter.Node
	var uses []treesitter.Node
	var walk func(*treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		switch n.KindId() {
		case kindIDNamespaceDefinition:
			defs = append(defs, *n)
		case kindIDNamespaceUseDeclaration:
			uses = append(uses, *n)
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(doc.Tree.RootNode())

	return phpDocNamespaceContextsFromScopes(buildNamespaceScopes(defs, uses, content), len(content))
}

func phpDocNamespaceContextAt(contexts []phpDocNamespaceContext, offset int) *NamespaceInfo {
	var best *phpDocNamespaceContext
	bestSpan := 0
	for i := range contexts {
		c := &contexts[i]
		if offset < c.Start || offset >= c.End {
			continue
		}
		span := c.End - c.Start
		if best == nil || span < bestSpan {
			best = c
			bestSpan = span
		}
	}
	if best != nil && best.Info != nil {
		return best.Info
	}
	return newEmptyNamespaceInfo()
}

// namespaceScopeRange maps one namespace block (or a semicolon namespace's
// declaration-to-next-declaration range) to its own immutable NamespaceInfo.
type namespaceScopeRange struct {
	start int
	end   int
	info  *NamespaceInfo
}

// namespaceScopeIndex is the per-document namespace/alias scope table built
// from the same query controls used for extraction.
type namespaceScopeIndex struct {
	scopes []namespaceScopeRange
	global *NamespaceInfo
}

func (index *namespaceScopeIndex) atOffset(offset int) *NamespaceInfo {
	if index == nil {
		return newEmptyNamespaceInfo()
	}
	var best *NamespaceInfo
	bestSpan := 0
	for _, sc := range index.scopes {
		if offset < sc.start || offset >= sc.end {
			continue
		}
		span := sc.end - sc.start
		if best == nil || span < bestSpan {
			best = sc.info
			bestSpan = span
		}
	}
	if best != nil {
		return best
	}
	if index.global != nil {
		return index.global
	}
	return newEmptyNamespaceInfo()
}

func (index *namespaceScopeIndex) atNode(n *treesitter.Node) *NamespaceInfo {
	if n == nil {
		if index == nil {
			return newEmptyNamespaceInfo()
		}
		if index.global != nil {
			return index.global
		}
		return newEmptyNamespaceInfo()
	}
	return index.atOffset(int(n.StartByte())) //nolint:gosec // tree-sitter positions are non-negative
}

// buildNamespaceScopes builds per-block namespace/alias scopes for braced
// namespaces, unnamed global blocks, and semicolon namespace declarations.
// Blocks never share alias tables and unnamed/global scopes never inherit a
// namespace prefix.
func buildNamespaceScopes(defNodes, useNodes []treesitter.Node, content []byte) *namespaceScopeIndex {
	index := &namespaceScopeIndex{global: newEmptyNamespaceInfo()}
	if len(defNodes) == 0 {
		for i := range useNodes {
			extractUseAliasesFromUseDeclaration(&useNodes[i], content, index.global.Aliases, index.global.ClassAliases, index.global.FunctionAliases, index.global.ConstAliases, index.global.explicitFunctionAliases)
		}
		return index
	}

	type defRange struct {
		start  int
		end    int
		name   string
		braced bool
		info   *NamespaceInfo
	}
	recs := make([]defRange, 0, len(defNodes))
	for i := range defNodes {
		n := &defNodes[i]
		start := int(n.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
		end := int(n.EndByte())     //nolint:gosec // tree-sitter positions are non-negative
		if start < 0 {
			start = 0
		}
		if end > len(content) {
			end = len(content)
		}
		if end < start {
			end = start
		}
		name := ""
		if nameNode := childByFieldID(n, fieldIDName); nameNode != nil {
			name = canonicalNamespaceText(nodeText(nameNode, content))
		}
		recs = append(recs, defRange{
			start:  start,
			end:    end,
			name:   name,
			braced: childByFieldID(n, fieldIDBody) != nil,
		})
	}
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].start != recs[j].start {
			return recs[i].start < recs[j].start
		}
		return recs[i].end > recs[j].end
	})
	for i := range recs {
		if recs[i].braced {
			continue
		}
		end := len(content)
		for j := i + 1; j < len(recs); j++ {
			if recs[j].start > recs[i].start {
				end = recs[j].start
				break
			}
		}
		if end < recs[i].start {
			end = recs[i].start
		}
		recs[i].end = end
	}
	effectiveNames := make([]string, len(recs))
	for i := range recs {
		if recs[i].name == "" {
			effectiveNames[i] = ""
			recs[i].info = newEmptyNamespaceInfo()
			continue
		}
		prefix := ""
		bestParent := -1
		bestSpan := 0
		for j := 0; j < i; j++ {
			if recs[j].start <= recs[i].start && recs[i].end <= recs[j].end {
				span := recs[j].end - recs[j].start
				if bestParent == -1 || span < bestSpan {
					bestParent = j
					bestSpan = span
				}
			}
		}
		if bestParent >= 0 && effectiveNames[bestParent] != "" {
			prefix = effectiveNames[bestParent] + "\\"
		}
		effectiveNames[i] = prefix + recs[i].name
		recs[i].info = newEmptyNamespaceInfo()
		recs[i].info.Namespace = effectiveNames[i]
	}

	useOrder := make([]int, len(useNodes))
	for i := range useOrder {
		useOrder[i] = i
	}
	sort.SliceStable(useOrder, func(i, j int) bool {
		return useNodes[useOrder[i]].StartByte() < useNodes[useOrder[j]].StartByte()
	})
	for _, idx := range useOrder {
		u := &useNodes[idx]
		start := int(u.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
		target := index.global
		bestDef := -1
		bestSpan := 0
		for i := range recs {
			if start < recs[i].start || start >= recs[i].end {
				continue
			}
			span := recs[i].end - recs[i].start
			if bestDef == -1 || span < bestSpan {
				bestDef = i
				bestSpan = span
			}
		}
		if bestDef >= 0 {
			target = recs[bestDef].info
		}
		extractUseAliasesFromUseDeclaration(u, content, target.Aliases, target.ClassAliases, target.FunctionAliases, target.ConstAliases, target.explicitFunctionAliases)
	}

	index.scopes = make([]namespaceScopeRange, 0, len(recs))
	for i := range recs {
		index.scopes = append(index.scopes, namespaceScopeRange{start: recs[i].start, end: recs[i].end, info: recs[i].info})
	}
	return index
}

func CountNamespaceDefinitions(content []byte) int {
	if len(content) == 0 {
		return 0
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return 0
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return 0
	}

	count := 0
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_definition" {
			count++
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return count
}

func ExtractNamespaceNameByteRange(content []byte) (int, int, bool) {
	if len(content) == 0 {
		return 0, 0, false
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return 0, 0, false
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return 0, 0, false
	}

	var start, end int
	var found bool
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "namespace_definition" {
			nameNode := n.ChildByFieldName("name")
			if nameNode != nil {
				r := nameNode.Range()
				start = int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
				end = int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
				found = start >= 0 && end >= start && end <= len(content)
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
			if found {
				return
			}
		}
	}

	walk(root)
	return start, end, found
}

func ExtractFirstClassNameByteRange(content []byte) (int, int, bool) {
	if len(content) == 0 {
		return 0, 0, false
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return 0, 0, false
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return 0, 0, false
	}

	var start, end int
	found := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "class_declaration" {
			nameNode := n.ChildByFieldName("name")
			if nameNode != nil {
				r := nameNode.Range()
				start = int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
				end = int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
				found = start >= 0 && end > start && end <= len(content)
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
			if found {
				return
			}
		}
	}

	walk(root)
	return start, end, found
}

func FindNamespaceBaseReplacements(content []byte, oldBase string) [][2]int {
	oldBase = strings.Trim(oldBase, "\\")
	if len(content) == 0 || oldBase == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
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
		nStart := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
		nEnd := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
		if nStart < 0 || nEnd > len(content) || nEnd <= nStart {
			return
		}
		rawName := bytesToString(content[nStart:nEnd])
		canonical := canonicalNamespaceText(rawName)
		if canonical != oldBase && !strings.HasPrefix(canonical, oldBase+"\\") {
			return
		}
		// Cover the full raw span of the base prefix so comments or whitespace
		// embedded in the name are replaced with the new base.
		spanStart, spanEnd, ok := rawCanonicalPrefixSpan(rawName, len(oldBase))
		if !ok {
			return
		}
		add(nStart+spanStart, nStart+spanEnd)
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}

		// `namespace_use_group` clauses carry names relative to the group base,
		// not absolute namespace bases: in `use App\{Foo\Bar};` the clause
		// `Foo\Bar` is a member of `App`, so it must never be rewritten as the
		// absolute namespace `Foo`. The group base itself is matched on the
		// parent `namespace_use_declaration` above.
		if n.Kind() == "namespace_use_group" {
			return
		}

		switch n.Kind() {
		case "namespace_definition":
			nameNode := n.ChildByFieldName("name")
			matchNode(nameNode)
		case "namespace_use_declaration":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == nil {
					continue
				}
				if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
					matchNode(c)
				}
			}
		case "qualified_name", "namespace_name":
			matchNode(n)
		}

		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func ExtractFirstClassLikeName(content []byte) string {
	if len(content) == 0 {
		return ""
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return ""
	}
	defer doc.Tree.Close()

	return extractFirstClassLikeNameFromDoc(doc)
}

func bytesToString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func nodeText(node *treesitter.Node, content []byte) string {
	if node == nil {
		return ""
	}

	start := int(node.StartByte()) //nolint:gosec // tree-sitter node positions are non-negative
	end := int(node.EndByte())     //nolint:gosec // tree-sitter node positions are non-negative
	if start < 0 {
		start = 0
	}
	if end > len(content) {
		end = len(content)
	}
	if start >= end {
		return ""
	}
	return bytesToString(content[start:end])
}

// nodeTextAndRange reads a node's text and range with one position snapshot.
// Text clamping matches nodeText; the range preserves the node's raw range.
func nodeTextAndRange(node *treesitter.Node, content []byte) (string, Range) {
	if node == nil {
		return "", Range{}
	}
	r := node.Range()
	start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
	end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
	if start < 0 {
		start = 0
	}
	if end > len(content) {
		end = len(content)
	}
	text := ""
	if start < end {
		text = bytesToString(content[start:end])
	}
	return text, Range{
		StartByte: uint32(r.StartByte), //nolint:gosec // tree-sitter node positions are non-negative
		EndByte:   uint32(r.EndByte),   //nolint:gosec // tree-sitter node positions are non-negative
		StartPoint: Point{
			Row:    int(r.StartPoint.Row),    //nolint:gosec // tree-sitter node positions are non-negative
			Column: int(r.StartPoint.Column), //nolint:gosec // tree-sitter node positions are non-negative
		},
		EndPoint: Point{
			Row:    int(r.EndPoint.Row),    //nolint:gosec // tree-sitter node positions are non-negative
			Column: int(r.EndPoint.Column), //nolint:gosec // tree-sitter node positions are non-negative
		},
	}
}

// canonicalNamespaceText normalizes the source text of a namespace or
// qualified-name node into its canonical backslash-joined form without a
// leading backslash. Valid PHP allows comments and whitespace between
// namespace segments, and tree-sitter includes those comment tokens in the
// enclosing name node's text.
func canonicalNamespaceText(text string) string {
	return strings.TrimPrefix(stripNamespaceTrivia(text), "\\")
}

// rawCanonicalPrefixSpan maps the first canonicalChars characters of a
// namespace name's canonical form back to the raw source span inside text.
// The canonical form drops whitespace, comments and a leading global
// namespace separator, so the returned span starts after any leading backslash
// (leaving that separator in place) and ends just past the byte spelling the
// canonicalChars-th character, including any comments or whitespace embedded
// between or right after those bytes.
func rawCanonicalPrefixSpan(text string, canonicalChars int) (start, end int, ok bool) {
	if canonicalChars <= 0 || text == "" {
		return 0, 0, false
	}
	buf := []byte(text)
	skipTrivia := func(pos int) int {
		for pos < len(buf) {
			c := buf[pos]
			switch {
			case isPHPSpaceByte(c):
				pos++
			case c == '/' && pos+1 < len(buf) && buf[pos+1] == '/':
				pos = skipPHPLineComment(buf, pos, len(buf))
			case c == '/' && pos+1 < len(buf) && buf[pos+1] == '*':
				pos = skipPHPBlockComment(buf, pos, len(buf))
			case c == '#':
				pos = skipPHPLineComment(buf, pos, len(buf))
			default:
				return pos
			}
		}
		return pos
	}
	i := skipTrivia(0)
	if i < len(buf) && buf[i] == '\\' {
		// Leave the leading separator in place; any trivia after it stays
		// inside the replaced span like it did before comments were skipped.
		i++
	}
	if i >= len(buf) {
		return 0, 0, false
	}
	start = i
	consumed := 0
	for {
		i = skipTrivia(i)
		if i >= len(buf) {
			return 0, 0, false
		}
		i++
		consumed++
		if consumed == canonicalChars {
			return start, i, true
		}
	}
}

// stripNamespaceTrivia drops whitespace and comments from a qualified-name
// text while preserving a leading backslash.
func stripNamespaceTrivia(text string) string {
	if text == "" {
		return ""
	}
	needsStrip := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if isPHPSpaceByte(c) || c == '#' || (c == '/' && i+1 < len(text) && (text[i+1] == '/' || text[i+1] == '*')) {
			needsStrip = true
			break
		}
	}
	if !needsStrip {
		return text
	}
	buf := []byte(text)
	out := make([]byte, 0, len(buf))
	for i := 0; i < len(buf); {
		c := buf[i]
		switch {
		case isPHPSpaceByte(c):
			i++
		case c == '/' && i+1 < len(buf) && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, len(buf))
		case c == '/' && i+1 < len(buf) && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, len(buf))
		case c == '#':
			i = skipPHPLineComment(buf, i, len(buf))
		default:
			out = append(out, c)
			i++
		}
	}
	return string(out)
}

// pendingQueryCapture is a query capture that must be processed after the
// namespace/alias controls from the same query walk have been collected. The
// node is a value copy, which is safe for as long as the document tree lives.
type pendingQueryCapture struct {
	name string
	node treesitter.Node
}

// hasRelativeNamespaceNameSyntax reports whether content lexically contains a
// PHP relative namespace name: the `namespace` keyword followed by optional
// whitespace or comments and a backslash. PHP close-tag interpolation (`?>`)
// can appear inside a relative_name node, so any close-tag sequence is
// treated conservatively as potential relative-name syntax. It may produce
// false positives (for example inside strings or comments), which only cost
// extra tree traversal, but it must not miss any valid parseable relative name.
func hasRelativeNamespaceNameSyntax(content []byte) bool {
	if bytes.Contains(content, []byte("?>")) {
		return true
	}
	const keyword = "namespace"
	if len(content) < len(keyword)+1 {
		return false
	}
	for i := 0; i+len(keyword) <= len(content); i++ {
		matches := true
		for j := 0; j < len(keyword); j++ {
			c := content[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != keyword[j] {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		next := i + len(keyword)
		for {
			before := next
			next = skipPHPSpaceAndComments(content, next, len(content))
			for next < len(content) {
				r, size := utf8.DecodeRune(content[next:])
				if size == 0 {
					break
				}
				if !unicode.IsSpace(r) && r != '\u200B' && r != '\u2060' && r != '\uFEFF' {
					break
				}
				next += size
			}
			if next == before || next >= len(content) {
				break
			}
		}
		if next < len(content) && content[next] == '\\' {
			return true
		}
	}
	return false
}

func ExtractSymbolsTreeSitter(doc *Document) ([]Symbol, error) {
	if err := initQueries(); err != nil {
		return nil, err
	}
	initKindIDs()
	if doc.Tree == nil {
		return nil, fmt.Errorf("document tree is nil")
	}

	qc, qcOk := queryCursorPool.Get().(*treesitter.QueryCursor)
	if !qcOk || qc == nil {
		return nil, fmt.Errorf("failed to get query cursor from pool")
	}
	defer queryCursorPool.Put(qc)

	var pending []pendingQueryCapture
	var namespaceDefs []treesitter.Node
	var namespaceUses []treesitter.Node
	var traitUses []treesitter.Node
	root := doc.Tree.RootNode()
	useErrorFallback := root != nil && root.HasError()
	matches := qc.Matches(cachedQuery, root, doc.Content)
	captureNames := cachedCaptureNames

	for m := matches.Next(); m != nil; m = matches.Next() {
		for _, c := range m.Captures {
			if int(c.Index) >= len(captureNames) {
				continue
			}
			switch name := captureNames[c.Index]; name {
			case "namespace_control":
				namespaceDefs = append(namespaceDefs, c.Node)
			case "namespace_use_control":
				namespaceUses = append(namespaceUses, c.Node)
			case "trait_use_control":
				traitUses = append(traitUses, c.Node)
			default:
				pending = append(pending, pendingQueryCapture{name: name, node: c.Node})
			}
		}
	}

	scopes := buildNamespaceScopes(namespaceDefs, namespaceUses, doc.Content)
	// Seed the context cache from the query-derived scopes so PHPDoc usage
	// extraction, dependency collection, and call resolution do not rescan the
	// tree; an earlier fallback result remains authoritative via sync.Once.
	doc.nsContextsOnce.Do(func() {
		doc.nsContextsCache = phpDocNamespaceContextsFromScopes(scopes, len(doc.Content))
	})
	nsInfo := namespaceInfoFromControls(namespaceDefs, namespaceUses, doc.Content)
	doc.nsOnce.Do(func() {
		doc.nsInfo = nsInfo
	})
	useIndex := buildNamespaceUseRangeIndex(namespaceUses)
	meta := newExtractionMetaCache(doc)

	symbols := make([]Symbol, 0, len(pending))
	usageSpans := make([]usageSpan, 0)
	for i := range pending {
		pc := &pending[i]
		scopeInfo := scopes.atNode(&pc.node)
		localNS := scopeInfo.Namespace
		if s := createSymbolFromCaptureWithCache(pc.name, treesitter.QueryCapture{Node: pc.node}, doc, scopeInfo, localNS, useIndex, useErrorFallback, meta); s != nil {
			symbols = append(symbols, *s)
			if s.Kind == SymbolKindUsage {
				usageSpans = append(usageSpans, usageSpan{
					start: int(s.Range.StartByte),
					end:   int(s.Range.EndByte),
				})
			}
		}
	}

	// The grammar represents namespace-relative callees as relative_name, while
	// the shared query intentionally captures only ordinary names. Recover that
	// call form here so extraction and Pass 2 see the same canonical usage.
	if useErrorFallback || hasRelativeNamespaceNameSyntax(doc.Content) {
		var recoverCalls func(*treesitter.Node)
		recoverCalls = func(n *treesitter.Node) {
			if n == nil {
				return
			}
			if n.KindId() == kindIDFunctionCallExpression {
				if fn := childByFieldID(n, fieldIDFunction); fn != nil && fn.KindId() == kindIDRelativeName && !usageSpanCovered(usageSpans, int(fn.StartByte()), int(fn.EndByte())) {
					scopeInfo := scopes.atNode(fn)
					if s := createSymbolFromCaptureWithCache("usage", treesitter.QueryCapture{Node: *fn}, doc, scopeInfo, scopeInfo.Namespace, useIndex, useErrorFallback, meta); s != nil {
						symbols = append(symbols, *s)
						usageSpans = append(usageSpans, usageSpan{start: int(s.Range.StartByte), end: int(s.Range.EndByte)})
					}
				}
			}
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				recoverCalls(n.NamedChild(i))
			}
		}
		recoverCalls(root)
	}

	// Trait edges are appended after every query-emitted symbol, in tree
	// preorder, matching the old separate traversal. Usage rows recovered from
	// adaptation clauses are query-equivalent, so they stay ahead of the edges.
	var traitEdges []Symbol
	for i := range traitUses {
		scopeInfo := scopes.atNode(&traitUses[i])
		usages, edges := extractTraitUseSymbolsFromDeclaration(&traitUses[i], doc, scopeInfo, usageSpans)
		symbols = append(symbols, usages...)
		traitEdges = append(traitEdges, edges...)
	}
	symbols = append(symbols, traitEdges...)
	return symbols, nil
}

// usageSpan is the byte range of a tree-sitter usage node already emitted for
// the document. Trait adaptation usage recovery skips tokens covered by one so
// clean adaptation clauses never gain duplicate rows at the same position.
type usageSpan struct {
	start int
	end   int
}

func usageSpanCovered(spans []usageSpan, start, end int) bool {
	for _, span := range spans {
		if start < span.end && span.start < end {
			return true
		}
	}
	return false
}

// namespaceInfoFromControls builds the same NamespaceInfo as the old full-tree
// scan: the first non-empty namespace definition wins, and aliases are applied
// in tree preorder so a later duplicate alias overwrites an earlier one.
func namespaceInfoFromControls(namespaceDefs, namespaceUses []treesitter.Node, content []byte) *NamespaceInfo {
	info := &NamespaceInfo{Aliases: make(map[string]string), ClassAliases: make(map[string]string), FunctionAliases: make(map[string]string), ConstAliases: make(map[string]string), explicitFunctionAliases: make(map[string]bool)}
	for i := range namespaceDefs {
		if info.Namespace != "" {
			break
		}
		nameNode := childByFieldID(&namespaceDefs[i], fieldIDName)
		if nameNode != nil {
			info.Namespace = canonicalNamespaceText(nodeText(nameNode, content))
		}
	}
	for i := range namespaceUses {
		extractUseAliasesFromUseDeclaration(&namespaceUses[i], content, info.Aliases, info.ClassAliases, info.FunctionAliases, info.ConstAliases, info.explicitFunctionAliases)
	}
	return info
}

// extractTraitUseSymbolsFromDeclaration records `use TraitName;` inside a
// class-like body as trait_use edges. Adaptations (`as`, `insteadof`) are
// handled from the raw adaptation block so tree-sitter ERROR recovery cannot
// split qualified names or drop comma-separated clauses. Anonymous-class uses
// intentionally produce no edges.
func extractTraitUseSymbolsFromDeclaration(n *treesitter.Node, doc *Document, nsInfo *NamespaceInfo, usageSpans []usageSpan) (usages []Symbol, edges []Symbol) {
	if n == nil {
		return nil, nil
	}
	className := findEnclosingClassName(n, doc, nsInfo)
	if className == "" {
		return nil, nil
	}
	brace := traitAdaptationBraceOffset(*n, doc.Content)
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		ch := n.NamedChild(i)
		switch ch.KindId() {
		case kindIDName, kindIDQualifiedName, kindIDNamespaceName:
			// In ERROR-recovered multi-trait `insteadof` clauses tree-sitter
			// flattens excluded trait names into direct use_declaration
			// children after the adaptation block opened. They are not trait
			// uses of the class.
			if brace >= 0 && int(ch.StartByte()) >= brace {
				continue
			}
			traitName := resolveQualifiedName(nodeText(ch, doc.Content), nsInfo)
			if traitName != "" {
				edges = append(edges, Symbol{
					Name:       className,
					Kind:       SymbolKindTraitUse,
					ParentName: traitName,
					Range:      makeRangeFromNode(*ch),
					FilePath:   doc.Path,
				})
			}
		}
	}
	for _, sym := range extractTraitAdaptations(n, className, doc, nsInfo, usageSpans) {
		if sym.Kind == SymbolKindUsage {
			usages = append(usages, sym)
			continue
		}
		edges = append(edges, sym)
	}
	return usages, edges
}

// traitAdaptationBraceOffset returns the absolute byte offset of the `{`
// opening a trait adaptation block in useDecl, or -1 when there is none.
func traitAdaptationBraceOffset(useDecl treesitter.Node, content []byte) int {
	start := int(useDecl.StartByte()) //nolint:gosec // tree-sitter node positions are non-negative
	end := int(useDecl.EndByte())     //nolint:gosec // tree-sitter node positions are non-negative
	if start < 0 {
		start = 0
	}
	if end > len(content) {
		end = len(content)
	}
	if start >= end {
		return -1
	}
	rel := findTraitAdaptationBrace(content[start:end])
	if rel < 0 {
		return -1
	}
	return start + rel
}

// skipPHP8Attribute returns the index just past the PHP 8 attribute starting
// at start (`#[`). It tracks nested brackets and skips quoted strings so
// attribute arguments cannot terminate the scan early. Unlike a `#` line
// comment, an attribute does not hide the class member that follows it.
func skipPHP8Attribute(content []byte, start, end int) int {
	if start < 0 || start+1 >= end || content[start] != '#' || content[start+1] != '[' {
		return start
	}
	depth := 0
	for i := start + 1; i < end; {
		switch content[i] {
		case '\'', '"':
			quote := content[i]
			i++
			for i < end {
				if content[i] == '\\' && i+1 < end {
					i += 2
					continue
				}
				if content[i] == quote {
					i++
					break
				}
				i++
			}
		case '[':
			depth++
			i++
		case ']':
			depth--
			i++
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return end
}

// findTraitAdaptationBrace locates the first `{` in trait-use declaration
// text, skipping comments and quoted strings.
func findTraitAdaptationBrace(text []byte) int {
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\'' || text[i] == '"':
			quote := text[i]
			i++
			for i < len(text) {
				if text[i] == '\\' && i+1 < len(text) {
					i += 2
					continue
				}
				if text[i] == quote {
					i++
					break
				}
				i++
			}
		case text[i] == '/' && i+1 < len(text) && text[i+1] == '/':
			i += 2
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case text[i] == '#' && i+1 < len(text) && text[i+1] == '[':
			i = skipPHP8Attribute(text, i, len(text))
		case text[i] == '#':
			i++
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case text[i] == '/' && i+1 < len(text) && text[i+1] == '*':
			i += 2
			for i+1 < len(text) && !(text[i] == '*' && text[i+1] == '/') {
				i++
			}
			if i+1 < len(text) {
				i += 2
			} else {
				i = len(text)
			}
		case text[i] == '{':
			return i
		default:
			i++
		}
	}
	return -1
}

type traitAdaptationToken struct {
	text  string
	start int
	end   int
	punct bool
}

// lexTraitAdaptationTokens tokenizes an adaptation block. Qualified names stay
// single tokens so `Sub\B` and `\Vendor\A` are never split.
func lexTraitAdaptationTokens(content []byte, start, end int) []traitAdaptationToken {
	var tokens []traitAdaptationToken
	isSpace := func(c byte) bool {
		return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
	}
	for i := start; i < end; {
		c := content[i]
		if isSpace(c) {
			i++
			continue
		}
		if c == '/' && i+1 < end && content[i+1] == '/' {
			i += 2
			for i < end && content[i] != '\n' {
				i++
			}
			continue
		}
		if c == '#' {
			if i+1 < end && content[i+1] == '[' {
				tokens = append(tokens, traitAdaptationToken{text: "#[", start: i, end: i + 2, punct: true})
				i = skipPHP8Attribute(content, i, end)
				continue
			}
			i++
			for i < end && content[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < end && content[i+1] == '*' {
			i += 2
			for i+1 < end && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < end {
				i += 2
			} else {
				i = end
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote := c
			i++
			for i < end {
				if content[i] == '\\' && i+1 < end {
					i += 2
					continue
				}
				if content[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == ':' && i+1 < end && content[i+1] == ':' {
			tokens = append(tokens, traitAdaptationToken{text: "::", start: i, end: i + 2, punct: true})
			i += 2
			continue
		}
		if c == ';' || c == ',' || c == '{' || c == '}' {
			tokens = append(tokens, traitAdaptationToken{text: string(content[i : i+1]), start: i, end: i + 1, punct: true})
			i++
			continue
		}
		tokenStart := i
		for i < end {
			ch := content[i]
			if isSpace(ch) || ch == ';' || ch == ',' || ch == '{' || ch == '}' || ch == ':' {
				break
			}
			if ch == '/' && i+1 < end && (content[i+1] == '/' || content[i+1] == '*') {
				break
			}
			if ch == '#' {
				break
			}
			i++
		}
		if i == tokenStart {
			i++
			continue
		}
		tokens = append(tokens, traitAdaptationToken{text: string(content[tokenStart:i]), start: tokenStart, end: i})
	}
	return tokens
}

// findTraitAdaptationBlockEnd returns the byte offset just past the `}` that
// closes the adaptation block opened at open. Comments and quoted strings are
// skipped so braces inside them do not terminate the block early. Trait
// adaptation blocks cannot contain nested braces, so an unquoted `{` while
// scanning means the block was never closed and the scan reached a following
// class member or method body; it stops before that brace so member tokens are
// never mined as adaptation clauses. It returns -1 when the block is never
// closed.
func findTraitAdaptationBlockEnd(content []byte, open int) int {
	if open < 0 || open >= len(content) {
		return -1
	}
	for i := open + 1; i < len(content); {
		switch {
		case content[i] == '\'' || content[i] == '"':
			quote := content[i]
			i++
			for i < len(content) {
				if content[i] == '\\' && i+1 < len(content) {
					i += 2
					continue
				}
				if content[i] == quote {
					i++
					break
				}
				i++
			}
		case content[i] == '/' && i+1 < len(content) && content[i+1] == '/':
			i += 2
			for i < len(content) && content[i] != '\n' {
				i++
			}
		case content[i] == '#' && i+1 < len(content) && content[i+1] == '[':
			i = skipPHP8Attribute(content, i, len(content))
		case content[i] == '#':
			i++
			for i < len(content) && content[i] != '\n' {
				i++
			}
		case content[i] == '/' && i+1 < len(content) && content[i+1] == '*':
			i += 2
			for i+1 < len(content) && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < len(content) {
				i += 2
			} else {
				i = len(content)
			}
		case content[i] == '{':
			return i
		case content[i] == '}':
			return i + 1
		default:
			i++
		}
	}
	return -1
}

// extractTraitAdaptations parses `{ ... }` trait adaptation clauses into alias
// rows. Clauses are read from source text so malformed tree-sitter recovery
// still yields complete excluded-trait lists and whole qualified names. The
// block end is located by matching braces in the document rather than the
// use_declaration range, which tree-sitter truncates after a 3+ target
// `insteadof` exclusion list.
func extractTraitAdaptations(useDecl *treesitter.Node, className string, doc *Document, nsInfo *NamespaceInfo, usageSpans []usageSpan) []Symbol {
	if useDecl == nil || len(doc.Content) == 0 {
		return nil
	}
	brace := traitAdaptationBraceOffset(*useDecl, doc.Content)
	if brace < 0 {
		return nil
	}
	end := findTraitAdaptationBlockEnd(doc.Content, brace)
	if end < 0 {
		end = int(useDecl.EndByte()) //nolint:gosec // tree-sitter node positions are non-negative
		if end > len(doc.Content) {
			end = len(doc.Content)
		}
	}
	if end <= brace+1 {
		return nil
	}
	tokens := lexTraitAdaptationTokens(doc.Content, brace+1, end)

	var out []Symbol
	var clause []traitAdaptationToken
	emit := func(toks []traitAdaptationToken) {
		if len(toks) == 0 {
			return
		}
		keywordIdx, keyword := findTraitAdaptationKeyword(toks)
		if keywordIdx < 0 {
			return
		}
		traitName, methodName, ok := parseTraitAdaptationTarget(toks[:keywordIdx])
		if !ok {
			return
		}
		after := toks[keywordIdx+1:]
		adaptationRange := traitAdaptationRange(doc.Content, toks[0].start, toks[len(toks)-1].end)
		appendTargetUsages := func(resolvedTrait string) {
			target := toks[:keywordIdx]
			var traitTok, methodTok *traitAdaptationToken
			switch len(target) {
			case 1:
				methodTok = &target[0]
			case 3:
				traitTok = &target[0]
				methodTok = &target[2]
			}
			if traitTok != nil && resolvedTrait != "" && !usageSpanCovered(usageSpans, traitTok.start, traitTok.end) {
				out = append(out, Symbol{
					Name:     resolvedTrait,
					Kind:     SymbolKindUsage,
					Range:    traitAdaptationRange(doc.Content, traitTok.start, traitTok.end),
					FilePath: doc.Path,
				})
			}
			if methodTok != nil && methodName != "" && !usageSpanCovered(usageSpans, methodTok.start, methodTok.end) {
				name := methodName
				if resolvedTrait != "" {
					name = resolvedTrait + "::" + methodName
				}
				out = append(out, Symbol{
					Name:     name,
					Kind:     SymbolKindUsage,
					Range:    traitAdaptationRange(doc.Content, methodTok.start, methodTok.end),
					FilePath: doc.Path,
				})
			}
		}

		switch keyword {
		case "insteadof":
			excludedTraits, ok := parseTraitAdaptationTraitList(after)
			if !ok {
				return
			}
			resolvedTarget := ""
			if traitName != "" {
				resolvedTarget = resolveQualifiedName(traitName, nsInfo)
				if resolvedTarget != "" {
					out = append(out, Symbol{
						Name:       className,
						Kind:       SymbolKindTraitAlias,
						ParentName: resolvedTarget,
						MethodName: methodName,
						Range:      adaptationRange,
						FilePath:   doc.Path,
					})
				}
			}
			appendTargetUsages(resolvedTarget)
			for _, name := range excludedTraits {
				resolved := resolveQualifiedName(name, nsInfo)
				if resolved == "" {
					continue
				}
				out = append(out, Symbol{
					Name:       className,
					Kind:       SymbolKindTraitAlias,
					ParentName: resolved,
					MethodName: methodName,
					Excluded:   true,
					Range:      adaptationRange,
					FilePath:   doc.Path,
				})
			}

		case "as":
			aliasName, visibility, ok := parseTraitAdaptationAsPayload(after)
			if !ok {
				return
			}
			resolvedTrait := ""
			if traitName != "" {
				resolvedTrait = resolveQualifiedName(traitName, nsInfo)
			}
			out = append(out, Symbol{
				Name:       className,
				Kind:       SymbolKindTraitAlias,
				ParentName: resolvedTrait,
				MethodName: methodName,
				AliasName:  aliasName,
				Visibility: visibility,
				Range:      adaptationRange,
				FilePath:   doc.Path,
			})
			appendTargetUsages(resolvedTrait)
		}
	}

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok.punct {
			switch tok.text {
			case "}":
				emit(clause)
				return out
			case "{":
				return out
			case "#[":
				// A PHP 8 attribute starts the next class member; the
				// adaptation block was never closed. Drop any incomplete
				// clause and stop so the attributed member is not mined.
				return out
			case ";":
				emit(clause)
				clause = nil
				continue
			}
		}
		if isTraitAdaptationBoundary(tokens, i, clause) {
			// The adaptation block was never closed and the scan ran into the
			// next class member or control-flow statement (e.g. `public $x = 1;`
			// after a missing semicolon, or `foreach ($xs as $x)`). Discard
			// the incomplete clause and stop so member tokens are not
			// reported as adaptation clauses.
			return out
		}
		clause = append(clause, tok)
	}
	emit(clause)
	return out
}

// findTraitAdaptationKeyword locates the `as`/`insteadof` adaptation keyword in
// a clause. The search starts after the target, so a target method named `as`
// or `insteadof` (e.g. `A::as as renamed;`) is never mistaken for the keyword.
func findTraitAdaptationKeyword(toks []traitAdaptationToken) (int, string) {
	sep := -1
	for i, tok := range toks {
		if tok.punct && tok.text == "::" {
			sep = i
		}
	}
	searchStart := 1
	if sep >= 0 {
		// Skip the `::` and the method name that follows it.
		searchStart = sep + 2
	}
	for i := searchStart; i < len(toks); i++ {
		tok := toks[i]
		if tok.punct {
			continue
		}
		switch {
		case strings.EqualFold(tok.text, "insteadof"):
			return i, "insteadof"
		case strings.EqualFold(tok.text, "as"):
			return i, "as"
		}
	}
	return -1, ""
}

// isTraitAdaptationBoundary reports whether tokens[i], while scanning an
// adaptation clause, starts a class member declaration or control-flow
// statement rather than continuing the clause. It is only consulted while
// scanning a malformed, unclosed adaptation block so tokens from a following
// class member or loop can never be mined as adaptation clauses. Keywords that
// legitimately begin or continue a valid clause (`public as renamed`, `A::as`,
// `A::foo as private`, `A::foo as public alias`) are not boundaries.
func isTraitAdaptationBoundary(tokens []traitAdaptationToken, i int, clause []traitAdaptationToken) bool {
	if i < 0 || i >= len(tokens) {
		return false
	}
	tok := tokens[i]
	if tok.punct {
		return false
	}
	lower := strings.ToLower(tok.text)
	isMember := isTraitAdaptationMemberKeyword(lower)
	isControl := isTraitAdaptationControlKeyword(lower)
	if !isMember && !isControl {
		return false
	}
	// A method name immediately after `::` is never a member boundary.
	if i > 0 && tokens[i-1].punct && tokens[i-1].text == "::" {
		return false
	}
	if len(clause) == 0 {
		// `public as renamed`, `static as renamed` and `foreach as renamed`
		// are unqualified target method names, not member declarations.
		if i+1 < len(tokens) {
			next := tokens[i+1]
			if next.punct && next.text == "::" {
				return false
			}
			if !next.punct && (strings.EqualFold(next.text, "as") || strings.EqualFold(next.text, "insteadof")) {
				return false
			}
		}
		return true
	}
	// A visibility modifier directly after `as` is part of the alias payload,
	// e.g. `A::foo as public baz2`.
	keywordIdx, keyword := findTraitAdaptationKeyword(clause)
	if isMember && isTraitAdaptationVisibilityKeyword(lower) {
		if keywordIdx >= 0 && keyword == "as" {
			hasVisibility := false
			for _, ct := range clause[keywordIdx+1:] {
				if ct.punct {
					continue
				}
				if isTraitAdaptationVisibilityKeyword(strings.ToLower(ct.text)) {
					hasVisibility = true
					break
				}
			}
			if !hasVisibility {
				return false
			}
		}
	}
	if isMember && isTraitAdaptationReservedAliasKeyword(lower) && keywordIdx >= 0 && keyword == "as" && traitAdaptationAsAliasSlotOpen(clause, keywordIdx) {
		// `const`, `function` and `var` are semi-reserved names that are legal
		// trait aliases (`A::foo as const;`) even though the same words begin
		// class member declarations. Keep them in the alias payload unless the
		// following tokens look like a member declaration, so a malformed
		// `A::foo as\npublic function m() {}` cannot swallow the member.
		return traitAdaptationStartsMemberDeclaration(tokens, i, lower)
	}
	// A control keyword after `as` can be a semi-reserved alias identifier
	// while the payload is still waiting for its alias name (optionally after
	// a visibility modifier), e.g. `A::foo as list;`. Once an alias name has
	// already been seen, the keyword starts the next statement.
	if isControl && keywordIdx >= 0 && keyword == "as" {
		hasAlias := false
		for _, ct := range clause[keywordIdx+1:] {
			if ct.punct {
				continue
			}
			if isTraitAdaptationVisibilityKeyword(strings.ToLower(ct.text)) {
				continue
			}
			hasAlias = true
			break
		}
		if !hasAlias {
			return false
		}
	}
	return true
}

func isTraitAdaptationVisibilityKeyword(lower string) bool {
	return lower == "public" || lower == "protected" || lower == "private"
}

// isTraitAdaptationReservedAliasKeyword reports whether lower is a member
// declaration keyword that is also a legal trait alias identifier.
func isTraitAdaptationReservedAliasKeyword(lower string) bool {
	return lower == "const" || lower == "function" || lower == "var"
}

// traitAdaptationAsAliasSlotOpen reports whether the `as` payload collected so
// far has no alias identifier yet (it is empty or holds only visibility
// modifiers), so a following reserved keyword can still be the alias name.
func traitAdaptationAsAliasSlotOpen(clause []traitAdaptationToken, keywordIdx int) bool {
	for _, ct := range clause[keywordIdx+1:] {
		if ct.punct {
			continue
		}
		if isTraitAdaptationVisibilityKeyword(strings.ToLower(ct.text)) {
			continue
		}
		return false
	}
	return true
}

// traitAdaptationStartsMemberDeclaration reports whether the reserved alias
// keyword at tokens[i] actually begins a class member declaration in the
// tokens that follow it (`function m()`, `const FOO`, `var $x`). A bare
// `A::foo as const;` / `as function;` / `as var;` alias is not a declaration.
func traitAdaptationStartsMemberDeclaration(tokens []traitAdaptationToken, i int, lower string) bool {
	if i+1 >= len(tokens) {
		return false
	}
	next := tokens[i+1]
	switch lower {
	case "function":
		if next.punct {
			return next.text != ";" && next.text != "," && next.text != "}"
		}
		return true
	case "const":
		return !next.punct
	case "var":
		return !next.punct && strings.HasPrefix(next.text, "$")
	}
	return false
}

func isTraitAdaptationMemberKeyword(lower string) bool {
	switch lower {
	case "public", "protected", "private", "abstract", "final", "static", "readonly", "function", "const", "var":
		return true
	}
	return false
}

func isTraitAdaptationControlKeyword(lower string) bool {
	switch lower {
	case "foreach", "if", "elseif", "else", "for", "while", "do", "switch",
		"try", "catch", "finally", "return", "throw", "echo", "print",
		"require", "require_once", "include", "include_once", "new", "yield",
		"exit", "die", "match", "fn", "global", "unset", "isset", "empty",
		"eval", "list", "declare", "goto", "break", "continue", "case", "default",
		"namespace", "use", "class", "interface", "trait", "enum", "extends", "implements":
		return true
	}
	return false
}

// parseTraitAdaptationTarget validates a clause target of shape `method` or
// `[Trait::]method`. Malformed merged tokens (`Bpublic$x=1`, `foreach($xs`) are
// rejected instead of being emitted as bogus adaptation rows.
func parseTraitAdaptationTarget(tokens []traitAdaptationToken) (traitName, methodName string, ok bool) {
	if len(tokens) == 0 {
		return "", "", false
	}
	sep := -1
	for i, tok := range tokens {
		if !tok.punct {
			continue
		}
		if tok.text != "::" || sep >= 0 {
			return "", "", false
		}
		sep = i
	}
	if sep < 0 {
		if len(tokens) != 1 || !isPHPIdentifier(tokens[0].text) {
			return "", "", false
		}
		return "", tokens[0].text, true
	}
	if sep != 1 || len(tokens) != 3 {
		return "", "", false
	}
	if !isPHPQualifiedName(tokens[0].text) || !isPHPIdentifier(tokens[2].text) {
		return "", "", false
	}
	return tokens[0].text, tokens[2].text, true
}

// parseTraitAdaptationAsPayload validates the `as` payload: at most one
// visibility modifier and at most one alias identifier. It rejects malformed
// merged tokens from following member or statement declarations.
func parseTraitAdaptationAsPayload(tokens []traitAdaptationToken) (aliasName, visibility string, ok bool) {
	for _, tok := range tokens {
		if tok.punct {
			return "", "", false
		}
		lower := strings.ToLower(tok.text)
		if isTraitAdaptationVisibilityKeyword(lower) {
			if visibility != "" {
				return "", "", false
			}
			visibility = lower
			continue
		}
		if !isPHPIdentifier(tok.text) || aliasName != "" {
			return "", "", false
		}
		aliasName = tok.text
	}
	if aliasName == "" && visibility == "" {
		// A dangling `A::foo as;` carries neither alias nor visibility.
		return "", "", false
	}
	return aliasName, visibility, true
}

// parseTraitAdaptationTraitList validates the comma-separated trait names of
// an `insteadof` payload. Every entry must be a single valid qualified name.
func parseTraitAdaptationTraitList(tokens []traitAdaptationToken) ([]string, bool) {
	if len(tokens) == 0 {
		return nil, false
	}
	var names []string
	var current []traitAdaptationToken
	flush := func() bool {
		if len(current) != 1 || !isPHPQualifiedName(current[0].text) {
			return false
		}
		names = append(names, current[0].text)
		current = nil
		return true
	}
	for _, tok := range tokens {
		if tok.punct {
			if tok.text != "," || !flush() {
				return nil, false
			}
			continue
		}
		current = append(current, tok)
	}
	if !flush() {
		return nil, false
	}
	return names, true
}

func isPHPIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			continue
		}
		if i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

func isPHPQualifiedName(s string) bool {
	s = strings.TrimPrefix(s, "\\")
	if s == "" {
		return false
	}
	for _, part := range strings.Split(s, "\\") {
		if !isPHPIdentifier(part) {
			return false
		}
	}
	return true
}

func traitAdaptationRange(content []byte, start, end int) Range {
	if start < 0 {
		start = 0
	}
	if end > len(content) {
		end = len(content)
	}
	if start > end {
		start = end
	}
	startRow, startCol := pointAtByteOffset(content, start)
	endRow, endCol := pointAtByteOffset(content, end)
	return Range{
		StartByte:  uint32(start), //nolint:gosec // byte offsets are non-negative
		EndByte:    uint32(end),   //nolint:gosec // byte offsets are non-negative
		StartPoint: Point{Row: startRow, Column: startCol},
		EndPoint:   Point{Row: endRow, Column: endCol},
	}
}

func pointAtByteOffset(content []byte, offset int) (int, int) {
	if offset > len(content) {
		offset = len(content)
	}
	row, col := 0, 0
	for i := 0; i < offset; i++ {
		if content[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return row, col
}

func createSymbolFromCapture(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo, localNS string, useIndex namespaceUseRangeIndex, useErrorFallback bool) *Symbol {
	return createSymbolFromCaptureWithCache(captureName, c, doc, nsInfo, localNS, useIndex, useErrorFallback, newExtractionMetaCache(doc))
}

func createSymbolFromCaptureWithCache(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo, localNS string, useIndex namespaceUseRangeIndex, useErrorFallback bool, meta *extractionMetaCache) *Symbol {
	symbol := createSymbolFromCaptureInner(captureName, c, doc, nsInfo, localNS, useIndex, useErrorFallback, meta)
	if symbol == nil {
		return nil
	}
	switch symbol.Kind {
	case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
		if decl := meta.classLikeFor(&c.Node); decl != nil {
			comment := meta.commentFor(decl)
			symbol.TemplateParams = meta.templateParamsFor(decl, comment)
			symbol.TemplateArgs = ExtractTemplateArgs(comment, nsInfo, symbol.Name)
		}
	case SymbolKindFunction:
		if decl := enclosingAncestorByKindID(&c.Node, kindIDFunctionDefinition); decl != nil {
			comment := meta.commentFor(decl)
			symbol.TemplateParams = meta.templateParamsFor(decl, comment)
		}
	case SymbolKindMethod:
		if decl := enclosingAncestorByKindID(&c.Node, kindIDMethodDeclaration); decl != nil {
			comment := meta.commentFor(decl)
			symbol.TemplateParams = meta.templateParamsFor(decl, comment)
		}
	}
	return symbol
}

func createSymbolFromCaptureInner(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo, localNS string, useIndex namespaceUseRangeIndex, useErrorFallback bool, meta *extractionMetaCache) *Symbol {
	content, nodeRange := nodeTextAndRange(&c.Node, doc.Content)

	switch captureName {
	case "function_name":
		decl := enclosingAncestorByKindID(&c.Node, kindIDFunctionDefinition)
		return &Symbol{
			Name:       resolveDeclarationNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindFunction,
			ParentName: "",
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
			ReturnType: signatureReturnTypeCached(decl, doc, nsInfo, "", meta),
			ParamTypes: signatureParamTypesCached(decl, doc, nsInfo, "", meta),
		}

	case "class_name":
		parentName := ""
		interfaces := []string{}

		parentNode := c.Node.Parent()
		if parentNode != nil {
			childCount := parentNode.ChildCount()
			for i := uint(0); i < childCount; i++ {
				child := parentNode.Child(i)
				if child.KindId() == kindBaseClause {
					baseChildCount := child.ChildCount()
					for j := uint(0); j < baseChildCount; j++ {
						nameNode := child.Child(j)
						if !nameNode.IsNamed() {
							continue
						}
						parentName = resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo)
						break
					}
				}
				if child.KindId() == kindClassInterfaceClause {
					interfaceCount := child.ChildCount()
					for j := uint(0); j < interfaceCount; j++ {
						nameNode := child.Child(j)
						if !nameNode.IsNamed() {
							continue
						}
						interfaces = append(interfaces, resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo))
					}
				}
			}
		}

		return &Symbol{
			Name:       resolveDeclarationNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindClass,
			ParentName: parentName,
			Interfaces: interfaces,
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "interface_name":
		interfaces := []string{}
		if parentNode := c.Node.Parent(); parentNode != nil {
			childCount := parentNode.ChildCount()
			for i := uint(0); i < childCount; i++ {
				child := parentNode.Child(i)
				if child.KindId() != kindBaseClause {
					continue
				}
				baseChildCount := child.ChildCount()
				for j := uint(0); j < baseChildCount; j++ {
					nameNode := child.Child(j)
					if !nameNode.IsNamed() {
						continue
					}
					interfaces = append(interfaces, resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo))
				}
			}
		}
		return &Symbol{
			Name:       resolveDeclarationNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindInterface,
			ParentName: "",
			Interfaces: interfaces,
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "trait_name":
		return &Symbol{
			Name:       resolveDeclarationNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindTrait,
			ParentName: "",
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "enum_name":
		interfaces := []string{}

		if parentNode := c.Node.Parent(); parentNode != nil {
			childCount := parentNode.ChildCount()
			for i := uint(0); i < childCount; i++ {
				child := parentNode.Child(i)
				if child.KindId() != kindClassInterfaceClause {
					continue
				}
				interfaceCount := child.ChildCount()
				for j := uint(0); j < interfaceCount; j++ {
					nameNode := child.Child(j)
					if !nameNode.IsNamed() {
						continue
					}
					interfaces = append(interfaces, resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo))
				}
			}
		}

		return &Symbol{
			Name:       resolveDeclarationNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindEnum,
			ParentName: "",
			Interfaces: interfaces,
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "method_name":
		className := findEnclosingClassName(&c.Node, doc, nsInfo)
		if className == "" {
			// Methods inside anonymous classes have no stable owner class.
			return nil
		}
		fullName := className + "::" + content

		decl := enclosingAncestorByKindID(&c.Node, kindIDMethodDeclaration)
		returnType := signatureReturnTypeCached(decl, doc, nsInfo, className, meta)
		if returnType.IsUnknown() && content == "__construct" && className != "" {
			returnType = Type{Union: []Conjunct{{Members: []NamedType{{Name: className}}}}}
		}

		return &Symbol{
			Name:       fullName,
			Kind:       SymbolKindMethod,
			ParentName: className,
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
			ReturnType: returnType,
			ParamTypes: signatureParamTypesCached(decl, doc, nsInfo, className, meta),
		}

	case "property_name":
		className := findEnclosingClassName(&c.Node, doc, nsInfo)
		if className == "" {
			return nil
		}
		fullName := className + "::" + content

		return &Symbol{
			Name:       fullName,
			Kind:       SymbolKindProperty,
			ParentName: className,
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
			DeclaredType: signatureDeclaredTypeCached(
				enclosingPropertyDeclaration(&c.Node),
				doc, nsInfo, className, meta),
		}

	case "function_use_clause_name":
		clause := enclosingAncestorByKindID(&c.Node, kindIDNamespaceUseClause)
		if clause == nil || useClauseEffectiveImportType(clause, doc.Content) != "function" {
			return nil
		}
		imported := useClauseImportedNameNode(clause)
		if imported == nil || imported.Id() != c.Node.Id() {
			return nil
		}
		target := resolveFunctionImportUsageName(clause, imported, doc, nsInfo)
		if target == "" {
			return nil
		}
		return &Symbol{
			Name:       target,
			Kind:       SymbolKindUsage,
			ParentName: "",
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "import_clause":
		clause := &c.Node
		var decl, group *treesitter.Node
		for p := clause.Parent(); p != nil; p = p.Parent() {
			switch p.KindId() {
			case kindIDNamespaceUseGroup:
				if group == nil {
					group = p
				}
			case kindIDNamespaceUseDeclaration:
				decl = p
			}
			if decl != nil {
				break
			}
		}
		if decl != nil && decl.HasError() {
			return nil
		}
		if group != nil && group.HasError() {
			return nil
		}
		parsed, ok := parseUseClause(clause, decl, group, doc.Content)
		if !ok || parsed.nameNode == nil || parsed.target == "" {
			return nil
		}
		return &Symbol{
			Name:       parsed.target,
			Kind:       SymbolKindUsage,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(*parsed.nameNode),
			FilePath:   doc.Path,
		}

	case "usage":
		name := resolveQualifiedNameWithNamespace(content, nsInfo, localNS)
		// Import targets are emitted by the dedicated import_clause capture at
		// their canonical name token; generic captures inside use declarations
		// must not duplicate or invent malformed rows.
		insideUse := useIndex.containsStart(uint(nodeRange.StartByte)) || (useErrorFallback && isInsideUseDeclaration(&c.Node))
		if insideUse {
			return nil
		}
		nodeID := c.Node.Id()
		parent := c.Node.Parent()
		parentKind := uint16(0)
		if parent != nil {
			parentKind = parent.KindId()
		}
		if p := parent; p != nil {
			switch parentKind {
			case kindIDBinaryExpression:
				// Direct name/qualified_name operands of binary expressions are
				// constant expressions, except the right-hand class operand of
				// `instanceof`. Constant contexts never consult class aliases.
				cKindID := c.Node.KindId()
				if !insideUse && (cKindID == kindIDName || cKindID == kindIDQualifiedName) {
					op := childByFieldID(p, fieldIDOperator)
					right := childByFieldID(p, fieldIDRight)
					if !(op != nil && right != nil && strings.EqualFold(nodeText(op, doc.Content), "instanceof") && nodeContainsNode(right, &c.Node)) {
						name = resolveConstUsageName(content, nsInfo, localNS)
					}
				}
			case kindIDFunctionCallExpression:
				// Bare unqualified function calls resolve through `use function`
				// aliases first, then the enclosing namespace. Explicit alias
				// call tokens are not usage edits: renaming the imported function
				// updates its use clause while the alias token itself stays.
				// Qualified call names keep the generic qualified-name
				// resolution and qualification style above.
				cKindID := c.Node.KindId()
				if cKindID == kindIDName || cKindID == kindIDQualifiedName || cKindID == kindIDRelativeName {
					fnNode := childByFieldID(p, fieldIDFunction)
					if fnNode != nil && fnNode.Id() == nodeID {
						resolved := resolveFunctionCallUsageName(content, nsInfo, localNS)
						if resolved == "" {
							return nil
						}
						name = resolved
					}
				}
			case kindIDMemberCallExpression, kindIDNullsafeMemberCallExpression:
				// For $this->method() and $this?->method(), the class is known only
				// when the shared scope model binds $this at this node. Unbound
				// $this (static/nested/anonymous/top-level) stays bare so no
				// provisional EnclosingClass::member can survive.
				objNode := childByFieldID(p, fieldIDObject)
				if objNode != nil && objNode.KindId() == kindIDVariableName && nodeText(objNode, doc.Content) == "$this" {
					if className := thisClassAtNode(&c.Node, doc, nsInfo); className != "" {
						name = className + "::" + content
					} else {
						name = content
					}
				} else {
					name = content
				}
			case kindIDMemberAccessExpression, kindIDNullsafeMemberAccessExpression:
				name = strings.TrimPrefix(content, "$")
			case kindIDScopedCallExpression:
				// The query captures both the class (scope field) and the method (name field).
				// Only the method name node needs special treatment.
				methodNode := childByFieldID(p, fieldIDName)
				if methodNode != nil && methodNode.Id() == nodeID {
					// This is the method name — resolve the class from the scope.
					className := ""
					scopeNode := childByFieldID(p, fieldIDScope)
					if scopeNode != nil {
						switch scopeNode.KindId() {
						case kindIDRelativeScope:
							// self:: and static:: resolve to the class scope available
							// at this node (kept in static/recovered methods, cut by
							// genuine nested functions and anonymous-class bodies).
							// parent:: would require an inheritance lookup — fall back to bare name.
							scopeText := nodeText(scopeNode, doc.Content)
							if scopeText == "self" || scopeText == "static" {
								className = classScopeAtNode(&c.Node, doc, nsInfo)
							}
						case kindIDName, kindIDQualifiedName:
							className = resolveQualifiedNameWithNamespace(nodeText(scopeNode, doc.Content), nsInfo, localNS)
						}
					}
					if className != "" {
						name = className + "::" + content
					} else {
						name = content
					}
				}
				// else: the scope (class) node — keep the default resolved class name.
			}
		}
		if doc != nil && usageParentNeedsPass2Kind(parentKind) {
			doc.pass2SensitiveUsage = true
		}
		return &Symbol{
			Name:       name,
			Kind:       SymbolKindUsage,
			ParentName: "",
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	case "const_usage":
		// Class constants: the class/qualifier is the first named child of
		// class_constant_access_expression; the grammar has no "class" field.
		if strings.EqualFold(content, "class") {
			// Foo::class is a magic class-name constant, not a declared member.
			return nil
		}
		className := ""
		if p := c.Node.Parent(); p != nil && p.KindId() == kindIDClassConstantAccessExpression {
			count := p.NamedChildCount()
			for i := uint(0); i < count; i++ {
				ch := p.NamedChild(i)
				if ch == nil || ch.Id() == c.Node.Id() {
					continue
				}
				className = resolveQualifiedNameWithNamespace(nodeText(ch, doc.Content), nsInfo, localNS)
				break
			}
		}
		if className == "" {
			return nil
		}
		return &Symbol{
			Name:       className + "::" + content,
			Kind:       SymbolKindUsage,
			ParentName: "",
			Interfaces: []string{},
			Range:      nodeRange,
			FilePath:   doc.Path,
		}

	default:
		return nil
	}
}

// usageParentNeedsPass2 reports whether a usage symbol's syntax parent is one
// of the call/member forms whose row Pass 2 can rewrite or drop. Both Pass 2
// mutation stages are covered conservatively:
//   - ResolveUsageTypesWithNamespaceInfo fixes rows for member calls/accesses,
//     scoped calls/properties and `$this` receivers, whose usage nodes are
//     direct children of these parents;
//   - ResolveFunctionCallUsages rewrites or drops the function-name usage of
//     function_call_expression (name, qualified_name or relative_name child).
//
// Malformed/recovered trees that still create these usage symbols keep the
// same parent kinds, so no special ERROR-parent fallback is needed.
func usageParentNeedsPass2(parent *treesitter.Node) bool {
	if parent == nil {
		return false
	}
	return usageParentNeedsPass2Kind(parent.KindId())
}

func usageParentNeedsPass2Kind(kindID uint16) bool {
	switch kindID {
	case kindIDMemberCallExpression,
		kindIDNullsafeMemberCallExpression,
		kindIDMemberAccessExpression,
		kindIDNullsafeMemberAccessExpression,
		kindIDScopedCallExpression,
		kindIDScopedPropertyAccessExpression,
		kindIDFunctionCallExpression:
		return true
	default:
		return false
	}
}

func isInsideUseDeclaration(node *treesitter.Node) bool {
	parent := node.Parent()
	for parent != nil {
		kindID := parent.KindId()
		if kindID == kindNamespaceUseDecl || kindID == kindNamespaceUseClause {
			return true
		}
		parent = parent.Parent()
	}
	return false
}

func resolveQualifiedName(name string, nsInfo *NamespaceInfo) string {
	return resolveQualifiedNameWithNamespace(name, nsInfo, "")
}

// resolveFunctionCallUsageName resolves a bare function-call token to the
// declaration it targets. `use function` aliases are matched case-insensitively
// (PHP function names are case-insensitive) before falling back to the
// enclosing namespace. Explicit aliases return "" so the alias call token is
// not recorded as a renameable usage; the import clause token is recorded
// separately and keeps the alias binding valid across a rename.
// ResolveFunctionCallUsages selects only indexed/proven function declarations for
// function-call usage rows. It removes unresolved calls rather than fabricating a
// global or namespaced symbol.
func ResolveFunctionCallUsages(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) []Symbol {
	if doc == nil || doc.Tree == nil || lookup == nil {
		return symbols
	}
	if nsInfo == nil {
		nsInfo = CachedNamespaceInfo(doc)
	}
	contexts := phpDocNamespaceContextsFromDoc(doc)
	type functionCallSpan struct {
		start, end uint32
		name       string
	}
	var spans []functionCallSpan
	var walk func(*treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.KindId() == kindIDFunctionCallExpression {
			if fn := childByFieldID(n, fieldIDFunction); fn != nil {
				fnKindID := fn.KindId()
				if fnKindID == kindIDName || fnKindID == kindIDQualifiedName || fnKindID == kindIDRelativeName {
					start := uint32(fn.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
					end := uint32(fn.EndByte())     //nolint:gosec // tree-sitter positions are non-negative
					span := functionCallSpan{start: start, end: end}
					callInfo := phpDocNamespaceContextAt(contexts, int(start))
					candidates := FunctionCallCandidates(callInfo, nodeText(fn, doc.Content))
					for _, candidate := range candidates {
						proven := false
						if declarationLookup, ok := lookup.(FunctionDeclarationLookup); ok {
							proven = declarationLookup.FunctionExists(candidate)
						} else {
							// Legacy lookups lack declaration-only capability; retain
							// the historical return-type fallback.
							_, proven = lookup.FunctionReturnType(candidate)
						}
						if proven {
							span.name = candidate
							break
						}
					}
					spans = append(spans, span)
				}
			}
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(doc.Tree.RootNode())
	out := make([]Symbol, 0, len(symbols))
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage {
			for _, span := range spans {
				if symbol.Range.StartByte >= span.start && symbol.Range.EndByte <= span.end {
					if span.name == "" {
						goto dropUsage
					}
					symbol.Name = span.name
					break
				}
			}
		}
		out = append(out, symbol)
		continue
	dropUsage:
	}
	return out
}

func resolveFunctionCallUsageName(raw string, nsInfo *NamespaceInfo, localNS string) string {
	name := stripNamespaceTrivia(raw)
	if name == "" {
		return ""
	}
	// Explicit `use function ... as alias` keeps the source alias token out of
	// the renameable usage set; its import clause is handled separately.
	if nsInfo != nil && nsInfo.explicitFunctionAliases != nil {
		for alias := range nsInfo.explicitFunctionAliases {
			if strings.EqualFold(alias, name) {
				return ""
			}
		}
	}
	info := nsInfo
	if localNS != "" && (info == nil || info.Namespace != localNS) {
		if info == nil {
			info = &NamespaceInfo{ConstAliases: make(map[string]string)}
		} else {
			copy := *info
			info = &copy
		}
		info.Namespace = localNS
	}
	candidates := FunctionCallCandidates(info, name)
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

func namespaceClassAlias(nsInfo *NamespaceInfo, name string) (string, bool) {
	if nsInfo == nil || name == "" {
		return "", false
	}
	aliases := nsInfo.ClassAliases
	if aliases == nil {
		aliases = nsInfo.Aliases
	}
	for alias, target := range aliases {
		if strings.EqualFold(alias, name) && strings.TrimSpace(target) != "" {
			return canonicalNamespaceText(target), true
		}
	}
	return "", false
}

// namespaceConstAlias resolves an exact-case `use const` alias. PHP constant
// aliases are case-sensitive and never fall back to class/function tables.
func namespaceConstAlias(nsInfo *NamespaceInfo, name string) (string, bool) {
	if nsInfo == nil || name == "" || len(nsInfo.ConstAliases) == 0 {
		return "", false
	}
	target, ok := nsInfo.ConstAliases[name]
	if !ok {
		return "", false
	}
	canonical := canonicalNamespaceText(target)
	if canonical == "" {
		return "", false
	}
	return canonical, true
}

// namespaceKeywordRest strips a leading case-insensitive `namespace\`
// relative-name prefix, returning the remainder after the separator.
func namespaceKeywordRest(name string) (string, bool) {
	const prefix = "namespace\\"
	if len(name) <= len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
		return "", false
	}
	return name[len(prefix):], true
}

// expandQualifiedAlias expands an alias target followed by the remaining
// qualified-name segments (which include their leading separator).
func expandQualifiedAlias(target, suffix string) string {
	target = canonicalNamespaceText(target)
	if target == "" {
		return ""
	}
	if suffix == "" || suffix == "\\" {
		return target
	}
	return target + suffix
}

// resolveConstUsageName resolves a constant-expression usage name: qualified
// names resolve first-segment class aliases or the enclosing namespace,
// unqualified names check exact `use const` aliases, and leading-backslash
// names remain global with the backslash preserved.
func resolveConstUsageName(raw string, nsInfo *NamespaceInfo, localNS string) string {
	name := stripNamespaceTrivia(raw)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "\\") {
		return name
	}
	if localNS == "" && nsInfo != nil {
		localNS = nsInfo.Namespace
	}
	if rest, ok := namespaceKeywordRest(name); ok {
		if localNS != "" {
			return localNS + "\\" + rest
		}
		return rest
	}
	if idx := strings.Index(name, "\\"); idx >= 0 {
		first := name[:idx]
		suffix := name[idx:]
		if target, ok := namespaceClassAlias(nsInfo, first); ok {
			return expandQualifiedAlias(target, suffix)
		}
		if localNS != "" {
			return localNS + "\\" + name
		}
		return name
	}
	if target, ok := namespaceConstAlias(nsInfo, name); ok {
		return target
	}
	if localNS != "" {
		return localNS + "\\" + name
	}
	return name
}

func resolveQualifiedNameWithNamespace(name string, nsInfo *NamespaceInfo, namespace string) string {
	name = stripNamespaceTrivia(name)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "\\") {
		return name
	}
	if namespace == "" && nsInfo != nil {
		namespace = nsInfo.Namespace
	}
	if rest, ok := namespaceKeywordRest(name); ok {
		if namespace != "" {
			return namespace + "\\" + rest
		}
		return rest
	}
	if idx := strings.Index(name, "\\"); idx >= 0 {
		first := name[:idx]
		suffix := name[idx:]
		if target, ok := namespaceClassAlias(nsInfo, first); ok {
			return expandQualifiedAlias(target, suffix)
		}
		if namespace != "" {
			return namespace + "\\" + name
		}
		return name
	}
	if alias, ok := namespaceClassAlias(nsInfo, name); ok {
		return alias
	}
	if namespace != "" {
		return namespace + "\\" + name
	}
	return name
}

// resolveDeclarationNameWithNamespace qualifies a declaration's own name without
// consulting class `use` aliases: those affect usage resolution, never the
// declared symbol's namespace-qualified identity.
func resolveDeclarationNameWithNamespace(name string, nsInfo *NamespaceInfo, namespace string) string {
	name = stripNamespaceTrivia(name)
	if name == "" {
		return ""
	}
	if strings.Contains(name, "\\") {
		return name
	}
	if namespace == "" && nsInfo != nil {
		namespace = nsInfo.Namespace
	}
	if namespace != "" && !strings.HasPrefix(name, "\\") {
		return namespace + "\\" + name
	}
	return name
}

// namespaceRangeEntry records one named namespace definition's byte range.
// Entries are kept sorted outer-to-inner so a containment scan reproduces the
// ancestor walk order without touching parent links per capture.
type namespaceRangeEntry struct {
	start uint
	end   uint
	name  string
}

type namespaceRangeIndex []namespaceRangeEntry

// buildNamespaceRangeIndex converts the namespace_control captures collected
// during the query walk into a bounded per-document lookup. Unnamed (global)
// namespace definitions are omitted: they never contribute a name segment.
func buildNamespaceRangeIndex(namespaceDefs []treesitter.Node, content []byte) namespaceRangeIndex {
	index := make(namespaceRangeIndex, 0, len(namespaceDefs))
	for i := range namespaceDefs {
		nameNode := childByFieldID(&namespaceDefs[i], fieldIDName)
		if nameNode == nil {
			continue
		}
		name := canonicalNamespaceText(nodeText(nameNode, content))
		if name == "" {
			continue
		}
		index = append(index, namespaceRangeEntry{
			start: namespaceDefs[i].StartByte(),
			end:   namespaceDefs[i].EndByte(),
			name:  name,
		})
	}
	sort.Slice(index, func(i, j int) bool {
		if index[i].start != index[j].start {
			return index[i].start < index[j].start
		}
		return index[i].end > index[j].end
	})
	return index
}

// enclosing returns the concatenated outer-to-inner namespace of every
// containing definition, matching enclosingNamespace's ancestor walk.
func (index namespaceRangeIndex) enclosing(node *treesitter.Node) string {
	if node == nil || len(index) == 0 {
		return ""
	}
	start, end := node.StartByte(), node.EndByte()
	var parts []string
	for i := range index {
		if index[i].start <= start && end <= index[i].end {
			parts = append(parts, index[i].name)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\\")
}

// namespaceUseRangeEntry records one namespace_use_declaration byte range.
type namespaceUseRangeEntry struct {
	start uint
	end   uint
}

// namespaceUseRangeIndex is a sorted, non-overlapping index of namespace use
// declaration byte ranges so usage captures can detect use-declaration
// containment without walking parent links.
type namespaceUseRangeIndex []namespaceUseRangeEntry

func buildNamespaceUseRangeIndex(namespaceUses []treesitter.Node) namespaceUseRangeIndex {
	if len(namespaceUses) == 0 {
		return nil
	}
	index := make(namespaceUseRangeIndex, 0, len(namespaceUses))
	for i := range namespaceUses {
		start, end := namespaceUses[i].StartByte(), namespaceUses[i].EndByte()
		if end <= start {
			continue
		}
		index = append(index, namespaceUseRangeEntry{start: start, end: end})
	}
	if len(index) == 0 {
		return nil
	}
	sort.Slice(index, func(i, j int) bool {
		if index[i].start != index[j].start {
			return index[i].start < index[j].start
		}
		return index[i].end < index[j].end
	})
	write := 1
	for read := 1; read < len(index); read++ {
		last := &index[write-1]
		r := index[read]
		if r.start <= last.end {
			if r.end > last.end {
				last.end = r.end
			}
			continue
		}
		index[write] = r
		write++
	}
	return index[:write]
}

// containsStart reports whether byte offset falls inside a namespace use
// declaration's half-open byte range.
func (index namespaceUseRangeIndex) containsStart(offset uint) bool {
	if len(index) == 0 {
		return false
	}
	i := sort.Search(len(index), func(i int) bool { return index[i].start > offset })
	if i == 0 {
		return false
	}
	entry := index[i-1]
	return offset >= entry.start && offset < entry.end
}

func enclosingNamespace(node *treesitter.Node, doc *Document) string {
	if node == nil || doc == nil || len(doc.Content) == 0 {
		return ""
	}

	var parts []string
	for p := node.Parent(); p != nil; p = p.Parent() {
		if p.KindId() != kindIDNamespaceDefinition {
			continue
		}
		nameNode := childByFieldID(p, fieldIDName)
		if nameNode == nil {
			continue
		}
		name := canonicalNamespaceText(nodeText(nameNode, doc.Content))
		if name == "" {
			continue
		}
		parts = append(parts, name)
	}

	if len(parts) == 0 {
		return ""
	}

	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}

	return strings.Join(parts, "\\")
}

func findEnclosingClassName(node *treesitter.Node, doc *Document, nsInfo *NamespaceInfo) string {
	// Declarations and trait uses stay owned by the nearest named class-like
	// declaration; anonymous-class body members have no stable owner. This
	// shares the same class-like traversal as scope binding classification.
	return enclosingNamedClass(node, doc, nsInfo)
}

func makeRangeFromNode(node treesitter.Node) Range {
	r := node.Range()

	return Range{
		StartByte: uint32(r.StartByte), //nolint:gosec // tree-sitter node positions are non-negative
		EndByte:   uint32(r.EndByte),   //nolint:gosec // tree-sitter node positions are non-negative
		StartPoint: Point{
			Row:    int(r.StartPoint.Row),    //nolint:gosec // tree-sitter node positions are non-negative
			Column: int(r.StartPoint.Column), //nolint:gosec // tree-sitter node positions are non-negative
		},
		EndPoint: Point{
			Row:    int(r.EndPoint.Row),    //nolint:gosec // tree-sitter node positions are non-negative
			Column: int(r.EndPoint.Column), //nolint:gosec // tree-sitter node positions are non-negative
		},
	}
}

// useDeclarationLeadingName returns the name node stating what a
// namespace_use_declaration imports, together with whether it is the base
// prefix of a group use. `use function` and `use const` declarations import
// symbols rather than namespaces and return nil.
func useDeclarationLeadingName(n *treesitter.Node) (*treesitter.Node, bool) {
	if n == nil {
		return nil, false
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil {
			continue
		}
		switch c.Kind() {
		case "function", "const":
			// Group `use function` / `use const` declarations import symbols
			// rather than namespaces, even when the keyword precedes the
			// qualifier: `use function App\Old\{foo};`.
			return nil, false
		case "qualified_name", "namespace_name":
			return c, true
		case "namespace_use_clause":
			for j := uint(0); j < c.ChildCount(); j++ {
				cc := c.Child(j)
				if cc == nil {
					continue
				}
				switch cc.Kind() {
				case "function", "const":
					return nil, false
				case "qualified_name", "namespace_name", "name":
					return cc, false
				}
			}
			return nil, false
		}
	}
	return nil, false
}

func FindUseStatementsByNamespace(content []byte, namespace string) [][2]int {
	namespace = strings.TrimPrefix(strings.TrimSpace(namespace), "\\")
	if len(content) == 0 || namespace == "" {
		return nil
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return nil
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		return nil
	}

	out := make([][2]int, 0, 8)
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			// Check if the imported name lives under the specified namespace.
			// Supported formats:
			// use App\OldNamespace\ClassName;
			// use App\OldNamespace\{Class1, Class2};
			// use App\OldNamespace\ClassName as Alias;
			// Comments and whitespace between name segments are ignored so the
			// canonical name decides the match, while the range stays the whole
			// raw declaration span.
			if nameNode, groupBase := useDeclarationLeadingName(n); nameNode != nil {
				canonical := canonicalNamespaceText(nodeText(nameNode, content))
				if strings.HasPrefix(canonical, namespace+"\\") || (groupBase && canonical == namespace) {
					r := n.Range()
					out = append(out, [2]int{int(r.StartByte), int(r.EndByte)}) //nolint:gosec // tree-sitter node positions are non-negative
				}
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}

	walk(root)
	return out
}
