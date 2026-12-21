package store

import (
	"database/sql"
	"fmt"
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
		ad.Excluded = excluded != 0
		out = append(out, ad)
	}
	return out, rows.Err()
}

// MemberFamily returns the declarations of member in class's type family:
// ancestors first, then descendants. Visibility filtering is left to callers
// because the index does not store member visibility.
func (s *Storage) MemberFamily(class, member string) ([]SymbolInfo, error) {
	member = strings.TrimPrefix(member, "$")
	if class == "" || member == "" {
		return nil, nil
	}
	types, err := s.memberTypeClosure(class)
	if err != nil {
		return nil, err
	}
	if len(types) == 0 {
		return nil, nil
	}

	kind := analysis.SymbolKindMethod
	caseInsensitive := true
	if !s.isMethodSymbol(class + "::" + member) {
		kind = analysis.SymbolKindProperty
		caseInsensitive = false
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
			if !strings.EqualFold(short, member) {
				continue
			}
		} else if short != member {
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

// normalizeMemberUsageName strips "$" from a property member so a declaration
// name (Class::$prop) matches usage rows (Class::prop). Method names are
// unchanged.
func normalizeMemberUsageName(name string) string {
	idx := strings.Index(name, "::")
	if idx < 0 {
		return name
	}
	member := name[idx+2:]
	if strings.HasPrefix(member, "$") {
		return name[:idx+2] + member[1:]
	}
	return name
}

func splitMemberName(name string) (string, string) {
	if idx := strings.Index(name, "::"); idx >= 0 {
		return name[:idx], name[idx+2:]
	}
	return "", name
}

// memberTypeClosure returns class plus every ancestor and descendant. Member
// references may be stored under any of them, depending on the receiver's
// static type.
func (s *Storage) memberTypeClosure(class string) ([]string, error) {
	ancestors, err := s.FindAncestors(class)
	if err != nil {
		return nil, err
	}
	descendants, err := s.FindDescendants(class)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(ancestors)+len(descendants))
	out := make([]string, 0, len(ancestors)+len(descendants))
	add := func(names []string) {
		for _, name := range names {
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, name)
		}
	}
	add(ancestors)
	add(descendants)
	return out, nil
}

// FindAllReferences returns unique usage positions for name. Member names
// expand across ancestors and descendants so an override or a parent call is
// counted once; class-like names keep FindReferences behavior.
func (s *Storage) FindAllReferences(name string) ([]UsageInfo, error) {
	normalized := normalizeMemberUsageName(strings.TrimPrefix(strings.TrimSpace(name), "\\"))
	if !strings.Contains(normalized, "::") {
		return s.FindReferences(normalized)
	}

	class, member := splitMemberName(normalized)
	member = strings.TrimPrefix(member, "$")
	if class == "" || member == "" {
		return nil, nil
	}

	types, err := s.memberTypeClosure(class)
	if err != nil {
		return nil, err
	}
	if len(types) == 0 {
		return nil, nil
	}

	args := make([]any, 0, len(types))
	placeholders := make([]string, 0, len(types))
	for _, typ := range types {
		args = append(args, typ+"::"+member)
		placeholders = append(placeholders, "?")
	}
	where := "symbol_name IN (" + strings.Join(placeholders, ",") + ")"
	if s.isMethodSymbol(normalized) {
		lowered := make([]string, len(types))
		for i := range types {
			lowered[i] = "lower(?)"
		}
		where = "lower(symbol_name) IN (" + strings.Join(lowered, ",") + ")"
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
func (s *Storage) FindMemberDefinition(class, member string) (*SymbolInfo, error) {
	member = strings.TrimPrefix(member, "$")
	if class == "" || member == "" {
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
