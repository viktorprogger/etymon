package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestWorkspaceWillRenameFiles_DoesNotReturnRenameFileOrDeleteFile(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "A", "Foo.php")
	writeFile(t, oldPath, "<?php\n\nnamespace App\\A;\n\nclass Foo {}\n")

	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, consumerPath, "<?php\n\nnamespace App;\n\nuse App\\A\\Foo;\n\nclass Consumer {\n    public function x(): void {\n        new Foo();\n    }\n}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, oldPath, consumerPath)

	newPath := filepath.Join(root, "src", "B", "Foo.php")

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri(util.PathToURI(oldPath)),
				NewURI: protocol.DocumentUri(util.PathToURI(newPath)),
			},
		},
	}

	edit, err := ts.HandleWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("HandleWillRenameFiles: %v", err)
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
			t.Fatalf("unexpected document change type in willRenameFiles WorkspaceEdit: %T", dc)
		}
	}
}
