package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestPSR4_Validation_Multiple_Dirs(t *testing.T) {
	t.Run("Multiple_Dirs_Same_Prefix", func(t *testing.T) {
		root := t.TempDir()
		composerContent := `{
			"autoload": {
				"psr-4": {
					"App\\": ["src/", "lib/"]
				}
			}
		}`
		writeFile(t, filepath.Join(root, "composer.json"), composerContent)

		fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}

		// File in src/ should be valid
		srcPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, srcPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
		if !fo.ValidatePSR4Compliance(srcPath, "App\\Models\\User") {
			t.Error("Expected PSR-4 validation to pass for src/ file")
		}

		// File in lib/ should also be valid
		libPath := filepath.Join(root, "lib", "Services", "AuthService.php")
		writeFile(t, libPath, "<?php\nnamespace App\\Services;\nclass AuthService {}\n")
		if !fo.ValidatePSR4Compliance(libPath, "App\\Services\\AuthService") {
			t.Error("Expected PSR-4 validation to pass for lib/ file")
		}

		// File in wrong/ should not be valid
		invalidPath := filepath.Join(root, "wrong", "Models", "User.php")
		writeFile(t, invalidPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
		if fo.ValidatePSR4Compliance(invalidPath, "App\\Models\\User") {
			t.Error("Expected PSR-4 validation to return false for wrong path")
		}
	})

	t.Run("Single_Dir_Single_Prefix", func(t *testing.T) {
		root := t.TempDir()
		composerContent := `{
			"autoload": {
				"psr-4": {
					"App\\": "src/"
				}
			}
		}`
		writeFile(t, filepath.Join(root, "composer.json"), composerContent)

		fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}

		// Correct path should pass
		correctPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, correctPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
		if !fo.ValidatePSR4Compliance(correctPath, "App\\Models\\User") {
			t.Error("Expected PSR-4 validation to pass")
		}

		// Wrong path should fail
		wrongPath := filepath.Join(root, "lib", "Models", "User.php")
		writeFile(t, wrongPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
		if fo.ValidatePSR4Compliance(wrongPath, "App\\Models\\User") {
			t.Error("Expected PSR-4 validation to return false for wrong path")
		}
	})
}

func TestParsePSR4Mappings_IncludesAutoloadAndAutoloadDev(t *testing.T) {
	root := t.TempDir()
	composerContent := `{
		"autoload": {
			"psr-4": {
				"App\\": "src/"
			}
		},
		"autoload-dev": {
			"psr-4": {
				"Tests\\": "tests/"
			}
		}
	}`
	writeFile(t, filepath.Join(root, "composer.json"), composerContent)

	fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		t.Fatalf("parsePSR4Mappings failed: %v", err)
	}
	if mappings == nil {
		t.Fatalf("expected mappings, got nil")
	}

	// Should include autoload entry
	if _, ok := mappings["App"]; !ok {
		t.Error("expected App prefix from autoload")
	}
	// Should include autoload-dev entry (different prefix)
	if _, ok := mappings["Tests"]; !ok {
		t.Error("expected Tests prefix from autoload-dev")
	}
}

func TestParsePSR4Mappings_DoesNotOverrideAutoloadWithAutoloadDevSamePrefix(t *testing.T) {
	root := t.TempDir()
	composerContent := `{
		"autoload": {
			"psr-4": {
				"App\\": "src/"
			}
		},
		"autoload-dev": {
			"psr-4": {
				"App\\": "other-src/"
			}
		}
	}`
	writeFile(t, filepath.Join(root, "composer.json"), composerContent)

	fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		t.Fatalf("parsePSR4Mappings failed: %v", err)
	}
	if mappings == nil {
		t.Fatalf("expected mappings, got nil")
	}

	dirs, ok := mappings["App"]
	if !ok {
		t.Fatalf("expected App prefix")
	}

	// Should use autoload src/ not autoload-dev other-src/
	srcPath := filepath.Clean(filepath.Join(root, "src"))
	otherPath := filepath.Clean(filepath.Join(root, "other-src"))
	found := false
	for _, d := range dirs {
		if d == srcPath {
			found = true
		}
		if d == otherPath {
			t.Errorf("autoload-dev should not override autoload for same prefix")
		}
	}
	if !found {
		t.Errorf("expected src/ dir in mappings for App prefix, got %v", dirs)
	}
}

func TestPSR4ExpectedPath_ResolvesUsingMostSpecificPrefix(t *testing.T) {
	root := t.TempDir()
	composerContent := `{
		"autoload": {
			"psr-4": {
				"App\\": "src/",
				"App\\Models\\": "src/models/"
			}
		}
	}`
	writeFile(t, filepath.Join(root, "composer.json"), composerContent)

	fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		t.Fatalf("parsePSR4Mappings failed: %v", err)
	}

	// App\Models\User should use the more specific App\Models\ prefix
	path, ok := fo.psr4ExpectedPath(mappings, "App\\Models\\User")
	if !ok {
		t.Fatalf("expected a path")
	}
	expectedPath := filepath.Clean(filepath.Join(root, "src/models/User.php"))
	if path != expectedPath {
		t.Errorf("expected %q, got %q", expectedPath, path)
	}
}

func TestPSR4ExpectedPath_NoMatchingPrefix(t *testing.T) {
	root := t.TempDir()
	composerContent := `{
		"autoload": {
			"psr-4": {
				"App\\": "src/"
			}
		}
	}`
	writeFile(t, filepath.Join(root, "composer.json"), composerContent)

	fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		t.Fatalf("parsePSR4Mappings failed: %v", err)
	}

	// Other\Foo has no matching prefix
	_, ok := fo.psr4ExpectedPath(mappings, "Other\\Foo")
	if ok {
		t.Error("expected no match for Other\\Foo")
	}
}

// TestFolderMovePSR4BugReproduction reproduces a bug where PSR-4 check was applied
// to the old (pre-move) path instead of the new path.
func TestFolderMovePSR4BugReproduction(t *testing.T) {
	tempDir := t.TempDir()

	oldDir := filepath.Join(tempDir, "src", "Presentation", "ApiExternal", "v3", "Property")
	if err := os.MkdirAll(oldDir, 0755); err != nil {
		t.Fatalf("Failed to create old directory: %v", err)
	}

	newDir := filepath.Join(tempDir, "src", "Presentation", "Api", "v4", "Property")
	if err := os.MkdirAll(newDir, 0755); err != nil {
		t.Fatalf("Failed to create new directory: %v", err)
	}

	composerContent := `{
    "autoload": {
        "psr-4": {
            "App\\": "src/"
        }
    }
}`
	if err := os.WriteFile(filepath.Join(tempDir, "composer.json"), []byte(composerContent), 0644); err != nil {
		t.Fatalf("Failed to create composer.json: %v", err)
	}

	oldFile := filepath.Join(oldDir, "PropertyController.php")
	content := `<?php
namespace App\Presentation\ApiExternal\v3\Property;

class PropertyController {
    public function getProperties() {
        return [];
    }
}`
	if err := os.WriteFile(oldFile, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	idx := startIndexerForRoot(t, tempDir)
	indexFiles(t, idx, oldFile)

	fo := New(tempDir, idx, os.ReadFile, nil)

	edit, err := fo.HandleFolderRename(oldDir, newDir)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}

	if edit == nil {
		t.Fatal("HandleFolderRename returned nil edit")
	}

	// The edit should contain a TextDocumentEdit for PropertyController.php
	// with the new namespace. The URI points to the old path since the client
	// applies text edits BEFORE renaming the file.
	var foundNamespaceUpdate bool

	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			uri := string(textEdit.TextDocument.URI)

			if strings.Contains(uri, "PropertyController.php") {
				for _, e := range textEdit.Edits {
					if te, ok := e.(protocol.TextEdit); ok {
						newText := te.NewText
						if strings.Contains(newText, "App\\Presentation\\Api\\v4\\Property") {
							foundNamespaceUpdate = true
						}
					}
				}
			}
		}
	}

	if !foundNamespaceUpdate {
		t.Error("No namespace update found for PropertyController.php with new namespace App\\Presentation\\Api\\v4\\Property")
	}

	// Verify the old namespace is not preserved
	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			uri := string(textEdit.TextDocument.URI)
			if strings.Contains(uri, "PropertyController.php") {
				for _, e := range textEdit.Edits {
					if te, ok := e.(protocol.TextEdit); ok {
						if te.NewText == "App\\Presentation\\ApiExternal\\v3\\Property" {
							t.Error("Edit should update to new namespace, not keep old namespace")
						}
					}
				}
			}
		}
	}
}
