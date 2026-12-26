package analysis

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type fakeLookup struct {
	methods   map[string]Type           // lowercase "class::member"
	props     map[string]Type           // lowercase class + "::" + exact property
	funcs     map[string]Type           // lowercase function
	parents   map[string]string         // lowercase class -> parent
	ancestors map[string][]string       // lowercase class -> ancestors
	templates map[string]TemplateParams // lowercase symbol name -> templates
	args      map[string]TemplateArgs   // lowercase symbol name -> decoded template arguments
	params    map[string][]CallParam    // lowercase symbol name -> decoded parameter types
}

var _ ResolutionLookup = (*fakeLookup)(nil)

func (f *fakeLookup) MethodReturnType(class, member string) (Type, bool) {
	t, ok := f.methods[strings.ToLower(class+"::"+member)]
	return t, ok
}

func (f *fakeLookup) PropertyType(class, property string) (Type, bool) {
	t, ok := f.props[strings.ToLower(class)+"::"+property]
	return t, ok
}

func (f *fakeLookup) FunctionReturnType(function string) (Type, bool) {
	t, ok := f.funcs[strings.ToLower(function)]
	return t, ok
}

func (f *fakeLookup) HasMethod(class, member string) bool {
	_, ok := f.MethodReturnType(class, member)
	return ok
}

func (f *fakeLookup) HasProperty(class, property string) bool {
	_, ok := f.PropertyType(class, property)
	return ok
}

func (f *fakeLookup) ParentClass(class string) (string, bool) {
	parent, ok := f.parents[strings.ToLower(class)]
	return parent, ok
}

func (f *fakeLookup) TemplateParamsOf(symbolName string) TemplateParams {
	return f.templates[strings.ToLower(symbolName)]
}

func (f *fakeLookup) Ancestors(class string) ([]string, bool) {
	ancestors, ok := f.ancestors[strings.ToLower(class)]
	if !ok {
		return []string{class}, true
	}
	return ancestors, true
}

func (f *fakeLookup) TemplateArgsOf(symbolName string) TemplateArgs {
	return f.args[strings.ToLower(symbolName)]
}

func (f *fakeLookup) ParamTypesOf(symbolName string) []CallParam {
	return f.params[strings.ToLower(symbolName)]
}

func (f *fakeLookup) MethodOwner(class, member string) (string, string, bool) {
	return "", "", false
}

func (f *fakeLookup) PropertyOwner(class, property string) (string, bool) {
	return "", false
}

func TestResolveUsageTypesWithLookup(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\remotea::first":     namedClassType("void"),
			"app\\remotea::chain":     namedClassType("App\\RemoteB"),
			"app\\remotea::shared":    namedClassType("void"),
			"app\\remotea::onlya":     namedClassType("void"),
			"app\\remoteb::shared":    namedClassType("void"),
			"app\\remoteb::second":    namedClassType("void"),
			"app\\remotec::go":        namedClassType("void"),
			"app\\remoted::third":     namedClassType("void"),
			"app\\remoteparent::base": namedClassType("void"),
		},
		props: map[string]Type{
			"app\\remotea::prop": namedClassType("App\\RemoteC"),
		},
		funcs: map[string]Type{
			"helper": namedClassType("App\\RemoteD"),
		},
		parents: map[string]string{
			"app\\local": "App\\RemoteParent",
		},
	}

	src := []byte(`<?php
namespace App;

class Local extends RemoteParent {
    public function run(): void {
        $a = new RemoteA();
        $a->first();
        $a->chain()->second();
        $a->prop->go();
        $fn = helper();
        $fn->third();
        $u = rand() ? new RemoteA() : new RemoteB();
        $u->shared();
        $u->onlyA();
        parent::base();
    }
}
`)

	doc, err := Parse(context.Background(), src, "lookup.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, lookup)

	gotResolved, gotBare := classifyUsages(resolved)
	wantResolved := []string{
		"App\\RemoteA::first",
		"App\\RemoteA::chain",
		"App\\RemoteB::second",
		"App\\RemoteA::$prop",
		"App\\RemoteC::go",
		"App\\RemoteD::third",
		"App\\RemoteA::onlyA",
		"App\\RemoteParent::base",
	}
	if !reflect.DeepEqual(gotResolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v", gotResolved, wantResolved)
	}
	if !reflect.DeepEqual(gotBare, []string{"shared"}) {
		t.Fatalf("bare usages = %v, want [shared]", gotBare)
	}
}

func TestResolveUsageTypesDistinguishesMemberKindsWithSameName(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\holder::value": namedClassType("void"),
		},
		props: map[string]Type{
			"app\\holder::value": namedClassType("int"),
		},
	}

	src := []byte(`<?php
namespace App;

class Holder {
    public function value(): void {}
    public int $value;
}

function run(Holder $obj) {
    $obj->value();
    $obj->value;
}
`)

	doc, err := Parse(context.Background(), src, "memberkind.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	gotResolved, gotBare := classifyUsages(ResolveUsageTypes(doc, symbols, lookup))
	wantResolved := []string{"App\\Holder::value", "App\\Holder::$value"}
	if !reflect.DeepEqual(gotResolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v", gotResolved, wantResolved)
	}
	if len(gotBare) != 0 {
		t.Fatalf("bare usages = %v, want none", gotBare)
	}
}

func TestResolveUsageTypesWithoutLookupStaysBare(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Local {
    public function run(): void {
        $a = new RemoteA();
        $a->first();
    }
}
`)
	doc, err := Parse(context.Background(), src, "nolookup.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	gotResolved, gotBare := classifyUsages(ResolveLocalUsageTypes(doc, symbols))
	if len(gotResolved) != 0 {
		t.Fatalf("resolved usages without lookup = %v, want none", gotResolved)
	}
	if !reflect.DeepEqual(gotBare, []string{"first"}) {
		t.Fatalf("bare usages = %v, want [first]", gotBare)
	}
}

func TestResolveUsageTypesGenericContainers(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\foo::m": namedClassType("void"),
		},
		ancestors: map[string][]string{
			"app\\collection":  {"App\\Collection", "\\Traversable"},
			"app\\notiterable": {"App\\NotIterable"},
			"app\\traversable": {"App\\Traversable"},
		},
	}

	src := []byte(`<?php
namespace App;

class Holder {
    /** @return Collection<Foo> */
    public function getItems() {}
    /** @return NotIterable<Foo> */
    public function getBad() {}
    /** @return array<string,Foo> */
    public function getMap() {}
}

function run(Holder $holder) {
    foreach ($holder->getItems() as $item) { $item->m(); }
    foreach ($holder->getItems() as $k => $v) { $v->m(); }
    foreach ($holder->getBad() as $b) { $b->m(); }
    $first = $holder->getItems()[0];
    $first->m();
    $mapped = $holder->getMap()['k'];
    $mapped->m();
}
`)

	doc, err := Parse(context.Background(), src, "generic.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, lookup)
	gotResolved, gotBare := classifyUsages(resolved)

	wantResolved := []string{
		"App\\Holder::getItems",
		"App\\Foo::m",
		"App\\Holder::getItems",
		"App\\Foo::m",
		"App\\Holder::getBad",
		"App\\Holder::getItems",
		"App\\Foo::m",
		"App\\Holder::getMap",
		"App\\Foo::m",
	}
	if !reflect.DeepEqual(gotResolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v", gotResolved, wantResolved)
	}
	if !reflect.DeepEqual(gotBare, []string{"m"}) {
		t.Fatalf("bare usages = %v, resolved = %v, want one bare m from the non-iterable class", gotBare, gotResolved)
	}
}

func TestResolveUsageTypesReceiverTemplateArguments(t *testing.T) {
	lookup := &tplResolutionLookup{
		fakeLookup: &fakeLookup{
			methods: map[string]Type{
				"app\\collection::first": ParseCanonicalType("T"),
				"app\\foo::m":            namedClassType("void"),
			},
			templates: map[string]TemplateParams{
				"app\\collection": {{Name: "T"}},
			},
			ancestors: map[string][]string{
				"app\\collection": {"App\\Collection", "App\\Traversable"},
			},
		},
		methodOwners: map[string]tplMethodOwner{
			"app\\collection::first": {owner: "App\\Collection", declared: "first"},
		},
	}

	src := []byte(`<?php
namespace App;

class Holder {
    /** @return Collection<Foo> */
    public function items() {}
}

function run(Holder $holder) {
    $collection = $holder->items();
    $first = $collection->first();
    $first->m();
}
`)

	doc, err := Parse(context.Background(), src, "templates.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, lookup)
	gotResolved, _ := classifyUsages(resolved)

	found := false
	for _, name := range gotResolved {
		if name == "App\\Foo::m" {
			found = true
		}
	}
	if !found {
		t.Fatalf("template return type not substituted: %v", gotResolved)
	}
}

func TestResolveUsageTypesClassStringReceiver(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\foo::m":    namedClassType("void"),
			"app\\foo::make": namedClassType("void"),
		},
	}

	src := []byte(`<?php
namespace App;

class Holder {
    /** @return class-string<Foo> */
    public function cls() {}
}

function run(Holder $holder) {
    $cls = $holder->cls();
    $obj = new $cls();
    $obj->m();
    $cls::make();
}
`)

	doc, err := Parse(context.Background(), src, "classstring.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, lookup)
	gotResolved, _ := classifyUsages(resolved)

	want := map[string]bool{"App\\Foo::m": false, "App\\Foo::make": false}
	for _, name := range gotResolved {
		if _, ok := want[name]; ok {
			want[name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("class-string receiver did not resolve %s; resolved = %v", name, gotResolved)
		}
	}
}

func TestAncestorBindingsPropagatesTemplateArgs(t *testing.T) {
	lookup := &fakeLookup{
		templates: map[string]TemplateParams{
			"app\\collection": {{Name: "T"}},
		},
		ancestors: map[string][]string{
			"app\\collection": {"App\\Collection", "App\\Traversable"},
		},
	}
	r := &localResolver{
		lookup:     lookup,
		resolution: lookup,
		classTemplates: map[string]TemplateParams{
			"app\\intcollection": {{Name: "U"}},
		},
		classTemplateArgs: map[string]TemplateArgs{
			"app\\intcollection": ParseTemplateArgs("App\\Collection<App\\Foo>"),
		},
		templateCache:     map[string]TemplateParams{},
		templateArgsCache: map[string]TemplateArgs{},
	}

	bindings := r.ancestorBindings("App\\IntCollection", nil, "App\\Collection")
	if got := bindings["T"].String(); got != "App\\Foo" {
		t.Fatalf("T = %q, want App\\Foo (bindings %+v)", got, bindings)
	}

	// Ancestor template_args are applied after, and override, explicit
	// receiver arguments.
	bindings = r.ancestorBindings("App\\IntCollection", []Type{ParseCanonicalType("App\\Bar")}, "App\\Collection")
	if got := bindings["T"].String(); got != "App\\Foo" {
		t.Fatalf("template_args binding = %q, want App\\Foo", got)
	}
}

func TestBindCallTemplates(t *testing.T) {
	templates := TemplateParams{{Name: "T"}, {Name: "K"}}

	bindings := bindCallTemplates(templates, ParseCallParams("$x=T"), []callArg{{Type: ParseCanonicalType("App\\Foo")}})
	if got := bindings["T"].String(); got != "App\\Foo" {
		t.Fatalf("T = %q, want App\\Foo", got)
	}

	bindings = bindCallTemplates(templates, ParseCallParams("$x=array<T>"), []callArg{{Type: ParseCanonicalType("array<int,App\\Foo>")}})
	if got := bindings["T"].String(); got != "App\\Foo" {
		t.Fatalf("array shape T = %q, want App\\Foo", got)
	}

	bindings = bindCallTemplates(templates, ParseCallParams("$x=array<K,T>"), []callArg{{Type: ParseCanonicalType("array<string,App\\Foo>")}})
	if got := bindings["K"].String(); got != "string" || bindings["T"].String() != "App\\Foo" {
		t.Fatalf("keyed array bindings = %+v", bindings)
	}

	// A scalar argument still binds the template to that scalar type.
	bindings = bindCallTemplates(templates, ParseCallParams("$x=T"), []callArg{{Type: ParseCanonicalType("string")}})
	if got := bindings["T"].String(); got != "string" {
		t.Fatalf("scalar T = %q, want string", got)
	}

	// Repeated bindings union; an unknown branch makes the binding unknown.
	bindings = bindCallTemplates(templates, ParseCallParams("$x=T;$y=T"), []callArg{
		{Type: ParseCanonicalType("App\\Foo")},
		{Type: ParseCanonicalType("App\\Bar")},
	})
	if got := bindings["T"].String(); got != "App\\Foo|App\\Bar" {
		t.Fatalf("merged T = %q", got)
	}
}

func TestResolveUsageTypesCallAndConstructorTemplates(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\foo::m": namedClassType("void"),
		},
	}

	src := []byte(`<?php
namespace App;

/**
 * @template T
 */
class Box {
    /** @param T $value */
    public function __construct($value) {}
    /** @return T */
    public function get() {}
}

/**
 * @template T
 * @param T $value
 * @return T
 */
function id($value) {}

function run() {
    $box = new Box(new Foo());
    $box->get()->m();
    id(new Foo())->m();
}
`)

	doc, err := Parse(context.Background(), src, "calltemplates.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, lookup)
	gotResolved, _ := classifyUsages(resolved)

	count := 0
	for _, name := range gotResolved {
		if name == "App\\Foo::m" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected constructor and call template bindings, got %d in %v", count, gotResolved)
	}
}

func TestPartialConstructorTemplateBindings(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @template T
 * @template U
 */
class Pair {
    /** @param T $first */
    public function __construct($first) {}
    /** @return T */
    public function first() {}
}

class Foo { public function m(): void {} }
class Bar { public function m(): void {} }

function run() {
    $pair = new Pair(new Foo());
    $pair->first()->m();
}
`)
	doc, err := Parse(context.Background(), src, "partial.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, &fakeLookup{
		methods: map[string]Type{"app\\foo::m": namedClassType("void")},
	})
	gotResolved, _ := classifyUsages(resolved)
	found := false
	for _, n := range gotResolved {
		if n == "App\\Foo::m" {
			found = true
		}
	}
	if !found {
		t.Fatalf("partially bound Pair<T,U> did not substitute T; resolved=%v", gotResolved)
	}
}

func TestParseTemplateArgs(t *testing.T) {
	if got := ParseTemplateArgs(""); got != nil {
		t.Errorf("ParseTemplateArgs(%q) = %v, want nil", "", got)
	}
	if got := ParseTemplateArgs(" ; ; "); got != nil {
		t.Errorf("ParseTemplateArgs(empty parts) = %v, want nil", got)
	}

	got := ParseTemplateArgs("App\\First<App\\Inner>;;<;App\\Second")
	want := []string{"App\\First<App\\Inner>", "App\\Second"}
	if len(got) != len(want) {
		t.Fatalf("ParseTemplateArgs malformed = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("ParseTemplateArgs[%d] = %q, want %q", i, got[i].String(), want[i])
		}
	}
}
