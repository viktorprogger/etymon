package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/store"
)

func resolveRenamedPath(t *testing.T, wsEdit *protocol.WorkspaceEdit, originalPath string) string {
	t.Helper()
	if wsEdit == nil {
		return originalPath
	}
	originalPath = filepath.Clean(originalPath)
	for _, dc := range wsEdit.DocumentChanges {
		rf, ok := dc.(protocol.RenameFile)
		if !ok {
			continue
		}
		oldPath, err := uriToPath(string(rf.OldURI))
		if err != nil {
			continue
		}
		newPath, err := uriToPath(string(rf.NewURI))
		if err != nil {
			continue
		}
		if filepath.Clean(oldPath) == originalPath {
			return filepath.Clean(newPath)
		}
	}
	return originalPath
}

func usageForNthSubstring(t *testing.T, filePath string, content string, substr string, n int) store.UsageInfo {
	t.Helper()
	if n <= 0 {
		n = 1
	}
	idx := -1
	searchFrom := 0
	for i := 0; i < n; i++ {
		at := strings.Index(content[searchFrom:], substr)
		if at < 0 {
			t.Fatalf("substring %q occurrence %d not found in %s", substr, n, filePath)
		}
		idx = searchFrom + at
		searchFrom = idx + len(substr)
	}

	before := content[:idx]
	line := strings.Count(before, "\n") + 1
	col := idx
	if lastNL := strings.LastIndex(before, "\n"); lastNL >= 0 {
		col = idx - lastNL - 1
	}
	endCol := col + len(substr)
	return store.UsageInfo{FilePath: filePath, Line: line, Col: col, EndLine: line, EndCol: endCol}
}

func usageForTokenInLine(t *testing.T, filePath string, content string, lineNeedle string, token string, occurrence int) store.UsageInfo {
	t.Helper()
	if occurrence <= 0 {
		occurrence = 1
	}
	idxLine := strings.Index(content, lineNeedle)
	if idxLine < 0 {
		t.Fatalf("line needle %q not found in %s", lineNeedle, filePath)
	}
	lineStart := strings.LastIndex(content[:idxLine], "\n") + 1
	lineEndRel := strings.Index(content[lineStart:], "\n")
	lineEnd := len(content)
	if lineEndRel >= 0 {
		lineEnd = lineStart + lineEndRel
	}
	lineText := content[lineStart:lineEnd]
	idxTok := -1
	searchFrom := 0
	for i := 0; i < occurrence; i++ {
		at := strings.Index(lineText[searchFrom:], token)
		if at < 0 {
			t.Fatalf("token %q occurrence %d not found on line containing %q in %s", token, occurrence, lineNeedle, filePath)
		}
		idxTok = searchFrom + at
		searchFrom = idxTok + len(token)
	}
	beforeLineStart := content[:lineStart]
	line := strings.Count(beforeLineStart, "\n") + 1
	col := idxTok
	endCol := col + len(token)
	return store.UsageInfo{FilePath: filePath, Line: line, Col: col, EndLine: line, EndCol: endCol}
}

func TestNamespaceUpdate_Logic(t *testing.T) {
	// Тест 1: PSR-4 файл - неймспейс должен обновиться
	t.Run("PSR4_File_Should_Update", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		// Создаем PSR-4 файл
		oldPath := filepath.Join(root, "src", "Models", "User.php")
		content := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`
		writeFile(t, oldPath, content)

		// Вызываем buildMoveClassWorkspaceEdit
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
			[]store.UsageInfo{},
			"App\\Services\\Customer",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Проверяем, что есть изменения
		if len(edit.DocumentChanges) == 0 {
			t.Error("Expected document changes, got none")
		}

		// Применяем изменения к старому файлу
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что неймспейс обновился в старом файле
		updatedPath := resolveRenamedPath(t, edit, oldPath)
		updatedContent, err := os.ReadFile(updatedPath)
		if err != nil {
			t.Fatalf("Failed to read updated file: %v", err)
		}

		if !strings.Contains(string(updatedContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to be updated to App\\Services, got: %s", string(updatedContent))
		}

		if !strings.Contains(string(updatedContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(updatedContent))
		}
	})

	// Тест 2: Неймспейс уже правильный - не должен обновляться
	t.Run("Correct_Namespace_Should_Skip", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root

		// Создаем файл с правильным неймспейсом
		oldPath := filepath.Join(root, "Test.php")
		content := `<?php
namespace App\Services;

class TestClass {
    public function test() {
        return "test";
    }
}`
		writeFile(t, oldPath, content)

		// Вызываем buildMoveClassWorkspaceEdit с тем же неймспейсом
		newPath := filepath.Join(root, "NewTest.php")
		edit, err := buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Services\\TestClass",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   16,
			},
			[]store.UsageInfo{},
			"App\\Services\\TestClass",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что неймспейс не изменился
		updatedPath := resolveRenamedPath(t, edit, oldPath)
		updatedContent, err := os.ReadFile(updatedPath)
		if err != nil {
			t.Fatalf("Failed to read updated file: %v", err)
		}

		if !strings.Contains(string(updatedContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to remain App\\Services, got: %s", string(updatedContent))
		}
	})

	// Тест 3: Изменение только неймспейса - короткие имена не должны меняться
	t.Run("Namespace_Only_Short_Names_Unchanged", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":""}}}`)

		// Создаем файл с использованием класса
		oldPath := filepath.Join(root, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		// Создаем файл, который использует класс
		usePath := filepath.Join(root, "Controller.php")
		writeFile(t, usePath, `<?php
namespace App;

use App\Models\User;
use App\Models\User as UserModel;

class Controller {
    public function getUser(): User {
        $user = new User();
        $model = new UserModel();
        return $user;
    }
}`)

		// Вызываем buildMoveClassWorkspaceEdit - меняем только неймспейс
		newPath := filepath.Join(root, "Services", "User.php")
		useContentBytes, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("read use file: %v", err)
		}
		useContent := string(useContentBytes)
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
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User;", 1),
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User as UserModel;", 1),
				usageForTokenInLine(t, usePath, useContent, "public function getUser(): User", "User", 2),
				usageForTokenInLine(t, usePath, useContent, "$user = new User();", "User", 1),
				usageForTokenInLine(t, usePath, useContent, "$model = new UserModel();", "UserModel", 1),
			},
			"App\\Services\\User",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что в использующем файле короткие имена не изменились
		updatedContent, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("Failed to read updated use file: %v", err)
		}

		content := string(updatedContent)

		// use statements должны обновиться (полные имена)
		if !strings.Contains(content, "use App\\Services\\User") {
			t.Errorf("Expected use statement to be updated to App\\Services\\User, got: %s", content)
		}
		if !strings.Contains(content, "use App\\Services\\User as UserModel") {
			t.Errorf("Expected aliased use statement to be updated to App\\Services\\User, got: %s", content)
		}

		// Но короткие имена должны остаться теми же
		if !strings.Contains(content, "function getUser(): User") {
			t.Errorf("Expected short name 'User' to remain unchanged in type hint, got: %s", content)
		}
		if !strings.Contains(content, "new User()") {
			t.Errorf("Expected short name 'User' to remain unchanged in instantiation, got: %s", content)
		}
		if !strings.Contains(content, "new UserModel()") {
			t.Errorf("Expected short name 'UserModel' to remain unchanged in instantiation, got: %s", content)
		}
	})

	// Тест 4: Изменение только имени класса - короткие имена должны обновиться
	t.Run("Class_Only_Short_Names_Changed", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":""}}}`)

		// Создаем файл с использованием класса
		oldPath := filepath.Join(root, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		// Создаем файл, который использует класс
		usePath := filepath.Join(root, "Controller.php")
		writeFile(t, usePath, `<?php
namespace App;

use App\Models\User;
use App\Models\User as UserModel;

class Controller {
    public function getUser(): User {
        $user = new User();
        $model = new UserModel();
        return $user;
    }
}`)

		// Вызываем buildMoveClassWorkspaceEdit - меняем только имя класса
		newPath := filepath.Join(root, "Customer.php")
		useContentBytes, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("read use file: %v", err)
		}
		useContent := string(useContentBytes)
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
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User;", 1),
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User as UserModel;", 1),
				usageForTokenInLine(t, usePath, useContent, "public function getUser(): User", "User", 2),
				usageForTokenInLine(t, usePath, useContent, "$user = new User();", "User", 1),
				usageForTokenInLine(t, usePath, useContent, "$model = new UserModel();", "UserModel", 1),
			},
			"App\\Models\\Customer",
			"App\\Models",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		// Применяем изменения
		applyWorkspaceEditOnDisk(t, edit)

		// Проверяем, что в использующем файле короткие имена изменились
		updatedContent, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("Failed to read updated use file: %v", err)
		}

		content := string(updatedContent)

		// use statements должны обновиться
		if !strings.Contains(content, "use App\\Models\\Customer") {
			t.Errorf("Expected use statement to be updated to App\\Models\\Customer, got: %s", content)
		}
		if !strings.Contains(content, "use App\\Models\\Customer as UserModel") {
			t.Errorf("Expected aliased use statement to be updated to App\\Models\\Customer, got: %s", content)
		}

		// Короткие имена тоже должны обновиться
		if !strings.Contains(content, "function getUser(): Customer") {
			t.Errorf("Expected short name to change to 'Customer' in type hint, got: %s", content)
		}
		if !strings.Contains(content, "new Customer()") {
			t.Errorf("Expected short name to change to 'Customer' in instantiation, got: %s", content)
		}
		// Алиас должен остаться тем же
		if !strings.Contains(content, "new UserModel()") {
			t.Errorf("Expected alias 'UserModel' to remain unchanged, got: %s", content)
		}
	})
}
