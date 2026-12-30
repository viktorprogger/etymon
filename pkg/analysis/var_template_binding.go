package analysis

import (
	"sort"
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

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
	} else if r.resolution != nil {
		r.recordDep(symbolName)
		params = r.resolution.TemplateParamsOf(symbolName)
	}
	r.templateCache[key] = params
	return params
}

// templateArgsOf returns a class's decoded @extends/@implements parent types.
func (r *localResolver) templateArgsOf(symbolName string) TemplateArgs {
	key := strings.ToLower(symbolName)
	if args, ok := r.templateArgsCache[key]; ok {
		return args
	}
	args := r.classTemplateArgs[key]
	if len(args) == 0 && r.resolution != nil {
		r.recordDep(symbolName)
		args = r.resolution.TemplateArgsOf(symbolName)
	}
	r.templateArgsCache[key] = args
	return args
}

// paramTypesOf returns a symbol's decoded formal parameters.
func (r *localResolver) paramTypesOf(symbolName string) []CallParam {
	key := strings.ToLower(symbolName)
	if params, ok := r.paramCache[key]; ok {
		return params
	}
	var params []CallParam
	encoded := ""
	if idx := strings.Index(key, "::"); idx >= 0 {
		if sig, ok := r.methods[key]; ok {
			encoded = sig.ParamTypes
		}
	} else if sig, ok := r.functions[key]; ok {
		encoded = sig.ParamTypes
	}
	if encoded != "" {
		params = ParseCallParams(encoded)
	} else if r.resolution != nil {
		r.recordDep(symbolName)
		params = r.resolution.ParamTypesOf(symbolName)
	}
	r.paramCache[key] = params
	return params
}

// callArg is one argument at a call site.
type callArg struct {
	Name   string // named-argument name, without "$"
	Type   Type
	Unpack bool // argument is a ...spread and consumes an unknown arity
}

// callArguments reads argument expressions from an arguments node.
func (r *localResolver) callArguments(argsNode *treesitter.Node) []callArg {
	if argsNode == nil {
		return nil
	}
	var out []callArg
	argCount := argsNode.NamedChildCount()
	for i := uint(0); i < argCount; i++ {
		arg := argsNode.NamedChild(i)
		if arg == nil || arg.KindId() != kindIDArgument {
			continue
		}
		item := callArg{}
		var expr *treesitter.Node
		childCount := arg.NamedChildCount()
		for j := uint(0); j < childCount; j++ {
			ch := arg.NamedChild(j)
			if ch == nil {
				continue
			}
			if ch.KindId() == kindIDVariadicUnpacking {
				item.Unpack = true
				continue
			}
			if ch.KindId() == kindIDName && item.Name == "" && j == 0 && childCount > 1 {
				item.Name = strings.TrimPrefix(nodeText(ch, r.doc.Content), "$")
				continue
			}
			expr = ch
		}
		if item.Unpack {
			out = append(out, item)
			continue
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
	if args := childByFieldID(n, fieldIDArguments); args != nil {
		return args
	}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		if ch := n.NamedChild(i); ch != nil && ch.KindId() == kindIDArguments {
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
// Every declared template name is present in the result: a template that no
// argument binds maps to unknown so substitution never leaves the declared
// name behind as if it were a concrete class.
func bindCallTemplates(templates TemplateParams, params []CallParam, args []callArg) TemplateBindings {
	if len(templates) == 0 {
		return nil
	}
	declared := make(map[string]bool, len(templates))
	for _, template := range templates {
		declared[template.Name] = true
	}

	bindings := make(TemplateBindings, len(templates))
	positional := 0
	positionalCertain := true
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
			if arg.Unpack {
				// A spread may consume any number of parameters, so no later
				// positional argument can be attributed to a fixed parameter.
				positionalCertain = false
				continue
			}
			if !positionalCertain {
				continue
			}
			if positional >= len(params) {
				break
			}
			param = params[positional]
			positional++
		}
		bindTemplateShape(param.Type, arg.Type, declared, bindings, 0)
	}
	for _, template := range templates {
		if _, ok := bindings[template.Name]; !ok {
			bindings[template.Name] = Type{}
		}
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

// mergeTemplateBindings unions two binding maps. Derived (call or ancestor)
// bindings take precedence over base (receiver) bindings, but a derived
// unknown placeholder never erases a known base binding.
// mergeMethodCallTemplateBindings drops receiver bindings for template names
// shadowed by the method's own declaration before merging call bindings. A
// method-level template must never inherit the identically named receiver
// binding when it is unbound.
func mergeMethodCallTemplateBindings(base TemplateBindings, methodTemplates TemplateParams, derived TemplateBindings) TemplateBindings {
	if len(methodTemplates) == 0 {
		return mergeTemplateBindings(base, derived)
	}
	filteredBase := make(TemplateBindings, len(base))
	shadowed := make(map[string]bool, len(methodTemplates))
	for _, template := range methodTemplates {
		shadowed[template.Name] = true
	}
	for name, value := range base {
		if shadowed[name] {
			continue
		}
		filteredBase[name] = value
	}
	return mergeTemplateBindings(filteredBase, derived)
}

func mergeTemplateBindings(base, derived TemplateBindings) TemplateBindings {
	if len(derived) == 0 {
		return base
	}
	out := make(TemplateBindings, len(base)+len(derived))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range derived {
		if v.IsUnknown() {
			if old, ok := out[k]; ok && !old.IsUnknown() {
				continue
			}
		}
		out[k] = v
	}
	return out
}

// templateScopeNames collects the template parameter names declared by the
// given classes. Inside an inherited generic argument a bare reference to one
// of these names is a template reference, never a concrete class.
func (r *localResolver) templateScopeNames(classes ...string) map[string]bool {
	names := make(map[string]bool)
	for _, class := range classes {
		for _, param := range r.templateParamsOf(class) {
			if param.Name != "" {
				names[param.Name] = true
			}
		}
	}
	return names
}

// stripTemplateNames removes bare references to the named template
// parameters, including inside generic arguments. An argument slot emptied by
// stripping becomes the unknown placeholder so generic arity is preserved.
func stripTemplateNames(typ Type, names map[string]bool) Type {
	if len(names) == 0 || typ.IsUnknown() {
		return typ
	}
	var out Type
	for _, conjunct := range typ.Union {
		members := make([]NamedType, 0, len(conjunct.Members))
		for _, member := range conjunct.Members {
			if isTemplateRef(member) && names[member.Name] {
				continue
			}
			if len(member.Args) > 0 {
				args := make([]Type, len(member.Args))
				for i, arg := range member.Args {
					stripped := stripTemplateNames(arg, names)
					if stripped.IsUnknown() {
						stripped = mixedType()
					}
					args[i] = stripped
				}
				member.Args = args
			}
			members = append(members, member)
		}
		if len(members) > 0 {
			out.Union = append(out.Union, Conjunct{Members: members})
		}
	}
	return normalizeType(out)
}

// ancestorBindings propagates receiver arguments through @extends/@implements
// declarations until owner is reached. Each hop only carries the target
// class's own template parameters, so intermediate template names never leak
// into ancestors: unbound parameters of the current or target class are seeded
// as unknown and any leftover bare template name is stripped. Distinct
// inheritance paths reaching the same owner are unioned instead of overwriting
// each other.
func (r *localResolver) ancestorBindings(class string, args []Type, owner string) TemplateBindings {
	ownerName := strings.TrimSpace(owner)
	ownerKey := strings.ToLower(ownerName)
	if ownerKey == "" {
		return nil
	}
	type frame struct {
		name     string
		bindings TemplateBindings
		depth    int
	}
	ownerParams := r.templateParamsOf(ownerName)
	ownerScope := r.templateScopeNames(ownerName)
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
		if strings.ToLower(f.name) == ownerKey {
			for _, param := range ownerParams {
				if v, ok := f.bindings[param.Name]; ok && !v.IsUnknown() {
					mergeTemplateBinding(result, param.Name, v)
				}
			}
			continue
		}
		args := r.templateArgsOf(f.name)
		if len(args) == 0 {
			continue
		}
		hopScope := r.templateScopeNames(f.name)
		for name := range ownerScope {
			hopScope[name] = true
		}
		// Seed every unbound template parameter of the current class as
		// unknown so a bare template name in a parent argument substitutes
		// away instead of being installed as a concrete class binding.
		sub := make(TemplateBindings, len(f.bindings)+len(hopScope))
		for name, value := range f.bindings {
			sub[name] = value
		}
		for name := range hopScope {
			if _, ok := sub[name]; !ok {
				sub[name] = Type{}
			}
		}
		for _, typ := range args {
			typ = typ.Substitute(sub)
			for _, conjunct := range typ.Union {
				for _, named := range conjunct.Members {
					if named.Builtin || named.Name == "" {
						continue
					}
					params := r.templateParamsOf(named.Name)
					parentScope := r.templateScopeNames(named.Name)
					bindings := make(TemplateBindings, len(params))
					for i, param := range params {
						if i >= len(named.Args) {
							continue
						}
						value := stripTemplateNames(named.Args[i], hopScope)
						value = stripTemplateNames(value, parentScope)
						if !value.IsUnknown() {
							bindings[param.Name] = value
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
