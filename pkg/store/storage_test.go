package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
)

func TestIndexFormatVersionMismatch_RecreatesDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_version_mismatch.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}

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
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		_ = storage.Close()
		t.Fatalf("Failed to index symbols: %v", err)
	}

	if _, err := storage.db.Exec("PRAGMA user_version = 999"); err != nil {
		_ = storage.Close()
		t.Fatalf("Failed to set user_version: %v", err)
	}
	if err := storage.Close(); err != nil {
		t.Fatalf("Failed to close storage: %v", err)
	}

	storage, err = NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to reopen storage: %v", err)
	}
	defer storage.Close()

	allSymbols, err := storage.GetAllSymbols()
	if err != nil {
		t.Fatalf("Failed to get all symbols: %v", err)
	}
	if len(allSymbols) != 0 {
		t.Fatalf("Expected 0 symbols after version mismatch recreation, got %d", len(allSymbols))
	}

	row := storage.db.QueryRow("PRAGMA user_version")
	var gotVersion sql.NullInt64
	if err := row.Scan(&gotVersion); err != nil {
		t.Fatalf("Failed to read user_version: %v", err)
	}
	if !gotVersion.Valid || int(gotVersion.Int64) != IndexFormatVersion {
		t.Fatalf("Expected user_version %d, got %v", IndexFormatVersion, gotVersion)
	}
}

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

func TestFindSymbolsByFile(t *testing.T) {
	dbPath := "/tmp/test_findsymbols_by_file.db"
	defer os.Remove(dbPath)

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	fileA := "/test/a.php"
	fileB := "/test/b.php"

	symbols := []analysis.Symbol{
		{
			Name:     "MyInterface",
			Kind:     analysis.SymbolKindInterface,
			FilePath: fileA,
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
		},
		{
			Name:       "MyInterface::doSomething",
			Kind:       analysis.SymbolKindMethod,
			FilePath:   fileA,
			ParentName: "MyInterface",
			Range:      analysis.Range{StartPoint: analysis.Point{Row: 3, Column: 0}, EndPoint: analysis.Point{Row: 3, Column: 30}},
		},
		{
			Name:     "MyClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: fileB,
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 20, Column: 0}},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	result, err := storage.FindSymbolsByFile(fileA)
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("Expected 1 top-level symbol in %s, got %d", fileA, len(result))
	}
	if result[0].Name != "MyInterface" {
		t.Errorf("Expected symbol name 'MyInterface', got '%s'", result[0].Name)
	}
	if result[0].Kind != "interface" {
		t.Errorf("Expected kind 'interface', got '%s'", result[0].Kind)
	}

	result, err = storage.FindSymbolsByFile(fileB)
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("Expected 1 top-level symbol in %s, got %d", fileB, len(result))
	}
	if result[0].Name != "MyClass" {
		t.Errorf("Expected symbol name 'MyClass', got '%s'", result[0].Name)
	}

	result, err = storage.FindSymbolsByFile("/nonexistent.php")
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error for missing file: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("Expected 0 symbols for nonexistent file, got %d", len(result))
	}
}
