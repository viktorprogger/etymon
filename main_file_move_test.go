package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestFileMove_DifferentNamespace_UpdatesNamespaceAndReferences(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "Services", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App\\Services") {
		t.Errorf("expected namespace to be App\\Services, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Services\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestFileMove_ToSameNamespaceAsImporter_RemovesRedundantUse(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App;") {
		t.Errorf("expected namespace to be App, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if strings.Contains(string(usageContent), "use App\\User") || strings.Contains(string(usageContent), "use App\\Models\\User") {
		t.Errorf("expected use statement to be removed, got: %s", string(usageContent))
	}
}

func TestFileMove_AcrossPSR4Roots_UpdatesCorrectly(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","Tests\\":"tests/"}}}`)

	oldPath := filepath.Join(root, "src", "User.php")
	newPath := filepath.Join(root, "tests", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace Tests;") {
		t.Errorf("expected namespace to be Tests, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use Tests\\User") {
		t.Errorf("expected use statement to be updated to Tests\\User, got: %s", string(usageContent))
	}
}

func TestFileMove_NonPSR4_Skipped(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "legacy", "user.php")
	newPath := filepath.Join(root, "other", "user.php")

	writeFile(t, oldPath, "<?php\nnamespace App;\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for non-PSR-4 file, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFileMove_WithRename_UpdatesBoth(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "Services", "Customer.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App\\Services") {
		t.Errorf("expected namespace to be App\\Services, got: %s", string(newContent))
	}

	if !strings.Contains(string(newContent), "class Customer") {
		t.Errorf("expected class name to be Customer, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Services\\Customer") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "function test(Customer $u)") {
		t.Errorf("expected parameter type to be Customer, got: %s", string(usageContent))
	}
}
