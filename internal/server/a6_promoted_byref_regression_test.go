package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func a6PropertyPosition(t *testing.T, src, marker, token string) protocol.Position {
	t.Helper()
	pos := positionOf(t, src, marker, 1)
	idx := strings.Index(marker, token)
	if idx < 0 {
		t.Fatalf("token %q not found in marker %q", token, marker)
	}
	pos.Character += uint32(idx) //nolint:gosec // deterministic ASCII fixture
	return pos
}

func a6Location(path string, pos protocol.Position, length int) protocol.Location {
	return protocol.Location{URI: util.PathToURI(path), Range: protocol.Range{
		Start: pos,
		End:   protocol.Position{Line: pos.Line, Character: pos.Character + uint32(length)}, //nolint:gosec // fixture token length
	}}
}

func a6RenameEdit(path string, pos protocol.Position, length int, newText string) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%s", filepath.Base(path), pos.Line, pos.Character,
		pos.Line, pos.Character+uint32(length), newText) //nolint:gosec // fixture token length
}

func TestA6PromotedByReferencePropertyReferencesAndRename(t *testing.T) {
	ts := NewTestServer(t)
	boxPath := filepath.Join(ts.tmpDir, "Box.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")
	boxSrc := `<?php
namespace App;
class Box {
    public function __construct(private array &$a) {}
    public function read(): array { return $this->a; }
}
`
	callerSrc := `<?php
namespace App;
function readBox(Box $box): array { return $box->a; }
`
	writeFile(t, boxPath, boxSrc)
	writeFile(t, callerPath, callerSrc)
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, boxPath, callerPath)

	declPos := a6PropertyPosition(t, boxSrc, "private array &$a", "$a")
	methodPos := a6PropertyPosition(t, boxSrc, "$this->a", "a")
	callerPos := a6PropertyPosition(t, callerSrc, "$box->a", "a")
	wantRefs := []protocol.Location{
		a6Location(boxPath, methodPos, 1),
		a6Location(callerPath, callerPos, 1),
	}

	for _, tc := range []struct {
		name string
		path string
		pos  protocol.Position
	}{
		{"declaration", boxPath, declPos},
		{"method usage", boxPath, methodPos},
		{"caller usage", callerPath, callerPos},
	} {
		got, err := ts.HandleReferences(nil, &protocol.ReferenceParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tc.path)},
				Position:     tc.pos,
			},
			Context: protocol.ReferenceContext{IncludeDeclaration: false},
		})
		if err != nil {
			t.Errorf("HandleReferences from %s failed: %v", tc.name, err)
		}
		if len(got) != len(wantRefs) {
			t.Errorf("HandleReferences from %s returned %d locations, want %d: %#v", tc.name, len(got), len(wantRefs), got)
		}
		gotKeys := make([]string, 0, len(got))
		wantKeys := make([]string, 0, len(wantRefs))
		for _, loc := range got {
			gotKeys = append(gotKeys, fmt.Sprintf("%s:%d:%d-%d:%d", loc.URI, loc.Range.Start.Line, loc.Range.Start.Character, loc.Range.End.Line, loc.Range.End.Character))
		}
		for _, loc := range wantRefs {
			wantKeys = append(wantKeys, fmt.Sprintf("%s:%d:%d-%d:%d", loc.URI, loc.Range.Start.Line, loc.Range.Start.Character, loc.Range.End.Line, loc.Range.End.Character))
		}
		sort.Strings(gotKeys)
		sort.Strings(wantKeys)
		if fmt.Sprint(gotKeys) != fmt.Sprint(wantKeys) {
			t.Errorf("HandleReferences from %s = %v, want %v", tc.name, gotKeys, wantKeys)
		}
	}

	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(boxPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Errorf("HandleRename from declaration failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)
	var got []string
	for path, edits := range byFile {
		for _, e := range edits {
			got = append(got, a6RenameEdit(path, e.Range.Start, int(e.Range.End.Character-e.Range.Start.Character), e.NewText))
		}
	}
	sort.Strings(got)
	want := []string{
		a6RenameEdit(boxPath, declPos, 2, "$renamed"),
		a6RenameEdit(boxPath, methodPos, 1, "renamed"),
		a6RenameEdit(callerPath, callerPos, 1, "renamed"),
	}
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("HandleRename edits = %v, want %v", got, want)
	}
}
