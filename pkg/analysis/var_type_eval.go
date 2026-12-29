package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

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
			case "name", "qualified_name", "relative_name", "relative_scope":
				class := r.objectCreationClassName(ch)
				if class == "" {
					return Type{}
				}
				r.recordDep(class)
				args := r.callArguments(argumentsNode(n))
				classTemplates := r.templateParamsOf(class)
				ctorTemplates := r.templateParamsOf(class + "::__construct")
				if len(ctorTemplates) == 0 {
					if sig, ok := r.methods[strings.ToLower(class+"::__construct")]; ok {
						ctorTemplates = sig.Params
					}
				}
				constructorTemplates := append(append(TemplateParams{}, classTemplates...), ctorTemplates...)
				bindings := bindCallTemplates(constructorTemplates, r.paramTypesOf(class+"::__construct"), args)
				bindings = fillTemplateFallbacks(bindings, ctorTemplates, classTemplates)
				return r.genericClassType(class, bindings)
			case "anonymous_class":
				return Type{}
			case "variable_name":
				if target, ok := classStringTarget(r.exprType(ch)); ok {
					r.recordDep(normalizeLookupSymbol(target))
					return namedClassType(normalizeLookupSymbol(target))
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
	case "arrow_function", "anonymous_function":
		return r.functionLiteralType(n)
	case "function_call_expression":
		nameNode := n.ChildByFieldName("function")
		if nameNode == nil {
			return Type{}
		}
		if nameNode.Kind() == "variable_name" {
			if ret, ok := callableReturnType(r.exprType(nameNode)); ok {
				return ret
			}
			return Type{}
		}
		fnName := nodeText(nameNode, r.doc.Content)
		args := r.callArguments(argumentsNode(n))
		candidates := r.functionCallCandidates(fnName)
		for _, candidate := range candidates {
			if sig, ok := r.functions[strings.ToLower(candidate)]; ok {
				bindings := bindCallTemplates(sig.Params, r.paramTypesOf(sig.Name), args)
				bindings = fillTemplateFallbacks(bindings, sig.Params)
				return r.resolveMarkers(sig.Return.Substitute(bindings), sig.Name)
			}
			if typ, ok := r.functionReturn(candidate); ok {
				templates := r.templateParamsOf(candidate)
				bindings := bindCallTemplates(templates, r.paramTypesOf(candidate), args)
				bindings = fillTemplateFallbacks(bindings, templates)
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
		// Named children are the scope and the constant. The scope can be a
		// class name, a relative scope (self/static/parent) or an expression
		// such as $obj.
		scope := n.NamedChild(0)
		isClassConstant := false
		for i := uint(1); i < n.NamedChildCount(); i++ {
			if ch := n.NamedChild(i); ch != nil && strings.EqualFold(nodeText(ch, r.doc.Content), "class") {
				isClassConstant = true
			}
		}
		var classes []string
		if scope != nil {
			switch scope.Kind() {
			case "name", "qualified_name", "relative_name", "relative_scope":
				if class := r.scopeClassName(scope); class != "" {
					classes = append(classes, class)
				}
			case "variable_name":
				typ := r.exprType(scope)
				if target, ok := classStringTarget(typ); ok {
					classes = append(classes, normalizeLookupSymbol(target))
				} else {
					for _, class := range typ.TopLevelClassNames() {
						classes = append(classes, normalizeLookupSymbol(class))
					}
				}
			}
		}
		var out Type
		for _, class := range classes {
			if class == "" {
				continue
			}
			r.recordDep(class)
			if isClassConstant {
				// Foo::class is class-string<Foo>, not Foo itself.
				out = unionTypes(out, classStringType(class))
			}
		}
		return out
	}

	return Type{}
}

// hasNonEmptyArray reports whether t carries a non-empty-array member.
func hasNonEmptyArray(t Type) bool {
	for _, conjunct := range t.Union {
		for _, m := range conjunct.Members {
			if m.Builtin && m.Name == "non-empty-array" {
				return true
			}
		}
	}
	return false
}

// elementType interprets generic arguments of a container, including builtin
// non-empty-array<T> and non-empty-array<K,T> which match array semantics.
func (r *localResolver) elementType(t Type) Type {
	if !hasNonEmptyArray(t) {
		return t.ElementTypeWith(r.isTraversable)
	}
	var out Type
	for _, conjunct := range t.Union {
		if len(conjunct.Members) != 1 {
			return Type{}
		}
		m := conjunct.Members[0]
		if m.Builtin && m.Name == "non-empty-array" {
			switch {
			case len(m.Args) == 1:
				out = unionTypes(out, m.Args[0])
			case len(m.Args) >= 2:
				out = unionTypes(out, m.Args[1])
			default:
				return Type{}
			}
			continue
		}
		elem := Type{Union: []Conjunct{conjunct}}.ElementTypeWith(r.isTraversable)
		if elem.IsUnknown() {
			return Type{}
		}
		out = unionTypes(out, elem)
	}
	return out
}

// classStringType is class-string<T> for one named class T.
func classStringType(class string) Type {
	return Type{Union: []Conjunct{{Members: []NamedType{{
		Name:    "class-string",
		Builtin: true,
		Args:    []Type{namedClassType(class)},
	}}}}}
}

// genericPlaceholder reports whether t carries no useful member information:
// it is unknown or every member is a bare object/mixed.
func genericPlaceholder(t Type) bool {
	if t.IsUnknown() {
		return true
	}
	for _, conjunct := range t.Union {
		for _, m := range conjunct.Members {
			if !m.Builtin || len(m.Args) != 0 {
				return false
			}
			if m.Name != "object" && m.Name != "mixed" {
				return false
			}
		}
	}
	return true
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

// keyType interprets generic key arguments of a container, including builtin
// non-empty-array<T> (int keys) and non-empty-array<K,T>.
func (r *localResolver) keyType(t Type) Type {
	if !hasNonEmptyArray(t) {
		return t.KeyType()
	}
	intType := Type{Union: []Conjunct{{Members: []NamedType{{Name: "int", Builtin: true}}}}}
	var out Type
	for _, conjunct := range t.Union {
		if len(conjunct.Members) != 1 {
			return Type{}
		}
		m := conjunct.Members[0]
		if m.Builtin && m.Name == "non-empty-array" {
			switch {
			case len(m.Args) == 1:
				out = unionTypes(out, intType)
			case len(m.Args) >= 2:
				out = unionTypes(out, m.Args[0])
			default:
				return Type{}
			}
			continue
		}
		key := Type{Union: []Conjunct{conjunct}}.KeyType()
		if key.IsUnknown() {
			return Type{}
		}
		out = unionTypes(out, key)
	}
	return out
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

// currentNamespace returns the document namespace in canonical form without a
// leading backslash.
func (r *localResolver) currentNamespace() string {
	if r.ns == nil {
		return ""
	}
	return canonicalNamespaceText(r.ns.Namespace)
}

// namespaceAlias resolves a use-declaration alias. PHP symbol aliases are
// case-insensitive.
func (r *localResolver) namespaceAlias(name string) (string, bool) {
	if r.ns == nil || name == "" {
		return "", false
	}
	aliases := r.ns.ClassAliases
	// Preserve compatibility with legacy NamespaceInfo values that only set
	// Aliases.
	if aliases == nil {
		aliases = r.ns.Aliases
	}
	if target, ok := aliases[name]; ok && strings.TrimSpace(target) != "" {
		return canonicalNamespaceText(target), true
	}
	for alias, target := range aliases {
		if strings.EqualFold(alias, name) && strings.TrimSpace(target) != "" {
			return canonicalNamespaceText(target), true
		}
	}
	return "", false
}

// resolveClassNameRef resolves a class-like name written in an expression.
// Absolute names drop their leading backslash, namespace-relative names
// expand against the current namespace, and relative qualified names use an
// alias for their first segment when one exists.
func (r *localResolver) resolveClassNameRef(raw string) string {
	stripped := stripNamespaceTrivia(raw)
	if stripped == "" {
		return ""
	}
	absolute := strings.HasPrefix(stripped, "\\")
	name := strings.TrimLeft(strings.TrimPrefix(stripped, "\\"), "\\")
	if name == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(name), "namespace\\") {
		rest := name[len("namespace\\"):]
		if ns := r.currentNamespace(); ns != "" {
			return ns + "\\" + rest
		}
		return rest
	}
	if absolute {
		return name
	}
	first := name
	suffix := ""
	if idx := strings.Index(name, "\\"); idx >= 0 {
		first = name[:idx]
		suffix = name[idx:]
	}
	if alias, ok := r.namespaceAlias(first); ok {
		return alias + suffix
	}
	if ns := r.currentNamespace(); ns != "" {
		return ns + "\\" + name
	}
	return name
}

// functionAlias resolves a `use function` import alias case-insensitively, as
// PHP symbol aliases are case-insensitive. Class/const imports never enter the
// function alias table.
func (r *localResolver) functionAlias(name string) (string, bool) {
	if r.ns == nil || name == "" || r.ns.FunctionAliases == nil {
		return "", false
	}
	if target, ok := r.ns.FunctionAliases[name]; ok && strings.TrimSpace(target) != "" {
		return canonicalNamespaceText(target), true
	}
	for alias, target := range r.ns.FunctionAliases {
		if strings.EqualFold(alias, name) && strings.TrimSpace(target) != "" {
			return canonicalNamespaceText(target), true
		}
	}
	return "", false
}

// FunctionCallCandidates returns ordered fully-qualified candidates for a
// function call. It is shared by extraction, dependency collection, and Pass 2.
func FunctionCallCandidates(info *NamespaceInfo, raw string) []string {
	r := &localResolver{ns: info}
	return r.functionCallCandidates(raw)
}

// functionCallCandidates returns the fully qualified candidates a function
// call may resolve to, in PHP lookup order. Only `use function` aliases apply;
// an unqualified name falls back to the global function after the current
// namespace. Qualified names and absolute names have a single candidate.
func (r *localResolver) functionCallCandidates(raw string) []string {
	stripped := stripNamespaceTrivia(raw)
	if stripped == "" {
		return nil
	}
	absolute := strings.HasPrefix(stripped, "\\")
	name := strings.TrimLeft(strings.TrimPrefix(stripped, "\\"), "\\")
	if name == "" {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(name), "namespace\\") {
		rest := name[len("namespace\\"):]
		if ns := r.currentNamespace(); ns != "" {
			return []string{ns + "\\" + rest}
		}
		return []string{rest}
	}
	if absolute {
		return []string{name}
	}
	if idx := strings.Index(name, "\\"); idx >= 0 {
		first := name[:idx]
		suffix := name[idx:]
		if alias, ok := r.namespaceAlias(first); ok {
			return []string{alias + suffix}
		}
		if ns := r.currentNamespace(); ns != "" {
			return []string{ns + "\\" + name}
		}
		return []string{name}
	}
	if alias, ok := r.functionAlias(name); ok {
		return []string{alias}
	}
	if ns := r.currentNamespace(); ns != "" {
		return []string{ns + "\\" + name, name}
	}
	return []string{name}
}

// relativeScopeClassName resolves self/static/parent keywords.
func (r *localResolver) relativeScopeClassName(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "self", "static":
		return r.class, true
	case "parent":
		return r.parentClass(), true
	}
	return "", false
}

func (r *localResolver) objectCreationClassName(n *treesitter.Node) string {
	raw := nodeText(n, r.doc.Content)
	if class, ok := r.relativeScopeClassName(raw); ok {
		return normalizeLookupSymbol(class)
	}
	if n.Kind() == "relative_scope" {
		return ""
	}
	return r.resolveClassNameRef(raw)
}

func (r *localResolver) scopeClassName(n *treesitter.Node) string {
	raw := nodeText(n, r.doc.Content)
	if class, ok := r.relativeScopeClassName(raw); ok {
		return normalizeLookupSymbol(class)
	}
	if n.Kind() == "relative_scope" {
		return ""
	}
	return r.resolveClassNameRef(raw)
}

// functionLiteralType encodes the inferred return type of an arrow function
// or closure as callable<Return> so a variable holding it can be invoked.
func (r *localResolver) functionLiteralType(n *treesitter.Node) Type {
	oldEnv := r.env
	env := cloneEnv(oldEnv)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		params := n.NamedChild(i)
		if params == nil || params.Kind() != "formal_parameters" {
			continue
		}
		for j := uint(0); j < params.NamedChildCount(); j++ {
			p := params.NamedChild(j)
			if p == nil {
				continue
			}
			switch p.Kind() {
			case "simple_parameter", "variadic_parameter":
				if name := normalizedVariableName(p.ChildByFieldName("name"), r.doc.Content); name != "" {
					delete(env, name)
				}
			}
		}
	}
	r.env = env
	defer func() { r.env = oldEnv }()

	var ret Type
	switch n.Kind() {
	case "arrow_function":
		if body := n.ChildByFieldName("body"); body != nil {
			ret = r.exprType(body)
		}
	case "anonymous_function":
		var body *treesitter.Node
		body = n.ChildByFieldName("body")
		if body == nil {
			for i := uint(0); i < n.NamedChildCount(); i++ {
				if ch := n.NamedChild(i); ch != nil && ch.Kind() == "compound_statement" {
					body = ch
					break
				}
			}
		}
		if body != nil {
			var collect func(*treesitter.Node)
			collect = func(cur *treesitter.Node) {
				if cur == nil {
					return
				}
				switch cur.Kind() {
				case "arrow_function", "anonymous_function", "function_definition", "method_declaration", "class_declaration":
					return
				case "return_statement":
					for i := uint(0); i < cur.NamedChildCount(); i++ {
						if ch := cur.NamedChild(i); ch != nil {
							ret = unionTypes(ret, r.exprType(ch))
						}
					}
					return
				}
				for i := uint(0); i < cur.NamedChildCount(); i++ {
					collect(cur.NamedChild(i))
				}
			}
			collect(body)
		}
	}
	member := NamedType{Name: "callable", Builtin: true}
	if !ret.IsUnknown() {
		member.Args = []Type{ret}
	}
	return Type{Union: []Conjunct{{Members: []NamedType{member}}}}
}

// callableReturnType extracts the return type encoded on a callable value.
func callableReturnType(t Type) (Type, bool) {
	var out Type
	found := false
	for _, conjunct := range t.Union {
		for _, member := range conjunct.Members {
			if !member.Builtin || member.Name != "callable" || len(member.Args) == 0 {
				continue
			}
			if member.Args[0].IsUnknown() {
				continue
			}
			out = unionTypes(out, member.Args[0])
			found = true
		}
	}
	return out, found
}
