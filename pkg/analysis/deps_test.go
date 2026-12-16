package analysis

import (
	"context"
	"reflect"
	"testing"
)

func dependenciesFor(t *testing.T, src string) []string {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "deps.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	return CollectTypeDependencies(doc, symbols)
}

func assertContainsDeps(t *testing.T, deps []string, want ...string) {
	t.Helper()
	have := make(map[string]struct{}, len(deps))
	for _, d := range deps {
		have[d] = struct{}{}
	}
	for _, w := range want {
		if _, ok := have[w]; !ok {
			t.Fatalf("dependencies %v missing %q", deps, w)
		}
	}
}

func TestCollectTypeDependenciesReceiverClasses(t *testing.T) {
	deps := dependenciesFor(t, `<?php
namespace App;
function f() {
    $a = new RemoteA();
    $a->first();
    $b = helper();
    $b->second();
}
`)
	assertContainsDeps(t, deps, "App\\RemoteA", "helper")
}

func TestCollectTypeDependenciesSignatureTypes(t *testing.T) {
	deps := dependenciesFor(t, `<?php
namespace App;
class Service {
    public function items(): Collection<Item> {}
    public Item $current;
}
`)
	assertContainsDeps(t, deps, "App\\Collection", "App\\Item")
}

func TestCollectTypeDependenciesParentMarker(t *testing.T) {
	deps := dependenciesFor(t, `<?php
namespace App;
class Child extends Base {
    public function run(): void {
        parent::initialize();
    }
}
`)
	assertContainsDeps(t, deps, "App\\Base")
}

func TestCollectTypeDependenciesTraitUsesAndAdaptations(t *testing.T) {
	deps := dependenciesFor(t, `<?php
namespace App;
class C {
    use TraitA, TraitB {
        TraitB::foo insteadof TraitA;
        TraitA::foo as bar;
    }
}
`)
	assertContainsDeps(t, deps, "App\\TraitA", "App\\TraitB")
}

func TestDeclaredDependencyNames(t *testing.T) {
	doc, err := Parse(context.Background(), []byte(`<?php
namespace App;
class A {}
interface I {}
trait T {}
enum E {}
function helper() {}
`), "declared.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	got := DeclaredDependencyNames(symbols)
	want := []string{"App\\A", "App\\E", "App\\I", "App\\T", "App\\helper"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("declared names = %v, want %v", got, want)
	}
}
