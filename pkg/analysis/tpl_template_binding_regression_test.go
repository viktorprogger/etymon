package analysis

import (
	"context"
	"strings"
	"testing"
)

// tplResolutionLookup layers explicit method owners over fakeLookup so tests
// can exercise inherited generic method signatures through the resolver.
type tplResolutionLookup struct {
	*fakeLookup
	methodOwners   map[string]tplMethodOwner
	propertyOwners map[string]string
}

type tplMethodOwner struct {
	owner    string
	declared string
}

var _ ResolutionLookup = (*tplResolutionLookup)(nil)

func (l *tplResolutionLookup) MethodOwner(class, member string) (string, string, bool) {
	if owner, ok := l.methodOwners[strings.ToLower(class+"::"+member)]; ok {
		return owner.owner, owner.declared, true
	}
	return "", "", false
}

func (l *tplResolutionLookup) PropertyOwner(class, property string) (string, bool) {
	if owner, ok := l.propertyOwners[strings.ToLower(class)+"::"+property]; ok {
		return owner, true
	}
	return "", false
}

func newTPLResolver(templates map[string]TemplateParams, args map[string]TemplateArgs) *localResolver {
	return &localResolver{
		classTemplates:    templates,
		classTemplateArgs: args,
		templateCache:     map[string]TemplateParams{},
		templateArgsCache: map[string]TemplateArgs{},
		paramCache:        map[string][]CallParam{},
		deps:              map[string]struct{}{},
	}
}

func tplResolve(t *testing.T, src string, lookup TypeLookup) (resolved, bare []string) {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "template_binding.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	return classifyUsages(ResolveUsageTypes(doc, symbols, lookup))
}

func tplContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func tplUnionMemberSet(typ Type) map[string]bool {
	set := make(map[string]bool, len(typ.Union))
	for _, conjunct := range typ.Union {
		set[Type{Union: []Conjunct{conjunct}}.String()] = true
	}
	return set
}

// TPL-1: mergeTemplateBindings must keep derived bindings when the base map
// has the same template name.
func TestTPL1MergeTemplateBindingsDerivedWins(t *testing.T) {
	base := TemplateBindings{"T": ParseCanonicalType("App\\Bar")}
	derived := TemplateBindings{"T": ParseCanonicalType("App\\Foo")}

	got := mergeTemplateBindings(base, derived)
	if got["T"].String() != "App\\Foo" {
		t.Fatalf("mergeTemplateBindings base=%v derived=%v -> T=%q, want App\\Foo", base, derived, got["T"].String())
	}
}

// TPL-1: a method-level @template T call binding must override the receiver's
// class-level Box<T> binding.
func TestTPL1ReceiverVsCallOverride(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Box {
    /**
     * @template T
     * @param T $value
     * @return T
     */
    public function pick($value) {}
}

class Holder {
    /** @return Box<Bar> */
    public function box() {}
}

class Foo { public function m(): void {} }
class Bar { public function m(): void {} }

function run(Holder $holder) {
    $box = $holder->box();
    $box->pick(new Foo())->m();
}
`
	resolved, bare := tplResolve(t, src, nil)
	if !tplContains(resolved, "App\\Foo::m") || tplContains(resolved, "App\\Bar::m") {
		t.Fatalf("receiver binding overwrote call binding: resolved = %v, bare = %v; want App\\Foo::m and no App\\Bar::m", resolved, bare)
	}
}

// TPL-1: Mid<T> extends Base<array<T>> must resolve Base::get()'s T as
// array<Foo>, so iterating it yields Foo rather than dropping the array layer.
func TestTPL1AncestorArrayBindingOverridesReceiver(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Base {
    /** @return T */
    public function get() {}
}

/**
 * @template T
 * @extends Base<array<T>>
 */
class Mid extends Base {}

class Holder {
    /** @return Mid<Foo> */
    public function mid() {}
}

class Foo { public function m(): void {} }

function run(Holder $holder) {
    foreach ($holder->mid()->get() as $item) {
        $item->m();
    }
}
`
	lookup := &tplResolutionLookup{
		fakeLookup: &fakeLookup{
			methods: map[string]Type{
				"app\\mid::get": ParseCanonicalType("T"),
			},
		},
		methodOwners: map[string]tplMethodOwner{
			"app\\mid::get": {owner: "App\\Base", declared: "get"},
		},
	}
	resolved, bare := tplResolve(t, src, lookup)
	if !tplContains(resolved, "App\\Foo::m") {
		t.Fatalf("Mid<T> extends Base<array<T>> lost the array element binding: resolved = %v, bare = %v; want App\\Foo::m", resolved, bare)
	}
}

// TPL-2: variadic unpacking makes following positional arguments uncertain;
// it must not shift new Foo() into a later template parameter.
func TestTPL2VariadicUnpackIsBindingBarrier(t *testing.T) {
	t.Run("unpacked prefix makes later argument uncertain", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 * @template U
 * @param T $first
 * @param U $second
 * @return T|U
 */
function either($first, $second) {}

class Foo { public function m(): void {} }

function run(array $args) {
    either(...$args, new Foo())->m();
}
`
		resolved, bare := tplResolve(t, src, nil)
		if tplContains(resolved, "App\\Foo::m") {
			t.Fatalf("variadic unpack shifted new Foo() into a template parameter: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "m") {
			t.Fatalf("uncertain template argument resolved the member; resolved = %v, bare = %v", resolved, bare)
		}
	})

	t.Run("fixed argument before unpack still binds", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 * @param T $first
 * @return T
 */
function first($first) {}

class Foo { public function m(): void {} }

function run(array $args) {
    first(new Foo(), ...$args)->m();
}
`
		resolved, bare := tplResolve(t, src, nil)
		if !tplContains(resolved, "App\\Foo::m") {
			t.Fatalf("fixed argument before unpack did not bind T: resolved = %v, bare = %v", resolved, bare)
		}
	})
}

// TPL-3: ancestorBindings must preserve conflicting diamond bindings and must
// not leak child/intermediate template parameters into the target ancestor.
func TestTPL3AncestorBindingsDiamondAndLeakage(t *testing.T) {
	t.Run("diamond preserves both bindings and drops unrelated templates", func(t *testing.T) {
		r := newTPLResolver(
			map[string]TemplateParams{
				"app\\c":    ParseTemplateParams("T"),
				"app\\a":    ParseTemplateParams("U"),
				"app\\b":    ParseTemplateParams("U"),
				"app\\base": ParseTemplateParams("T"),
			},
			map[string]TemplateArgs{
				"app\\c":    ParseTemplateArgs("App\\A<T>;App\\B<T>"),
				"app\\a":    ParseTemplateArgs("App\\Base<list<U>>"),
				"app\\b":    ParseTemplateArgs("App\\Base<U>"),
				"app\\base": nil,
			},
		)
		bindings := r.ancestorBindings("App\\C", []Type{ParseCanonicalType("App\\Foo")}, "App\\Base")
		if _, leaked := bindings["U"]; leaked {
			t.Fatalf("ancestorBindings leaked unrelated intermediate template U: %+v", bindings)
		}
		members := tplUnionMemberSet(bindings["T"])
		if !members["list<App\\Foo>"] || !members["App\\Foo"] {
			t.Fatalf("ancestorBindings diamond lost a binding: T=%q, want both list<App\\Foo> and App\\Foo (all=%+v)", bindings["T"].String(), bindings)
		}
	})

	t.Run("child template does not leak into unparameterized ancestor", func(t *testing.T) {
		r := newTPLResolver(
			map[string]TemplateParams{
				"app\\child": ParseTemplateParams("T"),
				"app\\base":  ParseTemplateParams("T"),
			},
			map[string]TemplateArgs{
				"app\\child": ParseTemplateArgs("App\\Base"),
				"app\\base":  nil,
			},
		)
		bindings := r.ancestorBindings("App\\Child", []Type{ParseCanonicalType("App\\Foo")}, "App\\Base")
		if _, leaked := bindings["T"]; leaked {
			t.Fatalf("child T leaked into Base with no template args: %+v", bindings)
		}
	})
}

// TPL-3 (residual): a template parameter of an intermediate ancestor must
// never be installed as a concrete binding for the target ancestor. Child<T>
// extends Mid (no args), Mid<U> extends Base<U>; resolving Base's T from
// Child must not yield the literal intermediate template name U.
func TestTPL3AncestorBindingsIntermediateTemplateNameNeverLeaks(t *testing.T) {
	r := newTPLResolver(
		map[string]TemplateParams{
			"app\\child": ParseTemplateParams("T"),
			"app\\mid":   ParseTemplateParams("U"),
			"app\\base":  ParseTemplateParams("T"),
		},
		map[string]TemplateArgs{
			"app\\child": ParseTemplateArgs("App\\Mid"),
			"app\\mid":   ParseTemplateArgs("App\\Base<U>"),
			"app\\base":  nil,
		},
	)

	bindings := r.ancestorBindings("App\\Child", []Type{ParseCanonicalType("App\\Foo")}, "App\\Base")

	// Mid's U is unbound along the only path, so Base's T is unknown: no
	// concrete class may be bound, and U must never appear as one.
	for name, value := range bindings {
		if value.IsUnknown() {
			continue
		}
		names := value.AllClassNames()
		for _, className := range names {
			if strings.EqualFold(className, "U") {
				t.Fatalf("ancestorBindings bound %s to intermediate template name %q: %+v", name, className, bindings)
			}
		}
		if len(names) > 0 {
			t.Fatalf("ancestorBindings bound %s to concrete %q; want unknown, mixed, or absent binding (all=%+v)", name, value.String(), bindings)
		}
	}

	// Substituting Base's T must not surface the intermediate template name
	// as a concrete type either.
	for _, expr := range []string{"T", "array<T>"} {
		got := ParseCanonicalType(expr).Substitute(bindings)
		for _, className := range got.AllClassNames() {
			if strings.EqualFold(className, "U") {
				t.Fatalf("Substitute(%s) with ancestor bindings surfaced intermediate template name %q: %q (bindings=%+v)", expr, className, got.String(), bindings)
			}
		}
	}
}

// TYPE-6 flow: an unbound declared template parameter must be seeded as
// unknown when a generic function is called without arguments, so the
// template name never behaves like a real class or leaks through nested
// generic arguments.
func TestTYPE6UnboundDeclaredTemplateSeedsUnknown(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"t::target": namedClassType("void"),
		},
	}

	t.Run("no-argument function return does not resolve T::member", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 * @return T
 */
function make() {}

function run() {
    $x = make();
    $x->target();
}
`
		resolved, bare := tplResolve(t, src, lookup)
		if tplContains(resolved, "T::target") {
			t.Fatalf("unbound template T resolved as a class member: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "target") {
			t.Fatalf("member on unbound template did not stay bare: resolved = %v, bare = %v", resolved, bare)
		}
	})

	t.Run("nested generic template reference is stripped", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 * @return array<array<T>>
 */
function grid() {}

function run() {
    foreach (grid() as $row) {
        foreach ($row as $cell) {
            $cell->target();
        }
    }
}
`
		resolved, bare := tplResolve(t, src, lookup)
		if tplContains(resolved, "T::target") {
			t.Fatalf("nested unbound template T resolved as a class member: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "target") {
			t.Fatalf("nested unbound template did not report bare member: resolved = %v, bare = %v", resolved, bare)
		}
	})
}
