package server

import (
	"os"
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

// TestRenameInterfaceBug reproduces the bug where interface rename doesn't work
// because the tree-sitter query only captures the name, not the full interface declaration
func TestRenameInterfaceBug(t *testing.T) {
	ts := NewTestServer(t)
	tmp := ts.TmpDir()

	// Create a test interface file
	content := `<?php

declare(strict_types=1);

namespace Test\Namespace;

interface OldInterfaceName
{
    public function test(): void;
}
`

	interfacePath := filepath.Join(tmp, "OldInterfaceName.php")
	if err := os.WriteFile(interfacePath, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to write interface file: %v", err)
	}

	// Index the file
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, interfacePath)

	// Test prepare rename
	params := &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + interfacePath)},
			Position:     protocol.Position{Line: 6, Character: 10}, // On "OldInterfaceName"
		},
	}

	result, err := ts.HandlePrepareRename(nil, params)
	if err != nil {
		t.Fatalf("PrepareRename failed: %v", err)
	}

	if result == nil {
		t.Fatal("PrepareRename returned nil")
	}

	// Check if the range is correct
	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("PrepareRename result is not a map")
	}

	rng, ok := resultMap["range"].(protocol.Range)
	if !ok {
		t.Fatal("Range not found in prepare rename result")
	}

	// The bug: range should cover the entire interface name, not just part of it
	if rng.Start.Line != 6 || rng.Start.Character != 10 {
		t.Errorf("Expected range start at line 6, character 10, got line %d, character %d",
			rng.Start.Line, rng.Start.Character)
	}

	if rng.End.Line != 6 || rng.End.Character != 26 {
		t.Errorf("Expected range end at line 6, character 26, got line %d, character %d",
			rng.End.Line, rng.End.Character)
	}

	// Test actual rename
	renameParams := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: protocol.DocumentUri("file://" + interfacePath)},
			Position:     protocol.Position{Line: 6, Character: 10},
		},
		NewName: "NewInterfaceName",
	}

	wsEdit, err := ts.HandleRename(nil, renameParams)
	if err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	if wsEdit == nil {
		t.Fatal("Rename returned nil workspace edit")
	}

	// Apply the workspace edit
	applyWorkspaceEditOnDisk(t, wsEdit)

	// Check if the file was renamed correctly
	updatedContent, err := os.ReadFile(interfacePath)
	if err != nil {
		t.Fatalf("Failed to read updated file: %v", err)
	}

	updatedStr := string(updatedContent)
	if !contains(updatedStr, "interface NewInterfaceName") {
		t.Errorf("Interface was not renamed. Expected 'interface NewInterfaceName', got:\n%s", updatedStr)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr ||
		(len(s) > len(substr) &&
			(s[:len(substr)] == substr ||
				s[len(s)-len(substr):] == substr ||
				findSubstring(s, substr))))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
