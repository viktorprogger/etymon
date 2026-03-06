package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/store"
)

func TestFileMove_SimpleUseCase(t *testing.T) {
	// Простой тест: один файл, один класс
	t.Run("Single_File_Single_Class", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем исходный файл с одним классом
		oldDir := filepath.Join(root, "src", "Controllers", "v1")
		oldPath := filepath.Join(oldDir, "UserController.php")
		writeFile(t, oldPath, `<?php
namespace App\Controllers\v1;

class UserController {
    public function getUser($id) {
        return ["id" => $id, "name" => "Test User"];
    }
}`)

		// Создаем файл с использованием класса
		controllerPath := filepath.Join(root, "src", "Controller.php")
		writeFile(t, controllerPath, `<?php
namespace App;

use App\Controllers\v1\UserController;

class Controller {
    public function getUser() {
        $controller = new UserController();
        return $controller->getUser(1);
    }
}`)

		// Индексируем все файлы в проекте
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Проверим, что символы индексировались
		symbols, err := indexerInstance.FindSymbolsByFile(oldPath)
		if err != nil {
			t.Fatalf("Failed to get symbols: %v", err)
		}
		t.Logf("Found %d symbols in file %s:", len(symbols), oldPath)
		for _, sym := range symbols {
			t.Logf("  - %s at %d:%d", sym.Name, sym.Line, sym.Col)
		}

		// Перемещаем файл в другой неймспейс
		newDir := filepath.Join(root, "src", "Controllers", "v2")
		newPath := filepath.Join(newDir, "UserController.php")

		// Используем buildMoveClassWorkspaceEdit напрямую с моковым символом
		symbol := &store.SymbolInfo{
			Name:     "App\\Controllers\\v1\\UserController",
			FilePath: oldPath,
			Line:     4,
			Col:      7,
			EndLine:  4,
			EndCol:   20,
		}

		refs := []store.UsageInfo{
			{FilePath: controllerPath, Line: 5, Col: 20, EndLine: 5, EndCol: 33},
		}

		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			refs,
			"App\\Controllers\\v2\\UserController",
			"App\\Controllers\\v2",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		// Добавляем RenameFile операцию для перемещения файла
		edit.DocumentChanges = append([]any{
			protocol.RenameFile{
				Kind:   "rename",
				OldURI: protocol.DocumentUri(pathToURI(oldPath)),
				NewURI: protocol.DocumentUri(pathToURI(newPath)),
			},
		}, edit.DocumentChanges...)

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем результат
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		// Должен быть обновлен неймспейс
		if !strings.Contains(contentStr, "namespace App\\Controllers\\v2;") {
			t.Errorf("Expected namespace to be updated to App\\Controllers\\v2, got:\n%s", contentStr)
		}

		t.Logf("Test passed! Content:\n%s", contentStr)
	})
}
