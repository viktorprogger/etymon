package store

import (
	"os"
	"testing"

	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
)

func TestFileStateUpToDate(t *testing.T) {
	dbPath := "/tmp/test_filestate.db"
	defer os.Remove(dbPath)

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	filePath := "/test/file.php"

	upToDate, err := storage.IsFileUpToDate(filePath, 1, 10)
	if err != nil {
		t.Fatalf("IsFileUpToDate returned error: %v", err)
	}
	if upToDate {
		t.Fatalf("Expected file to be not up to date before first index")
	}

	symbols := []analysis.Symbol{
		{
			Name:     "TestClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: filePath,
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 0, Column: 0},
				EndPoint:   analysis.Point{Row: 10, Column: 0},
			},
		},
	}

	if err := storage.ReindexFileSymbols(filePath, 1, 10, symbols); err != nil {
		t.Fatalf("ReindexFileSymbols returned error: %v", err)
	}

	upToDate, err = storage.IsFileUpToDate(filePath, 1, 10)
	if err != nil {
		t.Fatalf("IsFileUpToDate returned error: %v", err)
	}
	if !upToDate {
		t.Fatalf("Expected file to be up to date after ReindexFileSymbols")
	}

	upToDate, err = storage.IsFileUpToDate(filePath, 2, 10)
	if err != nil {
		t.Fatalf("IsFileUpToDate returned error: %v", err)
	}
	if upToDate {
		t.Fatalf("Expected file to be not up to date after mtime change")
	}
}

func TestClearAll(t *testing.T) {
	dbPath := "/tmp/test_clearall.db"
	defer os.Remove(dbPath)

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		{
			Name:     "TestClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: "/test/file.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 0, Column: 0},
				EndPoint:   analysis.Point{Row: 10, Column: 0},
			},
		},
		{
			Name:       "TestClass::testMethod",
			Kind:       analysis.SymbolKindUsage,
			FilePath:   "/test/usage.php",
			ParentName: "TestClass",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 5, Column: 0},
				EndPoint:   analysis.Point{Row: 5, Column: 20},
			},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	allSymbols, err := storage.GetAllSymbols()
	if err != nil {
		t.Fatalf("Failed to get all symbols: %v", err)
	}
	if len(allSymbols) == 0 {
		t.Fatal("Expected symbols to be indexed")
	}

	if err := storage.ClearAll(); err != nil {
		t.Fatalf("Failed to clear all: %v", err)
	}

	allSymbols, err = storage.GetAllSymbols()
	if err != nil {
		t.Fatalf("Failed to get all symbols after clear: %v", err)
	}
	if len(allSymbols) != 0 {
		t.Fatalf("Expected 0 symbols after ClearAll, got %d", len(allSymbols))
	}
}
