package indexer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// generateTwoPassFixture writes a synthetic project with inheritance chains,
// interfaces, cyclic classes, cross-file call chains, and a missing vendor
// class. It is the measurement fixture for NFR-3; numbers are informational.
func generateTwoPassFixture(tb testing.TB, dir string, classes int) {
	tb.Helper()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			tb.Fatalf("failed to write %s: %v", name, err)
		}
	}

	for i := 0; i < classes; i++ {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf(" extends C%d", i-1)
		}
		next := i + 1
		if next >= classes {
			next = 0
		}
		write(fmt.Sprintf("C%d.php", i), fmt.Sprintf(`<?php
namespace Bench;
class C%d%s implements I%d {
    public function next(): C%d {}
    public function shared(): void {}
    public function contract(): void {}
}
`, i, parent, i, next))
		write(fmt.Sprintf("I%d.php", i), fmt.Sprintf(`<?php
namespace Bench;
interface I%d {
    public function contract(): void;
}
`, i))
		write(fmt.Sprintf("caller%d.php", i), fmt.Sprintf(`<?php
namespace Bench;
function use%d(C%d $c) {
    $c->next()->shared();
    $c->contract();
}
`, i, i))
	}

	write("CycleA.php", `<?php
namespace Bench;
class CycleA extends CycleB {}
`)
	write("CycleB.php", `<?php
namespace Bench;
class CycleB extends CycleA {
    public function fromCycle(): void {}
}
`)
	write("CycleCaller.php", `<?php
namespace Bench;
function useCycle(CycleA $c) {
    $c->fromCycle();
    $missing = new \Vendor\Missing();
    $missing->unknown();
}
`)
}

func BenchmarkTwoPassIndexing(b *testing.B) {
	const classes = 60

	for n := 0; n < b.N; n++ {
		// Fixture generation is setup, not the measured indexing work.
		b.StopTimer()
		dir := b.TempDir()
		generateTwoPassFixture(b, dir, classes)
		b.StartTimer()

		idx, err := NewIndexer(IndexerConfig{
			RootPath: dir,
			DBPath:   filepath.Join(dir, "bench.db"),
		})
		if err != nil {
			b.Fatalf("NewIndexer failed: %v", err)
		}

		var memBefore runtime.MemStats
		runtime.ReadMemStats(&memBefore)

		start := time.Now()
		idx.Start()
		idx.WaitForReady()
		wall := time.Since(start)

		resolved, bare := 0, 0
		for i := 0; i < classes; i++ {
			usages, err := idx.FindUsagesByFile(filepath.Join(dir, fmt.Sprintf("caller%d.php", i)))
			if err != nil {
				b.Fatalf("FindUsagesByFile failed: %v", err)
			}
			for _, u := range usages {
				if strings.Contains(u.SymbolName, "::") {
					resolved++
				} else {
					bare++
				}
			}
		}

		var memAfter runtime.MemStats
		runtime.ReadMemStats(&memAfter)

		// Informational only, no thresholds: for the 60-class fixture the
		// snapshot is O(10^3) rows, the live heap delta is O(1 MB), and total
		// allocation is O(10 MB), so a regression shows up as an
		// order-of-magnitude change across runs.
		snapshotRows, err := store.SnapshotRowCount(idx.storage)
		if err != nil {
			b.Fatalf("SnapshotRowCount failed: %v", err)
		}

		idx.Stop()

		b.ReportMetric(wall.Seconds()*1000, "wall-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass1Ns))/1e6, "pass1-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Ns))/1e6, "pass2-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Files)), "pass2-files")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Retries)), "pass2-retries")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass1Reruns)), "pass1-reruns")
		b.ReportMetric(float64(resolved), "resolved-usages")
		b.ReportMetric(float64(bare), "bare-usages")
		b.ReportMetric(float64(snapshotRows), "snapshot-rows")
		heapDelta := int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc)
		if heapDelta < 0 {
			heapDelta = 0
		}
		b.ReportMetric(float64(heapDelta)/1024/1024, "heap-delta-MB")
		allocBytes := int64(memAfter.TotalAlloc) - int64(memBefore.TotalAlloc)
		if allocBytes < 0 {
			allocBytes = 0
		}
		b.ReportMetric(float64(allocBytes), "alloc-B")
	}
}

// TestIndexerFallsBackToSQLWhenSnapshotTooLarge injects a tiny snapshot row cap
// so NewSnapshotLookup fails during initial indexing. The indexer must log the
// failure, keep the full index set, and still reach readiness using SQL lookups.
func TestIndexerFallsBackToSQLWhenSnapshotTooLarge(t *testing.T) {
	prev := store.MaxSnapshotRows
	store.MaxSnapshotRows = 1
	t.Cleanup(func() { store.MaxSnapshotRows = prev })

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

	idx, err := NewIndexer(IndexerConfig{
		RootPath: dir,
		DBPath:   filepath.Join(dir, "test.db"),
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	t.Cleanup(idx.Stop)

	if err := idx.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	idx.WaitForReady()

	// (a) The builder really refuses this index at the injected cap.
	if _, err := store.NewSnapshotLookup(idx.storage); !errors.Is(err, store.ErrSnapshotTooLarge) {
		t.Fatalf("NewSnapshotLookup error = %v, want ErrSnapshotTooLarge", err)
	}

	// (b) Readiness was reached through the SQL fallback with a complete
	// secondary index set, and SQL lookups still resolve cross-file chains.
	if idx.indexesDropped.Load() {
		t.Fatal("indexes remained dropped after WaitForReady")
	}
	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	names := usageNames(t, idx, caller)
	if !containsName(names, "App\\A::getB") {
		t.Fatalf("cross-file method getB not resolved via SQL fallback; usages = %v", names)
	}
	if !containsName(names, "App\\B::run") {
		t.Fatalf("chained method run not resolved via SQL fallback; usages = %v", names)
	}
}
