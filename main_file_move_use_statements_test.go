package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/store"
)

func TestFileMove_UseStatementsUpdate(t *testing.T) {
	// Тест 1: При перемещении файла в другой неймспейс, use statements для классов из того же неймспейса должны добавляться
	t.Run("Same_Namespace_Class_Adds_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем исходный файл с классом, который использует другой класс из того же неймспейса
		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		oldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, oldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

class PropertyController {
    public function getProperties() {
        $handler = new PropertyHandler(); // Использует класс из того же неймспейса
        return $handler->handle();
    }
}

class PropertyHandler {
    public function handle() {
        return ['properties' => []];
    }
}`)

		// Создаем файл с использованием PropertyController
		controllerPath := filepath.Join(root, "src", "Controller.php")
		writeFile(t, controllerPath, `<?php
namespace App;

use App\Presentation\ApiExternal\v3\PropertyController;

class Controller {
    public function getProperty() {
        $controller = new PropertyController();
        return $controller->getProperties();
    }
}`)

		// Индексируем все файлы в проекте
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()

		// Перемещаем файл в другой неймспейс
		newDir := filepath.Join(root, "src", "Presentation", "Api", "v4")
		newPath := filepath.Join(newDir, "PropertyController.php")

		// Используем buildMoveClassWorkspaceEdit напрямую с моковым символом
		symbol := &store.SymbolInfo{
			Name:     "App\\Presentation\\ApiExternal\\v3\\PropertyController",
			FilePath: oldPath,
			Line:     4,
			Col:      7,
			EndLine:  4,
			EndCol:   24,
		}

		refs := []store.UsageInfo{
			{FilePath: controllerPath, Line: 5, Col: 20, EndLine: 5, EndCol: 37},
		}

		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			refs,
			"App\\Presentation\\Api\\v4\\PropertyController",
			"App\\Presentation\\Api\\v4",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		// Выводим отладочную информацию
		t.Logf("buildMoveClassWorkspaceEdit returned %d documentChanges", len(edit.DocumentChanges))
		for i, dc := range edit.DocumentChanges {
			switch v := dc.(type) {
			case protocol.RenameFile:
				t.Logf("  DocumentChange %d: RenameFile %s -> %s", i, v.OldURI, v.NewURI)
			case protocol.TextDocumentEdit:
				t.Logf("  DocumentChange %d: TextDocumentEdit for %s with %d edits", i, v.TextDocument.URI, len(v.Edits))
			default:
				t.Logf("  DocumentChange %d: Unknown type %T", i, dc)
			}
		}

		// Добавляем RenameFile операцию для перемещения файла, если её нет
		hasRename := false
		for _, dc := range edit.DocumentChanges {
			if _, ok := dc.(protocol.RenameFile); ok {
				hasRename = true
				break
			}
		}
		if !hasRename {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(pathToURI(oldPath)),
					NewURI: protocol.DocumentUri(pathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что в перемещенном файле добавлен use statement для PropertyHandler
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		// Должен быть обновлен неймспейс
		if !strings.Contains(contentStr, "namespace App\\Presentation\\Api\\v4;") {
			t.Errorf("Expected namespace to be updated to App\\Presentation\\Api\\v4, got:\n%s", contentStr)
		}

		// Должен быть добавлен use statement для PropertyHandler
		if !strings.Contains(contentStr, "use App\\Presentation\\Api\\v4\\PropertyHandler;") {
			t.Errorf("Expected use statement for PropertyHandler, got:\n%s", contentStr)
		}

		// Использование PropertyHandler должно остаться коротким именем
		if !strings.Contains(contentStr, "$handler = new PropertyHandler()") {
			t.Errorf("Expected PropertyHandler to be used as short name, got:\n%s", contentStr)
		}

		t.Logf("Test passed! Content:\n%s", contentStr)
	})

	t.Run("Move_Controller_Back_To_Same_Namespace_Removes_Redundant_Use_Without_Reindex", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		languagePath := filepath.Join(oldDir, "Language.php")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, languagePath, `<?php
namespace App\Presentation\ApiExternal\v3;

enum Language: string { case EN = 'en'; }
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
	public function resolve(mixed $x): string {
		if ($x instanceof Language) {
			return $x->value;
		}
		return 'fr';
	}
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(languagePath); err != nil {
			t.Fatalf("reindex language: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		propertyDir := filepath.Join(oldDir, "Property")
		controllerPropertyPath := filepath.Join(propertyDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerPropertyPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("move to subfolder: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		controllerBackPath := controllerOldPath
		edit, err = handleFileMove(controllerPropertyPath, controllerBackPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("move back to original: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(controllerBackPath)
		if err != nil {
			t.Fatalf("read controller after moving back: %v", err)
		}
		got := string(b)
		if strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\Language;") {
			t.Fatalf("expected redundant use to be removed without reindex, got:\n%s", got)
		}
		if !strings.Contains(got, "namespace App\\Presentation\\ApiExternal\\v3;") {
			t.Fatalf("expected namespace to be restored, got:\n%s", got)
		}
		if !strings.Contains(got, "instanceof Language") {
			t.Fatalf("expected short instanceof usage to remain, got:\n%s", got)
		}
	})

	t.Run("Move_Controller_Back_To_Same_Namespace_Removes_Redundant_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		languagePath := filepath.Join(oldDir, "Language.php")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, languagePath, `<?php
namespace App\Presentation\ApiExternal\v3;

enum Language: string { case EN = 'en'; }
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
	public function resolve(mixed $x): string {
		if ($x instanceof Language) {
			return $x->value;
		}
		return 'fr';
	}
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(languagePath); err != nil {
			t.Fatalf("reindex language: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		propertyDir := filepath.Join(oldDir, "Property")
		controllerPropertyPath := filepath.Join(propertyDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerPropertyPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("move to subfolder: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		if err := indexerInstance.ReindexFile(controllerPropertyPath); err != nil {
			t.Fatalf("reindex moved controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush after subfolder move: %v", err)
		}

		controllerBackPath := controllerOldPath
		edit, err = handleFileMove(controllerPropertyPath, controllerBackPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("move back to original: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(controllerBackPath)
		if err != nil {
			t.Fatalf("read controller after moving back: %v", err)
		}
		got := string(b)
		if strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\Language;") {
			t.Fatalf("expected redundant use to be removed after returning to same namespace, got:\n%s", got)
		}
		if !strings.Contains(got, "namespace App\\Presentation\\ApiExternal\\v3;") {
			t.Fatalf("expected namespace to be restored, got:\n%s", got)
		}
		if !strings.Contains(got, "instanceof Language") {
			t.Fatalf("expected short instanceof usage to remain, got:\n%s", got)
		}
	})

	// Тест 1b: При перемещении enum в другой неймспейс, файлы, использующие его через instanceof без use,
	// должны получить новый use statement.
	t.Run("Same_Namespace_Enum_Instanceof_Adds_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		languageOldPath := filepath.Join(oldDir, "Language.php")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, languageOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

enum Language: string {
    case EN = 'en';
}
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
    public function resolve(mixed $x): string {
        if ($x instanceof Language) {
            return $x->value;
        }
        return 'fr';
    }
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(languageOldPath); err != nil {
			t.Fatalf("reindex language: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		newDir := filepath.Join(root, "src", "Presentation", "Api", "v4")
		languageNewPath := filepath.Join(newDir, "Language.php")
		edit, err := handleFileMove(languageOldPath, languageNewPath, "Language", "Language")
		if err != nil {
			t.Fatalf("handleFileMove failed: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		// Consumer stays in old location; it should now import the moved enum.
		controllerContent, err := os.ReadFile(controllerOldPath)
		if err != nil {
			t.Fatalf("Failed to read controller: %v", err)
		}
		controllerStr := string(controllerContent)
		if !strings.Contains(controllerStr, "use App\\Presentation\\Api\\v4\\Language;") {
			t.Fatalf("Expected use statement for moved enum Language, got:\n%s", controllerStr)
		}
		if !strings.Contains(controllerStr, "instanceof Language") {
			t.Fatalf("Expected short instanceof usage to remain, got:\n%s", controllerStr)
		}
	})

	// Тест 1c: При перемещении файла, который использует enum из того же неймспейса через short name,
	// в новом неймспейсе должен появиться use на старый неймспейс enum.
	t.Run("Move_Controller_Away_From_Same_Namespace_Enum_Adds_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		languagePath := filepath.Join(oldDir, "Language.php")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, languagePath, `<?php
namespace App\Presentation\ApiExternal\v3;

enum Language: string {
    case EN = 'en';
}
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
    public function resolve(mixed $x): string {
        if ($x instanceof Language) {
            return $x->value;
        }
        return 'fr';
    }
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(languagePath); err != nil {
			t.Fatalf("reindex language: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		newDir := filepath.Join(root, "src", "Presentation", "Api", "v4")
		controllerNewPath := filepath.Join(newDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerNewPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("handleFileMove failed: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(controllerNewPath)
		if err != nil {
			t.Fatalf("read moved controller: %v", err)
		}
		got := string(b)
		if !strings.Contains(got, "namespace App\\Presentation\\Api\\v4;") {
			t.Fatalf("expected namespace to be updated, got:\n%s", got)
		}
		if !strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\Language;") {
			t.Fatalf("expected use statement for Language from old namespace, got:\n%s", got)
		}
		if !strings.Contains(got, "instanceof Language") {
			t.Fatalf("expected short instanceof usage to remain, got:\n%s", got)
		}
	})

	t.Run("Move_Controller_To_Subfolder_Adds_Language_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		languagePath := filepath.Join(oldDir, "Language.php")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		writeFile(t, languagePath, `<?php
namespace App\Presentation\ApiExternal\v3;

enum Language: string { case EN = 'en'; }
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
    public function resolve(mixed $x): string {
        if ($x instanceof Language) {
            return $x->value;
        }
        return 'fr';
    }
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(languagePath); err != nil {
			t.Fatalf("reindex language: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		newDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property")
		controllerNewPath := filepath.Join(newDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerNewPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("handleFileMove failed: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(controllerNewPath)
		if err != nil {
			t.Fatalf("read moved controller: %v", err)
		}
		got := string(b)
		if !strings.Contains(got, "namespace App\\Presentation\\ApiExternal\\v3\\Property;") {
			t.Fatalf("expected namespace to be updated for subfolder move, got:\n%s", got)
		}
		if !strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\Language;") {
			t.Fatalf("expected use statement for Language after subfolder move, got:\n%s", got)
		}
		if !strings.Contains(got, "instanceof Language") {
			t.Fatalf("expected short instanceof usage to remain, got:\n%s", got)
		}
	})

	t.Run("Move_Controller_Does_Not_Add_Use_For_Class_Constants", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		sortFieldPath := filepath.Join(oldDir, "PropertySortField.php")
		writeFile(t, sortFieldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertySortField {
    public const Id = 'id';
}
`)
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {
    public function sort(): string {
        return PropertySortField::Id;
    }
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(sortFieldPath); err != nil {
			t.Fatalf("reindex sort field: %v", err)
		}
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		newDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property")
		controllerNewPath := filepath.Join(newDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerNewPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("handleFileMove failed: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(controllerNewPath)
		if err != nil {
			t.Fatalf("read moved controller: %v", err)
		}
		got := string(b)
		if !strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\PropertySortField;") {
			t.Fatalf("expected use for PropertySortField, got:\n%s", got)
		}
		if strings.Contains(got, "use App\\Presentation\\ApiExternal\\v3\\Id;") {
			t.Fatalf("unexpected use for constant name, got:\n%s", got)
		}
		if !strings.Contains(got, "PropertySortField::Id") {
			t.Fatalf("expected constant reference to remain, got:\n%s", got)
		}
	})

	t.Run("Move_Controller_Updates_References_In_Other_Files", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldDir := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3")
		controllerOldPath := filepath.Join(oldDir, "PropertyController.php")
		consumerPath := filepath.Join(root, "src", "Consumer.php")
		writeFile(t, controllerOldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

final class PropertyController {}
`)
		writeFile(t, consumerPath, `<?php
namespace App;

use App\Presentation\ApiExternal\v3\PropertyController;

final class Consumer {
    public function make(): PropertyController {
        return new PropertyController();
    }
}
`)

		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("start indexer: %v", err)
		}
		defer indexerInstance.Stop()
		if err := indexerInstance.ReindexFile(controllerOldPath); err != nil {
			t.Fatalf("reindex controller: %v", err)
		}
		if err := indexerInstance.ReindexFile(consumerPath); err != nil {
			t.Fatalf("reindex consumer: %v", err)
		}
		if err := indexerInstance.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}

		newDir := filepath.Join(root, "src", "Presentation", "Api", "v4")
		controllerNewPath := filepath.Join(newDir, "PropertyController.php")
		edit, err := handleFileMove(controllerOldPath, controllerNewPath, "PropertyController", "PropertyController")
		if err != nil {
			t.Fatalf("handleFileMove failed: %v", err)
		}
		applyWorkspaceEditOnDisk(t, edit)

		b, err := os.ReadFile(consumerPath)
		if err != nil {
			t.Fatalf("read consumer: %v", err)
		}
		got := string(b)
		if !strings.Contains(got, "use App\\Presentation\\Api\\v4\\PropertyController;") {
			t.Fatalf("expected consumer use to update to new namespace, got:\n%s", got)
		}
		if !strings.Contains(got, "return new PropertyController();") {
			t.Fatalf("expected short instantiation to remain, got:\n%s", got)
		}
	})

	// Тест 2: При перемещении файла, use statements для классов из СТАРОГО неймспейса не должны переписываться,
	// если эти классы не перемещались вместе с файлом.
	t.Run("Old_Namespace_Class_Updates_Use", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем исходный файл с классом, который использует класс из старого неймспейса через use
		oldDir := filepath.Join(root, "src", "Services", "v1")
		oldPath := filepath.Join(oldDir, "UserService.php")
		writeFile(t, oldPath, `<?php
namespace App\Services\v1;

use App\Services\v1\UserRepository;
use App\Services\v1\UserValidator;

class UserService {
    public function getUser($id) {
        $repo = new UserRepository();
        $validator = new UserValidator();
        
        if ($validator->validate($id)) {
            return $repo->find($id);
        }
        return null;
    }
}`)

		// Создаем классы из того же неймспейса
		writeFile(t, filepath.Join(oldDir, "UserRepository.php"), `<?php
namespace App\Services\v1;

class UserRepository {
    public function find($id) {
        return ["id" => $id, "name" => "Test"];
    }
}`)

		writeFile(t, filepath.Join(oldDir, "UserValidator.php"), `<?php
namespace App\Services\v1;

class UserValidator {
    public function validate($id) {
        return $id > 0;
    }
}`)

		// Индексируем все файлы в проекте
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()

		// Перемещаем файл в другой неймспейс
		newDir := filepath.Join(root, "src", "Services", "v2")
		newPath := filepath.Join(newDir, "UserService.php")

		// Используем buildMoveClassWorkspaceEdit напрямую с моковым символом
		symbol := &store.SymbolInfo{
			Name:     "App\\Services\\v1\\UserService",
			FilePath: oldPath,
			Line:     6,
			Col:      7,
			EndLine:  6,
			EndCol:   17,
		}

		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			[]store.UsageInfo{},
			"App\\Services\\v2\\UserService",
			"App\\Services\\v2",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		// Выводим отладочную информацию для второго теста
		t.Logf("buildMoveClassWorkspaceEdit returned %d documentChanges", len(edit.DocumentChanges))
		for i, dc := range edit.DocumentChanges {
			switch v := dc.(type) {
			case protocol.RenameFile:
				t.Logf("  DocumentChange %d: RenameFile %s -> %s", i, v.OldURI, v.NewURI)
			case protocol.TextDocumentEdit:
				t.Logf("  DocumentChange %d: TextDocumentEdit for %s with %d edits", i, v.TextDocument.URI, len(v.Edits))
			default:
				t.Logf("  DocumentChange %d: Unknown type %T", i, dc)
			}
		}

		// Добавляем RenameFile операцию для перемещения файла, если её нет
		hasRename := false
		for _, dc := range edit.DocumentChanges {
			if _, ok := dc.(protocol.RenameFile); ok {
				hasRename = true
				break
			}
		}
		if !hasRename {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(pathToURI(oldPath)),
					NewURI: protocol.DocumentUri(pathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что use statements обновлены
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		// Должен быть обновлен неймспейс
		if !strings.Contains(contentStr, "namespace App\\Services\\v2;") {
			t.Errorf("Expected namespace to be updated to App\\Services\\v2, got:\n%s", contentStr)
		}

		// Use statements должны оставаться указывать на старый неймспейс (классы не перемещались)
		if !strings.Contains(contentStr, "use App\\Services\\v1\\UserRepository;") {
			t.Errorf("Expected use statement for UserRepository to remain in old namespace, got:\n%s", contentStr)
		}

		if !strings.Contains(contentStr, "use App\\Services\\v1\\UserValidator;") {
			t.Errorf("Expected use statement for UserValidator to remain in old namespace, got:\n%s", contentStr)
		}

		t.Logf("Test passed! Content:\n%s", contentStr)
	})

	// Тест 3: При перемещении файла, избыточные use statements для классов из того же неймспейса должны удаляться
	t.Run("Redundant_Use_Statements_Removed", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем исходный файл с избыточными use statements для классов из того же файла
		oldDir := filepath.Join(root, "src", "Models", "v1")
		oldPath := filepath.Join(oldDir, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models\v1;

use App\Models\v1\UserRepository; // Избыточный use - класс из того же файла
use App\Services\LogService;      // Не избыточный - класс из другого неймспейса

class User {
    public function getData($id) {
        $repo = new UserRepository();
        $logger = new LogService();
        
        return $logger->log($repo->find($id));
    }
}

class UserRepository {
    public function find($id) {
        return ["id" => $id];
    }
}`)

		// Создаем LogService в другом неймспейсе
		writeFile(t, filepath.Join(root, "src", "Services", "LogService.php"), `<?php
namespace App\Services;

class LogService {
    public function log($data) {
        return ["logged" => true, "data" => $data];
    }
}`)

		// Индексируем все файлы в проекте
		indexerInstance = createTestIndexer(t, root)
		if err := indexerInstance.Start(); err != nil {
			t.Fatalf("Failed to start indexer: %v", err)
		}
		defer indexerInstance.Stop()

		// Перемещаем файл в другой неймспейс
		newDir := filepath.Join(root, "src", "Models", "v2")
		newPath := filepath.Join(newDir, "User.php")

		// Используем buildMoveClassWorkspaceEdit напрямую с моковым символом
		symbol := &store.SymbolInfo{
			Name:     "App\\Models\\v1\\User",
			FilePath: oldPath,
			Line:     8,
			Col:      7,
			EndLine:  8,
			EndCol:   11,
		}

		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			[]store.UsageInfo{},
			"App\\Models\\v2\\User",
			"App\\Models\\v2",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		// Выводим отладочную информацию для третьего теста
		t.Logf("buildMoveClassWorkspaceEdit returned %d documentChanges", len(edit.DocumentChanges))
		for i, dc := range edit.DocumentChanges {
			switch v := dc.(type) {
			case protocol.RenameFile:
				t.Logf("  DocumentChange %d: RenameFile %s -> %s", i, v.OldURI, v.NewURI)
			case protocol.TextDocumentEdit:
				t.Logf("  DocumentChange %d: TextDocumentEdit for %s with %d edits", i, v.TextDocument.URI, len(v.Edits))
			default:
				t.Logf("  DocumentChange %d: Unknown type %T", i, dc)
			}
		}

		// Добавляем RenameFile операцию для перемещения файла, если её нет
		hasRename := false
		for _, dc := range edit.DocumentChanges {
			if _, ok := dc.(protocol.RenameFile); ok {
				hasRename = true
				break
			}
		}
		if !hasRename {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(pathToURI(oldPath)),
					NewURI: protocol.DocumentUri(pathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что избыточные use statements удалены
		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		// Должен быть обновлен неймспейс
		if !strings.Contains(contentStr, "namespace App\\Models\\v2;") {
			t.Errorf("Expected namespace to be updated to App\\Models\\v2, got:\n%s", contentStr)
		}

		// Избыточный use statement должен быть удален
		if strings.Contains(contentStr, "use App\\Models\\v2\\UserRepository;") {
			t.Errorf("Expected redundant use statement for UserRepository to be removed, got:\n%s", contentStr)
		}

		// Неизбыточный use statement должен остаться и быть обновленным
		if !strings.Contains(contentStr, "use App\\Services\\LogService;") {
			t.Errorf("Expected non-redundant use statement for LogService to remain, got:\n%s", contentStr)
		}

		// Использование класса из того же файла должно остаться коротким
		if !strings.Contains(contentStr, "$repo = new UserRepository()") {
			t.Errorf("Expected UserRepository to be used as short name, got:\n%s", contentStr)
		}

		t.Logf("Test passed! Content:\n%s", contentStr)
	})
}
