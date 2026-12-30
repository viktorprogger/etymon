package analysis

import (
	"sort"
	"strings"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// dependencyRecorder implements the full ResolutionLookup contract while
// recording every name a resolution pass consults. It never resolves anything
// itself, so the pass exercises the same lookup decisions as a real run.
type dependencyRecorder struct {
	deps map[string]struct{}
}

var _ ResolutionLookup = (*dependencyRecorder)(nil)

func (d *dependencyRecorder) record(name string) {
	if name != "" {
		d.deps[name] = struct{}{}
	}
}

func (d *dependencyRecorder) MethodReturnType(class, member string) (Type, bool) {
	d.record(class)
	return Type{}, false
}

func (d *dependencyRecorder) PropertyType(class, property string) (Type, bool) {
	d.record(class)
	return Type{}, false
}

func (d *dependencyRecorder) FunctionReturnType(function string) (Type, bool) {
	d.record(function)
	return Type{}, false
}

func (d *dependencyRecorder) HasMethod(class, member string) bool {
	d.record(class)
	return false
}

func (d *dependencyRecorder) HasProperty(class, property string) bool {
	d.record(class)
	return false
}

func (d *dependencyRecorder) ParentClass(class string) (string, bool) {
	d.record(class)
	return "", false
}

func (d *dependencyRecorder) Ancestors(class string) ([]string, bool) {
	d.record(class)
	return nil, false
}

func (d *dependencyRecorder) TemplateParamsOf(symbolName string) TemplateParams {
	d.record(symbolName)
	return nil
}

func (d *dependencyRecorder) TemplateArgsOf(symbolName string) TemplateArgs {
	d.record(symbolName)
	return nil
}

func (d *dependencyRecorder) ParamTypesOf(symbolName string) []CallParam {
	d.record(symbolName)
	return nil
}

func (d *dependencyRecorder) MethodOwner(class, member string) (owner, declared string, ok bool) {
	d.record(class)
	return "", "", false
}

func (d *dependencyRecorder) PropertyOwner(class, property string) (string, bool) {
	d.record(class)
	return "", false
}

// ResolveLocalUsageTypesWithDeps runs one local resolution pass and also
// returns the dependency names that Pass 2 must wait for. The dependency
// recorder never resolves lookups, so the rewritten symbols match
// ResolveLocalUsageTypes while collecting AST dependencies during that same
// traversal instead of walking the tree a second time.
func ResolveLocalUsageTypesWithDeps(doc *Document, symbols []Symbol) ([]Symbol, []string) {
	recorder := &dependencyRecorder{deps: make(map[string]struct{})}
	deps := newDependencySet()
	scan := newASTDependencyCollector(deps, doc, symbols, fileTemplateNames(symbols), true)
	r, out := resolveUsageTypesWithDependencyScan(doc, symbols, recorder, scan)
	names, excluded, propertyTemplates := finalizeTypeDependencies(deps, r, recorder.deps, symbols, scan.excluded(), scan.templates, scan.propertyTemplates)
	return sanitizeSymbolDependencyMetadata(out, excluded, propertyTemplates), names
}

// sanitizeSymbolDependencyMetadata returns symbols whose ReturnType and
// DeclaredType cannot make storage derive dependency-ineligible names. Storage
// adds a file_deps row for every name Type.TopLevelClassNames reports, and that
// method skips Builtin members. PHPDoc pseudo-types and typed-expression
// fragments (for example `0`, `positive-int`, `non-zero-int`, `-1`,
// `never-return`, `non-falsy-string`, `4-byte`, `OCI-Collection`), template
// parameter names and the resolved names of PHPDoc prose tokens parse as named
// types and would otherwise reach persisted dependencies even though the
// dependency collector rejects them. Marking those members Builtin on an
// independent copy prevents the leak while leaving Name and Args untouched, so
// Type.String() still renders the stored metadata spelling byte-for-byte.
// excluded carries the resolved names the PHPDoc pass rejected as prose, so
// only genuinely prose-derived metadata is neutralized: code and native types
// with lowercase class names are never blanket-filtered. propertyTemplates
// carries the docblock template parameters in scope for each property keyed by
// the property symbol's Range.StartByte, including constructor templates for
// promoted properties.
// Input symbols and their type slices are never mutated.
func sanitizeSymbolDependencyMetadata(symbols []Symbol, excluded map[string]struct{}, propertyTemplates map[uint32]map[string]struct{}) []Symbol {
	classTemplates := classTemplateNames(symbols)
	var out []Symbol
	for i := range symbols {
		sym := symbols[i]
		templates := symbolTemplateNames(sym, classTemplates, propertyTemplates)
		returnType, returnChanged := neutralizeDependencyTypeMembers(sym.ReturnType, templates, excluded)
		declaredType, declaredChanged := neutralizeDependencyTypeMembers(sym.DeclaredType, templates, excluded)
		if out == nil {
			if !returnChanged && !declaredChanged {
				continue
			}
			out = make([]Symbol, len(symbols))
			copy(out, symbols[:i])
		}
		if returnChanged {
			sym.ReturnType = returnType
		}
		if declaredChanged {
			sym.DeclaredType = declaredType
		}
		out[i] = sym
	}
	if out == nil {
		return symbols
	}
	return out
}

// dependencyIneligibleNamedType reports whether TopLevelClassNames would treat
// m as a class-like dependency while the collector rejects it: because
// normalizeDependencyName rejects its name, because the name is a template
// parameter in scope for the owning symbol, or because it is a resolved PHPDoc
// prose name. Type markers and already-builtin members are skipped by
// TopLevelClassNames, so they are left untouched to preserve resolution
// behavior.
func dependencyIneligibleNamedType(m NamedType, templates, excluded map[string]struct{}) bool {
	if m.Builtin || m.Name == "" || isTypeMarker(m.Name) {
		return false
	}
	if _, ok := templates[m.Name]; ok {
		return true
	}
	if _, ok := excluded[m.Name]; ok {
		return true
	}
	_, ok := normalizeDependencyName(m.Name)
	return !ok
}

// neutralizeDependencyTypeMembers returns t unchanged when it contains no
// dependency-ineligible member; otherwise it returns a fully independent deep
// copy with those members marked Builtin.
func neutralizeDependencyTypeMembers(t Type, templates, excluded map[string]struct{}) (Type, bool) {
	if !typeHasDependencyIneligibleMember(t, templates, excluded) {
		return t, false
	}
	return neutralizeDependencyTypeMembersCopy(t, templates, excluded), true
}

func typeHasDependencyIneligibleMember(t Type, templates, excluded map[string]struct{}) bool {
	for _, c := range t.Union {
		for _, m := range c.Members {
			if dependencyIneligibleNamedType(m, templates, excluded) {
				return true
			}
			for _, arg := range m.Args {
				if typeHasDependencyIneligibleMember(arg, templates, excluded) {
					return true
				}
			}
		}
	}
	return false
}

func neutralizeDependencyTypeMembersCopy(t Type, templates, excluded map[string]struct{}) Type {
	if len(t.Union) == 0 {
		return t
	}
	union := make([]Conjunct, len(t.Union))
	for i, c := range t.Union {
		members := make([]NamedType, len(c.Members))
		for j, m := range c.Members {
			nm := m
			if len(m.Args) > 0 {
				nm.Args = make([]Type, len(m.Args))
				for k, arg := range m.Args {
					nm.Args[k] = neutralizeDependencyTypeMembersCopy(arg, templates, excluded)
				}
			}
			if dependencyIneligibleNamedType(m, templates, excluded) {
				nm.Builtin = true
			}
			members[j] = nm
		}
		union[i] = Conjunct{Members: members}
	}
	return Type{Union: union}
}

// classTemplateNames maps the lowercased name of every class-like declaration
// that declares template parameters to the set of those parameter names.
// Methods and properties inherit their parent declaration's parameters through
// symbolTemplateNames, so dependency collection and metadata sanitization agree
// on which metadata members name a template parameter.
func classTemplateNames(symbols []Symbol) map[string]map[string]struct{} {
	classTemplates := make(map[string]map[string]struct{})
	for _, s := range symbols {
		if !isClassLikeKind(s.Kind) || s.Name == "" || len(s.TemplateParams) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(s.TemplateParams))
		for _, param := range s.TemplateParams {
			if param.Name != "" {
				set[param.Name] = struct{}{}
			}
		}
		if len(set) > 0 {
			classTemplates[strings.ToLower(s.Name)] = set
		}
	}
	return classTemplates
}

// symbolTemplateNames returns the template parameter names in scope for one
// symbol: its own parameters plus, for methods and properties, the parameters
// of the class-like declaration named by ParentName, and for properties the
// template parameters its docblock scope declares (own inline docblock plus,
// for promoted constructor parameters, the enclosing constructor docblock).
// The property set is keyed by the property symbol's Range.StartByte, so it
// scopes only that property and never leaks to unrelated symbols.
func symbolTemplateNames(s Symbol, classTemplates map[string]map[string]struct{}, propertyTemplates map[uint32]map[string]struct{}) map[string]struct{} {
	own := make(map[string]struct{}, len(s.TemplateParams))
	for _, param := range s.TemplateParams {
		if param.Name != "" {
			own[param.Name] = struct{}{}
		}
	}
	merge := func(set map[string]struct{}) {
		for name := range set {
			own[name] = struct{}{}
		}
	}
	if (s.Kind == SymbolKindMethod || s.Kind == SymbolKindProperty) && s.ParentName != "" {
		merge(classTemplates[strings.ToLower(s.ParentName)])
	}
	if s.Kind == SymbolKindProperty {
		merge(propertyTemplates[s.Range.StartByte])
	}
	return own
}

// CollectTypeDependencies returns every declaration-relevant name whose
// declaration can influence Pass 2 for this file: class-like references from
// code and PHPDoc, function-call candidates, receiver/lookup targets consulted
// during resolution, signature type classes (including generic arguments,
// template bounds and template arguments), parent/interface edges, and the
// traits referenced by trait uses and trait adaptations. It applies the same
// eligibility policy as ResolveLocalUsageTypesWithDeps, so both entry points
// agree for identical inputs.
func CollectTypeDependencies(doc *Document, symbols []Symbol) []string {
	recorder := &dependencyRecorder{deps: make(map[string]struct{})}
	r, _ := resolveUsageTypes(doc, symbols, recorder)
	deps, _, _ := collectTypeDependencies(doc, r, recorder.deps, symbols)
	return deps
}

// dependencySet applies the single file_deps eligibility policy. Only names
// that could match a declaration lookup are kept: class-like and function
// names, including retained stub/external targets. Member names, locals,
// constants, keywords, magic constants, prose and malformed fragments are
// rejected, and `Owner::member` references fold to their owner declaration.
type dependencySet struct {
	names map[string]struct{}
}

func newDependencySet() *dependencySet {
	return &dependencySet{names: make(map[string]struct{})}
}

func (d *dependencySet) record(raw string) {
	name, ok := normalizeDependencyName(raw)
	if !ok {
		return
	}
	d.names[name] = struct{}{}
}

// addTypeClasses records the class-like names of t, skipping template
// parameters in scope for the owning symbol and the resolved PHPDoc names the
// docblock pass rejected as prose. The same two sets drive metadata
// sanitization, so collected dependencies and persisted metadata agree.
func (d *dependencySet) addTypeClasses(t Type, templates, excluded map[string]struct{}) {
	for _, name := range t.AllClassNames() {
		if _, isTemplate := templates[name]; isTemplate {
			continue
		}
		if _, isProse := excluded[name]; isProse {
			continue
		}
		d.record(name)
	}
}

func (d *dependencySet) sorted() []string {
	out := make([]string, 0, len(d.names))
	for name := range d.names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// normalizeDependencyName canonicalizes one candidate the same way declaration
// and storage lookups do (leading global separator removed, no surrounding
// trivia) and rejects anything that cannot be a declaration name.
func normalizeDependencyName(raw string) (string, bool) {
	name := canonicalNamespaceText(raw)
	if name == "" {
		return "", false
	}
	if idx := strings.Index(name, "::"); idx >= 0 {
		name = name[:idx]
		if name == "" {
			return "", false
		}
	}
	segments := strings.Split(name, `\`)
	for _, segment := range segments {
		if !validDependencySegment(segment) {
			return "", false
		}
	}
	if isReservedDependencyLeaf(segments[len(segments)-1]) {
		return "", false
	}
	return name, true
}

func validDependencySegment(segment string) bool {
	if segment == "" {
		return false
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if c >= 0x80 {
			continue
		}
		switch {
		case c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
			continue
		case i > 0 && c >= '0' && c <= '9':
			continue
		default:
			return false
		}
	}
	return true
}

// isReservedDependencyLeaf rejects relative type markers, PHP literal keywords,
// language constructs and magic constants that can surface as bare tokens in
// usages and call candidates: `isset($x)` and parse-recovery fragments such as
// `if($x)` are function-call lookups but never declarations. The comparison is
// case-insensitive and applies to the leaf segment, so `App\ISSET` is rejected
// as well. Soft and semi-reserved words that PHP still allows as declaration
// names (`fn`, `readonly`, `enum`, `from`) and ordinary identifiers such as
// `count`, `sprintf` or `is_string` remain legal declaration segments.
func isReservedDependencyLeaf(segment string) bool {
	switch strings.ToLower(segment) {
	case "self", "static", "parent",
		"true", "false", "null",
		// Language constructs and control keywords.
		"abstract", "and", "array", "as", "break", "callable", "case", "catch",
		"class", "clone", "const", "continue", "declare", "default", "die", "do",
		"echo", "else", "elseif", "empty", "enddeclare", "endfor", "endforeach",
		"endif", "endswitch", "endwhile", "eval", "exit", "extends", "final",
		"finally", "for", "foreach", "function", "global", "goto", "if",
		"implements", "include", "include_once", "instanceof", "insteadof",
		"interface", "isset", "list", "match", "namespace", "new", "or",
		"print", "private", "protected", "public", "require", "require_once",
		"return", "switch", "throw", "trait", "try", "unset", "use", "var",
		"while", "xor", "yield", "__halt_compiler",
		// Magic constants.
		"__dir__", "__file__", "__line__", "__class__", "__function__",
		"__method__", "__namespace__", "__trait__", "__property__":
		return true
	}
	return false
}

func collectTypeDependencies(doc *Document, r *localResolver, recorderDeps map[string]struct{}, symbols []Symbol) ([]string, map[string]struct{}, map[uint32]map[string]struct{}) {
	deps := newDependencySet()
	// The PHPDoc pass runs first: its AST walk is the only place that knows
	// which resolved names came from prose tokens and which template
	// parameters a docblock declares. Symbol metadata references and the
	// resolver/recorder names below apply those same sets, so prose and
	// template references leak neither from symbol metadata nor from the
	// declaration lookups the resolution pass consulted.
	excluded, templates, propertyTemplates := collectASTDependencies(deps, doc, symbols, fileTemplateNames(symbols))
	return finalizeTypeDependencies(deps, r, recorderDeps, symbols, excluded, templates, propertyTemplates)
}

// finalizeTypeDependencies combines already scanned AST dependencies with
// resolver, lookup-recorder and symbol metadata dependencies using the same
// eligibility policy for both the standalone and integrated scanning paths.
// templates is the file-wide set of declared template parameter names, and
// propertyTemplates scopes each property's docblock templates (including an
// enclosing constructor's for promoted parameters) to that property for
// symbol metadata.
func finalizeTypeDependencies(deps *dependencySet, r *localResolver, recorderDeps map[string]struct{}, symbols []Symbol, excluded, templates map[string]struct{}, propertyTemplates map[uint32]map[string]struct{}) ([]string, map[string]struct{}, map[uint32]map[string]struct{}) {
	declared := declaredDependencyNames(symbols)
	if r != nil {
		for name := range r.deps {
			recordResolverDependency(deps, name, templates, excluded, declared)
		}
	}
	for name := range recorderDeps {
		recordResolverDependency(deps, name, templates, excluded, declared)
	}
	collectSymbolDependencies(deps, symbols, excluded, propertyTemplates)
	return deps.sorted(), excluded, propertyTemplates
}

// recordResolverDependency records one name the resolution pass consulted while
// inferring receivers, after applying the same eligibility policy as symbol and
// AST collection. Resolver lookups can consult names that are not declarations
// at all: a receiver typed with a class template parameter looks up the bare
// template name (`T`), and a receiver typed from a PHPDoc prose token looks up
// the resolved name the docblock pass rejected (`App\data`). Both are filtered
// here so they never reach file_deps. Qualified class/function targets stay
// dependencies even when their leaf segment matches a template name, and a name
// this file declares itself is never dropped.
func recordResolverDependency(deps *dependencySet, raw string, templates, excluded, declared map[string]struct{}) {
	name, ok := normalizeDependencyName(raw)
	if !ok {
		return
	}
	if _, isDeclared := declared[name]; !isDeclared {
		if _, isTemplate := templates[name]; isTemplate {
			return
		}
		if _, isProse := excluded[name]; isProse {
			return
		}
	}
	deps.names[name] = struct{}{}
}

// fileTemplateNames seeds the file-wide set of template parameter names from
// the extracted symbols (classes, interfaces, traits, enums, functions and
// methods). The PHPDoc scan then unions the templates every docblock it visits
// declares, which also covers declarations without a symbol of their own such
// as methods of anonymous classes. A bare template reference in metadata or in
// a resolver lookup always spells a parameter declared by one of those blocks.
func fileTemplateNames(symbols []Symbol) map[string]struct{} {
	names := make(map[string]struct{})
	for _, s := range symbols {
		for _, param := range s.TemplateParams {
			if param.Name != "" {
				names[param.Name] = struct{}{}
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// declaredDependencyNames returns the normalized names this file declares as
// schedulable dependencies, so resolver deps on a same-named local declaration
// are never filtered away.
func declaredDependencyNames(symbols []Symbol) map[string]struct{} {
	names := make(map[string]struct{})
	for _, raw := range DeclaredDependencyNames(symbols) {
		if name, ok := normalizeDependencyName(raw); ok {
			names[name] = struct{}{}
		}
	}
	return names
}

// collectSymbolDependencies adds declaration metadata references from the
// extracted symbols: signature/PHPDoc type classes, template bounds and
// arguments, parent/interface edges, and trait-use relationships.
func collectSymbolDependencies(deps *dependencySet, symbols []Symbol, excluded map[string]struct{}, propertyTemplates map[uint32]map[string]struct{}) {
	classTemplates := classTemplateNames(symbols)

	for _, s := range symbols {
		typeTemplates := symbolTemplateNames(s, classTemplates, propertyTemplates)

		deps.addTypeClasses(s.ReturnType, typeTemplates, excluded)
		deps.addTypeClasses(s.DeclaredType, typeTemplates, excluded)
		for _, iface := range s.Interfaces {
			deps.record(iface)
		}
		if s.ParentName != "" && (isClassLikeKind(s.Kind) || isTraitRelationshipKind(s.Kind)) {
			deps.record(s.ParentName)
		}
		for _, param := range ParseCallParams(s.ParamTypes) {
			deps.addTypeClasses(param.Type, typeTemplates, excluded)
		}
		for _, param := range s.TemplateParams {
			deps.addTypeClasses(param.Bound, typeTemplates, excluded)
		}
		for _, arg := range ParseTemplateArgs(s.TemplateArgs) {
			deps.addTypeClasses(arg, typeTemplates, excluded)
		}
	}
}

func isDependencyClassNameNode(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	switch n.KindId() {
	case kindIDName, kindIDQualifiedName, kindIDRelativeName:
		return true
	}
	return false
}

// astDependencyCollector centralizes AST dependency collection for both the
// standalone reference walk (CollectTypeDependencies) and the Pass 1
// resolution walk (ResolveLocalUsageTypesWithDeps). The local node handling,
// subtree-pruning rules, PHPDoc scanning and context resolution are shared so
// both entry points stay behaviorally identical. In integrated mode the
// resolver invokes scanNode on each node it visits, and pruneChild records the
// child subtrees the standalone walk would not descend into so resolver
// traversal of those subtrees does not collect dependencies.
type astDependencyCollector struct {
	deps              *dependencySet
	doc               *Document
	root              *treesitter.Node
	content           []byte
	contexts          []phpDocNamespaceContext
	docScan           *docBlockDependencyScan
	templates         map[string]struct{}
	propertyTemplates map[uint32]map[string]struct{}
	integrated        bool
	pruned            map[uintptr]struct{}
	mute              int
}

func newASTDependencyCollector(deps *dependencySet, doc *Document, symbols []Symbol, fileTemplates map[string]struct{}, integrated bool) *astDependencyCollector {
	templates := fileTemplates
	if templates == nil {
		templates = make(map[string]struct{})
	}
	c := &astDependencyCollector{
		deps:              deps,
		doc:               doc,
		templates:         templates,
		propertyTemplates: make(map[uint32]map[string]struct{}),
		integrated:        integrated,
	}
	if integrated {
		c.pruned = make(map[uintptr]struct{})
	}
	if doc == nil || doc.Tree == nil {
		return c
	}
	root := doc.Tree.RootNode()
	if root == nil {
		return c
	}
	c.root = root
	c.content = doc.Content
	c.contexts = phpDocNamespaceContextsFromDoc(doc)
	c.docScan = &docBlockDependencyScan{
		deps:         deps,
		contexts:     c.contexts,
		declarations: fileClassLikeDeclarations(symbols),
		allowed:      make(map[string]struct{}),
		prose:        make(map[string]struct{}),
		templates:    templates,
	}
	return c
}

// excluded returns the resolved PHPDoc names no eligible reference reached.
// The standalone path keeps returning a nil map until the document tree is
// available, matching the original collector contract.
func (c *astDependencyCollector) excluded() map[string]struct{} {
	if c.docScan == nil {
		return nil
	}
	return c.docScan.excluded()
}

// consumePruned reports whether n roots a subtree the standalone collector
// would not visit, consuming the marker so resolver traversal mutes collection
// for that entire subtree.
func (c *astDependencyCollector) consumePruned(n *treesitter.Node) bool {
	if !c.integrated || n == nil || c.mute > 0 || c.pruned == nil {
		return false
	}
	id := n.Id()
	if _, ok := c.pruned[id]; !ok {
		return false
	}
	delete(c.pruned, id)
	return true
}

// walkStandalone performs a full recursive dependency scan over n's subtree
// using the standalone collector rules. It is used by the reference walk and
// to cover regions the resolver's custom walkers skip.
func (c *astDependencyCollector) walkStandalone(n *treesitter.Node) {
	if n == nil {
		return
	}
	c.scanNodeWithKind(n, n.KindId(), true)
}

// scanIntegratedNode handles the local dependency effects of one node the
// resolver visits, recording which child subtrees the standalone walk prunes.
func (c *astDependencyCollector) scanIntegratedNode(n *treesitter.Node) {
	if n == nil || !c.integrated || c.mute > 0 {
		return
	}
	c.scanNodeWithKind(n, n.KindId(), false)
}

// scanIntegratedNodeWithKind is scanIntegratedNode with the caller's already
// computed node kind ID, avoiding a repeated Cgo kind lookup.
func (c *astDependencyCollector) scanIntegratedNodeWithKind(n *treesitter.Node, kindID uint16) {
	if n == nil || !c.integrated || c.mute > 0 {
		return
	}
	c.scanNodeWithKind(n, kindID, false)
}

func (c *astDependencyCollector) processChild(child *treesitter.Node, recursive bool) {
	if recursive {
		c.walkStandalone(child)
	}
}

func (c *astDependencyCollector) pruneChild(child *treesitter.Node, recursive bool) {
	if !recursive && c.integrated && child != nil && c.pruned != nil {
		c.pruned[child.Id()] = struct{}{}
	}
}

func (c *astDependencyCollector) pruneChildren(n *treesitter.Node) {
	if !c.integrated || c.pruned == nil || n == nil {
		return
	}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c.pruneChild(n.NamedChild(i), false)
	}
}

func (c *astDependencyCollector) contextAt(n *treesitter.Node) *NamespaceInfo {
	if n == nil {
		return newEmptyNamespaceInfo()
	}
	info := phpDocNamespaceContextAt(c.contexts, int(n.StartByte())) //nolint:gosec // tree-sitter positions are non-negative
	if info == nil {
		return newEmptyNamespaceInfo()
	}
	return info
}

func (c *astDependencyCollector) addClassName(n *treesitter.Node) {
	raw := nodeText(n, c.content)
	if raw == "" {
		return
	}
	resolver := &localResolver{ns: c.contextAt(n)}
	c.deps.record(resolver.resolveClassNameRef(raw))
}

// scanNode applies the standalone collector's handling for one node. When
// recursive is true it walks every child the standalone walk would visit;
// otherwise (integrated resolver mode) it records the exact local effects and
// marks pruned child subtrees so later resolver traversal does not collect
// dependencies the standalone walk would have skipped.
func (c *astDependencyCollector) scanNodeWithKind(n *treesitter.Node, kindID uint16, recursive bool) {
	if n == nil {
		return
	}
	content := c.content
	switch kindID {
	case kindIDNamespaceUseDeclaration:
		// Import declarations are not references; used aliases resolve to
		// their targets at the reference site, and `use const` never has a
		// declaration dependency kind. Comments inside them are pruned too.
		if !recursive {
			c.pruneChildren(n)
		}
		return
	case kindIDBaseClause, kindIDClassInterfaceClause:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if isDependencyClassNameNode(child) {
				c.addClassName(child)
				c.pruneChild(child, recursive)
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDNamedType:
		c.addClassName(n)
		if !recursive {
			c.pruneChildren(n)
		}
		return
	case kindIDObjectCreationExpression:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			switch {
			case isDependencyClassNameNode(child):
				c.addClassName(child)
				c.pruneChild(child, recursive)
			case child != nil && child.KindId() == kindIDRelativeScope:
				// self/static/parent class references are resolved through
				// the local declaration or its parent edge.
				c.pruneChild(child, recursive)
			default:
				c.processChild(child, recursive)
			}
		}
		return
	case kindIDClassConstantAccessExpression:
		// The first named child is the class scope; the remaining named
		// children are constant/member names and never dependencies.
		count := n.NamedChildCount()
		if count == 0 {
			return
		}
		scope := n.NamedChild(0)
		switch {
		case isDependencyClassNameNode(scope):
			c.addClassName(scope)
			c.pruneChild(scope, recursive)
		case scope != nil && scope.KindId() != kindIDRelativeScope:
			c.processChild(scope, recursive)
		default:
			c.pruneChild(scope, recursive)
		}
		if !recursive {
			for i := uint(1); i < count; i++ {
				c.pruneChild(n.NamedChild(i), recursive)
			}
		}
		return
	case kindIDScopedCallExpression:
		scope := childByFieldID(n, fieldIDScope)
		switch {
		case isDependencyClassNameNode(scope):
			c.addClassName(scope)
			c.pruneChild(scope, recursive)
		case scope != nil && scope.KindId() != kindIDRelativeScope:
			c.processChild(scope, recursive)
		case scope != nil:
			c.pruneChild(scope, recursive)
		}
		nameNode := childByFieldID(n, fieldIDName)
		c.pruneChild(nameNode, recursive)
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if child == nil || child.Id() == nodeID(scope) || child.Id() == nodeID(nameNode) {
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDScopedPropertyAccessExpression:
		scope := childByFieldID(n, fieldIDScope)
		switch {
		case isDependencyClassNameNode(scope):
			c.addClassName(scope)
			c.pruneChild(scope, recursive)
		case scope != nil && scope.KindId() != kindIDRelativeScope:
			c.processChild(scope, recursive)
		case scope != nil:
			c.pruneChild(scope, recursive)
		}
		if !recursive {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				child := n.NamedChild(i)
				if child == nil || child.Id() == nodeID(scope) {
					continue
				}
				c.pruneChild(child, recursive)
			}
		}
		return
	case kindIDMemberCallExpression, kindIDNullsafeMemberCallExpression,
		kindIDMemberAccessExpression, kindIDNullsafeMemberAccessExpression:
		nameNode := childByFieldID(n, fieldIDName)
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if child != nil && nameNode != nil && child.Id() == nameNode.Id() {
				c.pruneChild(child, recursive)
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDAttribute:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if isDependencyClassNameNode(child) {
				c.addClassName(child)
				c.pruneChild(child, recursive)
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDUseDeclaration:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if isDependencyClassNameNode(child) {
				c.addClassName(child)
				c.pruneChild(child, recursive)
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDUseInsteadOfClause:
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if isDependencyClassNameNode(child) {
				c.addClassName(child)
				c.pruneChild(child, recursive)
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDBinaryExpression:
		op := childByFieldID(n, fieldIDOperator)
		right := childByFieldID(n, fieldIDRight)
		if op != nil && right != nil &&
			strings.EqualFold(nodeText(op, content), "instanceof") &&
			isDependencyClassNameNode(right) {
			c.addClassName(right)
		}
		if recursive {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				c.walkStandalone(n.NamedChild(i))
			}
		}
		return
	case kindIDFunctionCallExpression:
		fn := childByFieldID(n, fieldIDFunction)
		args := childByFieldID(n, fieldIDArguments)
		if fn != nil {
			switch fn.KindId() {
			case kindIDName, kindIDQualifiedName, kindIDRelativeName:
				info := c.contextAt(fn)
				for _, candidate := range FunctionCallCandidates(info, nodeText(fn, content)) {
					c.deps.record(candidate)
				}
				c.pruneChild(fn, recursive)
			default:
				c.processChild(fn, recursive)
			}
		}
		if args != nil {
			c.processChild(args, recursive)
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			child := n.NamedChild(i)
			if child == nil || child.Id() == nodeID(fn) || child.Id() == nodeID(args) {
				continue
			}
			c.processChild(child, recursive)
		}
		return
	case kindIDPropertyDeclaration:
		recordPropertyDocblockTemplates(n, c.doc, c.propertyTemplates)
		if recursive {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				c.walkStandalone(n.NamedChild(i))
			}
		}
		return
	case kindIDPropertyPromotionParameter:
		recordPromotedPropertyDocblockTemplates(n, c.doc, c.propertyTemplates)
		if recursive {
			count := n.NamedChildCount()
			for i := uint(0); i < count; i++ {
				c.walkStandalone(n.NamedChild(i))
			}
		}
		return
	case kindIDComment:
		c.docScan.collectComment(n, c.doc)
		if !recursive {
			c.pruneChildren(n)
		}
		return
	default:
		if !recursive {
			return
		}
		count := n.NamedChildCount()
		for i := uint(0); i < count; i++ {
			c.walkStandalone(n.NamedChild(i))
		}
	}
}

// collectASTDependencies performs one bounded tree walk over declaration
// reference positions: class-name contexts, function-call candidates and
// PHPDoc type tags. Member names, local variables, constants, expressions and
// prose are intentionally not collected. It returns the resolved names the
// PHPDoc pass rejected as prose so the metadata handoff can neutralize exactly
// those names without a second tree walk, together with every template
// parameter name the docblocks encountered declare (fileTemplates, seeded from
// the extracted symbols) so the resolver dependency filter can drop bare
// template references. It also returns the per-property template parameters
// in scope for each property (its own docblock plus, for promoted constructor
// parameters, the enclosing constructor docblock), keyed by the property
// variable_name start byte, so metadata neutralization stays scoped to that
// property.
func collectASTDependencies(deps *dependencySet, doc *Document, symbols []Symbol, fileTemplates map[string]struct{}) (excluded, templates map[string]struct{}, propertyTemplates map[uint32]map[string]struct{}) {
	scan := newASTDependencyCollector(deps, doc, symbols, fileTemplates, false)
	if scan.root != nil {
		scan.walkStandalone(scan.root)
	}
	return scan.excluded(), scan.templates, scan.propertyTemplates
}

// recordPropertyDocblockTemplates maps each property declared by a
// property_declaration node to the template parameters that property's own
// docblock declares. Keys are the variable_name start bytes, which match the
// extracted property symbol's Range.StartByte, so a docblock-scoped template
// name only neutralizes that property's metadata and never same-named class
// types on unrelated symbols.
func recordPropertyDocblockTemplates(decl *treesitter.Node, doc *Document, out map[uint32]map[string]struct{}) {
	if decl == nil || doc == nil {
		return
	}
	params := ExtractTemplateParams(precedingDocComment(decl, doc))
	if len(params) == 0 {
		return
	}
	names := make(map[string]struct{}, len(params))
	for _, param := range params {
		if param.Name != "" {
			names[param.Name] = struct{}{}
		}
	}
	if len(names) == 0 {
		return
	}
	count := decl.NamedChildCount()
	for i := uint(0); i < count; i++ {
		elem := decl.NamedChild(i)
		if elem == nil || elem.KindId() != kindIDPropertyElement {
			continue
		}
		name := childByFieldID(elem, fieldIDName)
		if name == nil {
			continue
		}
		start := uint32(name.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
		out[start] = names
	}
}

// recordPromotedPropertyDocblockTemplates maps each promoted constructor
// parameter to the template parameters in scope for its property symbol: the
// templates its own inline docblock declares plus those of the enclosing
// constructor's docblock. Keys are the variable_name start bytes, matching the
// extracted property symbol's Range.StartByte. Class-level templates merge
// separately in symbolTemplateNames, and keying by this parameter's range keeps
// constructor method templates off unrelated properties and symbols.
func recordPromotedPropertyDocblockTemplates(param *treesitter.Node, doc *Document, out map[uint32]map[string]struct{}) {
	if param == nil || doc == nil {
		return
	}
	names := make(map[string]struct{})
	add := func(comment string) {
		for _, template := range ExtractTemplateParams(comment) {
			if template.Name != "" {
				names[template.Name] = struct{}{}
			}
		}
	}
	// The promoted parameter's own inline docblock precedes the parameter node.
	add(precedingDocComment(param, doc))
	if ctor := enclosingConstructorDeclaration(param, doc); ctor != nil {
		add(precedingDocComment(ctor, doc))
	}
	if len(names) == 0 {
		return
	}
	name := childByFieldID(param, fieldIDName)
	if name == nil {
		return
	}
	start := uint32(name.StartByte()) //nolint:gosec // tree-sitter positions are non-negative
	out[start] = names
}

func nodeID(n *treesitter.Node) uintptr {
	if n == nil {
		return 0
	}
	return n.Id()
}

// docBlockDependencyScan carries the file-scoped state of the PHPDoc dependency
// pass. Besides recording eligible class-like references it remembers which
// resolved names were reached only through prose tokens, so the metadata
// handoff can neutralize exactly those names after the single AST walk.
//
// A name reached by an eligible raw reference is never treated as prose, so a
// tag that contains both a bare prose word and an explicit qualified reference
// to the same resolved FQN keeps the dependency and the metadata member.
type docBlockDependencyScan struct {
	deps         *dependencySet
	contexts     []phpDocNamespaceContext
	declarations map[string]struct{} // lowercased class-like FQNs declared by this file
	allowed      map[string]struct{} // resolved names reached through an eligible raw token
	prose        map[string]struct{} // resolved names reached through a prose raw token
	templates    map[string]struct{} // template parameter names docblocks in this file declare
}

// excluded returns the resolved PHPDoc names that no eligible reference reached.
func (s *docBlockDependencyScan) excluded() map[string]struct{} {
	out := make(map[string]struct{}, len(s.prose))
	for name := range s.prose {
		if _, ok := s.allowed[name]; ok {
			continue
		}
		out[name] = struct{}{}
	}
	return out
}

// collectComment resolves class names in supported PHPDoc type tags through the
// canonical tag grammar, which ignores tag descriptions and prose. Only doc
// comment nodes from the AST are consulted, so docblock-like text inside
// strings or ordinary comments is never treated as a reference. The canonical
// parser's name tokens decide whether each reference is class-like or prose;
// the tags themselves are never re-parsed here.
func (s *docBlockDependencyScan) collectComment(comment *treesitter.Node, doc *Document) {
	text := nodeText(comment, doc.Content)
	if !strings.HasPrefix(strings.TrimSpace(text), "/**") {
		return
	}
	templates := docBlockTemplateNames(comment, text, doc)
	for name := range templates {
		s.templates[name] = struct{}{}
	}
	info := phpDocNamespaceContextAt(s.contexts, int(comment.StartByte())) //nolint:gosec // tree-sitter positions are non-negative
	if info == nil {
		info = newEmptyNamespaceInfo()
	}
	data, spans := scanCommentPhpDocTags(text)
	for _, span := range spans {
		if !isSupportedPhpDocTypeTag(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		result, ok := phpDocParseTagValue(span.Name, value, false)
		if !ok || !result.HasType {
			continue
		}
		typ, overflowed := phpDocResolveTypeNode(result.Type, info, "", templates)
		if overflowed {
			continue
		}
		eligible, prose := phpDocTokenEligibility(result.Names, value, info, templates, s.declarations)
		for _, name := range typ.AllClassNames() {
			if _, isTemplate := templates[name]; isTemplate {
				continue
			}
			if _, isProse := prose[name]; isProse {
				if _, ok := eligible[name]; !ok {
					s.prose[name] = struct{}{}
					continue
				}
			}
			s.allowed[name] = struct{}{}
			s.deps.record(name)
		}
	}
}

// phpDocTokenEligibility partitions the canonical name tokens of one tag value
// into resolved names reached by class-like references and resolved names
// reached by bare lowercase words that PHPDoc prose, HTML fragments and
// pseudo-types produce. Each token is resolved through the canonical resolver
// as a single name node, so alias, namespace and template handling stay in one
// place.
func phpDocTokenEligibility(tokens []phpDocNameToken, value string, info *NamespaceInfo, templates map[string]bool, declarations map[string]struct{}) (eligible, prose map[string]struct{}) {
	eligible = make(map[string]struct{}, len(tokens))
	prose = make(map[string]struct{})
	for _, tok := range tokens {
		if tok.Start < 0 || tok.Start >= tok.End || tok.End > len(value) {
			continue
		}
		raw := value[tok.Start:tok.End]
		typ, overflowed := phpDocResolveTypeNode(&phpDocTypeNode{Kind: phpDocNodeName, Name: raw}, info, "", templates)
		if overflowed {
			continue
		}
		target := prose
		if phpDocRawNameEligible(raw, info, declarations) {
			target = eligible
		}
		for _, name := range typ.AllClassNames() {
			target[name] = struct{}{}
		}
	}
	return eligible, prose
}

// phpDocRawNameEligible reports whether one raw PHPDoc type-name token can
// reference a class-like declaration. Qualified, global and namespace-relative
// names, imported class aliases, and every spelling that is not a bare
// lowercase ASCII word (mixed case, uppercase, underscores, digits) are
// class-like references. A bare lowercase word is the shape PHPDoc prose, HTML
// tags and pseudo-types produce (`value`, `data`, `number`, `long`, `b`, `p`),
// so it is eligible only when this file declares that class-like name or the
// word is a PHP runtime/extension class whose declaration spelling is lowercase.
func phpDocRawNameEligible(raw string, info *NamespaceInfo, declarations map[string]struct{}) bool {
	if raw == "" {
		return false
	}
	if strings.Contains(raw, `\`) {
		return true
	}
	if _, ok := namespaceClassAlias(info, raw); ok {
		return true
	}
	if !isBareLowercaseWord(raw) {
		return true
	}
	if _, ok := declarations[strings.ToLower(strings.TrimPrefix(resolveQualifiedName(raw, info), `\`))]; ok {
		return true
	}
	_, ok := lowercaseRuntimeClassNames[raw]
	return ok
}

// isBareLowercaseWord reports whether s is a non-empty run of lowercase ASCII
// letters, the only shape PHPDoc prose words and HTML tags share.
func isBareLowercaseWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// lowercaseRuntimeClassNames lists PHP runtime and extension classes whose
// canonical declaration spelling is a bare lowercase word, so a bare lowercase
// PHPDoc reference can still name a real declaration. The list is language and
// extension knowledge only; application and corpus class names never belong
// here.
var lowercaseRuntimeClassNames = map[string]struct{}{
	"finfo":  {}, // fileinfo
	"gnupg":  {}, // gnupg
	"java":   {}, // java (historical PHP extension class)
	"mysqli": {}, // mysqli
	"tidy":   {}, // tidy
}

// fileClassLikeDeclarations returns the lowercased FQNs of the class-like
// declarations this file provides, which a bare lowercase PHPDoc reference may
// legitimately name.
func fileClassLikeDeclarations(symbols []Symbol) map[string]struct{} {
	out := make(map[string]struct{})
	for _, s := range symbols {
		if !isClassLikeKind(s.Kind) || s.Name == "" {
			continue
		}
		out[strings.ToLower(strings.TrimPrefix(s.Name, `\`))] = struct{}{}
	}
	return out
}

// docBlockTemplateNames returns the template parameter names in scope for one
// docblock: the names the block itself declares plus the names declared by the
// docblocks of the declarations that enclose it. Inline body annotations such
// as `@var T`, `@phpstan-var self<R>` or `@psalm-var array<Tk, Tv>` reference
// the enclosing named method/function declaration's parameters as well as the
// enclosing class-like declaration's, so this mirrors templateNamesFor: the
// nearest enclosing named declaration's docblock plus the nearest enclosing
// class-like declaration's docblock. Closures open no template scope of their
// own, so an annotation inside a closure still sees the enclosing method.
func docBlockTemplateNames(comment *treesitter.Node, text string, doc *Document) map[string]bool {
	names := make(map[string]bool)
	add := func(block string) {
		for _, param := range ExtractTemplateParams(block) {
			if param.Name != "" {
				names[param.Name] = true
			}
		}
	}
	add(text)
	sawNamedDeclaration := false
	for cur := comment.Parent(); cur != nil; cur = cur.Parent() {
		kindID := cur.KindId()
		if !sawNamedDeclaration && isNamedScopeKindID(kindID) {
			add(precedingDocComment(cur, doc))
			sawNamedDeclaration = true
			continue
		}
		if !isClassLikeNodeKindID(kindID) {
			continue
		}
		add(precedingDocComment(cur, doc))
		break
	}
	return names
}

// DeclaredDependencyNames returns the names a file provides to the two-pass
// scheduler: top-level class-like declarations and functions.
func DeclaredDependencyNames(symbols []Symbol) []string {
	seen := make(map[string]struct{})
	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum, SymbolKindFunction:
			if s.Name != "" {
				seen[s.Name] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func isClassLikeKind(kind SymbolKind) bool {
	switch kind {
	case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
		return true
	}
	return false
}

// isTraitRelationshipKind reports whether the symbol's ParentName names a
// trait the declaration depends on (trait use edges and adaptation rows).
func isTraitRelationshipKind(kind SymbolKind) bool {
	switch kind {
	case SymbolKindTraitUse, SymbolKindTraitAlias:
		return true
	}
	return false
}
