package store

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestFileDependencies(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "deps.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	files := []FileSymbols{
		{FilePath: "/a.php", MtimeNs: 1, Size: 10, Deps: []string{"App\\B", "App\\C"}},
		{FilePath: "/b.php", MtimeNs: 2, Size: 20, Deps: []string{"App\\C"}},
	}
	if err := storage.ReindexFiles(files); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	deps, err := storage.FileDependencies("/a.php")
	if err != nil {
		t.Fatalf("FileDependencies failed: %v", err)
	}
	if want := []string{"App\\B", "App\\C"}; !reflect.DeepEqual(deps, want) {
		t.Fatalf("deps = %v, want %v", deps, want)
	}

	if err := storage.ReplaceFileDeps("/a.php", []string{"App\\D"}); err != nil {
		t.Fatalf("ReplaceFileDeps failed: %v", err)
	}
	deps, err = storage.FileDependencies("/a.php")
	if err != nil {
		t.Fatalf("FileDependencies failed: %v", err)
	}
	if want := []string{"App\\D"}; !reflect.DeepEqual(deps, want) {
		t.Fatalf("deps after replace = %v, want %v", deps, want)
	}

	// A reindex of the file replaces its dependency edges together with symbols.
	if err := storage.ReindexFiles([]FileSymbols{{FilePath: "/a.php", MtimeNs: 3, Size: 30}}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}
	deps, err = storage.FileDependencies("/a.php")
	if err != nil {
		t.Fatalf("FileDependencies failed: %v", err)
	}
	if len(deps) != 0 {
		t.Fatalf("deps after reindex = %v, want none", deps)
	}
}
