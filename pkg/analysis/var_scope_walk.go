package analysis

import treesitter "github.com/tree-sitter/go-tree-sitter"

func (r *localResolver) walk(n *treesitter.Node) {
	if n == nil {
		return
	}

	if isScopeKind(n.Kind()) {
		r.walkFunction(n)
		return
	}

	switch n.Kind() {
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
	if n.Kind() == "arrow_function" {
		for k, v := range outerEnv {
			env[k] = v
		}
	}

	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "anonymous_function_use_clause":
			for _, name := range closureUseVariableNames(ch, r.doc.Content) {
				env[name] = outerEnv[name]
			}
		case "formal_parameters":
			r.bindParams(ch, env)
		}
	}

	switch thisBindingFor(n, r.class != "") {
	case thisUnbound:
		delete(env, "$this")
	case thisInherited:
		// A closure inherits $this from the scope where it is created, if any.
		if this, ok := outerEnv["$this"]; ok {
			env["$this"] = this
		}
	case thisFromClass:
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
		name := normalizedVariableName(p.ChildByFieldName("name"), r.doc.Content)
		if name == "" {
			continue
		}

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
	merged := cloneEnv(entry)

	if body := n.ChildByFieldName("body"); body != nil {
		r.walk(body)
	}
	mergeEnvInto(merged, r.env)

	// Every elseif/else branch starts from the pre-if environment: the
	// preceding branches are alternatives, not predecessors.
	for i := uint(0); i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Kind() {
		case "else_if_clause":
			r.env = cloneEnv(entry)
			if cond := ch.ChildByFieldName("condition"); cond != nil {
				r.walk(cond)
			}
			if body := ch.ChildByFieldName("body"); body != nil {
				r.walk(body)
			}
			mergeEnvInto(merged, r.env)
		case "else_clause":
			r.env = cloneEnv(entry)
			r.walk(ch)
			mergeEnvInto(merged, r.env)
		}
	}

	r.env = merged
}

// mergeEnvInto unions src into dst, keeping every possible type per variable.
func mergeEnvInto(dst, src ScopeTypes) {
	for k, v := range src {
		dst[k] = unionTypes(dst[k], v)
	}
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
