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
	if !containsName(names, "App\\Base::prop") {
		t.Fatalf("inherited property not resolved; usages = %v", names)
	}
	if containsName(names, "App\\Base::missing") {
		t.Fatalf("missing member must stay unresolved; usages = %v", names)
	}
}
