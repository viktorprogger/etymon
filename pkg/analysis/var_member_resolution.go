package analysis

import (
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

func (r *localResolver) recordMethodCall(n *treesitter.Node) {
	obj := childByFieldID(n, fieldIDObject)
	nameNode := childByFieldID(n, fieldIDName)
	if obj == nil || nameNode == nil {
		return
	}

	method := nodeText(nameNode, r.doc.Content)
	position := uint32(nameNode.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
	isThis := obj.KindId() == kindIDVariableName && nodeText(obj, r.doc.Content) == "$this"

	receiver := r.exprType(obj)
	classes := receiver.TopLevelClassNames()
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
	// bind the usage to an arbitrary one of them. A union whose candidates all
	// declare the same member spelling and share one candidate ancestor can
	// collapse to that ancestor declaration.
	matches = dedupeFold(matches)
	if len(matches) > 1 && receiverAllowsAncestorCollapse(receiver) {
		if collapsed, ok := r.collapseAncestorMethodMatch(matches); ok {
			matches = []string{collapsed}
		}
	}
	if len(matches) == 1 {
		r.fixes[position] = matches[0]
	} else if isThis {
		// A bound `$this` whose member cannot be resolved through the local
		// class or the inheritance/trait lookup must not keep the provisional
		// enclosing-class owner; degrade to the bare member name.
		r.fixes[position] = method
	}
}

// receiverAllowsAncestorCollapse reports whether a receiver union is eligible
// for ancestor collapse. An empty/unknown conjunct or member, or a builtin
// member that is object-capable or ambiguous (for example `scalar` or `object`),
// leaves open a non-class branch, so the class candidates must not be collapsed
// onto one ancestor declaration. `null` and non-object value builtins such as
// `string` cannot be the runtime receiver class branch and stay eligible.
func receiverAllowsAncestorCollapse(receiver Type) bool {
	if receiver.IsUnknown() {
		return false
	}
	for _, conjunct := range receiver.Union {
		if len(conjunct.Members) == 0 {
			return false
		}
		for _, member := range conjunct.Members {
			if member.Name == "" {
				return false
			}
			if member.Builtin && receiverBlocksAncestorCollapseBuiltin(member.Name) {
				return false
			}
		}
	}
	return true
}

// receiverBlocksAncestorCollapseBuiltin reports whether a builtin member name is
// object-capable or ambiguous enough to be the runtime receiver branch, in which
// case ancestor collapse of the class candidates would be unsound.
func receiverBlocksAncestorCollapseBuiltin(name string) bool {
	switch {
	case strings.EqualFold(name, "scalar"),
		strings.EqualFold(name, "mixed"),
		strings.EqualFold(name, "object"),
		strings.EqualFold(name, "callable"),
		strings.EqualFold(name, "iterable"):
		return true
	default:
		return false
	}
}

// collapseAncestorMethodMatch resolves a union of method candidates to one
// declaration when every candidate shares the same declared member spelling
// (case-insensitive) and one candidate owner is an ancestor of every other
// candidate owner. Sibling, unrelated, differently-spelled or unverifiable
// candidates are left unresolved.
func (r *localResolver) collapseAncestorMethodMatch(matches []string) (string, bool) {
	if len(matches) < 2 || r.resolution == nil {
		return "", false
	}
	type candidate struct {
		match    string
		owner    string
		declared string
	}
	cands := make([]candidate, 0, len(matches))
	for _, match := range matches {
		idx := strings.LastIndex(match, "::")
		if idx <= 0 || idx+2 >= len(match) {
			return "", false
		}
		owner := normalizeLookupSymbol(match[:idx])
		declared := match[idx+2:]
		if owner == "" || declared == "" {
			return "", false
		}
		cands = append(cands, candidate{match: match, owner: owner, declared: declared})
	}
	for _, c := range cands[1:] {
		if !strings.EqualFold(c.declared, cands[0].declared) {
			return "", false
		}
	}
	ancestry := make([]map[string]bool, len(cands))
	for i, c := range cands {
		names := r.ancestorNames(c.owner)
		if len(names) == 0 {
			return "", false
		}
		set := make(map[string]bool, len(names)+1)
		set[strings.ToLower(c.owner)] = true
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			r.recordDep(name)
			set[strings.ToLower(normalizeLookupSymbol(name))] = true
		}
		ancestry[i] = set
	}
	for i, root := range cands {
		rootKey := strings.ToLower(root.owner)
		coversAll := true
		for j := range cands {
			if i == j {
				continue
			}
			if !ancestry[j][rootKey] {
				coversAll = false
				break
			}
		}
		if coversAll {
			r.recordDep(root.owner)
			return root.match, true
		}
	}
	return "", false
}

func (r *localResolver) recordScopedCall(n *treesitter.Node) {
	scope := childByFieldID(n, fieldIDScope)
	nameNode := childByFieldID(n, fieldIDName)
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
		r.fixes[uint32(nameNode.StartByte())] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) recordScopedPropertyAccess(n *treesitter.Node) {
	scope := childByFieldID(n, fieldIDScope)
	propNode := childByFieldID(n, fieldIDName)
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
		r.fixes[uint32(propNode.StartByte())] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) recordPropertyAccess(n *treesitter.Node) {
	obj := childByFieldID(n, fieldIDObject)
	nameNode := childByFieldID(n, fieldIDName)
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
		r.fixes[uint32(nameNode.StartByte())] = matches[0] //nolint:gosec // tree-sitter positions are non-negative
	}
}

func (r *localResolver) memberCallType(n *treesitter.Node) Type {
	obj := childByFieldID(n, fieldIDObject)
	nameNode := childByFieldID(n, fieldIDName)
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
				classTemplates := r.templateParamsOf(sig.Class)
				methodTemplates := r.templateParamsOf(sig.Class + "::" + method)
				if len(methodTemplates) == 0 {
					methodTemplates = sig.Params
				}
				callTemplates := append(append(TemplateParams{}, classTemplates...), methodTemplates...)
				bindings = mergeMethodCallTemplateBindings(bindings, methodTemplates, bindCallTemplates(callTemplates, r.paramTypesOf(sig.Class+"::"+method), args))
				bindings = fillTemplateFallbacks(bindings, methodTemplates, classTemplates)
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
					classTemplates := r.templateParamsOf(source)
					callTemplates := append(append(TemplateParams{}, classTemplates...), methodTemplates...)
					bindings = mergeMethodCallTemplateBindings(bindings, methodTemplates, bindCallTemplates(callTemplates, r.paramTypesOf(source+"::"+method), args))
					bindings = fillTemplateFallbacks(bindings, methodTemplates, classTemplates)
					if !strings.EqualFold(source, owner) {
						if sourceType, ok := r.methodReturn(source, method); ok {
							typ = sourceType
						}
					}
				} else {
					bindings = r.seedUnknownTemplateParams(bindings, named.Name+"::"+method, named.Name)
				}
				out = unionTypes(out, typ.Substitute(bindings))
			}
		}
	}
	return out
}

func (r *localResolver) memberAccessType(n *treesitter.Node) Type {
	obj := childByFieldID(n, fieldIDObject)
	nameNode := childByFieldID(n, fieldIDName)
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
				bindings = r.seedUnknownTemplateParams(bindings, owner, named.Name)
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

// fillTemplateFallbacks fills absent or unknown template bindings from the
// declared bounds of the supplied template parameter lists, highest precedence
// first. A non-empty bound seeds the binding; an unbounded template is seeded
// as unknown so unresolved template names never survive substitution as
// literal class identifiers. Concrete bindings are never overridden, and a
// name declared by a higher-precedence list shadows lower-precedence bounds.
func fillTemplateFallbacks(bindings TemplateBindings, declarations ...TemplateParams) TemplateBindings {
	var out TemplateBindings
	if len(bindings) > 0 {
		out = make(TemplateBindings, len(bindings))
		for name, value := range bindings {
			out[name] = value
		}
	}
	seen := make(map[string]bool)
	for _, params := range declarations {
		for _, param := range params {
			if param.Name == "" || seen[param.Name] {
				continue
			}
			seen[param.Name] = true
			if old, ok := out[param.Name]; ok && !old.IsUnknown() {
				continue
			}
			if out == nil {
				out = make(TemplateBindings)
			}
			if !param.Bound.IsUnknown() {
				out[param.Name] = param.Bound
			} else {
				out[param.Name] = Type{}
			}
		}
	}
	return out
}

// seedUnknownTemplateParams seeds every declared template parameter of the
// supplied symbols (highest precedence first) with its declared bound when
// present, or unknown otherwise.
func (r *localResolver) seedUnknownTemplateParams(bindings TemplateBindings, symbols ...string) TemplateBindings {
	declarations := make([]TemplateParams, 0, len(symbols))
	for _, symbol := range symbols {
		if strings.TrimSpace(symbol) == "" {
			continue
		}
		declarations = append(declarations, r.templateParamsOf(symbol))
	}
	return fillTemplateFallbacks(bindings, declarations...)
}

func (r *localResolver) scopedCallType(n *treesitter.Node) Type {
	scope := childByFieldID(n, fieldIDScope)
	nameNode := childByFieldID(n, fieldIDName)
	if scope == nil || nameNode == nil {
		return Type{}
	}
	class := r.scopeClass(scope)
	if class == "" {
		return Type{}
	}
	method := nodeText(nameNode, r.doc.Content)
	args := r.callArguments(argumentsNode(n))
	if sig, ok := r.methods[strings.ToLower(class+"::"+method)]; ok {
		classTemplates := r.templateParamsOf(sig.Class)
		methodTemplates := r.templateParamsOf(sig.Class + "::" + method)
		if len(methodTemplates) == 0 {
			methodTemplates = sig.Params
		}
		callTemplates := append(append(TemplateParams{}, classTemplates...), methodTemplates...)
		bindings := bindCallTemplates(callTemplates, r.paramTypesOf(sig.Class+"::"+method), args)
		bindings = fillTemplateFallbacks(bindings, methodTemplates, classTemplates)
		return r.resolveMarkers(sig.Return.Substitute(bindings), sig.Class)
	}
	if typ, ok := r.methodReturn(class, method); ok {
		owner, _ := r.methodOwner(class, method)
		source := owner
		if source == "" {
			source = class
		}
		classTemplates := r.templateParamsOf(source)
		methodTemplates := r.templateParamsOf(source + "::" + method)
		callTemplates := append(append(TemplateParams{}, classTemplates...), methodTemplates...)
		bindings := bindCallTemplates(callTemplates, r.paramTypesOf(source+"::"+method), args)
		bindings = fillTemplateFallbacks(bindings, methodTemplates, classTemplates)
		return typ.Substitute(bindings)
	}
	return Type{}
}

func (r *localResolver) scopedPropertyType(n *treesitter.Node) Type {
	scope := childByFieldID(n, fieldIDScope)
	propNode := childByFieldID(n, fieldIDName)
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
	if scope.KindId() == kindIDVariableName {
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
	if scope.KindId() == kindIDRelativeScope {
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
