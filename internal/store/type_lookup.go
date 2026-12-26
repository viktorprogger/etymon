package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// maxGraphDepth bounds ancestor/descendant walks so a corrupt or adversarial
// hierarchy cannot spin forever. UNION deduplication already terminates cycles;
// the cap protects against very deep chains.
const maxGraphDepth = 64

// Lookup adapts Storage to analysis.TypeLookup. It reads the current index
// snapshot and never caches across tasks; the resolver owns a per-task cache.
//
// The analysis lookup contracts return (value, ok) with no error channel, so a
// storage failure cannot propagate to Pass 2. The explicit boundary policy is
// documented degradation: log at Error level with the lookup context and report
// the declaration as unresolved (false or nil). Pass 2 cannot retry through
// this interface; retrying requires fixing the index and re-running resolution.
type Lookup struct {
	storage *Storage
}

// NewLookup creates a type lookup backed by s.
func NewLookup(s *Storage) *Lookup {
	return &Lookup{storage: s}
}

var _ analysis.ResolutionLookup = (*Lookup)(nil)
var _ analysis.TraitConsumerLookup = (*Lookup)(nil)

func (l *Lookup) MethodReturnType(class, member string) (analysis.Type, bool) {
	text, ok, err := l.storage.MethodReturnType(class, member)
	if err != nil {
		logger.Error("method return type lookup failed; degrading to unresolved", "class", class, "member", member, "error", err)
		return analysis.Type{}, false
	}
	if !ok {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(text), true
}

func (l *Lookup) PropertyType(class, property string) (analysis.Type, bool) {
	text, ok, err := l.storage.PropertyType(class, property)
	if err != nil {
		logger.Error("property type lookup failed; degrading to unresolved", "class", class, "property", property, "error", err)
		return analysis.Type{}, false
	}
	if !ok {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(text), true
}

func (l *Lookup) FunctionExists(function string) bool {
	ok, err := l.storage.FunctionExists(function)
	if err != nil {
		logger.Error("function existence lookup failed; degrading to unresolved", "function", function, "error", err)
		return false
	}
	return ok
}

func (l *Lookup) FunctionReturnType(function string) (analysis.Type, bool) {
	text, ok, err := l.storage.FunctionReturnType(function)
	if err != nil {
		logger.Error("function return type lookup failed; degrading to unresolved", "function", function, "error", err)
		return analysis.Type{}, false
	}
	if !ok {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(text), true
}

func (l *Lookup) HasMethod(class, member string) bool {
	ok, err := l.storage.HasMethod(class, member)
	if err != nil {
		logger.Error("method existence lookup failed; degrading to unresolved", "class", class, "member", member, "error", err)
		return false
	}
	return ok
}

func (l *Lookup) HasProperty(class, property string) bool {
	ok, err := l.storage.HasProperty(class, property)
	if err != nil {
		logger.Error("property existence lookup failed; degrading to unresolved", "class", class, "property", property, "error", err)
		return false
	}
	return ok
}

// MethodOwner returns the class that declares the resolved method and the
// declaration's member name, which differs from the requested name for trait
// aliases.
func (l *Lookup) MethodOwner(class, member string) (string, string, bool) {
	info, ok, err := l.storage.lookupMember(class, member, analysis.SymbolKindMethod, true)
	if err != nil {
		logger.Error("method owner lookup failed; degrading to unresolved", "class", class, "member", member, "error", err)
		return "", "", false
	}
	if !ok {
		return "", "", false
	}
	return info.ParentName, shortSymbolMember(info.Name), true
}

// TemplateParamsOf returns the declared template parameters of a class or
// function/method symbol.
func (l *Lookup) TemplateParamsOf(symbolName string) analysis.TemplateParams {
	info, err := l.storage.FindSymbolByName(symbolName)
	if err != nil {
		logger.Error("template params lookup failed; degrading to unresolved", "symbol", symbolName, "error", err)
		return nil
	}
	if info == nil {
		return nil
	}
	return analysis.ParseTemplateParams(info.TemplateParams)
}

// TemplateArgsOf returns the decoded @extends/@implements parent types of a
// class-like symbol.
func (l *Lookup) TemplateArgsOf(symbolName string) analysis.TemplateArgs {
	info, err := l.storage.FindSymbolByName(symbolName)
	if err != nil {
		logger.Error("template args lookup failed; degrading to unresolved", "symbol", symbolName, "error", err)
		return nil
	}
	if info == nil {
		return nil
	}
	return analysis.ParseTemplateArgs(info.TemplateArgs)
}

// ParamTypesOf returns a symbol's decoded formal parameter types.
func (l *Lookup) ParamTypesOf(symbolName string) []analysis.CallParam {
	info, err := l.storage.FindSymbolByName(symbolName)
	if err != nil {
		logger.Error("parameter types lookup failed; degrading to unresolved", "symbol", symbolName, "error", err)
		return nil
	}
	if info == nil {
		return nil
	}
	return analysis.ParseCallParams(info.ParamTypes)
}

// Ancestors returns class and every ancestor through inheritance,
// implementations, and trait use. It adapts the optional analysis interface
// used for generic Traversable checks.
func (l *Lookup) Ancestors(class string) ([]string, bool) {
	ancestors, err := l.storage.FindAncestors(class)
	if err != nil {
		logger.Error("ancestor lookup failed; degrading to unresolved", "class", class, "error", err)
		return nil, false
	}
	return ancestors, true
}

// TraitConsumers returns every class or trait using trait through trait-use
// edges, directly or transitively. The SQL-backed implementation shares the
// same semantics as SnapshotLookup.TraitConsumers.
func (l *Lookup) TraitConsumers(trait string) ([]string, bool) {
	consumers, err := l.storage.TraitConsumers(trait)
	if err != nil {
		logger.Error("trait consumer lookup failed; degrading to unresolved", "trait", trait, "error", err)
		return nil, false
	}
	return consumers, true
}

// PropertyOwner returns the class that declares the resolved property.
func (l *Lookup) PropertyOwner(class, property string) (string, bool) {
	info, ok, err := l.storage.lookupMember(class, property, analysis.SymbolKindProperty, false)
	if err != nil {
		logger.Error("property owner lookup failed; degrading to unresolved", "class", class, "property", property, "error", err)
		return "", false
	}
	if !ok {
		return "", false
	}
	return info.ParentName, true
}

// ParentClass returns the direct parent class of class, if any.
func (l *Lookup) ParentClass(class string) (string, bool) {
	parents, err := l.storage.directEdges("inheritance", "child_name", "parent_name", class)
	if err != nil {
		logger.Error("parent lookup failed; degrading to unresolved", "class", class, "error", err)
		return "", false
	}
	if len(parents) == 0 {
		return "", false
	}
	return parents[0], true
}

func (s *Storage) directEdges(table, fromCol, toCol, from string) ([]string, error) {
	from = normalizeSymbolReference(from)
	query := "SELECT " + toCol + " FROM " + table + " WHERE lower(" + fromCol + ") IN (lower(?), lower(?))" //nolint:gosec // table and columns are internal constants
	rows, err := s.db.Query(query, from, "\\"+from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, normalizeSymbolReference(name))
	}
	return out, rows.Err()
}

// TraitConsumers returns every class or trait that uses trait through trait-use
// edges, directly or transitively (nested trait composition). The trait itself
// is excluded; results are case-insensitively deduplicated and ordered by
// case-folded name then exact name.
func (s *Storage) TraitConsumers(trait string) ([]string, error) {
	trait = normalizeSymbolReference(trait)
	const query = `
WITH RECURSIVE
edges(user, trait) AS (
    SELECT class_name, trait_name FROM trait_uses
),
consumers(name) AS (
    SELECT user FROM edges WHERE lower(trait) = lower(?)
    UNION
    SELECT e.user FROM edges e JOIN consumers c ON lower(e.trait) = lower(c.name)
)
SELECT name FROM consumers
WHERE lower(name) <> lower(?)
ORDER BY lower(name), name`
	rows, err := s.db.Query(query, trait, trait)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]bool)
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, rows.Err()
}

// TraitAdaptation is one row of a trait adaptation clause.
type TraitAdaptation struct {
	ClassName  string
	TraitName  string
	MethodName string
	AliasName  string
	Visibility string
	Excluded   bool
}

// TraitAdaptations returns the adaptation rows declared by className.
func (s *Storage) TraitAdaptations(className string) ([]TraitAdaptation, error) {
	className = normalizeSymbolReference(className)
	rows, err := s.db.Query(
		`SELECT class_name, trait_name, method_name, alias_name, visibility, excluded
		 FROM trait_aliases WHERE lower(class_name) = lower(?)`,
		className,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TraitAdaptation
	for rows.Next() {
		var ad TraitAdaptation
		var excluded int
		if err := rows.Scan(&ad.ClassName, &ad.TraitName, &ad.MethodName, &ad.AliasName, &ad.Visibility, &excluded); err != nil {
			return nil, err
		}
		ad.ClassName = normalizeSymbolReference(ad.ClassName)
		ad.TraitName = normalizeSymbolReference(ad.TraitName)
		ad.Excluded = excluded != 0
		out = append(out, ad)
	}
	return out, rows.Err()
}

// MemberFamily returns the declarations of member in class's type family. The
// canonical member form selects the kind: a leading "$" is a case-sensitive
// property, otherwise a case-insensitive method. Visibility filtering is left
// to callers because the index does not store member visibility.
//
// Family membership and ordering are kind-specific: methods cover the
// ancestor/descendant closure (including interface implementations), returned
// ancestors first and then descendants; properties cover only the
// carrier-connected inheritance/trait family of class, returned in the BFS
// order of that component (class first, then its carrier neighbors outward).
func (s *Storage) MemberFamily(class, member string) ([]SymbolInfo, error) {
	class = normalizeSymbolReference(class)
	if class == "" || member == "" {
		return nil, nil
	}
	kind := analysis.SymbolKindMethod
	caseInsensitive := true
	matchMember := member
	if strings.HasPrefix(member, "$") {
		kind = analysis.SymbolKindProperty
		caseInsensitive = false
		matchMember = strings.TrimPrefix(member, "$")
		if matchMember == "" {
			return nil, nil
		}
	}
	var types []string
	var err error
	if kind == analysis.SymbolKindProperty {
		types, err = s.propertyFamilyTypes(class, matchMember)
	} else {
		types, err = s.methodFamilyTypes(class)
	}
	if err != nil {
		return nil, err
	}
	if len(types) == 0 {
		return nil, nil
	}

	args := make([]any, 0, len(types)+1)
	args = append(args, string(kind))
	placeholders := make([]string, 0, len(types))
	for _, typ := range types {
		args = append(args, strings.ToLower(typ))
		placeholders = append(placeholders, "?")
	}

	rows, err := s.db.Query(
		`SELECT `+symbolColumns("")+` FROM symbols WHERE kind = ? AND lower(parent_name) IN (`+strings.Join(placeholders, ",")+`)
		 ORDER BY CASE WHEN `+StubFilePredicate("file_path")+` THEN 1 ELSE 0 END, line, col`, //nolint:gosec // placeholders are generated internally
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byType := make(map[string]SymbolInfo)
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		short := shortSymbolMember(info.Name)
		if kind == analysis.SymbolKindProperty {
			short = strings.TrimPrefix(short, "$")
		}
		if caseInsensitive {
			if !strings.EqualFold(short, matchMember) {
				continue
			}
		} else if short != matchMember {
			continue
		}
		key := strings.ToLower(info.ParentName)
		if _, ok := byType[key]; !ok {
			byType[key] = info
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]SymbolInfo, 0, len(types))
	for _, typ := range types {
		if info, ok := byType[strings.ToLower(typ)]; ok {
			out = append(out, info)
		}
	}
	return out, nil
}

func splitMemberName(name string) (string, string) {
	if idx := strings.Index(name, "::"); idx >= 0 {
		return name[:idx], name[idx+2:]
	}
	return "", name
}

// memberSegmentExpr extracts the member segment (including a leading "$" for
// properties) from a fully-qualified member symbol name. Callers use it to
// keep the member segment case-sensitive while the class segment is matched
// case-insensitively.
const memberSegmentExpr = `substr(symbol_name, instr(symbol_name, '::') + 2)`

// methodFamilyTypes returns the connected override family containing class:
// every type reachable through inheritance, interface implementation, and
// trait-use edges. The component is root-invariant, so querying from an
// interface, trait, or parent reaches implementors, trait consumers, and
// siblings as well as descendants through any of those edges. Ancestors are
// emitted first to preserve the historical ordering, followed by a
// deterministic breadth-first traversal of the rest of the component.
//
// Properties do not use this closure; they use the carrier-aware
// propertyFamilyTypes family instead.
func (s *Storage) methodFamilyTypes(class string) ([]string, error) {
	start := normalizeSymbolReference(strings.TrimSpace(class))
	if start == "" {
		return nil, nil
	}
	startKey := strings.ToLower(start)

	adj, names, err := s.methodGraphAdjacency()
	if err != nil {
		return nil, err
	}
	if _, ok := names[startKey]; !ok {
		names[startKey] = start
	}

	ancestors, err := s.FindAncestors(start)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	out := make([]string, 0, len(ancestors))
	add := func(key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		if name, ok := names[key]; ok {
			out = append(out, name)
			return
		}
		out = append(out, key)
	}
	for _, ancestor := range ancestors {
		key := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(ancestor)))
		add(key)
	}

	visited := map[string]bool{startKey: true}
	queue := []string{startKey}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		add(current)
		for _, next := range adj[current] {
			if visited[next] {
				continue
			}
			visited[next] = true
			queue = append(queue, next)
		}
	}
	return out, nil
}

// methodReferenceTypes returns the override family used for method reference
// expansion. It traverses the same connected component as methodFamilyTypes,
// then honors trait adaptation exclusions for the queried member: when a
// consumer's `insteadof` clause excludes the queried trait directly or through
// a nested trait composition, the consumer's canonical owner (and the owners
// of its inheritance/trait descendants, which can override or inherit that
// resolution) are removed from the returned types. This keeps references and
// rename call-site expansion from attributing a consumer's canonical winner
// usage to the excluded trait even when the component reconnects through an
// alternate graph path. Direct usages of the excluded trait remain because the
// queried type itself is never removed, and ordinary (non-excluded) families
// remain fully symmetric.
func (s *Storage) methodReferenceTypes(class, member string) ([]string, error) {
	start := normalizeSymbolReference(strings.TrimSpace(class))
	if start == "" {
		return nil, nil
	}
	member = strings.TrimSpace(member)
	startKey := strings.ToLower(start)

	adj, names, err := s.methodGraphAdjacency()
	if err != nil {
		return nil, err
	}
	if _, ok := names[startKey]; !ok {
		names[startKey] = start
	}
	exclusions, err := s.methodExclusions()
	if err != nil {
		return nil, err
	}
	memberKey := strings.ToLower(member)

	consumers, err := s.methodExclusionConsumers(exclusions, startKey, member, memberKey)
	if err != nil {
		return nil, err
	}

	blocked := make(map[string]bool)
	if len(consumers) > 0 {
		block := func(key string) {
			if key != "" && key != startKey {
				blocked[key] = true
			}
		}
		// Descendants of an excluding consumer through inheritance and
		// trait-use edges can override or inherit the consumer's canonical
		// resolution; interface implementors are siblings and stay in the
		// family.
		_, down, _, _, err := s.typeGraphAdjacency()
		if err != nil {
			return nil, err
		}
		visited := make(map[string]bool, len(consumers))
		queue := make([]string, 0, len(consumers))
		for _, consumerKey := range consumers {
			block(consumerKey)
			ownerKey, found, err := s.effectiveMethodOwnerKey(consumerKey, member)
			if err != nil {
				return nil, err
			}
			if found {
				block(ownerKey)
			}
			if !visited[consumerKey] {
				visited[consumerKey] = true
				queue = append(queue, consumerKey)
			}
		}
		for i := 0; i < len(queue); i++ {
			for _, child := range down[queue[i]] {
				if visited[child] {
					continue
				}
				visited[child] = true
				queue = append(queue, child)
				block(child)
				ownerKey, found, err := s.effectiveMethodOwnerKey(child, member)
				if err != nil {
					return nil, err
				}
				if found {
					block(ownerKey)
				}
			}
		}
	}

	// Traverse the full connected component so alternate paths cannot drop
	// legitimate family members; only the blocked canonical winner types are
	// omitted from the returned expansion.
	seen := map[string]bool{startKey: true}
	out := make([]string, 0, 1)
	add := func(key string) {
		if blocked[key] {
			return
		}
		if name, ok := names[key]; ok {
			out = append(out, name)
			return
		}
		out = append(out, key)
	}
	add(startKey)
	queue := []string{startKey}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		for _, next := range adj[current] {
			if seen[next] {
				continue
			}
			seen[next] = true
			add(next)
			queue = append(queue, next)
		}
	}
	return out, nil
}

// effectiveMethodOwnerKey resolves the canonical declaring type of member for
// class, following trait adaptations, nested trait composition, inheritance,
// and interfaces, and returns its case-folded key.
func (s *Storage) effectiveMethodOwnerKey(class, member string) (string, bool, error) {
	info, ok, err := s.lookupMember(class, member, analysis.SymbolKindMethod, true)
	if err != nil || !ok {
		return "", false, err
	}
	ownerKey := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(info.ParentName)))
	if ownerKey == "" {
		return "", false, nil
	}
	return ownerKey, true, nil
}

// methodGraphAdjacency loads inheritance, implementation, and trait-use edges
// as an undirected adjacency map keyed by case-folded normalized type names.
// names preserves a normalized display spelling for each type.
func (s *Storage) methodGraphAdjacency() (map[string][]string, map[string]string, error) {
	rows, err := s.db.Query(`
		SELECT child_name, parent_name FROM inheritance
		UNION
		SELECT class_name, interface_name FROM implementations
		UNION
		SELECT class_name, trait_name FROM trait_uses
		ORDER BY 1, 2`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	adjSets := make(map[string]map[string]bool)
	names := make(map[string]string)
	link := func(left, right string) {
		left = normalizeSymbolReference(strings.TrimSpace(left))
		right = normalizeSymbolReference(strings.TrimSpace(right))
		if left == "" || right == "" {
			return
		}
		leftKey := strings.ToLower(left)
		rightKey := strings.ToLower(right)
		if _, ok := names[leftKey]; !ok {
			names[leftKey] = left
		}
		if _, ok := names[rightKey]; !ok {
			names[rightKey] = right
		}
		if adjSets[leftKey] == nil {
			adjSets[leftKey] = make(map[string]bool)
		}
		if adjSets[rightKey] == nil {
			adjSets[rightKey] = make(map[string]bool)
		}
		adjSets[leftKey][rightKey] = true
		adjSets[rightKey][leftKey] = true
	}
	for rows.Next() {
		var left, right string
		if err := rows.Scan(&left, &right); err != nil {
			return nil, nil, err
		}
		link(left, right)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	adj := make(map[string][]string, len(adjSets))
	for key, set := range adjSets {
		list := make([]string, 0, len(set))
		for neighbor := range set {
			list = append(list, neighbor)
		}
		sort.Strings(list)
		adj[key] = list
	}
	return adj, names, nil
}

// methodExclusionSet captures trait adaptation exclusions relevant to
// reference expansion. excluded maps a case-folded consumer type to the
// "trait\x00method" keys its adaptation rows exclude.
type methodExclusionSet struct {
	excluded map[string]map[string]bool
}

// methodExclusionConsumers returns the sorted case-folded consumer keys whose
// `insteadof` exclusions cover the queried trait member, either by naming
// startKey directly or by excluding a trait whose canonical member owner
// resolves to startKey through nested trait composition.
func (s *Storage) methodExclusionConsumers(exclusions *methodExclusionSet, startKey, member, memberKey string) ([]string, error) {
	matched := make(map[string]bool)
	for consumerKey, entries := range exclusions.excluded {
		for entry := range entries {
			traitKey, entryMember, ok := strings.Cut(entry, "\x00")
			if !ok || entryMember != memberKey {
				continue
			}
			if traitKey == startKey {
				matched[consumerKey] = true
				break
			}
			ownerKey, found, err := s.effectiveMethodOwnerKey(traitKey, member)
			if err != nil {
				return nil, err
			}
			if found && ownerKey == startKey {
				matched[consumerKey] = true
				break
			}
		}
	}
	consumers := make([]string, 0, len(matched))
	for key := range matched {
		consumers = append(consumers, key)
	}
	sort.Strings(consumers)
	return consumers, nil
}

// methodExclusions loads the excluded trait adaptation rows relevant to
// reference expansion, normalizing class-like names case-insensitively. Only
// rows with `excluded <> 0` are exclusions; alias and visibility rows are not.
func (s *Storage) methodExclusions() (*methodExclusionSet, error) {
	rows, err := s.db.Query(
		`SELECT class_name, trait_name, method_name FROM trait_aliases WHERE excluded <> 0`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := &methodExclusionSet{excluded: make(map[string]map[string]bool)}
	for rows.Next() {
		var className, traitName, methodName string
		if err := rows.Scan(&className, &traitName, &methodName); err != nil {
			return nil, err
		}
		consumerKey := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(className)))
		traitKey := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(traitName)))
		methodKey := strings.ToLower(strings.TrimSpace(methodName))
		if consumerKey == "" || traitKey == "" || methodKey == "" {
			continue
		}
		if out.excluded[consumerKey] == nil {
			out.excluded[consumerKey] = make(map[string]bool)
		}
		out.excluded[consumerKey][traitKey+"\x00"+methodKey] = true
	}
	return out, rows.Err()
}

// propertyFamilyTypes returns the connected property family containing class.
// Only inheritance and trait-use edges participate; interface implementation
// edges are excluded because PHP interfaces cannot declare properties. A type
// carries the property when it declares the member or reaches a declaration
// through its inheritance/trait ancestors. A trait used by a carrier (directly
// or through nested trait composition) is also part of the family as a
// property-access context, even when it declares no property itself: its
// `$this->property` accesses resolve through the consuming types. Traversal
// crosses only carrier types, so a type without the property (such as a parent
// whose children each get it from different traits) blocks the family from
// merging across it, and a reader-only trait never pulls in other unrelated
// consumers that lack the property. Both walks are bounded by their visited
// sets rather than a depth cap, so the resulting family is symmetric: every
// member of a component returns the same set regardless of where the walk
// starts.
func (s *Storage) propertyFamilyTypes(class, member string) ([]string, error) {
	owners, err := s.propertyDeclarationOwners(member)
	if err != nil || len(owners) == 0 {
		return nil, err
	}

	up, down, traitUp, traitDown, err := s.typeGraphAdjacency()
	if err != nil {
		return nil, err
	}

	// Holders are the declaration owners plus every type inheriting or using
	// them, directly or transitively. A type is a holder only in the downward
	// direction toward its consumers. The visited set bounds this walk: every
	// type is enqueued at most once, so cycles and arbitrarily deep
	// hierarchies terminate.
	holders := make(map[string]bool, len(owners))
	queue := make([]string, 0, len(owners))
	for _, owner := range owners {
		key := strings.ToLower(strings.TrimSpace(owner))
		if key == "" || holders[key] {
			continue
		}
		holders[key] = true
		queue = append(queue, key)
	}
	for i := 0; i < len(queue); i++ {
		for _, child := range down[queue[i]] {
			if holders[child] {
				continue
			}
			holders[child] = true
			queue = append(queue, child)
		}
	}

	start := strings.ToLower(strings.TrimSpace(normalizeSymbolReference(class)))
	if holders[start] {
		return holderFamilyTypes(start, holders, up, down), nil
	}

	// Reader-only traits: traits used, directly or transitively through
	// trait-use edges, by a holder are property-access contexts even though
	// they do not carry the property themselves. Propagating them upward from
	// holders (never from inheritance parents) keeps property-less parents
	// blocking sibling families; never propagating down from these traits keeps
	// unrelated consumers of the same trait out of the family.
	access := make(map[string]bool)
	accessQueue := make([]string, 0)
	addAccess := func(trait string) {
		if trait == "" || holders[trait] || access[trait] {
			return
		}
		access[trait] = true
		accessQueue = append(accessQueue, trait)
	}
	for holder := range holders {
		for _, trait := range traitUp[holder] {
			addAccess(trait)
		}
	}
	for i := 0; i < len(accessQueue); i++ {
		for _, trait := range traitUp[accessQueue[i]] {
			addAccess(trait)
		}
	}
	if !access[start] {
		return nil, nil
	}

	// A reader-only trait belongs to a family only when every holder consuming
	// it sits in one holder component. If unrelated holder families share the
	// trait, a rename through it would be ambiguous, so it resolves to no
	// family rather than merging those families.
	component, ok := holderComponentForAccessTrait(start, traitDown, holders, up, down)
	if !ok {
		return nil, nil
	}
	out := make([]string, 0, len(component)+1)
	out = append(out, start)
	out = append(out, component...)
	return out, nil
}

// holderFamilyTypes returns the carrier-connected holder component containing
// start in BFS order (start first, then carrier neighbors outward).
func holderFamilyTypes(start string, holders map[string]bool, up, down map[string][]string) []string {
	seen := map[string]bool{start: true}
	out := []string{start}
	queue := []string{start}
	for i := 0; i < len(queue); i++ {
		neighbors := make([]string, 0, len(up[queue[i]])+len(down[queue[i]]))
		neighbors = append(neighbors, up[queue[i]]...)
		neighbors = append(neighbors, down[queue[i]]...)
		sort.Strings(neighbors)
		for _, next := range neighbors {
			if seen[next] || !holders[next] {
				continue
			}
			seen[next] = true
			out = append(out, next)
			queue = append(queue, next)
		}
	}
	return out
}

// holderComponentForAccessTrait finds the holder component consuming a
// reader-only trait through trait-use edges. It reports false when no holder
// consumes the trait or when holders from more than one component consume it.
func holderComponentForAccessTrait(start string, traitDown map[string][]string, holders map[string]bool, up, down map[string][]string) ([]string, bool) {
	seen := map[string]bool{start: true}
	queue := []string{start}
	var reaches []string
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		if current != start && holders[current] {
			reaches = append(reaches, current)
		}
		for _, consumer := range traitDown[current] {
			if seen[consumer] {
				continue
			}
			seen[consumer] = true
			queue = append(queue, consumer)
		}
	}
	if len(reaches) == 0 {
		return nil, false
	}

	sort.Strings(reaches)
	component := holderFamilyTypes(reaches[0], holders, up, down)
	inComponent := make(map[string]bool, len(component))
	for _, name := range component {
		inComponent[name] = true
	}
	for _, holder := range reaches[1:] {
		if !inComponent[holder] {
			return nil, false
		}
	}
	return component, true
}

// propertyDeclarationOwners returns the case-folded owners of property
// declarations whose member segment matches member case-sensitively.
func (s *Storage) propertyDeclarationOwners(member string) ([]string, error) {
	rows, err := s.db.Query(
		`SELECT DISTINCT lower(parent_name) FROM symbols
		 WHERE kind = ? AND parent_name IS NOT NULL AND parent_name <> ''
		   AND (CASE WHEN instr(name, '::') > 0 THEN substr(name, instr(name, '::') + 2) ELSE name END) IN (?, ?)
		 ORDER BY lower(parent_name)`,
		string(analysis.SymbolKindProperty), "$"+member, member,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return nil, err
		}
		owners = append(owners, normalizeSymbolReference(owner))
	}
	return owners, rows.Err()
}

// typeGraphAdjacency loads inheritance and trait-use edges as case-folded
// directed adjacency lists: up maps a child/user to its parents/traits and
// down maps a parent/trait back to its children/users. traitUp and traitDown
// carry only trait-use edges so callers can distinguish trait composition from
// inheritance.
func (s *Storage) typeGraphAdjacency() (up, down, traitUp, traitDown map[string][]string, err error) {
	rows, err := s.db.Query(`
		SELECT child_name, parent_name, 'inheritance' FROM inheritance
		UNION
		SELECT class_name, trait_name, 'trait' FROM trait_uses
		ORDER BY 1, 2, 3`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer rows.Close()

	upSets := make(map[string]map[string]bool)
	downSets := make(map[string]map[string]bool)
	traitUpSets := make(map[string]map[string]bool)
	traitDownSets := make(map[string]map[string]bool)
	add := func(sets map[string]map[string]bool, from, to string) {
		if sets[from] == nil {
			sets[from] = make(map[string]bool)
		}
		sets[from][to] = true
	}
	for rows.Next() {
		var child, parent, edgeKind string
		if err := rows.Scan(&child, &parent, &edgeKind); err != nil {
			return nil, nil, nil, nil, err
		}
		childKey := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(child)))
		parentKey := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(parent)))
		if childKey == "" || parentKey == "" {
			continue
		}
		add(upSets, childKey, parentKey)
		add(downSets, parentKey, childKey)
		if edgeKind == "trait" {
			add(traitUpSets, childKey, parentKey)
			add(traitDownSets, parentKey, childKey)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}

	toSorted := func(sets map[string]map[string]bool) map[string][]string {
		out := make(map[string][]string, len(sets))
		for key, values := range sets {
			list := make([]string, 0, len(values))
			for value := range values {
				list = append(list, value)
			}
			sort.Strings(list)
			out[key] = list
		}
		return out
	}
	return toSorted(upSets), toSorted(downSets), toSorted(traitUpSets), toSorted(traitDownSets), nil
}

// FindAllReferences returns unique usage positions for name. Member names
// expand across the connected family so an override or a parent call is
// counted once; class-like names keep FindReferences behavior. A leading
// "$" in the member segment selects case-sensitive property matching and the
// carrier-aware property family, so usages of properties in unrelated
// families are excluded; otherwise methods are matched case-insensitively
// across the ancestor/descendant closure (including interface
// implementations). The class segment is always matched case-insensitively,
// like PHP class names.
func (s *Storage) FindAllReferences(name string) ([]UsageInfo, error) {
	normalized := strings.TrimPrefix(strings.TrimSpace(name), "\\")
	if !strings.Contains(normalized, "::") {
		return s.FindReferences(normalized)
	}

	class, member := splitMemberName(normalized)
	if class == "" || member == "" {
		return nil, nil
	}
	isProperty := strings.HasPrefix(member, "$")

	var types []string
	var err error
	if isProperty {
		// Properties use the same carrier-aware family as MemberFamily so a
		// type without the property (such as a property-less parent shared by
		// siblings) never merges sibling families.
		types, err = s.propertyFamilyTypes(class, strings.TrimPrefix(member, "$"))
	} else {
		types, err = s.methodReferenceTypes(class, member)
	}
	if err != nil {
		return nil, err
	}
	if len(types) == 0 {
		return nil, nil
	}

	args := make([]any, 0, len(types)*2+1)
	placeholders := make([]string, 0, len(types)*2)
	for _, typ := range types {
		args = append(args, typ+"::"+member, "\\"+typ+"::"+member)
		placeholders = append(placeholders, "lower(?)", "lower(?)")
	}
	where := "lower(symbol_name) IN (" + strings.Join(placeholders, ",") + ")"
	if isProperty {
		// PHP class names are case-insensitive but property names are not, so
		// the lowercase prefilter is narrowed by an exact member segment.
		where += " AND " + memberSegmentExpr + " = ?"
		args = append(args, member)
	}

	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages
		WHERE ` + where + `
		  AND ` + UserFacingFilePredicate("file_path") + `
		ORDER BY file_path, line, col, end_line, end_col, symbol_name
	`
	rows, err := s.db.Query(query, args...) //nolint:gosec // placeholders are generated internally
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]bool)
	var out []UsageInfo
	for rows.Next() {
		var info UsageInfo
		if err := rows.Scan(&info.SymbolName, &info.FilePath, &info.Line, &info.Col, &info.EndLine, &info.EndCol); err != nil {
			return nil, err
		}
		key := fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%d", info.FilePath, info.Line, info.Col, info.EndLine, info.EndCol)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, info)
	}
	return out, rows.Err()
}

// FindMemberDefinition returns the declaration a member usage points at,
// preferring the nearest ancestor (own class, traits, parent, interfaces).
// A leading "$" selects case-sensitive property lookup directly; a bare
// member keeps the method-then-property fallback used by existing callers.
func (s *Storage) FindMemberDefinition(class, member string) (*SymbolInfo, error) {
	class = normalizeSymbolReference(class)
	if class == "" || member == "" {
		return nil, nil
	}
	if strings.HasPrefix(member, "$") {
		info, ok, err := s.lookupMember(class, strings.TrimPrefix(member, "$"), analysis.SymbolKindProperty, false)
		if err != nil {
			return nil, err
		}
		if ok {
			return &info, nil
		}
		return nil, nil
	}

	info, ok, err := s.lookupMember(class, member, analysis.SymbolKindMethod, true)
	if err != nil {
		return nil, err
	}
	if ok {
		return &info, nil
	}
	info, ok, err = s.lookupMember(class, member, analysis.SymbolKindProperty, false)
	if err != nil {
		return nil, err
	}
	if ok {
		return &info, nil
	}
	return nil, nil
}

func (s *Storage) lookupMember(class, member string, kind analysis.SymbolKind, caseInsensitive bool) (SymbolInfo, bool, error) {
	class = normalizeSymbolReference(class)
	return resolveMember(storageMemberGraph{storage: s}, class, member, kind, caseInsensitive)
}

func shortSymbolMember(name string) string {
	if i := strings.LastIndex(name, "::"); i >= 0 {
		return name[i+2:]
	}
	return name
}

// MethodReturnType returns the canonical return type of a method found on the
// class or one of its ancestors.
func (s *Storage) MethodReturnType(class, member string) (string, bool, error) {
	info, ok, err := s.lookupMember(class, member, analysis.SymbolKindMethod, true)
	if err != nil || !ok || info.ReturnType == "" {
		return "", false, err
	}
	return info.ReturnType, true, nil
}

// PropertyType returns the canonical declared type of a property found on the
// class or one of its ancestors. Property names are case-sensitive.
func (s *Storage) PropertyType(class, property string) (string, bool, error) {
	info, ok, err := s.lookupMember(class, property, analysis.SymbolKindProperty, false)
	if err != nil || !ok || info.DeclaredType == "" {
		return "", false, err
	}
	return info.DeclaredType, true, nil
}

// FunctionExists reports whether a function declaration exists, regardless of
// whether it has a declared return type. PHP function names are case-insensitive.
func (s *Storage) FunctionExists(function string) (bool, error) {
	function = normalizeSymbolReference(function)
	var exists int
	err := s.db.QueryRow(
		`SELECT 1 FROM symbols WHERE kind = 'function' AND lower(name) = lower(?) LIMIT 1`,
		function,
	).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil && exists == 1, err
}

// FunctionReturnType returns the canonical return type of a function. PHP
// function names are case-insensitive.
func (s *Storage) FunctionReturnType(function string) (string, bool, error) {
	function = normalizeSymbolReference(function)
	var returnType string
	err := s.db.QueryRow(
		`SELECT return_type FROM symbols WHERE kind = 'function' AND lower(name) = lower(?) AND return_type <> '' LIMIT 1`,
		function,
	).Scan(&returnType)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", false, nil
		}
		return "", false, err
	}
	return returnType, true, nil
}

// HasMethod reports whether a method exists on the class or an ancestor.
func (s *Storage) HasMethod(class, member string) (bool, error) {
	_, ok, err := s.lookupMember(class, member, analysis.SymbolKindMethod, true)
	return ok, err
}

// HasProperty reports whether a property exists on the class or an ancestor.
func (s *Storage) HasProperty(class, property string) (bool, error) {
	_, ok, err := s.lookupMember(class, property, analysis.SymbolKindProperty, false)
	return ok, err
}

// FindAncestors returns class and every ancestor reached through inheritance,
// implementations, and trait use.
func (s *Storage) FindAncestors(class string) ([]string, error) {
	return s.walkGraphEdges(class, true, true)
}

// FindDescendants returns class and every descendant reached through
// inheritance, implementations, and trait use.
func (s *Storage) FindDescendants(class string) ([]string, error) {
	return s.walkGraphEdges(class, false, true)
}

// walkGraphEdges walks the class hierarchy from class. ancestors selects the
// direction; includeImplementations adds interface edges to the relation set.
// Interface edges are excluded for property families, where two classes that
// only share an interface are not one override family.
func (s *Storage) walkGraphEdges(class string, ancestors, includeImplementations bool) ([]string, error) {
	class = normalizeSymbolReference(class)
	edgeJoin := "lower(e.child) = lower(a.name)"
	edgeSelect := "e.parent"
	if !ancestors {
		edgeJoin = "lower(e.parent) = lower(a.name)"
		edgeSelect = "e.child"
	}

	edges := `    SELECT child_name, parent_name FROM inheritance
    UNION SELECT class_name, trait_name FROM trait_uses`
	if includeImplementations {
		edges = `    SELECT child_name, parent_name FROM inheritance
    UNION SELECT class_name, interface_name FROM implementations
    UNION SELECT class_name, trait_name FROM trait_uses`
	}

	query := `
WITH RECURSIVE
edges(child, parent) AS (
` + edges + `
),
anc(name, depth) AS (
    SELECT ?, 0
    UNION
    SELECT ` + edgeSelect + `, a.depth + 1
    FROM edges e JOIN anc a ON ` + edgeJoin + `
    WHERE a.depth < ?
)
SELECT name, MIN(depth) AS depth FROM anc GROUP BY name ORDER BY depth`

	rows, err := s.db.Query(query, class, maxGraphDepth) //nolint:gosec // query is a constant with no user interpolation
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		var depth int
		if err := rows.Scan(&name, &depth); err != nil {
			return nil, err
		}
		if depth >= maxGraphDepth {
			logger.Warn("ancestor graph reached the depth cap", "class", class, "ancestors", ancestors)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
