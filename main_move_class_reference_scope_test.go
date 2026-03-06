package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/store"
)

func TestMoveClass_DoesNotRewriteOtherUseStatements(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, oldPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController {}
`)

	consumerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Consumer.php")
	writeFile(t, consumerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

use RealForce\CRM\Presentation\ApiExternal\v3\ContactController;

class Consumer {
    public function x(): void {
        new ContactController();
    }
}
`)

	newPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property", "PropertyController.php")

	symbol := &store.SymbolInfo{
		Name:     "RealForce\\CRM\\Presentation\\ApiExternal\\v3\\PropertyController",
		FilePath: oldPath,
		Line:     4,
		Col:      6,
		EndLine:  4,
		EndCol:   24,
	}

	// No explicit references needed for this regression: the bug was via updating use statements by namespace prefix.
	var refs []store.UsageInfo

	edit, err := buildMoveClassWorkspaceEdit(
		oldPath,
		newPath,
		symbol,
		refs,
		"RealForce\\CRM\\Presentation\\ApiExternal\\v3\\Property\\PropertyController",
		"RealForce\\CRM\\Presentation\\ApiExternal\\v3\\Property",
	)
	if err != nil {
		t.Fatalf("buildMoveClassWorkspaceEdit: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	// Ensure rename is applied on disk for test verification.
	hasRename := false
	for _, dc := range edit.DocumentChanges {
		if _, ok := dc.(protocol.RenameFile); ok {
			hasRename = true
			break
		}
	}
	if !hasRename {
		edit.DocumentChanges = append(edit.DocumentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(pathToURI(oldPath)),
			NewURI: protocol.DocumentUri(pathToURI(newPath)),
		})
	}

	applyWorkspaceEditOnDisk(t, edit)

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	content := string(b)

	if strings.Contains(content, "Property\\ContactController") {
		t.Fatalf("unexpected rewrite of ContactController import:\n%s", content)
	}
	if !strings.Contains(content, "use RealForce\\CRM\\Presentation\\ApiExternal\\v3\\ContactController;") {
		t.Fatalf("expected ContactController import to remain unchanged:\n%s", content)
	}
}
