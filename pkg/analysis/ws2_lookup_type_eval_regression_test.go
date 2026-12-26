package analysis

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// ws2Lookup extends fakeLookup with declaring-owner information so LOOKUP-1
// can exercise the MethodOwner/PropertyOwner resolution contract.
type ws2Lookup struct {
	*fakeLookup
	methodOwners   map[string][2]string // lowercase "class::member" -> {owner, declared}
	propertyOwners map[string]string    // lowercase "class::prop" -> owner
}

var _ ResolutionLookup = (*ws2Lookup)(nil)

func (l *ws2Lookup) MethodOwner(class, member string) (string, string, bool) {
	owner, ok := l.methodOwners[strings.ToLower(class+"::"+member)]
	if !ok {
		return "", "", false
	}
	return owner[0], owner[1], true
}

func (l *ws2Lookup) PropertyOwner(class, property string) (string, bool) {
	owner, ok := l.propertyOwners[strings.ToLower(class)+"::"+property]
	return owner, ok
}

func ws2Resolve(t *testing.T, src string, lookup TypeLookup) (*localResolver, []string, []string) {
	t.Helper()

	doc, err := Parse(context.Background(), []byte(src), "ws2_regression.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolver, resolvedSymbols := resolveUsageTypes(doc, symbols, lookup)
	if resolver == nil {
		t.Fatalf("resolveUsageTypes returned nil resolver")
	}
	resolved, bare := classifyUsages(resolvedSymbols)
	return resolver, resolved, bare
}

func ws2AssertUsages(t *testing.T, resolved, bare, wantResolved, wantBare []string) {
	t.Helper()
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v", resolved, wantResolved)
	}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v", bare, wantBare)
	}
}

// LOOKUP-1: parent markers in lookup-backed method returns and property types
// resolve relative to the declaring owner, not the receiver class.
func TestLookup1ParentMarkersUseDeclaringOwner(t *testing.T) {
	t.Run("method return", func(t *testing.T) {
		lookup := &ws2Lookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\child::fromparent": ParseCanonicalType("parent"),
					"app\\child::fromchild":  ParseCanonicalType("parent"),
				},
				parents: map[string]string{
					"app\\child":       "App\\ParentClass",
					"app\\parentclass": "App\\Grand",
				},
			},
			methodOwners: map[string][2]string{
				"app\\child::fromparent": {"App\\ParentClass", "fromParent"},
				"app\\child::fromchild":  {"App\\Child", "fromChild"},
			},
		}

		src := `<?php
namespace App;

class Grand {
    public function grandOnly(): void {}
}

class ParentClass extends Grand {
    /** @return parent */
    public function fromParent() {}
    public function parentOnly(): void {}
}

class Child extends ParentClass {
    /** @return parent */
    public function fromChild() {}
}

function run(Child $c) {
    $c->fromParent()->grandOnly();
    $c->fromChild()->parentOnly();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{
				"App\\ParentClass::fromParent",
				"App\\Grand::grandOnly",
				"App\\Child::fromChild",
				"App\\ParentClass::parentOnly",
			},
			nil,
		)
	})

	t.Run("property type", func(t *testing.T) {
		lookup := &ws2Lookup{
			fakeLookup: &fakeLookup{
				props: map[string]Type{
					"app\\child::fromParent": ParseCanonicalType("parent"),
					"app\\child::fromChild":  ParseCanonicalType("parent"),
				},
				parents: map[string]string{
					"app\\child":       "App\\ParentClass",
					"app\\parentclass": "App\\Grand",
				},
			},
			propertyOwners: map[string]string{
				"app\\child::fromParent": "App\\ParentClass",
				"app\\child::fromChild":  "App\\Child",
			},
		}

		src := `<?php
namespace App;

class Grand {
    public function grandPropMethod(): void {}
}

class ParentClass extends Grand {
    /** @var parent */
    public $fromParent;
    public function parentPropMethod(): void {}
}

class Child extends ParentClass {
    /** @var parent */
    public $fromChild;
}

function run(Child $c) {
    $c->fromParent->grandPropMethod();
    $c->fromChild->parentPropMethod();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{
				"App\\ParentClass::$fromParent",
				"App\\Grand::grandPropMethod",
				"App\\Child::$fromChild",
				"App\\ParentClass::parentPropMethod",
			},
			nil,
		)
	})
}

// LOOKUP-2: Traversable detection matches the fully qualified built-in names
// and rejects userland classes that merely share the short name.
func TestLookup2TraversableMatchesOnlyBuiltinNames(t *testing.T) {
	cases := []struct {
		name        string
		ancestor    string
		traversable bool
	}{
		{name: "global Traversable", ancestor: "\\Traversable", traversable: true},
		{name: "global Iterator", ancestor: "\\Iterator", traversable: true},
		{name: "global IteratorAggregate", ancestor: "\\IteratorAggregate", traversable: true},
		{name: "userland Iterator", ancestor: "App\\Iterator", traversable: false},
		{name: "userland IteratorAggregate", ancestor: "App\\IteratorAggregate", traversable: false},
		{name: "userland Traversable", ancestor: "App\\Traversable", traversable: false},
	}

	src := `<?php
namespace App;

class Holder {
    /** @return Collection<Foo> */
    public function getItems() {}
}

function run(Holder $holder) {
    foreach ($holder->getItems() as $item) { $item->m(); }
}
`

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookup := &fakeLookup{
				methods: map[string]Type{
					"app\\foo::m": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\collection": {"App\\Collection", tc.ancestor},
				},
			}

			_, resolved, bare := ws2Resolve(t, src, lookup)
			if tc.traversable {
				ws2AssertUsages(t, resolved, bare,
					[]string{"App\\Holder::getItems", "App\\Foo::m"}, nil)
			} else {
				ws2AssertUsages(t, resolved, bare,
					[]string{"App\\Holder::getItems"}, []string{"m"})
			}
		})
	}
}

// TYPE-2: a non-::class class constant access must not be typed as the
// declaring class, while ::class keeps producing class-string<C>.
func TestType2NonClassConstantIsNotDeclaringClass(t *testing.T) {
	src := `<?php
namespace App;

class C {
    public const X = 1;
    public function m(): void {}
}

function run() {
    $v = C::X;
    $v->m();
    $cls = C::class;
    $obj = new $cls();
    $obj->m();
}
`
	_, resolved, bare := ws2Resolve(t, src, nil)
	ws2AssertUsages(t, resolved, bare,
		[]string{"App\\C::X", "App\\C::m"},
		[]string{"m"},
	)
}

// TYPE-3: new self/static/parent resolve to the enclosing/parent class and do
// not record bogus App\self or App\parent dependencies.
func TestType3NewSelfStaticParentResolve(t *testing.T) {
	lookup := &fakeLookup{
		parents: map[string]string{
			"app\\derived": "App\\Base",
		},
	}

	src := `<?php
namespace App;

class Base {
    public function baseMethod(): void {}
}

class Derived extends Base {
    public function derivedMethod(): void {}
    public function run(): void {
        $a = new self();
        $a->derivedMethod();
        $b = new static();
        $b->derivedMethod();
        $c = new parent();
        $c->baseMethod();
    }
}
`
	resolver, resolved, bare := ws2Resolve(t, src, lookup)
	ws2AssertUsages(t, resolved, bare,
		[]string{
			"App\\Derived::derivedMethod",
			"App\\Derived::derivedMethod",
			"App\\Base::baseMethod",
		},
		nil,
	)

	for dep := range resolver.deps {
		lower := strings.ToLower(dep)
		switch lower {
		case "app\\self", "app\\static", "app\\parent":
			t.Fatalf("bogus relative-scope dependency recorded: %q (deps=%v)", dep, resolver.deps)
		}
	}
}

// TYPE-4: namespace-relative and namespace-qualified names resolve against the
// current namespace, while leading-backslash names stay absolute.
func TestType4NamespaceRelativeAndQualifiedNames(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\sub\\c::m":            namedClassType("void"),
			"other\\c::absmethod":       namedClassType("void"),
			"app\\result::helpermethod": namedClassType("void"),
		},
		funcs: map[string]Type{
			"app\\other\\helper": namedClassType("App\\Result"),
		},
	}

	src := `<?php
namespace App;

class C {
    public function m(): void {}
}

function run() {
    $a = new namespace\C();
    $a->m();

    $b = new Sub\C();
    $b->m();

    $c = new \Other\C();
    $c->absMethod();

    Other\helper()->helperMethod();

    $cls = Sub\C::class;
    $d = new $cls();
    $d->m();
}
`
	_, resolved, bare := ws2Resolve(t, src, lookup)
	ws2AssertUsages(t, resolved, bare,
		[]string{
			"App\\C::m",
			"App\\Sub\\C::m",
			"Other\\C::absMethod",
			"App\\Result::helperMethod",
			"App\\Sub\\C::m",
		},
		nil,
	)
}

// TYPE-5: function calls honor use-function aliases (with global fallback)
// and callable variables resolve their return types.
func TestType5FunctionAliasesAndCallableVariables(t *testing.T) {
	t.Run("use function alias and global fallback", func(t *testing.T) {
		lookup := &fakeLookup{
			methods: map[string]Type{
				"app\\c::wrong": namedClassType("void"),
				"app\\r::ok":    namedClassType("void"),
			},
			funcs: map[string]Type{
				"app\\h":   namedClassType("App\\C"),
				"other\\h": namedClassType("App\\R"),
				"helper":   namedClassType("App\\R"),
			},
		}

		src := `<?php
namespace App;

use function Other\h;

function run() {
    h()->ok();
    helper()->ok();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\R::ok", "App\\R::ok"},
			nil,
		)
	})

	t.Run("callable variable", func(t *testing.T) {
		src := `<?php
namespace App;

class C {
    public function m(): void {}
}

function run() {
    $fn = fn() => new C();
    $fn()->m();
}
`
		_, resolved, bare := ws2Resolve(t, src, nil)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\C::m"},
			nil,
		)
	})
}

// TYPE-5 regression: only `use function` imports provide function-call
// aliases. Class and constant imports sharing a short name must not suppress
// current-namespace or global function fallback.
func TestType5ClassAndConstImportsDoNotShadowFunctions(t *testing.T) {
	t.Run("class import keeps namespaced function", func(t *testing.T) {
		lookup := &fakeLookup{
			methods: map[string]Type{
				"app\\result::ok": namedClassType("void"),
			},
			funcs: map[string]Type{
				"app\\config": namedClassType("App\\Result"),
			},
		}

		src := `<?php
namespace App;

use App\Models\Config;

function run() {
    $v = config()->ok();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\Result::ok"},
			nil,
		)
	})

	t.Run("class import keeps global function fallback", func(t *testing.T) {
		lookup := &fakeLookup{
			methods: map[string]Type{
				"app\\result::ok": namedClassType("void"),
			},
			funcs: map[string]Type{
				"config": namedClassType("App\\Result"),
			},
		}

		src := `<?php
namespace App;

use App\Models\Config;

function run() {
    $v = config()->ok();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\Result::ok"},
			nil,
		)
	})

	t.Run("const import keeps namespaced function", func(t *testing.T) {
		lookup := &fakeLookup{
			methods: map[string]Type{
				"app\\result::ok": namedClassType("void"),
			},
			funcs: map[string]Type{
				"app\\flag": namedClassType("App\\Result"),
			},
		}

		src := `<?php
namespace App;

use const Other\FLAG;

function run() {
    $v = flag()->ok();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\Result::ok"},
			nil,
		)
	})

	t.Run("use function alias still resolves", func(t *testing.T) {
		lookup := &fakeLookup{
			methods: map[string]Type{
				"app\\result::ok": namedClassType("void"),
				"app\\wrong::ok":  namedClassType("void"),
			},
			funcs: map[string]Type{
				"app\\h":   namedClassType("App\\Wrong"),
				"other\\h": namedClassType("App\\Result"),
			},
		}

		src := `<?php
namespace App;

use function Other\h;

function run() {
    h()->ok();
}
`
		_, resolved, bare := ws2Resolve(t, src, lookup)
		ws2AssertUsages(t, resolved, bare,
			[]string{"App\\Result::ok"},
			nil,
		)
	})
}

// TYPE-4 regression: scoped relative-qualified class names resolve against the
// current namespace before lookup and must not record unqualified deps.
func TestType4ScopedRelativeQualifiedClassNames(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\sub\\c::make": namedClassType("App\\Sub\\C"),
			"app\\sub\\c::m":    namedClassType("void"),
			"app\\d::make2":     namedClassType("App\\D"),
			"app\\d::m":         namedClassType("void"),
		},
	}

	src := `<?php
namespace App;

function run() {
    Sub\C::make()->m();
    namespace\D::make2()->m();
}
`
	resolver, resolved, bare := ws2Resolve(t, src, lookup)
	ws2AssertUsages(t, resolved, bare,
		[]string{
			"App\\Sub\\C::make",
			"App\\Sub\\C::m",
			"App\\D::make2",
			"App\\D::m",
		},
		nil,
	)

	deps := make(map[string]bool, len(resolver.deps))
	for dep := range resolver.deps {
		deps[strings.ToLower(strings.TrimPrefix(dep, "\\"))] = true
	}
	for _, bogus := range []string{"sub\\c", "namespace\\d", "d"} {
		if deps[bogus] {
			t.Fatalf("bogus relative dependency %q recorded (deps=%v)", bogus, resolver.deps)
		}
	}
	for _, want := range []string{"app\\sub\\c", "app\\d"} {
		if !deps[want] {
			t.Fatalf("missing normalized dependency %q (deps=%v)", want, resolver.deps)
		}
	}
}

// TYPE-10: leading backslashes are stripped before local symbol-map lookups
// and before normalized persisted lookups.
func TestType10LeadingBackslashNormalizedBeforeLookup(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"remote\\c::remotem": namedClassType("void"),
		},
		funcs: map[string]Type{
			"other\\helper": namedClassType("App\\C"),
		},
	}

	src := `<?php
namespace App;

class C {
    public function m(): void {}
    public static function make(): C { return new C(); }
}

function helper(): C { return new C(); }

function run() {
    $plain = new C();
    $plain->m();

    $a = new \App\C();
    $a->m();

    $b = \App\helper();
    $b->m();

    \App\C::make()->m();

    $remote = new \Remote\C();
    $remote->remoteM();

    \Other\helper()->m();
}
`
	_, resolved, bare := ws2Resolve(t, src, lookup)
	ws2AssertUsages(t, resolved, bare,
		[]string{
			"App\\C::m",
			"App\\C::m",
			"App\\C::m",
			"App\\C::make",
			"App\\C::m",
			"Remote\\C::remoteM",
			"App\\C::m",
		},
		nil,
	)
}

// Local-only property resolution must treat the receiver's class name
// case-insensitively and report the declaration owner despite the casing
// difference between `new c()` and `class C`.
func TestLocalCaseVariantReceiverResolvesLocalProperty(t *testing.T) {
	lookups := []struct {
		name   string
		lookup TypeLookup
	}{
		{name: "nil lookup", lookup: nil},
		{name: "empty lookup", lookup: &fakeLookup{}},
	}

	src := `<?php
namespace App;

class D {
    public function m(): void {}
}

class C {
    public D $prop;
}

function run() {
    $c = new c();
    $c->prop->m();
}
`

	for _, tc := range lookups {
		t.Run(tc.name, func(t *testing.T) {
			_, resolved, bare := ws2Resolve(t, src, tc.lookup)
			ws2AssertUsages(t, resolved, bare,
				[]string{"App\\C::$prop", "App\\D::m"},
				nil,
			)
		})
	}
}
