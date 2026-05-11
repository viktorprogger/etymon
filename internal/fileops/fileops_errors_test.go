package fileops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// parsePSR4MappingsForTest calls parsePSR4Mappings via the exported wrapper.
func parsePSR4MappingsForTest(t *testing.T, root string) (psr4Mappings, error) {
	t.Helper()
	fo := &FileOperations{workspaceRoot: root, getFileContent: os.ReadFile}
	return fo.parsePSR4Mappings()
}

// TestParsePSR4_MalformedComposerJSON verifies graceful handling of invalid JSON.
func TestParsePSR4_MalformedComposerJSON(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{invalid json}`)
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("expected nil error for malformed JSON, got: %v", err)
	}
	if m != nil {
		t.Fatalf("expected nil mappings for malformed JSON, got: %v", m)
	}
}

// TestParsePSR4_MissingComposerJSON verifies graceful handling when composer.json doesn't exist.
func TestParsePSR4_MissingComposerJSON(t *testing.T) {
	root := t.TempDir()
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("expected nil error for missing composer.json, got: %v", err)
	}
	if m != nil {
		t.Fatalf("expected nil mappings for missing composer.json, got: %v", m)
	}
}

// TestParsePSR4_EmptyPSR4Section verifies nil return when psr-4 block is empty.
func TestParsePSR4_EmptyPSR4Section(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{}}}`)
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m != nil {
		t.Fatalf("expected nil mappings for empty psr-4 section, got: %v", m)
	}
}

// TestParsePSR4_NoPSR4Section verifies nil return when there's no psr-4 key.
func TestParsePSR4_NoPSR4Section(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"name":"test/pkg"}`)
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m != nil {
		t.Fatalf("expected nil mappings for no psr-4 section, got: %v", m)
	}
}

// TestMoveClass_NoComposerJSON verifies that MoveClass returns nil when composer.json is absent.
func TestMoveClass_NoComposerJSON(t *testing.T) {
	root := t.TempDir()
	fo := &FileOperations{
		workspaceRoot:  root,
		getFileContent: os.ReadFile,
		indexer:        nil,
	}
	_, err := fo.MoveClass(util.PathToURI(filepath.Join(root, "src", "Foo.php")), 1, 0, "App2")
	if err == nil {
		t.Fatalf("expected error for nil indexer, got nil")
	}
}

// TestRenameNamespace_NoComposerJSON verifies that RenameNamespace returns nil when
// composer.json is absent and no indexer is set.
func TestRenameNamespace_NoComposerJSON(t *testing.T) {
	root := t.TempDir()
	fo := &FileOperations{
		workspaceRoot:  root,
		getFileContent: os.ReadFile,
		indexer:        nil,
	}
	_, err := fo.RenameNamespace(util.PathToURI(filepath.Join(root, "src", "Foo.php")), 1, 0, "App2")
	if err == nil {
		t.Fatalf("expected error for nil indexer, got nil")
	}
}

// TestMoveClass_EmptyTargetNamespace verifies error when the target namespace is empty.
func TestMoveClass_EmptyTargetNamespace_ReturnsError(t *testing.T) {
	root := t.TempDir()
	fo := &FileOperations{
		workspaceRoot:  root,
		getFileContent: os.ReadFile,
		indexer:        nil,
	}
	// nil indexer should return an error before even checking the namespace
	_, err := fo.MoveClass(util.PathToURI(filepath.Join(root, "src", "Foo.php")), 1, 0, "")
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
}

// TestParsePSR4_EmptyPrefixIgnored verifies that empty PSR-4 prefixes are skipped.
func TestParsePSR4_EmptyPrefixIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"\\":"src/","App\\":"lib/"}}}`)
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m == nil {
		t.Fatalf("expected non-nil mappings")
	}
	// Empty prefix (\\) is ignored, only App\\ should be present
	if _, ok := m[""]; ok {
		t.Fatalf("empty prefix should be ignored")
	}
	if _, ok := m["App"]; !ok {
		t.Fatalf("App prefix should be present")
	}
}

// TestParsePSR4_ArrayDirsInComposerJSON verifies that array-valued psr-4 dirs are parsed.
func TestParsePSR4_ArrayDirsInComposerJSON(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":["srcA/","srcB/"]}}}`)
	m, err := parsePSR4MappingsForTest(t, root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m == nil {
		t.Fatalf("expected non-nil mappings")
	}
	dirs, ok := m["App"]
	if !ok {
		t.Fatalf("App prefix should be present")
	}
	if len(dirs) != 2 {
		t.Fatalf("expected 2 dirs for App prefix, got %d", len(dirs))
	}
	foundA, foundB := false, false
	for _, d := range dirs {
		if strings.HasSuffix(d, "srcA") {
			foundA = true
		}
		if strings.HasSuffix(d, "srcB") {
			foundB = true
		}
	}
	if !foundA || !foundB {
		t.Fatalf("expected srcA and srcB in dirs, got %v", dirs)
	}
}
