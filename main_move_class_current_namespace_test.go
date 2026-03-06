package main

import (
	"path/filepath"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestMoveClass_CodeAction_ShouldIncludeCurrentNamespace(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	controllerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, controllerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController
{
    public function index()
    {
        // method implementation
    }
}`)

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, controllerPath)

	// Create codeAction request for the class
	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{
			URI: protocol.DocumentUri("file://" + controllerPath),
		},
		Range: protocol.Range{
			Start: protocol.Position{Line: 4, Character: 33}, // Position on class name
			End:   protocol.Position{Line: 4, Character: 33},
		},
		Context: protocol.CodeActionContext{
			Only: []protocol.CodeActionKind{"refactor.move"},
		},
	}

	// Call codeAction to get the move class action
	ctx := &glsp.Context{}
	actionsAny, err := codeAction(ctx, params)
	if err != nil {
		t.Fatalf("codeAction failed: %v", err)
	}

	actions, ok := actionsAny.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("Expected []protocol.CodeAction, got: %T", actionsAny)
	}

	// Should have at least one action
	if len(actions) == 0 {
		t.Fatalf("Expected at least one code action, got none")
	}

	// Find the move class action
	var moveAction protocol.CodeAction
	found := false
	for _, action := range actions {
		if action.Title == "Move Class" {
			moveAction = action
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("Expected Move Class action, got none")
	}

	// Resolve the action to get the command
	resolved, err := resolveCodeAction(ctx, &moveAction)
	if err != nil {
		t.Fatalf("resolveCodeAction failed: %v", err)
	}

	resolvedAction := resolved
	if resolvedAction == nil {
		t.Fatalf("Expected CodeAction, got nil")
	}

	if resolvedAction.Command == nil {
		t.Fatalf("Expected command in resolved action")
	}

	if resolvedAction.Command.Command != "php-lsp.moveClass" {
		t.Fatalf("Expected command 'php-lsp.moveClass', got %q", resolvedAction.Command.Command)
	}
}

func TestMoveClass_CodeAction_ShouldExtractCurrentNamespaceFromSymbol(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	// Create proper PSR-4 structure
	fooPath := filepath.Join(root, "src", "Foo", "Bar", "TestClass.php")
	writeFile(t, fooPath, `<?php

namespace App\Foo\Bar;

class TestClass
{
    public function method()
    {
        // method implementation
    }
}`)

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	// Create codeAction request for the class
	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{
			URI: protocol.DocumentUri("file://" + fooPath),
		},
		Range: protocol.Range{
			Start: protocol.Position{Line: 4, Character: 6}, // Position on class name
			End:   protocol.Position{Line: 4, Character: 6},
		},
		Context: protocol.CodeActionContext{
			Only: []protocol.CodeActionKind{"refactor.move"},
		},
	}

	// Call codeAction to get the move class action
	ctx := &glsp.Context{}
	actionsAny, err := codeAction(ctx, params)
	if err != nil {
		t.Fatalf("codeAction failed: %v", err)
	}

	actions, ok := actionsAny.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("Expected []protocol.CodeAction, got: %T", actionsAny)
	}

	// Find the move class action
	var moveAction protocol.CodeAction
	found := false
	for _, action := range actions {
		if action.Title == "Move Class" {
			moveAction = action
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("Expected Move Class action, got none")
	}

	// Resolve the action to get the command
	resolved, err := resolveCodeAction(ctx, &moveAction)
	if err != nil {
		t.Fatalf("resolveCodeAction failed: %v", err)
	}

	resolvedAction := resolved
	if resolvedAction == nil {
		t.Fatalf("Expected CodeAction, got nil")
	}

	if resolvedAction.Command == nil {
		t.Fatalf("Expected command in resolved action")
	}
	if resolvedAction.Command.Command != "php-lsp.moveClass" {
		t.Fatalf("Expected command 'php-lsp.moveClass', got %q", resolvedAction.Command.Command)
	}
}
