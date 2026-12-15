package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// ScopeTypes maps variable names (with "$") to their inferred type.
type ScopeTypes map[string]Type

type methodSignature struct {
	Class  string
	Method string
	Return Type
}

type functionSignature struct {
	Name   string
	Return Type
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
}

// ResolveLocalUsageTypes rewrites usage symbol names that can be resolved from
// local scope information (parameters, properties, new, @var, $this, local
// assignments). Unresolvable usages are returned unchanged.
//
// Only member calls whose receiver resolves to exactly one class and whose
// member is declared in the same document are rewritten; cross-file
// validation is a later stage.
func ResolveLocalUsageTypes(doc *Document, symbols []Symbol) []Symbol {
	if doc == nil || doc.Tree == nil {
		return symbols
	}

	r := &localResolver{
		doc:        doc,
		ns:         buildNamespaceInfoFromDoc(doc),
		env:        ScopeTypes{},
		methods:    make(map[string]methodSignature),
		properties: make(map[string]Type),
		functions:  make(map[string]functionSignature),
		fixes:      make(map[uint32]string),
	}

	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindMethod:
			if s.ParentName != "" {
				key := strings.ToLower(s.ParentName + "::" + shortMemberName(s.Name))
				r.methods[key] = methodSignature{Class: s.ParentName, Method: shortMemberName(s.Name), Return: s.ReturnType}
			}
		case SymbolKindProperty:
			if s.ParentName != "" {
				r.properties[s.ParentName+"::"+strings.TrimPrefix(shortMemberName(s.Name), "$")] = s.DeclaredType
			}
		case SymbolKindFunction:
			r.functions[strings.ToLower(s.Name)] = functionSignature{Name: s.Name, Return: s.ReturnType}
		}
	}

	r.walk(doc.Tree.RootNode())

	if len(r.fixes) == 0 {
		return symbols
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
	return out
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
		// Element types are a later stage; bind loop variables to unknown so an
		// outer variable of the same name cannot leak into the body.
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Kind() == "variable_name" && ch != n.ChildByFieldName("collection") {
				r.env[nodeText(ch, r.doc.Content)] = Type{}
			}
		}
	}

	if body := n.ChildByFieldName("body"); body != nil {
		r.walk(body)
	}
	r.walkChildrenExceptBody(n)

	r.env = mergeBranchEnvs(entry, r.env, nil)
}

func (r *localResolver) walkChildrenExceptBody(n *treesitter.Node) {
	body := n.ChildByFieldName("body")
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if ch == body {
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
		case "case_statement", "default_statement", "match_arm", "match_default":
			r.env = cloneEnv(entry)
			r.walk(ch)
			results = append(results, r.env)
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
	if len(classes) != 1 {
		return
	}

	method := nodeText(nameNode, r.doc.Content)
	sig, ok := r.methods[strings.ToLower(classes[0]+"::"+method)]
	if !ok {
		return
	}
	r.fixes[uint32(nameNode.Range().StartByte)] = sig.Class + "::" + sig.Method //nolint:gosec // tree-sitter positions are non-negative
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
				return namedClassType(resolveQualifiedName(nodeText(ch, r.doc.Content), r.ns))
			case "anonymous_class":
				return Type{}
			}
		}
		return Type{}
	case "member_call_expression", "nullsafe_member_call_expression":
		return r.memberCallType(n)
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
		if sig, ok := r.functions[strings.ToLower(nodeText(nameNode, r.doc.Content))]; ok {
			return sig.Return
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
		return unionTypes(r.exprType(n.ChildByFieldName("consequence")), r.exprType(n.ChildByFieldName("alternative")))
	case "match_expression":
		var out Type
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Kind() == "match_arm" || ch.Kind() == "match_default" {
				if body := ch.ChildByFieldName("body"); body != nil {
					out = unionTypes(out, r.exprType(body))
				} else if ch.NamedChildCount() > 0 {
					out = unionTypes(out, r.exprType(ch.NamedChild(ch.NamedChildCount()-1)))
				}
			}
		}
		return out
	case "assignment_expression":
		return r.exprType(n.ChildByFieldName("right"))
	case "class_constant_access_expression":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Kind() == "name" || ch.Kind() == "qualified_name" {
				return namedClassType(resolveQualifiedName(nodeText(ch, r.doc.Content), r.ns))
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
	for _, class := range r.exprType(obj).TopLevelClassNames() {
		if sig, ok := r.methods[strings.ToLower(class+"::"+method)]; ok {
			out = unionTypes(out, sig.Return)
		}
	}
	return out
}

func (r *localResolver) memberAccessType(n *treesitter.Node) Type {
	obj := n.ChildByFieldName("object")
	nameNode := n.ChildByFieldName("name")
	if obj == nil || nameNode == nil {
		return Type{}
	}
	prop := strings.TrimPrefix(nodeText(nameNode, r.doc.Content), "$")

	var out Type
	for _, class := range r.exprType(obj).TopLevelClassNames() {
		if typ, ok := r.properties[class+"::"+prop]; ok {
			out = unionTypes(out, typ)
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
	if sig, ok := r.methods[strings.ToLower(class+"::"+nodeText(nameNode, r.doc.Content))]; ok {
		return sig.Return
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
	text := nodeText(scope, r.doc.Content)
	switch text {
	case "self", "static":
		return r.class
	case "parent":
		return "parent"
	}
	return resolveQualifiedName(text, r.ns)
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
