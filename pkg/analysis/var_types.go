package analysis

import (
	"sort"
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// TypeLookup resolves declarations that may live in other files. Implementations
// are expected to be backed by the current index snapshot and to follow PHP name
// semantics (class/method names case-insensitive, properties case-sensitive).
type TypeLookup interface {
	MethodReturnType(class, member string) (Type, bool)
	PropertyType(class, property string) (Type, bool)
	FunctionReturnType(function string) (Type, bool)
	HasMethod(class, member string) bool
	HasProperty(class, property string) bool
}

// parentLookup is an optional extension used to resolve `parent::` and the
// `parent` type marker. It is kept separate so simple lookups stay small.
type parentLookup interface {
	ParentClass(class string) (string, bool)
}

// memberOwnerLookup is an optional extension that reports which class actually
// declares a member, so usages point at the definition rather than the receiver.
// ancestorLookup is an optional extension used to decide whether a generic
// class is Traversable.
type ancestorLookup interface {
	Ancestors(class string) ([]string, bool)
}

// templateParamsLookup is an optional extension exposing declared template
// parameters for a class or function/method symbol.
type templateParamsLookup interface {
	TemplateParamsOf(symbolName string) TemplateParams
}

// templateArgsLookup is an optional extension exposing @extends/@implements
// parent types of a class-like symbol.
type templateArgsLookup interface {
	TemplateArgsOf(symbolName string) string
}

// paramTypesLookup is an optional extension exposing a symbol's encoded
// formal parameter types.
type paramTypesLookup interface {
	ParamTypesOf(symbolName string) string
}

type memberOwnerLookup interface {
	MethodOwner(class, member string) (owner, declared string, ok bool)
	PropertyOwner(class, property string) (string, bool)
}

type lookupResult struct {
	typ    Type
	name   string
	member string
	ok     bool
}

// ScopeTypes maps variable names (with "$") to their inferred type.
type ScopeTypes map[string]Type

type methodSignature struct {
	Class      string
	Method     string
	Return     Type
	Params     TemplateParams
	ParamTypes string
}

type functionSignature struct {
	Name       string
	Return     Type
	Params     TemplateParams
	ParamTypes string
}

type localResolver struct {
	doc        *Document
	ns         *NamespaceInfo
	env        ScopeTypes
	class      string
	methods    map[string]methodSignature   // lowercase "class::method"
	properties map[string]Type              // exact "class::$prop"
	functions  map[string]functionSignature // lowercase name
	fixes      map[uint32]string            // usage start byte -> resolved name
	lookup     TypeLookup
	cache      map[string]lookupResult
	deps       map[string]struct{}
	// classTemplates holds template declarations from the current document;
	// templateCache memoizes lookups for the rest.
	classTemplates    map[string]TemplateParams
	classTemplateArgs map[string]string
	templateCache     map[string]TemplateParams
	templateArgsCache map[string]string
	paramCache        map[string][]CallParam
}

// ResolveLocalUsageTypes rewrites usage symbol names that can be resolved from
// local scope information (parameters, properties, new, @var, $this, local
// assignments). Unresolvable usages are returned unchanged.
//
// Only member calls whose receiver resolves to exactly one class and whose
// member is declared in the same document are rewritten; cross-file
// validation is a later stage.
func ResolveLocalUsageTypes(doc *Document, symbols []Symbol) []Symbol {
	return ResolveUsageTypes(doc, symbols, nil)
}

// ResolveUsageTypes resolves usage receivers from local scope first and then
// from lookup when a declaration is not in the current document. Unresolved or
// ambiguous usages keep their existing name.
func ResolveUsageTypes(doc *Document, symbols []Symbol, lookup TypeLookup) []Symbol {
	return ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, nil)
}

// ResolveUsageTypesWithNamespaceInfo is ResolveUsageTypes with an explicitly
// supplied namespace/alias context. The info is treated as read-only; a nil
// value falls back to the document's own context. This lets Pass 2 reuse the
// immutable NamespaceInfo captured during Pass 1 without rescanning the tree.
func ResolveUsageTypesWithNamespaceInfo(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) []Symbol {
	_, out := resolveUsageTypesWithNamespace(doc, symbols, lookup, nsInfo)
	return out
}

// resolveUsageTypes runs one resolution pass and returns the resolver state
// together with the rewritten symbols, so callers can inspect inferred types
// and collected dependencies.
func resolveUsageTypes(doc *Document, symbols []Symbol, lookup TypeLookup) (*localResolver, []Symbol) {
	return resolveUsageTypesWithNamespace(doc, symbols, lookup, nil)
}

func resolveUsageTypesWithNamespace(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) (*localResolver, []Symbol) {
	if doc == nil || doc.Tree == nil {
		return nil, symbols
	}
	if nsInfo == nil {
		nsInfo = buildNamespaceInfoFromDoc(doc)
	}

	r := &localResolver{
		doc:               doc,
		ns:                nsInfo,
		env:               ScopeTypes{},
		methods:           make(map[string]methodSignature),
		properties:        make(map[string]Type),
		functions:         make(map[string]functionSignature),
		fixes:             make(map[uint32]string),
		lookup:            lookup,
		cache:             make(map[string]lookupResult),
		deps:              make(map[string]struct{}),
		classTemplates:    make(map[string]TemplateParams),
		classTemplateArgs: make(map[string]string),
		templateCache:     make(map[string]TemplateParams),
		templateArgsCache: make(map[string]string),
		paramCache:        make(map[string][]CallParam),
	}

	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindMethod:
			if s.ParentName != "" {
				key := strings.ToLower(s.ParentName + "::" + shortMemberName(s.Name))
				r.methods[key] = methodSignature{Class: s.ParentName, Method: shortMemberName(s.Name), Return: s.ReturnType, Params: s.TemplateParams, ParamTypes: s.ParamTypes}
			}
		case SymbolKindProperty:
			if s.ParentName != "" {
				r.properties[s.ParentName+"::"+strings.TrimPrefix(shortMemberName(s.Name), "$")] = s.DeclaredType
			}
		case SymbolKindFunction:
			r.functions[strings.ToLower(s.Name)] = functionSignature{Name: s.Name, Return: s.ReturnType, Params: s.TemplateParams, ParamTypes: s.ParamTypes}
		case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
			if len(s.TemplateParams) > 0 {
				r.classTemplates[strings.ToLower(s.Name)] = s.TemplateParams
			}
			if s.TemplateArgs != "" {
				r.classTemplateArgs[strings.ToLower(s.Name)] = s.TemplateArgs
			}
		}
	}

	r.walk(doc.Tree.RootNode())
	for _, typ := range r.env {
		r.recordType(typ)
	}

	if len(r.fixes) == 0 {
		return r, symbols
	}

	out := make([]Symbol, len(symbols))
	copy(out, symbols)
	for i := range out {
		if out[i].Kind != SymbolKindUsage {
			continue
		}
		if name, ok := r.fixes[out[i].Range.StartByte]; ok && name != "" {
			out[i].Name = name
		}
	}
	return r, out
}

func shortMemberName(name string) string {
	if i := strings.LastIndex(name, "::"); i >= 0 {
		return name[i+2:]
	}
	return name
}

func (r *localResolver) walk(n *treesitter.Node) {
	if n == nil {
		return
	}

	switch n.Kind() {
	case "function_definition", "method_declaration",
		"anonymous_function_creation_expression", "arrow_function":
		r.walkFunction(n)
		return
	case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
		old := r.class
		r.class = declaredClassName(n, r.doc, r.ns)
		r.walkChildren(n)
		r.class = old
		return
	case "assignment_expression":
		r.walkAssignment(n, false)
		return
	case "augmented_assignment_expression":
		r.walkAssignment(n, true)
		return
	case "if_statement":
		r.walkIf(n)
		return
	case "while_statement", "for_statement", "do_statement", "foreach_statement":
		r.walkLoop(n)
		return
	case "switch_statement", "match_expression":
		r.walkSwitch(n)
		return
	case "try_statement":
		r.walkTry(n)
		return
	case "member_call_expression", "nullsafe_member_call_expression":
		r.recordMethodCall(n)
	case "member_access_expression", "nullsafe_member_access_expression":
		r.recordPropertyAccess(n)
	case "scoped_call_expression":
		r.recordScopedCall(n)
	case "scoped_property_access_expression":
		r.recordScopedPropertyAccess(n)
	}

	r.walkChildren(n)
}

func (r *localResolver) walkChildren(n *treesitter.Node) {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		r.walk(n.NamedChild(i))
	}
}

func declaredClassName(n *treesitter.Node, doc *Document, ns *NamespaceInfo) string {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		return ""
	}
	return resolveQualifiedName(nodeText(nameNode, doc.Content), ns)
}

func (r *localResolver) walkFunction(n *treesitter.Node) {
	outerEnv := r.env
	outerClass := r.class

	env := ScopeTypes{}
	isStaticClosure := false
	if n.Kind() == "arrow_function" {
		for k, v := range outerEnv {
			env[k] = v
		}
	}

	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "use_clause":
			for j := uint(0); j < ch.NamedChildCount(); j++ {
				v := ch.NamedChild(j)
				if v.Kind() == "variable_name" {
					name := nodeText(v, r.doc.Content)
					env[name] = outerEnv[name]
				}
			}
		case "formal_parameters":
			r.bindParams(ch, env)
		case "static_modifier", "static":
			isStaticClosure = true
		}
	}

	if r.class != "" && !isStaticClosure {
		env["$this"] = namedClassType(r.class)
	}

	r.env = env
	if n.Kind() == "arrow_function" {
		if body := n.ChildByFieldName("body"); body != nil {
			r.walk(body)
		}
	} else {
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Kind() == "compound_statement" {
				r.walk(ch)
			}
		}
	}
	r.env = outerEnv
	r.class = outerClass
}

func (r *localResolver) bindParams(params *treesitter.Node, env ScopeTypes) {
	for i := uint(0); i < params.NamedChildCount(); i++ {
		p := params.NamedChild(i)
		switch p.Kind() {
		case "simple_parameter", "property_promotion_parameter", "variadic_parameter":
		default:
			continue
		}
		nameNode := p.ChildByFieldName("name")
		if nameNode == nil {
			continue
		}
		name := nodeText(nameNode, r.doc.Content)

		var typ Type
		if typeNode := p.ChildByFieldName("type"); typeNode != nil {
			typ = ParseTypeExpr(nodeText(typeNode, r.doc.Content), r.ns, r.class)
		}
		if defaultNode := p.ChildByFieldName("default_value"); defaultNode != nil {
			if typ.IsUnknown() {
				typ = r.exprType(defaultNode)
			} else {
				typ = unionTypes(typ, r.exprType(defaultNode))
			}
		}
		env[name] = typ
	}
}

func (r *localResolver) walkAssignment(n *treesitter.Node, augmented bool) {
	left := n.ChildByFieldName("left")
	right := n.ChildByFieldName("right")

	if right != nil {
		r.walk(right)
	}

	value := Type{}
	if right != nil {
		value = r.exprType(right)
	}

	if left != nil && left.Kind() == "variable_name" {
		name := nodeText(left, r.doc.Content)
		if augmented {
			r.env[name] = unionTypes(r.env[name], value)
		} else {
			r.env[name] = value
		}
	} else if left != nil {
		r.walk(left)
	}
}

func (r *localResolver) walkIf(n *treesitter.Node) {
	if cond := n.ChildByFieldName("condition"); cond != nil {
		r.walk(cond)
	}

	entry := cloneEnv(r.env)
	if body := n.ChildByFieldName("body"); body != nil {
		r.walk(body)
	}
	thenEnv := r.env

	r.env = cloneEnv(entry)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if ch.Kind() == "else_clause" {
			r.walk(ch)
		}
	}
	elseEnv := r.env

	r.env = mergeBranchEnvs(entry, thenEnv, elseEnv)
}

func (r *localResolver) walkLoop(n *treesitter.Node) {
	entry := cloneEnv(r.env)

	if n.Kind() == "foreach_statement" {
		var collection *treesitter.Node
		var keyNode, valueNode *treesitter.Node
		body := loopBody(n)
		seenAs := false
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if (body != nil && ch.Id() == body.Id()) || ch.Kind() == "colon_block" {
				continue
			}
			if ch.Kind() == "pair" {
				seenAs = true
				if ch.NamedChildCount() >= 2 {
					keyNode = ch.NamedChild(0)
					valueNode = ch.NamedChild(1)
				}
				continue
			}
			if !seenAs {
				collection = ch
				seenAs = true
				continue
			}
			valueNode = ch
		}

		collectionType := Type{}
		if collection != nil {
			collectionType = r.exprType(collection)
		}
		if keyNode != nil {
			r.bindPattern(keyNode, r.keyType(collectionType))
		}
		if valueNode != nil {
			r.bindPattern(valueNode, r.elementType(collectionType))
		}
	}

	if body := loopBody(n); body != nil {
		r.walk(body)
	}
	r.walkChildrenExceptBody(n)

	r.env = mergeBranchEnvs(entry, r.env, nil)
}

// loopBody returns the body statement of a loop, falling back to the last
// named child because the PHP grammar does not expose a body field for
// foreach.
func loopBody(n *treesitter.Node) *treesitter.Node {
	if body := n.ChildByFieldName("body"); body != nil {
		return body
	}
	if n.NamedChildCount() == 0 {
		return nil
	}
	return n.NamedChild(n.NamedChildCount() - 1)
}

func (r *localResolver) walkChildrenExceptBody(n *treesitter.Node) {
	body := loopBody(n)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if body != nil && ch.Id() == body.Id() {
			continue
		}
		r.walk(ch)
	}
}

func (r *localResolver) walkSwitch(n *treesitter.Node) {
	entry := cloneEnv(r.env)

	if cond := n.ChildByFieldName("condition"); cond != nil {
		r.walk(cond)
	}

	results := []ScopeTypes{}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "case_statement", "default_statement", "match_arm", "match_default",
			"match_conditional_expression", "match_default_expression":
			r.env = cloneEnv(entry)
			r.walk(ch)
			results = append(results, r.env)
		case "match_block":
			for j := uint(0); j < ch.NamedChildCount(); j++ {
				arm := ch.NamedChild(j)
				r.env = cloneEnv(entry)
				r.walk(arm)
				results = append(results, r.env)
			}
		}
	}

	r.env = entry
	for _, res := range results {
		r.env = mergeBranchEnvs(r.env, res, r.env)
	}
}

func (r *localResolver) walkTry(n *treesitter.Node) {
	entry := cloneEnv(r.env)

	results := []ScopeTypes{}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "compound_statement", "catch_clause", "finally_clause":
			r.env = cloneEnv(entry)
			if ch.Kind() == "catch_clause" {
				for j := uint(0); j < ch.NamedChildCount(); j++ {
					cc := ch.NamedChild(j)
					if cc.Kind() == "variable_name" {
						r.env[nodeText(cc, r.doc.Content)] = Type{}
					}
				}
			}
			r.walk(ch)
			results = append(results, r.env)
		}
	}

	r.env = entry
	for _, res := range results {
		r.env = mergeBranchEnvs(r.env, res, r.env)
	}
}

func (r *localResolver) recordMethodCall(n *treesitter.Node) {
	obj := n.ChildByFieldName("object")
	nameNode := n.ChildByFieldName("name")
	if obj == nil || nameNode == nil {
		return
	}

	classes := r.exprType(obj).TopLevelClassNames()
	if len(classes) == 0 {
		return
	}

	method := nodeText(nameNode, r.doc.Content)
	var matches []string
	for _, class := range classes {
		if sig, ok := r.methods[strings.ToLower(class+"::"+method)]; ok {
			matches = append(matches, sig.Class+"::"+sig.Method)
			continue
		}
		if r.hasMethod(class, method) {
			owner, declared := r.methodOwner(class, method)
			if owner == "" {
				owner = class
			}
			if declared == "" {
				declared = method
			}
			matches = append(matches, owner+"::"+declared)
		}
	}

	// Only a unique target is safe: two candidate branches would otherwise
	// bind the usage to an arbitrary one of them.
	matches = dedupeFold(matches)
	if len(matches) == 1 {
		r.fixes[uint32(nameNode.Range().StartByte)] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) recordScopedCall(n *treesitter.Node) {
	scope := n.ChildByFieldName("scope")
	nameNode := n.ChildByFieldName("name")
	if scope == nil || nameNode == nil {
		return
	}
	class := r.scopeClass(scope)
	if class == "" {
		return
	}

	method := nodeText(nameNode, r.doc.Content)
	var matches []string
	if sig, ok := r.methods[strings.ToLower(class+"::"+method)]; ok {
		matches = append(matches, sig.Class+"::"+sig.Method)
	} else if r.hasMethod(class, method) {
		owner, declared := r.methodOwner(class, method)
		if owner == "" {
			owner = class
		}
		if declared == "" {
			declared = method
		}
		matches = append(matches, owner+"::"+declared)
	}

	matches = dedupeFold(matches)
	if len(matches) == 1 {
		r.fixes[uint32(nameNode.Range().StartByte)] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) recordScopedPropertyAccess(n *treesitter.Node) {
	scope := n.ChildByFieldName("scope")
	propNode := n.ChildByFieldName("name")
	if scope == nil || propNode == nil {
		return
	}
	class := r.scopeClass(scope)
	if class == "" {
		return
	}

	prop := strings.TrimPrefix(nodeText(propNode, r.doc.Content), "$")
	var matches []string
	if _, ok := r.properties[class+"::"+prop]; ok {
		matches = append(matches, class+"::"+prop)
	} else if r.hasProperty(class, prop) {
		owner := r.propertyOwner(class, prop)
		if owner == "" {
			owner = class
		}
		matches = append(matches, owner+"::"+prop)
	}
	matches = dedupeExact(matches)
	if len(matches) == 1 {
		r.fixes[uint32(propNode.Range().StartByte)] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) recordPropertyAccess(n *treesitter.Node) {
	obj := n.ChildByFieldName("object")
	nameNode := n.ChildByFieldName("name")
	if obj == nil || nameNode == nil {
		return
	}

	prop := strings.TrimPrefix(nodeText(nameNode, r.doc.Content), "$")
	if prop == "" {
		return
	}

	var matches []string
	for _, class := range r.exprType(obj).TopLevelClassNames() {
		if _, ok := r.properties[class+"::"+prop]; ok {
			matches = append(matches, class+"::"+prop)
			continue
		}
		if r.hasProperty(class, prop) {
			owner := r.propertyOwner(class, prop)
			if owner == "" {
				owner = class
			}
			matches = append(matches, owner+"::"+prop)
		}
	}

	matches = dedupeExact(matches)
	if len(matches) == 1 {
		r.fixes[uint32(nameNode.Range().StartByte)] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) exprType(n *treesitter.Node) Type {
	if n == nil {
		return Type{}
	}

	switch n.Kind() {
	case "variable_name":
		return r.env[nodeText(n, r.doc.Content)]
	case "parenthesized_expression":
		if n.NamedChildCount() == 1 {
			return r.exprType(n.NamedChild(0))
		}
		return Type{}
	case "object_creation_expression":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			switch ch.Kind() {
			case "name", "qualified_name":
				class := resolveQualifiedName(nodeText(ch, r.doc.Content), r.ns)
				r.recordDep(class)
				args := r.callArguments(argumentsNode(n))
				constructorTemplates := append(append(TemplateParams{}, r.templateParamsOf(class)...), r.templateParamsOf(class+"::__construct")...)
				bindings := bindCallTemplates(constructorTemplates, r.paramTypesOf(class+"::__construct"), args)
				return r.genericClassType(class, bindings)
			case "anonymous_class":
				return Type{}
			case "variable_name":
				if target, ok := classStringTarget(r.exprType(ch)); ok {
					r.recordDep(target)
					return namedClassType(target)
				}
			}
		}
		return Type{}
	case "member_call_expression", "nullsafe_member_call_expression":
		return r.memberCallType(n)
	case "subscript_expression":
		if n.NamedChildCount() == 0 {
			return Type{}
		}
		return r.elementType(r.exprType(n.NamedChild(0)))
	case "member_access_expression", "nullsafe_member_access_expression":
		return r.memberAccessType(n)
	case "scoped_call_expression":
		return r.scopedCallType(n)
	case "scoped_property_access_expression":
		return r.scopedPropertyType(n)
	case "function_call_expression":
		nameNode := n.ChildByFieldName("function")
		if nameNode == nil {
			return Type{}
		}
		fnName := nodeText(nameNode, r.doc.Content)
		args := r.callArguments(argumentsNode(n))
		qualified := fnName
		if r.ns != nil && r.ns.Namespace != "" && !strings.Contains(qualified, "\\") {
			qualified = r.ns.Namespace + "\\" + fnName
		}
		candidates := []string{qualified}
		if qualified != fnName {
			// PHP falls back to the global function when the namespaced one is
			// not declared.
			candidates = append(candidates, fnName)
		}
		for _, candidate := range candidates {
			if sig, ok := r.functions[strings.ToLower(candidate)]; ok {
				bindings := bindCallTemplates(sig.Params, r.paramTypesOf(sig.Name), args)
				return r.resolveMarkers(sig.Return.Substitute(bindings), sig.Name)
			}
			if typ, ok := r.functionReturn(candidate); ok {
				bindings := bindCallTemplates(r.templateParamsOf(candidate), r.paramTypesOf(candidate), args)
				return typ.Substitute(bindings)
			}
		}
		return Type{}
	case "clone_expression":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if ch := n.NamedChild(i); ch.Kind() != "clone" {
				return r.exprType(ch)
			}
		}
		return Type{}
	case "conditional_expression":
		body := n.ChildByFieldName("body")
		if body == nil {
			body = n.ChildByFieldName("consequence")
		}
		return unionTypes(r.exprType(body), r.exprType(n.ChildByFieldName("alternative")))
	case "match_expression":
		var out Type
		var collect func(n *treesitter.Node)
		collect = func(n *treesitter.Node) {
			for i := uint(0); i < n.NamedChildCount(); i++ {
				ch := n.NamedChild(i)
				switch ch.Kind() {
				case "match_conditional_expression", "match_default_expression":
					if body := ch.ChildByFieldName("return_expression"); body != nil {
						out = unionTypes(out, r.exprType(body))
					}
				case "match_block":
					collect(ch)
				}
			}
		}
		collect(n)
		return out
	case "assignment_expression":
		return r.exprType(n.ChildByFieldName("right"))
	case "class_constant_access_expression":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Kind() == "name" || ch.Kind() == "qualified_name" {
				class := resolveQualifiedName(nodeText(ch, r.doc.Content), r.ns)
				r.recordDep(class)
				return namedClassType(class)
			}
		}
		return Type{}
	}

	return Type{}
}

func (r *localResolver) memberCallType(n *treesitter.Node) Type {
	obj := n.ChildByFieldName("object")
	nameNode := n.ChildByFieldName("name")
	if obj == nil || nameNode == nil {
		return Type{}
	}
	method := nodeText(nameNode, r.doc.Content)

	var out Type
	for _, conjunct := range r.exprType(obj).Union {
		for _, named := range conjunct.Members {
			if named.Builtin {
				continue
			}
			bindings := r.receiverBindings(named.Name, named.Args)
			args := r.callArguments(argumentsNode(n))
			if sig, ok := r.methods[strings.ToLower(named.Name+"::"+method)]; ok {
				bindings = mergeTemplateBindings(bindings, r.ancestorBindings(named.Name, named.Args, sig.Class))
				callTemplates := append(append(TemplateParams{}, r.templateParamsOf(sig.Class)...), sig.Params...)
				bindings = mergeTemplateBindings(bindings, bindCallTemplates(callTemplates, r.paramTypesOf(sig.Class+"::"+method), args))
				out = unionTypes(out, r.resolveMarkers(sig.Return.Substitute(bindings), sig.Class))
				continue
			}
			if typ, ok := r.methodReturn(named.Name, method); ok {
				if owner, _ := r.methodOwner(named.Name, method); owner != "" {
					bindings = mergeTemplateBindings(bindings, r.ancestorBindings(named.Name, named.Args, owner))
					callTemplates := append(append(TemplateParams{}, r.templateParamsOf(owner)...), r.templateParamsOf(owner+"::"+method)...)
					bindings = mergeTemplateBindings(bindings, bindCallTemplates(callTemplates, r.paramTypesOf(owner+"::"+method), args))
				}
				out = unionTypes(out, typ.Substitute(bindings))
			}
		}
	}
	return out
}

// receiverBindings maps a class's template parameters to the generic
// arguments of the receiver type.
func (r *localResolver) receiverBindings(class string, args []Type) TemplateBindings {
	params := r.templateParamsOf(class)
	if len(params) == 0 || len(args) == 0 {
		return nil
	}
	bindings := make(TemplateBindings, len(params))
	for i, param := range params {
		if i >= len(args) || args[i].IsUnknown() {
			continue
		}
		bindings[param.Name] = args[i]
	}
	return bindings
}

// genericClassType renders C with one argument per bound template parameter.
// If any parameter is unbound, it returns the plain class type.
func (r *localResolver) genericClassType(class string, bindings TemplateBindings) Type {
	params := r.templateParamsOf(class)
	if len(params) == 0 || len(bindings) == 0 {
		return namedClassType(class)
	}
	// Keep the bound prefix of the parameter list: a partially bound class still
	// lets receiverBindings map the leading arguments. An unbound parameter in
	// the middle cannot be represented positionally, so stop there.
	args := make([]Type, 0, len(params))
	for _, param := range params {
		bound, ok := bindings[param.Name]
		if !ok || bound.IsUnknown() {
			break
		}
		args = append(args, bound)
	}
	if len(args) == 0 {
		return namedClassType(class)
	}
	return Type{Union: []Conjunct{{Members: []NamedType{{Name: class, Args: args}}}}}
}

func (r *localResolver) templateParamsOf(symbolName string) TemplateParams {
	key := strings.ToLower(symbolName)
	if params, ok := r.templateCache[key]; ok {
		return params
	}
	var params TemplateParams
	if declared, ok := r.classTemplates[key]; ok {
		params = declared
	} else if r.lookup != nil {
		if tl, ok := r.lookup.(templateParamsLookup); ok {
			r.recordDep(symbolName)
			params = tl.TemplateParamsOf(symbolName)
		}
	}
	r.templateCache[key] = params
	return params
}

// templateArgsOf returns a class's canonical @extends/@implements parent types.
func (r *localResolver) templateArgsOf(symbolName string) string {
	key := strings.ToLower(symbolName)
	if text, ok := r.templateArgsCache[key]; ok {
		return text
	}
	text := r.classTemplateArgs[key]
	if text == "" && r.lookup != nil {
		if tl, ok := r.lookup.(templateArgsLookup); ok {
			r.recordDep(symbolName)
			text = tl.TemplateArgsOf(symbolName)
		}
	}
	r.templateArgsCache[key] = text
	return text
}

// paramTypesOf returns a symbol's decoded formal parameters.
func (r *localResolver) paramTypesOf(symbolName string) []CallParam {
	key := strings.ToLower(symbolName)
	if params, ok := r.paramCache[key]; ok {
		return params
	}
	var encoded string
	if idx := strings.Index(key, "::"); idx >= 0 {
		if sig, ok := r.methods[key]; ok {
			encoded = sig.ParamTypes
		}
	} else if sig, ok := r.functions[key]; ok {
		encoded = sig.ParamTypes
	}
	if encoded == "" && r.lookup != nil {
		if pl, ok := r.lookup.(paramTypesLookup); ok {
			r.recordDep(symbolName)
			encoded = pl.ParamTypesOf(symbolName)
		}
	}
	params := ParseCallParams(encoded)
	r.paramCache[key] = params
	return params
}

// callArg is one argument at a call site.
type callArg struct {
	Name string // named-argument name, without "$"
	Type Type
}

// callArguments reads argument expressions from an arguments node.
func (r *localResolver) callArguments(argsNode *treesitter.Node) []callArg {
	if argsNode == nil {
		return nil
	}
	var out []callArg
	for i := uint(0); i < argsNode.NamedChildCount(); i++ {
		arg := argsNode.NamedChild(i)
		if arg == nil || arg.Kind() != "argument" {
			continue
		}
		item := callArg{}
		var expr *treesitter.Node
		for j := uint(0); j < arg.NamedChildCount(); j++ {
			ch := arg.NamedChild(j)
			if ch == nil {
				continue
			}
			if ch.Kind() == "name" && item.Name == "" && j == 0 && arg.NamedChildCount() > 1 {
				item.Name = strings.TrimPrefix(nodeText(ch, r.doc.Content), "$")
				continue
			}
			expr = ch
		}
		if expr != nil {
			item.Type = r.exprType(expr)
			out = append(out, item)
		}
	}
	return out
}

func argumentsNode(n *treesitter.Node) *treesitter.Node {
	if n == nil {
		return nil
	}
	if args := n.ChildByFieldName("arguments"); args != nil {
		return args
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if ch := n.NamedChild(i); ch != nil && ch.Kind() == "arguments" {
			return ch
		}
	}
	return nil
}

// mergeTemplateBinding unions repeated bindings; an unknown branch makes the
// whole binding unknown.
func mergeTemplateBinding(bindings TemplateBindings, name string, typ Type) {
	if typ.IsUnknown() {
		bindings[name] = Type{}
		return
	}
	if old, ok := bindings[name]; ok {
		if old.IsUnknown() {
			return
		}
		bindings[name] = unionTypes(old, typ)
		return
	}
	bindings[name] = typ
}

// bindTemplateShape matches a declared parameter shape against an argument
// type and records template bindings. It never guesses: shapes it does not
// understand bind nothing.
func bindTemplateShape(param, arg Type, declared map[string]bool, bindings TemplateBindings, depth int) {
	if depth > MaxTemplateDepth || param.IsUnknown() || arg.IsUnknown() {
		return
	}
	if len(param.Union) != 1 || len(param.Union[0].Members) != 1 {
		return
	}
	pm := param.Union[0].Members[0]

	if !pm.Builtin && len(pm.Args) == 0 && declared[pm.Name] {
		mergeTemplateBinding(bindings, pm.Name, arg)
		return
	}

	if pm.Builtin {
		switch pm.Name {
		case "array", "list", "iterable":
			switch {
			case len(pm.Args) == 1:
				bindTemplateShape(pm.Args[0], arg.ElementType(), declared, bindings, depth+1)
				return
			case len(pm.Args) >= 2:
				bindTemplateShape(pm.Args[0], arg.KeyType(), declared, bindings, depth+1)
				bindTemplateShape(pm.Args[1], arg.ElementType(), declared, bindings, depth+1)
				return
			}
		}
	}

	for _, conjunct := range arg.Union {
		for _, am := range conjunct.Members {
			if !strings.EqualFold(am.Name, pm.Name) {
				continue
			}
			for i, parg := range pm.Args {
				if i < len(am.Args) {
					bindTemplateShape(parg, am.Args[i], declared, bindings, depth+1)
				}
			}
		}
	}
}

// bindCallTemplates binds method or function templates from call arguments.
func bindCallTemplates(templates TemplateParams, params []CallParam, args []callArg) TemplateBindings {
	if len(templates) == 0 || len(params) == 0 || len(args) == 0 {
		return nil
	}
	declared := make(map[string]bool, len(templates))
	for _, template := range templates {
		declared[template.Name] = true
	}

	bindings := TemplateBindings{}
	positional := 0
	for _, arg := range args {
		var param CallParam
		if arg.Name != "" {
			found := false
			for _, p := range params {
				if strings.EqualFold(strings.TrimPrefix(p.Name, "$"), arg.Name) {
					param = p
					found = true
					break
				}
			}
			if !found {
				continue
			}
		} else {
			if positional >= len(params) {
				break
			}
			param = params[positional]
			positional++
		}
		bindTemplateShape(param.Type, arg.Type, declared, bindings, 0)
	}
	if len(bindings) == 0 {
		return nil
	}
	return bindings
}

func bindingsKey(bindings TemplateBindings) string {
	keys := make([]string, 0, len(bindings))
	for k := range bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+bindings[k].String())
	}
	return strings.Join(parts, ",")
}

func mergeTemplateBindings(base, derived TemplateBindings) TemplateBindings {
	if len(derived) == 0 {
		return base
	}
	out := make(TemplateBindings, len(base)+len(derived))
	for k, v := range derived {
		out[k] = v
	}
	for k, v := range base {
		out[k] = v
	}
	return out
}

// ancestorBindings propagates receiver arguments through @extends/@implements
// declarations until owner is reached. Explicit receiver arguments win.
func (r *localResolver) ancestorBindings(class string, args []Type, owner string) TemplateBindings {
	owner = strings.ToLower(owner)
	if owner == "" {
		return nil
	}
	type frame struct {
		name     string
		bindings TemplateBindings
		depth    int
	}
	start := r.receiverBindings(class, args)
	queue := []frame{{name: class, bindings: start}}
	visited := make(map[string]bool)
	result := TemplateBindings{}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if f.depth > MaxTemplateDepth {
			continue
		}
		key := strings.ToLower(f.name) + "|" + bindingsKey(f.bindings)
		if visited[key] {
			continue
		}
		visited[key] = true
		if strings.ToLower(f.name) == owner {
			for k, v := range f.bindings {
				result[k] = v
			}
		}
		argsText := r.templateArgsOf(f.name)
		if argsText == "" {
			continue
		}
		for _, part := range strings.Split(argsText, ";") {
			typ := ParseCanonicalType(part).Substitute(f.bindings)
			for _, conjunct := range typ.Union {
				for _, named := range conjunct.Members {
					if named.Builtin || named.Name == "" {
						continue
					}
					bindings := make(TemplateBindings, len(f.bindings))
					for k, v := range f.bindings {
						bindings[k] = v
					}
					params := r.templateParamsOf(named.Name)
					for i, param := range params {
						if i < len(named.Args) && !named.Args[i].IsUnknown() {
							bindings[param.Name] = named.Args[i]
						}
					}
					queue = append(queue, frame{name: named.Name, bindings: bindings, depth: f.depth + 1})
				}
			}
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func (r *localResolver) memberAccessType(n *treesitter.Node) Type {
	obj := n.ChildByFieldName("object")
	nameNode := n.ChildByFieldName("name")
	if obj == nil || nameNode == nil {
		return Type{}
	}
	prop := strings.TrimPrefix(nodeText(nameNode, r.doc.Content), "$")

	var out Type
	for _, conjunct := range r.exprType(obj).Union {
		for _, named := range conjunct.Members {
			if named.Builtin {
				continue
			}
			bindings := r.receiverBindings(named.Name, named.Args)
			if typ, ok := r.properties[named.Name+"::"+prop]; ok {
				out = unionTypes(out, r.resolveMarkers(typ.Substitute(bindings), named.Name))
				continue
			}
			if typ, ok := r.propertyType(named.Name, prop); ok {
				if owner := r.propertyOwner(named.Name, prop); owner != "" {
					bindings = mergeTemplateBindings(bindings, r.ancestorBindings(named.Name, named.Args, owner))
				}
				out = unionTypes(out, typ.Substitute(bindings))
			}
		}
	}
	return out
}

func (r *localResolver) scopedCallType(n *treesitter.Node) Type {
	scope := n.ChildByFieldName("scope")
	nameNode := n.ChildByFieldName("name")
	if scope == nil || nameNode == nil {
		return Type{}
	}
	class := r.scopeClass(scope)
	if class == "" {
		return Type{}
	}
	method := nodeText(nameNode, r.doc.Content)
	if sig, ok := r.methods[strings.ToLower(class+"::"+method)]; ok {
		return r.resolveMarkers(sig.Return, sig.Class)
	}
	if typ, ok := r.methodReturn(class, method); ok {
		return typ
	}
	return Type{}
}

func (r *localResolver) scopedPropertyType(n *treesitter.Node) Type {
	scope := n.ChildByFieldName("scope")
	propNode := n.ChildByFieldName("name")
	if scope == nil || propNode == nil {
		return Type{}
	}
	class := r.scopeClass(scope)
	if class == "" {
		return Type{}
	}
	return r.properties[class+"::"+strings.TrimPrefix(nodeText(propNode, r.doc.Content), "$")]
}

func (r *localResolver) scopeClass(scope *treesitter.Node) string {
	if scope.Kind() == "variable_name" {
		if target, ok := classStringTarget(r.exprType(scope)); ok {
			r.recordDep(target)
			return target
		}
		return ""
	}
	text := nodeText(scope, r.doc.Content)
	switch text {
	case "self", "static":
		return r.class
	case "parent":
		return r.parentClass()
	}
	return resolveQualifiedName(text, r.ns)
}

func dedupeFold(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, name := range names {
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

func dedupeExact(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// recordDep remembers a name whose declarations can change this file's Pass 2
// result. Over-approximation is safe; missing a dependency is not.
func (r *localResolver) recordDep(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if r.deps == nil {
		r.deps = make(map[string]struct{})
	}
	r.deps[name] = struct{}{}
}

func (r *localResolver) recordType(t Type) {
	for _, name := range t.AllClassNames() {
		r.recordDep(name)
	}
}

func (r *localResolver) cached(key string, load func() lookupResult) lookupResult {
	if res, ok := r.cache[key]; ok {
		return res
	}
	res := load()
	r.cache[key] = res
	return res
}

func (r *localResolver) methodOwner(class, member string) (string, string) {
	if r.lookup == nil {
		return "", ""
	}
	r.recordDep(class)
	res := r.cached("mo|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		if ml, ok := r.lookup.(memberOwnerLookup); ok {
			if owner, declared, found := ml.MethodOwner(class, member); found {
				return lookupResult{name: owner, member: declared, ok: true}
			}
		}
		return lookupResult{}
	})
	return res.name, res.member
}

func (r *localResolver) propertyOwner(class, property string) string {
	if r.lookup == nil {
		return ""
	}
	r.recordDep(class)
	res := r.cached("po|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		if ml, ok := r.lookup.(memberOwnerLookup); ok {
			if owner, found := ml.PropertyOwner(class, property); found {
				return lookupResult{name: owner, ok: true}
			}
		}
		return lookupResult{}
	})
	return res.name
}

// bindPattern assigns typ to the variable names in a foreach target.
// Destructuring patterns bind unknown: element-wise destructuring is out of
// scope, but outer names must not leak into the body.
func (r *localResolver) bindPattern(n *treesitter.Node, typ Type) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "variable_name":
		r.env[nodeText(n, r.doc.Content)] = typ
	case "by_ref":
		if n.NamedChildCount() > 0 {
			r.bindPattern(n.NamedChild(0), typ)
		}
	case "list_literal":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			r.bindPattern(n.NamedChild(i), Type{})
		}
	}
}

// elementType interprets generic arguments of a container.
func (r *localResolver) elementType(t Type) Type {
	return t.ElementTypeWith(r.isTraversable)
}

// classStringTarget extracts T from class-string<T> when T is exactly one
// named class or interface. Unions and unknown arguments bind nothing.
func classStringTarget(t Type) (string, bool) {
	if len(t.Union) != 1 || len(t.Union[0].Members) != 1 {
		return "", false
	}
	m := t.Union[0].Members[0]
	if !m.Builtin || m.Name != "class-string" || len(m.Args) != 1 {
		return "", false
	}
	arg := m.Args[0]
	if len(arg.Union) != 1 || len(arg.Union[0].Members) != 1 {
		return "", false
	}
	target := arg.Union[0].Members[0]
	if target.Builtin || target.Name == "" || len(target.Args) != 0 {
		return "", false
	}
	return target.Name, true
}

// keyType interprets generic key arguments of a container.
func (r *localResolver) keyType(t Type) Type {
	return t.KeyType()
}

// isTraversable reports whether class reaches Traversable, Iterator, or
// IteratorAggregate through the indexed ancestor graph.
func (r *localResolver) isTraversable(class string) bool {
	if r.lookup == nil {
		return false
	}
	al, ok := r.lookup.(ancestorLookup)
	if !ok {
		return false
	}
	r.recordDep(class)
	return r.cached("tr|"+strings.ToLower(class), func() lookupResult {
		ancestors, ok := al.Ancestors(class)
		if !ok {
			return lookupResult{}
		}
		for _, ancestor := range ancestors {
			short := ancestor
			if idx := strings.LastIndex(short, "\\"); idx >= 0 {
				short = short[idx+1:]
			}
			switch strings.ToLower(short) {
			case "traversable", "iterator", "iteratoraggregate":
				return lookupResult{ok: true}
			}
		}
		return lookupResult{}
	}).ok
}

func (r *localResolver) hasMethod(class, member string) bool {
	if r.lookup == nil {
		return false
	}
	r.recordDep(class)
	return r.cached("hm|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		return lookupResult{ok: r.lookup.HasMethod(class, member)}
	}).ok
}

func (r *localResolver) hasProperty(class, property string) bool {
	if r.lookup == nil {
		return false
	}
	r.recordDep(class)
	return r.cached("hp|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		return lookupResult{ok: r.lookup.HasProperty(class, property)}
	}).ok
}

func (r *localResolver) methodReturn(class, member string) (Type, bool) {
	if r.lookup == nil {
		return Type{}, false
	}
	r.recordDep(class)
	res := r.cached("mr|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		typ, ok := r.lookup.MethodReturnType(class, member)
		return lookupResult{typ: typ, ok: ok}
	})
	if !res.ok {
		return Type{}, false
	}
	out := r.resolveMarkers(res.typ, class)
	r.recordType(out)
	return out, true
}

func (r *localResolver) propertyType(class, property string) (Type, bool) {
	if r.lookup == nil {
		return Type{}, false
	}
	r.recordDep(class)
	res := r.cached("pr|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		typ, ok := r.lookup.PropertyType(class, property)
		return lookupResult{typ: typ, ok: ok}
	})
	if !res.ok {
		return Type{}, false
	}
	out := r.resolveMarkers(res.typ, class)
	r.recordType(out)
	return out, true
}

func (r *localResolver) functionReturn(function string) (Type, bool) {
	if r.lookup == nil {
		return Type{}, false
	}
	r.recordDep(function)
	res := r.cached("fr|"+strings.ToLower(function), func() lookupResult {
		typ, ok := r.lookup.FunctionReturnType(function)
		return lookupResult{typ: typ, ok: ok}
	})
	if !res.ok {
		return Type{}, false
	}
	out := r.resolveMarkers(res.typ, "")
	r.recordType(out)
	return out, true
}

func (r *localResolver) parentClass() string {
	if r.class == "" || r.lookup == nil {
		return ""
	}
	if pl, ok := r.lookup.(parentLookup); ok {
		if parent, found := pl.ParentClass(r.class); found {
			r.recordDep(parent)
			return parent
		}
	}
	return ""
}

// resolveMarkers replaces self/static/parent markers relative to the class a
// declaration belongs to.
func (r *localResolver) resolveMarkers(t Type, owner string) Type {
	if t.IsUnknown() {
		return t
	}
	parent := ""
	parentLoaded := false
	out := Type{Union: make([]Conjunct, 0, len(t.Union))}
	for _, c := range t.Union {
		members := make([]NamedType, 0, len(c.Members))
		for _, m := range c.Members {
			switch m.Name {
			case "self", "static":
				if owner != "" {
					m.Name = owner
				}
			case "parent":
				if !parentLoaded {
					parentLoaded = true
					if owner != "" && r.lookup != nil {
						if pl, ok := r.lookup.(parentLookup); ok {
							parent, _ = pl.ParentClass(owner)
							r.recordDep(parent)
						}
					}
				}
				if parent != "" {
					m.Name = parent
				}
			}
			members = append(members, m)
		}
		out.Union = append(out.Union, Conjunct{Members: members})
	}
	return normalizeType(out)
}

func namedClassType(name string) Type {
	if name == "" {
		return Type{}
	}
	return Type{Union: []Conjunct{{Members: []NamedType{{Name: name}}}}}
}

func unionTypes(a, b Type) Type {
	if a.IsUnknown() {
		return b
	}
	if b.IsUnknown() {
		return a
	}
	out := Type{Union: make([]Conjunct, 0, len(a.Union)+len(b.Union))}
	out.Union = append(out.Union, a.Union...)
	out.Union = append(out.Union, b.Union...)
	return normalizeType(out)
}

func cloneEnv(env ScopeTypes) ScopeTypes {
	out := make(ScopeTypes, len(env))
	for k, v := range env {
		out[k] = v
	}
	return out
}

// mergeBranchEnvs unions the entry state with each branch result so a variable
// assigned in only one branch keeps every possible type.
func mergeBranchEnvs(entry, a, b ScopeTypes) ScopeTypes {
	out := cloneEnv(entry)
	for k, v := range a {
		out[k] = unionTypes(out[k], v)
	}
	for k, v := range b {
		out[k] = unionTypes(out[k], v)
	}
	return out
}
