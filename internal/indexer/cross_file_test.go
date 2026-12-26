package indexer

import (
	"os"
	"path/filepath"
	"testing"
)

func writePHPFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write %s: %v", name, err)
	}
	return path
}

func newCrossFileIndexer(t *testing.T, dir string) *Indexer {
	t.Helper()
	idx, err := NewIndexer(IndexerConfig{
		RootPath: dir,
		DBPath:   filepath.Join(dir, "test.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)
	idx.Start()
	idx.WaitForReady()
	return idx
}

func usageNames(t *testing.T, idx *Indexer, file string) []string {
	t.Helper()
	usages, err := idx.FindUsagesByFile(file)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	names := make([]string, 0, len(usages))
	for _, u := range usages {
		names = append(names, u.SymbolName)
	}
	return names
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestReindexFileResolvesCrossFileChain(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {
    public function getB(): B {}
}
`)
	writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B {
    public function run(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(A $a) {
    $a->getB()->run();
}
`)

	idx := newCrossFileIndexer(t, dir)

	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}

	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\A::getB") {
		t.Fatalf("cross-file method getB not resolved; usages = %v", names)
	}
	if !containsName(names, "App\\B::run") {
		t.Fatalf("chained method run not resolved; usages = %v", names)
	}
}

func TestReindexFileResolvesInheritedAndPropertyMembers(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Base.php", `<?php
namespace App;
class Base {
    public function inherited(): B {}
    public B $prop;
}
`)
	writePHPFile(t, dir, "Child.php", `<?php
namespace App;
class Child extends Base {}
`)
	writePHPFile(t, dir, "Target.php", `<?php
namespace App;
class B {
    public function run(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(Child $c) {
    $c->inherited()->run();
    $c->prop->run();
    $c->missing()->run();
}
`)

	idx := newCrossFileIndexer(t, dir)

	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}

	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\Base::inherited") {
		t.Fatalf("inherited method not resolved; usages = %v", names)
	}
	if !containsName(names, "App\\Base::$prop") {
		t.Fatalf("inherited property not resolved; usages = %v", names)
	}
	if containsName(names, "App\\Base::missing") {
		t.Fatalf("missing member must stay unresolved; usages = %v", names)
	}
}

func TestInitialScanRunsPass2(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {
    public function getB(): B {}
}
`)
	writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B {
    public function run(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(A $a) {
    $a->getB()->run();
}
`)

	idx := newCrossFileIndexer(t, dir)

	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\A::getB") || !containsName(names, "App\\B::run") {
		t.Fatalf("initial scan did not resolve cross-file usages; usages = %v", names)
	}
}

func TestTwoPassVisibilityBarrierBatchSizes(t *testing.T) {
	run := func(t *testing.T, batchSize string) []string {
		t.Helper()
		t.Setenv("PHP_LSP_BATCH_SIZE", batchSize)
		dir := t.TempDir()

		writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {
    public function getB(): B {}
}
`)
		writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B {
    public function run(): void {}
}
`)
		caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(A $a) {
    $a->getB()->run();
}
`)
		idx := newCrossFileIndexer(t, dir)
		return usageNames(t, idx, caller)
	}

	small := run(t, "1")
	large := run(t, "100")
	if !containsName(small, "App\\B::run") {
		t.Fatalf("batch=1 did not resolve the cross-file chain; usages = %v", small)
	}
	if !containsName(large, "App\\B::run") {
		t.Fatalf("batch=100 did not resolve the cross-file chain; usages = %v", large)
	}
	if len(small) != len(large) {
		t.Fatalf("batch size changed usage rows: batch=1 %v, batch=100 %v", small, large)
	}
	for idx := range small {
		if small[idx] != large[idx] {
			t.Fatalf("batch size changed usage rows: batch=1 %v, batch=100 %v", small, large)
		}
	}
}

func TestInitialScanTerminatesOnDependencyCycle(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A extends B {}
`)
	writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B extends A {
    public function fromB(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(A $a) {
    $a->fromB();
}
`)

	idx := newCrossFileIndexer(t, dir)

	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\B::fromB") {
		t.Fatalf("cyclic inheritance did not resolve; usages = %v", names)
	}
}

func TestInitialScanKeepsAmbiguousAndMissingBare(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {
    public function shared(): void {}
}
`)
	writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B {
    public function shared(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt() {
    $u = rand() ? new A() : new B();
    $u->shared();
    $v = new \Vendor\Missing();
    $v->unknown();
}
`)

	idx := newCrossFileIndexer(t, dir)

	names := usageNames(t, idx, caller)
	if !containsName(names, "shared") {
		t.Fatalf("ambiguous receiver must stay bare; usages = %v", names)
	}
	if !containsName(names, "unknown") {
		t.Fatalf("missing vendor class must stay bare; usages = %v", names)
	}
	for _, name := range names {
		if name == "App\\A::shared" || name == "App\\B::shared" {
			t.Fatalf("ambiguous receiver was bound: %v", names)
		}
	}
}

func TestInitialScanAndReindexFileAgree(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "A.php", `<?php
namespace App;
class A {
    public function getB(): B {}
}
`)
	writePHPFile(t, dir, "B.php", `<?php
namespace App;
class B {
    public function run(): void {}
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(A $a) {
    $a->getB()->run();
}
`)

	idx := newCrossFileIndexer(t, dir)
	initial := usageNames(t, idx, caller)

	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	incremental := usageNames(t, idx, caller)

	if len(initial) != len(incremental) {
		t.Fatalf("initial %v and incremental %v differ", initial, incremental)
	}
	for i := range initial {
		if initial[i] != incremental[i] {
			t.Fatalf("initial %v and incremental %v differ", initial, incremental)
		}
	}
}

func TestTraitAdaptationsResolveThroughScheduler(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "TraitA.php", `<?php
namespace App;
trait TraitA {
    public function foo(): void {}
}
`)
	writePHPFile(t, dir, "TraitB.php", `<?php
namespace App;
trait TraitB {
    public function foo(): void {}
}
`)
	writePHPFile(t, dir, "C.php", `<?php
namespace App;
class C {
    use TraitA, TraitB {
        TraitB::foo insteadof TraitA;
        TraitA::foo as bar;
    }
}
`)
	caller := writePHPFile(t, dir, "caller.php", `<?php
namespace App;
function useIt(C $c) {
    $c->foo();
    $c->bar();
}
`)

	idx := newCrossFileIndexer(t, dir)

	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\TraitB::foo") {
		t.Fatalf("insteadof winner not resolved; usages = %v", names)
	}
	if !containsName(names, "App\\TraitA::foo") {
		t.Fatalf("trait alias not resolved; usages = %v", names)
	}
}
