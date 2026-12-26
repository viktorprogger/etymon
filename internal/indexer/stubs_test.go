package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStubRootsResolveAndStayOutOfReferences(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "project")
	stubRoot := filepath.Join(dir, "stubs")
	if err := os.MkdirAll(stubRoot, 0o755); err != nil {
		t.Fatalf("mkdir stub root: %v", err)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	writePHPFile(t, stubRoot, "PDO.php", `<?php
class PDO {
    public function prepare(): PDOStatement {}
    public function internalUse(): void {
        $statement = new PDOStatement();
        $statement->fetch();
    }
}
`)
	writePHPFile(t, stubRoot, "PDOStatement.php", `<?php
class PDOStatement {
    public function fetch(): array {}
}
`)
	caller := writePHPFile(t, workspace, "caller.php", `<?php
function useIt(\PDO $pdo) {
    $pdo->prepare()->fetch();
}
`)

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       workspace,
		WorkspaceRoots: []string{workspace},
		DBPath:         filepath.Join(workspace, "test.db"),
		StubPaths:      []string{stubRoot},
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	idx.WaitForReady()
	defer idx.Stop()

	names := usageNames(t, idx, caller)
	if !containsName(names, "PDO::prepare") || !containsName(names, "PDOStatement::fetch") {
		t.Fatalf("stub-backed chain not resolved: %v", names)
	}

	refs, err := idx.FindReferences("PDO::prepare")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	for _, ref := range refs {
		if strings.HasPrefix(ref.FilePath, stubRoot) {
			t.Fatalf("stub position leaked into references: %+v", ref)
		}
	}

	// Stub files never get Pass 2, so their cross-file call stays bare.
	stubUsages, err := idx.FindUsagesByFile(filepath.Join(stubRoot, "PDO.php"))
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	for _, usage := range stubUsages {
		if strings.Contains(usage.SymbolName, "::") {
			t.Fatalf("stub file was resolved in Pass 2: %+v", usage)
		}
	}
}

func TestMissingStubRootDoesNotBlockIndexing(t *testing.T) {
	workspace := t.TempDir()
	writePHPFile(t, workspace, "a.php", `<?php class A {}`)

	idx, err := NewIndexer(IndexerConfig{
		RootPath:       workspace,
		WorkspaceRoots: []string{workspace},
		DBPath:         filepath.Join(workspace, "test.db"),
		StubPaths:      []string{filepath.Join(workspace, "missing-stubs")},
	})
	if err != nil {
		t.Fatalf("NewIndexer failed: %v", err)
	}
	if err := idx.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	idx.WaitForReady()
	defer idx.Stop()

	if _, err := idx.FindSymbolByName("A"); err != nil {
		t.Fatalf("workspace indexing did not complete: %v", err)
	}
}
