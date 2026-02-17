package analysis

import (
	"context"
	"embed"
	"fmt"
	"log"
	"regexp"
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
)

type Symbol struct {
	Name       string
	Kind       SymbolKind
	ParentName string
	Interfaces []string
	Range      Range
	FilePath   string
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
			start := int(r.StartByte)
			end := int(r.EndByte)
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
					start := int(r.StartByte)
					end := int(r.EndByte)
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

type SimpleUseDeclaration struct {
	FullName string
	Alias    string
	Start    int
	End      int
}

func FindSimpleUseDeclarations(content []byte) []SimpleUseDeclaration {
	if len(content) == 0 {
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

	seen := map[string]struct{}{}
	out := make([]SimpleUseDeclaration, 0, 16)
	add := func(fullName, alias string, start, end int) {
		if fullName == "" || alias == "" {
			return
		}
		key := fullName + "|" + alias
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, SimpleUseDeclaration{FullName: fullName, Alias: alias, Start: start, End: end})
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			extractSimpleUseDeclarationsFromUseDeclaration(n, content, add)
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

func extractSimpleUseDeclarationsFromUseDeclaration(useDecl *treesitter.Node, content []byte, add func(fullName, alias string, start, end int)) {
	if useDecl == nil {
		return
	}

	// Skip group-use declarations
	for i := uint(0); i < useDecl.NamedChildCount(); i++ {
		c := useDecl.NamedChild(i)
		if c != nil && c.Kind() == "namespace_use_group" {
			return
		}
	}

	for i := uint(0); i < useDecl.NamedChildCount(); i++ {
		child := useDecl.NamedChild(i)
		if child == nil {
			continue
		}
		if child.Kind() == "namespace_use_clause" {
			extractSimpleUseFromClause(child, content, add)
		}
	}
}

func extractSimpleUseFromClause(clause *treesitter.Node, content []byte, add func(fullName, alias string, start, end int)) {
	if clause == nil {
		return
	}

	nameNode := clause.ChildByFieldName("name")
	aliasNode := clause.ChildByFieldName("alias")
	if nameNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c != nil && (c.Kind() == "qualified_name" || c.Kind() == "name") {
				nameNode = c
				break
			}
		}
	}
	if aliasNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c != nil && c.Kind() == "name" && c != nameNode {
				aliasNode = c
				break
			}
		}
	}

	full := strings.TrimSpace(nodeText(nameNode, content))
	full = strings.TrimPrefix(full, "\\")
	if full == "" {
		return
	}

	alias := strings.TrimSpace(nodeText(aliasNode, content))
	if alias == "" {
		parts := strings.Split(full, "\\")
		alias = parts[len(parts)-1]
	}

	r := clause.Range()
	add(full, alias, int(r.StartByte), int(r.EndByte))
}

func FindUseInsertionOffset(content []byte) int {
	if len(content) == 0 {
		return 0
	}

	decls := FindSimpleUseDeclarations(content)
	if len(decls) > 0 {
		last := decls[len(decls)-1]
		if last.End >= 0 && last.End <= len(content) {
			return last.End
		}
	}

	start, end, ok := ExtractNamespaceNameByteRange(content)
	if ok {
		if end >= 0 && end <= len(content) {
			off := end
			for off < len(content) {
				b := content[off]
				if b == '\n' {
					off++
					break
				}
				if b == '\r' {
					off++
					continue
				}
				off++
			}
			return off
		}
	}

	_ = start
	return 0
}

var classLikeNameRe = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*$`)

func ExtractUnqualifiedNames(content []byte) []string {
	if len(content) == 0 {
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

	seen := map[string]struct{}{}
	out := make([]string, 0, 32)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if !classLikeNameRe.MatchString(s) {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		r := n.Range()
		start := int(r.StartByte)
		if start >= 0 && start <= len(content) {
			if IsOffsetInsideUseDeclaration(content, start) {
				return
			}
		}

		if n.Kind() == "name" {
			parent := n.Parent()
			if parent != nil && parent.Kind() == "namespace_definition" {
				goto children
			}
			text := nodeText(n, content)
			if strings.Contains(text, "\\") || strings.HasPrefix(text, "\\") {
				goto children
			}
			add(text)
		}

	children:
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	sort.Strings(out)
	return out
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
					start := int(r.StartByte)
					end := int(r.EndByte)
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

func FindGroupUseBaseRanges(content []byte, oldNS string, fullName string) [][2]int {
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
				start := int(r.StartByte)
				end := int(r.EndByte)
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
		nStart := int(r.StartByte)
		nEnd := int(r.EndByte)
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

func buildNamespaceInfoFromDoc(doc *Document) *NamespaceInfo {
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

// UseKind distinguishes between class, function, and constant uses.
type UseKind int

const (
	UseKindClass UseKind = iota
	UseKindFunction
	UseKindConstant
)

// UnqualifiedName represents a short name used in code with its kind and context.
type UnqualifiedName struct {
	Name  string
	Kind  UseKind
	Alias string // if present in use statement
}

// UseDeclaration represents a parsed use declaration (simple or group).
type UseDeclaration struct {
	Kind       UseKind // class/function/constant
	IsGroup    bool
	BasePrefix string // for group-use, e.g. "Some\Ns"
	Members    []UseMember
	Range      [2]int // byte range of the entire declaration
}

// UseMember is a single member inside a use declaration.
type UseMember struct {
	FullName string // e.g. "Some\Ns\Foo"
	Alias    string // e.g. "Foo" or "Bar"
	Range    [2]int // byte range of this member (for group members)
}

// ExtractUnqualifiedNamesWithKind extracts all unqualified class-like, function, and constant names from content,
// distinguishing their kind (class/function/constant) and context (use function/use const).
func ExtractUnqualifiedNamesWithKind(content []byte) []UnqualifiedName {
	if len(content) == 0 {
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

	seen := map[string]struct{}{}
	out := make([]UnqualifiedName, 0, 32)
	add := func(name string, kind UseKind) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		// For functions and constants, don't require class-like naming
		if kind == UseKindClass && !classLikeNameRe.MatchString(name) {
			return
		}
		key := name + string(rune(kind+'0'))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, UnqualifiedName{Name: name, Kind: kind})
	}

	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		r := n.Range()
		start := int(r.StartByte)
		if start >= 0 && start <= len(content) {
			if IsOffsetInsideUseDeclaration(content, start) {
				goto children
			}
		}

		switch n.Kind() {
		case "name":
			parent := n.Parent()
			if parent != nil {
				// Skip names in declarations
				if parent.Kind() == "namespace_definition" ||
					parent.Kind() == "class_declaration" ||
					parent.Kind() == "interface_declaration" ||
					parent.Kind() == "trait_declaration" ||
					parent.Kind() == "enum_declaration" ||
					parent.Kind() == "function_definition" ||
					parent.Kind() == "method_declaration" {
					goto children
				}
			}
			text := nodeText(n, content)
			if strings.Contains(text, "\\") || strings.HasPrefix(text, "\\") {
				goto children
			}

			// Check context based on parent
			if parent != nil {
				switch parent.Kind() {
				case "object_creation_expression": // new Foo()
					add(text, UseKindClass)
				case "function_call_expression": // foo()
					add(text, UseKindFunction)
				case "echo_statement": // echo FOO (when it's a name)
					add(text, UseKindConstant)
				case "assignment_expression": // $x = FOO (when right side is a name)
					// Check if this name is the right side of assignment
					if parent.ChildByFieldName("right") == n {
						add(text, UseKindConstant)
					}
				case "scoped_call_expression": // Foo::method()
					// Check if this name is the receiver (class part)
					if parent.ChildByFieldName("name") == n {
						add(text, UseKindClass)
					}
				case "scoped_property_access_expression": // Foo::$prop
					// Check if this name is the receiver (class part)
					if parent.ChildByFieldName("name") == n {
						add(text, UseKindClass)
					}
				}
			}
		case "class_constant_access_expression":
			// Handle class constants like Foo::BAR (excluding ::class)
			// The AST has two name children: first is class, second is constant
			if n.NamedChildCount() >= 2 {
				// First name is the class
				classNameNode := n.NamedChild(0)
				if classNameNode != nil && classNameNode.Kind() == "name" {
					classText := nodeText(classNameNode, content)
					// Skip self, parent, static as they don't need imports
					if classText == "self" || classText == "parent" || classText == "static" {
						goto children
					}
					if !strings.Contains(classText, "\\") && !strings.HasPrefix(classText, "\\") {
						add(classText, UseKindClass)
					}
				}
				// Second name is the constant
				constNameNode := n.NamedChild(1)
				if constNameNode != nil && constNameNode.Kind() == "name" {
					constText := nodeText(constNameNode, content)
					if constText != "class" && !strings.Contains(constText, "\\") && !strings.HasPrefix(constText, "\\") {
						// Only add constants that are not from self/parent/static
						if classNameNode != nil && classNameNode.Kind() == "name" {
							classText := nodeText(classNameNode, content)
							if classText != "self" && classText != "parent" && classText != "static" {
								add(constText, UseKindConstant)
							}
						}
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

// FindUseDeclarations parses all use declarations in the file, distinguishing simple vs group and class/function/constant.
func FindUseDeclarations(content []byte) []UseDeclaration {
	if len(content) == 0 {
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

	var out []UseDeclaration
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "namespace_use_declaration" {
			if decl := parseUseDeclaration(n, content); decl != nil {
				out = append(out, *decl)
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}

	walk(root)
	return out
}

// parseUseDeclaration parses a single namespace_use_declaration node.
func parseUseDeclaration(useDecl *treesitter.Node, content []byte) *UseDeclaration {
	if useDecl == nil {
		return nil
	}

	// Determine kind by looking for function/const keywords in the text content
	// Sometimes they're not separate AST nodes, so check the text
	declText := strings.ToLower(strings.TrimSpace(nodeText(useDecl, content)))
	kind := UseKindClass
	if strings.Contains(declText, "use function") {
		kind = UseKindFunction
	} else if strings.Contains(declText, "use const") {
		kind = UseKindConstant
	}

	r := useDecl.Range()
	decl := &UseDeclaration{
		Kind:  kind,
		Range: [2]int{int(r.StartByte), int(r.EndByte)},
	}

	// Check if this is a group use declaration and extract base prefix
	hasGroup := false
	var basePrefix string
	var groupNode *treesitter.Node

	for i := uint(0); i < useDecl.NamedChildCount(); i++ {
		c := useDecl.NamedChild(i)
		if c == nil {
			continue
		}
		if c.Kind() == "namespace_use_group" {
			hasGroup = true
			groupNode = c
		} else if c.Kind() == "namespace_name" {
			// This is the base prefix for group use
			basePrefix = strings.TrimSpace(strings.TrimPrefix(nodeText(c, content), "\\"))
		} else if c.Kind() == "namespace_use_clause" && !hasGroup {
			// Simple use declaration
			if member := parseUseClause(c, content, ""); member != nil {
				decl.Members = append(decl.Members, *member)
			}
		}
	}

	// If we have a group, parse its clauses
	if hasGroup && groupNode != nil {
		for j := uint(0); j < groupNode.NamedChildCount(); j++ {
			clause := groupNode.NamedChild(j)
			if clause != nil && clause.Kind() == "namespace_use_clause" {
				if member := parseUseClause(clause, content, basePrefix); member != nil {
					decl.Members = append(decl.Members, *member)
				}
			}
		}
	}

	decl.IsGroup = hasGroup
	decl.BasePrefix = basePrefix
	return decl
}

// parseUseClause parses a namespace_use_clause node.
func parseUseClause(clause *treesitter.Node, content []byte, basePrefix string) *UseMember {
	if clause == nil {
		return nil
	}

	nameNode := clause.ChildByFieldName("name")
	aliasNode := clause.ChildByFieldName("alias")
	if nameNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c != nil && (c.Kind() == "qualified_name" || c.Kind() == "name") {
				nameNode = c
				break
			}
		}
	}
	if aliasNode == nil {
		for i := uint(0); i < clause.NamedChildCount(); i++ {
			c := clause.NamedChild(i)
			if c != nil && c.Kind() == "name" && c != nameNode {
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
		return nil
	}

	alias := strings.TrimSpace(nodeText(aliasNode, content))
	if alias == "" {
		parts := strings.Split(full, "\\")
		alias = parts[len(parts)-1]
	}

	r := clause.Range()
	return &UseMember{
		FullName: full,
		Alias:    alias,
		Range:    [2]int{int(r.StartByte), int(r.EndByte)},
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
	cachedQuery          *treesitter.Query
	cachedNamespaceQuery *treesitter.Query
	cachedCaptureNames   []string
	queryOnce            sync.Once
	queryInitErr         error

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
				start = int(r.StartByte)
				end = int(r.EndByte)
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
		nStart := int(r.StartByte)
		nEnd := int(r.EndByte)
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
	start := int(r.StartByte)
	end := int(r.EndByte)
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

func ExtractSymbolsTreeSitter(doc *Document) ([]Symbol, error) {
	if err := initQueries(); err != nil {
		return nil, err
	}
	initKindIDs()
	if doc.Tree == nil {
		return nil, fmt.Errorf("document tree is nil")
	}

	nsInfo := buildNamespaceInfoFromDoc(doc)
	qc := queryCursorPool.Get().(*treesitter.QueryCursor)
	defer queryCursorPool.Put(qc)

	var symbols []Symbol
	matches := qc.Matches(cachedQuery, doc.Tree.RootNode(), doc.Content)
	captureNames := cachedCaptureNames

	for m := matches.Next(); m != nil; m = matches.Next() {
		for _, c := range m.Captures {
			if int(c.Index) >= len(captureNames) {
				continue
			}
			name := captureNames[c.Index]
			if s := createSymbolFromCapture(name, c, doc, nsInfo); s != nil {
				symbols = append(symbols, *s)
			}
		}
	}

	return symbols, nil
}

func createSymbolFromCapture(captureName string, c treesitter.QueryCapture, doc *Document, nsInfo *NamespaceInfo) *Symbol {
	content := nodeText(&c.Node, doc.Content)

	switch captureName {
	case "function_name":
		return &Symbol{
			Name:       resolveQualifiedName(content, nsInfo),
			Kind:       SymbolKindFunction,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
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
			Name:       resolveQualifiedName(content, nsInfo),
			Kind:       SymbolKindClass,
			ParentName: parentName,
			Interfaces: interfaces,
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "interface_name":
		return &Symbol{
			Name:       resolveQualifiedName(content, nsInfo),
			Kind:       SymbolKindInterface,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "trait_name":
		return &Symbol{
			Name:       resolveQualifiedName(content, nsInfo),
			Kind:       SymbolKindTrait,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "enum_name":
		return &Symbol{
			Name:       resolveQualifiedName(content, nsInfo),
			Kind:       SymbolKindEnum,
			ParentName: "",
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "method_name":
		className := findEnclosingClassName(&c.Node, doc, nsInfo)
		fullName := className + "::" + content

		return &Symbol{
			Name:       fullName,
			Kind:       SymbolKindMethod,
			ParentName: className,
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "property_name":
		className := findEnclosingClassName(&c.Node, doc, nsInfo)
		fullName := className + "::" + content

		return &Symbol{
			Name:       fullName,
			Kind:       SymbolKindProperty,
			ParentName: className,
			Interfaces: []string{},
			Range:      makeRangeFromNode(c.Node),
			FilePath:   doc.Path,
		}

	case "usage":
		name := resolveQualifiedName(content, nsInfo)
		if p := c.Node.Parent(); p != nil {
			switch p.Kind() {
			case "member_call_expression":
				name = content
			case "member_access_expression":
				name = strings.TrimPrefix(content, "$")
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
	if strings.Contains(name, "\\") {
		return name
	}
	if nsInfo != nil {
		if alias, exists := nsInfo.Aliases[name]; exists {
			return alias
		}
	}

	if nsInfo != nil && nsInfo.Namespace != "" && !strings.HasPrefix(name, "\\") {
		return nsInfo.Namespace + "\\" + name
	}

	return name
}

func findEnclosingClassName(node *treesitter.Node, doc *Document, nsInfo *NamespaceInfo) string {
	parent := node.Parent()
	for parent != nil {
		kindID := parent.KindId()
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
		StartByte: uint32(r.StartByte),
		EndByte:   uint32(r.EndByte),
		StartPoint: Point{
			Row:    int(r.StartPoint.Row),
			Column: int(r.StartPoint.Column),
		},
		EndPoint: Point{
			Row:    int(r.EndPoint.Row),
			Column: int(r.EndPoint.Column),
		},
	}
}
