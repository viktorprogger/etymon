package lsp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
)

func TestBuildCodeLens_NilIndexer(t *testing.T) {
	_, err := BuildCodeLens(nil, "/tmp/test.php", []byte("<?php ?>"))
	if err == nil {
		t.Fatalf("expected error when indexer is nil")
	}
}

func TestBuildCodeLens_WithRealIndexer_IncludesLenses(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()

	parentPath := filepath.Join(root, "Parent.php")
	childPath := filepath.Join(root, "Child.php")
	ifacePath := filepath.Join(root, "IName.php")

	parent := []byte("<?php\nnamespace App;\nclass ParentClass { public function getName(): string { return 'p'; } }\n")
	iface := []byte("<?php\nnamespace App;\ninterface IName { public function getName(): string; }\n")
	child := []byte("<?php\nnamespace App;\nclass ChildClass extends ParentClass implements IName { public function getName(): string { return 'x'; } }\n")

	if err := os.WriteFile(parentPath, parent, 0o644); err != nil {
		t.Fatalf("write parent: %v", err)
	}
	if err := os.WriteFile(ifacePath, iface, 0o644); err != nil {
		t.Fatalf("write iface: %v", err)
	}
	if err := os.WriteFile(childPath, child, 0o644); err != nil {
		t.Fatalf("write child: %v", err)
	}

	if err := idx.ReindexFile(parentPath); err != nil {
		t.Fatalf("reindex parent: %v", err)
	}
	if err := idx.ReindexFile(ifacePath); err != nil {
		t.Fatalf("reindex iface: %v", err)
	}
	if err := idx.ReindexFile(childPath); err != nil {
		t.Fatalf("reindex child: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	lenses, err := BuildCodeLens(idx, childPath, child)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses) == 0 {
		t.Fatalf("expected at least one code lens")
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
		t.Fatalf("expected an extends code lens")
	}
	if !seen["implements"] {
		t.Fatalf("expected an implements code lens")
	}
}

// TestBuildCodeLens_ClassNamedInterface_GetsImplementsLens is a regression test for a false
// negative: a class whose name contains "Interface" (e.g. InterfaceMapper) must still receive
// an "implements" code lens when it implements an interface.
func TestBuildCodeLens_ClassNamedInterface_GetsImplementsLens(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()

	ifacePath := filepath.Join(root, "Countable.php")
	classPath := filepath.Join(root, "InterfaceMapper.php")

	iface := []byte("<?php\nnamespace App;\ninterface Countable { public function count(): int; }\n")
	// Class name deliberately contains "Interface" to trigger the old broken heuristic.
	class := []byte("<?php\nnamespace App;\nclass InterfaceMapper implements Countable { public function count(): int { return 0; } }\n")

	if err := os.WriteFile(ifacePath, iface, 0o644); err != nil {
		t.Fatalf("write iface: %v", err)
	}
	if err := os.WriteFile(classPath, class, 0o644); err != nil {
		t.Fatalf("write class: %v", err)
	}
	if err := idx.ReindexFile(ifacePath); err != nil {
		t.Fatalf("reindex iface: %v", err)
	}
	if err := idx.ReindexFile(classPath); err != nil {
		t.Fatalf("reindex class: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	lenses, err := BuildCodeLens(idx, classPath, class)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}

	for _, l := range lenses {
		if l.Command != nil && l.Command.Title == "implements" {
			return // found — test passes
		}
	}
	t.Fatalf("expected an 'implements' code lens for InterfaceMapper.count(), got lenses: %v", lenses)
}

// TestBuildCodeLens_InterfaceMethod_NoImplementsLens is a regression test for a false
// positive: a method defined inside an interface must NOT receive an "implements" code lens,
// regardless of whether the interface name contains the word "Interface".
func TestBuildCodeLens_InterfaceMethod_NoImplementsLens(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()

	// Interface name intentionally does NOT contain "Interface" so the old heuristic
	// would have passed the check and attempted to build an implements lens.
	ifacePath := filepath.Join(root, "Serializable.php")
	iface := []byte("<?php\nnamespace App;\ninterface Serializable { public function serialize(): string; }\n")

	if err := os.WriteFile(ifacePath, iface, 0o644); err != nil {
		t.Fatalf("write iface: %v", err)
	}
	if err := idx.ReindexFile(ifacePath); err != nil {
		t.Fatalf("reindex iface: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	lenses, err := BuildCodeLens(idx, ifacePath, iface)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}

	for _, l := range lenses {
		if l.Command != nil && l.Command.Title == "implements" {
			t.Fatalf("unexpected 'implements' code lens on interface method Serializable.serialize()")
		}
	}
}

// TestBuildCodeLens_ChildClassThisCallCountedForParentMethod is a regression test:
// $this->method() inside a child class must count as a usage of the parent method
// when the child class does not override it.
func TestBuildCodeLens_ChildClassThisCallCountedForParentMethod(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()

	parentPath := filepath.Join(root, "ParentClass.php")
	childPath := filepath.Join(root, "ChildClass.php")

	// doWork is defined at line 3 (0-indexed) in this source.
	parent := []byte("<?php\nnamespace App;\nclass ParentClass {\n    public function doWork(): void {}\n}\n")
	// ChildClass does not override doWork; it calls $this->doWork() from another method.
	child := []byte("<?php\nnamespace App;\nclass ChildClass extends ParentClass {\n    public function run(): void {\n        $this->doWork();\n    }\n}\n")

	if err := os.WriteFile(parentPath, parent, 0o644); err != nil {
		t.Fatalf("write parent: %v", err)
	}
	if err := os.WriteFile(childPath, child, 0o644); err != nil {
		t.Fatalf("write child: %v", err)
	}
	if err := idx.ReindexFile(parentPath); err != nil {
		t.Fatalf("reindex parent: %v", err)
	}
	if err := idx.ReindexFile(childPath); err != nil {
		t.Fatalf("reindex child: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	lenses, err := BuildCodeLens(idx, parentPath, parent)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}

	// doWork is the name node on line 3 (0-indexed). Find its usage-count lens and assert > 0.
	const doWorkLine = uint32(3)
	for _, l := range lenses {
		if l.Command == nil || l.Range.Start.Line != doWorkLine {
			continue
		}
		// Usage-count lenses end with "usage" or "usages"; skip non-count lenses (extends, implements).
		if l.Command.Title == "extends" || l.Command.Title == "implements" || strings.HasPrefix(l.Command.Title, "extends") {
			continue
		}
		if l.Command.Title == "0 usages" {
			t.Fatalf("doWork should have ≥1 usage (from $this->doWork() in ChildClass), got 0 usages")
		}
		return // non-zero usage count found — test passes
	}
	t.Fatalf("no usage-count lens found for doWork at line %d, lenses: %v", doWorkLine, lenses)
}

func TestBuildCodeLens_IgnoresNonSymbolNodes(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "test.db")

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	defer idx.Stop()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()

	// Contains no class/interface/etc; should return nil error and 0 lenses.
	src := []byte("<?php\nnamespace App;\n$x = 1;\n")
	path := filepath.Join(root, "x.php")
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("reindex: %v", err)
	}

	lenses, err := BuildCodeLens(idx, path, src)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses) != 0 {
		t.Fatalf("expected 0 lenses, got %d", len(lenses))
	}
}

// --- default (non-extension) client command contract ---

const editorShowReferencesCommand = "editor.action.showReferences"

// startLensIndexer creates and starts an indexer rooted at root for code lens tests.
func startLensIndexer(t *testing.T, root string) *indexer.Indexer {
	t.Helper()
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: filepath.Join(root, "test.db")})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	t.Cleanup(func() { idx.Stop() })
	idx.WaitForReady()
	return idx
}

// writeAndIndexLensFile writes src to path and reindexes it.
func writeAndIndexLensFile(t *testing.T, idx *indexer.Indexer, path string, src []byte) {
	t.Helper()
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("reindex %s: %v", path, err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

// assertDefaultLensCommandShape verifies the contract shared by every code lens handed to a
// default client (e.g. Zed): the command is Zed's built-in "editor.action.showReferences" and
// the arguments keep the 3-element [sourceURI, position, locations] shape.
func assertDefaultLensCommandShape(t *testing.T, l protocol.CodeLens) {
	t.Helper()
	if l.Command == nil {
		t.Fatalf("code lens at %+v has nil Command", l.Range)
	}
	if len(l.Command.Arguments) != 3 {
		t.Fatalf("lens %q: expected 3 arguments, got %d (%#v)", l.Command.Title, len(l.Command.Arguments), l.Command.Arguments)
	}
	sourceURI, ok := l.Command.Arguments[0].(string)
	if !ok {
		t.Fatalf("lens %q: expected argument[0] to be source URI string, got %T", l.Command.Title, l.Command.Arguments[0])
	}
	if !strings.HasPrefix(sourceURI, "file://") {
		t.Fatalf("lens %q: expected argument[0] to be a file URI, got %q", l.Command.Title, sourceURI)
	}
	pos, ok := l.Command.Arguments[1].(protocol.Position)
	if !ok {
		t.Fatalf("lens %q: expected argument[1] to be protocol.Position, got %T", l.Command.Title, l.Command.Arguments[1])
	}
	if pos.Line > 1_000_000 {
		t.Fatalf("lens %q: implausible position %+v", l.Command.Title, pos)
	}
	locations, ok := l.Command.Arguments[2].([]protocol.Location)
	if !ok {
		t.Fatalf("lens %q: expected argument[2] to be []protocol.Location, got %T", l.Command.Title, l.Command.Arguments[2])
	}
	for i, loc := range locations {
		if !strings.HasPrefix(string(loc.URI), "file://") {
			t.Fatalf("lens %q: location[%d] has non-file URI %q", l.Command.Title, i, loc.URI)
		}
	}
	if l.Command.Command != editorShowReferencesCommand {
		t.Fatalf("lens %q: expected command %q for default client, got %q",
			l.Command.Title, editorShowReferencesCommand, l.Command.Command)
	}
}

// TestBuildCodeLens_DefaultCommandIsEditorShowReferences asserts that usage-count, extends and
// implements lenses all use the client's built-in "editor.action.showReferences" command.
func TestBuildCodeLens_DefaultCommandIsEditorShowReferences(t *testing.T) {
	root := t.TempDir()
	idx := startLensIndexer(t, root)

	parentPath := filepath.Join(root, "Parent.php")
	ifacePath := filepath.Join(root, "IName.php")
	childPath := filepath.Join(root, "Child.php")

	writeAndIndexLensFile(t, idx, parentPath,
		[]byte("<?php\nnamespace App;\nclass ParentClass { public function getName(): string { return 'p'; } }\n"))
	writeAndIndexLensFile(t, idx, ifacePath,
		[]byte("<?php\nnamespace App;\ninterface IName { public function getName(): string; }\n"))
	childSrc := []byte("<?php\nnamespace App;\nclass ChildClass extends ParentClass implements IName { public function getName(): string { return 'x'; } }\n")
	writeAndIndexLensFile(t, idx, childPath, childSrc)

	lenses, err := BuildCodeLens(idx, childPath, childSrc)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses) == 0 {
		t.Fatal("expected at least one code lens")
	}

	var hasExtends, hasImplements, hasUsage bool
	for _, l := range lenses {
		assertDefaultLensCommandShape(t, l)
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
		t.Error("expected an extends code lens using the default client command")
	}
	if !hasImplements {
		t.Error("expected an implements code lens using the default client command")
	}
	if !hasUsage {
		t.Error("expected a usage-count code lens using the default client command")
	}
}

// TestBuildCodeLens_UsageLens_DefaultCommandKeepsLocations asserts that a usage lens keeps its
// "N usages"/"1 usage" title and that the number in the title matches the locations argument.
func TestBuildCodeLens_UsageLens_DefaultCommandKeepsLocations(t *testing.T) {
	root := t.TempDir()
	idx := startLensIndexer(t, root)

	greeterPath := filepath.Join(root, "Greeter.php")
	callerPath := filepath.Join(root, "caller.php")
	greeterSrc := []byte("<?php\nnamespace App;\nclass Greeter { public function greet(): void {} }\n")
	callerSrc := []byte("<?php\nnamespace App;\nfunction run(): void {\n    $a = new Greeter();\n    $b = new Greeter();\n}\n")

	writeAndIndexLensFile(t, idx, greeterPath, greeterSrc)
	writeAndIndexLensFile(t, idx, callerPath, callerSrc)

	lenses, err := BuildCodeLens(idx, greeterPath, greeterSrc)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}
	if len(lenses) == 0 {
		t.Fatal("expected at least one code lens")
	}

	multiUsageFound := false
	for _, l := range lenses {
		assertDefaultLensCommandShape(t, l)
		if l.Command == nil {
			continue
		}
		title := l.Command.Title
		fields := strings.Fields(title)
		if len(fields) != 2 || (fields[1] != "usage" && fields[1] != "usages") {
			continue
		}
		count, err := strconv.Atoi(fields[0])
		if err != nil {
			t.Fatalf("unexpected usage lens title %q: %v", title, err)
		}
		locations := l.Command.Arguments[2].([]protocol.Location)
		if len(locations) != count {
			t.Fatalf("lens %q: expected %d locations, got %d", title, count, len(locations))
		}
		if count >= 2 {
			multiUsageFound = true
		}
	}
	if !multiUsageFound {
		t.Fatalf("expected a usage lens with >=2 usages for Greeter (two `new Greeter()` sites), got lenses: %v", lenses)
	}
}
