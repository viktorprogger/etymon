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
	var native Type
	if n := decl.ChildByFieldName("return_type"); n != nil {
		native = ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	if comment := precedingDocComment(decl, doc); comment != "" {
		templates := templateNamesFor(decl, doc)
		// A docblock can carry several claims (@return object plus
		// @psalm-return T); union them instead of letting the first win.
		docType := phpDocUnionType(comment, templates, ns, selfClass, "@return", "@psalm-return", "@phpstan-return")
		// A PHPDoc type that mentions a template parameter carries the generic
		// signature; the native hint cannot express it (e.g. object vs T).
		if native.IsUnknown() || typeReferencesTemplate(docType, templates) {
			return docType
		}
	}
	return native
}

// signatureDeclaredType extracts the type of a property or promoted
// parameter: the native hint first, then a PHPDoc @var fallback.
func signatureDeclaredType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	if decl == nil {
		return Type{}
	}
	var native Type
	if n := decl.ChildByFieldName("type"); n != nil {
		native = ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	if comment := precedingDocComment(decl, doc); comment != "" {
		templates := templateNamesFor(decl, doc)
		docType := phpDocUnionType(comment, templates, ns, selfClass, "@var", "@psalm-var", "@phpstan-var")
		if native.IsUnknown() || typeReferencesTemplate(docType, templates) {
			return docType
		}
	}
	return native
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

// signatureParamTypes encodes a declaration's formal parameters as
// "$name=Type;...". Native hints win; PHPDoc @param types fill the rest.
func signatureParamTypes(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) string {
	if decl == nil {
		return ""
	}
	params := decl.ChildByFieldName("parameters")
	if params == nil {
		for i := uint(0); i < decl.NamedChildCount(); i++ {
			ch := decl.NamedChild(i)
			if ch != nil && ch.Kind() == "formal_parameters" {
				params = ch
				break
			}
		}
	}
	if params == nil {
		return ""
	}

	templates := templateNamesFor(decl, doc)
	docParams := phpDocParamTypes(precedingDocComment(decl, doc), ns, selfClass, templates)

	var parts []string
	for i := uint(0); i < params.NamedChildCount(); i++ {
		p := params.NamedChild(i)
		switch p.Kind() {
		case "simple_parameter", "property_promotion_parameter", "variadic_parameter":
		default:
			continue
		}
		name := normalizedVariableName(p.ChildByFieldName("name"), doc.Content)
		if name == "" {
			continue
		}

		var typ Type
		if typeNode := p.ChildByFieldName("type"); typeNode != nil {
			typ = ParseTypeExpr(nodeText(typeNode, doc.Content), ns, selfClass)
		}
		if docType := docParams[name]; !docType.IsUnknown() && (typ.IsUnknown() || typeReferencesTemplate(docType, templates)) {
			typ = docType
		}
		if defaultNode := p.ChildByFieldName("default_value"); defaultNode != nil && typ.IsUnknown() {
			// The default expression is not resolved here; keep the parameter
			// present so positional binding stays aligned.
			typ = Type{}
		}
		parts = append(parts, name+"="+typ.String())
	}
	return strings.Join(parts, ";")
}

// phpDocParamTypes parses "@param Type $name" and "@param $name Type".
func phpDocParamTypes(comment string, ns *NamespaceInfo, selfClass string, templates map[string]bool) map[string]Type {
	if strings.TrimSpace(comment) == "" {
		return nil
	}
	out := make(map[string]Type)
	for _, line := range strings.Split(comment, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "/**")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		tag := ""
		for _, candidate := range []string{"@param", "@psalm-param", "@phpstan-param"} {
			if strings.HasPrefix(line, candidate) {
				tag = candidate
				break
			}
		}
		if tag == "" {
			continue
		}
		rest := strings.TrimSpace(line[len(tag):])
		if rest == "" {
			continue
		}
		if strings.HasPrefix(rest, "$") {
			idx := strings.IndexAny(rest, " \t")
			if idx < 0 {
				continue
			}
			name := rest[:idx]
			typ, _ := ParseTypePrefixWithTemplates(strings.TrimSpace(rest[idx:]), ns, selfClass, templates)
			if !typ.IsUnknown() {
				out[name] = typ
			}
			continue
		}
		typ, consumed := ParseTypePrefixWithTemplates(rest, ns, selfClass, templates)
		remaining := strings.TrimSpace(rest[consumed:])
		if !strings.HasPrefix(remaining, "$") {
			continue
		}
		name := remaining
		if idx := strings.IndexAny(remaining, " \t"); idx >= 0 {
			name = remaining[:idx]
		}
		if typ.IsUnknown() {
			continue
		}
		// Keep the generic claim over a plain one regardless of tag order;
		// between equally specific claims the first one wins.
		if existing, ok := out[name]; ok {
			if typeReferencesTemplate(existing, templates) || !typeReferencesTemplate(typ, templates) {
				continue
			}
		}
		out[name] = typ
	}
	return out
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

// phpDocUnionType unions the types of every matching tag, so aliases with
// different specificity (@return object and @psalm-return T) are combined
// rather than one silently winning.
func phpDocUnionType(comment string, templates map[string]bool, ns *NamespaceInfo, selfClass string, tags ...string) Type {
	var out Type
	for _, tag := range tags {
		v := phpDocTagValue(comment, tag)
		if v == "" {
			continue
		}
		out = unionTypes(out, parseDocTypeWithTemplates(v, ns, selfClass, templates))
	}
	return out
}

// typeReferencesTemplate reports whether t mentions one of the declared
// template parameters, directly or inside generic arguments.
func typeReferencesTemplate(t Type, templates map[string]bool) bool {
	if len(templates) == 0 {
		return false
	}
	for _, conjunct := range t.Union {
		for _, m := range conjunct.Members {
			if !m.Builtin && len(m.Args) == 0 && templates[m.Name] {
				return true
			}
			for _, arg := range m.Args {
				if typeReferencesTemplate(arg, templates) {
					return true
				}
			}
		}
	}
	return false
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
