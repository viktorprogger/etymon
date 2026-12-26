package lsp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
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
		if !strings.HasPrefix(loc.URI, "file://") {
			t.Fatalf("lens %q: location[%d] has non-file URI %q", l.Command.Title, i, loc.URI)
		}
	}
	if l.Command.Command != editorShowReferencesCommand {
		t.Fatalf("lens %q: expected command %q for default client, got %q",
			l.Command.Title, editorShowReferencesCommand, l.Command.Command)
	}
}

// codelensUTF16Emoji is a non-BMP rune (1 rune, 4 UTF-8 bytes, 2 UTF-16 code
// units); after it on the same line a token's byte, rune and UTF-16 columns all
// differ, so a BMP-only or rune-counting conversion cannot pass.
const codelensUTF16Emoji = "😀"

// codelensUTF16TokenColumn returns the UTF-16 start column and byte column of
// the first occurrence of token on line, asserting the non-BMP precondition.
func codelensUTF16TokenColumn(t *testing.T, src []byte, line int, token string) (uint32, int) {
	t.Helper()
	lineBytes := util.LineBytes(src, line)
	byteCol := strings.Index(string(lineBytes), token)
	if byteCol < 0 {
		t.Fatalf("token %q not found on line %d of %q", token, line, lineBytes)
	}
	runeCol := utf8.RuneCount(lineBytes[:byteCol])
	utf16Col := util.ByteColumnToUTF16(lineBytes, byteCol)
	if utf16Col == byteCol || utf16Col == runeCol || byteCol == runeCol {
		t.Fatalf("precondition failed: token %q on line %d must follow a non-BMP emoji so byte(%d), rune(%d) and UTF-16(%d) columns differ",
			token, line, byteCol, runeCol, utf16Col)
	}
	return uint32(utf16Col), byteCol //nolint:gosec // test fixture columns are small
}

// TestBuildCodeLens_UTF16_RangeAndCallerLocation checks that the lens range and
// symbol position are UTF-16 encoded and that show-references caller locations
// are encoded against the caller file's own content rather than the declaration
// file's line.
func TestBuildCodeLens_UTF16_RangeAndCallerLocation(t *testing.T) {
	root := t.TempDir()
	idx := startLensIndexer(t, root)

	declPath := filepath.Join(root, "decl.php")
	callerPath := filepath.Join(root, "caller.php")
	declSrc := []byte("<?php\nnamespace App;\n/* " + codelensUTF16Emoji + codelensUTF16Emoji + " */ class Greeter {}\n")
	callerSrc := []byte("<?php\nnamespace App;\n/* " + codelensUTF16Emoji + codelensUTF16Emoji + codelensUTF16Emoji + codelensUTF16Emoji + codelensUTF16Emoji + " */ function build(): void { $x = new Greeter(); }\n")
	writeAndIndexLensFile(t, idx, declPath, declSrc)
	writeAndIndexLensFile(t, idx, callerPath, callerSrc)

	const declLine, callerLine = 2, 2
	declUTF16, _ := codelensUTF16TokenColumn(t, declSrc, declLine, "Greeter")
	callerUTF16, callerByte := codelensUTF16TokenColumn(t, callerSrc, callerLine, "Greeter")

	// Guard that caller locations must be encoded against the caller file's own
	// content: reusing the declaration line's emoji prefix yields another column.
	if wrong := util.ByteColumnToUTF16(util.LineBytes(declSrc, declLine), callerByte); wrong == int(callerUTF16) {
		t.Fatalf("fixture error: caller column %d would match encoding against declaration line content", callerUTF16)
	}

	lenses, err := BuildCodeLens(idx, declPath, declSrc)
	if err != nil {
		t.Fatalf("BuildCodeLens error: %v", err)
	}

	classWant := protocol.Position{Line: declLine, Character: declUTF16}
	var classLens *protocol.CodeLens
	for i := range lenses {
		l := lenses[i]
		if l.Command == nil {
			continue
		}
		if pos, ok := l.Command.Arguments[1].(protocol.Position); ok && pos == classWant {
			classLens = &lenses[i]
			break
		}
	}
	if classLens == nil {
		t.Fatalf("no usage lens found for class Greeter at UTF-16 position %+v, lenses: %+v", classWant, lenses)
	}
	assertDefaultLensCommandShape(t, *classLens)

	wantRange := protocol.Range{
		Start: classWant,
		End:   protocol.Position{Line: declLine, Character: declUTF16 + uint32(len("Greeter"))},
	}
	if classLens.Range != wantRange {
		t.Fatalf("lens range = %+v, want UTF-16 range %+v", classLens.Range, wantRange)
	}
	if got := classLens.Command.Arguments[0].(string); got != util.PathToURI(declPath) {
		t.Fatalf("lens source URI = %q, want %q", got, util.PathToURI(declPath))
	}

	locations, ok := classLens.Command.Arguments[2].([]protocol.Location)
	if !ok {
		t.Fatalf("lens locations = %T, want []protocol.Location", classLens.Command.Arguments[2])
	}
	if len(locations) != 1 {
		t.Fatalf("expected 1 usage location for Greeter, got %d: %+v", len(locations), locations)
	}
	wantLoc := protocol.Location{
		URI: util.PathToURI(callerPath),
		Range: protocol.Range{
			Start: protocol.Position{Line: callerLine, Character: callerUTF16},
			End:   protocol.Position{Line: callerLine, Character: callerUTF16 + uint32(len("Greeter"))},
		},
	}
	if locations[0] != wantLoc {
		t.Fatalf("usage location = %+v, want caller UTF-16 location %+v (caller byte column %d)",
			locations[0], wantLoc, callerByte)
	}

	// Decode the caller location back onto the exact token bytes in callerSrc.
	start := util.LSPToOffset(callerSrc, int(wantLoc.Range.Start.Line), int(wantLoc.Range.Start.Character))
	end := util.LSPToOffset(callerSrc, int(wantLoc.Range.End.Line), int(wantLoc.Range.End.Character))
	if start < 0 || end < start || end > len(callerSrc) || string(callerSrc[start:end]) != "Greeter" {
		t.Fatalf("usage location decodes to offsets %d..%d, want exact token %q", start, end, "Greeter")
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
