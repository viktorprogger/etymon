package analysis

import "strings"

// normalizeLookupSymbol strips namespace trivia and any leading global
// backslash before local map or persisted lookup use.
func normalizeLookupSymbol(name string) string {
	return canonicalNamespaceText(name)
}

// localProperty looks up a property declared in the current document. PHP
// class names are case-insensitive, so the class segment is matched ignoring
// case while the property name stays exact. It returns the declaration's class
// as recorded in the local map.
func (r *localResolver) localProperty(class, property string) (Type, string, bool) {
	class = normalizeLookupSymbol(class)
	if class == "" || property == "" {
		return Type{}, "", false
	}
	if typ, ok := r.properties[class+"::"+property]; ok {
		return typ, class, true
	}
	for key, typ := range r.properties {
		sep := strings.Index(key, "::")
		if sep < 0 {
			continue
		}
		if key[sep+2:] != property {
			continue
		}
		owner := normalizeLookupSymbol(key[:sep])
		if strings.EqualFold(owner, class) {
			return typ, owner, true
		}
	}
	return Type{}, "", false
}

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
	class = normalizeLookupSymbol(class)
	if class == "" {
		return "", ""
	}
	r.recordDep(class)
	res := r.cached("mo|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		if r.resolution != nil {
			if owner, declared, found := r.resolution.MethodOwner(class, member); found {
				return lookupResult{name: normalizeLookupSymbol(owner), member: declared, ok: true}
			}
		}
		if sig, ok := r.methods[strings.ToLower(class+"::"+member)]; ok {
			return lookupResult{name: normalizeLookupSymbol(sig.Class), member: sig.Method, ok: true}
		}
		return lookupResult{}
	})
	return res.name, res.member
}

func (r *localResolver) propertyOwner(class, property string) string {
	class = normalizeLookupSymbol(class)
	if class == "" {
		return ""
	}
	r.recordDep(class)
	res := r.cached("po|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		if r.resolution != nil {
			if owner, found := r.resolution.PropertyOwner(class, property); found {
				return lookupResult{name: normalizeLookupSymbol(owner), ok: true}
			}
		}
		if _, owner, ok := r.localProperty(class, property); ok {
			return lookupResult{name: owner, ok: true}
		}
		return lookupResult{}
	})
	return res.name
}

// traitPropertyOwner resolves a property access inside a trait that has no
// property of its own or in its trait ancestors. It consults every transitive
// consumer of the trait (classes and composed traits) and returns the property
// owner they resolve to. A single owner is used directly; several distinct
// owners are accepted only when one of them has every other owner in its
// ancestor chain (a base declaration and a compatible subclass redeclaration
// form one family), in which case the most derived member wins. No owner, or
// owner candidates no single ancestor chain covers, stay unresolved so
// ambiguous accesses remain untouched.
func (r *localResolver) traitPropertyOwner(trait, property string) string {
	if r.lookup == nil || r.resolution == nil {
		return ""
	}
	consumersLookup, ok := r.lookup.(TraitConsumerLookup)
	if !ok {
		return ""
	}
	r.recordDep(trait)
	res := r.cached("tpo|"+strings.ToLower(trait)+"|"+property, func() lookupResult {
		consumers, found := consumersLookup.TraitConsumers(trait)
		if !found || len(consumers) == 0 {
			return lookupResult{}
		}
		seenOwners := make(map[string]bool)
		var owners []string
		for _, consumer := range consumers {
			consumer = strings.TrimSpace(consumer)
			if consumer == "" || strings.EqualFold(consumer, trait) {
				continue
			}
			r.recordDep(consumer)
			owner := r.propertyOwner(consumer, property)
			if owner == "" {
				continue
			}
			key := strings.ToLower(owner)
			if seenOwners[key] {
				continue
			}
			seenOwners[key] = true
			owners = append(owners, owner)
		}
		switch len(owners) {
		case 0:
			return lookupResult{}
		case 1:
			r.recordDep(owners[0])
			return lookupResult{name: owners[0], ok: true}
		}
		root := r.traitPropertyFamilyRoot(owners)
		if root == "" {
			return lookupResult{}
		}
		r.recordDep(root)
		return lookupResult{name: root, ok: true}
	})
	return res.name
}

// traitPropertyFamilyRoot returns the candidate owner whose ancestor closure
// covers every other candidate, preferring the most derived one. Candidates
// that are not all covered by a single candidate (unrelated or sibling owners)
// are not a family and resolve to the empty string.
func (r *localResolver) traitPropertyFamilyRoot(owners []string) string {
	if r.resolution == nil || len(owners) < 2 {
		return ""
	}
	best := ""
	bestDepth := -1
	for _, candidate := range owners {
		ancestors := r.ancestorNames(candidate)
		if len(ancestors) == 0 {
			continue
		}
		covered := make(map[string]struct{}, len(ancestors)+1)
		covered[strings.ToLower(candidate)] = struct{}{}
		for _, ancestor := range ancestors {
			ancestor = strings.TrimSpace(ancestor)
			if ancestor == "" {
				continue
			}
			r.recordDep(ancestor)
			covered[strings.ToLower(ancestor)] = struct{}{}
		}
		coversAll := true
		for _, owner := range owners {
			if _, ok := covered[strings.ToLower(owner)]; !ok {
				coversAll = false
				break
			}
		}
		if !coversAll {
			continue
		}
		if len(ancestors) > bestDepth ||
			(len(ancestors) == bestDepth && strings.ToLower(candidate) < strings.ToLower(best)) {
			best, bestDepth = candidate, len(ancestors)
		}
	}
	return best
}

// ancestorNames returns class followed by everything it reaches through
// inheritance, interfaces and trait uses, nearest first.
func (r *localResolver) ancestorNames(class string) []string {
	if r.lookup == nil || r.resolution == nil {
		return nil
	}
	class = normalizeLookupSymbol(class)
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
	class = normalizeLookupSymbol(class)
	r.recordDep(class)
	return r.cached("tr|"+strings.ToLower(class), func() lookupResult {
		ancestors, ok := r.resolution.Ancestors(class)
		if !ok {
			return lookupResult{}
		}
		for _, ancestor := range ancestors {
			switch strings.ToLower(normalizeLookupSymbol(ancestor)) {
			case "traversable", "iterator", "iteratoraggregate":
				return lookupResult{ok: true}
			}
		}
		return lookupResult{}
	}).ok
}

func (r *localResolver) hasMethod(class, member string) bool {
	class = normalizeLookupSymbol(class)
	if class == "" {
		return false
	}
	if _, ok := r.methods[strings.ToLower(class+"::"+member)]; ok {
		return true
	}
	if r.lookup == nil {
		return false
	}
	r.recordDep(class)
	return r.cached("hm|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		return lookupResult{ok: r.lookup.HasMethod(class, member)}
	}).ok
}

func (r *localResolver) hasProperty(class, property string) bool {
	class = normalizeLookupSymbol(class)
	if class == "" {
		return false
	}
	if _, _, ok := r.localProperty(class, property); ok {
		return true
	}
	if r.lookup == nil {
		return false
	}
	r.recordDep(class)
	return r.cached("hp|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		return lookupResult{ok: r.lookup.HasProperty(class, property)}
	}).ok
}

func (r *localResolver) methodReturn(class, member string) (Type, bool) {
	class = normalizeLookupSymbol(class)
	if class == "" {
		return Type{}, false
	}
	r.recordDep(class)
	res := r.cached("mr|"+strings.ToLower(class)+"|"+strings.ToLower(member), func() lookupResult {
		if sig, ok := r.methods[strings.ToLower(class+"::"+member)]; ok {
			return lookupResult{typ: sig.Return, ok: true}
		}
		if r.lookup == nil {
			return lookupResult{}
		}
		typ, ok := r.lookup.MethodReturnType(class, member)
		return lookupResult{typ: typ, ok: ok}
	})
	if !res.ok {
		return Type{}, false
	}
	owner, _ := r.methodOwner(class, member)
	if owner == "" {
		owner = class
	}
	out := r.resolveMarkers(res.typ, owner)
	r.recordType(out)
	return out, true
}

func (r *localResolver) propertyType(class, property string) (Type, bool) {
	class = normalizeLookupSymbol(class)
	if class == "" {
		return Type{}, false
	}
	r.recordDep(class)
	res := r.cached("pr|"+strings.ToLower(class)+"|"+property, func() lookupResult {
		if typ, _, ok := r.localProperty(class, property); ok {
			return lookupResult{typ: typ, ok: true}
		}
		if r.lookup == nil {
			return lookupResult{}
		}
		typ, ok := r.lookup.PropertyType(class, property)
		return lookupResult{typ: typ, ok: ok}
	})
	if !res.ok {
		return Type{}, false
	}
	owner := r.propertyOwner(class, property)
	if owner == "" {
		owner = class
	}
	out := r.resolveMarkers(res.typ, owner)
	r.recordType(out)
	return out, true
}

func (r *localResolver) functionReturn(function string) (Type, bool) {
	function = normalizeLookupSymbol(function)
	if function == "" {
		return Type{}, false
	}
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
			parent = normalizeLookupSymbol(parent)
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
						parent, _ = r.resolution.ParentClass(normalizeLookupSymbol(owner))
						parent = normalizeLookupSymbol(parent)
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
