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

// isTemplateRef reports whether m is a bare, single-member template name.
func isTemplateRef(m NamedType) bool {
	return !m.Builtin && m.Name != "" && len(m.Args) == 0
}

// Substitute replaces template references in t using b. Unbound parameters
// become unknown; recursion is bounded by MaxTemplateDepth. A template name is
// never returned.
func (t Type) Substitute(b TemplateBindings) Type {
	return t.substitute(b, make(map[string]bool), 0)
}

func (t Type) substitute(b TemplateBindings, visited map[string]bool, depth int) Type {
	if len(b) == 0 || depth > MaxTemplateDepth {
		return stripTemplates(t, b)
	}
	var out Type
	for _, conjunct := range t.Union {
		branches := []Conjunct{{}}
		for _, member := range conjunct.Members {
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
					bound = bound.substitute(b, nextVisited, depth+1)

					var expanded []Conjunct
					for _, branch := range branches {
						for _, boundConjunct := range bound.Union {
							merged := Conjunct{Members: append([]NamedType(nil), branch.Members...)}
							merged.Members = append(merged.Members, boundConjunct.Members...)
							expanded = append(expanded, merged)
						}
						if len(bound.Union) == 0 {
							expanded = append(expanded, branch)
						}
					}
					branches = expanded
					continue
				}
			}
			copied := member
			if len(member.Args) > 0 {
				copied.Args = make([]Type, len(member.Args))
				known := false
				for i, arg := range member.Args {
					copied.Args[i] = arg.substitute(b, visited, depth+1)
					if !copied.Args[i].IsUnknown() {
						known = true
					}
				}
				if !known {
					copied.Args = nil
				}
			}
			for i := range branches {
				branches[i].Members = append(branches[i].Members, copied)
			}
		}
		for _, branch := range branches {
			if len(branch.Members) == 0 {
				continue
			}
			out.Union = append(out.Union, branch)
		}
	}
	return normalizeType(out)
}

// stripTemplates removes any template-looking member that is still declared
// in b. Used past the depth limit.
func stripTemplates(t Type, b TemplateBindings) Type {
	var out Type
	for _, conjunct := range t.Union {
		var members []NamedType
		for _, member := range conjunct.Members {
			if isTemplateRef(member) {
				if _, declared := b[member.Name]; declared {
					continue
				}
			}
			members = append(members, member)
		}
		if len(members) > 0 {
			out.Union = append(out.Union, Conjunct{Members: members})
		}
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
			case "class-string":
				if len(m.Args) != 1 {
					return Type{}
				}
				// Propagated as a type, never consumed by foreach.
				elem = m.Args[0]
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

// ParseTypeExprWithTemplates is ParseTypeExpr with declared template names
// preserved instead of namespace-resolved.
func ParseTypeExprWithTemplates(text string, ns *NamespaceInfo, selfClass string, templates map[string]bool) Type {
	p := &typeParser{src: text, ns: ns, selfClass: selfClass, templates: templates}
	t, _ := p.parseUnion()
	return normalizeType(t)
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
	p := &typeParser{src: text, ns: ns, selfClass: selfClass, templates: templates}
	t, end := p.parseUnion()
	return normalizeType(t), end
}

// ParsePHPDocTypeTag extracts the type from a PHPDoc tag value. It accepts
// both "@var Foo $x" and "@var $x Foo" shapes and ignores trailing prose.
func ParsePHPDocTypeTag(value string, ns *NamespaceInfo, selfClass string) Type {
	value = strings.TrimSpace(value)
	if value == "" {
		return Type{}
	}
	if strings.HasPrefix(value, "$") {
		idx := strings.IndexAny(value, " \t")
		if idx < 0 {
			return Type{}
		}
		value = strings.TrimSpace(value[idx:])
	}
	t, _ := ParseTypePrefix(value, ns, selfClass)
	return t
}

type typeParser struct {
	src       string
	pos       int
	ns        *NamespaceInfo
	templates map[string]bool
	selfClass string
}

func (p *typeParser) eof() bool {
	return p.pos >= len(p.src)
}

func (p *typeParser) skipSpace() {
	for !p.eof() {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *typeParser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

// parseUnion parses "intersection ('|' intersection)*" and returns the end
// offset of the consumed type expression.
func (p *typeParser) parseUnion() (Type, int) {
	var out Type
	start := p.pos
	first, end := p.parseIntersection()
	if first.IsUnknown() && end == start {
		return Type{}, start
	}
	out.Union = append(out.Union, first.Union...)
	lastEnd := end
	for {
		p.pos = lastEnd
		p.skipSpace()
		if p.peek() != '|' {
			break
		}
		p.pos++
		p.skipSpace()
		next, nextEnd := p.parseIntersection()
		if nextEnd == p.pos && next.IsUnknown() {
			break
		}
		out.Union = append(out.Union, next.Union...)
		lastEnd = nextEnd
	}
	return normalizeType(out), lastEnd
}

func (p *typeParser) parseIntersection() (Type, int) {
	first, end := p.parsePostfix()
	if end == p.pos && first.IsUnknown() {
		return Type{}, end
	}
	out := first
	lastEnd := end
	for {
		p.pos = lastEnd
		p.skipSpace()
		if p.peek() != '&' {
			break
		}
		p.pos++
		p.skipSpace()
		next, nextEnd := p.parsePostfix()
		if next.IsUnknown() && nextEnd == p.pos {
			break
		}
		out = intersectTypes(out, next)
		lastEnd = nextEnd
	}
	return out, lastEnd
}

func (p *typeParser) parsePostfix() (Type, int) {
	t, end := p.parsePrimary()
	for {
		p.pos = end
		p.skipSpace()
		if !strings.HasPrefix(p.src[p.pos:], "[]") {
			break
		}
		p.pos += 2
		t = Type{Union: []Conjunct{{Members: []NamedType{{
			Name:    "array",
			Builtin: true,
			Args:    []Type{t},
		}}}}}
		end = p.pos
	}
	return t, end
}

func (p *typeParser) parsePrimary() (Type, int) {
	p.skipSpace()
	if p.eof() {
		return Type{}, p.pos
	}
	switch p.peek() {
	case '?':
		p.pos++
		inner, end := p.parsePrimary()
		if inner.IsUnknown() {
			return Type{}, end
		}
		// Null carries no class information, so normalization drops it.
		return inner, end
	case '(':
		p.pos++
		inner, _ := p.parseUnion()
		p.skipSpace()
		if p.peek() == ')' {
			p.pos++
		}
		return inner, p.pos
	}
	return p.parseNamed()
}

func (p *typeParser) parseNamed() (Type, int) {
	p.skipSpace()
	start := p.pos
	for !p.eof() {
		ch := p.src[p.pos]
		if isNameChar(ch) {
			p.pos++
			continue
		}
		break
	}
	raw := p.src[start:p.pos]
	if raw == "" {
		return Type{}, start
	}
	named := p.resolveName(raw)

	p.skipSpace()
	if p.peek() == '<' {
		p.pos++
		for {
			p.skipSpace()
			arg, _ := p.parseUnion()
			if !arg.IsUnknown() {
				named.Args = append(named.Args, arg)
			}
			p.skipSpace()
			if p.peek() == ',' {
				p.pos++
				continue
			}
			if p.peek() == '>' {
				p.pos++
			}
			break
		}
	}

	if p.peek() == '{' {
		// Array shapes and object shapes are not supported yet: consume the
		// balanced braces and degrade to unknown instead of guessing "array".
		p.skipBalancedBraces()
		return Type{}, p.pos
	}

	return Type{Union: []Conjunct{{Members: []NamedType{named}}}}, p.pos
}

func (p *typeParser) skipBalancedBraces() {
	depth := 0
	for !p.eof() {
		switch p.src[p.pos] {
		case '{':
			depth++
		case '}':
			depth--
		}
		p.pos++
		if depth == 0 {
			return
		}
	}
}

func (p *typeParser) resolveName(raw string) NamedType {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(raw, "\\") {
		return NamedType{Name: strings.TrimPrefix(raw, "\\")}
	}
	switch {
	case raw == "$this" || raw == "self" || raw == "static":
		if p.selfClass != "" {
			return NamedType{Name: p.selfClass}
		}
		return NamedType{Name: lower}
	case raw == "parent":
		return NamedType{Name: "parent"}
	case strings.HasPrefix(raw, "namespace\\"):
		rest := strings.TrimPrefix(raw, "namespace\\")
		if p.ns != nil && p.ns.Namespace != "" {
			return NamedType{Name: p.ns.Namespace + "\\" + rest}
		}
		return NamedType{Name: rest}
	}

	if _, ok := builtinTypes[lower]; ok {
		return NamedType{Name: lower, Builtin: true}
	}

	if p.templates[raw] {
		return NamedType{Name: raw}
	}

	return NamedType{Name: resolveQualifiedName(raw, p.ns)}
}

func isNameChar(ch byte) bool {
	switch {
	case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		return true
	case ch == '_' || ch == '\\' || ch == '-' || ch == '$':
		return true
	}
	return false
}

func intersectTypes(left, right Type) Type {
	out := Type{}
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
	var out Type
	seen := make(map[string]struct{}, len(t.Union))
	for _, c := range t.Union {
		members := make([]NamedType, 0, len(c.Members))
		for _, m := range c.Members {
			if m.Name == "" || m.Name == "null" {
				continue
			}
			members = append(members, m)
		}
		if len(members) == 0 {
			continue
		}
		part := Conjunct{Members: members}
		key := Type{Union: []Conjunct{part}}.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out.Union = append(out.Union, part)
	}
	return out
}
