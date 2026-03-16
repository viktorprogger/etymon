package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func TestNewStorage_CreatesDirectoryAutomatically(t *testing.T) {
	// Test path with nested directories that don't exist
	dbPath := filepath.Join(t.TempDir(), "nonexistent", "nested", "directory", "test.db")

	// Ensure the directory doesn't exist
	if _, err := os.Stat(filepath.Dir(dbPath)); !os.IsNotExist(err) {
		t.Fatalf("Expected directory to not exist, but it does")
	}

	// Try to create storage - should create directory automatically
	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	// Check if directory was created
	if _, err := os.Stat(filepath.Dir(dbPath)); os.IsNotExist(err) {
		t.Fatalf("Directory was not created automatically")
	}

	// Check if database file was created
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Fatalf("Database file was not created")
	}
}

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

func TestBatchCheckFilesUpToDate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_batch_filestate.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	fileUpToDate := "/test/up_to_date.php"
	fileOutdated := "/test/outdated.php"
	fileMissing := "/test/missing.php"

	symbols := []analysis.Symbol{
		{
			Name:     "TestClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: fileUpToDate,
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 0, Column: 0},
				EndPoint:   analysis.Point{Row: 10, Column: 0},
			},
		},
	}

	if err := storage.ReindexFileSymbols(fileUpToDate, 100, 10, symbols); err != nil {
		t.Fatalf("ReindexFileSymbols returned error: %v", err)
	}
	if err := storage.ReindexFileSymbols(fileOutdated, 200, 20, symbols); err != nil {
		t.Fatalf("ReindexFileSymbols returned error: %v", err)
	}

	checks := []FileCheckInfo{
		{FilePath: fileUpToDate, MtimeNs: 100, Size: 10},
		{FilePath: fileOutdated, MtimeNs: 201, Size: 20},
		{FilePath: fileMissing, MtimeNs: 1, Size: 1},
	}

	got, err := storage.BatchCheckFilesUpToDate(checks)
	if err != nil {
		t.Fatalf("BatchCheckFilesUpToDate returned error: %v", err)
	}
	if got[fileUpToDate] != true {
		t.Fatalf("Expected %s to be up to date", fileUpToDate)
	}
	if got[fileOutdated] != false {
		t.Fatalf("Expected %s to be outdated", fileOutdated)
	}
	if got[fileMissing] != false {
		t.Fatalf("Expected %s to be missing/outdated", fileMissing)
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

func TestFindDefinition(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_finddef.db")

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
				StartPoint: analysis.Point{Row: 5, Column: 0},
				EndPoint:   analysis.Point{Row: 15, Column: 0},
			},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	def, err := storage.FindDefinition("TestClass")
	if err != nil {
		t.Fatalf("FindDefinition returned error: %v", err)
	}

	if def == nil {
		t.Fatal("FindDefinition returned nil")
	}

	if def.Name != "TestClass" {
		t.Errorf("Expected name 'TestClass', got '%s'", def.Name)
	}
}

func TestFindSymbolByName(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_findsymbol.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		{
			Name:     "MyClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: "/test/file.php",
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	sym, err := storage.FindSymbolByName("MyClass")
	if err != nil {
		t.Fatalf("FindSymbolByName returned error: %v", err)
	}

	if sym == nil {
		t.Fatal("FindSymbolByName returned nil")
	}

	if sym.Name != "MyClass" {
		t.Errorf("Expected name 'MyClass', got '%s'", sym.Name)
	}
}

func TestFindReferences(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_findrefs.db")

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
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
		},
		{
			Name:       "TestClass",
			Kind:       analysis.SymbolKindUsage,
			FilePath:   "/test/usage.php",
			ParentName: "",
			Range:      analysis.Range{StartPoint: analysis.Point{Row: 5, Column: 0}, EndPoint: analysis.Point{Row: 5, Column: 10}},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	refs, err := storage.FindReferences("TestClass")
	if err != nil {
		t.Fatalf("FindReferences returned error: %v", err)
	}

	if len(refs) == 0 {
		t.Fatal("FindReferences returned no references")
	}
}

func TestClearFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_clearfile.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	fileA := "/test/a.php"
	fileB := "/test/b.php"

	symbols := []analysis.Symbol{
		{
			Name:     "ClassA",
			Kind:     analysis.SymbolKindClass,
			FilePath: fileA,
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
		},
		{
			Name:     "ClassB",
			Kind:     analysis.SymbolKindClass,
			FilePath: fileB,
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
		},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("Failed to index symbols: %v", err)
	}

	if err := storage.ClearFile(fileA); err != nil {
		t.Fatalf("ClearFile returned error: %v", err)
	}

	symsA, err := storage.FindSymbolsByFile(fileA)
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error: %v", err)
	}
	if len(symsA) != 0 {
		t.Errorf("Expected 0 symbols in %s after clear, got %d", fileA, len(symsA))
	}

	symsB, err := storage.FindSymbolsByFile(fileB)
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error: %v", err)
	}
	if len(symsB) != 1 {
		t.Errorf("Expected 1 symbol in %s, got %d", fileB, len(symsB))
	}
}

func TestReindexFiles(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_reindex.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	files := []FileSymbols{
		{
			FilePath: "/test/file1.php",
			MtimeNs:  1,
			Size:     100,
			Symbols: []analysis.Symbol{
				{
					Name:     "Class1",
					Kind:     analysis.SymbolKindClass,
					FilePath: "/test/file1.php",
					Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}},
				},
			},
		},
	}

	if err := storage.ReindexFiles(files); err != nil {
		t.Fatalf("ReindexFiles returned error: %v", err)
	}

	syms, err := storage.FindSymbolsByFile("/test/file1.php")
	if err != nil {
		t.Fatalf("FindSymbolsByFile returned error: %v", err)
	}
	if len(syms) != 1 {
		t.Errorf("Expected 1 symbol, got %d", len(syms))
	}
}
