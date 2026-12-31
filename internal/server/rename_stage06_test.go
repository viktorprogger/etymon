package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func collectRenameEdits(t *testing.T, edit *protocol.WorkspaceEdit) map[string][]protocol.TextEdit {
	t.Helper()
	out := make(map[string][]protocol.TextEdit)
	if edit == nil {
		return out
	}
	for _, change := range edit.DocumentChanges {
		textEdit, ok := change.(protocol.TextDocumentEdit)
		if !ok {
			continue
		}
		path, err := util.URIToPath(textEdit.TextDocument.URI)
		if err != nil {
			t.Fatalf("uriToPath: %v", err)
		}
		for _, e := range textEdit.Edits {
			if te, ok := e.(protocol.TextEdit); ok {
				out[path] = append(out[path], te)
			}
		}
	}
	return out
}

func positionOf(t *testing.T, content, needle string, nth int) protocol.Position {
	t.Helper()
	idx := -1
	for i := 0; i < nth; i++ {
		next := strings.Index(content[idx+1:], needle)
		if next < 0 {
			t.Fatalf("%q occurrence %d not found", needle, nth)
		}
		idx = idx + 1 + next
	}
	line := strings.Count(content[:idx], "\n")
	col := idx - strings.LastIndex(content[:idx], "\n") - 1
	return protocol.Position{Line: uint32(line), Character: uint32(col)} //nolint:gosec // test fixture positions
}

func TestBuildRenameWorkspaceEditRejectsOverlap(t *testing.T) {
	_, err := buildRenameWorkspaceEdit([]renameOccurrence{
		{path: "/a.php", start: protocol.Position{Line: 1, Character: 0}, end: protocol.Position{Line: 1, Character: 5}, text: "a"},
		{path: "/a.php", start: protocol.Position{Line: 1, Character: 3}, end: protocol.Position{Line: 1, Character: 8}, text: "b"},
	})
	if err == nil {
		t.Fatal("expected overlapping edits to be rejected")
	}
}

func TestBuildRenameWorkspaceEditDeduplicates(t *testing.T) {
	path := filepath.FromSlash("/a.php")
	edit, err := buildRenameWorkspaceEdit([]renameOccurrence{
		{path: path, start: protocol.Position{Line: 2, Character: 0}, end: protocol.Position{Line: 2, Character: 5}, text: "x"},
		{path: path, start: protocol.Position{Line: 2, Character: 0}, end: protocol.Position{Line: 2, Character: 5}, text: "x"},
		{path: path, start: protocol.Position{Line: 1, Character: 0}, end: protocol.Position{Line: 1, Character: 5}, text: "y"},
	})
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	if len(byFile[path]) != 2 {
		t.Fatalf("expected deduplicated edits, got %+v", byFile)
	}
	// Descending order is required for applying edits in one pass.
	if byFile[path][0].Range.Start.Line != 2 {
		t.Fatalf("edits must be sorted descending: %+v", byFile[path])
	}
}

func TestAskRenameMode(t *testing.T) {
	ts := NewTestServer(t)

	if mode := ts.askRenameMode(nil, "m", 2); mode != renameSingle {
		t.Fatalf("nil context = %v, want single", mode)
	}

	ctxWith := func(title string) *glsp.Context {
		return &glsp.Context{Call: func(method string, params any, result any) {
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: title}
			}
		}}
	}
	if mode := ts.askRenameMode(ctxWith("Rename this method only"), "m", 2); mode != renameSingle {
		t.Fatalf("single choice = %v", mode)
	}
	if mode := ts.askRenameMode(ctxWith("Rename method and all overrides"), "m", 2); mode != renameFamily {
		t.Fatalf("family choice = %v", mode)
	}
	if mode := ts.askRenameMode(ctxWith("something else"), "m", 2); mode != renameDismiss {
		t.Fatalf("unknown choice = %v, want dismiss", mode)
	}
}

func TestHandleRenameMethodSingleAndFamily(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	ifacePath := filepath.Join(dir, "I.php")
	implPath := filepath.Join(dir, "Impl.php")
	implCaller := filepath.Join(dir, "impl_caller.php")
	ifaceCaller := filepath.Join(dir, "iface_caller.php")

	ifaceSrc := `<?php
namespace App;
interface I {
    public function save(): void;
}
`
	implSrc := `<?php
namespace App;
class Impl implements I {
    public function save(): void {}
}
`
	writeFile(t, ifacePath, ifaceSrc)
	writeFile(t, implPath, implSrc)
	writeFile(t, implCaller, `<?php
namespace App;
function callImpl(Impl $impl) {
    $impl->save();
}
`)
	writeFile(t, ifaceCaller, `<?php
namespace App;
function callIface(I $iface) {
    $iface->save();
}
`)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	symbol, err := idx.FindMemberDefinition("App\\Impl", "save")
	if err != nil || symbol == nil {
		t.Fatalf("FindMemberDefinition failed: %v, %+v", err, symbol)
	}

	pos := positionOf(t, implSrc, "save", 1)
	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(implPath)},
			Position:     pos,
		},
		NewName: "persist",
	}

	// No client context: the safe single-declaration fallback.
	edit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	if len(byFile[ifacePath]) != 0 {
		t.Fatalf("single rename must not edit the interface: %+v", byFile[ifacePath])
	}
	if len(byFile[implPath]) == 0 || len(byFile[implCaller]) == 0 {
		t.Fatalf("single rename must edit the declaration and Impl references: %+v", byFile)
	}
	if len(byFile[ifaceCaller]) != 0 {
		t.Fatalf("single rename must not edit interface-typed references: %+v", byFile[ifaceCaller])
	}

	// Family mode through the dialog.
	familyCtx := &glsp.Context{Call: func(method string, params any, result any) {
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
	edit, err = ts.handleMemberRename(familyCtx, idx, symbol, "persist", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("family rename failed: %v", err)
	}
	byFile = collectRenameEdits(t, edit)
	for _, path := range []string{ifacePath, implPath, implCaller, ifaceCaller} {
		if len(byFile[path]) == 0 {
			t.Errorf("family rename missing edits for %s: %+v", path, byFile)
		}
	}
}

func TestHandleMemberRenameAbortsOnReferenceLookupError(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "fn.php")
	writeFile(t, path, `<?php
namespace App;
function helper(): void {}
`)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	symbol, err := idx.FindSymbolByName("App\\helper")
	if err != nil || symbol == nil {
		t.Fatalf("FindSymbolByName failed: %v, %+v", err, symbol)
	}

	// Closing the indexer storage forces the reference query to fail. The
	// rename must surface that failure instead of returning a partial edit.
	idx.Stop()

	edit, err := ts.handleMemberRename(nil, idx, symbol, "renamed", newPositionConverter(ts.Server))
	if err == nil {
		t.Fatalf("expected handleMemberRename to fail, got edit %+v", edit)
	}
	if edit != nil {
		t.Fatalf("expected no partial workspace edit, got %+v", edit)
	}
	if !strings.Contains(err.Error(), "failed to find references for App\\helper") {
		t.Fatalf("error lacks context: %v", err)
	}
}

func TestHandleRenameVariable(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "v.php")
	src := `<?php
function f($value) {
    echo $value;
    $other = 1;
    echo $other;
}
`
	writeFile(t, path, src)

	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     positionOf(t, src, "$value", 1),
		},
		NewName: "$renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	edits := byFile[path]
	if len(edits) != 2 {
		t.Fatalf("expected parameter and use renamed, got %+v", edits)
	}
	for _, e := range edits {
		if e.NewText != "$renamed" {
			t.Errorf("unexpected replacement %q", e.NewText)
		}
	}
}

func TestHandlePrepareRenameRejectsSpecialVariables(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "v.php")
	src := `<?php
function f() {
    $this->run();
    echo $_GET['a'];
    $ok = 1;
}
`
	writeFile(t, path, src)

	for _, needle := range []string{"$this", "$_GET"} {
		result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
				Position:     positionOf(t, src, needle, 1),
			},
		})
		if err != nil {
			t.Fatalf("HandlePrepareRename(%s) error: %v", needle, err)
		}
		if result != nil {
			t.Errorf("HandlePrepareRename(%s) = %+v, want nil", needle, result)
		}
	}

	result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     positionOf(t, src, "$ok", 1),
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename($ok) error: %v", err)
	}
	if result == nil {
		t.Fatal("expected a prepare-rename result for a normal variable")
	}
}

func TestHandleRenamePropertyUsesCanonicalNames(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "P.php")
	src := `<?php
namespace App;
class P {
    public int $value = 0;
    public function run(): void {
        $this->value = 1;
        echo $this->value;
    }
}
`
	writeFile(t, path, src)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	symbol, err := idx.FindMemberDefinition("App\\P", "value")
	if err != nil || symbol == nil {
		t.Fatalf("FindMemberDefinition failed: %v, %+v", err, symbol)
	}

	edit, err := ts.handleMemberRename(nil, idx, symbol, "renamed", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("handleMemberRename failed: %v", err)
	}
	edits := collectRenameEdits(t, edit)[path]
	if len(edits) != 3 {
		t.Fatalf("expected declaration and two usages renamed, got %+v", edits)
	}
	counts := map[string]int{}
	for _, e := range edits {
		counts[e.NewText]++
	}
	if counts["$renamed"] != 1 || counts["renamed"] != 2 {
		t.Fatalf("unexpected replacements: %+v", counts)
	}
}

func TestHandleRenamePromotedProperty(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "Promoted.php")
	src := `<?php
namespace App;
class Promoted {
    public function __construct(private int $value) {}
    public function get(): int { return $this->value; }
}
`
	writeFile(t, path, src)
	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	symbol, err := idx.FindMemberDefinition("App\\Promoted", "value")
	if err != nil || symbol == nil {
		t.Fatalf("promoted property not indexed: %v, %+v", err, symbol)
	}
	edit, err := ts.handleMemberRename(nil, idx, symbol, "amount", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("handleMemberRename failed: %v", err)
	}
	edits := collectRenameEdits(t, edit)[path]
	if len(edits) != 2 {
		t.Fatalf("expected promoted parameter and $this usage renamed, got %+v", edits)
	}
}

// handleRenameAtDeclaration runs HandleRename at the first occurrence of
// needle and returns the edits grouped by file.
func handleRenameAtDeclaration(t *testing.T, ts *TestServer, path, src, needle, newName string) map[string][]protocol.TextEdit {
	t.Helper()
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     positionOf(t, src, needle, 1),
		},
		NewName: newName,
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	return collectRenameEdits(t, edit)
}

func TestHandleRenamePropertyDeclarationDispatchesToMemberRename(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "P.php")
	src := `<?php
namespace App;
class P {
    public int $value = 0;
    public function run(): void {
        $this->value = 1;
        echo $this->value;
    }
}
`
	writeFile(t, path, src)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	edits := handleRenameAtDeclaration(t, ts, path, src, "value", "renamed")[path]
	if len(edits) != 3 {
		t.Fatalf("expected declaration and two $this usages renamed, got %+v", edits)
	}
	counts := map[string]int{}
	for _, e := range edits {
		counts[e.NewText]++
	}
	if counts["$renamed"] != 1 || counts["renamed"] != 2 {
		t.Fatalf("unexpected replacements: %+v", counts)
	}
}

func TestHandleRenamePromotedPropertyDispatchesToMemberRename(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "Promoted.php")
	src := `<?php
namespace App;
class Promoted {
    public function __construct(private int $value) {}
    public function get(): int { return $this->value; }
}
`
	writeFile(t, path, src)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	edits := handleRenameAtDeclaration(t, ts, path, src, "value", "amount")[path]
	if len(edits) != 2 {
		t.Fatalf("expected promoted parameter and $this usage renamed, got %+v", edits)
	}

	result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     positionOf(t, src, "value", 1),
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename failed: %v", err)
	}
	prepared, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("expected a prepare-rename result for a promoted property, got %+v", result)
	}
	placeholder, _ := prepared["placeholder"].(string)
	// The placeholder is the token under the cursor, not the qualified symbol:
	// clients prefill the rename input with it.
	if placeholder != "$value" {
		t.Fatalf("expected promoted property placeholder %q, got %+v", "$value", prepared)
	}
}

func TestHandlePrepareRenamePropertyDeclarationDispatchesToMemberRename(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "P.php")
	src := `<?php
namespace App;
class P {
    public int $value = 0;
    public function run(): void {
        echo $this->value;
    }
}
`
	writeFile(t, path, src)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     positionOf(t, src, "value", 1),
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename failed: %v", err)
	}
	prepared, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("expected a prepare-rename result for a property declaration, got %+v", result)
	}
	placeholder, _ := prepared["placeholder"].(string)
	if placeholder != "$value" {
		t.Fatalf("expected property placeholder %q, got %+v", "$value", prepared)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func applyHandleRenameAt(t *testing.T, ts *TestServer, path string, pos protocol.Position, newName string) {
	t.Helper()
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
		NewName: newName,
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename returned nil edit")
	}
	applyWorkspaceEditOnDisk(t, edit)
}

func familyRenameContext() *glsp.Context {
	return &glsp.Context{Call: func(method string, params any, result any) {
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
}

func TestHandleRenamePropertyDoesNotRenameSameNamedMethod(t *testing.T) {
	ts := NewTestServer(t)
	dualPath := filepath.Join(ts.tmpDir, "Dual.php")
	externalPath := filepath.Join(ts.tmpDir, "External.php")
	dualSrc := `<?php
namespace App;
class Dual {
    public int $value = 0;
    public function value(): void {
        $this->value();
        $this->value = 1;
    }
    public function get(): int {
        return $this->value;
    }
}
`
	externalSrc := `<?php
namespace App;
class External {
    public function run(Dual $p): void {
        $p->value();
        echo $p->value;
    }
}
`
	writeFile(t, dualPath, dualSrc)
	writeFile(t, externalPath, externalSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, dualPath, externalPath)

	applyHandleRenameAt(t, ts, dualPath, positionOf(t, dualSrc, "value", 1), "renamed")

	wantDual := `<?php
namespace App;
class Dual {
    public int $renamed = 0;
    public function value(): void {
        $this->value();
        $this->renamed = 1;
    }
    public function get(): int {
        return $this->renamed;
    }
}
`
	gotDual := readTestFile(t, dualPath)
	wantExternal := `<?php
namespace App;
class External {
    public function run(Dual $p): void {
        $p->value();
        echo $p->renamed;
    }
}
`
	gotExternal := readTestFile(t, externalPath)
	if gotDual != wantDual || gotExternal != wantExternal {
		t.Fatalf("property rename must only touch property tokens.\nDual want:\n%s\nDual got:\n%s\nExternal want:\n%s\nExternal got:\n%s", wantDual, gotDual, wantExternal, gotExternal)
	}
}

func TestHandleRenameMethodDoesNotRenameSameNamedProperty(t *testing.T) {
	ts := NewTestServer(t)
	dualPath := filepath.Join(ts.tmpDir, "Dual.php")
	externalPath := filepath.Join(ts.tmpDir, "External.php")
	dualSrc := `<?php
namespace App;
class Dual {
    public int $value = 0;
    public function value(): void {
        $this->value();
        $this->value = 1;
    }
    public function get(): int {
        return $this->value;
    }
}
`
	externalSrc := `<?php
namespace App;
class External {
    public function run(Dual $p): void {
        $p->value();
        echo $p->value;
    }
}
`
	writeFile(t, dualPath, dualSrc)
	writeFile(t, externalPath, externalSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, dualPath, externalPath)

	methodPos := positionOf(t, dualSrc, "public function value", 1)
	methodPos.Character += uint32(len("public function ")) //nolint:gosec // test fixture position
	applyHandleRenameAt(t, ts, dualPath, methodPos, "renamed")

	wantDual := `<?php
namespace App;
class Dual {
    public int $value = 0;
    public function renamed(): void {
        $this->renamed();
        $this->value = 1;
    }
    public function get(): int {
        return $this->value;
    }
}
`
	gotDual := readTestFile(t, dualPath)
	wantExternal := `<?php
namespace App;
class External {
    public function run(Dual $p): void {
        $p->renamed();
        echo $p->value;
    }
}
`
	gotExternal := readTestFile(t, externalPath)
	if gotDual != wantDual || gotExternal != wantExternal {
		t.Fatalf("method rename must only touch method tokens.\nDual want:\n%s\nDual got:\n%s\nExternal want:\n%s\nExternal got:\n%s", wantDual, gotDual, wantExternal, gotExternal)
	}
}

func TestHandleRenameMethodFamilyIncludesSiblingOverrideDeclarationAndReferences(t *testing.T) {
	ts := NewTestServer(t)
	pPath := filepath.Join(ts.tmpDir, "P.php")
	aPath := filepath.Join(ts.tmpDir, "A.php")
	bPath := filepath.Join(ts.tmpDir, "B.php")
	otherPath := filepath.Join(ts.tmpDir, "Other.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public function save(): void {}
}
`
	aSrc := `<?php
namespace App;
class A extends P {
    public function save(): void {}
}
`
	bSrc := `<?php
namespace App;
class B extends P {
    public function save(): void {}
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function save(): void {}
}
`
	callerSrc := `<?php
namespace App;
function callAll(P $p, A $a, B $b, Other $o): void {
    $p->save();
    $a->save();
    $b->save();
    $o->save();
}
`
	writeFile(t, pPath, pSrc)
	writeFile(t, aPath, aSrc)
	writeFile(t, bPath, bSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, pPath, aPath, bPath, otherPath, callerPath)

	symbol, err := idx.FindMemberDefinition("App\\A", "save")
	if err != nil || symbol == nil {
		t.Fatalf("FindMemberDefinition(App\\A, save) failed: %v, %+v", err, symbol)
	}
	if symbol.Name != "App\\A::save" {
		t.Fatalf("expected to rename from App\\A::save, got %+v", symbol)
	}

	edit, err := ts.handleMemberRename(familyRenameContext(), idx, symbol, "persist", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("handleMemberRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)

	for _, tc := range []struct {
		path string
		want int
	}{
		{pPath, 1},
		{aPath, 1},
		{bPath, 1},
		{otherPath, 0},
		{callerPath, 3},
	} {
		if got := len(byFile[tc.path]); got != tc.want {
			t.Fatalf("family rename edits for %s = %d, want %d: %+v", filepath.Base(tc.path), got, tc.want, byFile[tc.path])
		}
	}

	applyWorkspaceEditOnDisk(t, edit)
	wantCaller := `<?php
namespace App;
function callAll(P $p, A $a, B $b, Other $o): void {
    $p->persist();
    $a->persist();
    $b->persist();
    $o->save();
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("unexpected caller after family rename.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
}

func TestHandleRenameMethodFamilyIncludesLeadingBackslashCallSite(t *testing.T) {
	ts := NewTestServer(t)
	basePath := filepath.Join(ts.tmpDir, "Base.php")
	childPath := filepath.Join(ts.tmpDir, "Child.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	baseSrc := `<?php
namespace App;
class Base {
    public function run(): void {}
}
`
	childSrc := `<?php
namespace App;
class Child extends Base {
    public function run(): void {}
}
`
	callerSrc := `<?php
namespace App;
class Caller {
    public function invoke(Child $child): void {
        \App\Child::run();
        $child->run();
    }
}
`
	writeFile(t, basePath, baseSrc)
	writeFile(t, childPath, childSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, basePath, childPath, callerPath)

	symbol, err := idx.FindMemberDefinition("App\\Child", "run")
	if err != nil || symbol == nil {
		t.Fatalf("FindMemberDefinition(App\\Child, run) failed: %v, %+v", err, symbol)
	}

	edit, err := ts.handleMemberRename(familyRenameContext(), idx, symbol, "perform", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("handleMemberRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[callerPath]); got != 2 {
		t.Fatalf("expected both the leading-backslash and receiver call sites renamed, got %d: %+v", got, byFile[callerPath])
	}

	applyWorkspaceEditOnDisk(t, edit)
	wantCaller := `<?php
namespace App;
class Caller {
    public function invoke(Child $child): void {
        \App\Child::perform();
        $child->perform();
    }
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("leading-backslash call site must be renamed.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
}

func TestMemberFamilyResolvesInheritedDeclarationWithoutChildOverride(t *testing.T) {
	ts := NewTestServer(t)
	basePath := filepath.Join(ts.tmpDir, "Base.php")
	childPath := filepath.Join(ts.tmpDir, "Child.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	writeFile(t, basePath, "<?php\nnamespace App;\nclass Base {\n    public function save(): void {}\n}\n")
	writeFile(t, childPath, "<?php\nnamespace App;\nclass Child extends Base {\n}\n")
	writeFile(t, callerPath, "<?php\nnamespace App;\nfunction invoke(Child $child): void {\n    $child->save();\n}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, basePath, childPath, callerPath)

	family, err := idx.MemberFamily("App\\Child", "save")
	if err != nil {
		t.Fatalf("MemberFamily failed: %v", err)
	}
	if len(family) != 1 || family[0].Name != "App\\Base::save" || family[0].ParentName != "App\\Base" {
		t.Fatalf("MemberFamily(App\\Child, save) = %+v, want inherited declaration App\\Base::save", family)
	}
}
