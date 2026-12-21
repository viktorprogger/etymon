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
