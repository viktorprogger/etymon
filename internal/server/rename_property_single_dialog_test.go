package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestSingleDialogPropertyExplicitSingleChoiceMatchesNilMode pins the
// explicit dialog integration for a three-level property hierarchy where every
// level redeclares the property. Choosing "Rename this method only" must ask
// exactly one window/showMessageRequest per invocation and produce the same
// single-declaration edit set as the nil-context single fallback, at every
// level's declaration, own usage, and typed call site.
func TestSingleDialogPropertyExplicitSingleChoiceMatchesNilMode(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	gSrc := `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function read(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g): void {
    $p->value = 1;
    $c->value = 1;
    $g->value = 1;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Declarations are indexed first so typed call sites resolve.
	indexFiles(t, idx, pPath, cPath, gPath, callerPath)

	fixturePaths := []string{pPath, cPath, gPath, callerPath}

	atToken := func(content, marker string, nth, offset int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		pos.Character += uint32(offset) //nolint:gosec // test fixture positions
		return pos
	}

	editString := func(path string, start protocol.Position, tokenLen int, newText string) string {
		t.Helper()
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			start.Line, start.Character,
			start.Line, start.Character+uint32(tokenLen), //nolint:gosec // test fixture positions
			newText)
	}

	normalize := func(edit *protocol.WorkspaceEdit) []string {
		t.Helper()
		byFile := collectRenameEdits(t, edit)
		known := make(map[string]bool, len(fixturePaths))
		for _, path := range fixturePaths {
			known[filepath.Clean(path)] = true
		}
		out := make([]string, 0)
		for path, edits := range byFile {
			if !known[filepath.Clean(path)] {
				t.Fatalf("rename produced edits for unexpected file %s: %+v", path, edits)
			}
			for _, e := range edits {
				out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
					filepath.Base(path),
					e.Range.Start.Line, e.Range.Start.Character,
					e.Range.End.Line, e.Range.End.Character,
					e.NewText))
			}
		}
		sort.Strings(out)
		return out
	}

	equalStrings := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	declEdit := func(path, src string) string {
		t.Helper()
		return editString(path, positionOf(t, src, "$value", 1), len("$value"), "$renamed")
	}
	usageEdit := func(path, src, marker string, nth, offset int) string {
		t.Helper()
		return editString(path, atToken(src, marker, nth, offset), len("value"), "renamed")
	}

	wantByOwner := map[string][]string{
		"P": {
			declEdit(pPath, pSrc),
			usageEdit(pPath, pSrc, "$this->value", 1, len("$this->")),
			usageEdit(callerPath, callerSrc, "$p->value", 1, len("$p->")),
		},
		"C": {
			declEdit(cPath, cSrc),
			usageEdit(cPath, cSrc, "$this->value", 1, len("$this->")),
			usageEdit(callerPath, callerSrc, "$c->value", 1, len("$c->")),
		},
		"G": {
			declEdit(gPath, gSrc),
			usageEdit(gPath, gSrc, "$this->value", 1, len("$this->")),
			usageEdit(callerPath, callerSrc, "$g->value", 1, len("$g->")),
		},
	}
	ownerPaths := map[string]string{
		"P": pPath,
		"C": cPath,
		"G": gPath,
	}
	allOwners := []string{"P", "C", "G"}
	callerExprByOwner := map[string]string{
		"P": "$p->value",
		"C": "$c->value",
		"G": "$g->value",
	}
	sort.Strings(wantByOwner["P"])
	sort.Strings(wantByOwner["C"])
	sort.Strings(wantByOwner["G"])

	type singleDialogInvocation struct {
		name     string
		path     string
		pos      protocol.Position
		selected string
	}
	invocations := []singleDialogInvocation{
		{name: "P declaration", path: pPath, pos: atToken(pSrc, "$value", 1, 1), selected: "P"},
		{name: "P $this->value", path: pPath, pos: atToken(pSrc, "$this->value", 1, len("$this->")), selected: "P"},
		{name: "Caller $p->value", path: callerPath, pos: atToken(callerSrc, "$p->value", 1, len("$p->")), selected: "P"},
		{name: "C declaration", path: cPath, pos: atToken(cSrc, "$value", 1, 1), selected: "C"},
		{name: "C $this->value", path: cPath, pos: atToken(cSrc, "$this->value", 1, len("$this->")), selected: "C"},
		{name: "Caller $c->value", path: callerPath, pos: atToken(callerSrc, "$c->value", 1, len("$c->")), selected: "C"},
		{name: "G declaration", path: gPath, pos: atToken(gSrc, "$value", 1, 1), selected: "G"},
		{name: "G $this->value", path: gPath, pos: atToken(gSrc, "$this->value", 1, len("$this->")), selected: "G"},
		{name: "Caller $g->value", path: callerPath, pos: atToken(callerSrc, "$g->value", 1, len("$g->")), selected: "G"},
	}

	renameParams := func(inv singleDialogInvocation) *protocol.RenameParams {
		return &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
				Position:     inv.pos,
			},
			NewName: "renamed",
		}
	}

	wantDialogActions := []protocol.MessageActionItem{
		{Title: "Rename this method only"},
		{Title: "Rename method and all overrides"},
	}

	var storedSingleEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		t.Run(inv.name, func(t *testing.T) {
			calls := 0
			var requestMethod string
			var requestParams any
			dialogCtx := &glsp.Context{Call: func(method string, params any, result any) {
				calls++
				requestMethod = method
				requestParams = params
				if pointer, ok := result.(**protocol.MessageActionItem); ok {
					*pointer = &protocol.MessageActionItem{Title: "Rename this method only"}
				}
			}}

			explicitEdit, err := ts.HandleRename(dialogCtx, renameParams(inv))
			if err != nil {
				t.Fatalf("explicit dialog HandleRename failed: %v", err)
			}
			if explicitEdit == nil {
				t.Fatal("explicit dialog HandleRename returned nil edit")
			}
			if calls != 1 {
				t.Fatalf("explicit single-choice rename requested %d dialog call(s), want exactly 1", calls)
			}
			if requestMethod != string(protocol.ServerWindowShowMessageRequest) {
				t.Fatalf("dialog method = %q, want %q", requestMethod, protocol.ServerWindowShowMessageRequest)
			}
			params, ok := requestParams.(protocol.ShowMessageRequestParams)
			if !ok {
				t.Fatalf("dialog params type = %T, want protocol.ShowMessageRequestParams", requestParams)
			}
			if params.Type != protocol.MessageTypeInfo {
				t.Fatalf("dialog message type = %v, want %v", params.Type, protocol.MessageTypeInfo)
			}
			if len(params.Actions) != len(wantDialogActions) {
				t.Fatalf("dialog actions = %+v, want %+v", params.Actions, wantDialogActions)
			}
			for i, wantAction := range wantDialogActions {
				if params.Actions[i].Title != wantAction.Title {
					t.Fatalf("dialog action[%d] = %q, want %q", i, params.Actions[i].Title, wantAction.Title)
				}
			}

			nilEdit, err := ts.HandleRename(nil, renameParams(inv))
			if err != nil {
				t.Fatalf("nil-context HandleRename failed: %v", err)
			}
			if nilEdit == nil {
				t.Fatal("nil-context HandleRename returned nil edit")
			}

			explicitNormalized := normalize(explicitEdit)
			nilNormalized := normalize(nilEdit)
			if !equalStrings(explicitNormalized, nilNormalized) {
				t.Fatalf("explicit single-choice edit set differs from nil-context single mode.\ndialog: %v\nnil:    %v",
					explicitNormalized, nilNormalized)
			}
			if want := wantByOwner[inv.selected]; !equalStrings(explicitNormalized, want) {
				t.Fatalf("edit set differs from exact %s-only single-declaration expectation.\nwant: %v\ngot:  %v",
					inv.selected, want, explicitNormalized)
			}

			byFile := collectRenameEdits(t, explicitEdit)
			for _, owner := range allOwners {
				path := ownerPaths[owner]
				if owner == inv.selected {
					if got := len(byFile[path]); got != 2 {
						t.Fatalf("selected %s edits = %d, want declaration and own usage: %+v",
							owner, got, byFile[path])
					}
					continue
				}
				if edits := byFile[path]; len(edits) != 0 {
					t.Fatalf("unselected %s file must remain untouched, got %+v", owner, edits)
				}
			}

			callerEdits := byFile[callerPath]
			if len(callerEdits) != 1 {
				t.Fatalf("Caller edits = %d, want exactly one typed call-site edit: %+v", len(callerEdits), callerEdits)
			}
			selectedCallerExpr := callerExprByOwner[inv.selected]
			wantCallerPos := atToken(callerSrc, selectedCallerExpr, 1, len(selectedCallerExpr)-len("value"))
			wantCallerRange := protocol.Range{
				Start: wantCallerPos,
				End: protocol.Position{
					Line:      wantCallerPos.Line,
					Character: wantCallerPos.Character + uint32(len("value")), //nolint:gosec // test fixture positions
				},
			}
			if callerEdits[0].Range != wantCallerRange {
				t.Fatalf("Caller edit range = %+v, want %+v targeting %s",
					callerEdits[0].Range, wantCallerRange, callerExprByOwner[inv.selected])
			}
			if callerEdits[0].NewText != "renamed" {
				t.Fatalf("Caller edit newText = %q, want %q", callerEdits[0].NewText, "renamed")
			}

			if storedSingleEdit == nil && inv.selected == "C" && inv.name == "Caller $c->value" {
				storedSingleEdit = explicitEdit
			}
		})
	}

	if storedSingleEdit == nil {
		t.Fatal("expected to capture the C-selected single-rename edit")
	}

	applyWorkspaceEditOnDisk(t, storedSingleEdit)

	wantC := `<?php
namespace App;
class C extends P {
    public int $renamed = 0;
    public function read(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(P $p, C $c, G $g): void {
    $p->value = 1;
    $c->renamed = 1;
    $g->value = 1;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"P.php", pPath, pSrc},
		{"C.php", cPath, wantC},
		{"G.php", gPath, gSrc},
		{"Caller.php", callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Fatalf("unexpected %s after C-selected explicit single rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}
}
