package analysis

import (
	"embed"
	"fmt"
	"log"
	"regexp"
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

	namespaceRegex = regexp.MustCompile(`namespace\s+([^;{]+)`)
	useLineRegex   = regexp.MustCompile(`(?m)^\s*use\s+([^;]+);`)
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
	info := &NamespaceInfo{
		Aliases: make(map[string]string),
	}

	if matches := namespaceRegex.FindSubmatch(content); len(matches) > 1 {
		info.Namespace = strings.TrimSpace(string(matches[1]))
	}

	for alias, fullName := range extractUseAliases(bytesToString(content)) {
		info.Aliases[alias] = fullName
	}

	return info
}

func extractUseAliases(content string) map[string]string {
	out := map[string]string{}

	matches := useLineRegex.FindAllStringSubmatch(content, -1)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		body := strings.TrimSpace(match[1])
		if body == "" {
			continue
		}
		body = strings.TrimPrefix(body, "\\")

		if i := strings.Index(body, "{"); i >= 0 {
			j := strings.LastIndex(body, "}")
			if j > i {
				base := strings.TrimSpace(body[:i])
				items := strings.TrimSpace(body[i+1 : j])
				for _, rawItem := range strings.Split(items, ",") {
					item := strings.TrimSpace(rawItem)
					if item == "" {
						continue
					}
					namePart := item
					aliasPart := ""
					if asIdx := strings.LastIndex(strings.ToLower(item), " as "); asIdx >= 0 {
						namePart = strings.TrimSpace(item[:asIdx])
						aliasPart = strings.TrimSpace(item[asIdx+4:])
					}

					full := namePart
					if base != "" {
						full = strings.TrimSuffix(base, "\\") + "\\" + strings.TrimPrefix(namePart, "\\")
					}
					full = strings.TrimPrefix(full, "\\")
					alias := aliasPart
					if alias == "" {
						parts := strings.Split(full, "\\")
						alias = parts[len(parts)-1]
					}
					out[alias] = full
				}
				continue
			}
		}

		namePart := body
		aliasPart := ""
		if asIdx := strings.LastIndex(strings.ToLower(body), " as "); asIdx >= 0 {
			namePart = strings.TrimSpace(body[:asIdx])
			aliasPart = strings.TrimSpace(body[asIdx+4:])
		}
		namePart = strings.TrimPrefix(namePart, "\\")
		alias := aliasPart
		if alias == "" {
			parts := strings.Split(namePart, "\\")
			alias = parts[len(parts)-1]
		}
		out[alias] = namePart
	}

	return out
}

func ExtractNamespaceAndAliases(content []byte) *NamespaceInfo {
	return buildNamespaceInfoFromContent(content)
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

	nsInfo := buildNamespaceInfoFromContent(doc.Content)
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
