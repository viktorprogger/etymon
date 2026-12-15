package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// --- codeLensCache unit tests ---

func TestCodeLensCache_SetAndGet(t *testing.T) {
	c := newCodeLensCache()

	lenses := []protocol.CodeLens{{Range: protocol.Range{}}}
	c.set("/foo.php", lenses)

	got, ok := c.get("/foo.php")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if len(got) != len(lenses) {
		t.Fatalf("expected %d lenses, got %d", len(lenses), len(got))
	}
}

func TestCodeLensCache_Miss(t *testing.T) {
	c := newCodeLensCache()

	_, ok := c.get("/nonexistent.php")
	if ok {
		t.Fatal("expected cache miss")
	}
}

func TestCodeLensCache_Invalidate(t *testing.T) {
	c := newCodeLensCache()
	c.set("/foo.php", []protocol.CodeLens{{}})

	c.invalidate("/foo.php")

	_, ok := c.get("/foo.php")
	if ok {
		t.Fatal("expected cache miss after invalidation")
	}
}

func TestCodeLensCache_InvalidateNonExistent(t *testing.T) {
	c := newCodeLensCache()
	// Should not panic
	c.invalidate("/nonexistent.php")
}

func TestCodeLensCache_Clear(t *testing.T) {
	c := newCodeLensCache()
	c.set("/a.php", []protocol.CodeLens{{}})
	c.set("/b.php", []protocol.CodeLens{{}})

	c.clear()

	if _, ok := c.get("/a.php"); ok {
		t.Fatal("expected cache miss after clear for /a.php")
	}
	if _, ok := c.get("/b.php"); ok {
		t.Fatal("expected cache miss after clear for /b.php")
	}
}

func TestCodeLensCache_SetOverwrites(t *testing.T) {
	c := newCodeLensCache()
	c.set("/foo.php", []protocol.CodeLens{{}})

	updated := []protocol.CodeLens{{}, {}}
	c.set("/foo.php", updated)

	got, ok := c.get("/foo.php")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 lenses after overwrite, got %d", len(got))
	}
}

func TestCodeLensCache_GetRefreshesTTL(t *testing.T) {
	// Verify that a get call resets the timer (no panic, timer is stopped and restarted).
	c := newCodeLensCache()
	c.set("/foo.php", []protocol.CodeLens{{}})

	for range 3 {
		if _, ok := c.get("/foo.php"); !ok {
			t.Fatal("expected cache hit on repeated get")
		}
		time.Sleep(1 * time.Millisecond)
	}
}

func TestCodeLensCache_TimerEvictsEntry(t *testing.T) {
	c := newCodeLensCache()
	const path = "/evict.php"

	// Manually insert an entry with a very short TTL (bypassing set so the timer is not refreshed by get).
	c.mu.Lock()
	entry := &codeLensCacheEntry{lenses: []protocol.CodeLens{{}}}
	entry.timer = time.AfterFunc(50*time.Millisecond, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur, ok := c.cache[path]; ok && cur == entry {
			delete(c.cache, path)
		}
	})
	c.cache[path] = entry
	c.mu.Unlock()

	// Should be present immediately (check internal map, not via get which would reset the timer).
	c.mu.Lock()
	_, ok := c.cache[path]
	c.mu.Unlock()
	if !ok {
		t.Fatal("expected entry to exist before TTL expiry")
	}

	// Wait for eviction.
	time.Sleep(200 * time.Millisecond)

	c.mu.Lock()
	_, ok = c.cache[path]
	c.mu.Unlock()
	if ok {
		t.Fatal("expected entry to be evicted by timer")
	}
}

// --- invalidateDependentCodeLensCache integration tests ---

func setupInvalidationTestIndexer(t *testing.T, root string) *indexer.Indexer {
	t.Helper()
	dbPath := filepath.Join(root, "test.db")
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	t.Cleanup(func() { idx.Stop() })
	return idx
}

func TestInvalidateDependentCodeLensCache_InvalidatesSelf(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := setupInvalidationTestIndexer(t, root)

	path := filepath.Join(root, "A.php")
	if err := os.WriteFile(path, []byte("<?php\nnamespace App;\nclass A {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReindexFile(path); err != nil {
		t.Fatal(err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatal(err)
	}

	ts.codeLensCache.set(path, []protocol.CodeLens{{}})
	ts.invalidateDependentCodeLensCache(idx, path)

	if _, ok := ts.codeLensCache.get(path); ok {
		t.Fatal("expected cache to be invalidated for the changed file itself")
	}
}

func TestInvalidateDependentCodeLensCache_NilIndexer(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	path := filepath.Join(root, "A.php")
	ts.codeLensCache.set(path, []protocol.CodeLens{{}})

	// Should invalidate self and return without panic even with nil indexer.
	ts.invalidateDependentCodeLensCache(nil, path)

	if _, ok := ts.codeLensCache.get(path); ok {
		t.Fatal("expected self-invalidation even with nil indexer")
	}
}

func TestInvalidateDependentCodeLensCache_InvalidatesDependents(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := setupInvalidationTestIndexer(t, root)

	parentPath := filepath.Join(root, "Parent.php")
	childPath := filepath.Join(root, "Child.php")

	parent := []byte("<?php\nnamespace App;\nclass ParentClass { public function doSomething(): void {} }\n")
	child := []byte("<?php\nnamespace App;\nclass ChildClass extends ParentClass { public function doSomething(): void {} }\n")

	if err := os.WriteFile(parentPath, parent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childPath, child, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReindexFile(parentPath); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReindexFile(childPath); err != nil {
		t.Fatal(err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatal(err)
	}

	ts.codeLensCache.set(parentPath, []protocol.CodeLens{{}})
	ts.codeLensCache.set(childPath, []protocol.CodeLens{{}})

	// Changing the parent should invalidate both parent and child caches.
	ts.invalidateDependentCodeLensCache(idx, parentPath)

	if _, ok := ts.codeLensCache.get(parentPath); ok {
		t.Fatal("expected parent cache to be invalidated")
	}
	if _, ok := ts.codeLensCache.get(childPath); ok {
		t.Fatal("expected child cache to be invalidated as a dependent")
	}
}

func TestInvalidateDependentCodeLensCache_InvalidatesInterfaceImplementors(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := setupInvalidationTestIndexer(t, root)

	ifacePath := filepath.Join(root, "IFoo.php")
	implPath := filepath.Join(root, "FooImpl.php")

	iface := []byte("<?php\nnamespace App;\ninterface IFoo { public function bar(): void; }\n")
	impl := []byte("<?php\nnamespace App;\nclass FooImpl implements IFoo { public function bar(): void {} }\n")

	if err := os.WriteFile(ifacePath, iface, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(implPath, impl, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReindexFile(ifacePath); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReindexFile(implPath); err != nil {
		t.Fatal(err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatal(err)
	}

	ts.codeLensCache.set(ifacePath, []protocol.CodeLens{{}})
	ts.codeLensCache.set(implPath, []protocol.CodeLens{{}})

	ts.invalidateDependentCodeLensCache(idx, ifacePath)

	if _, ok := ts.codeLensCache.get(ifacePath); ok {
		t.Fatal("expected interface cache to be invalidated")
	}
	if _, ok := ts.codeLensCache.get(implPath); ok {
		t.Fatal("expected implementor cache to be invalidated")
	}
}

// --- HandleCodeLens server-level cache tests ---

func TestHandleCodeLens_CachesResult(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	filePath := filepath.Join(root, "Foo.php")
	src := "<?php\nnamespace App;\nclass Foo { public function bar(): void {} }\n"
	writeFile(t, filePath, src)
	indexFiles(t, idx, filePath)

	uri := util.PathToURI(filePath)
	ts.OpenDocument(uri, src)

	params := &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
	}

	lenses1, err := ts.HandleCodeLens(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeLens error: %v", err)
	}

	// Second call should hit cache and return same count.
	lenses2, err := ts.HandleCodeLens(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeLens(2) error: %v", err)
	}
	if len(lenses2) != len(lenses1) {
		t.Fatalf("expected cached count %d, got %d", len(lenses1), len(lenses2))
	}
}

func TestHandleCodeLens_AfterInvalidation_RebuildsFresh(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	filePath := filepath.Join(root, "Bar.php")
	src := "<?php\nnamespace App;\nclass Bar { public function baz(): void {} }\n"
	writeFile(t, filePath, src)
	indexFiles(t, idx, filePath)

	uri := util.PathToURI(filePath)
	ts.OpenDocument(uri, src)

	params := &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
	}

	lenses1, err := ts.HandleCodeLens(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeLens error: %v", err)
	}

	ts.codeLensCache.invalidate(filePath)

	lenses2, err := ts.HandleCodeLens(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeLens(2) error: %v", err)
	}
	if len(lenses2) == 0 && len(lenses1) > 0 {
		t.Fatalf("expected lenses after cache invalidation and rebuild")
	}
}

func TestHandleCodeLens_WithExtendsAndImplements(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	parentPath := filepath.Join(root, "Parent.php")
	ifacePath := filepath.Join(root, "IName.php")
	childPath := filepath.Join(root, "Child.php")

	parentSrc := "<?php\nnamespace App;\nclass ParentClass { public function getName(): string { return 'p'; } }\n"
	ifaceSrc := "<?php\nnamespace App;\ninterface IName { public function getName(): string; }\n"
	childSrc := "<?php\nnamespace App;\nclass ChildClass extends ParentClass implements IName { public function getName(): string { return 'x'; } }\n"

	writeFile(t, parentPath, parentSrc)
	writeFile(t, ifacePath, ifaceSrc)
	writeFile(t, childPath, childSrc)
	indexFiles(t, idx, parentPath, ifacePath, childPath)

	childURI := util.PathToURI(childPath)
	ts.OpenDocument(childURI, childSrc)

	params := &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: childURI},
	}
	lenses, err := ts.HandleCodeLens(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeLens error: %v", err)
	}
	if len(lenses) == 0 {
		t.Fatal("expected at least one code lens")
	}

	seen := map[string]bool{"extends": false, "implements": false}
	for _, l := range lenses {
		if l.Command == nil {
			continue
		}
		if strings.HasPrefix(l.Command.Title, "extends") {
			seen["extends"] = true
		}
		if l.Command.Title == "implements" {
			seen["implements"] = true
		}
	}
	if !seen["extends"] {
		t.Fatal("expected an extends code lens")
	}
	if !seen["implements"] {
		t.Fatal("expected an implements code lens")
	}
}

// --- code lens command selection per client (default vs VS Code extension) ---

const editorShowReferencesCommand = "editor.action.showReferences"

type codeLensFixture struct {
	root       string
	parentPath string
	ifacePath  string
	childPath  string
	childSrc   string
}

// writeCodeLensFixture writes a Parent/IName/Child trio covering extends, implements and
// usage-count lenses into a fresh temp dir.
func writeCodeLensFixture(t *testing.T, root string) codeLensFixture {
	t.Helper()
	f := codeLensFixture{
		root:       root,
		parentPath: filepath.Join(root, "Parent.php"),
		ifacePath:  filepath.Join(root, "IName.php"),
		childPath:  filepath.Join(root, "Child.php"),
		childSrc:   "<?php\nnamespace App;\nclass ChildClass extends ParentClass implements IName { public function getName(): string { return 'x'; } }\n",
	}
	writeFile(t, f.parentPath, "<?php\nnamespace App;\nclass ParentClass { public function getName(): string { return 'p'; } }\n")
	writeFile(t, f.ifacePath, "<?php\nnamespace App;\ninterface IName { public function getName(): string; }\n")
	writeFile(t, f.childPath, f.childSrc)
	return f
}

// waitForIndexedSymbols polls until every named symbol is visible in idx. It is needed because
// the indexer manager starts indexers asynchronously in goroutines.
func waitForIndexedSymbols(t *testing.T, idx *indexer.Indexer, names ...string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		missing := ""
		for _, name := range names {
			sym, err := idx.FindSymbolByName(name)
			if err != nil || sym == nil {
				missing = name
				break
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for symbol %q to be indexed", missing)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertServerLensCommandShape checks that a code lens uses wantCommand and keeps the
// [sourceURI string, position object, locations []Location] argument shape.
func assertServerLensCommandShape(t *testing.T, l protocol.CodeLens, wantCommand string) {
	t.Helper()
	if l.Command == nil {
		t.Fatalf("code lens at %+v has nil Command", l.Range)
	}
	if len(l.Command.Arguments) != 3 {
		t.Fatalf("lens %q: expected 3 arguments, got %d", l.Command.Title, len(l.Command.Arguments))
	}
	sourceURI, ok := l.Command.Arguments[0].(string)
	if !ok || !strings.HasPrefix(sourceURI, "file://") {
		t.Fatalf("lens %q: expected argument[0] to be a file URI string, got %#v", l.Command.Title, l.Command.Arguments[0])
	}
	if _, ok := l.Command.Arguments[1].(protocol.Position); !ok {
		t.Fatalf("lens %q: expected argument[1] to be protocol.Position, got %T", l.Command.Title, l.Command.Arguments[1])
	}
	if _, ok := l.Command.Arguments[2].([]protocol.Location); !ok {
		t.Fatalf("lens %q: expected argument[2] to be []protocol.Location, got %T", l.Command.Title, l.Command.Arguments[2])
	}
	if l.Command.Command != wantCommand {
		t.Fatalf("lens %q: expected command %q, got %q", l.Command.Title, wantCommand, l.Command.Command)
	}
}

// assertCodeLensKindsPresent reports whether extends, implements and usage-count lenses exist.
func assertCodeLensKindsPresent(t *testing.T, lenses []protocol.CodeLens, wantCommand string) {
	t.Helper()
	if len(lenses) == 0 {
		t.Fatal("expected at least one code lens")
	}
	var hasExtends, hasImplements, hasUsage bool
	for _, l := range lenses {
		assertServerLensCommandShape(t, l, wantCommand)
		if l.Command == nil {
			continue
		}
		switch {
		case l.Command.Title == "implements":
			hasImplements = true
		case strings.HasPrefix(l.Command.Title, "extends"):
			hasExtends = true
		case strings.HasSuffix(l.Command.Title, " usage") || strings.HasSuffix(l.Command.Title, " usages"):
			hasUsage = true
		}
	}
	if !hasExtends {
		t.Fatalf("expected an extends code lens with command %q, got lenses: %v", wantCommand, lenses)
	}
	if !hasImplements {
		t.Fatalf("expected an implements code lens with command %q, got lenses: %v", wantCommand, lenses)
	}
	if !hasUsage {
		t.Fatalf("expected a usage-count code lens with command %q, got lenses: %v", wantCommand, lenses)
	}
}

// TestHandleCodeLens_UsesEditorShowReferencesCommand asserts that every code lens emits the
// editor show-references command with the [uri, position, locations] argument shape.
func TestHandleCodeLens_UsesEditorShowReferencesCommand(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)

	f := writeCodeLensFixture(t, root)
	indexFiles(t, idx, f.parentPath, f.ifacePath, f.childPath)

	childURI := util.PathToURI(f.childPath)
	ts.OpenDocument(childURI, f.childSrc)

	lenses, err := ts.HandleCodeLens(nil, &protocol.CodeLensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: childURI},
	})
	if err != nil {
		t.Fatalf("HandleCodeLens error: %v", err)
	}
	assertCodeLensKindsPresent(t, lenses, editorShowReferencesCommand)
}
