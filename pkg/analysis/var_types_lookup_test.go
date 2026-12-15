package analysis

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type fakeLookup struct {
	methods map[string]Type   // lowercase "class::member"
	props   map[string]Type   // lowercase class + "::" + exact property
	funcs   map[string]Type   // lowercase function
	parents map[string]string // lowercase class -> parent
}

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
		"App\\RemoteA::prop",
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
