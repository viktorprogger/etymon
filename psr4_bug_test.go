package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	protocol "github.com/tliron/glsp/protocol_3_16"
)

// TestFolderMovePSR4BugReproduction воспроизводит баг с PSR-4 проверкой
func TestFolderMovePSR4BugReproduction(t *testing.T) {
	tempDir := t.TempDir()
	
	// Создаем структуру проекта
	oldDir := filepath.Join(tempDir, "src", "Presentation", "ApiExternal", "v3", "Property")
	err := os.MkdirAll(oldDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create old directory: %v", err)
	}
	
	newDir := filepath.Join(tempDir, "src", "Presentation", "Api", "v4", "Property")
	err = os.MkdirAll(newDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create new directory: %v", err)
	}
	
	// Создаем composer.json с PSR-4 автозагрузкой
	composerContent := `{
    "autoload": {
        "psr-4": {
            "App\\": "src/"
        }
    }
}`
	err = os.WriteFile(filepath.Join(tempDir, "composer.json"), []byte(composerContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create composer.json: %v", err)
	}
	
	// Создаем PHP файл в старой директории с корректным PSR-4 неймспейсом
	// Файл: src/Presentation/ApiExternal/v3/Property/PropertyController.php
	// Неймспейс: App\Presentation\ApiExternal\v3\Property
	// Это соответствует PSR-4
	oldFile := filepath.Join(oldDir, "PropertyController.php")
	content := `<?php
namespace App\Presentation\ApiExternal\v3\Property;

class PropertyController {
    public function getProperties() {
        return [];
    }
}`
	
	err = os.WriteFile(oldFile, []byte(content), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}
	
	// Инициализируем workspaceRoot
	workspaceRoot = tempDir
	
	// Тестируем handleFolderRename
	t.Logf("Testing folder rename: %s -> %s", oldDir, newDir)
	t.Logf("Old file: %s", oldFile)
	t.Logf("Expected old namespace: App\\Presentation\\ApiExternal\\v3\\Property")
	t.Logf("Expected new path: %s", filepath.Join(newDir, "PropertyController.php"))
	t.Logf("Expected new namespace: App\\Presentation\\Api\\v4\\Property")
	
	edit, err := handleFolderRename(oldDir, newDir)
	if err != nil {
		t.Fatalf("handleFolderRename failed: %v", err)
	}
	
	if edit == nil {
		t.Fatal("handleFolderRename returned nil edit")
	}
	
	t.Logf("Number of document changes: %d", len(edit.DocumentChanges))
	for i, change := range edit.DocumentChanges {
		t.Logf("Change %d: %T", i, change)
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			t.Logf("  URI: %s", textEdit.TextDocument.URI)
			t.Logf("  Edits: %d", len(textEdit.Edits))
			for j, edit := range textEdit.Edits {
				if textEdit, ok := edit.(protocol.TextEdit); ok {
					t.Logf("    Edit %d: '%s' -> '%s'", j, "", textEdit.NewText)
				}
			}
		}
	}

	// Проверяем, что есть TextDocumentEdit для обновления неймспейса
	var oldFileFound, newFileFound bool
	var oldFileShouldNotHaveEdit, newFileNamespaceCorrect bool
	
	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			uri := string(textEdit.TextDocument.URI)
			
			if strings.Contains(uri, "PropertyController.php") {
				// Проверяем, что есть редакт для замены неймспейса
				if len(textEdit.Edits) == 0 {
					continue
				}
				
				// Проверяем, что один из редактов меняет неймспейс
				for _, edit := range textEdit.Edits {
					if textEdit, ok := edit.(protocol.TextEdit); ok {
						newText := textEdit.NewText
						
						// Старый файл: НЕ должен иметь редакта для неймспейса
						if strings.Contains(uri, "ApiExternal/v3/Property") {
							oldFileFound = true
							if strings.Contains(newText, "App\\Presentation\\ApiExternal\\v3\\Property") {
								// Если старый файл имеет редакт со старым неймспейсом, это ошибка
								t.Errorf("Old file should not have namespace edit, got: %s", newText)
							} else {
								// Старый файл имеет редакт с новым неймспейсом - это тоже ошибка
								t.Errorf("Old file should not have namespace edit, got: %s", newText)
							}
							oldFileShouldNotHaveEdit = true
						}
						
						// Новый файл: должен получить новый неймспейс
						if strings.Contains(uri, "Api/v4/Property") {
							newFileFound = true
							if strings.Contains(newText, "App\\Presentation\\Api\\v4\\Property") {
								newFileNamespaceCorrect = true
							} else {
								t.Errorf("New file should get new namespace, got: %s", newText)
							}
						}
					}
				}
			}
		}
	}
	
	// Проверяем результаты
	if !newFileFound {
		t.Error("No TextDocumentEdit found for new PropertyController.php")
	}
	
	if !newFileNamespaceCorrect {
		t.Error("New file namespace is incorrect")
	}
	
	// Старый файл не должен иметь TextDocumentEdit для неймспейса
	if oldFileFound && !oldFileShouldNotHaveEdit {
		t.Error("Old file has TextDocumentEdit but shouldn't have namespace edit")
	}
	
	// Если старый файл вообще не найден в TextDocumentEdit - это правильно
	if !oldFileFound {
		t.Log("SUCCESS: Old file has no TextDocumentEdit (correct behavior)")
	}
	
	// Проверяем, что нет лишних TextDocumentEdit для старого файла
	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			uri := string(textEdit.TextDocument.URI)
			if strings.Contains(uri, "ApiExternal/v3/Property/PropertyController.php") {
				t.Error("Found TextDocumentEdit for old file - should not exist")
				break
			}
		}
	}
}
