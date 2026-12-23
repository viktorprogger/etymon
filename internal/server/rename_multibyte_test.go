package server

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// multibyteTokenPosition returns the UTF-16 LSP position of the nth occurrence
// of needle, the token's byte offset, and its byte column. The fixture is
// expected to contain multi-byte content before the token on the same line, so
// the byte and UTF-16 columns differ.
func multibyteTokenPosition(t *testing.T, content, needle string, nth int) (protocol.Position, int, int) {
	t.Helper()
	idx := -1
	for i := 0; i < nth; i++ {
		next := strings.Index(content[idx+1:], needle)
		if next < 0 {
			t.Fatalf("%q occurrence %d not found", needle, nth)
		}
		idx += 1 + next
	}
	lineStart := strings.LastIndex(content[:idx], "\n") + 1
	line := strings.Count(content[:idx], "\n")
	byteCol := idx - lineStart
	lspCol := utf8.RuneCountInString(content[lineStart:idx])                              // BMP fixture: runes == UTF-16 units
	return protocol.Position{Line: uint32(line), Character: uint32(lspCol)}, idx, byteCol //nolint:gosec // test fixture positions
}

// assertUTF16Position pins that LSP positions are UTF-16 columns: the client
// position round-trips to the token offset, while the byte column differs on
// lines with multi-byte content before the token.
func assertUTF16Position(t *testing.T, content []byte, pos protocol.Position, byteCol, tokenOffset int) {
	t.Helper()
	if int(pos.Character) == byteCol {
		t.Fatalf("fixture must place multi-byte content before the token: UTF-16 col %d == byte col %d", pos.Character, byteCol)
	}
	if got := util.LSPToOffset(content, int(pos.Line), int(pos.Character)); got != tokenOffset {
		t.Fatalf("LSPToOffset(%d:%d) = %d, want token offset %d", pos.Line, pos.Character, got, tokenOffset)
	}
	if got := util.PointToOffset(content, int(pos.Line), byteCol); got != tokenOffset {
		t.Fatalf("PointToOffset(byte column %d) = %d, want token offset %d", byteCol, got, tokenOffset)
	}
	line, col := util.OffsetToLSP(content, tokenOffset)
	if line != int(pos.Line) || col != int(pos.Character) {
		t.Fatalf("OffsetToLSP(%d) = %d:%d, want %d:%d", tokenOffset, line, col, pos.Line, pos.Character)
	}
}

// editOffset converts an LSP edit range back to byte offsets.
func editOffset(t *testing.T, content []byte, e protocol.TextEdit) (int, int) {
	t.Helper()
	start := util.LSPToOffset(content, int(e.Range.Start.Line), int(e.Range.Start.Character))
	end := util.LSPToOffset(content, int(e.Range.End.Line), int(e.Range.End.Character))
	if start < 0 || end < 0 || start > end {
		t.Fatalf("invalid edit range %+v", e.Range)
	}
	return start, end
}

func TestRenamePositionsUseUTF16WithMultibytePrefix(t *testing.T) {
	t.Run("variable rename", func(t *testing.T) {
		ts := NewTestServer(t)
		path := filepath.Join(ts.tmpDir, "v.php")
		src := `<?php
function f() {
    $s = "日本語"; $value = 1;
    echo $value;
}
`
		writeFile(t, path, src)
		content := []byte(src)
		pos, tokenOffset, byteCol := multibyteTokenPosition(t, src, "$value", 1)
		assertUTF16Position(t, content, pos, byteCol, tokenOffset)

		edit, err := ts.HandleRename(nil, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
				Position:     pos,
			},
			NewName: "$renamed",
		})
		if err != nil {
			t.Fatalf("HandleRename failed: %v", err)
		}
		edits := collectRenameEdits(t, edit)[path]
		if len(edits) != 2 {
			t.Fatalf("expected declaration and use renamed, got %+v", edits)
		}
		wantStarts := map[int]bool{
			tokenOffset:                      true,
			strings.LastIndex(src, "$value"): true,
		}
		for _, e := range edits {
			if e.NewText != "$renamed" {
				t.Errorf("unexpected replacement %q", e.NewText)
			}
			start, end := editOffset(t, content, e)
			if !wantStarts[start] {
				t.Errorf("edit starts at %d, want one of %v (range %+v)", start, wantStarts, e.Range)
			}
			if got := string(content[start:end]); got != "$value" {
				t.Errorf("edit range covers %q, want %q", got, "$value")
			}
		}
	})

	t.Run("member rename", func(t *testing.T) {
		ts := NewTestServer(t)
		path := filepath.Join(ts.tmpDir, "P.php")
		src := `<?php
namespace App;
class P {
    public string $label = "日本語"; public int $value = 0;
    public function run(): void {
        echo $this->value;
    }
}
`
		writeFile(t, path, src)
		content := []byte(src)
		pos, tokenOffset, byteCol := multibyteTokenPosition(t, src, "$value", 1)
		assertUTF16Position(t, content, pos, byteCol, tokenOffset)

		idx := ts.InitIndexer()
		if err := idx.Start(); err != nil {
			t.Fatalf("failed to start indexer: %v", err)
		}
		idx.WaitForReady()
		t.Cleanup(func() { idx.Stop() })

		edit, err := ts.HandleRename(nil, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
				Position:     pos,
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("HandleRename failed: %v", err)
		}
		edits := collectRenameEdits(t, edit)[path]
		if len(edits) != 2 {
			t.Fatalf("expected property declaration and $this usage renamed, got %+v", edits)
		}

		usageValueOffset := strings.LastIndex(src, "value")
		var sawDeclaration, sawUsage bool
		for _, e := range edits {
			start, end := editOffset(t, content, e)
			switch e.NewText {
			case "$renamed":
				sawDeclaration = true
				if start != tokenOffset || string(content[start:end]) != "$value" {
					t.Errorf("declaration edit = [%d:%d] %q, want [%d:%d] %q",
						start, end, content[start:end], tokenOffset, tokenOffset+len("$value"), "$value")
				}
			case "renamed":
				sawUsage = true
				if start != usageValueOffset || string(content[start:end]) != "value" {
					t.Errorf("usage edit = [%d:%d] %q, want [%d:%d] %q",
						start, end, content[start:end], usageValueOffset, usageValueOffset+len("value"), "value")
				}
			default:
				t.Errorf("unexpected replacement %q", e.NewText)
			}
		}
		if !sawDeclaration || !sawUsage {
			t.Errorf("missing declaration or usage edit: %+v", edits)
		}
	})
}
