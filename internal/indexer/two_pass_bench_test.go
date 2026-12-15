package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
		dir := b.TempDir()
		generateTwoPassFixture(b, dir, classes)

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

		idx.Stop()

		b.ReportMetric(wall.Seconds()*1000, "wall-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass1Ns))/1e6, "pass1-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Ns))/1e6, "pass2-ms")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Files)), "pass2-files")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass2Retries)), "pass2-retries")
		b.ReportMetric(float64(atomic.LoadInt64(&idx.profileStats.pass1Reruns)), "pass1-reruns")
		b.ReportMetric(float64(resolved), "resolved-usages")
		b.ReportMetric(float64(bare), "bare-usages")
		heapDelta := int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc)
		if heapDelta < 0 {
			heapDelta = 0
		}
		b.ReportMetric(float64(heapDelta)/1024/1024, "heap-delta-MB")
	}
}
