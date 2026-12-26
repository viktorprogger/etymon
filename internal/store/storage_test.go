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

func TestIndexFormatVersion31_RecreatesPersistedSemanticRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_version31_semantic_rows.db")
	const oldIndexFormatVersion = 31
	const plannedIndexFormatVersion = 32

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create old-format storage: %v", err)
	}

	oldSymbols := []analysis.Symbol{
		{
			Name:     "LegacyClass",
			Kind:     analysis.SymbolKindClass,
			FilePath: "/legacy/declaration.php",
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 5, Column: 0}},
		},
		{
			Name:     "LegacyClass::legacyMethod",
			Kind:     analysis.SymbolKindUsage,
			FilePath: "/legacy/usage.php",
			Range:    analysis.Range{StartPoint: analysis.Point{Row: 1, Column: 2}, EndPoint: analysis.Point{Row: 1, Column: 15}},
		},
	}
	if err := storage.IndexSymbols(oldSymbols); err != nil {
		_ = storage.Close()
		t.Fatalf("Failed to index old semantic rows: %v", err)
	}
	if _, err := storage.DB().Exec("PRAGMA user_version = 31"); err != nil {
		_ = storage.Close()
		t.Fatalf("Failed to mark database as old format %d: %v", oldIndexFormatVersion, err)
	}
	if err := storage.Close(); err != nil {
		t.Fatalf("Failed to close old-format storage: %v", err)
	}

	storage, err = NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to reopen old-format storage: %v", err)
	}
	defer storage.Close()

	for _, table := range []string{"symbols", "usages"} {
		var count int
		if err := storage.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
			t.Fatalf("Failed to count rows in %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("Expected old semantic rows in %s to be discarded, got %d", table, count)
		}
	}

	var gotVersion int
	if err := storage.DB().QueryRow("PRAGMA user_version").Scan(&gotVersion); err != nil {
		t.Fatalf("Failed to read user_version: %v", err)
	}
	if gotVersion != plannedIndexFormatVersion {
		t.Fatalf("Expected user_version %d after recreating format %d, got %d", plannedIndexFormatVersion, oldIndexFormatVersion, gotVersion)
	}
}

func TestIndexFormatVersionMismatch_LegacySchemaRecreatedBeforeInit(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_legacy_v7.db")

	// Build a legacy version-7 database whose file_state table predates the
	// origin/origin_root columns, and keep one old row to prove it is discarded.
	legacy, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("Failed to open legacy database: %v", err)
	}
	if _, err := legacy.Exec(`
		CREATE TABLE file_state (
			file_path TEXT PRIMARY KEY,
			mtime_ns INTEGER NOT NULL,
			size INTEGER NOT NULL
		);
		INSERT INTO file_state (file_path, mtime_ns, size) VALUES ('/legacy/file.php', 1, 2);
		PRAGMA user_version = 7;
	`); err != nil {
		_ = legacy.Close()
		t.Fatalf("Failed to create legacy database: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("Failed to close legacy database: %v", err)
	}

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("NewStorage on a legacy version-7 database failed: %v", err)
	}
	defer storage.Close()

	// The current schema must be in place: the origin columns are the ones the
	// schema DDL indexes and the legacy table lacks.
	if _, err := storage.db.Exec("SELECT origin, origin_root FROM file_state LIMIT 1"); err != nil {
		t.Fatalf("Expected origin columns in recreated file_state table: %v", err)
	}

	var count int
	if err := storage.db.QueryRow("SELECT COUNT(*) FROM file_state").Scan(&count); err != nil {
		t.Fatalf("Failed to count file_state rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("Expected legacy rows to be discarded, got %d", count)
	}

	var gotVersion int
	if err := storage.db.QueryRow("PRAGMA user_version").Scan(&gotVersion); err != nil {
		t.Fatalf("Failed to read user_version: %v", err)
	}
	if gotVersion != IndexFormatVersion {
		t.Fatalf("Expected user_version %d, got %d", IndexFormatVersion, gotVersion)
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

func TestFindReferences_MethodUsage(t *testing.T) {
	// Usages stored with full class context (e.g. from $this->method()) are matched.
	// Bare method name usages (from $obj->method() with unknown type) are intentionally
	// NOT matched — they are too ambiguous to attribute to a specific class.
	dbPath := filepath.Join(t.TempDir(), "test_method_refs.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		// $this->myMethod() inside MyClass — stored with full context
		{Name: "App\\MyClass::myMethod", Kind: analysis.SymbolKindUsage, FilePath: "/test/MyClass.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 8, Column: 8}, EndPoint: analysis.Point{Row: 8, Column: 16}}},
		// MyClass::myMethod() explicit static call — full context
		{Name: "App\\MyClass::myMethod", Kind: analysis.SymbolKindUsage, FilePath: "/test/other.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 3, Column: 4}, EndPoint: analysis.Point{Row: 3, Column: 12}}},
		// $obj->myMethod() — unknown type, stored as bare name, must NOT match
		{Name: "myMethod", Kind: analysis.SymbolKindUsage, FilePath: "/test/caller.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 10, Column: 8}, EndPoint: analysis.Point{Row: 10, Column: 16}}},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols: %v", err)
	}

	refs, err := storage.FindReferences("App\\MyClass::myMethod")
	if err != nil {
		t.Fatalf("FindReferences: %v", err)
	}

	if len(refs) != 2 {
		t.Fatalf("want 2 references (full-context usages only), got %d: %v", len(refs), refs)
	}
	for _, r := range refs {
		if r.SymbolName == "myMethod" {
			t.Errorf("bare 'myMethod' usage must not be returned by FindReferences(App\\MyClass::myMethod)")
		}
	}
}

func TestFindReferences_MethodNoFalsePositivesAcrossClasses(t *testing.T) {
	// When usages are stored with full class context (e.g. from $this->method() or
	// ClassName::method()), FindReferences must not return usages belonging to a
	// different class that happens to share the same method name.
	dbPath := filepath.Join(t.TempDir(), "test_no_false_positives.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		// Two classes each with a method named "handle"
		{Name: "App\\Http\\Controller::handle", Kind: analysis.SymbolKindMethod, ParentName: "App\\Http\\Controller", FilePath: "/controller.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 3, Column: 4}, EndPoint: analysis.Point{Row: 3, Column: 10}}},
		{Name: "App\\Console\\Command::handle", Kind: analysis.SymbolKindMethod, ParentName: "App\\Console\\Command", FilePath: "/command.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 3, Column: 4}, EndPoint: analysis.Point{Row: 3, Column: 10}}},

		// Caller A: $this->handle() inside Controller — stored as App\Http\Controller::handle
		{Name: "App\\Http\\Controller::handle", Kind: analysis.SymbolKindUsage, FilePath: "/controller.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 5, Column: 8}, EndPoint: analysis.Point{Row: 5, Column: 14}}},

		// Caller B: $this->handle() inside Command — stored as App\Console\Command::handle
		{Name: "App\\Console\\Command::handle", Kind: analysis.SymbolKindUsage, FilePath: "/command.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 5, Column: 8}, EndPoint: analysis.Point{Row: 5, Column: 14}}},

		// Ambiguous dynamic call: $obj->handle() — stored as bare "handle"
		{Name: "handle", Kind: analysis.SymbolKindUsage, FilePath: "/other.php",
			Range: analysis.Range{StartPoint: analysis.Point{Row: 2, Column: 4}, EndPoint: analysis.Point{Row: 2, Column: 10}}},
	}

	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols: %v", err)
	}

	// Controller::handle: only its own exact usage — ambiguous bare 'handle' is NOT returned
	controllerRefs, err := storage.FindReferences("App\\Http\\Controller::handle")
	if err != nil {
		t.Fatalf("FindReferences(Controller::handle): %v", err)
	}
	if len(controllerRefs) != 1 {
		t.Fatalf("FindReferences(Controller::handle): want 1 ref, got %d: %v", len(controllerRefs), controllerRefs)
	}
	if controllerRefs[0].FilePath != "/controller.php" {
		t.Errorf("FindReferences(Controller::handle): expected /controller.php, got %s", controllerRefs[0].FilePath)
	}

	// Command::handle: only its own exact usage, no bleed from Controller or bare 'handle'
	commandRefs, err := storage.FindReferences("App\\Console\\Command::handle")
	if err != nil {
		t.Fatalf("FindReferences(Command::handle): %v", err)
	}
	if len(commandRefs) != 1 {
		t.Fatalf("FindReferences(Command::handle): want 1 ref, got %d: %v", len(commandRefs), commandRefs)
	}
	if commandRefs[0].FilePath != "/command.php" {
		t.Errorf("FindReferences(Command::handle): expected /command.php, got %s", commandRefs[0].FilePath)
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

func TestFindUsageAtPosition(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_usage_at_pos.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	// DB stores line as Row+1 (1-based), col as Column (0-based).
	// Usage: "MyClass" at file.php, line 5, col 10..20 (DB coords).
	// In analysis terms: Row=4, Column=10, EndRow=4, EndColumn=20.
	filePath := "/test/file.php"
	symbols := []analysis.Symbol{
		{
			Name:     "MyClass",
			Kind:     analysis.SymbolKindUsage,
			FilePath: filePath,
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 4, Column: 10},
				EndPoint:   analysis.Point{Row: 4, Column: 20},
			},
		},
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols: %v", err)
	}

	// Hit: position inside the usage range.
	u, err := storage.FindUsageAtPosition(filePath, 5, 15)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (hit): %v", err)
	}
	if u == nil {
		t.Fatal("FindUsageAtPosition (hit): expected non-nil, got nil")
	}
	if u.SymbolName != "MyClass" {
		t.Errorf("FindUsageAtPosition (hit): expected SymbolName 'MyClass', got '%s'", u.SymbolName)
	}

	// Boundary: exactly at start col.
	u, err = storage.FindUsageAtPosition(filePath, 5, 10)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (boundary start col): %v", err)
	}
	if u == nil {
		t.Fatal("FindUsageAtPosition (boundary start col): expected non-nil, got nil")
	}

	// Boundary: exactly at end col.
	u, err = storage.FindUsageAtPosition(filePath, 5, 20)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (boundary end col): %v", err)
	}
	if u == nil {
		t.Fatal("FindUsageAtPosition (boundary end col): expected non-nil, got nil")
	}

	// Miss: wrong line.
	u, err = storage.FindUsageAtPosition(filePath, 4, 15)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (wrong line): %v", err)
	}
	if u != nil {
		t.Errorf("FindUsageAtPosition (wrong line): expected nil, got %+v", u)
	}

	// Miss: col before start.
	u, err = storage.FindUsageAtPosition(filePath, 5, 9)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (col before start): %v", err)
	}
	if u != nil {
		t.Errorf("FindUsageAtPosition (col before start): expected nil, got %+v", u)
	}

	// Miss: col after end.
	u, err = storage.FindUsageAtPosition(filePath, 5, 21)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (col after end): %v", err)
	}
	if u != nil {
		t.Errorf("FindUsageAtPosition (col after end): expected nil, got %+v", u)
	}

	// Miss: wrong file.
	u, err = storage.FindUsageAtPosition("/other/file.php", 5, 15)
	if err != nil {
		t.Fatalf("FindUsageAtPosition (wrong file): %v", err)
	}
	if u != nil {
		t.Errorf("FindUsageAtPosition (wrong file): expected nil, got %+v", u)
	}
}

func TestFindUsageAtPosition_MultiLineSpan(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_usage_multiline.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	// Usage spanning lines 3-5 (1-based), cols 10-5 (0-based).
	// In analysis terms: Row=2,Col=10 to Row=4,Col=5.
	filePath := "/test/file.php"
	symbols := []analysis.Symbol{
		{
			Name:     "MultiLineClass",
			Kind:     analysis.SymbolKindUsage,
			FilePath: filePath,
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 2, Column: 10},
				EndPoint:   analysis.Point{Row: 4, Column: 5},
			},
		},
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols: %v", err)
	}

	// Hit: on start line, at start column (boundary).
	u, err := storage.FindUsageAtPosition(filePath, 3, 10)
	if err != nil {
		t.Fatalf("start line boundary: %v", err)
	}
	if u == nil {
		t.Fatal("start line boundary: expected non-nil, got nil")
	}

	// Hit: on start line, after start column.
	u, err = storage.FindUsageAtPosition(filePath, 3, 20)
	if err != nil {
		t.Fatalf("start line after start col: %v", err)
	}
	if u == nil {
		t.Fatal("start line after start col: expected non-nil, got nil")
	}

	// Hit: middle line, any column.
	u, err = storage.FindUsageAtPosition(filePath, 4, 0)
	if err != nil {
		t.Fatalf("middle line col 0: %v", err)
	}
	if u == nil {
		t.Fatal("middle line col 0: expected non-nil, got nil")
	}

	// Hit: end line, at end column (boundary).
	u, err = storage.FindUsageAtPosition(filePath, 5, 5)
	if err != nil {
		t.Fatalf("end line boundary: %v", err)
	}
	if u == nil {
		t.Fatal("end line boundary: expected non-nil, got nil")
	}

	// Hit: end line, before end column.
	u, err = storage.FindUsageAtPosition(filePath, 5, 3)
	if err != nil {
		t.Fatalf("end line before end col: %v", err)
	}
	if u == nil {
		t.Fatal("end line before end col: expected non-nil, got nil")
	}

	// Miss: on start line, before start column.
	u, err = storage.FindUsageAtPosition(filePath, 3, 9)
	if err != nil {
		t.Fatalf("start line before start col: %v", err)
	}
	if u != nil {
		t.Errorf("start line before start col: expected nil, got %+v", u)
	}

	// Miss: on end line, after end column.
	u, err = storage.FindUsageAtPosition(filePath, 5, 6)
	if err != nil {
		t.Fatalf("end line after end col: %v", err)
	}
	if u != nil {
		t.Errorf("end line after end col: expected nil, got %+v", u)
	}

	// Miss: line before span.
	u, err = storage.FindUsageAtPosition(filePath, 2, 15)
	if err != nil {
		t.Fatalf("line before span: %v", err)
	}
	if u != nil {
		t.Errorf("line before span: expected nil, got %+v", u)
	}

	// Miss: line after span.
	u, err = storage.FindUsageAtPosition(filePath, 6, 0)
	if err != nil {
		t.Fatalf("line after span: %v", err)
	}
	if u != nil {
		t.Errorf("line after span: expected nil, got %+v", u)
	}
}

func TestReindexFiles_ClearsStaleInheritance(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_reindex_inherit.db")

	storage, err := NewStorage(dbPath)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	// Helper: query inheritance rows for a given child_name directly.
	queryInheritance := func(childName string) []string {
		t.Helper()
		rows, err := storage.DB().Query("SELECT parent_name FROM inheritance WHERE child_name = ? ORDER BY parent_name", childName)
		if err != nil {
			t.Fatalf("query inheritance: %v", err)
		}
		defer rows.Close()
		var parents []string
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				t.Fatalf("scan parent: %v", err)
			}
			parents = append(parents, p)
		}
		return parents
	}

	// Helper: query implementations rows for a given class_name directly.
	queryImplementations := func(className string) []string {
		t.Helper()
		rows, err := storage.DB().Query("SELECT interface_name FROM implementations WHERE class_name = ? ORDER BY interface_name", className)
		if err != nil {
			t.Fatalf("query implementations: %v", err)
		}
		defer rows.Close()
		var ifaces []string
		for rows.Next() {
			var i string
			if err := rows.Scan(&i); err != nil {
				t.Fatalf("scan interface: %v", err)
			}
			ifaces = append(ifaces, i)
		}
		return ifaces
	}

	filePath := "/test/Foo.php"
	r := analysis.Range{StartPoint: analysis.Point{Row: 0, Column: 0}, EndPoint: analysis.Point{Row: 10, Column: 0}}

	// Initial index: Foo extends Bar, implements Iface1.
	initial := []FileSymbols{{
		FilePath: filePath,
		MtimeNs:  1,
		Size:     100,
		Symbols: []analysis.Symbol{{
			Name:       "Foo",
			Kind:       analysis.SymbolKindClass,
			FilePath:   filePath,
			Range:      r,
			ParentName: "Bar",
			Interfaces: []string{"Iface1"},
		}},
	}}
	if err := storage.ReindexFiles(initial); err != nil {
		t.Fatalf("initial ReindexFiles: %v", err)
	}

	parents := queryInheritance("Foo")
	if len(parents) != 1 || parents[0] != "Bar" {
		t.Fatalf("expected [Bar] after initial index, got %v", parents)
	}
	ifaces := queryImplementations("Foo")
	if len(ifaces) != 1 || ifaces[0] != "Iface1" {
		t.Fatalf("expected [Iface1] after initial index, got %v", ifaces)
	}

	// Reindex: Foo now extends Baz, implements Iface2.
	updated := []FileSymbols{{
		FilePath: filePath,
		MtimeNs:  2,
		Size:     100,
		Symbols: []analysis.Symbol{{
			Name:       "Foo",
			Kind:       analysis.SymbolKindClass,
			FilePath:   filePath,
			Range:      r,
			ParentName: "Baz",
			Interfaces: []string{"Iface2"},
		}},
	}}
	if err := storage.ReindexFiles(updated); err != nil {
		t.Fatalf("updated ReindexFiles: %v", err)
	}

	parents = queryInheritance("Foo")
	if len(parents) != 1 || parents[0] != "Baz" {
		t.Errorf("expected [Baz] after reindex, got %v (stale Bar not cleaned up)", parents)
	}

	ifaces = queryImplementations("Foo")
	if len(ifaces) != 1 || ifaces[0] != "Iface2" {
		t.Errorf("expected [Iface2] after reindex, got %v (stale Iface1 not cleaned up)", ifaces)
	}
}
