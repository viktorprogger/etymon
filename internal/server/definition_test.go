package server

import (
	"path/filepath"
	"testing"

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
