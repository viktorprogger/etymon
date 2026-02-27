package main

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestWorkspaceWillRenameFiles_DoesNotReturnRenameFileOrDeleteFile(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "A", "Foo.php")
	writeFile(t, oldPath, "<?php\n\nnamespace App\\A;\n\nclass Foo {}\n")

	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, consumerPath, "<?php\n\nnamespace App;\n\nuse App\\A\\Foo;\n\nclass Consumer {\n    public function x(): void {\n        new Foo();\n    }\n}\n")

	indexerInstance = createTestIndexer(t, root)
	if err := indexerInstance.Start(); err != nil {
		t.Fatalf("start indexer: %v", err)
	}
	defer indexerInstance.Stop()
	if err := indexerInstance.ReindexFile(oldPath); err != nil {
		t.Fatalf("reindex old file: %v", err)
	}
	if err := indexerInstance.ReindexFile(consumerPath); err != nil {
		t.Fatalf("reindex consumer file: %v", err)
	}
	if err := indexerInstance.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	newPath := filepath.Join(root, "src", "B", "Foo.php")

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri(pathToURI(oldPath)),
				NewURI: protocol.DocumentUri(pathToURI(newPath)),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}
	if len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected document changes")
	}

	for _, dc := range edit.DocumentChanges {
		switch dc.(type) {
		case protocol.RenameFile, protocol.DeleteFile, protocol.CreateFile:
			t.Fatalf("unexpected resource operation in willRenameFiles WorkspaceEdit: %T", dc)
		case protocol.TextDocumentEdit:
			// ok
		default:
			// We only want text edits here to avoid recursive renames.
			t.Fatalf("unexpected document change type in willRenameFiles WorkspaceEdit: %T", dc)
		}
	}
}
