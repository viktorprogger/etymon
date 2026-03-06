package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPSR4_Validation_Multiple_Dirs(t *testing.T) {
	// Тест: PSR-4 с несколькими директориями для одного префикса
	t.Run("Multiple_Dirs_Same_Prefix", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root

		// Создаем composer.json с несколькими директориями для одного префикса
		composerContent := `{
			"autoload": {
				"psr-4": {
					"App\\": ["src/", "lib/"]
				}
			}
		}`
		writeFile(t, filepath.Join(root, "composer.json"), composerContent)

		// Создаем файл в src/
		srcPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, srcPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		// Проверяем валидацию для файла в src/
		valid, err := validatePSR4Compliance(srcPath, "App\\Models\\User")
		if err != nil {
			t.Fatalf("PSR-4 validation failed: %v", err)
		}
		if !valid {
			t.Error("Expected PSR-4 validation to pass for src/ file")
		}

		// Создаем файл в lib/
		libPath := filepath.Join(root, "lib", "Services", "AuthService.php")
		writeFile(t, libPath, `<?php
namespace App\Services;

class AuthService {
    public function auth() {
        return "auth";
    }
}`)

		// Проверяем валидацию для файла в lib/
		valid, err = validatePSR4Compliance(libPath, "App\\Services\\AuthService")
		if err != nil {
			t.Fatalf("PSR-4 validation failed: %v", err)
		}
		if !valid {
			t.Error("Expected PSR-4 validation to pass for lib/ file")
		}

		// Проверяем невалидный путь
		invalidPath := filepath.Join(root, "wrong", "Models", "User.php")
		writeFile(t, invalidPath, `<?php
namespace App\Models;

class User {
}`)

		valid, err = validatePSR4Compliance(invalidPath, "App\\Models\\User")
		if err == nil {
			t.Error("Expected PSR-4 validation to fail for wrong path")
		}
		if valid {
			t.Error("Expected PSR-4 validation to return false for wrong path")
		}

		// Проверяем, что в ошибке указаны все возможные пути
		errMsg := err.Error()
		if !strings.Contains(errMsg, "src/") || !strings.Contains(errMsg, "lib/") {
			t.Errorf("Expected error to mention both possible paths, got: %s", errMsg)
		}
	})

	// Тест: PSR-4 с одним префиксом и одной директорией
	t.Run("Single_Dir_Single_Prefix", func(t *testing.T) {
		root := t.TempDir()
		workspaceRoot = root

		// Создаем обычный composer.json
		composerContent := `{
			"autoload": {
				"psr-4": {
					"App\\": "src/"
				}
			}
		}`
		writeFile(t, filepath.Join(root, "composer.json"), composerContent)

		// Создаем правильный файл
		correctPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, correctPath, `<?php
namespace App\Models;

class User {
}`)

		// Проверяем валидацию
		valid, err := validatePSR4Compliance(correctPath, "App\\Models\\User")
		if err != nil {
			t.Fatalf("PSR-4 validation failed: %v", err)
		}
		if !valid {
			t.Error("Expected PSR-4 validation to pass")
		}

		// Проверяем неправильный путь
		wrongPath := filepath.Join(root, "lib", "Models", "User.php")
		writeFile(t, wrongPath, `<?php
namespace App\Models;

class User {
}`)

		valid, err = validatePSR4Compliance(wrongPath, "App\\Models\\User")
		if err == nil {
			t.Error("Expected PSR-4 validation to fail for wrong path")
		}
		if valid {
			t.Error("Expected PSR-4 validation to return false for wrong path")
		}
	})
}
