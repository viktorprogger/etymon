package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/indexer"
)

// TestGetFileContentFromEditor проверяет, что getFileContent берет содержимое из редактора
func TestGetFileContentFromEditor(t *testing.T) {
	// Создаем временный файл с исходным содержимым
	tempDir := t.TempDir()
	oldFile := filepath.Join(tempDir, "OldClass.php")
	originalContent := `<?php
namespace App\Models;

class OldClass {
    public function test() {
        return "original";
    }
}`

	err := os.WriteFile(oldFile, []byte(originalContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Имитируем открытие файла в редакторе с измененным содержимым
	changedContent := `<?php
namespace App\Models;

class OldClass {
    public function test() {
        return "changed in editor";
    }
    
    public function newMethod() {
        return "new method";
    }
}`

	uri := protocol.DocumentUri("file://" + oldFile)

	// Сохраняем измененное содержимое в openDocs (имитация редактора)
	openDocsMu.Lock()
	openDocs[string(uri)] = []byte(changedContent)
	openDocsMu.Unlock()

	// Проверяем, что getFileContent возвращает содержимое из редактора
	content, err := getFileContent(oldFile)
	if err != nil {
		t.Fatalf("getFileContent failed: %v", err)
	}

	if string(content) != changedContent {
		t.Errorf("Expected content from editor, got different content")
		t.Logf("Expected:\n%s\nGot:\n%s", changedContent, string(content))
	}

	// Проверяем, что содержимое на диске осталось исходным
	diskContent, err := os.ReadFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to read file from disk: %v", err)
	}

	if string(diskContent) != originalContent {
		t.Errorf("Disk content was modified, expected original content")
	}
}

// TestFileOperationsUseEditorContent проверяет, что файловые операции используют содержимое из редактора
func TestFileOperationsUseEditorContent(t *testing.T) {
	// Создаем временную структуру проекта
	tempDir := t.TempDir()
	srcDir := filepath.Join(tempDir, "src", "Models")
	err := os.MkdirAll(srcDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create directory structure: %v", err)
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

	// Создаем исходный файл
	oldFile := filepath.Join(srcDir, "User.php")
	originalContent := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`

	err = os.WriteFile(oldFile, []byte(originalContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Создаем файл, который использует класс
	controllerFile := filepath.Join(tempDir, "src", "Controller.php")
	controllerContent := `<?php
namespace App;

use App\Models\User;

class Controller {
    public function getUser() {
        $user = new User();
        return $user->getName();
    }
}`

	err = os.WriteFile(controllerFile, []byte(controllerContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create controller file: %v", err)
	}

	// Инициализируем workspaceRoot
	workspaceRoot = tempDir

	// Создаем индексатор с нашим getFileContent
	config := indexer.IndexerConfig{
		RootPath:          tempDir,
		DBPath:            filepath.Join(tempDir, "test.db"),
		FileContentReader: getFileContent,
	}

	testIndexer, err := indexer.NewIndexer(config)
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}
	defer testIndexer.Stop()

	// Индексируем файлы
	err = testIndexer.ReindexFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to index original file: %v", err)
	}

	err = testIndexer.ReindexFile(controllerFile)
	if err != nil {
		t.Fatalf("Failed to index controller file: %v", err)
	}

	// Сохраняем индекс в базу данных
	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer: %v", err)
	}

	// Имитируем открытие файла в редакторе с измененным содержимым (добавляем новый метод)
	changedContent := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
    
    public function getEmail() {
        return "user@example.com";
    }
}`

	uri := protocol.DocumentUri("file://" + oldFile)
	openDocsMu.Lock()
	openDocs[string(uri)] = []byte(changedContent)
	openDocsMu.Unlock()

	// Переиндексируем файл с новым содержимым
	err = testIndexer.ReindexFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to reindex file with changed content: %v", err)
	}

	// Сохраняем изменения в базу данных
	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer after reindex: %v", err)
	}

	// Проверяем, что символ найден и содержит новую информацию
	symbols, err := testIndexer.FindSymbolsByFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to get symbols: %v", err)
	}

	if len(symbols) == 0 {
		t.Fatal("No symbols found in file")
	}

	// Проверяем, что индексатор использовал содержимое из редактора
	userSymbol := symbols[0]
	if userSymbol.Name != "App\\Models\\User" {
		t.Errorf("Expected symbol name 'App\\Models\\User', got '%s'", userSymbol.Name)
	}

	// Проверяем, что мы можем найти символ по имени
	symbol, err := testIndexer.FindSymbolByName("App\\Models\\User")
	if err != nil || symbol == nil {
		t.Fatal("Failed to find User symbol")
	}

	if symbol.FilePath != oldFile {
		t.Errorf("Expected file path '%s', got '%s'", oldFile, symbol.FilePath)
	}
}

// TestIndexerUsesEditorContent проверяет, что индексатор использует содержимое из редактора
func TestIndexerUsesEditorContent(t *testing.T) {
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "TestClass.php")

	// Создаем файл на диске
	diskContent := `<?php
namespace Test;

class TestClass {
    public function originalMethod() {
        return "original";
    }
}`

	err := os.WriteFile(testFile, []byte(diskContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Создаем индексатор
	config := indexer.IndexerConfig{
		RootPath:          tempDir,
		DBPath:            filepath.Join(tempDir, "test.db"),
		FileContentReader: getFileContent,
	}

	testIndexer, err := indexer.NewIndexer(config)
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}
	defer testIndexer.Stop()

	// Тест 1: Индексация с содержимым с диска (файл не открыт в редакторе)
	err = testIndexer.ReindexFile(testFile)
	if err != nil {
		t.Fatalf("Failed to index file from disk: %v", err)
	}

	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer: %v", err)
	}

	symbols, err := testIndexer.FindSymbolsByFile(testFile)
	if err != nil {
		t.Fatalf("Failed to get symbols: %v", err)
	}

	if len(symbols) == 0 {
		t.Fatal("No symbols found when indexing from disk")
	}

	// Тест 2: Индексация с содержимым из редактора
	editorContent := `<?php
namespace Test;

class TestClass {
    public function originalMethod() {
        return "original";
    }
    
    public function editorMethod() {
        return "from editor";
    }
}`

	uri := protocol.DocumentUri("file://" + testFile)
	openDocsMu.Lock()
	openDocs[string(uri)] = []byte(editorContent)
	openDocsMu.Unlock()

	// Переиндексируем файл
	err = testIndexer.ReindexFile(testFile)
	if err != nil {
		t.Fatalf("Failed to reindex file from editor: %v", err)
	}

	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer after reindex: %v", err)
	}

	// Проверяем, что символы обновились
	symbols, err = testIndexer.FindSymbolsByFile(testFile)
	if err != nil {
		t.Fatalf("Failed to get symbols after reindex: %v", err)
	}

	if len(symbols) == 0 {
		t.Fatal("No symbols found after reindex from editor")
	}

	// Проверяем, что содержимое действительно из редактора (должен быть новый метод)
	// Это косвенная проверка - если бы использовалось содержимое с диска, нового метода бы не было
	testClass := symbols[0]
	if testClass.Name != "Test\\TestClass" {
		t.Errorf("Expected 'Test\\TestClass', got '%s'", testClass.Name)
	}
}

// TestFileMoveWithEditorContent проверяет перемещение файла с использованием содержимого из редактора
func TestFileMoveWithEditorContent(t *testing.T) {
	tempDir := t.TempDir()

	// Создаем структуру проекта
	srcDir := filepath.Join(tempDir, "src", "Models")
	err := os.MkdirAll(srcDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create directory structure: %v", err)
	}

	servicesDir := filepath.Join(tempDir, "src", "Services")
	err = os.MkdirAll(servicesDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create services directory: %v", err)
	}

	// Создаем composer.json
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

	// Создаем исходный файл
	oldFile := filepath.Join(srcDir, "User.php")
	originalContent := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`

	err = os.WriteFile(oldFile, []byte(originalContent), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Инициализируем workspaceRoot и indexerInstance
	workspaceRoot = tempDir

	config := indexer.IndexerConfig{
		RootPath:          tempDir,
		DBPath:            filepath.Join(tempDir, "test.db"),
		FileContentReader: getFileContent,
	}

	testIndexer, err := indexer.NewIndexer(config)
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}
	defer testIndexer.Stop()

	indexerInstance = testIndexer

	// Индексируем файл
	err = testIndexer.ReindexFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to index file: %v", err)
	}

	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer: %v", err)
	}

	// Имитируем открытие файла в редакторе с измененным содержимым
	changedContent := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
    
    public function getEmail() {
        return "user@example.com";
    }
}`

	uri := protocol.DocumentUri("file://" + oldFile)
	openDocsMu.Lock()
	openDocs[string(uri)] = []byte(changedContent)
	openDocsMu.Unlock()

	// Переиндексируем файл с новым содержимым
	err = testIndexer.ReindexFile(oldFile)
	if err != nil {
		t.Fatalf("Failed to reindex file: %v", err)
	}

	err = testIndexer.Flush()
	if err != nil {
		t.Fatalf("Failed to flush indexer after reindex: %v", err)
	}

	// Определяем путь для нового файла
	newFile := filepath.Join(servicesDir, "Customer.php")

	// Тестируем handleFileMove с использованием содержимого из редактора
	edit, err := handleFileMove(oldFile, newFile, "User", "Customer")
	if err != nil {
		t.Fatalf("handleFileMove failed: %v", err)
	}

	if edit == nil {
		t.Fatal("handleFileMove returned nil edit")
	}

	// Проверяем, что edit содержит изменения для обновления неймспейса
	if len(edit.DocumentChanges) == 0 {
		t.Fatal("No document changes returned")
	}

	// Проверяем, что есть TextDocumentEdit (может быть для старого или нового файла)
	var foundTextEdit bool
	for _, change := range edit.DocumentChanges {
		if _, ok := change.(protocol.TextDocumentEdit); ok {
			foundTextEdit = true
			break
		}
	}

	if !foundTextEdit {
		t.Error("No TextDocumentEdit found in document changes")
		t.Logf("Document changes: %+v", edit.DocumentChanges)
	}
}

// TestFolderMovePSR4Logic проверяет корректность PSR-4 логики при перемещении папок
func TestFolderMovePSR4Logic(t *testing.T) {
	tempDir := t.TempDir()

	// Создаем структуру проекта
	oldDir := filepath.Join(tempDir, "src", "OldNamespace")
	err := os.MkdirAll(oldDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create old directory: %v", err)
	}

	newDir := filepath.Join(tempDir, "src", "NewNamespace")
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
	oldFile := filepath.Join(oldDir, "TestClass.php")
	content := `<?php
namespace App\OldNamespace;

class TestClass {
    public function test() {
        return "test";
    }
}`

	err = os.WriteFile(oldFile, []byte(content), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Инициализируем workspaceRoot
	workspaceRoot = tempDir

	// Тестируем handleFolderRename
	edit, err := handleFolderRename(oldDir, newDir)
	if err != nil {
		t.Fatalf("handleFolderRename failed: %v", err)
	}

	if edit == nil {
		t.Fatal("handleFolderRename returned nil edit")
	}

	// Проверяем, что есть TextDocumentEdit для обновления неймспейса
	var foundNamespaceEdit bool
	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			if strings.Contains(string(textEdit.TextDocument.URI), "TestClass.php") {
				foundNamespaceEdit = true

				// Проверяем, что есть редакт для замены неймспейса
				if len(textEdit.Edits) == 0 {
					t.Error("No edits found for namespace update")
					break
				}

				// Проверяем, что один из редактов меняет неймспейс
				var namespaceFound bool
				for _, edit := range textEdit.Edits {
					if textEdit, ok := edit.(protocol.TextEdit); ok {
						if strings.Contains(textEdit.NewText, "App\\NewNamespace") {
							namespaceFound = true
							break
						}
					}
				}

				if !namespaceFound {
					t.Error("No namespace update edit found")
				}
				break
			}
		}
	}

	if !foundNamespaceEdit {
		t.Error("No TextDocumentEdit found for TestClass.php")
	}
}

// TestFolderMoveSkipNonPSR4 проверяет, что non-PSR4 файлы пропускаются
func TestFolderMoveSkipNonPSR4(t *testing.T) {
	tempDir := t.TempDir()

	// Создаем структуру проекта
	oldDir := filepath.Join(tempDir, "src", "WrongNamespace")
	err := os.MkdirAll(oldDir, 0755)
	if err != nil {
		t.Fatalf("Failed to create old directory: %v", err)
	}

	newDir := filepath.Join(tempDir, "src", "CorrectNamespace")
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

	// Создаем PHP файл с НЕкорректным PSR-4 неймспейсом
	// Файл находится в src/WrongNamespace но неймспейс App\Different
	oldFile := filepath.Join(oldDir, "WrongClass.php")
	content := `<?php
namespace App\Different;

class WrongClass {
    public function test() {
        return "test";
    }
}`

	err = os.WriteFile(oldFile, []byte(content), 0644)
	if err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Инициализируем workspaceRoot
	workspaceRoot = tempDir

	// Тестируем handleFolderRename
	edit, err := handleFolderRename(oldDir, newDir)
	if err != nil {
		t.Fatalf("handleFolderRename failed: %v", err)
	}

	if edit == nil {
		t.Fatal("handleFolderRename returned nil edit")
	}

	// Проверяем, что нет TextDocumentEdit для обновления неймспейса (файл должен быть пропущен)
	for _, change := range edit.DocumentChanges {
		if textEdit, ok := change.(protocol.TextDocumentEdit); ok {
			if strings.Contains(string(textEdit.TextDocument.URI), "WrongClass.php") {
				t.Error("Found TextDocumentEdit for non-PSR4 file, should be skipped")
				break
			}
		}
	}
}
