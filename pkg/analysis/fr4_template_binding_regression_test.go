package analysis

import "testing"

func TestFR4UnparameterizedGenericPropertyStaysUnknown(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Box {
    /** @var T */
    public $value;
}

class Foo { public function target(): void {} }

function run(Box $box) {
    $box->value->target();
}
`
	lookup := &fakeLookup{
		props:   map[string]Type{"app\\box::value": ParseCanonicalType("T")},
		methods: map[string]Type{"t::target": namedClassType("void")},
	}
	resolved, bare := tplResolve(t, src, lookup)
	for _, name := range resolved {
		if name == "T::target" || name == "App\\T::target" || name == "App\\Foo::target" {
			t.Fatalf("unparameterized generic property bound unexpectedly: resolved=%v bare=%v", resolved, bare)
		}
	}
	if !tplContains(bare, "target") {
		t.Fatalf("unparameterized generic property member did not stay bare: resolved=%v bare=%v", resolved, bare)
	}
}

func TestFR4UnknownOwnerPathsDoNotGuessReceiverBindings(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Child {}
class Bar { public function m(): void {} }

/** @return Child<Bar> */
function makeChild() {}

function run() {
    makeChild()->value->m();
    makeChild()->get()->m();
}
`
	lookup := &fakeLookup{
		props:   map[string]Type{"app\\child::value": ParseCanonicalType("T")},
		methods: map[string]Type{"app\\child::get": ParseCanonicalType("T")},
	}
	resolved, bare := tplResolve(t, src, lookup)
	if tplContains(resolved, "App\\Bar::m") {
		t.Fatalf("unknown owner guessed receiver binding: resolved=%v bare=%v", resolved, bare)
	}
	if len(bare) == 0 {
		t.Fatalf("unknown owner member did not degrade to bare: resolved=%v", resolved)
	}
}

func TestFR4InheritedPropertyTemplateUsesReceiverArguments(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Base {
    /** @var T */
    public $value;
}

/**
 * @template T
 * @extends Base<T>
 */
class Child extends Base {}

class Foo { public function target(): void {} }

/** @return Child<Foo> */
function makeChild() {}

function run() {
    makeChild()->value->target();
}
`
	lookup := &tplResolutionLookup{
		fakeLookup: &fakeLookup{props: map[string]Type{
			"app\\child::value": ParseCanonicalType("T"),
		}},
		propertyOwners: map[string]string{"app\\child::value": "App\\Base"},
	}
	resolved, bare := tplResolve(t, src, lookup)
	if !tplContains(resolved, "App\\Foo::target") {
		t.Fatalf("inherited property template did not resolve Foo::target: resolved=%v bare=%v", resolved, bare)
	}
}

func TestFR4MethodTemplateShadowDoesNotInheritReceiverBinding(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T
 */
class Box {
    /**
     * @template T
     * @return T
     */
    public function value() {}
}

class Foo { public function target(): void {} }

/** @return Box<Foo> */
function makeBox() {}

function run() {
    makeBox()->value()->target();
}
`
	resolved, bare := tplResolve(t, src, nil)
	for _, name := range resolved {
		if name == "App\\Foo::target" || name == "T::target" || name == "App\\T::target" {
			t.Fatalf("method-level template inherited receiver binding: resolved=%v bare=%v", resolved, bare)
		}
	}
	if !tplContains(bare, "target") {
		t.Fatalf("method template shadow member did not stay bare: resolved=%v bare=%v", resolved, bare)
	}
}
