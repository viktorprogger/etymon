package server

import (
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
	edit, err := buildRenameWorkspaceEdit([]renameOccurrence{
		{path: "/a.php", start: protocol.Position{Line: 2, Character: 0}, end: protocol.Position{Line: 2, Character: 5}, text: "x"},
		{path: "/a.php", start: protocol.Position{Line: 2, Character: 0}, end: protocol.Position{Line: 2, Character: 5}, text: "x"},
		{path: "/a.php", start: protocol.Position{Line: 1, Character: 0}, end: protocol.Position{Line: 1, Character: 5}, text: "y"},
	})
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	if len(byFile["/a.php"]) != 2 {
		t.Fatalf("expected deduplicated edits, got %+v", byFile)
	}
	// Descending order is required for applying edits in one pass.
	if byFile["/a.php"][0].Range.Start.Line != 2 {
		t.Fatalf("edits must be sorted descending: %+v", byFile["/a.php"])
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
