package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestFileRename_PSR4_SingleClass_UpdatesClassNameAndReferences(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction test(Foo $f) { return new Foo(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + fooPath),
				NewURI: protocol.DocumentUri("file://" + barPath),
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

	barContent, err := os.ReadFile(barPath)
	if err != nil {
		t.Fatalf("failed to read Bar.php: %v", err)
	}

	if !strings.Contains(string(barContent), "class Bar") {
		t.Errorf("expected class name to be Bar, got: %s", string(barContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Bar") {
		t.Errorf("expected use statement to be updated to Bar, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "function test(Bar $f)") {
		t.Errorf("expected parameter type to be Bar, got: %s", string(usageContent))
	}
}

func TestFileRename_NonPSR4_NoChanges(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	legacyPath := filepath.Join(root, "legacy", "user.php")
	writeFile(t, legacyPath, "<?php\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, legacyPath)

	newPath := filepath.Join(root, "legacy", "customer.php")

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + legacyPath),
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

func TestFileRename_MultipleNamespaces_Skipped(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	multiPath := filepath.Join(root, "src", "Multi.php")
	writeFile(t, multiPath, "<?php\nnamespace App { class Foo {} }\nnamespace App\\Other { class Bar {} }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, multiPath)

	newPath := filepath.Join(root, "src", "MultiNew.php")

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + multiPath),
				NewURI: protocol.DocumentUri("file://" + newPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for multi-namespace file, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFileRename_WithAliasedImports_PreservesAlias(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo as F;\nfunction test(F $f) { return new F(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + fooPath),
				NewURI: protocol.DocumentUri("file://" + barPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Bar as F") {
		t.Errorf("expected aliased import to be updated, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "function test(F $f)") {
		t.Errorf("expected alias usage to be preserved, got: %s", string(usageContent))
	}
}

func TestFileRename_WithGroupUse_UpdatesGroupUse(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Models", "Foo.php")
	barPath := filepath.Join(root, "src", "Models", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App\\Models;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\{Foo};\nfunction test(Foo $f) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + fooPath),
				NewURI: protocol.DocumentUri("file://" + barPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Models\\{Bar}") {
		t.Errorf("expected group use to be updated, got: %s", string(usageContent))
	}
}

func TestFileRename_WithPHPDocReferences_UpdatesPHPDoc(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @var Foo */\n$x = null;\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + fooPath),
				NewURI: protocol.DocumentUri("file://" + barPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "@var Bar") {
		t.Errorf("expected PHPDoc to be updated, got: %s", string(usageContent))
	}
}

func TestFileRename_CaseOnlyChange_HandlesCorrectly(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	FOOPath := filepath.Join(root, "src", "FOO.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + fooPath),
				NewURI: protocol.DocumentUri("file://" + FOOPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

		content, err := os.ReadFile(FOOPath)
		if err != nil {
			t.Fatalf("failed to read FOO.php: %v", err)
		}

		if !strings.Contains(string(content), "class FOO") {
			t.Errorf("expected class name to be FOO, got: %s", string(content))
		}
	}
}
