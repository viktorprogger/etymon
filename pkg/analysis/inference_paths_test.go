package analysis

import (
	"context"
	"reflect"
	"testing"
)

// resolveInferenceUsages parses src, extracts its symbols and resolves member
// usages with lookup. It returns the resolved (FQCN::member) and bare names in
// source order, using the same classification as the other type-resolution
// tests.
func resolveInferenceUsages(t *testing.T, src string, lookup TypeLookup) (resolved, bare []string) {
	t.Helper()

	doc, err := Parse(context.Background(), []byte(src), "inference.php")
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

func TestTryCatchFinallyEnvironmentMerging(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		resolved []string
	}{
		{
			name:     "try and catch assignments union",
			body:     `function f(bool $c) { try { $x = new A(); } catch (\Exception $e) { $x = new B(); } $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "catch assignment reaches the merged environment",
			body:     `function f(bool $c) { try { $x = new A(); } catch (\Exception $e) { $x = new B(); } $x->uniqueB(); }`,
			resolved: []string{"App\\B::uniqueB"},
		},
		{
			name:     "assignment in try survives an unrelated catch",
			body:     `function f() { try { $x = new A(); } catch (\Exception $e) {} $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "finally assignment is visible after try",
			body:     `function f() { try { } finally { $y = new B(); } $y->uniqueB(); }`,
			resolved: []string{"App\\B::uniqueB"},
		},
		{
			name:     "try and finally assignments union",
			body:     `function f() { try { $x = new A(); } finally { $x = new B(); } $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, _ := resolveInferenceUsages(t, varTypesPreamble+"\n"+tt.body+"\n", nil)
			if !reflect.DeepEqual(resolved, tt.resolved) {
				t.Fatalf("resolved usages = %v, want %v", resolved, tt.resolved)
			}
		})
	}
}

func TestLoopBodyEnvironment(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "while",
			body: `function f(bool $c) { while ($c) { $x = new A(); } $x->uniqueA(); }`,
		},
		{
			name: "for",
			body: `function f() { for ($i = 0; $i < 3; $i++) { $x = new A(); } $x->uniqueA(); }`,
		},
		{
			name: "foreach",
			body: `function f(array $items) { foreach ($items as $item) { $x = new A(); } $x->uniqueA(); }`,
		},
		{
			name: "do",
			body: `function f(bool $c) { do { $x = new A(); } while ($c); $x->uniqueA(); }`,
		},
		{
			name: "loop body sees the entry environment",
			body: `function f(bool $c) { $x = new A(); while ($c) { $x->uniqueA(); } }`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, _ := resolveInferenceUsages(t, varTypesPreamble+"\n"+tt.body+"\n", nil)
			want := []string{"App\\A::uniqueA"}
			if !reflect.DeepEqual(resolved, want) {
				t.Fatalf("resolved usages = %v, want %v", resolved, want)
			}
		})
	}
}

func TestScopedCallReceiverChains(t *testing.T) {
	src := `<?php
namespace App;

class Widget {
    public function render(): void {}
}

class Factory {
    public static function make(): Widget {}
    public function go(): void { self::make()->render(); }
}

function run() { Factory::make()->render(); }
`
	resolved, _ := resolveInferenceUsages(t, src, nil)
	want := []string{
		"App\\Factory::make",
		"App\\Widget::render",
		"App\\Factory::make",
		"App\\Widget::render",
	}
	if !reflect.DeepEqual(resolved, want) {
		t.Fatalf("resolved usages = %v, want %v", resolved, want)
	}
}

func TestScopedCallReceiverChainThroughLookup(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\remotefactory::build": namedClassType("App\\RemoteWidget"),
			"app\\remotewidget::draw":   namedClassType("void"),
		},
	}
	src := `<?php
namespace App;

function run() { RemoteFactory::build()->draw(); }
`
	resolved, _ := resolveInferenceUsages(t, src, lookup)
	want := []string{"App\\RemoteFactory::build", "App\\RemoteWidget::draw"}
	if !reflect.DeepEqual(resolved, want) {
		t.Fatalf("resolved usages = %v, want %v", resolved, want)
	}
}

func TestBindPatternByRefBindsElementType(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\foo::m": namedClassType("void"),
		},
		ancestors: map[string][]string{
			"app\\collection": {"App\\Collection", "App\\Traversable"},
		},
	}
	src := `<?php
namespace App;

class Holder {
    /** @return Collection<Foo> */
    public function items() {}
}

function run(Holder $holder) {
    foreach ($holder->items() as &$item) { $item->m(); }
}
`
	resolved, _ := resolveInferenceUsages(t, src, lookup)
	want := []string{"App\\Holder::items", "App\\Foo::m"}
	if !reflect.DeepEqual(resolved, want) {
		t.Fatalf("resolved usages = %v, want %v", resolved, want)
	}
}

func TestBindPatternDestructuringDoesNotLeakOuterType(t *testing.T) {
	lookup := &fakeLookup{
		methods: map[string]Type{
			"app\\foo::m": namedClassType("void"),
		},
		ancestors: map[string][]string{
			"app\\collection": {"App\\Collection", "App\\Traversable"},
		},
	}
	src := `<?php
namespace App;

class Holder {
    /** @return Collection<Foo> */
    public function items() {}
}

class Bar {
    public function n(): void {}
}

function run(Holder $holder) {
    $item = new Bar();
    $other = new Bar();
    foreach ($holder->items() as [$item, [$nested]]) {
        $item->m();
        $nested->m();
        $other->n();
    }
}
`
	resolved, bare := resolveInferenceUsages(t, src, lookup)
	wantResolved := []string{"App\\Holder::items", "App\\Bar::n"}
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v", resolved, wantResolved)
	}
	// Destructured names are intentionally unknown: the outer $item type must
	// not leak into the loop body, and nested patterns bind nothing.
	if !reflect.DeepEqual(bare, []string{"m", "m"}) {
		t.Fatalf("bare usages = %v, want [m m]", bare)
	}
}
