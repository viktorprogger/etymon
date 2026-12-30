package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

func (r *localResolver) exprType(n *treesitter.Node) Type {
	if n == nil {
		return Type{}
	}
	nodeID := n.Id()
	enclosing := r.envScanDepth
	r.envScanDepth = enclosing + 1
	if entry, ok := r.exprCache[nodeID]; ok && entry.envEpoch == r.envEpoch && entry.scopeEpoch == r.scopeEpoch && r.envDepsUnchanged(entry.envDeps) {
		// A cache hit still reports the environment values it depends on so an
		// enclosing evaluation records the same dependencies it would have
		// collected by re-evaluating this subtree.
		if enclosing > 0 && len(entry.envDeps) > 0 {
			r.envDepScan = append(r.envDepScan, entry.envDeps...)
		}
		r.envScanDepth = enclosing
		return entry.typ
	}
	scanStart := len(r.envDepScan)
	typ := r.exprTypeUncached(n)
	var ownDeps []exprEnvDep
	if deps := r.envDepScan[scanStart:]; len(deps) > 0 {
		ownDeps = make([]exprEnvDep, len(deps))
		copy(ownDeps, deps)
		if enclosing == 0 {
			r.envDepScan = r.envDepScan[:0]
		}
	}
	if r.exprCache == nil {
		r.exprCache = make(map[uintptr]exprCacheEntry)
	}
	r.exprCache[nodeID] = exprCacheEntry{envEpoch: r.envEpoch, scopeEpoch: r.scopeEpoch, typ: typ, envDeps: ownDeps}
	r.envScanDepth = enclosing
	return typ
}

// envType reads one variable from the resolver environment and records it as a
// dependency of the expression currently being evaluated.
func (r *localResolver) envType(name string) Type {
	typ := r.env[name]
	r.envDepScan = append(r.envDepScan, exprEnvDep{name: name, typ: typ})
	return typ
}

// envDepsUnchanged reports whether every environment value a memoized
// expression type was derived from still holds its recorded type.
func (r *localResolver) envDepsUnchanged(deps []exprEnvDep) bool {
	for i := range deps {
		if !exprTypesEqual(r.env[deps[i].name], deps[i].typ) {
			return false
		}
	}
	return true
}

// exprTypesEqual reports whether two types are structurally identical, so a
// memoized environment dependency is validated without rendering strings.
func exprTypesEqual(a, b Type) bool {
	if len(a.Union) != len(b.Union) {
		return false
	}
	for i := range a.Union {
		if len(a.Union[i].Members) != len(b.Union[i].Members) {
			return false
		}
		for j := range a.Union[i].Members {
			if !exprNamedTypesEqual(a.Union[i].Members[j], b.Union[i].Members[j]) {
				return false
			}
		}
	}
	return true
}

func exprNamedTypesEqual(a, b NamedType) bool {
	if a.Name != b.Name || a.Builtin != b.Builtin || len(a.Args) != len(b.Args) {
		return false
	}
	for i := range a.Args {
		if !exprTypesEqual(a.Args[i], b.Args[i]) {
			return false
		}
	}
	return true
}

func (r *localResolver) exprTypeUncached(n *treesitter.Node) Type {
	switch n.KindId() {
	case kindIDVariableName:
		return r.envType(nodeText(n, r.doc.Content))
	case kindIDParenthesizedExpression:
		if n.NamedChildCount() == 1 {
			return r.exprType(n.NamedChild(0))
		}
		return Type{}
	case kindIDObjectCreationExpression:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			ch := n.NamedChild(i)
			switch ch.KindId() {
			case kindIDName, kindIDQualifiedName, kindIDRelativeName, kindIDRelativeScope:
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
			case kindIDAnonymousClass:
				return Type{}
			case kindIDVariableName:
				if target, ok := classStringTarget(r.exprType(ch)); ok {
					r.recordDep(normalizeLookupSymbol(target))
					return namedClassType(normalizeLookupSymbol(target))
				}
			}
		}
		return Type{}
	case kindIDMemberCallExpression, kindIDNullsafeMemberCallExpression:
		return r.memberCallType(n)
	case kindIDSubscriptExpression:
		if n.NamedChildCount() == 0 {
			return Type{}
		}
		return r.elementType(r.exprType(n.NamedChild(0)))
	case kindIDMemberAccessExpression, kindIDNullsafeMemberAccessExpression:
		return r.memberAccessType(n)
	case kindIDScopedCallExpression:
		return r.scopedCallType(n)
	case kindIDScopedPropertyAccessExpression:
		return r.scopedPropertyType(n)
	case kindIDArrowFunction, kindIDAnonymousFunction:
		return r.functionLiteralType(n)
	case kindIDFunctionCallExpression:
		nameNode := childByFieldID(n, fieldIDFunction)
		if nameNode == nil {
			return Type{}
		}
		if nameNode.KindId() == kindIDVariableName {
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
	case kindIDCloneExpression:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			if ch := n.NamedChild(i); ch.Kind() != "clone" {
				return r.exprType(ch)
			}
		}
		return Type{}
	case kindIDConditionalExpression:
		body := childByFieldID(n, fieldIDBody)
		if body == nil {
			body = childByFieldID(n, fieldIDConsequence)
		}
		return unionTypes(r.exprType(body), r.exprType(childByFieldID(n, fieldIDAlternative)))
	case kindIDMatchExpression:
		var out Type
		var collect func(n *treesitter.Node)
		collect = func(n *treesitter.Node) {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				ch := n.NamedChild(i)
				switch ch.KindId() {
				case kindIDMatchConditionalExpression, kindIDMatchDefaultExpression:
					if body := childByFieldID(ch, fieldIDReturnExpression); body != nil {
						out = unionTypes(out, r.exprType(body))
					}
				case kindIDMatchBlock:
					collect(ch)
				}
			}
		}
		collect(n)
		return out
	case kindIDAssignmentExpression:
		return r.exprType(childByFieldID(n, fieldIDRight))
	case kindIDClassConstantAccessExpression:
		// Named children are the scope and the constant. The scope can be a
		// class name, a relative scope (self/static/parent) or an expression
		// such as $obj.
		scope := n.NamedChild(0)
		isClassConstant := false
		count := n.NamedChildCount()
		for i := uint(1); i < count; i++ {
			if ch := n.NamedChild(i); ch != nil && strings.EqualFold(nodeText(ch, r.doc.Content), "class") {
				isClassConstant = true
			}
		}
		var classes []string
		if scope != nil {
			switch scope.KindId() {
			case kindIDName, kindIDQualifiedName, kindIDRelativeName, kindIDRelativeScope:
				if class := r.scopeClassName(scope); class != "" {
					classes = append(classes, class)
				}
			case kindIDVariableName:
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
	if n.KindId() == kindIDRelativeScope {
		return ""
	}
	return r.resolveClassNameRef(raw)
}

func (r *localResolver) scopeClassName(n *treesitter.Node) string {
	raw := nodeText(n, r.doc.Content)
	if class, ok := r.relativeScopeClassName(raw); ok {
		return normalizeLookupSymbol(class)
	}
	if n.KindId() == kindIDRelativeScope {
		return ""
	}
	return r.resolveClassNameRef(raw)
}

// functionLiteralType encodes the inferred return type of an arrow function
// or closure as callable<Return> so a variable holding it can be invoked.
func (r *localResolver) functionLiteralType(n *treesitter.Node) Type {
	oldEnv := r.env
	env := cloneEnv(oldEnv)
	childCount := n.NamedChildCount()
	for i := uint(0); i < childCount; i++ {
		params := n.NamedChild(i)
		if params == nil || params.KindId() != kindIDFormalParameters {
			continue
		}
		paramCount := params.NamedChildCount()
		for j := uint(0); j < paramCount; j++ {
			p := params.NamedChild(j)
			if p == nil {
				continue
			}
			switch p.KindId() {
			case kindIDSimpleParameter, kindIDVariadicParameter:
				if name := normalizedVariableName(childByFieldID(p, fieldIDName), r.doc.Content); name != "" {
					delete(env, name)
				}
			}
		}
	}
	r.env = env
	r.envEpoch++
	defer func() {
		r.env = oldEnv
		r.envEpoch++
	}()

	var ret Type
	switch n.KindId() {
	case kindIDArrowFunction:
		if body := childByFieldID(n, fieldIDBody); body != nil {
			ret = r.exprType(body)
		}
	case kindIDAnonymousFunction:
		body := childByFieldID(n, fieldIDBody)
		if body == nil {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				if ch := n.NamedChild(i); ch != nil && ch.KindId() == kindIDCompoundStatement {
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
				switch cur.KindId() {
				case kindIDArrowFunction, kindIDAnonymousFunction, kindIDFunctionDefinition, kindIDMethodDeclaration, kindIDClassDeclaration:
					return
				case kindIDReturnStatement:
					count := cur.NamedChildCount()
					for i := uint(0); i < count; i++ {
						if ch := cur.NamedChild(i); ch != nil {
							ret = unionTypes(ret, r.exprType(ch))
						}
					}
					return
				}
				count := cur.NamedChildCount()
				for i := uint(0); i < count; i++ {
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
