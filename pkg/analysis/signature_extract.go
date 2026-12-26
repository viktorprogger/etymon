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
	if selfClass != "" && isConstructorDeclaration(decl, doc) {
		return Type{Union: []Conjunct{{Members: []NamedType{{Name: selfClass}}}}}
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

// isConstructorDeclaration reports whether decl is a __construct method.
func isConstructorDeclaration(decl *treesitter.Node, doc *Document) bool {
	if decl == nil || decl.Kind() != "method_declaration" {
		return false
	}
	name := decl.ChildByFieldName("name")
	return name != nil && strings.EqualFold(nodeText(name, doc.Content), "__construct")
}

// signatureDeclaredType extracts the type of a property or promoted
// parameter: the native hint first, then property PHPDoc @var, a promoted
// constructor @param fallback, and finally a class-level @property fallback.
func signatureDeclaredType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	if decl == nil {
		return Type{}
	}
	ownerDecl, propName := propertyDeclarationContext(decl, doc)
	if ownerDecl == nil {
		ownerDecl = decl
	}

	var native Type
	if n := ownerDecl.ChildByFieldName("type"); n != nil {
		native = ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	templates := templateNamesFor(ownerDecl, doc)
	if comment := precedingDocComment(ownerDecl, doc); comment != "" {
		docType := phpDocDeclaredType(comment, propName, templates, ns, selfClass)
		if native.IsUnknown() || typeReferencesTemplate(docType, templates) {
			if !docType.IsUnknown() {
				return docType
			}
		}
	}
	if !native.IsUnknown() {
		return native
	}

	if ownerDecl.Kind() == "property_promotion_parameter" && propName != "" {
		if ctor := enclosingConstructorDeclaration(ownerDecl, doc); ctor != nil {
			ctorTemplates := templateNamesFor(ctor, doc)
			docParams := phpDocParamTypes(precedingDocComment(ctor, doc), ns, selfClass, ctorTemplates)
			if t, ok := docParams[propName]; ok && !t.IsUnknown() {
				return t
			}
		}
	}

	if classDecl := enclosingDeclaration(ownerDecl, "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration"); classDecl != nil {
		classTemplates := templateNamesFor(classDecl, doc)
		if t := phpDocClassPropertyType(precedingDocComment(classDecl, doc), propName, classTemplates, ns, selfClass); !t.IsUnknown() {
			return t
		}
	}
	return native
}

// propertyDeclarationContext resolves the owning property/promotion declaration
// and the specific property name ($name) being declared.
func propertyDeclarationContext(decl *treesitter.Node, doc *Document) (*treesitter.Node, string) {
	if decl == nil {
		return nil, ""
	}
	if decl.Kind() == "variable_name" {
		name := nodeText(decl, doc.Content)
		for cur := decl.Parent(); cur != nil; cur = cur.Parent() {
			if cur.Kind() == "property_declaration" || cur.Kind() == "property_promotion_parameter" {
				return cur, name
			}
		}
		return nil, name
	}
	if decl.Kind() == "property_promotion_parameter" {
		return decl, normalizedVariableName(decl.ChildByFieldName("name"), doc.Content)
	}
	if decl.Kind() == "property_declaration" {
		name := ""
		for i := uint(0); i < decl.NamedChildCount(); i++ {
			child := decl.NamedChild(i)
			if child != nil && child.Kind() == "property_element" {
				name = normalizedVariableName(child.ChildByFieldName("name"), doc.Content)
				break
			}
		}
		return decl, name
	}
	for cur := decl; cur != nil; cur = cur.Parent() {
		if cur.Kind() == "property_declaration" || cur.Kind() == "property_promotion_parameter" {
			return cur, normalizedVariableName(cur.ChildByFieldName("name"), doc.Content)
		}
	}
	return decl, ""
}

// enclosingConstructorDeclaration returns the enclosing __construct method of
// a promoted property parameter, if any.
func enclosingConstructorDeclaration(decl *treesitter.Node, doc *Document) *treesitter.Node {
	for cur := decl.Parent(); cur != nil; cur = cur.Parent() {
		if cur.Kind() != "method_declaration" {
			continue
		}
		if isConstructorDeclaration(cur, doc) {
			return cur
		}
		return nil
	}
	return nil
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
	return parseDocTypeWithTemplatesFlag(value, false, ns, selfClass, templates)
}

// parseDocTypeWithTemplatesFlag is parseDocTypeWithTemplates with optional
// support for "@var $name Type" variable-first values. Return values never
// treat a leading "$this" type as a variable declaration.
func parseDocTypeWithTemplatesFlag(value string, allowLeadingVariable bool, ns *NamespaceInfo, selfClass string, templates map[string]bool) Type {
	value = strings.TrimSpace(value)
	if value == "" {
		return Type{}
	}
	if allowLeadingVariable && strings.HasPrefix(value, "$") {
		idx := strings.IndexAny(value, " \t")
		if idx < 0 {
			return Type{}
		}
		value = strings.TrimSpace(value[idx:])
		if value == "" {
			return Type{}
		}
	}
	p := &typeParser{src: value, ns: ns, selfClass: selfClass, templates: templates, budget: &typeBudget{}}
	t, _, overflowed := p.parseExpression()
	if overflowed {
		return Type{}
	}
	return t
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
	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isParamTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		name, typ, ok := parsePhpDocParamTagValue(value, ns, selfClass, templates)
		if !ok || typ.IsUnknown() {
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

// parsePhpDocParamTagValue parses the value of a @param tag into its formal
// parameter name (including "$") and type. It supports type-first and
// variable-first shapes, variadic/by-ref markers, callable signatures, and
// ignores trailing prose.
func parsePhpDocParamTagValue(value string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (string, Type, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", Type{}, false
	}
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return "", Type{}, false
	}
	if phpDocIsVarFirstStart(value, start) {
		if name, endTok, ok := phpDocMatchVariableToken(value, start); ok {
			rest := strings.TrimSpace(value[endTok:])
			if rest == "" {
				return "", Type{}, false
			}
			typ, consumed := ParseTypePrefixWithTemplates(rest, ns, selfClass, templates)
			if typ.IsUnknown() || consumed == 0 {
				return "", Type{}, false
			}
			if phpDocTrailingNonEmpty(rest, consumed) && !phpDocTypeSuffixContinuation(rest, consumed) {
				return "", Type{}, false
			}
			return name, typ, true
		}
	}

	name, varStart, ok := findPhpDocVariableAfterType(trimmed)
	if !ok {
		return "", Type{}, false
	}
	typePart := strings.TrimSpace(trimmed[:varStart])
	if typePart == "" {
		return "", Type{}, false
	}
	typ, consumed := ParseTypePrefixWithTemplates(typePart, ns, selfClass, templates)
	if typ.IsUnknown() || consumed == 0 {
		return "", Type{}, false
	}
	return name, typ, true
}

// findPhpDocVariableAfterType locates a formal parameter variable token
// following a PHPDoc type, skipping callable signatures and generic/array
// shapes so inner variables are not mistaken for the parameter name.
func findPhpDocVariableAfterType(value string) (string, int, bool) {
	pos := 0
	for pos < len(value) {
		switch value[pos] {
		case '(':
			if end, ok := skipBalancedInString(value, pos, '(', ')'); ok {
				pos = end
				continue
			}
		case '[':
			if end, ok := skipBalancedInString(value, pos, '[', ']'); ok {
				pos = end
				continue
			}
		case '{':
			if end, ok := skipBalancedInString(value, pos, '{', '}'); ok {
				pos = end
				continue
			}
		case '<':
			if end, ok := skipBalancedInString(value, pos, '<', '>'); ok {
				pos = end
				continue
			}
		}
		canStart := pos == 0 || isPhpDocSpace(value[pos-1])
		if canStart {
			if name, _, ok := phpDocMatchVariableToken(value, pos); ok {
				return name, pos, true
			}
		}
		pos++
	}
	return "", 0, false
}

func skipBalancedInString(s string, start int, open, close byte) (int, bool) {
	if start < 0 || start >= len(s) || s[start] != open {
		return start, false
	}
	depth := 0
	for i := start; i < len(s); i++ {
		if s[i] == open {
			depth++
		} else if s[i] == close {
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return start, false
}

// parsePhpDocVarTagValue parses a @var/@property tag value into its type and
// optional variable name (including "$").
func parsePhpDocVarTagValue(value string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return Type{}, "", false
	}
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return Type{}, "", false
	}
	if phpDocIsVarFirstStart(value, start) {
		if name, endTok, ok := phpDocMatchVariableToken(value, start); ok {
			rest := strings.TrimSpace(value[endTok:])
			if rest == "" {
				return Type{}, "", false
			}
			typ, consumed := ParseTypePrefixWithTemplates(rest, ns, selfClass, templates)
			if typ.IsUnknown() || consumed == 0 {
				return Type{}, "", false
			}
			return typ, name, true
		}
	}
	typePart := trimmed
	name := ""
	if parsedName, varStart, ok := findPhpDocVariableAfterType(trimmed); ok {
		name = parsedName
		if varStart > 0 {
			typePart = strings.TrimSpace(trimmed[:varStart])
		}
	}
	if typePart == "" {
		return Type{}, "", false
	}
	typ, consumed := ParseTypePrefixWithTemplates(typePart, ns, selfClass, templates)
	if typ.IsUnknown() || consumed == 0 {
		return Type{}, "", false
	}
	return typ, name, true
}

// phpDocDeclaredType extracts the @var type relevant to one property. A
// variable-named @var applies only to that property; an unnamed @var applies
// to the whole property declaration.
func phpDocDeclaredType(comment, propName string, templates map[string]bool, ns *NamespaceInfo, selfClass string) Type {
	if strings.TrimSpace(comment) == "" {
		return Type{}
	}
	named := make(map[string]Type)
	var unnamed Type
	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isVarTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		typ, name, ok := parsePhpDocVarTagValue(value, ns, selfClass, templates)
		if !ok || typ.IsUnknown() {
			continue
		}
		if name != "" {
			named[name] = unionTypes(named[name], typ)
			continue
		}
		unnamed = unionTypes(unnamed, typ)
	}
	if propName != "" {
		if t, ok := named[propName]; ok && !t.IsUnknown() {
			return t
		}
	}
	return unnamed
}

// phpDocClassPropertyType extracts a class-level @property type for propName.
func phpDocClassPropertyType(comment, propName string, templates map[string]bool, ns *NamespaceInfo, selfClass string) Type {
	if strings.TrimSpace(comment) == "" || propName == "" {
		return Type{}
	}
	named := make(map[string]Type)
	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isPropertyTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		typ, name, ok := parsePhpDocVarTagValue(value, ns, selfClass, templates)
		if !ok || typ.IsUnknown() || name == "" {
			continue
		}
		named[name] = unionTypes(named[name], typ)
	}
	return named[propName]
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
	// Property captures start at the variable_name node. Preserve that node so
	// callers can distinguish multiple properties declared on the same line.
	if n.Kind() == "variable_name" {
		if _, ok := want["property_declaration"]; ok {
			return n
		}
		if _, ok := want["property_promotion_parameter"]; ok {
			return n
		}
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
	if strings.TrimSpace(comment) == "" {
		return Type{}
	}
	allowed := make(map[string]bool, len(tags))
	for _, tag := range tags {
		allowed[tag] = true
	}
	var out Type
	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !allowed[span.Name] {
			continue
		}
		v := string(data[span.ValueStart:span.ValueEnd])
		if v == "" {
			continue
		}
		out = unionTypes(out, parseDocTypeWithTemplatesFlag(v, isVarTagName(span.Name), ns, selfClass, templates))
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
