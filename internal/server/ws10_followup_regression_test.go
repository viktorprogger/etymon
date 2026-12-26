package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// ws10FollowupPositionOnLineToken returns the position of token inside the
// unique single-line marker lineText in src.
func ws10FollowupPositionOnLineToken(t *testing.T, src, lineText, token string) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, lineText, 1)
	offset := strings.Index(lineText, token)
	if offset < 0 {
		t.Fatalf("line %q does not contain token %q", lineText, token)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
	return pos
}

func ws10FollowupFamilyDialogContext(t *testing.T, calls *int) *glsp.Context {
	t.Helper()
	return &glsp.Context{Call: func(method string, params any, result any) {
		*calls = *calls + 1
		if method != string(protocol.ServerWindowShowMessageRequest) {
			t.Errorf("unexpected client dialog method %q, want %q", method, protocol.ServerWindowShowMessageRequest)
		}
		pointer, ok := result.(**protocol.MessageActionItem)
		if !ok {
			t.Errorf("dialog result = %T, want **protocol.MessageActionItem", result)
			return
		}
		*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
	}}
}

func ws10FollowupHandleRename(
	t *testing.T,
	ts *TestServer,
	ctx *glsp.Context,
	path string,
	pos protocol.Position,
	newName string,
) *protocol.WorkspaceEdit {
	t.Helper()
	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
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
		t.Fatal("HandleRename returned nil edit")
	}
	return edit
}

// TestWS10FollowupDeclarationIsPrivateMultiLinePrivateExcludesPublicChild pins
// the multi-line half of declarationIsPrivate: a private modifier on the
// preceding line still marks the initiating declaration private, so family
// mode must not rename an unrelated public child override.
func TestWS10FollowupDeclarationIsPrivateMultiLinePrivateExcludesPublicChild(t *testing.T) {
	ts := NewTestServer(t)
	parentPath := filepath.Join(ts.tmpDir, "ParentClass.php")
	childPath := filepath.Join(ts.tmpDir, "ChildClass.php")

	parentSrc := `<?php
namespace App;
class ParentClass {
    private function
        act(): void {}
}
`
	childSrc := `<?php
namespace App;
class ChildClass extends ParentClass {
    public function act(): void {}
}
`
	writeFile(t, parentPath, parentSrc)
	writeFile(t, childPath, childSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, parentPath, childPath)

	pos := ws10FollowupPositionOnLineToken(t, parentSrc, "        act(): void {}", "act")
	edit := ws10FollowupHandleRename(t, ts, familyRenameContext(), parentPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[childPath]; len(got) != 0 {
		t.Fatalf("multi-line private declaration must not rename unrelated public child override: %+v", got)
	}
	parentEdits := byFile[parentPath]
	if len(parentEdits) != 1 || parentEdits[0].NewText != "renamed" {
		t.Fatalf("parent edits = %+v, want exactly one rename of the private declaration", parentEdits)
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, parentPath); got != `<?php
namespace App;
class ParentClass {
    private function
        renamed(): void {}
}
` {
		t.Fatalf("parent source after rename mismatch:\n%s", got)
	}
	if got := readTestFile(t, childPath); got != childSrc {
		t.Fatalf("child source must remain untouched:\n%s", got)
	}
}

// TestWS10FollowupDeclarationIsPrivateIgnoresCommentBeforePublicDeclaration
// pins the comment half of declarationIsPrivate: a comment containing the word
// "private" on the declaration line must not make a public method private, so
// family mode still asks the dialog and includes the public child override.
func TestWS10FollowupDeclarationIsPrivateIgnoresCommentBeforePublicDeclaration(t *testing.T) {
	ts := NewTestServer(t)
	parentPath := filepath.Join(ts.tmpDir, "ParentClass.php")
	childPath := filepath.Join(ts.tmpDir, "ChildClass.php")

	parentSrc := `<?php
namespace App;
class ParentClass {
    /** private impl */ public function act(): void {}
}
`
	childSrc := `<?php
namespace App;
class ChildClass extends ParentClass {
    public function act(): void {}
}
`
	writeFile(t, parentPath, parentSrc)
	writeFile(t, childPath, childSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, parentPath, childPath)

	dialogCalls := 0
	pos := ws10FollowupPositionOnLineToken(t, parentSrc, "    /** private impl */ public function act(): void {}", "act")
	edit := ws10FollowupHandleRename(t, ts, ws10FollowupFamilyDialogContext(t, &dialogCalls), parentPath, pos, "renamed")

	if dialogCalls != 1 {
		t.Fatalf("dialog Call invoked %d time(s), want exactly 1 because public parent + public child family len=2", dialogCalls)
	}

	byFile := collectRenameEdits(t, edit)
	if len(byFile) != 2 {
		t.Fatalf("expected edits in exactly parent and child files, got %+v", byFile)
	}
	if edits := byFile[parentPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("parent edits = %+v, want exactly one rename", edits)
	}
	if edits := byFile[childPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("child edits = %+v, want exactly one rename in family mode", edits)
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, parentPath); got != `<?php
namespace App;
class ParentClass {
    /** private impl */ public function renamed(): void {}
}
` {
		t.Fatalf("parent source after rename mismatch:\n%s", got)
	}
	if got := readTestFile(t, childPath); got != `<?php
namespace App;
class ChildClass extends ParentClass {
    public function renamed(): void {}
}
` {
		t.Fatalf("child source after rename mismatch:\n%s", got)
	}
}

// TestWS10FollowupMixedOverrideFamilyDialogRenamesPublicExcludesPrivateGrandchild
// pins the mixed family case: public parent + public child + private
// grandchild still asks the family dialog, renames parent and child, and
// excludes the private grandchild declaration.
func TestWS10FollowupMixedOverrideFamilyDialogRenamesPublicExcludesPrivateGrandchild(t *testing.T) {
	ts := NewTestServer(t)
	parentPath := filepath.Join(ts.tmpDir, "ParentClass.php")
	childPath := filepath.Join(ts.tmpDir, "ChildClass.php")
	grandchildPath := filepath.Join(ts.tmpDir, "GrandChildClass.php")

	parentSrc := `<?php
namespace App;
class ParentClass {
    public function act(): void {}
}
`
	childSrc := `<?php
namespace App;
class ChildClass extends ParentClass {
    public function act(): void {}
}
`
	grandchildSrc := `<?php
namespace App;
class GrandChildClass extends ChildClass {
    private function act(): void {}
}
`
	writeFile(t, parentPath, parentSrc)
	writeFile(t, childPath, childSrc)
	writeFile(t, grandchildPath, grandchildSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, parentPath, childPath, grandchildPath)

	dialogCalls := 0
	pos := ws10FollowupPositionOnLineToken(t, parentSrc, "    public function act(): void {}", "act")
	edit := ws10FollowupHandleRename(t, ts, ws10FollowupFamilyDialogContext(t, &dialogCalls), parentPath, pos, "renamed")

	if dialogCalls != 1 {
		t.Fatalf("dialog Call invoked %d time(s), want exactly 1 because family len=2", dialogCalls)
	}

	byFile := collectRenameEdits(t, edit)
	if got := byFile[grandchildPath]; len(got) != 0 {
		t.Fatalf("private grandchild must stay outside family rename: %+v", got)
	}
	if len(byFile) != 2 {
		t.Fatalf("expected edits in exactly parent and child files, got %+v", byFile)
	}
	if edits := byFile[parentPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("parent edits = %+v, want exactly one rename", edits)
	}
	if edits := byFile[childPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("child edits = %+v, want exactly one rename", edits)
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, parentPath); got != `<?php
namespace App;
class ParentClass {
    public function renamed(): void {}
}
` {
		t.Fatalf("parent source after rename mismatch:\n%s", got)
	}
	if got := readTestFile(t, childPath); got != `<?php
namespace App;
class ChildClass extends ParentClass {
    public function renamed(): void {}
}
` {
		t.Fatalf("child source after rename mismatch:\n%s", got)
	}
	if got := readTestFile(t, grandchildPath); got != grandchildSrc {
		t.Fatalf("private grandchild source must remain untouched:\n%s", got)
	}
}

// TestWS10REN1GlobalFunctionUnqualifiedUseFunctionRenamesImportAndCall pins
// REN-1 for an unqualified `use function helper;` import: renaming the global
// declaration must update both the import clause and the bare call, while
// same-named declarations and calls in other namespaces stay untouched.
func TestWS10REN1GlobalFunctionUnqualifiedUseFunctionRenamesImportAndCall(t *testing.T) {
	ts := NewTestServer(t)
	globalsPath := filepath.Join(ts.tmpDir, "Globals.php")
	callerPath := filepath.Join(ts.tmpDir, "UseHelper.php")
	otherPath := filepath.Join(ts.tmpDir, "OtherNamespace.php")

	globalsSrc := `<?php
function helper(): void {}
`
	callerSrc := `<?php
namespace App\Caller;
use function helper;
function run(): void {
    helper();
}
`
	otherSrc := `<?php
namespace Other;
function helper(): void {}
function run(): void {
    helper();
}
`
	writeFile(t, globalsPath, globalsSrc)
	writeFile(t, callerPath, callerSrc)
	writeFile(t, otherPath, otherSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, globalsPath, callerPath, otherPath)

	pos := ws10FollowupPositionOnLineToken(t, globalsSrc, "function helper(): void {}", "helper")
	edit := ws10FollowupHandleRename(t, ts, nil, globalsPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[otherPath]; len(got) != 0 {
		t.Fatalf("unrelated Other\\helper namespace must not be edited: %+v", got)
	}
	if len(byFile) != 2 {
		t.Fatalf("expected edits over exactly global declaration and namespaced caller, got %+v", byFile)
	}
	if edits := byFile[globalsPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("global declaration edits = %+v, want exactly one rename", edits)
	}
	callerEdits := byFile[callerPath]
	if len(callerEdits) != 2 {
		t.Fatalf("namespaced caller edits = %+v, want import-clause and call edits", callerEdits)
	}
	for _, e := range callerEdits {
		if e.NewText != "renamed" {
			t.Fatalf("namespaced caller edit = %+v, want NewText %q", e, "renamed")
		}
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, globalsPath); got != `<?php
function renamed(): void {}
` {
		t.Fatalf("global declaration source after rename mismatch:\n%s", got)
	}
	if got := readTestFile(t, callerPath); got != `<?php
namespace App\Caller;
use function renamed;
function run(): void {
    renamed();
}
` {
		t.Fatalf("unqualified use-function clause and bare call were not both renamed:\n%s", got)
	}
	if got := readTestFile(t, otherPath); got != otherSrc {
		t.Fatalf("other namespace source must remain untouched:\n%s", got)
	}
}

// TestWS10REN1NegativeGuardsBareCallsUnchanged pins the REN-1 negative guards:
// renaming App\helper must leave both a global bare helper() call and a bare
// helper() call in another namespace unchanged (they do not resolve to it).
func TestWS10REN1NegativeGuardsBareCallsUnchanged(t *testing.T) {
	ts := NewTestServer(t)
	declPath := filepath.Join(ts.tmpDir, "AppFns.php")
	globalCallerPath := filepath.Join(ts.tmpDir, "GlobalCaller.php")
	otherCallerPath := filepath.Join(ts.tmpDir, "OtherCaller.php")

	declSrc := `<?php
namespace App;
function helper(): void {}
`
	globalCallerSrc := `<?php
function globalRun(): void {
    helper();
}
`
	otherCallerSrc := `<?php
namespace Other;
function otherRun(): void {
    helper();
}
`
	writeFile(t, declPath, declSrc)
	writeFile(t, globalCallerPath, globalCallerSrc)
	writeFile(t, otherCallerPath, otherCallerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, declPath, globalCallerPath, otherCallerPath)

	pos := ws10FollowupPositionOnLineToken(t, declSrc, "function helper(): void {}", "helper")
	edit := ws10FollowupHandleRename(t, ts, nil, declPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[globalCallerPath]; len(got) != 0 {
		t.Fatalf("global bare call must not be renamed when renaming App\\helper: %+v", got)
	}
	if got := byFile[otherCallerPath]; len(got) != 0 {
		t.Fatalf("same short name bare call in another namespace must not be renamed: %+v", got)
	}
	if len(byFile) != 1 {
		t.Fatalf("expected edits only in the App\\helper declaration file, got %+v", byFile)
	}
	if edits := byFile[declPath]; len(edits) != 1 || edits[0].NewText != "renamed" {
		t.Fatalf("declaration edits = %+v, want exactly one rename", edits)
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, globalCallerPath); got != globalCallerSrc {
		t.Fatalf("global bare call source must remain untouched:\n%s", got)
	}
	if got := readTestFile(t, otherCallerPath); got != otherCallerSrc {
		t.Fatalf("other namespace bare call source must remain untouched:\n%s", got)
	}
}

// TestWS10REN1ExplicitUseFunctionAliasKeepsCallUpdatesImport pins the explicit
// alias guard: `use function App\helper as h;` must update the import target
// while keeping the alias call token `h()` intact.
func TestWS10REN1ExplicitUseFunctionAliasKeepsCallUpdatesImport(t *testing.T) {
	ts := NewTestServer(t)
	declPath := filepath.Join(ts.tmpDir, "AppFns.php")
	callerPath := filepath.Join(ts.tmpDir, "AliasCaller.php")

	declSrc := `<?php
namespace App;
function helper(): void {}
`
	callerSrc := `<?php
namespace App\Caller;
use function App\helper as h;
function run(): void {
    h();
}
`
	writeFile(t, declPath, declSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, declPath, callerPath)

	pos := ws10FollowupPositionOnLineToken(t, declSrc, "function helper(): void {}", "helper")
	edit := ws10FollowupHandleRename(t, ts, nil, declPath, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	if got := byFile[declPath]; len(got) != 1 || got[0].NewText != "renamed" {
		t.Fatalf("declaration edits = %+v, want exactly one rename", got)
	}
	callerEdits := byFile[callerPath]
	if len(callerEdits) != 1 || callerEdits[0].NewText != `App\renamed` {
		t.Fatalf("alias import edits = %+v, want exactly one import target rename to App\\renamed and no h() edit", callerEdits)
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, callerPath); got != `<?php
namespace App\Caller;
use function App\renamed as h;
function run(): void {
    h();
}
` {
		t.Fatalf("explicit alias import target was not updated or alias call corrupted:\n%s", got)
	}
}

// TestWS10FollowupFunctionRenameInlinePhpDocQualifiedNoOverlap pins the
// inline PHPDoc case for function rename: `{@see \App\helper}` together with a
// qualified `\App\helper()` call must produce a non-overlapping workspace edit
// with fully qualified `\App\renamed` in both places.
func TestWS10FollowupFunctionRenameInlinePhpDocQualifiedNoOverlap(t *testing.T) {
	ts := NewTestServer(t)
	path := filepath.Join(ts.tmpDir, "Fns.php")

	src := `<?php
namespace App;
/** {@see \App\helper} */
function helper(): void {}

function caller(): void {
    \App\helper();
}
`
	writeFile(t, path, src)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, path)

	pos := ws10FollowupPositionOnLineToken(t, src, "function helper(): void {}", "helper")
	edit := ws10FollowupHandleRename(t, ts, nil, path, pos, "renamed")

	byFile := collectRenameEdits(t, edit)
	edits := byFile[path]
	if len(edits) != 3 {
		t.Fatalf("edits = %+v, want declaration, PHPDoc, and qualified call edits", edits)
	}
	for _, e := range edits {
		if e.Range.Start.Line == 2 && e.NewText != `\App\renamed` {
			t.Fatalf("PHPDoc edit = %+v, want qualified \\App\\renamed", e)
		}
		if e.Range.Start.Line == 6 && e.NewText != `\App\renamed` {
			t.Fatalf("qualified call edit = %+v, want qualified \\App\\renamed", e)
		}
	}

	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, path); got != `<?php
namespace App;
/** {@see \App\renamed} */
function renamed(): void {}

function caller(): void {
    \App\renamed();
}
` {
		t.Fatalf("inline PHPDoc and qualified call source after rename mismatch:\n%s", got)
	}
}
