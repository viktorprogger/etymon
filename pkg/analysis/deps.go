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
// ResolveLocalUsageTypes while avoiding a second AST walk.
func ResolveLocalUsageTypesWithDeps(doc *Document, symbols []Symbol) ([]Symbol, []string) {
	recorder := &dependencyRecorder{deps: make(map[string]struct{})}
	r, out := resolveUsageTypes(doc, symbols, recorder)
	return out, collectTypeDependencies(r, recorder.deps, symbols)
}

// CollectTypeDependencies returns every name whose declaration can influence
// Pass 2 for this file: receiver classes consulted during resolution, class
// names from signature types (including generic arguments), parent classes, and
// the traits referenced by trait uses and trait adaptations.
// It deliberately over-approximates.
func CollectTypeDependencies(doc *Document, symbols []Symbol) []string {
	_, deps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	if doc != nil && doc.Tree != nil {
		contexts := phpDocNamespaceContextsFromDoc(doc)
		seen := make(map[string]struct{}, len(deps))
		for _, dep := range deps {
			seen[dep] = struct{}{}
		}
		var walk func(*treesitter.Node)
		walk = func(n *treesitter.Node) {
			if n == nil {
				return
			}
			if n.Kind() == "function_call_expression" {
				if fn := n.ChildByFieldName("function"); fn != nil {
					switch fn.Kind() {
					case "name", "qualified_name", "relative_name":
						callInfo := phpDocNamespaceContextAt(contexts, int(fn.Range().StartByte)) //nolint:gosec // tree-sitter positions are non-negative
						for _, candidate := range FunctionCallCandidates(callInfo, nodeText(fn, doc.Content)) {
							seen[candidate] = struct{}{}
						}
					}
				}
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				walk(n.NamedChild(i))
			}
		}
		walk(doc.Tree.RootNode())
		deps = deps[:0]
		for dep := range seen {
			deps = append(deps, dep)
		}
		sort.Strings(deps)
	}
	return deps
}

func collectTypeDependencies(r *localResolver, recorderDeps map[string]struct{}, symbols []Symbol) []string {
	seen := make(map[string]struct{})
	// Usage symbols already carry the canonical lexical name selected during
	// extraction. Keep those names as dependencies too, notably for qualified
	// function calls whose return type does not require a lookup during Pass 2.
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name != "" && !strings.HasPrefix(symbol.Name, "$") {
			seen[symbol.Name] = struct{}{}
		}
	}
	if r != nil {
		for name := range r.deps {
			seen[name] = struct{}{}
		}
	}
	for name := range recorderDeps {
		seen[name] = struct{}{}
	}
	for _, s := range symbols {
		for _, name := range s.ReturnType.AllClassNames() {
			seen[name] = struct{}{}
		}
		for _, name := range s.DeclaredType.AllClassNames() {
			seen[name] = struct{}{}
		}
		for _, iface := range s.Interfaces {
			seen[iface] = struct{}{}
		}
		if s.ParentName != "" && (isClassLikeKind(s.Kind) || isTraitRelationshipKind(s.Kind)) {
			seen[s.ParentName] = struct{}{}
		}
	}

	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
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
