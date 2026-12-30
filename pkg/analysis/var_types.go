package analysis

import "strings"

// TypeLookup resolves declarations that may live in other files. Implementations
// are expected to be backed by the current index snapshot and to follow PHP name
// semantics (class/method names case-insensitive, properties case-sensitive).
type TypeLookup interface {
	MethodReturnType(class, member string) (Type, bool)
	PropertyType(class, property string) (Type, bool)
	FunctionReturnType(function string) (Type, bool)
	HasMethod(class, member string) bool
	HasProperty(class, property string) bool
}

// FunctionDeclarationLookup is an optional existence-only capability for
// lookups backed by indexed function declarations.
type FunctionDeclarationLookup interface {
	FunctionExists(function string) bool
}

// TraitConsumerLookup is an optional extension implemented by lookups that can
// report the transitive consumers of a trait through trait-use edges (both
// classes and traits, including nested trait composition). The resolver uses
// it to resolve `$this->property` inside a trait that does not declare or
// inherit the property from its own ancestry. It is intentionally not part of
// ResolutionLookup so existing lookup implementations keep compiling unchanged.
type TraitConsumerLookup interface {
	TraitConsumers(trait string) ([]string, bool)
}

// ResolutionLookup is the complete lookup contract consumed by type
// resolution: the base TypeLookup plus the graph, template and signature
// extensions the resolver consults. Implementations that only provide
// TypeLookup still resolve base declarations, but the resolver negotiates this
// single contract for all extension capabilities.
type ResolutionLookup interface {
	TypeLookup

	// ParentClass returns the direct parent class of class, if any. It backs
	// `parent::` and the `parent` type marker.
	ParentClass(class string) (string, bool)
	// Ancestors returns class and everything it reaches through inheritance,
	// interfaces and trait uses. It decides whether a generic class is
	// Traversable.
	Ancestors(class string) ([]string, bool)
	// TemplateParamsOf returns the declared template parameters of a class or
	// function/method symbol.
	TemplateParamsOf(symbolName string) TemplateParams
	// TemplateArgsOf returns the decoded @extends/@implements parent types of
	// a class-like symbol.
	TemplateArgsOf(symbolName string) TemplateArgs
	// ParamTypesOf returns a symbol's decoded formal parameter types.
	ParamTypesOf(symbolName string) []CallParam
	// MethodOwner reports which class owns a method and which class declares it,
	// so usages point at the definition rather than the receiver.
	MethodOwner(class, member string) (owner, declared string, ok bool)
	// PropertyOwner reports which class declares a property.
	PropertyOwner(class, property string) (string, bool)
}

type lookupResult struct {
	typ    Type
	name   string
	member string
	ok     bool
}

// ScopeTypes maps variable names (with "$") to their inferred type.
type ScopeTypes map[string]Type

type methodSignature struct {
	Class      string
	Method     string
	Return     Type
	Params     TemplateParams
	ParamTypes string
}

type functionSignature struct {
	Name       string
	Return     Type
	Params     TemplateParams
	ParamTypes string
}

// exprEnvDep records one variable-environment value an expression type was
// computed from. A memoized entry is only reusable while every recorded value
// still matches the live environment, so memo results stay exact even when the
// environment is mutated outside the epoch-bumping walk helpers.
type exprEnvDep struct {
	name string
	typ  Type
}

type exprCacheEntry struct {
	envEpoch   uint64
	scopeEpoch uint64
	typ        Type
	envDeps    []exprEnvDep
}

type localResolver struct {
	doc        *Document
	ns         *NamespaceInfo
	env        ScopeTypes
	envEpoch   uint64
	scopeEpoch uint64
	exprCache  map[uintptr]exprCacheEntry
	// envDepScan accumulates the environment values read during the current
	// outermost exprType evaluation; envScanDepth tracks nesting so the
	// buffer is released once the outermost evaluation returns.
	envDepScan   []exprEnvDep
	envScanDepth int
	class        string
	// enclosingClass tracks the effective enclosing named class context used
	// for function-scope classification. It mirrors enclosingNamedClass for
	// the node currently being visited and is maintained during the DFS walk;
	// it can differ from class on malformed trees (nameless class-like
	// ancestors, anonymous-class trailing siblings, genuine nested functions).
	enclosingClass string
	// walking reports that a resolver walk is active, so nested recursive walk
	// calls keep the enclosingClass seeded by the outermost walk.
	walking    bool
	methods    map[string]methodSignature   // lowercase "class::method"
	properties map[string]Type              // exact "class::$prop"
	functions  map[string]functionSignature // lowercase name
	fixes      map[uint32]string            // usage start byte -> resolved name
	lookup     TypeLookup
	resolution ResolutionLookup // lookup negotiated once as the composite contract
	cache      map[string]lookupResult
	deps       map[string]struct{}
	// astDeps, when non-nil, collects AST dependencies during this walk
	// instead of requiring a second full-tree traversal.
	astDeps *astDependencyCollector
	// functionCalls, when non-nil, collects function-call name spans during
	// this walk so Pass 2 does not need a second full-tree traversal.
	functionCalls *functionCallCollector
	// classTemplates holds template declarations from the current document;
	// templateCache memoizes lookups for the rest.
	classTemplates    map[string]TemplateParams
	classTemplateArgs map[string]TemplateArgs
	templateCache     map[string]TemplateParams
	templateArgsCache map[string]TemplateArgs
	paramCache        map[string][]CallParam
}

// ResolveLocalUsageTypes rewrites usage symbol names that can be resolved from
// local scope information (parameters, properties, new, @var, $this, local
// assignments). Unresolvable usages are returned unchanged.
//
// Only member calls whose receiver resolves to exactly one class and whose
// member is declared in the same document are rewritten; cross-file
// validation is a later stage.
func ResolveLocalUsageTypes(doc *Document, symbols []Symbol) []Symbol {
	return ResolveUsageTypes(doc, symbols, nil)
}

// ResolveUsageTypes resolves usage receivers from local scope first and then
// from lookup when a declaration is not in the current document. Unresolved or
// ambiguous usages keep their existing name.
func ResolveUsageTypes(doc *Document, symbols []Symbol, lookup TypeLookup) []Symbol {
	return ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, nil)
}

// ResolveUsageTypesWithNamespaceInfo is ResolveUsageTypes with an explicitly
// supplied namespace/alias context. The info is treated as read-only; a nil
// value falls back to the document's own context. This lets Pass 2 reuse the
// immutable NamespaceInfo captured during Pass 1 without rescanning the tree.
func ResolveUsageTypesWithNamespaceInfo(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) []Symbol {
	_, out := resolveUsageTypesWithNamespace(doc, symbols, lookup, nsInfo)
	return out
}

// ResolveUsageTypesAndFunctionCallUsages resolves usage types and function-call
// usages in one Pass 2 resolver walk, returning the same symbol slice content
// and order as ResolveUsageTypesWithNamespaceInfo followed by
// ResolveFunctionCallUsages.
func ResolveUsageTypesAndFunctionCallUsages(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) []Symbol {
	if doc == nil || doc.Tree == nil {
		return symbols
	}
	var collector *functionCallCollector
	if lookup != nil {
		collector = newFunctionCallCollector(doc, lookup)
	}
	_, resolved := resolveUsageTypesInternal(doc, symbols, lookup, nsInfo, nil, collector)
	if collector == nil {
		return resolved
	}
	collector.resolveSpans()
	return collector.apply(resolved)
}

// resolveUsageTypes runs one resolution pass and returns the resolver state
// together with the rewritten symbols, so callers can inspect inferred types
// and collected dependencies.
func resolveUsageTypes(doc *Document, symbols []Symbol, lookup TypeLookup) (*localResolver, []Symbol) {
	return resolveUsageTypesWithNamespace(doc, symbols, lookup, nil)
}

func resolveUsageTypesWithNamespace(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) (*localResolver, []Symbol) {
	return resolveUsageTypesInternal(doc, symbols, lookup, nsInfo, nil, nil)
}

// resolveUsageTypesWithDependencyScan runs the same resolution pass as
// resolveUsageTypes while collecting AST dependencies during the resolver's
// walk. Pass 2 resolution keeps calling resolveUsageTypesWithNamespace with a
// nil scanner, so it performs no dependency work.
func resolveUsageTypesWithDependencyScan(doc *Document, symbols []Symbol, lookup TypeLookup, scan *astDependencyCollector) (*localResolver, []Symbol) {
	return resolveUsageTypesInternal(doc, symbols, lookup, nil, scan, nil)
}

func resolveUsageTypesInternal(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo, scan *astDependencyCollector, functionCalls *functionCallCollector) (*localResolver, []Symbol) {
	if doc == nil || doc.Tree == nil {
		return nil, symbols
	}
	if nsInfo == nil {
		nsInfo = buildNamespaceInfoFromDoc(doc)
	}

	r := &localResolver{
		doc:               doc,
		ns:                nsInfo,
		env:               ScopeTypes{},
		methods:           make(map[string]methodSignature),
		properties:        make(map[string]Type),
		functions:         make(map[string]functionSignature),
		fixes:             make(map[uint32]string),
		lookup:            lookup,
		cache:             make(map[string]lookupResult),
		deps:              make(map[string]struct{}),
		astDeps:           scan,
		functionCalls:     functionCalls,
		classTemplates:    make(map[string]TemplateParams),
		classTemplateArgs: make(map[string]TemplateArgs),
		templateCache:     make(map[string]TemplateParams),
		templateArgsCache: make(map[string]TemplateArgs),
		paramCache:        make(map[string][]CallParam),
	}
	if resolution, ok := lookup.(ResolutionLookup); ok {
		r.resolution = resolution
	}

	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindMethod:
			if s.ParentName != "" {
				key := strings.ToLower(s.ParentName + "::" + shortMemberName(s.Name))
				r.methods[key] = methodSignature{Class: s.ParentName, Method: shortMemberName(s.Name), Return: s.ReturnType, Params: s.TemplateParams, ParamTypes: s.ParamTypes}
			}
		case SymbolKindProperty:
			if s.ParentName != "" {
				r.properties[s.ParentName+"::"+strings.TrimPrefix(shortMemberName(s.Name), "$")] = s.DeclaredType
			}
		case SymbolKindFunction:
			r.functions[strings.ToLower(s.Name)] = functionSignature{Name: s.Name, Return: s.ReturnType, Params: s.TemplateParams, ParamTypes: s.ParamTypes}
		case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
			if len(s.TemplateParams) > 0 {
				r.classTemplates[strings.ToLower(s.Name)] = s.TemplateParams
			}
			if s.TemplateArgs != "" {
				r.classTemplateArgs[strings.ToLower(s.Name)] = ParseTemplateArgs(s.TemplateArgs)
			}
		}
	}

	r.walk(doc.Tree.RootNode())
	for _, typ := range r.env {
		r.recordType(typ)
	}

	if len(r.fixes) == 0 {
		return r, symbols
	}

	out := make([]Symbol, len(symbols))
	copy(out, symbols)
	for i := range out {
		if out[i].Kind != SymbolKindUsage {
			continue
		}
		if name, ok := r.fixes[out[i].Range.StartByte]; ok && name != "" {
			out[i].Name = name
		}
	}
	return r, out
}

func shortMemberName(name string) string {
	if i := strings.LastIndex(name, "::"); i >= 0 {
		return name[i+2:]
	}
	return name
}
