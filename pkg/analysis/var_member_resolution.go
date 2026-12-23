package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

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
					// The generic signature may live on an ancestor declaration; an
					// implementation often repeats only the native hint. Only adopt it
					// when the concrete return type carries no useful information,
					// never to override a concrete return.
					source := owner
					if genericPlaceholder(typ) {
						source = r.genericCallSource(named.Name, method, owner)
					}
					bindings = mergeTemplateBindings(bindings, r.ancestorBindings(named.Name, named.Args, source))
					callTemplates := append(append(TemplateParams{}, r.templateParamsOf(source)...), r.templateParamsOf(source+"::"+method)...)
					bindings = mergeTemplateBindings(bindings, bindCallTemplates(callTemplates, r.paramTypesOf(source+"::"+method), args))
					if !strings.EqualFold(source, owner) {
						if sourceType, ok := r.methodReturn(source, method); ok {
							typ = sourceType
						}
					}
				}
				out = unionTypes(out, typ.Substitute(bindings))
			}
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
