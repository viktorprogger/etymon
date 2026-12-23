package analysis

import (
	"context"
	"embed"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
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
				text := strings.TrimPrefix(strings.TrimSpace(nodeText(nameNode, content)), "\\")
				if text == fullName {
					r := nameNode.Range()
					start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
					end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
					if start >= 0 && end >= start && end <= len(content) {
						if start < len(content) && content[start] == '\\' {
							start++
						}
						// Use the matched text length for stability; EndByte can be inconsistent on some nodes.
						stableEnd := start + len(fullName)
						if stableEnd <= len(content) {
							out = append(out, [2]int{start, stableEnd})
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
				baseText := strings.TrimSpace(strings.TrimPrefix(nodeText(baseNode, content), "\\"))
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
							text := strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, content), "\\"))
							if strings.HasPrefix(text, oldRel) {
								if len(text) == len(oldRel) || (len(text) > len(oldRel) && text[len(oldRel)] == '\\') {
									// Replace only the relative base prefix.
									add(start, start+len(oldRel))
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
				text := strings.TrimPrefix(strings.TrimSpace(nodeText(nameNode, content)), "\\")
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

			// Only process group use declarations
			if group != nil && baseNode != nil {
				baseText := strings.TrimSpace(strings.TrimPrefix(nodeText(baseNode, content), "\\"))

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
							text := strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, content), "\\"))
							if text == shortName {
								r := nameNode.Range()
								start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
								end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
								if start >= 0 && end >= start && end <= len(content) {
									if start < len(content) && content[start] == '\\' {
										start++
									}
									// Use the matched text length for stability
									stableEnd := start + len(shortName)
									if stableEnd <= len(content) {
										out = append(out, [2]int{start, stableEnd})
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
			baseText := strings.TrimPrefix(strings.TrimSpace(nodeText(baseNode, content)), "\\")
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
				nameText := strings.TrimPrefix(strings.TrimSpace(nodeText(nameNode, content)), "\\")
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
		text := bytesToString(content[nStart:nEnd])
		if !strings.HasPrefix(text, "\\") {
			return
		}
		if 1+len(fullName) > len(text) {
			return
		}
		if text[1:1+len(fullName)] != fullName {
			return
		}
		if 1+len(fullName) < len(text) {
			next := text[1+len(fullName)]
			if next == '\\' {
				return
			}
		}
		add(nStart+1, nStart+1+len(fullName))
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
		return &NamespaceInfo{Aliases: make(map[string]string)}
	}
	doc.nsOnce.Do(func() {
		doc.nsInfo = scanNamespaceInfoFromDoc(doc)
	})
	return doc.nsInfo
}

func scanNamespaceInfoFromDoc(doc *Document) *NamespaceInfo {
	info := &NamespaceInfo{Aliases: make(map[string]string)}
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

		switch n.Kind() {
		case "namespace_definition":
			if info.Namespace == "" {
				nameNode := n.ChildByFieldName("name")
				if nameNode != nil {
					info.Namespace = strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, doc.Content), "\\"))
				}
			}
		case "namespace_use_declaration":
			extractUseAliasesFromUseDeclaration(n, doc.Content, info.Aliases)
		}

		for i := uint(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			walk(child)
		}
	}

	walk(root)
	return info
}

func extractUseAliasesFromUseDeclaration(useDecl *treesitter.Node, content []byte, out map[string]string) {
	if useDecl == nil {
		return
	}

	groupBase := ""
	for i := uint(0); i < useDecl.NamedChildCount(); i++ {
		c := useDecl.NamedChild(i)
		if c == nil {
			continue
		}
		if c.Kind() == "qualified_name" || c.Kind() == "namespace_name" {
			groupBase = strings.TrimSpace(strings.TrimPrefix(nodeText(c, content), "\\"))
			break
		}
	}

	for i := uint(0); i < useDecl.NamedChildCount(); i++ {
		child := useDecl.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.Kind() {
		case "namespace_use_clause":
			extractUseAliasFromUseClause(child, content, out, "")
		case "namespace_use_group":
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
			base := strings.TrimSpace(strings.TrimPrefix(nodeText(baseNode, content), "\\"))
			if base == "" {
				base = groupBase
			}
			for j := uint(0); j < child.NamedChildCount(); j++ {
				clause := child.NamedChild(j)
				if clause == nil {
					continue
				}
				if clause.Kind() == "namespace_use_clause" {
					extractUseAliasFromUseClause(clause, content, out, base)
				}
			}
		}
	}
}

func extractUseAliasFromUseClause(clause *treesitter.Node, content []byte, out map[string]string, basePrefix string) {
	if clause == nil {
		return
	}

	nameNode := clause.ChildByFieldName("name")
	aliasNode := clause.ChildByFieldName("alias")
	if nameNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c == nil {
				continue
			}
			if c.Kind() == "qualified_name" || c.Kind() == "name" {
				nameNode = c
				break
			}
		}
	}
	if aliasNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c == nil {
				continue
			}
			if c.Kind() == "name" && c != nameNode {
				aliasNode = c
				break
			}
		}
	}

	full := strings.TrimSpace(nodeText(nameNode, content))
	full = strings.TrimPrefix(full, "\\")
	if basePrefix != "" {
		full = strings.TrimSuffix(basePrefix, "\\") + "\\" + strings.TrimPrefix(full, "\\")
		full = strings.TrimPrefix(full, "\\")
	}
	if full == "" {
		return
	}

	alias := strings.TrimSpace(nodeText(aliasNode, content))
	if alias == "" {
		parts := strings.Split(full, "\\")
		alias = parts[len(parts)-1]
	}
	if alias == "" {
		return
	}
	out[alias] = full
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
		switch n.Kind() {
		case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
			nameNode := n.ChildByFieldName("name")
			found = strings.TrimSpace(nodeText(nameNode, doc.Content))
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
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
	Aliases   map[string]string // alias -> full name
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
		return &NamespaceInfo{Aliases: map[string]string{}}
	}

	doc, err := Parse(context.Background(), content, "")
	if err != nil || doc == nil || doc.Tree == nil {
		return &NamespaceInfo{Aliases: map[string]string{}}
	}
	defer doc.Tree.Close()

	return buildNamespaceInfoFromDoc(doc)
}

func ExtractNamespaceAndAliases(content []byte) *NamespaceInfo {
	return buildNamespaceInfoFromContent(content)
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
		text := bytesToString(content[nStart:nEnd])
		baseStart := 0
		if strings.HasPrefix(text, "\\") {
			baseStart = 1
		}
		if baseStart+len(oldBase) > len(text) {
			return
		}
		if text[baseStart:baseStart+len(oldBase)] != oldBase {
			return
		}
		if baseStart+len(oldBase) < len(text) {
			next := text[baseStart+len(oldBase)]
			if next != '\\' {
				return
			}
		}
		add(nStart+baseStart, nStart+baseStart+len(oldBase))
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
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

	r := node.Range()
	start := int(r.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
	end := int(r.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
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

// pendingQueryCapture is a query capture that must be processed after the
// namespace/alias controls from the same query walk have been collected. The
// node is a value copy, which is safe for as long as the document tree lives.
type pendingQueryCapture struct {
	name string
	node treesitter.Node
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
	matches := qc.Matches(cachedQuery, doc.Tree.RootNode(), doc.Content)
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

	nsInfo := namespaceInfoFromControls(namespaceDefs, namespaceUses, doc.Content)
	doc.nsOnce.Do(func() {
		doc.nsInfo = nsInfo
	})
	nsIndex := buildNamespaceRangeIndex(namespaceDefs, doc.Content)

	symbols := make([]Symbol, 0, len(pending))
	for i := range pending {
		pc := &pending[i]
		localNS := nsIndex.enclosing(&pc.node)
		if s := createSymbolFromCapture(pc.name, treesitter.QueryCapture{Node: pc.node}, doc, nsInfo, localNS); s != nil {
			symbols = append(symbols, *s)
		}
	}

	// Trait edges are appended after every query-emitted symbol, in tree
	// preorder, matching the old separate traversal.
	for i := range traitUses {
		symbols = append(symbols, extractTraitUseSymbolsFromDeclaration(&traitUses[i], doc, nsInfo)...)
	}
	return symbols, nil
}

// namespaceInfoFromControls builds the same NamespaceInfo as the old full-tree
// scan: the first non-empty namespace definition wins, and aliases are applied
// in tree preorder so a later duplicate alias overwrites an earlier one.
func namespaceInfoFromControls(namespaceDefs, namespaceUses []treesitter.Node, content []byte) *NamespaceInfo {
	info := &NamespaceInfo{Aliases: make(map[string]string)}
	for i := range namespaceDefs {
		if info.Namespace != "" {
			break
		}
		nameNode := namespaceDefs[i].ChildByFieldName("name")
		if nameNode != nil {
			info.Namespace = strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, content), "\\"))
		}
	}
	for i := range namespaceUses {
		extractUseAliasesFromUseDeclaration(&namespaceUses[i], content, info.Aliases)
	}
	return info
}

// extractTraitUseSymbolsFromDeclaration records `use TraitName;` inside a
// class-like body as trait_use edges. Adaptations (`as`, `insteadof`) are
// handled in stage 03c. Anonymous-class uses intentionally produce no edges.
func extractTraitUseSymbolsFromDeclaration(n *treesitter.Node, doc *Document, nsInfo *NamespaceInfo) []Symbol {
	var edges []Symbol
	if n == nil {
		return edges
	}
	className := findEnclosingClassName(n, doc, nsInfo)
	if className == "" {
		return edges
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "name", "qualified_name", "namespace_name":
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
		case "use_list":
			edges = append(edges, extractTraitAdaptations(ch, className, doc, nsInfo)...)
		}
	}
	return edges
}

// extractTraitAdaptations parses `{ ... }` trait adaptation clauses into alias
// rows. Malformed clauses are skipped: the index must never fail on them.
func extractTraitAdaptations(useList *treesitter.Node, className string, doc *Document, nsInfo *NamespaceInfo) []Symbol {
	var out []Symbol
	for i := uint(0); i < useList.NamedChildCount(); i++ {
		clause := useList.NamedChild(i)
		if clause == nil {
			continue
		}
		switch clause.Kind() {
		case "use_instead_of_clause":
			var target string
			var excludedTraits []string
			// The grammar can wrap the comma-separated excluded traits in an
			// ERROR node, so descend into errors while collecting names.
			var collectExcluded func(n *treesitter.Node)
			collectExcluded = func(n *treesitter.Node) {
				for j := uint(0); j < n.NamedChildCount(); j++ {
					ch := n.NamedChild(j)
					switch ch.Kind() {
					case "name", "qualified_name", "namespace_name":
						excludedTraits = append(excludedTraits, nodeText(ch, doc.Content))
					case "ERROR":
						collectExcluded(ch)
					}
				}
			}
			for j := uint(0); j < clause.NamedChildCount(); j++ {
				ch := clause.NamedChild(j)
				switch ch.Kind() {
				case "class_constant_access_expression":
					target = nodeText(ch, doc.Content)
				case "name", "qualified_name", "namespace_name":
					excludedTraits = append(excludedTraits, nodeText(ch, doc.Content))
				case "ERROR":
					collectExcluded(ch)
				}
			}
			traitName, methodName := splitTraitMethod(target)
			traitName = resolveQualifiedName(traitName, nsInfo)
			if methodName == "" {
				continue
			}
			if traitName != "" {
				out = append(out, Symbol{
					Name:       className,
					Kind:       SymbolKindTraitAlias,
					ParentName: traitName,
					MethodName: methodName,
					Range:      makeRangeFromNode(*clause),
					FilePath:   doc.Path,
				})
			}
			for _, excludedTrait := range excludedTraits {
				out = append(out, Symbol{
					Name:       className,
					Kind:       SymbolKindTraitAlias,
					ParentName: resolveQualifiedName(excludedTrait, nsInfo),
					MethodName: methodName,
					Excluded:   true,
					Range:      makeRangeFromNode(*clause),
					FilePath:   doc.Path,
				})
			}
		case "use_as_clause":
			var target, aliasName, visibility string
			seenTarget := false
			for j := uint(0); j < clause.NamedChildCount(); j++ {
				ch := clause.NamedChild(j)
				switch ch.Kind() {
				case "class_constant_access_expression":
					if !seenTarget {
						target = nodeText(ch, doc.Content)
						seenTarget = true
					}
				case "name", "qualified_name", "namespace_name":
					if !seenTarget {
						target = nodeText(ch, doc.Content)
						seenTarget = true
					} else {
						aliasName = nodeText(ch, doc.Content)
					}
				case "visibility_modifier":
					visibility = strings.ToLower(nodeText(ch, doc.Content))
				}
			}
			traitName, methodName := splitTraitMethod(target)
			if methodName == "" {
				continue
			}
			out = append(out, Symbol{
				Name:       className,
				Kind:       SymbolKindTraitAlias,
				ParentName: resolveQualifiedName(traitName, nsInfo),
				MethodName: methodName,
				AliasName:  aliasName,
				Visibility: visibility,
				Range:      makeRangeFromNode(*clause),
				FilePath:   doc.Path,
			})
		}
	}
	return out
}

// splitTraitMethod splits `Trait::method` into its parts. A bare method name
// yields an empty trait.
func splitTraitMethod(text string) (string, string) {
	text = strings.TrimSpace(text)
	if idx := strings.LastIndex(text, "::"); idx >= 0 {
		return strings.TrimSpace(text[:idx]), strings.TrimSpace(text[idx+2:])
	}
	return "", text
}

func createSymbolFromCapture(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo, localNS string) *Symbol {
	symbol := createSymbolFromCaptureInner(captureName, c, doc, nsInfo, localNS)
	if symbol == nil {
		return nil
	}
	switch symbol.Kind {
	case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
		if decl := enclosingDeclaration(&c.Node, "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration"); decl != nil {
			comment := precedingDocComment(decl, doc)
			symbol.TemplateParams = ExtractTemplateParams(comment)
			symbol.TemplateArgs = ExtractTemplateArgs(comment, nsInfo, symbol.Name)
		}
	case SymbolKindFunction:
		if decl := enclosingDeclaration(&c.Node, "function_definition"); decl != nil {
			symbol.TemplateParams = ExtractTemplateParams(precedingDocComment(decl, doc))
		}
	case SymbolKindMethod:
		if decl := enclosingDeclaration(&c.Node, "method_declaration"); decl != nil {
			symbol.TemplateParams = ExtractTemplateParams(precedingDocComment(decl, doc))
		}
	}
	return symbol
}

func createSymbolFromCaptureInner(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo, localNS string) *Symbol {
	content := nodeText(&c.Node, doc.Content)

	switch captureName {
	case "function_name":
		return &Symbol{
			Name:       resolveQualifiedNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindFunction,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
			ReturnType: signatureReturnType(
				enclosingDeclaration(&c.Node, "function_definition"), doc, nsInfo, ""),
			ParamTypes: signatureParamTypes(
				enclosingDeclaration(&c.Node, "function_definition"), doc, nsInfo, ""),
		}

	case "class_name":
		parentName := ""
		interfaces := []string{}

		parentNode := c.Node.Parent()
		if parentNode != nil {
			for i := uint(0); i < parentNode.ChildCount(); i++ {
				child := parentNode.Child(i)
				if child.KindId() == kindBaseClause {
					for j := uint(0); j < child.ChildCount(); j++ {
						nameNode := child.Child(j)
						if !nameNode.IsNamed() {
							continue
						}
						parentName = resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo)
						break
					}
				}
				if child.KindId() == kindClassInterfaceClause {
					for j := uint(0); j < child.ChildCount(); j++ {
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
			Name:       resolveQualifiedNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindClass,
			ParentName: parentName,
			Interfaces: interfaces,
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "interface_name":
		interfaces := []string{}
		if parentNode := c.Node.Parent(); parentNode != nil {
			for i := uint(0); i < parentNode.ChildCount(); i++ {
				child := parentNode.Child(i)
				if child.KindId() != kindBaseClause {
					continue
				}
				for j := uint(0); j < child.ChildCount(); j++ {
					nameNode := child.Child(j)
					if !nameNode.IsNamed() {
						continue
					}
					interfaces = append(interfaces, resolveQualifiedName(nodeText(nameNode, doc.Content), nsInfo))
				}
			}
		}
		return &Symbol{
			Name:       resolveQualifiedNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindInterface,
			ParentName: "",
			Interfaces: interfaces,
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "trait_name":
		return &Symbol{
			Name:       resolveQualifiedNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindTrait,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "enum_name":
		return &Symbol{
			Name:       resolveQualifiedNameWithNamespace(content, nsInfo, localNS),
			Kind:       SymbolKindEnum,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "method_name":
		className := findEnclosingClassName(&c.Node, doc, nsInfo)
		if className == "" {
			// Methods inside anonymous classes have no stable owner class.
			return nil
		}
		fullName := className + "::" + content

		returnType := signatureReturnType(
			enclosingDeclaration(&c.Node, "method_declaration"), doc, nsInfo, className)
		if returnType.IsUnknown() && content == "__construct" && className != "" {
			returnType = Type{Union: []Conjunct{{Members: []NamedType{{Name: className}}}}}
		}

		return &Symbol{
			Name:       fullName,
			Kind:       SymbolKindMethod,
			ParentName: className,
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
			ReturnType: returnType,
			ParamTypes: signatureParamTypes(
				enclosingDeclaration(&c.Node, "method_declaration"), doc, nsInfo, className),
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
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
			DeclaredType: signatureDeclaredType(
				enclosingDeclaration(&c.Node, "property_declaration", "property_promotion_parameter"),
				doc, nsInfo, className),
		}

	case "usage":
		name := resolveQualifiedNameWithNamespace(content, nsInfo, localNS)
		if p := c.Node.Parent(); p != nil {
			switch p.Kind() {
			case "member_call_expression", "nullsafe_member_call_expression":
				// For $this->method() and $this?->method(), the class is known — store with full context.
				// For $obj->method() where $obj type is unknown, store bare method name.
				objNode := p.ChildByFieldName("object")
				if objNode != nil && objNode.Kind() == "variable_name" && nodeText(objNode, doc.Content) == "$this" {
					if className := findEnclosingClassName(&c.Node, doc, nsInfo); className != "" {
						name = className + "::" + content
					} else {
						name = content
					}
				} else {
					name = content
				}
			case "member_access_expression":
				name = strings.TrimPrefix(content, "$")
			case "scoped_call_expression":
				// The query captures both the class (scope field) and the method (name field).
				// Only the method name node needs special treatment.
				methodNode := p.ChildByFieldName("name")
				if methodNode != nil && methodNode.Id() == c.Node.Id() {
					// This is the method name — resolve the class from the scope.
					className := ""
					scopeNode := p.ChildByFieldName("scope")
					if scopeNode != nil {
						switch scopeNode.Kind() {
						case "relative_scope":
							// self:: and static:: resolve to the enclosing class.
							// parent:: would require an inheritance lookup — fall back to bare name.
							scopeText := nodeText(scopeNode, doc.Content)
							if scopeText == "self" || scopeText == "static" {
								className = findEnclosingClassName(&c.Node, doc, nsInfo)
							}
						case "name", "qualified_name":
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
		return &Symbol{
			Name:       name,
			Kind:       SymbolKindUsage,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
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
		if p := c.Node.Parent(); p != nil && p.Kind() == "class_constant_access_expression" {
			for i := uint(0); i < p.NamedChildCount(); i++ {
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
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	default:
		return nil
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

func resolveQualifiedNameWithNamespace(name string, nsInfo *NamespaceInfo, namespace string) string {
	if strings.Contains(name, "\\") {
		return name
	}
	if nsInfo != nil {
		if alias, exists := nsInfo.Aliases[name]; exists {
			return alias
		}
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
		nameNode := namespaceDefs[i].ChildByFieldName("name")
		if nameNode == nil {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, content), "\\"))
		if name == "" {
			continue
		}
		r := namespaceDefs[i].Range()
		index = append(index, namespaceRangeEntry{
			start: r.StartByte,
			end:   r.EndByte,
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
	r := node.Range()
	var parts []string
	for i := range index {
		if index[i].start <= r.StartByte && r.EndByte <= index[i].end {
			parts = append(parts, index[i].name)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\\")
}

func enclosingNamespace(node *treesitter.Node, doc *Document) string {
	if node == nil || doc == nil || len(doc.Content) == 0 {
		return ""
	}

	var parts []string
	for p := node.Parent(); p != nil; p = p.Parent() {
		if p.Kind() != "namespace_definition" {
			continue
		}
		nameNode := p.ChildByFieldName("name")
		if nameNode == nil {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(nodeText(nameNode, doc.Content), "\\"))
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
	parent := node.Parent()
	for parent != nil {
		kindID := parent.KindId()
		if parent.Kind() == "anonymous_class" {
			// Do not attribute anonymous-class members or $this to an outer class.
			return ""
		}
		if kindID == kindClassDeclaration || kindID == kindInterfaceDeclaration || kindID == kindTraitDeclaration || kindID == kindEnumDeclaration {
			for i := uint(0); i < parent.ChildCount(); i++ {
				child := parent.Child(i)
				if child.KindId() == kindName {
					className := nodeText(child, doc.Content)
					return resolveQualifiedName(className, nsInfo)
				}
			}
		}
		parent = parent.Parent()
	}
	return ""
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
			// Get full text of use declaration
			r := n.Range()
			useText := string(content[r.StartByte:r.EndByte])

			// Check if use statement starts with specified namespace
			// Supported formats:
			// use App\OldNamespace\ClassName;
			// use App\OldNamespace\{Class1, Class2};
			// use App\OldNamespace\ClassName as Alias;

			if strings.HasPrefix(useText, "use "+namespace+"\\") ||
				strings.HasPrefix(useText, "use "+namespace+"\\{") {
				out = append(out, [2]int{int(r.StartByte), int(r.EndByte)}) //nolint:gosec // tree-sitter node positions are non-negative
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}

	walk(root)
	return out
}
