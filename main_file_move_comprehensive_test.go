package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/etymon/internal/indexer"
	"github.com/viktorprogger/etymon/internal/store"
)

func TestFileMove_Comprehensive(t *testing.T) {
	// Тест 1: Перемещение файла с правильным PSR-4 неймспейсом
	t.Run("PSR4_Compliant_File", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем PSR-4 файл
		srcDir := filepath.Join(root, "src", "Models")
		oldPath := filepath.Join(srcDir, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		// Создаем файл с использованием класса
		controllerPath := filepath.Join(root, "src", "Controller.php")
		writeFile(t, controllerPath, `<?php
namespace App;

use App\Models\User;

class Controller {
    public function getUser() {
        return new User();
    }
}`)

		// Индексируем
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Перемещаем файл
		newPath := filepath.Join(root, "src", "Services", "Customer.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{
				{FilePath: controllerPath, Line: 5, Col: 16, EndLine: 5, EndCol: 20},
			},
			"App\\Services\\Customer",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Проверяем, что есть изменения для неймспейса
		if len(edit.DocumentChanges) == 0 {
			t.Error("Expected document changes, got none")
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем результат
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to be App\\Services, got: %s", string(newContent))
		}

		if !strings.Contains(string(newContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(newContent))
		}
	})

	// Тест 2: Файл с некорректным PSR-4 неймспейсом (не должен обновляться)
	t.Run("Non_PSR4_File", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем файл с неправильным неймспейсом
		srcDir := filepath.Join(root, "src", "Models")
		oldPath := filepath.Join(srcDir, "WrongNamespace.php")
		writeFile(t, oldPath, `<?php
namespace Wrong\Namespace;

class TestClass {
    public function test() {
        return "test";
    }
}`)

		// Индексируем
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Перемещаем файл
		newPath := filepath.Join(root, "src", "Services", "NewLocation.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "Wrong\\Namespace\\TestClass",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   16,
			},
			[]store.UsageInfo{},
			"App\\Services\\NewLocation",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что неймспейс не изменился (остался неправильным)
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace Wrong\\Namespace") {
			t.Errorf("Expected namespace to remain Wrong\\Namespace, got: %s", string(newContent))
		}
	})

	// Тест 3: Файл с несколькими неймспейсами (не должен обновляться)
	t.Run("Multiple_Namespaces_File", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем файл с несколькими неймспейсами
		srcDir := filepath.Join(root, "src", "Models")
		oldPath := filepath.Join(srcDir, "MultiNamespace.php")
		writeFile(t, oldPath, `<?php
namespace First\Namespace {
    class Class1 {
        public function test1() {
            return "test1";
        }
    }
}

namespace Second\Namespace {
    class Class2 {
        public function test2() {
            return "test2";
        }
    }
}`)

		// Индексируем
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Перемещаем файл
		newPath := filepath.Join(root, "src", "Services", "MultiNamespaceNew.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "First\\Namespace\\Class1",
				FilePath: oldPath,
				Line:     3,
				Col:      11,
				EndLine:  3,
				EndCol:   17,
			},
			[]store.UsageInfo{},
			"App\\Services\\MultiNamespaceNew",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что неймспейсы не изменились
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		content := string(newContent)
		if !strings.Contains(content, "namespace First\\Namespace") {
			t.Errorf("Expected First\\Namespace to remain unchanged, got: %s", content)
		}
		if !strings.Contains(content, "namespace Second\\Namespace") {
			t.Errorf("Expected Second\\Namespace to remain unchanged, got: %s", content)
		}
	})

	// Тест 4: Перемещение файла вверх по иерархии
	t.Run("Move_Up_Directory", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем файл в подпапке
		subDir := filepath.Join(root, "src", "Controllers", "Admin")
		oldPath := filepath.Join(subDir, "AdminController.php")
		writeFile(t, oldPath, `<?php
namespace App\Controllers\Admin;

class AdminController {
    public function index() {
        return "admin";
    }
}`)

		// Создаем файл с использованием класса
		servicePath := filepath.Join(root, "src", "Services", "AuthService.php")
		writeFile(t, servicePath, `<?php
namespace App\Services;

use App\Controllers\Admin\AdminController;

class AuthService {
    public function getAdmin() {
        return new AdminController();
    }
}`)

		// Индексируем
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Перемещаем файл вверх
		newPath := filepath.Join(root, "src", "Controllers", "AdminController.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Controllers\\Admin\\AdminController",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   21,
			},
			[]store.UsageInfo{
				{FilePath: servicePath, Line: 5, Col: 16, EndLine: 5, EndCol: 30},
			},
			"App\\Controllers\\AdminController",
			"App\\Controllers",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем результат
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace App\\Controllers") {
			t.Errorf("Expected namespace to be App\\Controllers, got: %s", string(newContent))
		}

		// Проверяем обновление в использующем файле
		serviceContent, err := os.ReadFile(servicePath)
		if err != nil {
			t.Fatalf("Failed to read service file: %v", err)
		}

		if !strings.Contains(string(serviceContent), "use App\\Controllers\\AdminController") {
			t.Errorf("Expected use statement to be updated, got: %s", string(serviceContent))
		}
	})

	// Тест 5: Перемещение без изменения неймспейса (только имя файла)
	t.Run("Rename_File_Only", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем файл
		srcDir := filepath.Join(root, "src", "Models")
		oldPath := filepath.Join(srcDir, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		// Индексируем
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}

		// Индексируем файлы
		if err := indexerInstance.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		// Переименовываем файл (остаемся в той же папке)
		newPath := filepath.Join(srcDir, "Customer.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{},
			"App\\Models\\Customer",
			"App\\Models",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем результат
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		// Неймспейс не должен измениться
		if !strings.Contains(string(newContent), "namespace App\\Models") {
			t.Errorf("Expected namespace to remain App\\Models, got: %s", string(newContent))
		}

		// Имя класса должно измениться
		if !strings.Contains(string(newContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(newContent))
		}
	})
}

// Вспомогательная функция для создания тестового индексера
func createTestIndexer(t *testing.T, root string) *indexer.Indexer {
	dbPath := filepath.Join(root, "php-lsp.db")
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("Failed to create indexer: %v", err)
	}
	return idx
}
