package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// prepareRename must answer with the token under the cursor in the requested
// document. Returning the resolved declaration's range moves the cursor to the
// declaration, which may live in another file (a trait, a vendor class).
func TestHandlePrepareRenameUsesTokenUnderCursor(t *testing.T) {
	ts := NewTestServer(t)
	idx := startServerIndexer(t, ts)

	declPath := filepath.Join(ts.tmpDir, "Foo.php")
	declSrc := `<?php
namespace App;
class Foo {
    public function target(): void {}
}
`
	writeFile(t, declPath, declSrc)

	callerSrc := `<?php
namespace App;
function f(Foo $foo): void {
    $foo->target();
}
`
	callerPath := filepath.Join(ts.tmpDir, "caller.php")
	writeFile(t, callerPath, callerSrc)
	indexFiles(t, idx, declPath, callerPath)

	tests := []struct {
		name      string
		path      string
		src       string
		wantLine  uint32
		wantStart uint32
		wantEnd   uint32
	}{
		{"usage", callerPath, callerSrc, 3, 10, 16},
		{"declaration", declPath, declSrc, 3, 20, 26},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tt.path)},
					Position:     positionOf(t, tt.src, "target", 1),
				},
			})
			if err != nil {
				t.Fatalf("HandlePrepareRename failed: %v", err)
			}
			m, ok := res.(map[string]any)
			if !ok {
				t.Fatalf("HandlePrepareRename = %#v, want a range map", res)
			}
			r, ok := m["range"].(protocol.Range)
			if !ok {
				t.Fatalf("range = %#v", m["range"])
			}
			if r.Start.Line != tt.wantLine || r.Start.Character != tt.wantStart || r.End.Character != tt.wantEnd {
				t.Fatalf("range = %d:%d-%d:%d, want %d:%d-%d", r.Start.Line, r.Start.Character, r.End.Line, r.End.Character, tt.wantLine, tt.wantStart, tt.wantEnd)
			}
			if got := m["placeholder"]; got != "target" {
				t.Fatalf("placeholder = %v, want the token text %q", got, "target")
			}
		})
	}
}
