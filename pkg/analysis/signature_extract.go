package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// extractionMetaCache memoizes declaration metadata lookups during one
// document extraction. Node ids are unique within a tree and the cache is
// discarded with the extraction, so entries cannot outlive the document tree.
type extractionMetaCache struct {
	doc            *Document
	comments       map[uintptr]string
	templateParams map[uintptr][]TemplateParam
	templates      map[uintptr]map[string]bool
	classLikes     map[uintptr]*treesitter.Node
	constructors   map[uintptr]*treesitter.Node
	tags           map[string]phpDocTagScan
}

type phpDocTagScan struct {
	data  []byte
	spans []phpDocTagSpan
}

func newExtractionMetaCache(doc *Document) *extractionMetaCache {
	return &extractionMetaCache{doc: doc}
}

func (c *extractionMetaCache) commentFor(decl *treesitter.Node) string {
	if decl == nil {
		return ""
	}
	if c == nil || c.doc == nil {
		return ""
	}
	if c.comments == nil {
		c.comments = make(map[uintptr]string)
	}
	id := decl.Id()
	if comment, ok := c.comments[id]; ok {
		return comment
	}
	comment := precedingDocComment(decl, c.doc)
	c.comments[id] = comment
	return comment
}

func (c *extractionMetaCache) templateParamsFor(decl *treesitter.Node, comment string) []TemplateParam {
	if decl == nil || c == nil {
		return ExtractTemplateParams(comment)
	}
	if c.templateParams == nil {
		c.templateParams = make(map[uintptr][]TemplateParam)
	}
	id := decl.Id()
	if params, ok := c.templateParams[id]; ok {
		return params
	}
	params := ExtractTemplateParams(comment)
	c.templateParams[id] = params
	return params
}

func (c *extractionMetaCache) classLikeFor(decl *treesitter.Node) *treesitter.Node {
	if decl == nil {
		return nil
	}
	if c == nil {
		return enclosingClassLikeDeclaration(decl)
	}
	if c.classLikes == nil {
		c.classLikes = make(map[uintptr]*treesitter.Node)
	}
	id := decl.Id()
	if classDecl, ok := c.classLikes[id]; ok {
		return classDecl
	}
	classDecl := enclosingClassLikeDeclaration(decl)
	c.classLikes[id] = classDecl
	return classDecl
}

func (c *extractionMetaCache) constructorFor(decl *treesitter.Node) *treesitter.Node {
	if decl == nil || c == nil || c.doc == nil {
		return nil
	}
	if c.constructors == nil {
		c.constructors = make(map[uintptr]*treesitter.Node)
	}
	id := decl.Id()
	if ctor, ok := c.constructors[id]; ok {
		return ctor
	}
	ctor := enclosingConstructorDeclaration(decl, c.doc)
	c.constructors[id] = ctor
	return ctor
}

func (c *extractionMetaCache) tagsFor(comment string) ([]byte, []phpDocTagSpan) {
	if c == nil {
		return scanCommentPhpDocTags(comment)
	}
	if c.tags == nil {
		c.tags = make(map[string]phpDocTagScan)
	}
	if scan, ok := c.tags[comment]; ok {
		return scan.data, scan.spans
	}
	data, spans := scanCommentPhpDocTags(comment)
	c.tags[comment] = phpDocTagScan{data: data, spans: spans}
	return data, spans
}

func (c *extractionMetaCache) templatesFor(decl *treesitter.Node, doc *Document, ownComment string) map[string]bool {
	if decl != nil && c != nil {
		if c.templates == nil {
			c.templates = make(map[uintptr]map[string]bool)
		}
		id := decl.Id()
		if names, ok := c.templates[id]; ok {
			return names
		}
		names := buildTemplateNamesFor(decl, c, doc, ownComment)
		c.templates[id] = names
		return names
	}
	return buildTemplateNamesFor(decl, c, doc, ownComment)
}

// buildTemplateNamesFor mirrors templateNamesForWithComment using the cache's
// memoized lookups. A nil cache has no memoized document, constructor, or
// class-like lookups, so it delegates to the uncached helper to stay exactly
// equivalent.
func buildTemplateNamesFor(decl *treesitter.Node, cache *extractionMetaCache, doc *Document, ownComment string) map[string]bool {
	if cache == nil {
		return templateNamesForWithComment(decl, doc, ownComment)
	}
	names := make(map[string]bool)
	addNode := func(node *treesitter.Node, comment string) {
		for _, param := range cache.templateParamsFor(node, comment) {
			names[param.Name] = true
		}
	}
	addNode(decl, ownComment)
	if decl != nil && decl.KindId() == kindIDPropertyPromotionParameter {
		if ctor := cache.constructorFor(decl); ctor != nil {
			addNode(ctor, cache.commentFor(ctor))
		}
	}
	if classDecl := cache.classLikeFor(decl); classDecl != nil {
		addNode(classDecl, cache.commentFor(classDecl))
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// signatureReturnType extracts a return type from a function/method
// declaration: the native hint first, then a PHPDoc @return fallback.
func signatureReturnType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	return signatureReturnTypeCached(decl, doc, ns, selfClass, newExtractionMetaCache(doc))
}

func signatureReturnTypeCached(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache) Type {
	if decl == nil {
		return Type{}
	}
	if selfClass != "" && isConstructorDeclaration(decl, doc) {
		return Type{Union: []Conjunct{{Members: []NamedType{{Name: selfClass}}}}}
	}
	var native Type
	if n := childByFieldID(decl, fieldIDReturnType); n != nil {
		native = ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	if comment := cache.commentFor(decl); comment != "" {
		templates := cache.templatesFor(decl, doc, comment)
		// A docblock can carry several claims (@return object plus
		// @psalm-return T); union them instead of letting the first win.
		docType := phpDocUnionTypeCached(comment, templates, ns, selfClass, cache, "@return", "@psalm-return", "@phpstan-return")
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
	if decl == nil || decl.KindId() != kindIDMethodDeclaration {
		return false
	}
	name := childByFieldID(decl, fieldIDName)
	return name != nil && strings.EqualFold(nodeText(name, doc.Content), "__construct")
}

// signatureDeclaredType extracts the type of a property or promoted
// parameter: the native hint first, then property PHPDoc @var, a promoted
// constructor @param fallback, and finally a class-level @property fallback.
func signatureDeclaredType(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) Type {
	return signatureDeclaredTypeCached(decl, doc, ns, selfClass, newExtractionMetaCache(doc))
}

func signatureDeclaredTypeCached(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache) Type {
	if decl == nil {
		return Type{}
	}
	ownerDecl, propName := propertyDeclarationContext(decl, doc)
	if ownerDecl == nil {
		ownerDecl = decl
	}

	var native Type
	if n := childByFieldID(ownerDecl, fieldIDType); n != nil {
		native = ParseTypeExpr(nodeText(n, doc.Content), ns, selfClass)
	}
	ownerComment := cache.commentFor(ownerDecl)
	templates := cache.templatesFor(ownerDecl, doc, ownerComment)
	if ownerComment != "" {
		docType := phpDocDeclaredTypeCached(ownerComment, propName, templates, ns, selfClass, cache)
		if native.IsUnknown() || typeReferencesTemplate(docType, templates) {
			if !docType.IsUnknown() {
				return docType
			}
		}
	}
	if !native.IsUnknown() {
		return native
	}

	if ownerDecl.KindId() == kindIDPropertyPromotionParameter && propName != "" {
		if ctor := cache.constructorFor(ownerDecl); ctor != nil {
			ctorComment := cache.commentFor(ctor)
			ctorTemplates := cache.templatesFor(ctor, doc, ctorComment)
			docParams := phpDocParamTypesCached(ctorComment, ns, selfClass, ctorTemplates, cache)
			if t, ok := docParams[propName]; ok && !t.IsUnknown() {
				return t
			}
		}
	}

	if classDecl := cache.classLikeFor(ownerDecl); classDecl != nil {
		classComment := cache.commentFor(classDecl)
		classTemplates := cache.templatesFor(classDecl, doc, classComment)
		if t := phpDocClassPropertyTypeCached(classComment, propName, classTemplates, ns, selfClass, cache); !t.IsUnknown() {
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
	switch decl.KindId() {
	case kindIDVariableName:
		name := nodeText(decl, doc.Content)
		for cur := decl.Parent(); cur != nil; cur = cur.Parent() {
			switch cur.KindId() {
			case kindIDPropertyDeclaration, kindIDPropertyPromotionParameter:
				return cur, name
			}
		}
		return nil, name
	case kindIDPropertyPromotionParameter:
		return decl, normalizedVariableName(childByFieldID(decl, fieldIDName), doc.Content)
	case kindIDPropertyDeclaration:
		name := ""
		count := decl.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := decl.NamedChild(i)
			if child != nil && child.KindId() == kindIDPropertyElement {
				name = normalizedVariableName(childByFieldID(child, fieldIDName), doc.Content)
				break
			}
		}
		return decl, name
	}
	for cur := decl; cur != nil; cur = cur.Parent() {
		switch cur.KindId() {
		case kindIDPropertyDeclaration, kindIDPropertyPromotionParameter:
			return cur, normalizedVariableName(childByFieldID(cur, fieldIDName), doc.Content)
		}
	}
	return decl, ""
}

// enclosingConstructorDeclaration returns the enclosing __construct method of
// a promoted property parameter, if any.
func enclosingConstructorDeclaration(decl *treesitter.Node, doc *Document) *treesitter.Node {
	for cur := decl.Parent(); cur != nil; cur = cur.Parent() {
		if cur.KindId() != kindIDMethodDeclaration {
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
// a class. Promoted constructor parameters also see the template parameters of
// their enclosing constructor's docblock, since their declared type inherits
// the constructor @param contract.
func templateNamesFor(decl *treesitter.Node, doc *Document) map[string]bool {
	return templateNamesForWithComment(decl, doc, precedingDocComment(decl, doc))
}

// templateNamesForWithComment is templateNamesFor with the declaration's own
// preceding doc comment already resolved, so callers that inspect that same
// comment do not re-walk the previous sibling.
func templateNamesForWithComment(decl *treesitter.Node, doc *Document, ownComment string) map[string]bool {
	names := make(map[string]bool)
	add := func(comment string) {
		for _, param := range ExtractTemplateParams(comment) {
			names[param.Name] = true
		}
	}
	add(ownComment)
	if decl != nil && decl.KindId() == kindIDPropertyPromotionParameter {
		if ctor := enclosingConstructorDeclaration(decl, doc); ctor != nil {
			add(precedingDocComment(ctor, doc))
		}
	}
	if classDecl := enclosingClassLikeDeclaration(decl); classDecl != nil {
		add(precedingDocComment(classDecl, doc))
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// signatureParamTypes encodes a declaration's formal parameters as
// "$name=Type;...". Native hints win; PHPDoc @param types fill the rest.
func signatureParamTypes(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string) string {
	return signatureParamTypesCached(decl, doc, ns, selfClass, newExtractionMetaCache(doc))
}

func signatureParamTypesCached(decl *treesitter.Node, doc *Document, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache) string {
	if decl == nil {
		return ""
	}
	params := childByFieldID(decl, fieldIDParameters)
	if params == nil {
		count := decl.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := decl.NamedChild(i)
			if ch != nil && ch.KindId() == kindIDFormalParameters {
				params = ch
				break
			}
		}
	}
	if params == nil {
		return ""
	}

	comment := cache.commentFor(decl)
	templates := cache.templatesFor(decl, doc, comment)
	docParams := phpDocParamTypesCached(comment, ns, selfClass, templates, cache)

	var parts []string
	count := params.NamedChildCount()
	for i := uint(0); i < count; i++ {
		p := params.NamedChild(i)
		switch p.KindId() {
		case kindIDSimpleParameter, kindIDPropertyPromotionParameter, kindIDVariadicParameter:
		default:
			continue
		}
		name := normalizedVariableName(childByFieldID(p, fieldIDName), doc.Content)
		if name == "" {
			continue
		}

		var typ Type
		if typeNode := childByFieldID(p, fieldIDType); typeNode != nil {
			typ = ParseTypeExpr(nodeText(typeNode, doc.Content), ns, selfClass)
		}
		if docType := docParams[name]; !docType.IsUnknown() && (typ.IsUnknown() || typeReferencesTemplate(docType, templates)) {
			typ = docType
		}
		if defaultNode := childByFieldID(p, fieldIDDefaultValue); defaultNode != nil && typ.IsUnknown() {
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
	return phpDocParamTypesCached(comment, ns, selfClass, templates, nil)
}

func phpDocParamTypesCached(comment string, ns *NamespaceInfo, selfClass string, templates map[string]bool, cache *extractionMetaCache) map[string]Type {
	if strings.TrimSpace(comment) == "" {
		return nil
	}
	out := make(map[string]Type)
	data, spans := cache.tagsFor(comment)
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
// parameter name (including "$") and type. Shape and type acceptance come from
// the canonical phpDocParseTagValue owner shared with ranges, edits, and
// usages; metadata resolves the accepted syntax tree.
func parsePhpDocParamTagValue(value string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (string, Type, bool) {
	result, ok := phpDocParseTagValue("@param", value, false)
	if !ok || !result.HasType || result.Formal == "" {
		return "", Type{}, false
	}
	typ, _ := phpDocResolveTypeNode(result.Type, ns, selfClass, templates)
	if typ.IsUnknown() {
		return "", Type{}, false
	}
	return result.Formal, typ, true
}

// parsePhpDocVarTagValue parses a @var/@property tag value into its type and
// optional variable name (including "$"). Shape and type acceptance come from
// the canonical phpDocParseTagValue owner shared with ranges, edits, and
// usages; metadata resolves the accepted syntax tree.
func parsePhpDocVarTagValue(value string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, string, bool) {
	result, ok := phpDocParseTagValue("@var", value, false)
	if !ok || !result.HasType {
		return Type{}, "", false
	}
	typ, _ := phpDocResolveTypeNode(result.Type, ns, selfClass, templates)
	if typ.IsUnknown() {
		return Type{}, "", false
	}
	return typ, result.Formal, true
}

// phpDocDeclaredType extracts the @var type relevant to one property. A
// variable-named @var applies only to that property; an unnamed @var applies
// to the whole property declaration.
func phpDocDeclaredType(comment, propName string, templates map[string]bool, ns *NamespaceInfo, selfClass string) Type {
	return phpDocDeclaredTypeCached(comment, propName, templates, ns, selfClass, nil)
}

func phpDocDeclaredTypeCached(comment, propName string, templates map[string]bool, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache) Type {
	if strings.TrimSpace(comment) == "" {
		return Type{}
	}
	named := make(map[string]Type)
	var unnamed Type
	data, spans := cache.tagsFor(comment)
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
	return phpDocClassPropertyTypeCached(comment, propName, templates, ns, selfClass, nil)
}

func phpDocClassPropertyTypeCached(comment, propName string, templates map[string]bool, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache) Type {
	if strings.TrimSpace(comment) == "" || propName == "" {
		return Type{}
	}
	named := make(map[string]Type)
	data, spans := cache.tagsFor(comment)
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

// enclosingClassLikeDeclaration returns the nearest enclosing class-like
// declaration node of n, excluding n itself.
func enclosingClassLikeDeclaration(n *treesitter.Node) *treesitter.Node {
	if n == nil {
		return nil
	}
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		switch cur.KindId() {
		case kindIDClassDeclaration, kindIDInterfaceDeclaration, kindIDTraitDeclaration, kindIDEnumDeclaration:
			return cur
		}
	}
	return nil
}

// enclosingAncestorByKindID returns the nearest ancestor of n (excluding n)
// whose numeric node kind matches kindID.
func enclosingAncestorByKindID(n *treesitter.Node, kindID uint16) *treesitter.Node {
	if n == nil {
		return nil
	}
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		if cur.KindId() == kindID {
			return cur
		}
	}
	return nil
}

// enclosingPropertyDeclaration returns the owning property_declaration or
// property_promotion_parameter node. A variable_name start node is returned
// unchanged, matching the historical property-declaration shortcut so callers
// can still distinguish multiple properties on one line.
func enclosingPropertyDeclaration(n *treesitter.Node) *treesitter.Node {
	if n == nil {
		return nil
	}
	if n.KindId() == kindIDVariableName {
		return n
	}
	for cur := n.Parent(); cur != nil; cur = cur.Parent() {
		switch cur.KindId() {
		case kindIDPropertyDeclaration, kindIDPropertyPromotionParameter:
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
		if prev.KindId() != kindIDComment {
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
	return phpDocUnionTypeCached(comment, templates, ns, selfClass, nil, tags...)
}

func phpDocUnionTypeCached(comment string, templates map[string]bool, ns *NamespaceInfo, selfClass string, cache *extractionMetaCache, tags ...string) Type {
	if strings.TrimSpace(comment) == "" {
		return Type{}
	}
	allowed := make(map[string]bool, len(tags))
	for _, tag := range tags {
		allowed[tag] = true
	}
	var out Type
	data, spans := cache.tagsFor(comment)
	for _, span := range spans {
		if !allowed[span.Name] {
			continue
		}
		v := string(data[span.ValueStart:span.ValueEnd])
		if v == "" {
			continue
		}
		result, ok := phpDocParseTagValue(span.Name, v, false)
		if !ok || !result.HasType {
			continue
		}
		typ, _ := phpDocResolveTypeNode(result.Type, ns, selfClass, templates)
		out = unionTypes(out, typ)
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
