package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// ErrSnapshotTooLarge is returned by NewSnapshotLookup when the index has more
// symbol and relation rows than MaxSnapshotRows. Callers can keep using the
// SQL-backed Lookup instead.
var ErrSnapshotTooLarge = errors.New("snapshot lookup: index exceeds row limit")

// DefaultMaxSnapshotRows is the default cap on rows materialized by
// NewSnapshotLookup. BenchmarkSnapshotLookup measures roughly 800 bytes per
// materialized row (strings plus map overhead), so the default bounds the
// snapshot to a few hundred MB.
const DefaultMaxSnapshotRows int64 = 500_000

// MaxSnapshotRows caps the number of symbol and relation rows NewSnapshotLookup
// materializes. A value <= 0 disables the cap. It is a variable so tests and
// embedders can tune it; set it before concurrent use.
var MaxSnapshotRows int64 = DefaultMaxSnapshotRows

// SnapshotLookup is an immutable in-memory lookup view built from a Storage
// for initial bulk Pass 2 resolution.
//
// All maps are populated once by NewSnapshotLookup and never mutated
// afterwards, so concurrent readers need no locking. It deliberately holds no
// *Storage reference: a snapshot must keep its view even when the underlying
// index changes.
type SnapshotLookup struct {
	symbolsByName     map[string]SymbolInfo
	methodsByClass    map[string][]SymbolInfo
	propertiesByClass map[string][]SymbolInfo
	functionReturns   map[string]SymbolInfo
	functions         map[string]bool
	inheritance       map[string][]string
	implementations   map[string][]string
	traitUses         map[string][]string
	traitConsumers    map[string][]string
	traitAliases      map[string][]TraitAdaptation
	// rows is the raw symbol+relation row count checked against the cap. It
	// is an upper bound on materialized entries because loading deduplicates
	// some rows.
	rows int64
}

var _ analysis.ResolutionLookup = (*SnapshotLookup)(nil)
var _ analysis.TraitConsumerLookup = (*SnapshotLookup)(nil)

// NewSnapshotLookup builds an immutable lookup snapshot from s. It returns
// ErrSnapshotTooLarge without materializing any maps when the index exceeds
// MaxSnapshotRows.
func NewSnapshotLookup(s *Storage) (*SnapshotLookup, error) {
	// One read transaction gives a consistent view of symbols, file_state,
	// and every relation table. Storage uses a single connection, so rows
	// must be fully consumed and closed before the next query starts.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("snapshot lookup: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	rows, err := countSnapshotRows(tx)
	if err != nil {
		return nil, fmt.Errorf("snapshot lookup: count rows: %w", err)
	}
	if limit := MaxSnapshotRows; limit > 0 && rows > limit {
		return nil, fmt.Errorf("%w: %d rows exceeds limit %d", ErrSnapshotTooLarge, rows, limit)
	}

	lookup := &SnapshotLookup{
		symbolsByName:     make(map[string]SymbolInfo),
		methodsByClass:    make(map[string][]SymbolInfo),
		propertiesByClass: make(map[string][]SymbolInfo),
		functionReturns:   make(map[string]SymbolInfo),
		functions:         make(map[string]bool),
		inheritance:       make(map[string][]string),
		implementations:   make(map[string][]string),
		traitUses:         make(map[string][]string),
		traitConsumers:    make(map[string][]string),
		traitAliases:      make(map[string][]TraitAdaptation),
		rows:              rows,
	}

	if err := lookup.loadSymbols(tx); err != nil {
		return nil, err
	}
	if err := lookup.loadRelations(tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("snapshot lookup: commit: %w", err)
	}
	return lookup, nil
}

// RowCount reports the raw symbol+relation row count observed when the
// snapshot was built. It is an upper bound on materialized map entries.
func (l *SnapshotLookup) RowCount() int64 {
	return l.rows
}

// snapshotRowCountQuery counts every row loadSymbols and loadRelations may
// materialize. Counting raw rows is a conservative upper bound because the
// loader deduplicates methods/properties and skips untyped functions.
const snapshotRowCountQuery = `
	SELECT
	  (SELECT COUNT(*) FROM symbols) +
	  (SELECT COUNT(*) FROM inheritance) +
	  (SELECT COUNT(*) FROM implementations) +
	  (SELECT COUNT(*) FROM trait_uses) +
	  (SELECT COUNT(*) FROM trait_aliases)`

// rowQuerier is the subset of *sql.DB and *sql.Tx used by the row count.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func countSnapshotRows(q rowQuerier) (int64, error) {
	var rows int64
	err := q.QueryRow(snapshotRowCountQuery).Scan(&rows)
	return rows, err
}

// SnapshotRowCount returns the raw symbol+relation row count that
// NewSnapshotLookup would check against MaxSnapshotRows for s. It is a cheap
// aggregate query, useful for sizing benchmarks and tests.
func SnapshotRowCount(s *Storage) (int64, error) {
	return countSnapshotRows(s.db)
}

// loadSymbols reads every symbol in the same precedence order the SQL lookup
// uses: workspace declarations before stub declarations, then line, column,
// and finally id as a stable tie-break.
func (l *SnapshotLookup) loadSymbols(tx *sql.Tx) error {
	rows, err := tx.Query(`
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		LEFT JOIN file_state f ON f.file_path = s.file_path
		ORDER BY CASE WHEN ` + OriginPredicate("f.origin", OriginStub) + ` THEN 1 ELSE 0 END, s.line, s.col, s.id`)
	if err != nil {
		return fmt.Errorf("snapshot lookup: query symbols: %w", err)
	}
	defer rows.Close()

	seenMethods := make(map[string]bool)
	seenProperties := make(map[string]bool)
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return fmt.Errorf("snapshot lookup: scan symbol: %w", err)
		}

		key := canonicalSymbolLookupKey(info.Name)
		if _, ok := l.symbolsByName[key]; !ok {
			l.symbolsByName[key] = info
		}

		short := shortSymbolMember(info.Name)
		class := strings.ToLower(normalizeSymbolReference(info.ParentName))
		switch info.Kind {
		case string(analysis.SymbolKindMethod):
			key := class + "\x00" + strings.ToLower(short)
			if !seenMethods[key] {
				seenMethods[key] = true
				l.methodsByClass[class] = append(l.methodsByClass[class], info)
			}
		case string(analysis.SymbolKindProperty):
			key := class + "\x00" + strings.TrimPrefix(short, "$")
			if !seenProperties[key] {
				seenProperties[key] = true
				l.propertiesByClass[class] = append(l.propertiesByClass[class], info)
			}
		case string(analysis.SymbolKindFunction):
			key := strings.ToLower(normalizeSymbolReference(info.Name))
			l.functions[key] = true
			if info.ReturnType == "" {
				continue
			}
			// The SQL query has no ORDER BY; lowest id is the stable
			// tie-break consistent with table/index order.
			if prev, ok := l.functionReturns[key]; !ok || info.ID < prev.ID {
				l.functionReturns[key] = info
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("snapshot lookup: iterate symbols: %w", err)
	}
	return nil
}

// loadRelations mirrors the un-ordered directEdges/TraitAdaptations results by
// preserving rowid order for every relation table.
func (l *SnapshotLookup) loadRelations(tx *sql.Tx) error {
	edges := []struct {
		label string
		query string
		dst   map[string][]string
	}{
		{"inheritance", `SELECT child_name, parent_name FROM inheritance ORDER BY rowid`, l.inheritance},
		{"implementations", `SELECT class_name, interface_name FROM implementations ORDER BY rowid`, l.implementations},
	}
	for _, edge := range edges {
		if err := loadSnapshotEdges(tx, edge.query, edge.dst); err != nil {
			return fmt.Errorf("snapshot lookup: %s: %w", edge.label, err)
		}
	}
	if err := l.loadTraitUses(tx); err != nil {
		return fmt.Errorf("snapshot lookup: trait_uses: %w", err)
	}

	rows, err := tx.Query(
		`SELECT class_name, trait_name, method_name, alias_name, visibility, excluded
		 FROM trait_aliases ORDER BY rowid`)
	if err != nil {
		return fmt.Errorf("snapshot lookup: query trait_aliases: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var adaptation TraitAdaptation
		var excluded int
		if err := rows.Scan(
			&adaptation.ClassName,
			&adaptation.TraitName,
			&adaptation.MethodName,
			&adaptation.AliasName,
			&adaptation.Visibility,
			&excluded,
		); err != nil {
			return fmt.Errorf("snapshot lookup: scan trait_alias: %w", err)
		}
		adaptation.ClassName = normalizeSymbolReference(adaptation.ClassName)
		adaptation.TraitName = normalizeSymbolReference(adaptation.TraitName)
		adaptation.Excluded = excluded != 0
		key := strings.ToLower(adaptation.ClassName)
		l.traitAliases[key] = append(l.traitAliases[key], adaptation)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("snapshot lookup: iterate trait_aliases: %w", err)
	}
	return nil
}

func loadSnapshotEdges(tx *sql.Tx, query string, dst map[string][]string) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return err
		}
		key := strings.ToLower(normalizeSymbolReference(from))
		dst[key] = append(dst[key], normalizeSymbolReference(to))
	}
	return rows.Err()
}

// loadTraitUses loads trait-use edges into both the user-to-trait and
// trait-to-consumer maps, preserving rowid order. Keeping the original names
// lets the consumer lookup mirror the SQL-backed Storage query.
func (l *SnapshotLookup) loadTraitUses(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT class_name, trait_name FROM trait_uses ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var user, trait string
		if err := rows.Scan(&user, &trait); err != nil {
			return err
		}
		user = normalizeSymbolReference(user)
		trait = normalizeSymbolReference(trait)
		l.traitUses[strings.ToLower(user)] = append(l.traitUses[strings.ToLower(user)], trait)
		l.traitConsumers[strings.ToLower(trait)] = append(l.traitConsumers[strings.ToLower(trait)], user)
	}
	return rows.Err()
}

// MethodReturnType returns the declared return type of a method.
func (l *SnapshotLookup) MethodReturnType(class, member string) (analysis.Type, bool) {
	info, ok := l.lookupMember(class, member, analysis.SymbolKindMethod)
	if !ok || info.ReturnType == "" {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(info.ReturnType), true
}

// PropertyType returns the declared type of a property.
func (l *SnapshotLookup) PropertyType(class, property string) (analysis.Type, bool) {
	info, ok := l.lookupMember(class, property, analysis.SymbolKindProperty)
	if !ok || info.DeclaredType == "" {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(info.DeclaredType), true
}

// FunctionExists reports whether a function declaration exists, regardless of
// whether it has a declared return type.
func (l *SnapshotLookup) FunctionExists(function string) bool {
	return l.functions[strings.ToLower(normalizeSymbolReference(function))]
}

// FunctionReturnType returns the declared return type of a function.
func (l *SnapshotLookup) FunctionReturnType(function string) (analysis.Type, bool) {
	info, ok := l.functionReturns[strings.ToLower(normalizeSymbolReference(function))]
	if !ok || info.ReturnType == "" {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(info.ReturnType), true
}

// HasMethod reports whether a class declares or inherits a method.
func (l *SnapshotLookup) HasMethod(class, member string) bool {
	_, ok := l.lookupMember(class, member, analysis.SymbolKindMethod)
	return ok
}

// HasProperty reports whether a class declares or inherits a property.
func (l *SnapshotLookup) HasProperty(class, property string) bool {
	_, ok := l.lookupMember(class, property, analysis.SymbolKindProperty)
	return ok
}

// MethodOwner returns the class that owns a method and the class that declares it.
func (l *SnapshotLookup) MethodOwner(class, member string) (owner, declared string, ok bool) {
	info, found := l.lookupMember(class, member, analysis.SymbolKindMethod)
	if !found {
		return "", "", false
	}
	return info.ParentName, shortSymbolMember(info.Name), true
}

// PropertyOwner returns the class that declares a property.
func (l *SnapshotLookup) PropertyOwner(class, property string) (string, bool) {
	info, ok := l.lookupMember(class, property, analysis.SymbolKindProperty)
	if !ok {
		return "", false
	}
	return info.ParentName, true
}

// ParentClass returns the direct parent of a class.
func (l *SnapshotLookup) ParentClass(class string) (string, bool) {
	parents := l.inheritance[strings.ToLower(normalizeSymbolReference(class))]
	if len(parents) == 0 {
		return "", false
	}
	return parents[0], true
}

// TraitConsumers returns every class or trait that uses trait through trait-use
// edges, directly or transitively. The trait itself is excluded; results are
// case-insensitively deduplicated and ordered by case-folded name then exact
// name, matching Store.Lookup.TraitConsumers. When several trait_uses rows
// spell the same consumer differently by case, the canonical exact spelling
// kept is the lexicographically smallest one, which is what the SQL oracle's
// ORDER BY lower(name), name plus first-row dedupe selects.
func (l *SnapshotLookup) TraitConsumers(trait string) ([]string, bool) {
	start := strings.ToLower(normalizeSymbolReference(strings.TrimSpace(trait)))
	if start == "" {
		return nil, true
	}
	// canonical maps a case-folded consumer key to its slot in out so a later
	// case-variant row can replace the stored spelling without re-expanding or
	// duplicating the consumer.
	canonical := make(map[string]int)
	out := make([]string, 0)
	queue := []string{start}
	for i := 0; i < len(queue); i++ {
		for _, consumer := range l.traitConsumers[queue[i]] {
			key := strings.ToLower(strings.TrimSpace(consumer))
			if key == "" || key == start {
				continue
			}
			if idx, ok := canonical[key]; ok {
				if consumer < out[idx] {
					out[idx] = consumer
				}
				continue
			}
			canonical[key] = len(out)
			out = append(out, consumer)
			queue = append(queue, key)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i]), strings.ToLower(out[j])
		if li != lj {
			return li < lj
		}
		return out[i] < out[j]
	})
	return out, true
}

// Ancestors returns all ancestor classes of a class.
func (l *SnapshotLookup) Ancestors(class string) ([]string, bool) {
	// BFS over the same edge union as the SQL CTE. best keeps the minimum
	// depth per exact name, matching GROUP BY name + MIN(depth); cycles are
	// safe because a name is only re-expanded at a strictly smaller depth.
	class = normalizeSymbolReference(class)
	best := map[string]int{class: 0}
	queue := []string{class}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		depth := best[name]
		if depth >= maxGraphDepth {
			continue
		}
		key := strings.ToLower(name)
		targets := make([]string, 0,
			len(l.traitUses[key])+len(l.inheritance[key])+len(l.implementations[key]))
		targets = append(targets, l.inheritance[key]...)
		targets = append(targets, l.implementations[key]...)
		targets = append(targets, l.traitUses[key]...)
		for _, target := range targets {
			target = normalizeSymbolReference(target)
			next := depth + 1
			if prev, ok := best[target]; ok && prev <= next {
				continue
			}
			best[target] = next
			queue = append(queue, target)
		}
	}

	out := make([]string, 0, len(best))
	for name := range best {
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool {
		if best[out[i]] != best[out[j]] {
			return best[out[i]] < best[out[j]]
		}
		return out[i] < out[j]
	})
	return out, true
}

// canonicalSymbolLookupKey returns the canonical FindSymbolByName lookup key:
// class-like, method, and function names compare case-insensitively, while a
// property member segment (leading "$") stays case-sensitive with its owning
// class segment case-insensitive.
func canonicalSymbolLookupKey(name string) string {
	normalized := normalizeSymbolReference(name)
	class, member, ok := splitSymbolMemberName(normalized)
	if ok && strings.HasPrefix(member, "$") {
		return strings.ToLower(class) + "::" + member
	}
	return strings.ToLower(normalized)
}

// TemplateParamsOf returns the declared template parameters of a symbol.
func (l *SnapshotLookup) TemplateParamsOf(symbolName string) analysis.TemplateParams {
	info, ok := l.symbolsByName[canonicalSymbolLookupKey(symbolName)]
	if !ok {
		return nil
	}
	return analysis.ParseTemplateParams(info.TemplateParams)
}

// TemplateArgsOf returns the decoded template arguments of a symbol.
func (l *SnapshotLookup) TemplateArgsOf(symbolName string) analysis.TemplateArgs {
	info, ok := l.symbolsByName[canonicalSymbolLookupKey(symbolName)]
	if !ok {
		return nil
	}
	return analysis.ParseTemplateArgs(info.TemplateArgs)
}

// ParamTypesOf returns the decoded formal parameter types of a symbol.
func (l *SnapshotLookup) ParamTypesOf(symbolName string) []analysis.CallParam {
	info, ok := l.symbolsByName[canonicalSymbolLookupKey(symbolName)]
	if !ok {
		return nil
	}
	return analysis.ParseCallParams(info.ParamTypes)
}

// lookupMember returns the first declaration reached by the shared member
// lookup policy. Method names are case-insensitive; property names are not.
func (l *SnapshotLookup) lookupMember(class, member string, kind analysis.SymbolKind) (SymbolInfo, bool) {
	class = normalizeSymbolReference(class)
	info, ok, err := resolveMember(snapshotMemberGraph{lookup: l}, class, member, kind, kind == analysis.SymbolKindMethod)
	if err != nil {
		return SymbolInfo{}, false
	}
	return info, ok
}

// snapshotMemberGraph adapts the snapshot's in-memory maps to the member
// lookup policy.
type snapshotMemberGraph struct {
	lookup *SnapshotLookup
}

func (g snapshotMemberGraph) relationTargets(relation memberRelation, from string) ([]string, error) {
	key := strings.ToLower(normalizeSymbolReference(from))
	switch relation {
	case relationInheritance:
		return g.lookup.inheritance[key], nil
	case relationImplementations:
		return g.lookup.implementations[key], nil
	case relationTraitUses:
		return g.lookup.traitUses[key], nil
	default:
		return nil, nil
	}
}

func (g snapshotMemberGraph) traitAdaptations(className string) ([]TraitAdaptation, error) {
	return g.lookup.traitAliases[strings.ToLower(normalizeSymbolReference(className))], nil
}

func (g snapshotMemberGraph) memberDeclarations(classes []string, kind analysis.SymbolKind) ([]SymbolInfo, error) {
	var byClass map[string][]SymbolInfo
	switch kind {
	case analysis.SymbolKindMethod:
		byClass = g.lookup.methodsByClass
	case analysis.SymbolKindProperty:
		byClass = g.lookup.propertiesByClass
	default:
		return nil, nil
	}

	var out []SymbolInfo
	for _, class := range classes {
		out = append(out, byClass[strings.ToLower(normalizeSymbolReference(class))]...)
	}
	return out, nil
}
