package store_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

// indexSQLByName returns the sorted-by-name map of every non-automatic index
// currently present in the database, together with its sqlite_master SQL text.
func indexSQLByName(t *testing.T, storage *store.Storage) map[string]string {
	t.Helper()
	rows, err := storage.DB().Query(
		`SELECT name, sql FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%' ORDER BY name`,
	)
	if err != nil {
		t.Fatalf("query sqlite_master indexes: %v", err)
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var name string
		var sqlText sql.NullString
		if err := rows.Scan(&name, &sqlText); err != nil {
			t.Fatalf("scan sqlite_master index: %v", err)
		}
		if !sqlText.Valid {
			t.Fatalf("secondary index %q has no SQL text in sqlite_master", name)
		}
		out[name] = sqlText.String
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master indexes: %v", err)
	}
	return out
}

func sortedIndexSQLNames(indexes map[string]string) []string {
	names := make([]string, 0, len(indexes))
	for name := range indexes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func assertIndexSQLSetsEqual(t *testing.T, label string, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s secondary index count = %d, want %d\n got:  %v\n want: %v",
			label, len(got), len(want), sortedIndexSQLNames(got), sortedIndexSQLNames(want))
	}
	for name, wantSQL := range want {
		gotSQL, ok := got[name]
		if !ok {
			t.Errorf("%s is missing index %q", label, name)
			continue
		}
		if gotSQL != wantSQL {
			t.Errorf("%s index %q SQL:\n got:  %s\n want: %s", label, name, gotSQL, wantSQL)
		}
	}
}

// pragmaThreads reads the current per-connection PRAGMA threads value through
// the storage's single SQLite connection.
func pragmaThreads(t *testing.T, storage *store.Storage) int {
	t.Helper()
	var threads int
	if err := storage.DB().QueryRow("PRAGMA threads").Scan(&threads); err != nil {
		t.Fatalf("query PRAGMA threads: %v", err)
	}
	return threads
}

// setPragmaThreads installs a prior nonzero PRAGMA threads value on the
// storage connection and confirms the connection reports it back.
func setPragmaThreads(t *testing.T, storage *store.Storage, want int) {
	t.Helper()
	if _, err := storage.DB().Exec(fmt.Sprintf("PRAGMA threads = %d", want)); err != nil {
		t.Fatalf("set PRAGMA threads = %d: %v", want, err)
	}
	if got := pragmaThreads(t, storage); got != want {
		t.Fatalf("PRAGMA threads after set = %d, want %d", got, want)
	}
}

func assertOnlyUsageFileIndex(t *testing.T, storage *store.Storage) {
	t.Helper()
	names := usageFileIndexNames(t, storage)
	if len(names) != 1 || names[0] != "idx_usages_file" {
		t.Fatalf("secondary indexes after CreateUsageFileIndex = %v, want only idx_usages_file", names)
	}
}

// TestCreateIndexesRebuildsExactlySchemaSecondaryIndexes characterizes the
// full index rebuild used after the initial bulk pass:
//   - schema.sql declares exactly 28 named secondary indexes;
//   - a fresh database contains exactly those 28 indexes;
//   - DropIndexes removes every secondary index;
//   - CreateIndexes rebuilds the exact same 28 indexes with schema-identical
//     SQL text (set comparison, order-independent);
//   - the rebuilt indexes are usable for data queries and the unique
//     idx_usages_position index enforces its uniqueness invariant.
func TestCreateIndexesRebuildsExactlySchemaSecondaryIndexes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "create_indexes_schema.db")
	storage, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("NewStorage(%s): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	schemaNames := schemaSecondaryIndexNames(t)
	if len(schemaNames) != 28 {
		t.Fatalf("schema.sql declares %d secondary indexes, want exactly 28: %v", len(schemaNames), schemaNames)
	}

	baseline := indexSQLByName(t, storage)
	if got := sortedIndexSQLNames(baseline); !slices.Equal(got, schemaNames) {
		t.Fatalf("fresh storage secondary indexes:\n got:  %v\n want: %v", got, schemaNames)
	}

	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes: %v", err)
	}
	if left := usageFileIndexNames(t, storage); len(left) != 0 {
		t.Fatalf("DropIndexes left secondary indexes behind: %v", left)
	}

	if err := storage.CreateIndexes(); err != nil {
		t.Fatalf("CreateIndexes: %v", err)
	}
	rebuilt := indexSQLByName(t, storage)
	if got := sortedIndexSQLNames(rebuilt); !slices.Equal(got, schemaNames) {
		t.Fatalf("rebuilt secondary indexes:\n got:  %v\n want: %v", got, schemaNames)
	}
	assertIndexSQLSetsEqual(t, "rebuilt", rebuilt, baseline)

	// Usable data behavior on the rebuilt index set.
	if _, err := storage.DB().Exec(
		`INSERT INTO symbols (name, kind, file_path, line, col, end_line, end_col, parent_name) VALUES ('App\Seed', 'class', '/seed.php', 1, 0, 1, 5, '')`,
	); err != nil {
		t.Fatalf("insert seed symbol: %v", err)
	}
	def, err := storage.FindDefinition("App\\Seed")
	if err != nil {
		t.Fatalf("FindDefinition after CreateIndexes: %v", err)
	}
	if def.Name != "App\\Seed" || def.FilePath != "/seed.php" {
		t.Fatalf("FindDefinition returned %+v, want App\\Seed in /seed.php", def)
	}

	if _, err := storage.DB().Exec(
		`INSERT INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES ('App\Seed', '/seed.php', 1, 0, 1, 5)`,
	); err != nil {
		t.Fatalf("insert seed usage: %v", err)
	}
	usages, err := storage.FindUsagesByFile("/seed.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile after CreateIndexes: %v", err)
	}
	if len(usages) != 1 || usages[0].SymbolName != "App\\Seed" || usages[0].Line != 1 || usages[0].EndCol != 5 {
		t.Fatalf("FindUsagesByFile(/seed.php) = %+v, want one App\\Seed usage at 1:0-1:5", usages)
	}

	// The unique idx_usages_position index must reject duplicate positions.
	_, err = storage.DB().Exec(
		`INSERT INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES ('App\Seed', '/seed.php', 1, 0, 1, 5)`,
	)
	if err == nil {
		t.Fatal("duplicate usage position was accepted; unique idx_usages_position is not enforced")
	}
	if !strings.Contains(err.Error(), "UNIQUE constraint failed") {
		t.Fatalf("duplicate usage insert error = %q, want UNIQUE constraint failure", err.Error())
	}
}

// TestCreateUsageFileIndexPreservesPragmaThreads characterizes
// CreateUsageFileIndex:
//   - it creates exactly idx_usages_file and is idempotent;
//   - the default PRAGMA threads value (0) is preserved after success;
//   - a custom nonzero prior PRAGMA threads value is preserved after success,
//     after an index-creation error while the connection is still open, and
//     the closed-storage error keeps the existing error wrapping.
func TestCreateUsageFileIndexPreservesPragmaThreads(t *testing.T) {
	const customThreads = 4

	t.Run("default_zero_preserved", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "usage_file_default_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		if got := pragmaThreads(t, storage); got != 0 {
			t.Fatalf("fresh PRAGMA threads = %d, want default 0", got)
		}

		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateUsageFileIndex(); err != nil {
			t.Fatalf("CreateUsageFileIndex: %v", err)
		}
		assertOnlyUsageFileIndex(t, storage)
		if got := pragmaThreads(t, storage); got != 0 {
			t.Fatalf("PRAGMA threads after CreateUsageFileIndex = %d, want 0", got)
		}

		if err := storage.CreateUsageFileIndex(); err != nil {
			t.Fatalf("second CreateUsageFileIndex: %v", err)
		}
		assertOnlyUsageFileIndex(t, storage)
		if got := pragmaThreads(t, storage); got != 0 {
			t.Fatalf("PRAGMA threads after idempotent CreateUsageFileIndex = %d, want 0", got)
		}
	})

	t.Run("custom_nonzero_preserved_on_success", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "usage_file_custom_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		setPragmaThreads(t, storage, customThreads)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateUsageFileIndex(); err != nil {
			t.Fatalf("CreateUsageFileIndex: %v", err)
		}
		assertOnlyUsageFileIndex(t, storage)
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("PRAGMA threads after CreateUsageFileIndex = %d, want %d", got, customThreads)
		}

		if err := storage.CreateUsageFileIndex(); err != nil {
			t.Fatalf("second CreateUsageFileIndex: %v", err)
		}
		assertOnlyUsageFileIndex(t, storage)
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("PRAGMA threads after idempotent CreateUsageFileIndex = %d, want %d", got, customThreads)
		}
	})

	t.Run("custom_nonzero_preserved_on_index_creation_error", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "usage_file_error_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		setPragmaThreads(t, storage, customThreads)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if _, err := storage.DB().Exec("DROP TABLE usages"); err != nil {
			t.Fatalf("DROP TABLE usages: %v", err)
		}

		err = storage.CreateUsageFileIndex()
		if err == nil {
			t.Fatal("CreateUsageFileIndex on missing usages table returned nil error")
		}
		if !strings.HasPrefix(err.Error(), "failed to create idx_usages_file: ") {
			t.Fatalf("CreateUsageFileIndex error = %q, want prefix %q", err.Error(), "failed to create idx_usages_file: ")
		}
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("PRAGMA threads after failed CreateUsageFileIndex = %d, want %d", got, customThreads)
		}
	})

	t.Run("closed_storage_error_preserves_wrapping", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "usage_file_closed_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}

		setPragmaThreads(t, storage, customThreads)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		// Once the storage is closed its single connection is gone, so the
		// per-connection pragma value cannot be read back here. Pragma
		// restoration on the error path is characterized while the connection
		// is still open by the missing-usages-table subtest above; this subtest
		// pins the existing error wrapping and repeated-failure behavior.
		err = storage.CreateUsageFileIndex()
		if err == nil {
			t.Fatal("CreateUsageFileIndex on closed storage returned nil error")
		}
		if !strings.HasPrefix(err.Error(), "failed to create idx_usages_file: ") {
			t.Fatalf("closed-storage CreateUsageFileIndex error = %q, want prefix %q", err.Error(), "failed to create idx_usages_file: ")
		}
		errAgain := storage.CreateUsageFileIndex()
		if errAgain == nil || !strings.HasPrefix(errAgain.Error(), "failed to create idx_usages_file: ") {
			t.Fatalf("second closed-storage CreateUsageFileIndex error = %v, want wrapped storage error", errAgain)
		}
	})
}

// TestCreateIndexesRestoresCustomPragmaThreadsOnSuccessAndError characterizes
// scoped PRAGMA threads handling around CreateIndexes:
//   - a custom nonzero prior PRAGMA threads value survives a successful rebuild;
//   - the same prior value is restored when index creation fails partway
//     through, and the existing `failed to create index: %w` wrapper and
//     statement order/abort-on-first-failure behavior stay intact.
func TestCreateIndexesRestoresCustomPragmaThreadsOnSuccessAndError(t *testing.T) {
	const customThreads = 4

	t.Run("success", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "create_indexes_success_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		baseline := indexSQLByName(t, storage)
		setPragmaThreads(t, storage, customThreads)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateIndexes(); err != nil {
			t.Fatalf("CreateIndexes: %v", err)
		}
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("PRAGMA threads after CreateIndexes = %d, want %d", got, customThreads)
		}
		rebuilt := indexSQLByName(t, storage)
		assertIndexSQLSetsEqual(t, "rebuilt", rebuilt, baseline)
	})

	t.Run("index_creation_error", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "create_indexes_error_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		setPragmaThreads(t, storage, customThreads)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if _, err := storage.DB().Exec("DROP TABLE usages"); err != nil {
			t.Fatalf("DROP TABLE usages: %v", err)
		}

		err = storage.CreateIndexes()
		if err == nil {
			t.Fatal("CreateIndexes with dropped usages table returned nil error")
		}
		if !strings.HasPrefix(err.Error(), "failed to create index: ") {
			t.Fatalf("CreateIndexes error = %q, want prefix %q", err.Error(), "failed to create index: ")
		}
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("PRAGMA threads after failed CreateIndexes = %d, want %d", got, customThreads)
		}

		// Statement order is part of the contract: all seven symbol/relation
		// indexes are created before the first usages index fails, and the
		// failing statement aborts the rest of the rebuild.
		wantCreated := []string{
			"idx_child",
			"idx_implementations_class",
			"idx_implementations_interface",
			"idx_parent",
			"idx_symbols_file",
			"idx_symbols_kind",
			"idx_symbols_name",
		}
		if got := usageFileIndexNames(t, storage); !slices.Equal(got, wantCreated) {
			t.Fatalf("secondary indexes created before failure = %v, want %v", got, wantCreated)
		}
		if containsIndex(usageFileIndexNames(t, storage), "idx_usages_symbol") {
			t.Fatal("idx_usages_symbol exists despite failing usages index statement")
		}
	})
}

// TestCreateIndexesWithSingleGOMAXPROC characterizes the GOMAXPROCS <= 1 path:
// index creation still succeeds and builds the schema index set, while the
// prior PRAGMA threads value (custom nonzero or default zero) is left
// untouched/restored. This test mutates process GOMAXPROCS, so it must not run
// in parallel with tests that depend on it; t.Cleanup restores the value.
func TestCreateIndexesWithSingleGOMAXPROC(t *testing.T) {
	oldProcs := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(oldProcs) })

	t.Run("custom_prior_value_preserved", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "gomaxprocs1_custom_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		baseline := indexSQLByName(t, storage)
		setPragmaThreads(t, storage, 5)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateIndexes(); err != nil {
			t.Fatalf("CreateIndexes with GOMAXPROCS=1: %v", err)
		}
		if got := pragmaThreads(t, storage); got != 5 {
			t.Fatalf("PRAGMA threads after CreateIndexes with GOMAXPROCS=1 = %d, want 5", got)
		}
		assertIndexSQLSetsEqual(t, "rebuilt", indexSQLByName(t, storage), baseline)
	})

	t.Run("default_zero_preserved", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "gomaxprocs1_default_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		if got := pragmaThreads(t, storage); got != 0 {
			t.Fatalf("fresh PRAGMA threads = %d, want default 0", got)
		}
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateIndexes(); err != nil {
			t.Fatalf("CreateIndexes with GOMAXPROCS=1: %v", err)
		}
		if got := pragmaThreads(t, storage); got != 0 {
			t.Fatalf("PRAGMA threads after CreateIndexes with GOMAXPROCS=1 = %d, want 0", got)
		}
		if got := sortedIndexSQLNames(indexSQLByName(t, storage)); !slices.Equal(got, schemaSecondaryIndexNames(t)) {
			t.Fatalf("rebuilt secondary indexes with GOMAXPROCS=1 = %v, want schema set", got)
		}
	})

	t.Run("usage_file_index_custom_value_preserved", func(t *testing.T) {
		storage, err := store.NewStorage(filepath.Join(t.TempDir(), "gomaxprocs1_usage_file_threads.db"))
		if err != nil {
			t.Fatalf("NewStorage: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })

		setPragmaThreads(t, storage, 3)
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("DropIndexes: %v", err)
		}
		if err := storage.CreateUsageFileIndex(); err != nil {
			t.Fatalf("CreateUsageFileIndex with GOMAXPROCS=1: %v", err)
		}
		assertOnlyUsageFileIndex(t, storage)
		if got := pragmaThreads(t, storage); got != 3 {
			t.Fatalf("PRAGMA threads after CreateUsageFileIndex with GOMAXPROCS=1 = %d, want 3", got)
		}
	})
}

// TestCreateIndexesRepeatedCyclesAndConcurrentCallers characterizes repeated
// Drop/CreateIndexes cycles and concurrent index-build callers: every cycle
// rebuilds the exact schema index set, the final index set is complete, and a
// custom prior PRAGMA threads value is restored once all callers finish.
func TestCreateIndexesRepeatedCyclesAndConcurrentCallers(t *testing.T) {
	const customThreads = 2

	storage, err := store.NewStorage(filepath.Join(t.TempDir(), "create_indexes_cycles_threads.db"))
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	baseline := indexSQLByName(t, storage)
	setPragmaThreads(t, storage, customThreads)

	for cycle := 0; cycle < 3; cycle++ {
		if err := storage.DropIndexes(); err != nil {
			t.Fatalf("cycle %d DropIndexes: %v", cycle, err)
		}
		if left := usageFileIndexNames(t, storage); len(left) != 0 {
			t.Fatalf("cycle %d DropIndexes left indexes: %v", cycle, left)
		}
		if err := storage.CreateIndexes(); err != nil {
			t.Fatalf("cycle %d CreateIndexes: %v", cycle, err)
		}
		assertIndexSQLSetsEqual(t, fmt.Sprintf("cycle %d rebuilt", cycle), indexSQLByName(t, storage), baseline)
		if got := pragmaThreads(t, storage); got != customThreads {
			t.Fatalf("cycle %d PRAGMA threads = %d, want %d", cycle, got, customThreads)
		}
	}

	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes before concurrent callers: %v", err)
	}

	const workers = 4
	const iterations = 2
	var wg sync.WaitGroup
	errs := make(chan error, workers*iterations)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if err := storage.CreateIndexes(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent CreateIndexes: %v", err)
	}

	assertIndexSQLSetsEqual(t, "concurrent rebuilt", indexSQLByName(t, storage), baseline)
	if got := pragmaThreads(t, storage); got != customThreads {
		t.Fatalf("PRAGMA threads after concurrent CreateIndexes = %d, want %d", got, customThreads)
	}
}
