package server

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// Navigation must not answer with the nearest declaration when the position is
// on an unresolved token: that is how go-to-definition ended up jumping to the
// method that owns the code.
func TestHandleDefinitionDoesNotGuessNearestSymbol(t *testing.T) {
	ts := NewTestServer(t)
	idx := startServerIndexer(t, ts)

	targetPath := filepath.Join(ts.tmpDir, "Target.php")
	writeFile(t, targetPath, `<?php
namespace App;
class Target {
    public function run(): void {}
}
`)

	callerSrc := `<?php
namespace App;
function f(Target $t): void {
    $t->missingMethod();
    $t->run();
}
`
	callerPath := filepath.Join(ts.tmpDir, "caller.php")
	writeFile(t, callerPath, callerSrc)
	indexFiles(t, idx, targetPath, callerPath)

	definitionAt := func(needle string) any {
		t.Helper()
		res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(callerPath)},
				Position:     positionOf(t, callerSrc, needle, 1),
			},
		})
		if err != nil {
			t.Fatalf("HandleDefinition(%s) error: %v", needle, err)
		}
		return res
	}

	if got := definitionAt("missingMethod"); got != nil {
		t.Fatalf("definition on an unresolved member = %+v, want nil", got)
	}
	if got := definitionAt("run"); got == nil {
		t.Fatal("definition on a resolved member returned nil")
	}
}

// Positions crossing the LSP boundary are UTF-16 columns, not byte columns:
// both the incoming cursor and the returned location must be encoded so.
func TestHandleDefinitionPositionsUseUTF16(t *testing.T) {
	ts := NewTestServer(t)
	idx := startServerIndexer(t, ts)

	targetSrc := `<?php
namespace App;
class Target { /* 日本語 */ public function run(): void {} }
`
	targetPath := filepath.Join(ts.tmpDir, "Target.php")
	writeFile(t, targetPath, targetSrc)

	callerSrc := `<?php
namespace App;
function f(Target $t): void {
    $s = "日本語"; $t->run();
}
`
	callerPath := filepath.Join(ts.tmpDir, "caller.php")
	writeFile(t, callerPath, callerSrc)
	indexFiles(t, idx, targetPath, callerPath)

	callerLines := strings.Split(callerSrc, "\n")
	callerLine := 3
	callerPrefix := callerLines[callerLine][:strings.Index(callerLines[callerLine], "run")]
	// The fixture is BMP-only, so rune count equals UTF-16 code units.
	callerCol := utf8.RuneCountInString(callerPrefix)

	res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(callerPath)},
			Position:     protocol.Position{Line: uint32(callerLine), Character: uint32(callerCol)},
		},
	})
	if err != nil {
		t.Fatalf("HandleDefinition error: %v", err)
	}
	loc, ok := res.(protocol.Location)
	if !ok {
		t.Fatalf("HandleDefinition = %#v, want a location", res)
	}

	targetLines := strings.Split(targetSrc, "\n")
	targetLine := 2
	targetPrefix := targetLines[targetLine][:strings.Index(targetLines[targetLine], "run")]
	wantCol := utf8.RuneCountInString(targetPrefix)
	if loc.Range.Start.Line != uint32(targetLine) || loc.Range.Start.Character != uint32(wantCol) {
		t.Fatalf("definition range starts at %d:%d, want %d:%d (byte column would be %d)",
			loc.Range.Start.Line, loc.Range.Start.Character, targetLine, wantCol,
			strings.Index(targetLines[targetLine], "run"))
	}
}
