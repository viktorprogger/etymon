package indexer

import (
	"path/filepath"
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

	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	incremental := usageNames(t, idx, caller)
	if !reflect.DeepEqual(names, incremental) {
		t.Fatalf("initial %v and incremental %v differ", names, incremental)
	}
}

func TestCallAndConstructorTemplatesAcrossFiles(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Foo.php", `<?php
namespace App;
class Foo {
    public function m(): void {}
}
`)
	writePHPFile(t, dir, "Box.php", `<?php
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
`)
	writePHPFile(t, dir, "id.php", `<?php
namespace App;
/**
 * @template T
 * @param T $value
 * @return T
 */
function id($value) {}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function run() {
    $box = new Box(new Foo());
    $box->get()->m();
    id(new Foo())->m();
}
`)

	idx := newCrossFileIndexer(t, dir)
	names := usageNames(t, idx, caller)
	count := 0
	for _, name := range names {
		if name == "App\\Foo::m" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected constructor and call template bindings across files, got %d in %v", count, names)
	}
}

func TestReindexAllKeepsPhpDocUsages(t *testing.T) {
	dir := t.TempDir()
	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {}
`)
	docFile := writePHPFile(t, dir, "doc.php", `<?php
namespace App;
/** @var \App\A $a */
function f() {}
`)
	idx, err := NewIndexer(IndexerConfig{
		RootPath:       dir,
		WorkspaceRoots: []string{dir},
		DBPath:         filepath.Join(dir, "test.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	if err := idx.ReindexAll(nil); err != nil {
		t.Fatalf("ReindexAll failed: %v", err)
	}
	defer idx.Stop()

	usages, err := idx.FindUsagesByFile(docFile)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	for _, usage := range usages {
		if usage.SymbolName == "App\\A" {
			return
		}
	}
	t.Fatalf("ReindexAll dropped PHPDoc usage: %+v", usages)
}
