package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/indexer"
)

func ws8Contains(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(value, want) {
			return true
		}
	}
	return false
}

// TestInv1DeclarationKindChangesCascade pins that invalidation observes
// function, method, and property declarations as well as class-like ones, so
// a signature change cascades to every dependent file.
func TestInv1DeclarationKindChangesCascade(t *testing.T) {
	cases := []struct {
		name        string
		declInitial string
		declChanged string
		consumer    string
		depName     string
	}{
		{
			name: "function",
			declInitial: `<?php
namespace App;
function helper(): int {
    return 1;
}
`,
			declChanged: `<?php
namespace App;
function helper(): string {
    return "one";
}
`,
			consumer: `<?php
namespace App;
function useHelper(): int {
    $value = \App\helper();
    return $value;
}
class ConsumerInitial {}
`,
			depName: "App\\helper",
		},
		{
			name: "method",
			declInitial: `<?php
namespace App;
class A {
    public function m(): int {
        return 1;
    }
}
`,
			declChanged: `<?php
namespace App;
class A {
    public function m(): string {
        return "one";
    }
}
`,
			consumer: `<?php
namespace App;
function callM(A $a): void {
    $a->m();
}
class ConsumerInitial {}
`,
			depName: "App\\A",
		},
		{
			name: "property",
			declInitial: `<?php
namespace App;
class A {
    public int $value = 0;
}
`,
			declChanged: `<?php
namespace App;
class A {
    public string $value = "";
}
`,
			consumer: `<?php
namespace App;
function readValue(A $a): string {
    return $a->value;
}
class ConsumerInitial {}
`,
			depName: "App\\A",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := NewTestServer(t)
			declPath := filepath.Join(ts.tmpDir, "Decl.php")
			consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")
			writeFile(t, declPath, tc.declInitial)
			writeFile(t, consumerPath, tc.consumer)

			idx := startServerIndexer(t, ts)
			if !fileHasSymbol(idx, consumerPath, "App\\ConsumerInitial") {
				t.Fatalf("setup: consumer initial marker not indexed")
			}
			deps, err := idx.FileDependencies(consumerPath)
			if err != nil {
				t.Fatalf("FileDependencies(consumer) failed: %v", err)
			}
			if !ws8Contains(deps, tc.depName) {
				t.Fatalf("setup: consumer dependencies = %v, want %s", deps, tc.depName)
			}

			updatedConsumer := strings.Replace(tc.consumer, "ConsumerInitial", "ConsumerUpdated", 1)
			writeFile(t, declPath, tc.declChanged)
			// Write the consumer without scheduling it: only the cascade from
			// Decl.php can reindex it.
			writeFile(t, consumerPath, updatedConsumer)

			ts.invalidator.Schedule(declPath, false)
			ts.reindexQueue.Wait()

			if !fileHasSymbol(idx, consumerPath, "App\\ConsumerUpdated") {
				symbols, _ := idx.FindSymbolsByFile(consumerPath)
				t.Fatalf("%s declaration change did not cascade to consumer %s; symbols=%+v",
					tc.name, consumerPath, symbols)
			}
		})
	}
}

// TestStore3InterfaceChangeCascadesThroughImplementation pins that invalidating
// an interface reaches files depending on its implementor, not only files that
// directly mention the interface.
func TestStore3InterfaceChangeCascadesThroughImplementation(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir
	ifacePath := filepath.Join(dir, "I.php")
	implPath := filepath.Join(dir, "Impl.php")
	consumerPath := filepath.Join(dir, "Consumer.php")

	writeFile(t, ifacePath, `<?php
namespace App;
interface I {
    public function m(): int;
}
`)
	writeFile(t, implPath, `<?php
namespace App;
class Impl implements I {
    public function m(): int {
        return 1;
    }
}
`)
	writeFile(t, consumerPath, `<?php
namespace App;
function readM(Impl $i): int {
    return $i->m();
}
class ConsumerInitial {}
`)

	idx := startServerIndexer(t, ts)
	if !fileHasSymbol(idx, consumerPath, "App\\ConsumerInitial") {
		t.Fatalf("setup: consumer initial marker not indexed")
	}
	deps, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies(consumer) failed: %v", err)
	}
	if ws8Contains(deps, "App\\I") {
		t.Fatalf("fixture consumer must depend only on the implementor, deps=%v", deps)
	}
	if !ws8Contains(deps, "App\\Impl") {
		t.Fatalf("setup: consumer dependencies = %v, want App\\Impl", deps)
	}

	writeFile(t, ifacePath, `<?php
namespace App;
interface I {
    public function m(): string;
}
`)
	// Silence-schedule the consumer edit: only the interface cascade can reach it.
	writeFile(t, consumerPath, `<?php
namespace App;
function readM(Impl $i): int {
    return $i->m();
}
class ConsumerUpdated {}
`)

	ts.invalidator.Schedule(ifacePath, false)
	ts.reindexQueue.Wait()

	if !fileHasSymbol(idx, consumerPath, "App\\ConsumerUpdated") {
		symbols, _ := idx.FindSymbolsByFile(consumerPath)
		dependents, _ := idx.FilesDependingOnAny([]string{"App\\I"})
		t.Fatalf("interface change did not cascade through implementation to consumer; symbols=%+v dependents=%v",
			symbols, dependents)
	}
}

// TestInv3InvalidatorCleansGenerationBookkeeping pins that completed
// invalidation runs do not leave unbounded per-path generation state behind.
func TestInv3InvalidatorCleansGenerationBookkeeping(t *testing.T) {
	queue := newReindexQueue()
	inv := newInvalidator(&Server{reindexQueue: queue})
	inv.enabled = false
	inv.reconcile = func(string) {}

	const paths = 32
	for i := 0; i < paths; i++ {
		inv.Schedule(fmt.Sprintf("/tmp/ws8-inv3-%d.php", i), i%2 == 0)
	}
	queue.Wait()

	inv.mu.Lock()
	defer inv.mu.Unlock()
	if len(inv.generation) != 0 {
		t.Fatalf("generation map retained %d entries after all runs finished: %v", len(inv.generation), inv.generation)
	}
	if len(inv.lastRun) != 0 {
		t.Fatalf("lastRun map retained %d entries after all runs finished: %v", len(inv.lastRun), inv.lastRun)
	}
	if len(inv.priority) != 0 {
		t.Fatalf("priority map retained %d entries after all runs finished: %v", len(inv.priority), inv.priority)
	}
}

// TestInv3PrioritizeOnlyPathsStayBounded pins that priority-only paths (on-demand
// requests that never schedule a reindex run) do not accumulate in the
// invalidator indefinitely.
func TestInv3PrioritizeOnlyPathsStayBounded(t *testing.T) {
	inv := newInvalidator(&Server{reindexQueue: newReindexQueue()})

	for i := 0; i < 64; i++ {
		path := fmt.Sprintf("/tmp/ws8-inv3-prioritize-%d.php", i)
		inv.Prioritize(path)
		inv.Prioritized([]string{path})
	}

	inv.mu.Lock()
	defer inv.mu.Unlock()
	if len(inv.priority) > 1 {
		t.Fatalf("priority map retained %d entries after 64 prioritize-only batches; want at most 1", len(inv.priority))
	}
}

// TestInv4InvalidatorNestedRootSelection pins that the invalidator resolves the
// same deepest workspace-root indexer for reader and reconciliation when roots
// overlap (a workspace folder nested inside another).
func TestInv4InvalidatorNestedRootSelection(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	base := t.TempDir()
	parentRoot := filepath.Join(base, "workspace")
	childRoot := filepath.Join(parentRoot, "nested")
	if err := os.MkdirAll(childRoot, 0o755); err != nil {
		t.Fatalf("mkdir child root: %v", err)
	}

	mgr, err := indexer.NewManager(indexer.ManagerConfig{
		Mode:           indexer.ModePerFolder,
		WorkspaceRoots: []string{parentRoot, childRoot},
		RootPath:       parentRoot,
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(func() { mgr.Stop() })

	parentIdx := mgr.GetIndexerForRoot(parentRoot)
	childIdx := mgr.GetIndexerForRoot(childRoot)
	if parentIdx == nil || childIdx == nil || parentIdx == childIdx {
		t.Fatalf("setup: expected distinct nested root indexers, parent=%p child=%p", parentIdx, childIdx)
	}

	declPath := filepath.Join(childRoot, "Decl.php")
	consumerPath := filepath.Join(childRoot, "Consumer.php")
	writeFile(t, declPath, `<?php
namespace App;
class A {
    public function m(): int {
        return 1;
    }
}
`)
	writeFile(t, consumerPath, `<?php
namespace App;
function callM(A $a): void {
    $a->m();
}
class ConsumerRev0 {}
`)

	// Seed only the child indexer; the parent DB stays empty. ReindexFile works
	// without starting the initial workspace scan.
	if err := childIdx.ReindexFile(declPath); err != nil {
		t.Fatalf("seed child Decl.php: %v", err)
	}
	if err := childIdx.ReindexFile(consumerPath); err != nil {
		t.Fatalf("seed child Consumer.php: %v", err)
	}

	srv := &Server{
		indexerManager: mgr,
		reindexQueue:   newReindexQueue(),
		codeLensCache:  newCodeLensCache(),
		docMgr:         NewDocumentManager(),
	}
	inv := newInvalidator(srv)
	inv.enabled = true

	// Reader resolution must consistently choose the nested child root for a
	// file inside it. Repeated calls cover the random per-call map iteration in
	// Manager.GetIndexerForFile.
	for i := 0; i < 64; i++ {
		reader := inv.readerFor(declPath)
		got, ok := reader.(*indexer.Indexer)
		if !ok || got != childIdx {
			t.Fatalf("readerFor(%s) = %p (type %T), want child-root indexer %p", declPath, got, reader, childIdx)
		}
	}

	// The invalidation run must use that same child indexer for reading old/new
	// symbols and reconciling. If reader and reconcile disagree, the cascade to
	// the consumer is lost. Several iterations cover the per-call map iteration.
	for i := 1; i <= 12; i++ {
		returnType := "string"
		if i%2 == 0 {
			returnType = "int"
		}
		writeFile(t, declPath, fmt.Sprintf(`<?php
namespace App;
class A {
    public function m(): %s {
        return 1;
    }
}
`, returnType))
		marker := fmt.Sprintf("ConsumerRev%d", i)
		writeFile(t, consumerPath, fmt.Sprintf(`<?php
namespace App;
function callM(A $a): void {
    $a->m();
}
class %s {}
`, marker))

		inv.Schedule(declPath, false)
		srv.reindexQueue.Wait()

		wantMarker := "App\\" + marker
		if !fileHasSymbol(childIdx, consumerPath, wantMarker) {
			symbols, _ := childIdx.FindSymbolsByFile(consumerPath)
			parentSymbols, _ := parentIdx.FindSymbolsByFile(consumerPath)
			t.Fatalf("iteration %d: nested-root invalidation did not cascade through child indexer; child symbols=%+v parent symbols=%+v",
				i, symbols, parentSymbols)
		}
	}
}
