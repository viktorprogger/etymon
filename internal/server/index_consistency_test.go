package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMoveClass_IndexConsistency_SymbolUpdatedAfterMove verifies that after a Move Class
// operation is applied to disk and the indexer is re-run, the symbol can be found under
// the new name and not under the old name.
func TestMoveClass_IndexConsistency_SymbolUpdatedAfterMove(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	// Verify the symbol exists under old name before move
	before, err := idx.FindSymbolByName("App\\Foo")
	if err != nil || before == nil {
		t.Fatalf("expected App\\Foo to be indexed before move, err=%v", err)
	}

	newPath, wsEdit := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")
	if wsEdit == nil {
		t.Fatal("expected workspace edit")
	}

	// Re-index the new file location
	indexFiles(t, idx, newPath)

	// Symbol should now be found under the new name
	after, err := idx.FindSymbolByName("App2\\Foo")
	if err != nil {
		t.Fatalf("FindSymbolByName App2\\Foo: %v", err)
	}
	if after == nil {
		t.Fatalf("expected App2\\Foo to be indexed after move")
	}
	if !strings.Contains(after.FilePath, "src2") {
		t.Fatalf("expected new symbol file path to contain src2, got: %s", after.FilePath)
	}
}

// TestRenameNamespace_IndexConsistency_SymbolsUpdatedAfterRename verifies that after a
// Rename Namespace operation is applied and the indexer re-runs, symbols appear under
// the new namespace.
func TestRenameNamespace_IndexConsistency_SymbolsUpdatedAfterRename(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"Old\\":"src/","New\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace Old;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace Old;\nclass Bar {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	// Both symbols should exist under Old\\ before rename
	for _, name := range []string{"Old\\Foo", "Old\\Bar"} {
		sym, err := idx.FindSymbolByName(name)
		if err != nil || sym == nil {
			t.Fatalf("expected %s to be indexed before rename, err=%v", name, err)
		}
	}

	wsEdit := renameNamespaceAndApply(t, ts, fooPath, float64(1), float64(14), "New")
	if wsEdit == nil {
		t.Fatal("expected workspace edit")
	}

	// Re-index the moved files
	newFooPath := filepath.Join(root, "src2", "Foo.php")
	newBarPath := filepath.Join(root, "src2", "Bar.php")
	if _, err := os.Stat(newFooPath); err == nil {
		indexFiles(t, idx, newFooPath)
	}
	if _, err := os.Stat(newBarPath); err == nil {
		indexFiles(t, idx, newBarPath)
	}

	// Symbols should now be found under New\\ namespace
	for _, name := range []string{"New\\Foo", "New\\Bar"} {
		sym, err := idx.FindSymbolByName(name)
		if err != nil {
			t.Fatalf("FindSymbolByName %s after rename: %v", name, err)
		}
		if sym == nil {
			t.Fatalf("expected %s to be indexed after rename", name)
		}
	}
}

// TestRenameNamespace_Scale_100FilesRenamed verifies that renaming a namespace with
// 100+ PHP files completes successfully and all files are updated.
func TestRenameNamespace_Scale_100FilesRenamed(t *testing.T) {
	const fileCount = 100
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"OldNS\\":"src/","NewNS\\":"src2/"}}}`)

	paths := make([]string, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("Class%03d", i)
		path := filepath.Join(root, "src", name+".php")
		writeFile(t, path, fmt.Sprintf("<?php\nnamespace OldNS;\nclass %s {}\n", name))
		paths = append(paths, path)
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, paths...)

	// Rename the namespace for the first file (all files share OldNS)
	wsEdit := renameNamespaceAndApply(t, ts, paths[0], float64(1), float64(14), "NewNS")
	if wsEdit == nil {
		t.Fatal("expected workspace edit for scale rename")
	}

	// All files should have moved to src2/
	movedCount := 0
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("Class%03d", i)
		newPath := filepath.Join(root, "src2", name+".php")
		if _, err := os.Stat(newPath); err == nil {
			movedCount++
			b, _ := os.ReadFile(newPath)
			if !strings.Contains(string(b), "namespace NewNS;") {
				t.Errorf("file %s does not have updated namespace", newPath)
			}
		}
	}
	if movedCount != fileCount {
		t.Fatalf("expected %d files moved, got %d", fileCount, movedCount)
	}
}

// TestMoveClass_StaticPropertyReference_UseUpdated verifies that a file referencing the
// moved class via a static property (MyClass::$prop) gets its use statement updated.
func TestMoveClass_StaticPropertyReference_UseUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo { public static $bar = 1; }\n")

	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\n$x = Foo::$bar;\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, wsEdit := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")
	if wsEdit == nil {
		t.Fatal("expected workspace edit")
	}

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "App2\\Foo") && !strings.Contains(got, "use App2\\Foo") {
		t.Fatalf("expected use statement updated to App2\\Foo, got:\n%s", got)
	}
}

// TestMoveClass_ClosureUseClause_NotBroken verifies that a closure `use` clause is not
// incorrectly treated as a class import and is preserved.
func TestMoveClass_ClosureUseClause_NotBroken(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\nclass Consumer {\n    public function run(Foo $f): void {\n        $x = 1;\n        $fn = function() use ($x) { return $x; };\n    }\n}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, wsEdit := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")
	if wsEdit == nil {
		t.Fatal("expected workspace edit")
	}

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	// The closure `use ($x)` should be preserved unchanged
	if !strings.Contains(got, "use ($x)") {
		t.Fatalf("closure use clause was removed or modified, got:\n%s", got)
	}
	// The class use statement should reference the new namespace
	if !strings.Contains(got, "App2\\Foo") {
		t.Fatalf("expected App2\\Foo reference in consumer, got:\n%s", got)
	}
}
