package indexer

import (
	"reflect"
	"sort"
	"testing"
)

type a5SemanticState struct {
	deps    []string
	usages  []string
	symbols []string
}

func a5CaptureSemanticState(t *testing.T, idx *Indexer, files ...string) map[string]a5SemanticState {
	t.Helper()
	state := make(map[string]a5SemanticState, len(files))
	for _, file := range files {
		deps, err := idx.FileDependencies(file)
		if err != nil {
			t.Fatalf("FileDependencies(%s): %v", file, err)
		}
		usages := usageNames(t, idx, file)
		symbolRows, err := idx.FindSymbolsByFile(file)
		if err != nil {
			t.Fatalf("FindSymbolsByFile(%s): %v", file, err)
		}
		symbols := make([]string, 0, len(symbolRows))
		for _, symbol := range symbolRows {
			symbols = append(symbols, symbol.Name)
		}
		sort.Strings(deps)
		sort.Strings(usages)
		sort.Strings(symbols)
		state[file] = a5SemanticState{deps: deps, usages: usages, symbols: symbols}
	}
	return state
}

// TestA5InitialAndReindexAllSemanticParity pins the approved contract that
// eager two-pass indexing and a full rebuild persist the same dependency,
// usage, and declaration state.
func TestA5InitialAndReindexAllSemanticParity(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Targets.php", `<?php
namespace App;
class BoundClass {}
class ValueBound {}
class ParentArg {}
class ImplArg {}
class ParentGeneric {}
interface Iface {}
class Collection {}
class Foo {
    public function m(): void {}
}
`)
	box := writePHPFile(t, dir, "Box.php", `<?php
namespace App;

/**
 * @template T of \App\BoundClass
 * @template TValue of \App\ValueBound
 * @extends ParentGeneric<\App\ParentArg>
 * @implements Iface<\App\ImplArg>
 */
class Box extends ParentGeneric implements Iface {
    /** @var TValue */
    public $value;

    /** @return T */
    public function get() {}

    /** @return Collection<T> */
    public function coll() {}

    /** @return T|\App\BoundClass */
    public function bounded() {}
}
`)
	caller := writePHPFile(t, dir, "Caller.php", `<?php
namespace App;
function run(Foo $foo): void {
    $foo->m();
}
`)

	idx := newCrossFileIndexer(t, dir)
	initial := a5CaptureSemanticState(t, idx, box, caller)

	boxDeps := initial[box].deps
	for _, want := range []string{"App\\BoundClass", "App\\ValueBound", "App\\ParentArg", "App\\ImplArg", "App\\ParentGeneric", "App\\Iface", "App\\Collection"} {
		if !containsName(boxDeps, want) {
			t.Errorf("initial Box dependencies %v missing valid target %q", boxDeps, want)
		}
	}
	for _, noise := range []string{"T", "TValue", "App\\T", "App\\TValue"} {
		if containsName(boxDeps, noise) {
			t.Errorf("initial Box dependencies contain template parameter %q: %v", noise, boxDeps)
		}
	}
	if !containsName(initial[caller].usages, "App\\Foo::m") {
		t.Fatalf("initial Caller usages lost declared target method: %v", initial[caller].usages)
	}

	if err := idx.ReindexAll(nil); err != nil {
		t.Fatalf("ReindexAll failed: %v", err)
	}
	after := a5CaptureSemanticState(t, idx, box, caller)

	if !reflect.DeepEqual(initial, after) {
		t.Errorf("initial and ReindexAll semantic state differ:\ninitial=%v\nafter=%v", initial, after)
	}
	for _, want := range []string{"App\\BoundClass", "App\\ValueBound", "App\\ParentArg", "App\\ImplArg", "App\\ParentGeneric", "App\\Iface", "App\\Collection"} {
		if !containsName(after[box].deps, want) {
			t.Errorf("ReindexAll Box dependencies lost valid target %q: %v", want, after[box].deps)
		}
	}
	for _, noise := range []string{"T", "TValue", "App\\T", "App\\TValue"} {
		if containsName(after[box].deps, noise) {
			t.Errorf("ReindexAll Box dependencies contain template parameter %q: %v", noise, after[box].deps)
		}
	}
	if !containsName(after[caller].usages, "App\\Foo::m") {
		t.Errorf("ReindexAll dropped existing Caller usage App\\Foo::m: %v", after[caller].usages)
	}
}
