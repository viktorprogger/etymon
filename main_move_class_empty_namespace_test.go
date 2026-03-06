package main

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestMoveClass_Positive_EmptyNamespace_ShouldPromptForInput(t *testing.T) {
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

	// Try to move class with empty namespace - this should return error
	params := &protocol.ExecuteCommandParams{
		Command:   moveClassCommand,
		Arguments: []any{"file://" + controllerPath, float64(4), float64(33), ""}, // Empty namespace
	}

	result, err := executeMoveClassCommand(params)

	// Should return error indicating user input is required
	if err == nil {
		t.Fatalf("Expected error for empty namespace, got nil")
	}

	expectedError := "move class requires a target namespace. Please provide a namespace for class PropertyController"
	if err.Error() != expectedError {
		t.Fatalf("Expected error %q, got %q", expectedError, err.Error())
	}

	// Should not return any result
	if result != nil {
		t.Fatalf("Expected nil result for empty namespace, got: %v", result)
	}
}

func TestMoveClass_Positive_EmptyNamespace_CannotMoveWithoutInput(t *testing.T) {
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

	// Try to move class with empty namespace - should fail gracefully
	params := &protocol.ExecuteCommandParams{
		Command:   moveClassCommand,
		Arguments: []any{"file://" + controllerPath, float64(4), float64(33), ""}, // Empty namespace
	}

	result, err := executeMoveClassCommand(params)

	// Should return error for empty namespace
	if err == nil {
		t.Fatalf("Expected error for empty namespace, got nil")
	}

	// Should return nil result when there's an error
	if result != nil {
		t.Fatalf("Expected nil result for empty namespace error, got: %v", result)
	}
}
