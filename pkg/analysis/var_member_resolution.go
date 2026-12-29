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

	method := nodeText(nameNode, r.doc.Content)
	position := uint32(nameNode.Range().StartByte) //nolint:gosec // tree-sitter positions are non-negative
	isThis := obj.Kind() == "variable_name" && nodeText(obj, r.doc.Content) == "$this"

	classes := r.exprType(obj).TopLevelClassNames()
	if len(classes) == 0 {
		if isThis {
			// An unbound `$this` must never retain the extractor's provisional
			// EnclosingClass::member owner; leave the member bare.
			r.fixes[position] = method
		}
		return
	}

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
		r.fixes[position] = matches[0]
	} else if isThis {
		// A bound `$this` whose member cannot be resolved through the local
		// class or the inheritance/trait lookup must not keep the provisional
		// enclosing-class owner; degrade to the bare member name.
		r.fixes[position] = method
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
	if _, owner, ok := r.localProperty(class, prop); ok {
		matches = append(matches, owner+"::$"+prop)
	} else if r.hasProperty(class, prop) {
		owner := r.propertyOwner(class, prop)
		if owner == "" {
			owner = class
		}
		matches = append(matches, owner+"::$"+prop)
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
		if _, owner, ok := r.localProperty(class, prop); ok {
			matches = append(matches, owner+"::$"+prop)
			continue
		}
		if r.hasProperty(class, prop) {
			owner := r.propertyOwner(class, prop)
			if owner == "" {
				owner = class
			}
			matches = append(matches, owner+"::$"+prop)
			continue
		}
		// A trait method may read a property declared by its consuming class
		// or composed outer trait. Resolve through the unique property owner
		// of the trait's transitive consumers when they agree.
		if owner := r.traitPropertyOwner(class, prop); owner != "" {
			matches = append(matches, owner+"::$"+prop)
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
			args := r.callArguments(argumentsNode(n))
			if sig, ok := r.methods[strings.ToLower(named.Name+"::"+method)]; ok {
				bindings := r.ownerScopedReceiverBindings(named.Name, named.Args, sig.Class)
				callTemplates := append(append(TemplateParams{}, r.templateParamsOf(sig.Class)...), sig.Params...)
				methodTemplates := r.templateParamsOf(sig.Class + "::" + method)
				if len(methodTemplates) == 0 {
					methodTemplates = sig.Params
				}
				bindings = mergeMethodCallTemplateBindings(bindings, methodTemplates, bindCallTemplates(callTemplates, r.paramTypesOf(sig.Class+"::"+method), args))
				out = unionTypes(out, r.resolveMarkers(sig.Return.Substitute(bindings), sig.Class))
				continue
			}
			if typ, ok := r.methodReturn(named.Name, method); ok {
				bindings := r.ownerScopedReceiverBindings(named.Name, named.Args, "")
				if owner, _ := r.methodOwner(named.Name, method); owner != "" {
					// The generic signature may live on an ancestor declaration; an
					// implementation often repeats only the native hint. Only adopt it
					// when the concrete return type carries no useful information,
					// never to override a concrete return.
					source := owner
					if genericPlaceholder(typ) {
						source = r.genericCallSource(named.Name, method, owner)
					}
					bindings = r.ownerScopedReceiverBindings(named.Name, named.Args, source)
					methodTemplates := r.templateParamsOf(source + "::" + method)
					callTemplates := append(append(TemplateParams{}, r.templateParamsOf(source)...), methodTemplates...)
					bindings = mergeMethodCallTemplateBindings(bindings, methodTemplates, bindCallTemplates(callTemplates, r.paramTypesOf(source+"::"+method), args))
					if !strings.EqualFold(source, owner) {
						if sourceType, ok := r.methodReturn(source, method); ok {
							typ = sourceType
						}
					}
				} else {
					bindings = r.seedUnknownTemplateParams(bindings, named.Name, named.Name+"::"+method)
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
			if typ, owner, ok := r.localProperty(named.Name, prop); ok {
				bindings := r.ownerScopedReceiverBindings(named.Name, named.Args, owner)
				bindings = r.seedUnknownTemplateParams(bindings, owner)
				out = unionTypes(out, r.resolveMarkers(typ.Substitute(bindings), owner))
				continue
			}
			if typ, ok := r.propertyType(named.Name, prop); ok {
				owner := r.propertyOwner(named.Name, prop)
				bindings := r.ownerScopedReceiverBindings(named.Name, named.Args, owner)
				bindings = r.seedUnknownTemplateParams(bindings, named.Name, owner)
				out = unionTypes(out, typ.Substitute(bindings))
				continue
			}
			if owner := r.traitPropertyOwner(named.Name, prop); owner != "" {
				if typ, ok := r.propertyType(owner, prop); ok {
					bindings := r.ownerScopedReceiverBindings(named.Name, named.Args, owner)
					bindings = r.seedUnknownTemplateParams(bindings, owner)
					out = unionTypes(out, typ.Substitute(bindings))
				}
			}
		}
	}
	return out
}

// ownerScopedReceiverBindings returns the receiver template bindings that
// belong to the declaration owner whose type is being substituted. Receiver
// bindings are keyed by template parameter name, so they may only be applied
// to the receiver class's own parameters; parameters of an ancestor must come
// solely from @extends/@implements propagation, never from an identically
// named child parameter. An unknown owner keeps the receiver bindings so
// unresolved ownership preserves the previous best-effort behavior.
func (r *localResolver) ownerScopedReceiverBindings(receiver string, args []Type, owner string) TemplateBindings {
	receiver = strings.TrimSpace(receiver)
	owner = strings.TrimSpace(owner)
	if receiver == "" {
		return nil
	}
	if owner == "" {
		// Unknown ownership cannot safely reuse receiver template bindings.
		return nil
	}
	if strings.EqualFold(receiver, owner) {
		return r.receiverBindings(receiver, args)
	}
	return r.ancestorBindings(receiver, args, owner)
}

// seedUnknownTemplateParams makes every declared template parameter of the
// supplied declarations explicitly unknown unless already bound, so unresolved
// template names never survive substitution as literal class identifiers.
func (r *localResolver) seedUnknownTemplateParams(bindings TemplateBindings, classes ...string) TemplateBindings {
	var out TemplateBindings
	for name, value := range bindings {
		if out == nil {
			out = make(TemplateBindings, len(bindings))
		}
		out[name] = value
	}
	for _, class := range classes {
		if strings.TrimSpace(class) == "" {
			continue
		}
		for _, param := range r.templateParamsOf(class) {
			if param.Name == "" {
				continue
			}
			if _, ok := out[param.Name]; ok {
				continue
			}
			if out == nil {
				out = make(TemplateBindings)
			}
			out[param.Name] = Type{}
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
	typ, _, _ := r.localProperty(class, strings.TrimPrefix(nodeText(propNode, r.doc.Content), "$"))
	return typ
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
	if class, ok := r.relativeScopeClassName(text); ok {
		return class
	}
	if scope.Kind() == "relative_scope" {
		return ""
	}
	return r.resolveClassNameRef(text)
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
