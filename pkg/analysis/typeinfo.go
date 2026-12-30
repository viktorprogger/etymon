package analysis

import (
	"sort"
	"strings"
)

// Type is a normalized PHP type expression. The zero value means unknown.
//
// A Type is a union of conjuncts; each conjunct is an intersection of named
// types. Generic arguments are preserved even when a later stage is the one
// that interprets them.
type Type struct {
	Union []Conjunct
}

// Conjunct is one union branch: an intersection of one or more named types.
type Conjunct struct {
	Members []NamedType
}

// NamedType is a single named type such as App\Foo, int, or Collection<Foo>.
type NamedType struct {
	// Name is a fully qualified class name or a lowercase builtin keyword.
	Name string
	// Args holds generic arguments parsed from the annotation.
	Args []Type
	// Builtin is true for PHP builtin and pseudo types (int, array, class-string, ...).
	Builtin bool
}

var builtinTypes = map[string]struct{}{
	"array": {}, "array-key": {}, "bool": {}, "boolean": {}, "callable": {},
	"class-string": {}, "double": {}, "false": {}, "float": {}, "int": {},
	"integer": {}, "iterable": {}, "list": {}, "mixed": {}, "never": {},
	"non-empty-array": {}, "non-empty-string": {}, "null": {}, "numeric": {},
	"object": {}, "resource": {}, "scalar": {}, "string": {}, "true": {},
	"void": {},
}

// IsUnknown reports whether no type information is known.
func (t Type) IsUnknown() bool {
	return len(t.Union) == 0
}

// String renders the canonical text form stored in the index.
func (t Type) String() string {
	parts := make([]string, 0, len(t.Union))
	for _, c := range t.Union {
		members := make([]string, 0, len(c.Members))
		for _, m := range c.Members {
			s := m.Name
			if len(m.Args) > 0 {
				args := make([]string, len(m.Args))
				for i, a := range m.Args {
					args[i] = a.String()
				}
				s += "<" + strings.Join(args, ",") + ">"
			}
			members = append(members, s)
		}
		if len(members) > 0 {
			parts = append(parts, strings.Join(members, "&"))
		}
	}
	return strings.Join(parts, "|")
}

// Equal reports whether two types have the same canonical form.
func (t Type) Equal(other Type) bool {
	return t.String() == other.String()
}

// TopLevelClassNames returns the class names of the outermost named types,
// excluding builtins, deduplicated and sorted.
func (t Type) TopLevelClassNames() []string {
	seen := make(map[string]struct{})
	for _, c := range t.Union {
		for _, m := range c.Members {
			if m.Builtin || m.Name == "" || isTypeMarker(m.Name) {
				continue
			}
			seen[m.Name] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

// AllClassNames returns every class name in the type, including generic
// arguments, deduplicated and sorted.
func (t Type) AllClassNames() []string {
	seen := make(map[string]struct{})
	var walk func(Type)
	walk = func(cur Type) {
		for _, c := range cur.Union {
			for _, m := range c.Members {
				if !m.Builtin && m.Name != "" && !isTypeMarker(m.Name) {
					seen[m.Name] = struct{}{}
				}
				for _, a := range m.Args {
					walk(a)
				}
			}
		}
	}
	walk(t)
	return sortedKeys(seen)
}

// TemplateParam is one declared template parameter with an optional bound.
type TemplateParam struct {
	Name  string
	Bound Type
}

// TemplateParams is a declaration-order list of template parameters.
type TemplateParams []TemplateParam

// TemplateBindings maps template names to concrete types.
type TemplateBindings map[string]Type

// TemplateArgs is the decoded @extends/@implements parent type list of a
// class-like symbol. The encoded form is a ";"-separated canonical type list.
type TemplateArgs []Type

// CallParam is one formal parameter's name and declared type.
type CallParam struct {
	Name string
	Type Type
}

// ParseCallParams decodes the "$name=Type;..." parameter encoding.
func ParseCallParams(text string) []CallParam {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var out []CallParam
	for _, part := range strings.Split(text, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, typText := part, ""
		if idx := strings.Index(part, "="); idx >= 0 {
			name = strings.TrimSpace(part[:idx])
			typText = strings.TrimSpace(part[idx+1:])
		}
		if name == "" {
			continue
		}
		out = append(out, CallParam{Name: name, Type: ParseCanonicalType(typText)})
	}
	return out
}

// ParseTemplateArgs decodes the canonical ";"-separated @extends/@implements
// parent type list. Empty and invalid entries are skipped.
func ParseTemplateArgs(text string) TemplateArgs {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var out TemplateArgs
	for _, part := range strings.Split(text, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		typ := ParseCanonicalType(part)
		if typ.IsUnknown() {
			continue
		}
		out = append(out, typ)
	}
	return out
}

// MaxTemplateDepth bounds recursive template substitution.
const MaxTemplateDepth = 8

// String encodes template declarations canonically: parameters are separated
// by ";", a bound follows "=".
func (p TemplateParams) String() string {
	parts := make([]string, 0, len(p))
	for _, param := range p {
		text := param.Name
		if !param.Bound.IsUnknown() {
			text += "=" + param.Bound.String()
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, ";")
}

// ParseTemplateParams decodes the canonical template declaration text.
// Malformed entries are skipped.
func ParseTemplateParams(text string) TemplateParams {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var out TemplateParams
	for _, part := range strings.Split(text, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name := part
		bound := Type{}
		if idx := strings.Index(part, "="); idx >= 0 {
			name = strings.TrimSpace(part[:idx])
			bound = ParseCanonicalType(strings.TrimSpace(part[idx+1:]))
		}
		if name == "" {
			continue
		}
		out = append(out, TemplateParam{Name: name, Bound: bound})
	}
	return out
}

// isTemplateRef reports whether m can be a bare, single-member template name.
// Template parameters are resolved as plain NamedTypes, but dependency
// sanitization marks template-parameter members Builtin so storage cannot
// persist them as class names. Such a member is still a template reference
// unless its name is a real PHP builtin or pseudo type: a genuine builtin
// (int, array, class-string, ...) must never be substituted as a template even
// when a binding map happens to contain its spelling.
func isTemplateRef(m NamedType) bool {
	if m.Name == "" || len(m.Args) != 0 {
		return false
	}
	if !m.Builtin {
		return true
	}
	_, isBuiltinName := builtinTypes[strings.ToLower(m.Name)]
	return !isBuiltinName
}

// maxTypeExpansion bounds the number of union branches a single intersection
// or template substitution expansion may produce. Expressions whose Cartesian
// expansion would exceed the bound degrade to whole-expression unknown before
// any exponential allocation occurs.
const maxTypeExpansion = 256

// maxTypeNodes bounds the total structural node work of one bounded analysis
// operation. Union branch products alone do not bound structural growth through
// nested generic arguments and chained template bindings, so substitution also
// charges every copied node against this budget before allocating it.
const maxTypeNodes = 4096

// typeBudget tracks whether one bounded analysis operation exceeded its
// expansion budget. The flag is shared by nested parsing or substitution so an
// overflow always degrades the entire expression instead of a nested branch.
type typeBudget struct {
	overflowed bool
	nodes      int
}

// namedTypeNodeCount returns the structural node count of one named type,
// including its generic arguments, capped just past maxTypeNodes.
func namedTypeNodeCount(m NamedType) int {
	cost := 1
	for _, arg := range m.Args {
		cost += typeNodeCount(arg)
		if cost > maxTypeNodes {
			return cost
		}
	}
	return cost
}

// reserveProduct checks that a Cartesian expansion of left by right union
// branches stays within maxTypeExpansion before the product is allocated.
func (b *typeBudget) reserveProduct(left, right int) bool {
	if b.overflowed {
		return false
	}
	if left <= 0 || right <= 0 {
		return true
	}
	if left > maxTypeExpansion/right || left*right > maxTypeExpansion {
		b.overflowed = true
		return false
	}
	return true
}

// reserveNodes charges n structural nodes against maxTypeNodes before any
// allocation happens. Exceeding the budget permanently marks the whole
// operation as overflowed.
func (b *typeBudget) reserveNodes(n int) bool {
	if b.overflowed {
		return false
	}
	if n <= 0 {
		return true
	}
	if n > maxTypeNodes || b.nodes > maxTypeNodes-n {
		b.overflowed = true
		return false
	}
	b.nodes += n
	return true
}

// reserveMultipliedNodes charges count copies of cost nodes, rejecting the
// multiplication before it happens if the product cannot fit the budget.
func reserveMultipliedNodes(b *typeBudget, cost, count int) bool {
	if b.overflowed {
		return false
	}
	if cost <= 0 || count <= 0 {
		return true
	}
	if cost > maxTypeNodes || count > maxTypeNodes/cost {
		b.overflowed = true
		return false
	}
	return b.reserveNodes(cost * count)
}

// typeNodeCount returns the structural node count of t, capped just past
// maxTypeNodes so an oversized tree is reported as over budget without an
// unbounded traversal. It is used to charge duplicated structural work when a
// substituted generic argument or template binding is attached.
func typeNodeCount(t Type) int {
	count := 0
	var walk func(Type)
	walk = func(cur Type) {
		for _, conjunct := range cur.Union {
			count++
			if count > maxTypeNodes {
				return
			}
			for _, member := range conjunct.Members {
				count++
				if count > maxTypeNodes {
					return
				}
				for _, arg := range member.Args {
					walk(arg)
					if count > maxTypeNodes {
						return
					}
				}
			}
		}
	}
	walk(t)
	return count
}

// mixedType is the canonical unknown generic argument placeholder. Generic
// argument slots must stay present so positions and arity round-trip.
func mixedType() Type {
	return Type{Union: []Conjunct{{Members: []NamedType{{Name: "mixed", Builtin: true}}}}}
}

// Substitute replaces template references in t using b. Unbound parameters
// become unknown; recursion is bounded by MaxTemplateDepth. A template name is
// never returned. An expansion that would exceed the type complexity budget
// degrades the whole expression to canonical unknown.
func (t Type) Substitute(b TemplateBindings) Type {
	return t.substitute(b, make(map[string]bool), 0, &typeBudget{})
}

func (t Type) substitute(b TemplateBindings, visited map[string]bool, depth int, budget *typeBudget) Type {
	if budget.overflowed {
		return Type{}
	}
	if !budget.reserveNodes(1) {
		return Type{}
	}
	if len(b) == 0 || depth > MaxTemplateDepth {
		return stripTemplatesWithBudget(t, b, budget)
	}
	var out Type
	for _, conjunct := range t.Union {
		if budget.overflowed || !budget.reserveNodes(1) {
			return Type{}
		}
		branches := []Conjunct{{}}
		for _, member := range conjunct.Members {
			if budget.overflowed || !budget.reserveNodes(1) {
				return Type{}
			}
			if isTemplateRef(member) {
				if bound, declared := b[member.Name]; declared {
					if bound.IsUnknown() || visited[member.Name] {
						// Drop the member; a single-member branch disappears.
						continue
					}
					nextVisited := make(map[string]bool, len(visited)+1)
					for k := range visited {
						nextVisited[k] = true
					}
					nextVisited[member.Name] = true
					bound = bound.substitute(b, nextVisited, depth+1, budget)
					if budget.overflowed {
						return Type{}
					}

					var expanded []Conjunct
					if len(bound.Union) > 0 {
						if !budget.reserveProduct(len(branches), len(bound.Union)) {
							return Type{}
						}
						// Every existing branch is copied once per bound branch, and the
						// bound itself is copied into every existing branch. Charge both
						// structural duplications before allocating the product.
						existingCost := 0
						for _, branch := range branches {
							existingCost++
							for _, branchMember := range branch.Members {
								existingCost += namedTypeNodeCount(branchMember)
								if existingCost > maxTypeNodes {
									budget.overflowed = true
									return Type{}
								}
							}
						}
						if !reserveMultipliedNodes(budget, existingCost, len(bound.Union)) {
							return Type{}
						}
						boundCost := typeNodeCount(bound)
						if boundCost < 1 {
							boundCost = 1
						}
						if !reserveMultipliedNodes(budget, boundCost, len(branches)) {
							return Type{}
						}
						expanded = make([]Conjunct, 0, len(branches)*len(bound.Union))
						for _, branch := range branches {
							for _, boundConjunct := range bound.Union {
								merged := Conjunct{Members: append([]NamedType(nil), branch.Members...)}
								merged.Members = append(merged.Members, boundConjunct.Members...)
								expanded = append(expanded, merged)
							}
						}
					} else {
						expanded = make([]Conjunct, 0, len(branches))
						expanded = append(expanded, branches...)
					}
					branches = expanded
					continue
				}
			}
			copied := member
			if len(member.Args) > 0 {
				if !budget.reserveNodes(len(member.Args)) {
					return Type{}
				}
				copied.Args = make([]Type, len(member.Args))
				for i, arg := range member.Args {
					sub := arg.substitute(b, visited, depth+1, budget)
					if budget.overflowed {
						return Type{}
					}
					if sub.IsUnknown() {
						sub = mixedType()
					}
					copied.Args[i] = sub
				}
			}
			// The copied member is attached to every existing branch, so charge
			// its structure once per branch before appending.
			if !reserveMultipliedNodes(budget, namedTypeNodeCount(copied), len(branches)) {
				return Type{}
			}
			for i := range branches {
				branches[i].Members = append(branches[i].Members, copied)
			}
		}
		if budget.overflowed {
			return Type{}
		}
		for _, branch := range branches {
			if len(branch.Members) == 0 {
				continue
			}
			out.Union = append(out.Union, branch)
		}
	}
	if budget.overflowed {
		return Type{}
	}
	return normalizeType(out)
}

// stripTemplates removes any template-looking member that is still declared
// in b, recursively through generic arguments. Used past the depth limit.
// An argument slot emptied by stripping becomes the unknown placeholder so
// generic arity and positions are preserved.
func stripTemplates(t Type, b TemplateBindings) Type {
	return stripTemplatesWithBudget(t, b, &typeBudget{})
}

func stripTemplatesWithBudget(t Type, b TemplateBindings, budget *typeBudget) Type {
	if budget.overflowed {
		return Type{}
	}
	if !budget.reserveNodes(1) {
		return Type{}
	}
	var out Type
	for _, conjunct := range t.Union {
		if budget.overflowed || !budget.reserveNodes(1) {
			return Type{}
		}
		var members []NamedType
		for _, member := range conjunct.Members {
			if budget.overflowed || !budget.reserveNodes(1) {
				return Type{}
			}
			if isTemplateRef(member) {
				if _, declared := b[member.Name]; declared {
					continue
				}
			}
			if len(member.Args) > 0 {
				if !budget.reserveNodes(len(member.Args)) {
					return Type{}
				}
				args := make([]Type, len(member.Args))
				for i, arg := range member.Args {
					stripped := stripTemplatesWithBudget(arg, b, budget)
					if budget.overflowed {
						return Type{}
					}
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
	if budget.overflowed {
		return Type{}
	}
	return normalizeType(out)
}

// ElementType returns the value type produced by iterating or indexing t.
// Class generics yield an element only through ElementTypeWith, which can
// check whether the class is Traversable.
func (t Type) ElementType() Type {
	return t.ElementTypeWith(nil)
}

// ElementTypeWith is ElementType with a Traversable check for single-argument
// class generics such as Collection<T>. A non-iterable class, a missing
// argument, or any unknown union branch yields unknown.
func (t Type) ElementTypeWith(isTraversable func(string) bool) Type {
	var out Type
	for _, c := range t.Union {
		if len(c.Members) != 1 {
			return Type{}
		}
		m := c.Members[0]
		var elem Type
		if m.Builtin {
			switch m.Name {
			case "array":
				switch {
				case len(m.Args) == 1:
					elem = m.Args[0]
				case len(m.Args) >= 2:
					elem = m.Args[1]
				default:
					return Type{}
				}
			case "list":
				if len(m.Args) < 1 {
					return Type{}
				}
				elem = m.Args[0]
			case "iterable":
				switch {
				case len(m.Args) == 1:
					elem = m.Args[0]
				case len(m.Args) >= 2:
					elem = m.Args[1]
				default:
					return Type{}
				}
			default:
				return Type{}
			}
		} else {
			if len(m.Args) != 1 || isTraversable == nil || !isTraversable(m.Name) {
				return Type{}
			}
			elem = m.Args[0]
		}
		out = unionTypes(out, elem)
	}
	return out
}

// KeyType returns the key type produced by iterating or indexing t.
func (t Type) KeyType() Type {
	var out Type
	for _, c := range t.Union {
		if len(c.Members) != 1 {
			return Type{}
		}
		m := c.Members[0]
		var key Type
		if m.Builtin {
			switch m.Name {
			case "array":
				switch {
				case len(m.Args) == 1:
					key = Type{Union: []Conjunct{{Members: []NamedType{{Name: "int", Builtin: true}}}}}
				case len(m.Args) >= 2:
					key = m.Args[0]
				default:
					return Type{}
				}
			case "list":
				if len(m.Args) < 1 {
					return Type{}
				}
				key = Type{Union: []Conjunct{{Members: []NamedType{{Name: "int", Builtin: true}}}}}
			case "iterable":
				if len(m.Args) >= 2 {
					key = m.Args[0]
				} else {
					return Type{}
				}
			default:
				return Type{}
			}
		} else {
			return Type{}
		}
		out = unionTypes(out, key)
	}
	return out
}

func isTypeMarker(name string) bool {
	return name == "parent" || name == "self" || name == "static"
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ParseCanonicalType parses the canonical text form back into a Type.
func ParseCanonicalType(text string) Type {
	return ParseTypeExpr(text, nil, "")
}

// ParseTypeExpr parses a PHP type expression (native hint or PHPDoc) and
// resolves names against ns. selfClass resolves self, static, and $this.
func ParseTypeExpr(text string, ns *NamespaceInfo, selfClass string) Type {
	return ParseTypeExprWithTemplates(text, ns, selfClass, nil)
}

// ParseTypeExprStatus parses a PHP type expression like ParseTypeExpr and also
// reports whether the bounded analysis budget overflowed. When overflowed is
// true the returned Type is the canonical whole-expression unknown and no
// partial type result is exposed.
func ParseTypeExprStatus(text string, ns *NamespaceInfo, selfClass string) (Type, bool) {
	return parseTypeExprStatus(text, ns, selfClass, nil)
}

// ParseTypeExprWithTemplates is ParseTypeExpr with declared template names
// preserved instead of namespace-resolved.
func ParseTypeExprWithTemplates(text string, ns *NamespaceInfo, selfClass string, templates map[string]bool) Type {
	t, _ := parseTypeExprStatus(text, ns, selfClass, templates)
	return t
}

func parseTypeExprStatus(text string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, bool) {
	res := phpDocParseTypeExpression(text, 0, phpDocTypeParseOptions{})
	typ, overflowed := phpDocResolveTypeNode(res.Root, ns, selfClass, templates)
	if overflowed {
		return Type{}, true
	}
	if !res.Valid {
		return Type{}, false
	}
	return typ, false
}

// ParseTypePrefix parses the longest type expression at the start of text and
// returns the number of bytes consumed. Used for PHPDoc tag values such as
// "@var Foo $x" or "@return Bar description".
func ParseTypePrefix(text string, ns *NamespaceInfo, selfClass string) (Type, int) {
	return ParseTypePrefixWithTemplates(text, ns, selfClass, nil)
}

// ParseTypePrefixWithTemplates is ParseTypePrefix with declared template names
// preserved.
func ParseTypePrefixWithTemplates(text string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, int) {
	t, end, _ := parseTypePrefixStatus(text, ns, selfClass, templates)
	return t, end
}

func parseTypePrefixStatus(text string, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, int, bool) {
	res := phpDocParseTypeExpression(text, 0, phpDocTypeParseOptions{})
	typ, overflowed := phpDocResolveTypeNode(res.Root, ns, selfClass, templates)
	if overflowed {
		return Type{}, res.End, true
	}
	if !res.Valid {
		return Type{}, res.End, false
	}
	return typ, res.End, false
}

// ParsePHPDocTypeTag extracts the type from a PHPDoc tag value. It accepts
// both "@var Foo $x" and "@var $x Foo" shapes and ignores trailing prose, and
// routes through the canonical PHPDoc tag parser/validator.
func ParsePHPDocTypeTag(value string, ns *NamespaceInfo, selfClass string) Type {
	result, ok := phpDocParseTagValue("@var", value, false)
	if !ok || !result.HasType {
		return Type{}
	}
	typ, _ := phpDocResolveTypeNode(result.Type, ns, selfClass, nil)
	return typ
}

// phpDocTypeResolver resolves a canonical syntax tree into a Type. It owns
// name resolution and the shared analysis budget, and never re-scans source
// text or decides PHPDoc validity.
type phpDocTypeResolver struct {
	ns        *NamespaceInfo
	selfClass string
	templates map[string]bool
	budget    *typeBudget
}

// phpDocResolveTypeNode resolves accepted canonical PHPDoc type syntax. The
// second result reports whether the bounded analysis budget overflowed; on
// overflow the returned Type is canonical unknown.
func phpDocResolveTypeNode(n *phpDocTypeNode, ns *NamespaceInfo, selfClass string, templates map[string]bool) (Type, bool) {
	r := &phpDocTypeResolver{
		ns:        ns,
		selfClass: selfClass,
		templates: templates,
		budget:    &typeBudget{},
	}
	typ := r.resolve(n)
	if r.budget.overflowed {
		return Type{}, true
	}
	return typ, false
}

func (r *phpDocTypeResolver) resolve(n *phpDocTypeNode) Type {
	if n == nil || r.budget.overflowed {
		return Type{}
	}
	switch n.Kind {
	case phpDocNodeName:
		if n.Name == "" {
			return Type{}
		}
		return normalizeType(Type{Union: []Conjunct{{Members: []NamedType{r.resolveName(n.Name)}}}})
	case phpDocNodeQuoted, phpDocNodeShape:
		return Type{}
	case phpDocNodeNullable:
		if len(n.Children) != 1 {
			return Type{}
		}
		return r.resolve(n.Children[0])
	case phpDocNodePostfixArray:
		if len(n.Children) != 1 {
			return Type{}
		}
		inner := r.resolve(n.Children[0])
		if r.budget.overflowed || inner.IsUnknown() {
			return Type{}
		}
		return Type{Union: []Conjunct{{Members: []NamedType{{
			Name:    "array",
			Builtin: true,
			Args:    []Type{inner},
		}}}}}
	case phpDocNodeGroup:
		if len(n.Children) != 1 {
			return Type{}
		}
		return r.resolve(n.Children[0])
	case phpDocNodeUnion:
		var out Type
		for _, ch := range n.Children {
			t := r.resolve(ch)
			if r.budget.overflowed {
				return Type{}
			}
			out.Union = append(out.Union, t.Union...)
		}
		return normalizeType(out)
	case phpDocNodeIntersection:
		if len(n.Children) == 0 {
			return Type{}
		}
		out := r.resolve(n.Children[0])
		if r.budget.overflowed {
			return Type{}
		}
		if out.IsUnknown() {
			return Type{}
		}
		for _, ch := range n.Children[1:] {
			next := r.resolve(ch)
			if r.budget.overflowed {
				return Type{}
			}
			if next.IsUnknown() {
				break
			}
			out = intersectTypesWithBudget(out, next, r.budget)
			if r.budget.overflowed {
				return Type{}
			}
		}
		return out
	case phpDocNodeGeneric:
		named := r.resolveName(n.Name)
		if n.QuoteCut >= 0 {
			for _, arg := range n.Args {
				if arg.Start >= n.QuoteCut {
					break
				}
				if arg.Start < n.QuoteCut && n.QuoteCut < arg.End {
					t := r.resolveBefore(arg, n.QuoteCut)
					if r.budget.overflowed {
						return Type{}
					}
					if !t.IsUnknown() {
						named.Args = append(named.Args, t)
					}
					break
				}
				t := r.resolve(arg)
				if r.budget.overflowed {
					return Type{}
				}
				if t.IsUnknown() {
					named.Args = append(named.Args, mixedType())
				} else {
					named.Args = append(named.Args, t)
				}
			}
		} else {
			for _, arg := range n.Args {
				t := r.resolve(arg)
				if r.budget.overflowed {
					return Type{}
				}
				if t.IsUnknown() {
					named.Args = append(named.Args, mixedType())
				} else {
					named.Args = append(named.Args, t)
				}
			}
		}
		return Type{Union: []Conjunct{{Members: []NamedType{named}}}}
	}
	return Type{}
}

func (r *phpDocTypeResolver) resolveBefore(n *phpDocTypeNode, cut int) Type {
	if n == nil || r.budget.overflowed || n.Start >= cut {
		return Type{}
	}
	switch n.Kind {
	case phpDocNodeUnion:
		var out Type
		for _, ch := range n.Children {
			if ch.Start >= cut {
				break
			}
			t := r.resolveBefore(ch, cut)
			if r.budget.overflowed {
				return Type{}
			}
			out.Union = append(out.Union, t.Union...)
		}
		return normalizeType(out)
	case phpDocNodeIntersection:
		var parts []Type
		for _, ch := range n.Children {
			if ch.Start >= cut {
				break
			}
			t := r.resolveBefore(ch, cut)
			if r.budget.overflowed {
				return Type{}
			}
			parts = append(parts, t)
		}
		if len(parts) == 0 {
			return Type{}
		}
		out := parts[0]
		if out.IsUnknown() {
			return Type{}
		}
		for _, next := range parts[1:] {
			if next.IsUnknown() {
				break
			}
			out = intersectTypesWithBudget(out, next, r.budget)
			if r.budget.overflowed {
				return Type{}
			}
		}
		return out
	case phpDocNodeGroup, phpDocNodeNullable, phpDocNodePostfixArray:
		if len(n.Children) != 1 {
			return Type{}
		}
		inner := r.resolveBefore(n.Children[0], cut)
		if n.Kind == phpDocNodePostfixArray {
			if inner.IsUnknown() {
				return Type{}
			}
			return Type{Union: []Conjunct{{Members: []NamedType{{
				Name:    "array",
				Builtin: true,
				Args:    []Type{inner},
			}}}}}
		}
		return inner
	default:
		return r.resolve(n)
	}
}

func (r *phpDocTypeResolver) resolveName(raw string) NamedType {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(raw, "\\") {
		return NamedType{Name: strings.TrimPrefix(raw, "\\")}
	}
	switch {
	case raw == "$this" || raw == "self" || raw == "static":
		if r.selfClass != "" {
			return NamedType{Name: r.selfClass}
		}
		return NamedType{Name: lower}
	case raw == "parent":
		return NamedType{Name: "parent"}
	case strings.HasPrefix(raw, "namespace\\"):
		rest := strings.TrimPrefix(raw, "namespace\\")
		if r.ns != nil && r.ns.Namespace != "" {
			return NamedType{Name: r.ns.Namespace + "\\" + rest}
		}
		return NamedType{Name: rest}
	}

	if _, ok := builtinTypes[lower]; ok {
		return NamedType{Name: lower, Builtin: true}
	}

	if r.templates[raw] {
		return NamedType{Name: raw}
	}

	return NamedType{Name: resolveQualifiedName(raw, r.ns)}
}

func intersectTypes(left, right Type) Type {
	return intersectTypesWithBudget(left, right, &typeBudget{})
}

func intersectTypesWithBudget(left, right Type, budget *typeBudget) Type {
	if budget.overflowed {
		return Type{}
	}
	if len(left.Union) == 0 || len(right.Union) == 0 {
		return Type{}
	}
	if !budget.reserveProduct(len(left.Union), len(right.Union)) {
		return Type{}
	}
	out := Type{Union: make([]Conjunct, 0, len(left.Union)*len(right.Union))}
	for _, lc := range left.Union {
		for _, rc := range right.Union {
			members := make([]NamedType, 0, len(lc.Members)+len(rc.Members))
			members = append(members, lc.Members...)
			members = append(members, rc.Members...)
			out.Union = append(out.Union, Conjunct{Members: members})
		}
	}
	return normalizeType(out)
}

// normalizeType drops unknown branches, redundant nulls, and duplicates while
// preserving first-seen order for deterministic output.
func normalizeType(t Type) Type {
	if len(t.Union) == 0 {
		return Type{}
	}
	if len(t.Union) == 1 {
		c := t.Union[0]
		if len(c.Members) == 0 {
			return Type{}
		}
		needsFilter := false
		for _, m := range c.Members {
			if m.Name == "" || m.Name == "null" {
				needsFilter = true
				break
			}
		}
		if !needsFilter {
			return t
		}
		members := make([]NamedType, 0, len(c.Members))
		for _, m := range c.Members {
			if m.Name != "" && m.Name != "null" {
				members = append(members, m)
			}
		}
		if len(members) == 0 {
			return Type{}
		}
		return Type{Union: []Conjunct{{Members: members}}}
	}
	out := make([]Conjunct, 0, len(t.Union))
	var seen map[string]struct{}
	changed := false
	for _, c := range t.Union {
		needsFilter := false
		for _, m := range c.Members {
			if m.Name == "" || m.Name == "null" {
				needsFilter = true
				break
			}
		}
		members := c.Members
		if needsFilter {
			changed = true
			members = make([]NamedType, 0, len(c.Members))
			for _, m := range c.Members {
				if m.Name != "" && m.Name != "null" {
					members = append(members, m)
				}
			}
		}
		if len(members) == 0 {
			changed = true
			continue
		}
		part := Conjunct{Members: members}
		key := Type{Union: []Conjunct{part}}.String()
		if seen == nil {
			seen = make(map[string]struct{}, len(t.Union))
		}
		if _, ok := seen[key]; ok {
			changed = true
			continue
		}
		seen[key] = struct{}{}
		out = append(out, part)
	}
	if !changed {
		return t
	}
	if len(out) == 0 {
		return Type{}
	}
	return Type{Union: out}
}
