package analysis

import "testing"

// TPL-3 (end-to-end): a child template parameter must never leak into an
// unparameterized ancestor's own template parameter. Child<T> extends Base
// (no template args) means Base's T is unknown for a Child<Bar> receiver, so
// Base::get(): T and Base::$value: T must stay unresolved rather than bind to
// Bar.
func TestTPL3EndToEndUnparameterizedAncestorDoesNotLeakChildBinding(t *testing.T) {
	t.Run("ancestor method return stays unresolved", func(t *testing.T) {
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
 * @extends Base
 */
class Child extends Base {}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Foo { public function m(): void {} }
class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->get()->m();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\child::get": ParseCanonicalType("T"),
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\child::get": {owner: "App\\Base", declared: "get"},
			},
		}

		resolved, bare := tplResolve(t, src, lookup)
		if tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("child T leaked into unparameterized ancestor Base: resolved = %v, bare = %v", resolved, bare)
		}
		if tplContains(resolved, "App\\Foo::m") {
			t.Fatalf("unexpected Foo resolution: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "m") {
			t.Fatalf("unparameterized ancestor template resolved the member; resolved = %v, bare = %v", resolved, bare)
		}
	})

	t.Run("ancestor property stays unresolved", func(t *testing.T) {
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
 * @extends Base
 */
class Child extends Base {}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Foo { public function m(): void {} }
class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->value->m();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				props: map[string]Type{
					"app\\child::value": ParseCanonicalType("T"),
				},
			},
			propertyOwners: map[string]string{
				"app\\child::value": "App\\Base",
			},
		}

		resolved, bare := tplResolve(t, src, lookup)
		if tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("child T leaked into unparameterized ancestor Base property: resolved = %v, bare = %v", resolved, bare)
		}
		if tplContains(resolved, "App\\Foo::m") {
			t.Fatalf("unexpected Foo resolution: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "m") {
			t.Fatalf("unparameterized ancestor template property resolved the member; resolved = %v, bare = %v", resolved, bare)
		}
	})

	t.Run("intermediate template hop does not resurrect child binding", func(t *testing.T) {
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
 * @template U
 * @extends Base<U>
 */
class Mid extends Base {}

/**
 * @template T
 * @extends Mid
 */
class Child extends Mid {}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Foo { public function m(): void {} }
class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->get()->m();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\child::get": ParseCanonicalType("T"),
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\child::get": {owner: "App\\Base", declared: "get"},
			},
		}

		resolved, bare := tplResolve(t, src, lookup)
		if tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("child T leaked through intermediate template into Base: resolved = %v, bare = %v", resolved, bare)
		}
		if tplContains(resolved, "App\\Foo::m") {
			t.Fatalf("unexpected Foo resolution: resolved = %v, bare = %v", resolved, bare)
		}
		if !tplContains(bare, "m") {
			t.Fatalf("intermediate unparameterized template resolved the member; resolved = %v, bare = %v", resolved, bare)
		}
	})
}

// TPL-3 complement: keeping the child binding out of unparameterized ancestors
// must not break valid child generic behavior, either through an explicit
// ancestor template argument or on the child's own template parameters.
func TestTPL3EndToEndChildGenericBindingStillResolves(t *testing.T) {
	t.Run("explicit ancestor template argument resolves method return", func(t *testing.T) {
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
 * @extends Base<T>
 */
class Child extends Base {}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->get()->m();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\child::get": ParseCanonicalType("T"),
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\child::get": {owner: "App\\Base", declared: "get"},
			},
		}

		resolved, bare := tplResolve(t, src, lookup)
		if !tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("Child<Bar> extends Base<T> lost ancestor binding: resolved = %v, bare = %v; want App\\Bar::m", resolved, bare)
		}
	})

	t.Run("explicit ancestor template argument resolves property", func(t *testing.T) {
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

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->value->m();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				props: map[string]Type{
					"app\\child::value": ParseCanonicalType("T"),
				},
			},
			propertyOwners: map[string]string{
				"app\\child::value": "App\\Base",
			},
		}

		resolved, bare := tplResolve(t, src, lookup)
		if !tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("Child<Bar> extends Base<T> lost inherited property binding: resolved = %v, bare = %v; want App\\Bar::m", resolved, bare)
		}
	})

	t.Run("child own template parameter resolves method return", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 */
class Child {
    /** @return T */
    public function own() {}
}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->own()->m();
}
`
		resolved, bare := tplResolve(t, src, nil)
		if !tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("Child<Bar>::own() lost its own template binding: resolved = %v, bare = %v; want App\\Bar::m", resolved, bare)
		}
	})

	t.Run("child own template parameter resolves property", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T
 */
class Child {
    /** @var T */
    public $own;
}

class Holder {
    /** @return Child<Bar> */
    public function child() {}
}

class Bar { public function m(): void {} }

function run(Holder $holder) {
    $holder->child()->own->m();
}
`
		resolved, bare := tplResolve(t, src, nil)
		if !tplContains(resolved, "App\\Bar::m") {
			t.Fatalf("Child<Bar>::$own lost its own template binding: resolved = %v, bare = %v; want App\\Bar::m", resolved, bare)
		}
	})
}
