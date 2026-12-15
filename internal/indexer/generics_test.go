package indexer

import (
	"reflect"
	"testing"
)

func TestGenericContainerForeachResolvesCrossFile(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Collection.php", `<?php
namespace App;
class Collection implements \IteratorAggregate {
    public function getIterator(): \Traversable {}
}
`)
	writePHPFile(t, dir, "Foo.php", `<?php
namespace App;
class Foo {
    public function m(): void {}
}
`)
	writePHPFile(t, dir, "Holder.php", `<?php
namespace App;
class Holder {
    /** @return Collection<Foo> */
    public function items() {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function run(Holder $holder) {
    foreach ($holder->items() as $item) {
        $item->m();
    }
}
`)

	idx := newCrossFileIndexer(t, dir)
	initial := usageNames(t, idx, caller)
	if !containsName(initial, "App\\Foo::m") {
		t.Fatalf("foreach element not resolved through generic container: %v", initial)
	}

	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	incremental := usageNames(t, idx, caller)
	if !reflect.DeepEqual(initial, incremental) {
		t.Fatalf("initial %v and incremental %v differ", initial, incremental)
	}
}

func TestTemplateArgsPropagateThroughExtends(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Collection.php", `<?php
namespace App;
/**
 * @template T
 */
class Collection {
    /** @return T */
    public function first() {}
}
`)
	writePHPFile(t, dir, "Foo.php", `<?php
namespace App;
class Foo {
    public function m(): void {}
}
`)
	writePHPFile(t, dir, "IntCollection.php", `<?php
namespace App;
/**
 * @extends Collection<Foo>
 */
class IntCollection extends Collection {}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function run(IntCollection $collection) {
    $collection->first()->m();
}
`)

	idx := newCrossFileIndexer(t, dir)
	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\Foo::m") {
		t.Fatalf("template argument from @extends not propagated: %v", names)
	}
}
