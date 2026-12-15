package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidatorCascadesToDependentFiles(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	aPath := filepath.Join(dir, "A.php")
	bPath := filepath.Join(dir, "B.php")
	writeFile(t, aPath, `<?php
namespace App;
class A {
    public function m(): int {}
}
`)
	writeFile(t, bPath, `<?php
namespace App;
function f(A $a) {
    $a->m();
}
`)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	usages, err := idx.FindUsagesByFile(bPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	resolved := false
	for _, usage := range usages {
		if usage.SymbolName == "App\\A::m" {
			resolved = true
		}
	}
	if !resolved {
		t.Fatalf("setup did not resolve A::m: %+v", usages)
	}

	if err := os.Remove(aPath); err != nil {
		t.Fatalf("failed to remove A.php: %v", err)
	}

	ts.invalidator.Schedule(aPath, false)
	ts.reindexQueue.Wait()

	usages, err = idx.FindUsagesByFile(bPath)
	if err != nil {
		t.Fatalf("FindUsagesByFile after cascade failed: %v", err)
	}
	for _, usage := range usages {
		if usage.SymbolName == "App\\A::m" {
			t.Fatalf("dependent file was not re-resolved after A.php removal: %+v", usages)
		}
	}
}

func TestInvalidatorCascadesAfterTraitUseChange(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	traitPath := filepath.Join(dir, "T.php")
	aPath := filepath.Join(dir, "A.php")
	bPath := filepath.Join(dir, "B.php")
	writeFile(t, traitPath, `<?php
namespace App;
trait T {
    public function m(): void {}
}
`)
	writeFile(t, aPath, `<?php
namespace App;
class A {}
`)
	writeFile(t, bPath, `<?php
namespace App;
function f(A $a) {
    $a->m();
}
`)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	hasResolved := func() bool {
		usages, err := idx.FindUsagesByFile(bPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile failed: %v", err)
		}
		for _, usage := range usages {
			if usage.SymbolName == "App\\T::m" {
				return true
			}
		}
		return false
	}
	if hasResolved() {
		t.Fatal("setup unexpectedly resolved App\\T::m before the trait use was added")
	}

	writeFile(t, aPath, `<?php
namespace App;
class A {
    use T;
}
`)
	ts.invalidator.Schedule(aPath, false)
	ts.reindexQueue.Wait()

	if !hasResolved() {
		t.Fatal("dependent file was not re-resolved after a trait use was added")
	}
}
