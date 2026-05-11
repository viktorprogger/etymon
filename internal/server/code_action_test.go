package server

import (
	"os"
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestMoveClassCodeAction_PSR4ValidationUsesOldPathAfterMove(t *testing.T) {
	root := t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	composerContent := `{
    "autoload": {
        "psr-4": {
            "RealForce\\CRM\\": "src/"
        }
    }
}`
	writeFile(t, filepath.Join(root, "composer.json"), composerContent)

	// newPath is already in the "moved" location
	newPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property", "PropertyController.php")
	content := `<?php
namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController {
}
`
	writeFile(t, newPath, content)

	ts := newTestServerForRoot(t, root)
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, newPath)

	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(newPath)},
		Range: protocol.Range{
			Start: protocol.Position{Line: 0, Character: 0},
			End:   protocol.Position{Line: 0, Character: 0},
		},
		Context: protocol.CodeActionContext{},
	}

	out, err := ts.HandleCodeAction(nil, params)
	if err != nil {
		t.Fatalf("HandleCodeAction: %v", err)
	}
	actions, ok := out.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("unexpected type: %T", out)
	}

	if len(actions) == 0 {
		t.Fatalf("expected Move Class action even if file is already moved; newPath=%s", newPath)
	}
}
