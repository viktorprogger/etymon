package analysis

import "strings"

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
		if r.resolution != nil {
			if owner, declared, found := r.resolution.MethodOwner(class, member); found {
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
		if r.resolution != nil {
			if owner, found := r.resolution.PropertyOwner(class, property); found {
				return lookupResult{name: owner, ok: true}
			}
		}
		return lookupResult{}
	})
	return res.name
}

// ancestorNames returns class followed by everything it reaches through
// inheritance, interfaces and trait uses, nearest first.
func (r *localResolver) ancestorNames(class string) []string {
	if r.lookup == nil || r.resolution == nil {
		return nil
	}
	r.recordDep(class)
	ancestors, ok := r.resolution.Ancestors(class)
	if !ok {
		return nil
	}
	return ancestors
}

// genericCallSource returns the class whose declaration supplies the generic
// signature of a method call. A method that declares no template parameters
// itself can still be generic through an ancestor declaration, as when a class
// implements a generic interface method without repeating its PHPDoc.
func (r *localResolver) genericCallSource(receiver, method, owner string) string {
	if len(r.templateParamsOf(owner+"::"+method)) > 0 {
		return owner
	}
	for _, ancestor := range r.ancestorNames(receiver) {
		if strings.EqualFold(ancestor, owner) {
			continue
		}
		if len(r.templateParamsOf(ancestor+"::"+method)) > 0 {
			return ancestor
		}
	}
	return owner
}

// isTraversable reports whether class reaches Traversable, Iterator, or
// IteratorAggregate through the indexed ancestor graph.
func (r *localResolver) isTraversable(class string) bool {
	if r.lookup == nil {
		return false
	}
	if r.resolution == nil {
		return false
	}
	r.recordDep(class)
	return r.cached("tr|"+strings.ToLower(class), func() lookupResult {
		ancestors, ok := r.resolution.Ancestors(class)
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
	if r.resolution != nil {
		if parent, found := r.resolution.ParentClass(r.class); found {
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
					if owner != "" && r.resolution != nil {
						parent, _ = r.resolution.ParentClass(owner)
						r.recordDep(parent)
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
