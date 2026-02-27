package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestFolderRename_ShallowFolder_UpdatesAllFiles(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	userPath := filepath.Join(oldFolderPath, "User.php")
	productPath := filepath.Join(oldFolderPath, "Product.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, userPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, productPath, "<?php\nnamespace App\\Models;\nclass Product {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nuse App\\Models\\Product;\nfunction test() {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, productPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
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

	newUserPath := filepath.Join(newFolderPath, "User.php")
	newProductPath := filepath.Join(newFolderPath, "Product.php")

	userContent, err := os.ReadFile(newUserPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}

	if !strings.Contains(string(userContent), "namespace App\\Entities") {
		t.Errorf("expected namespace to be App\\Entities in User.php, got: %s", string(userContent))
	}

	productContent, err := os.ReadFile(newProductPath)
	if err != nil {
		t.Fatalf("failed to read Product.php: %v", err)
	}

	if !strings.Contains(string(productContent), "namespace App\\Entities") {
		t.Errorf("expected namespace to be App\\Entities in Product.php, got: %s", string(productContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Entities\\User") {
		t.Errorf("expected use statement to be updated to App\\Entities\\User, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "use App\\Entities\\Product") {
		t.Errorf("expected use statement to be updated to App\\Entities\\Product, got: %s", string(usageContent))
	}
}

func TestFolderRename_DeepHierarchy_UpdatesRecursively(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Domain", "User")
	newFolderPath := filepath.Join(root, "src", "Domain", "Customer")

	modelPath := filepath.Join(oldFolderPath, "Models", "User.php")
	servicePath := filepath.Join(oldFolderPath, "Services", "UserService.php")
	repoPath := filepath.Join(oldFolderPath, "Repositories", "UserRepository.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, modelPath, "<?php\nnamespace App\\Domain\\User\\Models;\nclass User {}\n")
	writeFile(t, servicePath, "<?php\nnamespace App\\Domain\\User\\Services;\nclass UserService {}\n")
	writeFile(t, repoPath, "<?php\nnamespace App\\Domain\\User\\Repositories;\nclass UserRepository {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Domain\\User\\Models\\User;\nuse App\\Domain\\User\\Services\\UserService;\nfunction test() {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, modelPath, servicePath, repoPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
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

	newModelPath := filepath.Join(newFolderPath, "Models", "User.php")
	newServicePath := filepath.Join(newFolderPath, "Services", "UserService.php")

	modelContent, err := os.ReadFile(newModelPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}

	if !strings.Contains(string(modelContent), "namespace App\\Domain\\Customer\\Models") {
		t.Errorf("expected namespace to be App\\Domain\\Customer\\Models, got: %s", string(modelContent))
	}

	serviceContent, err := os.ReadFile(newServicePath)
	if err != nil {
		t.Fatalf("failed to read UserService.php: %v", err)
	}

	if !strings.Contains(string(serviceContent), "namespace App\\Domain\\Customer\\Services") {
		t.Errorf("expected namespace to be App\\Domain\\Customer\\Services, got: %s", string(serviceContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Domain\\Customer\\Models\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "use App\\Domain\\Customer\\Services\\UserService") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestFolderRename_MixedPSR4AndNonPSR4_OnlyUpdatesPSR4(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	psr4Path := filepath.Join(oldFolderPath, "User.php")
	nonPsr4Path := filepath.Join(oldFolderPath, "helper.php")

	writeFile(t, psr4Path, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, nonPsr4Path, "<?php\nnamespace App\\Helpers;\nclass Helper {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, psr4Path, nonPsr4Path)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newPsr4Path := filepath.Join(newFolderPath, "User.php")
	newNonPsr4Path := filepath.Join(newFolderPath, "helper.php")

	psr4Content, err := os.ReadFile(newPsr4Path)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}

	if !strings.Contains(string(psr4Content), "namespace App\\Entities") {
		t.Errorf("expected PSR-4 file to be updated, got: %s", string(psr4Content))
	}

	nonPsr4Content, err := os.ReadFile(newNonPsr4Path)
	if err != nil {
		t.Fatalf("failed to read helper.php: %v", err)
	}

	if !strings.Contains(string(nonPsr4Content), "namespace App\\Helpers") {
		t.Errorf("expected non-PSR-4 file to remain unchanged, got: %s", string(nonPsr4Content))
	}
}

func TestFolderRename_EmptyFolder_NoErrors(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	os.MkdirAll(oldFolderPath, 0755)

	startIndexerForRoot(t, root)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for empty folder, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFolderRename_WithMultiNamespaceFiles_SkipsThoseFiles(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	goodPath := filepath.Join(oldFolderPath, "User.php")
	multiPath := filepath.Join(oldFolderPath, "Multi.php")

	writeFile(t, goodPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, multiPath, "<?php\nnamespace App\\Models { class Foo {} }\nnamespace App\\Other { class Bar {} }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, goodPath, multiPath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	applyWillRenameWorkspaceEditAndClientRename(t, edit, params)

	newGoodPath := filepath.Join(newFolderPath, "User.php")
	newMultiPath := filepath.Join(newFolderPath, "Multi.php")

	goodContent, err := os.ReadFile(newGoodPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}

	if !strings.Contains(string(goodContent), "namespace App\\Entities") {
		t.Errorf("expected good file to be updated, got: %s", string(goodContent))
	}

	multiContent, err := os.ReadFile(newMultiPath)
	if err != nil {
		t.Fatalf("failed to read Multi.php: %v", err)
	}

	if !strings.Contains(string(multiContent), "namespace App\\Models") {
		t.Errorf("expected multi-namespace file to remain unchanged, got: %s", string(multiContent))
	}
}

func TestFolderMove_UpdatesAllNamespaces(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Domain", "Models")

	userPath := filepath.Join(oldFolderPath, "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, userPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, usagePath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + oldFolderPath),
				NewURI: protocol.DocumentUri("file://" + newFolderPath),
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

	newUserPath := filepath.Join(newFolderPath, "User.php")
	userContent, err := os.ReadFile(newUserPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}

	if !strings.Contains(string(userContent), "namespace App\\Domain\\Models") {
		t.Errorf("expected namespace to be App\\Domain\\Models, got: %s", string(userContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Domain\\Models\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestBatchOperation_MultipleFiles_AllUpdated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	userPath := filepath.Join(root, "src", "User.php")
	orderPath := filepath.Join(root, "src", "Order.php")
	customerPath := filepath.Join(root, "src", "Customer.php")
	purchasePath := filepath.Join(root, "src", "Purchase.php")

	writeFile(t, userPath, "<?php\nnamespace App;\nclass User {}\n")
	writeFile(t, orderPath, "<?php\nnamespace App;\nclass Order {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, orderPath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + userPath),
				NewURI: protocol.DocumentUri("file://" + customerPath),
			},
			{
				OldURI: protocol.DocumentUri("file://" + orderPath),
				NewURI: protocol.DocumentUri("file://" + purchasePath),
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

	customerContent, err := os.ReadFile(customerPath)
	if err != nil {
		t.Fatalf("failed to read Customer.php: %v", err)
	}

	if !strings.Contains(string(customerContent), "class Customer") {
		t.Errorf("expected class name to be Customer, got: %s", string(customerContent))
	}

	purchaseContent, err := os.ReadFile(purchasePath)
	if err != nil {
		t.Fatalf("failed to read Purchase.php: %v", err)
	}

	if !strings.Contains(string(purchaseContent), "class Purchase") {
		t.Errorf("expected class name to be Purchase, got: %s", string(purchaseContent))
	}
}

func TestBatchOperation_AtomicUpdate_SingleWorkspaceEdit(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	userPath := filepath.Join(root, "src", "User.php")
	customerPath := filepath.Join(root, "src", "Customer.php")

	writeFile(t, userPath, "<?php\nnamespace App;\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath)

	params := &protocol.RenameFilesParams{
		Files: []protocol.FileRename{
			{
				OldURI: protocol.DocumentUri("file://" + userPath),
				NewURI: protocol.DocumentUri("file://" + customerPath),
			},
		},
	}

	edit, err := WorkspaceWillRenameFiles(nil, params)
	if err != nil {
		t.Fatalf("WorkspaceWillRenameFiles failed: %v", err)
	}

	if edit == nil {
		t.Fatalf("expected workspace edit")
	}
}
