package main

import (
	"os"
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/indexer"
)

func TestMoveClassCodeAction_PSR4ValidationUsesOldPathAfterMove(t *testing.T) {
	tempDir := t.TempDir()

	err := os.MkdirAll(filepath.Join(tempDir, "src", "Presentation", "ApiExternal", "v3", "Property"), 0755)
	if err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	composerContent := `{
    "autoload": {
        "psr-4": {
            "RealForce\\CRM\\": "src/"
        }
    }
}`
	err = os.WriteFile(filepath.Join(tempDir, "composer.json"), []byte(composerContent), 0644)
	if err != nil {
		t.Fatalf("composer.json: %v", err)
	}

	oldPath := filepath.Join(tempDir, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	newPath := filepath.Join(tempDir, "src", "Presentation", "ApiExternal", "v3", "Property", "PropertyController.php")

	content := `<?php
namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController {
}
`

	err = os.WriteFile(newPath, []byte(content), 0644)
	if err != nil {
		t.Fatalf("write new file: %v", err)
	}

	workspaceRoot = tempDir

	cfg := indexer.IndexerConfig{
		RootPath:          tempDir,
		DBPath:            filepath.Join(tempDir, "test.db"),
		FileContentReader: getFileContent,
	}
	testIndexer, err := indexer.NewIndexer(cfg)
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	defer testIndexer.Stop()

	err = testIndexer.ReindexFile(newPath)
	if err != nil {
		t.Fatalf("ReindexFile: %v", err)
	}
	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}

	indexerInstance = testIndexer

	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + newPath)},
		Range:        protocol.Range{Start: protocol.Position{Line: 0, Character: 0}, End: protocol.Position{Line: 0, Character: 0}},
		Context:      protocol.CodeActionContext{},
	}

	out, err := codeAction(nil, params)
	if err != nil {
		t.Fatalf("codeAction: %v", err)
	}
	actions, ok := out.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("unexpected type: %T", out)
	}

	if len(actions) == 0 {
		t.Fatalf("expected Move Class action even if file is already moved; oldPath=%s newPath=%s", oldPath, newPath)
	}
}
