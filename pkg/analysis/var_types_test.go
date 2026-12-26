package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const varTypesPreamble = `<?php
namespace App;

class A {
    public function uniqueA(): B {}
    public function getB(): B {}
}

class B {
    public function uniqueB(): void {}
}
`

func TestResolveLocalUsageTypes(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		resolved []string
		bare     []string
	}{
		{
			name:     "parameter type",
			body:     `function paramCase(A $a) { $a->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "new expression",
			body:     `function newCase() { $x = new A(); $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "parenthesized new",
			body:     `function parenCase() { (new A())->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "chain",
			body:     `function chainCase() { (new A())->getB()->uniqueB(); }`,
			resolved: []string{"App\\A::getB", "App\\B::uniqueB"},
		},
		{
			name:     "property of this",
			body:     `class D { private A $p; public function go(): void { $this->p->uniqueA(); } }`,
			resolved: []string{"App\\D::$p", "App\\A::uniqueA"},
		},
		{
			name:     "closure use",
			body:     `function closureCase(A $a) { $fn = function () use ($a) { $a->uniqueA(); }; }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "arrow function",
			body:     `function arrowCase(A $a) { $arrow = fn() => $a->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "closure body is isolated from the enclosing scope",
			body:     `function closureIsolation() { $x = new A(); $cl = function () { $x = new B(); }; $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "closure use by reference copies the outer variable",
			body:     `function closureRefUse(A $a) { $fn = function () use (&$a) { $a->uniqueA(); }; }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "non-static closure binds this",
			body:     `class S { public int $p; public function go(): void { $cl = function () { $this->p; }; } }`,
			resolved: []string{"App\\S::$p"},
		},
		{
			name: "static closure does not bind this",
			body: `class S { public int $p; public function go(): void { $cl = static function () { $this->p; }; } }`,
			bare: []string{"p"},
		},
		{
			name:     "elseif branch environment is merged",
			body:     `function elseifMerge(bool $c, bool $d) { if ($c) { $z = new B(); } elseif ($d) { $z = new A(); } $z->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "elseif condition records usages",
			body:     `function elseifCond(A $a, bool $c) { if ($c) {} elseif ($a->uniqueA()) {} }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "by-ref promoted parameter is keyed by its variable",
			body:     `class R { public function __construct(private A &$a) { $a->uniqueA(); } }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name: "reassignment kills earlier type",
			body: `function reassignCase() { $x = new A(); $x = new B(); $x->uniqueA(); }`,
			bare: []string{"uniqueA"},
		},
		{
			name:     "union branch with the member resolves",
			body:     `function branchCase(bool $c) { if ($c) { $z = new A(); } else { $z = new B(); } $z->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "same class in both branches resolves",
			body:     `function sameBranchCase(bool $c) { if ($c) { $z = new A(); } else { $z = new A(); } $z->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "match union resolves its only matching branch",
			body:     `function matchCase(int $i) { $m = match ($i) { 1 => new A(), default => new B() }; $m->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name:     "coalescing assignment widens to the matching branch",
			body:     `function coalesceCase() { $x = new A(); $x ??= new B(); $x->uniqueA(); }`,
			resolved: []string{"App\\A::uniqueA"},
		},
		{
			name: "undeclared member stays bare",
			body: `function missingCase() { $x = new A(); $x->notDeclaredAnywhere(); }`,
			bare: []string{"notDeclaredAnywhere"},
		},
		{
			name: "anonymous class stays bare",
			body: `function anonymousCase() { $x = new class { public function uniqueA(): void {} }; $x->uniqueA(); }`,
			bare: []string{"uniqueA"},
		},
		{
			name: "dynamic class name stays bare",
			body: `function dynamicCase(string $cls) { $x = new $cls(); $x->uniqueA(); }`,
			bare: []string{"uniqueA"},
		},
		{
			name: "foreach element stays bare",
			body: `function foreachCase(array $items) { foreach ($items as $item) { $item->uniqueA(); } }`,
			bare: []string{"uniqueA"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte(varTypesPreamble + "\n" + tt.body + "\n")

			doc, err := Parse(context.Background(), src, "var_types.php")
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			defer doc.Tree.Close()

			symbols, err := ExtractSymbols(doc)
			if err != nil {
				t.Fatalf("extract symbols error: %v", err)
			}
			resolved := ResolveLocalUsageTypes(doc, symbols)

			gotResolved, gotBare := classifyUsages(resolved)
			if !reflect.DeepEqual(gotResolved, tt.resolved) {
				t.Fatalf("resolved usages = %v, want %v", gotResolved, tt.resolved)
			}
			if !reflect.DeepEqual(gotBare, tt.bare) {
				t.Fatalf("bare usages = %v, want %v", gotBare, tt.bare)
			}
		})
	}
}

// classifyUsages splits member usages into resolved (FQCN::member) and bare
// method names, in source order. Class-type usages, $this and builtins are
// ignored.
func classifyUsages(symbols []Symbol) (resolved, bare []string) {
	type positioned struct {
		pos  uint32
		name string
	}
	var found []positioned
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		found = append(found, positioned{pos: s.Range.StartByte, name: s.Name})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].pos < found[j].pos })

	for _, f := range found {
		name := f.name
		switch {
		case strings.Contains(name, "::"):
			resolved = append(resolved, name)
		case name == "this", strings.Contains(name, "\\"):
			continue
		default:
			if _, ok := builtinTypes[name]; ok {
				continue
			}
			if isSimpleIdentifier(name) {
				bare = append(bare, name)
			}
		}
	}
	return resolved, bare
}

func isSimpleIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, ch := range s {
		switch {
		case ch == '_', ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z':
		case i > 0 && ch >= '0' && ch <= '9':
		default:
			return false
		}
	}
	return true
}
