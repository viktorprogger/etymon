package store

import (
	"fmt"
	"strings"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// memberRelation identifies one directed edge set used by member lookup.
type memberRelation int

const (
	relationInheritance memberRelation = iota
	relationImplementations
	relationTraitUses
)

// memberPolicySource supplies the graph, adaptation, and member data the
// member lookup policy needs. Implementations adapt SQL rows or in-memory
// maps; the policy itself contains no storage knowledge.
type memberPolicySource interface {
	// relationTargets returns the direct targets of relation from name,
	// preserving declaration order.
	relationTargets(relation memberRelation, from string) ([]string, error)
	// traitAdaptations returns the adaptation rows declared by className,
	// preserving declaration order.
	traitAdaptations(className string) ([]TraitAdaptation, error)
	// memberDeclarations returns declarations of kind for classes in source
	// precedence order.
	memberDeclarations(classes []string, kind analysis.SymbolKind) ([]SymbolInfo, error)
}

type memberLookupStep struct {
	class  string
	member string
}

// memberLookupSteps computes the ordered member probe sequence. Methods
// follow PHP's trait adaptation rules; other member kinds keep the plain
// ancestor order (traits, then parents, then interfaces, recursively).
func memberLookupSteps(graph memberPolicySource, class, member string, kind analysis.SymbolKind) ([]memberLookupStep, error) {
	if kind != analysis.SymbolKindMethod {
		order, err := orderedAncestorNames(graph, class)
		if err != nil {
			return nil, err
		}
		steps := make([]memberLookupStep, 0, len(order))
		for _, name := range order {
			steps = append(steps, memberLookupStep{class: name, member: member})
		}
		return steps, nil
	}

	var steps []memberLookupStep
	visited := make(map[string]bool)
	if err := collectMemberSteps(graph, class, member, true, 0, visited, &steps); err != nil {
		return nil, err
	}
	return steps, nil
}

// resolveMember runs the full member lookup policy: compute the probe steps,
// load declarations for the involved classes, and return the first
// declaration in step order. caseInsensitive applies to member name matching.
func resolveMember(source memberPolicySource, class, member string, kind analysis.SymbolKind, caseInsensitive bool) (SymbolInfo, bool, error) {
	class = normalizeSymbolReference(class)
	steps, err := memberLookupSteps(source, class, member, kind)
	if err != nil {
		return SymbolInfo{}, false, err
	}
	if len(steps) == 0 {
		return SymbolInfo{}, false, nil
	}

	classes := make([]string, 0, len(steps))
	seenClass := make(map[string]bool)
	for _, step := range steps {
		key := strings.ToLower(step.class)
		if seenClass[key] {
			continue
		}
		seenClass[key] = true
		classes = append(classes, step.class)
	}

	declarations, err := source.memberDeclarations(classes, kind)
	if err != nil {
		return SymbolInfo{}, false, err
	}

	byClassMember := make(map[string]SymbolInfo)
	for _, info := range declarations {
		short := shortSymbolMember(info.Name)
		if kind == analysis.SymbolKindProperty {
			short = strings.TrimPrefix(short, "$")
		}
		if caseInsensitive {
			short = strings.ToLower(short)
		}
		key := strings.ToLower(normalizeSymbolReference(info.ParentName)) + "\x00" + short
		if _, exists := byClassMember[key]; !exists {
			byClassMember[key] = info
		}
	}

	for _, step := range steps {
		want := step.member
		if caseInsensitive {
			want = strings.ToLower(want)
		}
		if info, ok := byClassMember[strings.ToLower(normalizeSymbolReference(step.class))+"\x00"+want]; ok {
			return info, true, nil
		}
	}
	return SymbolInfo{}, false, nil
}

// orderedAncestorNames walks the class itself, then traits recursively,
// parents recursively, and interfaces recursively, keeping a case-insensitive
// visited set and the shared depth cap.
func orderedAncestorNames(graph memberPolicySource, class string) ([]string, error) {
	var order []string
	visited := make(map[string]bool)
	var visit func(name string, depth int) error
	visit = func(name string, depth int) error {
		name = normalizeSymbolReference(name)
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

		for _, relation := range []memberRelation{relationTraitUses, relationInheritance, relationImplementations} {
			targets, err := graph.relationTargets(relation, name)
			if err != nil {
				return err
			}
			for _, target := range targets {
				if err := visit(target, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(class, 0); err != nil {
		return nil, err
	}
	return order, nil
}

// collectMemberSteps appends the method probe order for name/want, following
// alias chains, insteadof exclusions, and private-alias visibility.
func collectMemberSteps(graph memberPolicySource, name, want string, allowPrivate bool, depth int, visited map[string]bool, steps *[]memberLookupStep) error {
	name = normalizeSymbolReference(name)
	if name == "" || depth > maxGraphDepth {
		if depth > maxGraphDepth {
			logger.Warn("member lookup exceeded depth cap", "class", name)
		}
		return nil
	}
	privateFlag := "0"
	if allowPrivate {
		privateFlag = "1"
	}
	key := strings.ToLower(name) + "|" + strings.ToLower(want) + "|" + privateFlag
	if visited[key] {
		return nil
	}
	visited[key] = true

	*steps = append(*steps, memberLookupStep{class: name, member: want})

	adaptations, err := graph.traitAdaptations(name)
	if err != nil {
		return err
	}
	traits, err := graph.relationTargets(relationTraitUses, name)
	if err != nil {
		return err
	}

	for _, adaptation := range adaptations {
		if adaptation.Excluded || adaptation.AliasName == "" || !strings.EqualFold(adaptation.AliasName, want) {
			continue
		}
		if !allowPrivate && strings.EqualFold(adaptation.Visibility, "private") {
			continue
		}
		trait, method := resolveAliasTarget(adaptation.TraitName, adaptation.MethodName, adaptations)
		if trait == "" {
			// Unqualified adaptation (`foo as bar`) has no explicit trait
			// name; resolve the alias target against the traits used by this
			// class/trait.
			for _, candidate := range traits {
				if traitMethodExcluded(adaptations, candidate, method) {
					continue
				}
				if err := collectMemberSteps(graph, candidate, method, allowPrivate, depth+1, visited, steps); err != nil {
					return err
				}
			}
			continue
		}
		if err := collectMemberSteps(graph, trait, method, allowPrivate, depth+1, visited, steps); err != nil {
			return err
		}
	}

	for _, trait := range traits {
		if traitMethodExcluded(adaptations, trait, want) {
			continue
		}
		if err := collectMemberSteps(graph, trait, want, allowPrivate, depth+1, visited, steps); err != nil {
			return err
		}
	}

	parents, err := graph.relationTargets(relationInheritance, name)
	if err != nil {
		return err
	}
	for _, parent := range parents {
		if err := collectMemberSteps(graph, parent, want, false, depth+1, visited, steps); err != nil {
			return err
		}
	}

	interfaces, err := graph.relationTargets(relationImplementations, name)
	if err != nil {
		return err
	}
	for _, iface := range interfaces {
		if err := collectMemberSteps(graph, iface, want, false, depth+1, visited, steps); err != nil {
			return err
		}
	}
	return nil
}

// resolveAliasTarget follows alias chains declared in the same adaptation
// block, stopping at a repeated target.
func resolveAliasTarget(trait, method string, adaptations []TraitAdaptation) (string, string) {
	trait = normalizeSymbolReference(trait)
	seen := make(map[string]bool)
	for {
		key := strings.ToLower(trait) + "::" + strings.ToLower(method)
		if seen[key] {
			return trait, method
		}
		seen[key] = true

		nextTrait, nextMethod := "", ""
		for _, ad := range adaptations {
			if ad.Excluded || ad.AliasName == "" || !strings.EqualFold(ad.AliasName, method) {
				continue
			}
			nextTrait, nextMethod = normalizeSymbolReference(ad.TraitName), ad.MethodName
			break
		}
		if nextMethod == "" {
			return trait, method
		}
		trait, method = nextTrait, nextMethod
	}
}

func traitMethodExcluded(adaptations []TraitAdaptation, trait, method string) bool {
	trait = normalizeSymbolReference(trait)
	for _, ad := range adaptations {
		if ad.Excluded && strings.EqualFold(normalizeSymbolReference(ad.TraitName), trait) && strings.EqualFold(ad.MethodName, method) {
			return true
		}
	}
	return false
}

// storageMemberGraph adapts Storage's SQL-backed relation queries to the
// member lookup policy.
type storageMemberGraph struct {
	storage *Storage
}

func (g storageMemberGraph) relationTargets(relation memberRelation, from string) ([]string, error) {
	switch relation {
	case relationInheritance:
		return g.storage.directEdges("inheritance", "child_name", "parent_name", from)
	case relationImplementations:
		return g.storage.directEdges("implementations", "class_name", "interface_name", from)
	case relationTraitUses:
		return g.storage.directEdges("trait_uses", "class_name", "trait_name", from)
	default:
		return nil, fmt.Errorf("unknown member relation %d", relation)
	}
}

func (g storageMemberGraph) traitAdaptations(className string) ([]TraitAdaptation, error) {
	return g.storage.TraitAdaptations(className)
}

func (g storageMemberGraph) memberDeclarations(classes []string, kind analysis.SymbolKind) ([]SymbolInfo, error) {
	if len(classes) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(classes)), ",")
	args := make([]any, 0, len(classes)+1)
	args = append(args, string(kind))
	for _, name := range classes {
		args = append(args, strings.ToLower(normalizeSymbolReference(name)))
	}

	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols
		WHERE kind = ? AND lower(parent_name) IN (` + placeholders + `)
		ORDER BY CASE WHEN ` + StubFilePredicate("file_path") + ` THEN 1 ELSE 0 END, line, col
	`
	rows, err := g.storage.db.Query(query, args...) //nolint:gosec // placeholders are generated internally
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, rows.Err()
}
