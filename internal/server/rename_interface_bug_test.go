package server

import (
	"os"
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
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
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(interfacePath)},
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
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(interfacePath)},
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

	// Verify the file was renamed and content updated
	newInterfacePath := filepath.Join(tmp, "NewInterfaceName.php")
	contentBytes, err := os.ReadFile(newInterfacePath)
	if err != nil {
		t.Fatalf("Failed to read renamed file: %v", err)
	}
	content = string(contentBytes)

	// Verify old file no longer exists
	if _, err := os.Stat(interfacePath); !os.IsNotExist(err) {
		t.Fatalf("Old interface file should have been renamed but still exists")
	}

	updatedStr := content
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

func TestWorkspaceEditOperationOrder(t *testing.T) {
	tmp := t.TempDir()
	ts := newTestServerForRoot(t, tmp)

	// Create a test interface file
	interfacePath := filepath.Join(tmp, "OldInterfaceName.php")
	interfaceContent := `<?php

interface OldInterfaceName
{
    public function test();
}
`
	writeFile(t, interfacePath, interfaceContent)

	// Index the file
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, interfacePath)

	// Test rename operation
	renameParams := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(interfacePath)},
			Position:     protocol.Position{Line: 2, Character: 10},
		},
		NewName: "NewInterfaceName",
	}

	edit, err := ts.HandleRename(nil, renameParams)
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}

	if edit == nil {
		t.Fatalf("expected workspace edit, got nil")
	}

	// Check that we have both TextDocumentEdit and RenameFile operations
	var textEditCount, renameFileCount int
	var textEditIndex, renameFileIndex int

	for i, dc := range edit.DocumentChanges {
		switch dc.(type) {
		case protocol.TextDocumentEdit:
			textEditCount++
			if textEditCount == 1 {
				textEditIndex = i
			}
		case protocol.RenameFile:
			renameFileCount++
			if renameFileCount == 1 {
				renameFileIndex = i
			}
		}
	}

	// We should have at least one TextDocumentEdit and one RenameFile
	if textEditCount == 0 {
		t.Fatalf("expected at least one TextDocumentEdit operation, got %d", textEditCount)
	}

	if renameFileCount == 0 {
		t.Fatalf("expected at least one RenameFile operation, got %d", renameFileCount)
	}

	// TextDocumentEdit operations should come before RenameFile operations
	if textEditIndex > renameFileIndex {
		t.Fatalf("TextDocumentEdit should come before RenameFile: textEditIndex=%d, renameFileIndex=%d",
			textEditIndex, renameFileIndex)
	}

	t.Logf("✅ Operation order test passed: %d TextDocumentEdit operations, %d RenameFile operations",
		textEditCount, renameFileCount)
}
