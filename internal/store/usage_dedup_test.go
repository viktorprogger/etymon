package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func TestReindexFilesUsageDedupAcrossFlushBoundary(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "usage_dedup.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	t.Cleanup(func() { storage.Close() })

	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes failed: %v", err)
	}

	const filePath = "/x.php"
	const targetRow = 2000
	const targetCol = 0
	const targetEndRow = 2000
	const targetEndCol = 5

	// Fill the first 1000-row usage insert chunk with 999 unique positions,
	// then put Target on the 1000th row so the flush happens immediately after.
	symbols := make([]analysis.Symbol, 0, 1002)
	for i := 0; i < 999; i++ {
		sym := usageSymbol(fmt.Sprintf("Sym%d", i), i, 0, i, 5)
		sym.FilePath = filePath
		symbols = append(symbols, sym)
	}

	target := usageSymbol("Target", targetRow, targetCol, targetEndRow, targetEndCol)
	target.FilePath = filePath

	other := usageSymbol("Other", targetRow, targetCol, targetEndRow, targetEndCol)
	other.FilePath = filePath

	symbols = append(symbols, target, target, other)

	if err := storage.ReindexFiles([]FileSymbols{{
		FilePath: filePath,
		MtimeNs:  1,
		Size:     100,
		Symbols:  symbols,
	}}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	usages, err := storage.FindUsagesByFile(filePath)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}

	targetCount, otherCount := 0, 0
	var positionRows []UsageInfo
	for _, u := range usages {
		if u.Line == targetRow+1 && u.Col == targetCol && u.EndLine == targetEndRow+1 && u.EndCol == targetEndCol {
			positionRows = append(positionRows, u)
			switch u.SymbolName {
			case "Target":
				targetCount++
			case "Other":
				otherCount++
			}
		}
	}

	if targetCount != 1 || otherCount != 1 {
		t.Errorf("expected exactly 1 Target and 1 Other usage at target position, got Target=%d Other=%d; rows at position: %+v",
			targetCount, otherCount, positionRows)
	}

	const wantTotalRows = 999 + 2
	if len(usages) != wantTotalRows {
		t.Errorf("expected %d total usage rows, got %d", wantTotalRows, len(usages))
	}

	if err := storage.CreateIndexes(); err != nil {
		t.Errorf("CreateIndexes failed: %v", err)
	}
}
