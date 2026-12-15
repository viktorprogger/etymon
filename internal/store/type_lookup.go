package store

import (
	"database/sql"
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
type Lookup struct {
	storage *Storage
}

// NewLookup creates a type lookup backed by s.
func NewLookup(s *Storage) *Lookup {
	return &Lookup{storage: s}
}

var _ analysis.TypeLookup = (*Lookup)(nil)

func (l *Lookup) MethodReturnType(class, member string) (analysis.Type, bool) {
	text, ok, err := l.storage.MethodReturnType(class, member)
	if err != nil {
		logger.Warn("method return type lookup failed", "class", class, "member", member, "error", err)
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
		logger.Warn("property type lookup failed", "class", class, "property", property, "error", err)
		return analysis.Type{}, false
	}
	if !ok {
		return analysis.Type{}, false
	}
	return analysis.ParseCanonicalType(text), true
}

func (l *Lookup) FunctionReturnType(function string) (analysis.Type, bool) {
	text, ok, err := l.storage.FunctionReturnType(function)
	if err != nil {
		logger.Warn("function return type lookup failed", "function", function, "error", err)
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
		logger.Warn("method existence lookup failed", "class", class, "member", member, "error", err)
		return false
	}
	return ok
}

func (l *Lookup) HasProperty(class, property string) bool {
	ok, err := l.storage.HasProperty(class, property)
	if err != nil {
		logger.Warn("property existence lookup failed", "class", class, "property", property, "error", err)
		return false
	}
	return ok
}

// MethodOwner returns the class that declares the resolved method.
func (l *Lookup) MethodOwner(class, member string) (string, bool) {
	info, ok, err := l.storage.lookupMember(class, member, analysis.SymbolKindMethod, true)
	if err != nil || !ok {
		return "", false
	}
	return info.ParentName, true
}

// PropertyOwner returns the class that declares the resolved property.
func (l *Lookup) PropertyOwner(class, property string) (string, bool) {
	info, ok, err := l.storage.lookupMember(class, property, analysis.SymbolKindProperty, false)
	if err != nil || !ok {
		return "", false
	}
	return info.ParentName, true
}

// ParentClass returns the direct parent class of class, if any.
func (l *Lookup) ParentClass(class string) (string, bool) {
	parents, err := l.storage.directEdges("inheritance", "child_name", "parent_name", class)
	if err != nil {
		logger.Warn("parent lookup failed", "class", class, "error", err)
		return "", false
	}
	if len(parents) == 0 {
		return "", false
	}
	return parents[0], true
}

// Member lookup order follows PHP closely: the class itself, its traits
// (recursively), then parents (recursively), then interfaces (recursively).
func (s *Storage) orderedAncestors(class string) ([]string, error) {
	var order []string
	visited := make(map[string]bool)
	var visit func(name string, depth int) error
	visit = func(name string, depth int) error {
		if name == "" {
			return nil
		}
		key := strings.ToLower(name)
		if visited[key] {
			return nil
		}
		if depth > maxGraphDepth {
			logger.Warn("ancestor walk exceeded depth cap", "class", class, "depth", depth)
			return nil
		}
		visited[key] = true
		order = append(order, name)

		traits, err := s.directEdges("trait_uses", "class_name", "trait_name", name)
		if err != nil {
			return err
		}
		for _, trait := range traits {
			if err := visit(trait, depth+1); err != nil {
				return err
			}
		}
		parents, err := s.directEdges("inheritance", "child_name", "parent_name", name)
		if err != nil {
			return err
		}
		for _, parent := range parents {
			if err := visit(parent, depth+1); err != nil {
				return err
			}
		}
		interfaces, err := s.directEdges("implementations", "class_name", "interface_name", name)
		if err != nil {
			return err
		}
		for _, iface := range interfaces {
			if err := visit(iface, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(class, 0); err != nil {
		return nil, err
	}
	return order, nil
}

func (s *Storage) directEdges(table, fromCol, toCol, from string) ([]string, error) {
	query := "SELECT " + toCol + " FROM " + table + " WHERE lower(" + fromCol + ") = lower(?)" //nolint:gosec // table and columns are internal constants
	rows, err := s.db.Query(query, from)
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
		out = append(out, name)
	}
	return out, rows.Err()
}

func (s *Storage) lookupMember(class, member string, kind analysis.SymbolKind, caseInsensitive bool) (SymbolInfo, bool, error) {
	order, err := s.orderedAncestors(class)
	if err != nil {
		return SymbolInfo{}, false, err
	}
	if len(order) == 0 {
		return SymbolInfo{}, false, nil
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(order)), ",")
	args := make([]any, 0, len(order)+1)
	args = append(args, string(kind))
	for _, name := range order {
		args = append(args, strings.ToLower(name))
	}

	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols
		WHERE kind = ? AND lower(parent_name) IN (` + placeholders + `)
	`
	rows, err := s.db.Query(query, args...) //nolint:gosec // placeholders are generated internally
	if err != nil {
		return SymbolInfo{}, false, err
	}
	defer rows.Close()

	byClass := make(map[string]SymbolInfo)
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return SymbolInfo{}, false, err
		}
		short := shortSymbolMember(info.Name)
		if kind == analysis.SymbolKindProperty {
			short = strings.TrimPrefix(short, "$")
		}
		match := short == member
		if caseInsensitive {
			match = strings.EqualFold(short, member)
		}
		if !match {
			continue
		}
		key := strings.ToLower(info.ParentName)
		if _, exists := byClass[key]; !exists {
			byClass[key] = info
		}
	}
	if err := rows.Err(); err != nil {
		return SymbolInfo{}, false, err
	}

	for _, name := range order {
		if info, ok := byClass[strings.ToLower(name)]; ok {
			return info, true, nil
		}
	}
	return SymbolInfo{}, false, nil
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

// FunctionReturnType returns the canonical return type of a function. PHP
// function names are case-insensitive.
func (s *Storage) FunctionReturnType(function string) (string, bool, error) {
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
	return s.walkGraph(class, true)
}

// FindDescendants returns class and every descendant reached through
// inheritance, implementations, and trait use.
func (s *Storage) FindDescendants(class string) ([]string, error) {
	return s.walkGraph(class, false)
}

func (s *Storage) walkGraph(class string, ancestors bool) ([]string, error) {
	edgeJoin := "lower(e.child) = lower(a.name)"
	edgeSelect := "e.parent"
	if !ancestors {
		edgeJoin = "lower(e.parent) = lower(a.name)"
		edgeSelect = "e.child"
	}

	query := `
WITH RECURSIVE
edges(child, parent) AS (
    SELECT child_name, parent_name FROM inheritance
    UNION SELECT class_name, interface_name FROM implementations
    UNION SELECT class_name, trait_name FROM trait_uses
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
