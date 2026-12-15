package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// signatureReturnType extracts a return type from a function/method
// declaration: the native hint first, then a PHPDoc @return fallback.
func signatureReturnType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	if decl == nil {
		return Type{}
	}
	if n := decl.ChildByFieldName("return_type"); n != nil {
		return ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	if comment := precedingDocComment(decl, doc); comment != "" {
		if v := phpDocTagValue(comment, "@return"); v != "" {
			return parseDocTypeWithTemplates(v, ns, selfClass, templateNamesFor(decl, doc))
		}
	}
	return Type{}
}

// signatureDeclaredType extracts the type of a property or promoted
// parameter: the native hint first, then a PHPDoc @var fallback.
func signatureDeclaredType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	if decl == nil {
		return Type{}
	}
	if n := decl.ChildByFieldName("type"); n != nil {
		return ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	if comment := precedingDocComment(decl, doc); comment != "" {
		if v := phpDocTagValue(comment, "@var"); v != "" {
			return parseDocTypeWithTemplates(v, ns, selfClass, templateNamesFor(decl, doc))
		}
	}
	return Type{}
}

// templateNamesFor collects template names declared on the declaration and on
// its enclosing class-like, so PHPDoc types keep T instead of resolving it as
// a class.
func templateNamesFor(decl *treesitter.Node, doc *Document) map[string]bool {
	names := make(map[string]bool)
	add := func(comment string) {
		for _, param := range ExtractTemplateParams(comment) {
			names[param.Name] = true
		}
	}
	add(precedingDocComment(decl, doc))
	if classDecl := enclosingDeclaration(decl, "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration"); classDecl != nil {
		add(precedingDocComment(classDecl, doc))
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// parseDocTypeWithTemplates parses a PHPDoc tag value while preserving
// declared template names.
func parseDocTypeWithTemplates(value string, ns *NamespaceInfo, selfClass string, templates map[string]bool) Type {
	value = strings.TrimSpace(value)
	if value == "" {
		return Type{}
	}
	if strings.HasPrefix(value, "$") {
		idx := strings.IndexAny(value, " \t")
		if idx < 0 {
			return Type{}
		}
		value = strings.TrimSpace(value[idx:])
	}
	p := &typeParser{src: value, ns: ns, selfClass: selfClass, templates: templates}
	t, _ := p.parseUnion()
	return normalizeType(t)
}

// enclosingDeclaration walks up from n and returns the first ancestor whose
// kind is one of kinds.
func enclosingDeclaration(n *treesitter.Node, kinds ...string) *treesitter.Node {
	if n == nil {
		return nil
	}
	want := make(map[string]struct{}, len(kinds))
	for _, k := range kinds {
		want[k] = struct{}{}
	}
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		if _, ok := want[cur.Kind()]; ok {
			return cur
		}
	}
	return nil
}

// precedingDocComment returns the nearest preceding /** ... */ comment of a
// declaration, or "" when the nearest preceding node is not a doc comment.
func precedingDocComment(decl *treesitter.Node, doc *Document) string {
	if decl == nil {
		return ""
	}
	for prev := decl.PrevNamedSibling(); prev != nil; prev = prev.PrevNamedSibling() {
		if prev.Kind() != "comment" {
			return ""
		}
		text := strings.TrimSpace(nodeText(prev, doc.Content))
		if strings.HasPrefix(text, "/**") {
			return text
		}
		return ""
	}
	return ""
}

// phpDocTagValue returns the value of the first tag occurrence in a doc
// comment, for example "@return Foo|Bar description" -> "Foo|Bar description".
func phpDocTagValue(comment, tag string) string {
	for _, line := range strings.Split(comment, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "/**")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		if !strings.HasPrefix(line, tag) {
			continue
		}
		rest := line[len(tag):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		return strings.TrimSpace(rest)
	}
	return ""
}
