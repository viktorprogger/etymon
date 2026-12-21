package store_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

var createIndexNamePattern = regexp.MustCompile(`(?mi)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)`)

// schemaSecondaryIndexNames parses the index names declared by the package's
// schema.sql. The schema file is the canonical source of the fresh-database
// index set, so a legitimate schema change updates one place instead of a
// hardcoded list here.
func schemaSecondaryIndexNames(t *testing.T) []string {
	t.Helper()
	schema, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatalf("read schema.sql: %v", err)
	}
	matches := createIndexNamePattern.FindAllStringSubmatch(string(schema), -1)
	if len(matches) == 0 {
		t.Fatal("schema.sql declares no CREATE INDEX statements")
	}
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	sort.Strings(names)
	return names
}

// usageFileIndexNames returns the sorted names of all non-automatic indexes
// currently present in the database.
func usageFileIndexNames(t *testing.T, storage *store.Storage) []string {
	t.Helper()
	rows, err := storage.DB().Query(
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%' ORDER BY name`,
	)
	if err != nil {
		t.Fatalf("query index names: %v", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate index names: %v", err)
	}
	sort.Strings(names)
	return names
}

// TestCreateUsageFileIndexCreatesOnlyUsageFileIndex characterizes the
// CreateUsageFileIndex contract used while initial Pass 2 runs eagerly:
//   - with the full schema present it is a no-op;
//   - after the bulk path dropped the secondary indexes it creates exactly
//     idx_usages_file on usages(file_path) and nothing else;
//   - it is idempotent;
//   - it reports errors from closed storage.
func TestCreateUsageFileIndexCreatesOnlyUsageFileIndex(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "create_usage_file_index.db")
	storage, err := store.NewStorage(dbPath)
	if err != nil {
		t.Fatalf("NewStorage(%s): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	expected := schemaSecondaryIndexNames(t)
	baseline := usageFileIndexNames(t, storage)
	if !reflect.DeepEqual(baseline, expected) {
		t.Fatalf("fresh schema secondary indexes:\n got:  %v\n want: %v (from schema.sql)", baseline, expected)
	}
	if !containsIndex(baseline, "idx_usages_file") {
		t.Fatalf("fresh schema is missing idx_usages_file: %v", baseline)
	}

	// The index already exists, so the call must succeed without changing the
	// index set.
	if err := storage.CreateUsageFileIndex(); err != nil {
		t.Fatalf("CreateUsageFileIndex on complete schema: %v", err)
	}
	if got := usageFileIndexNames(t, storage); !reflect.DeepEqual(got, baseline) {
		t.Fatalf("CreateUsageFileIndex changed a complete index set:\n before: %v\n after:  %v", baseline, got)
	}

	// Simulate the state during the initial bulk pass: every secondary index
	// has been dropped, including the unique usages position index.
	if err := storage.DropIndexes(); err != nil {
		t.Fatalf("DropIndexes: %v", err)
	}
	dropped := usageFileIndexNames(t, storage)
	if len(dropped) != 0 {
		t.Fatalf("DropIndexes left %d secondary indexes behind: %v", len(dropped), dropped)
	}

	if err := storage.CreateUsageFileIndex(); err != nil {
		t.Fatalf("CreateUsageFileIndex after DropIndexes: %v", err)
	}
	afterFirst := usageFileIndexNames(t, storage)
	if !containsIndex(afterFirst, "idx_usages_file") {
		t.Fatalf("CreateUsageFileIndex did not create idx_usages_file: %v", afterFirst)
	}
	if len(afterFirst) != 1 {
		t.Fatalf("CreateUsageFileIndex created %d indexes, want exactly 1 (idx_usages_file): %v",
			len(afterFirst), afterFirst)
	}
	if afterFirst[0] != "idx_usages_file" {
		t.Fatalf("CreateUsageFileIndex created %q, want only idx_usages_file", afterFirst[0])
	}

	// A second call must be idempotent.
	if err := storage.CreateUsageFileIndex(); err != nil {
		t.Fatalf("second CreateUsageFileIndex: %v", err)
	}
	if got := usageFileIndexNames(t, storage); !reflect.DeepEqual(got, afterFirst) {
		t.Fatalf("second CreateUsageFileIndex changed the index set:\n before: %v\n after:  %v", afterFirst, got)
	}

	// Closed storage must surface an error instead of silently succeeding.
	if err := storage.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := storage.CreateUsageFileIndex(); err == nil {
		t.Fatal("CreateUsageFileIndex on closed storage returned nil error, want storage error")
	}
}

func containsIndex(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}
