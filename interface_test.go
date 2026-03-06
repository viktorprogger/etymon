package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/etymon/internal/indexer"
)

func TestRename_InterfaceTypeHints(t *testing.T) {
	// Создаем временную директорию
	tmpDir, err := os.MkdirTemp("", "php-lsp-interface-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Создаем тестовые файлы
	userFile := filepath.Join(tmpDir, "User.php")
	userContent := `<?php
namespace App\Models;

class User implements UserInterface {
    public function save() {
        return $this;
    }
}
`
	if err := os.WriteFile(userFile, []byte(userContent), 0644); err != nil {
		t.Fatalf("failed to write User.php: %v", err)
	}

	interfaceFile := filepath.Join(tmpDir, "UserInterface.php")
	interfaceContent := `<?php
namespace App\Contracts;

use App\Models\User;

interface UserInterface {
    public function save(): User;
    public function findUser(User $user): User;
}
`
	if err := os.WriteFile(interfaceFile, []byte(interfaceContent), 0644); err != nil {
		t.Fatalf("failed to write UserInterface.php: %v", err)
	}

	serviceFile := filepath.Join(tmpDir, "UserService.php")
	serviceContent := `<?php
namespace App\Services;

use App\Models\User;
use App\Contracts\UserInterface;

class UserService {
    // Type hints в интерфейсе
    public function processInterface(UserInterface $user): UserInterface {
        return $user;
    }
    
    // Type hint с классом
    public function processClass(User $user): User {
        return $user;
    }
    
    // Type hint с импортированным интерфейсом
    public function findUser(): UserInterface {
        return new User();
    }
}
`
	if err := os.WriteFile(serviceFile, []byte(serviceContent), 0644); err != nil {
		t.Fatalf("failed to write UserService.php: %v", err)
	}

	// Создаем индексер
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: tmpDir,
		DBPath:   filepath.Join(tmpDir, "test.db"),
	})
	if err != nil {
		t.Fatalf("failed to create indexer: %v", err)
	}

	// Индексируем файлы
	if err := idx.ReindexFile(userFile); err != nil {
		t.Fatalf("failed to index User.php: %v", err)
	}

	if err := idx.ReindexFile(interfaceFile); err != nil {
		t.Fatalf("failed to index UserInterface.php: %v", err)
	}

	if err := idx.ReindexFile(serviceFile); err != nil {
		t.Fatalf("failed to index UserService.php: %v", err)
	}

	// Flush batch writes to ensure data is in DB
	if err := idx.Flush(); err != nil {
		t.Fatalf("failed to flush indexer: %v", err)
	}

	// Проверяем ссылки на класс User
	refs, err := idx.FindReferences("App\\Models\\User")
	if err != nil {
		t.Fatalf("failed to find references: %v", err)
	}

	t.Logf("Found %d references to App\\Models\\User:", len(refs))
	for i, ref := range refs {
		content, _ := os.ReadFile(ref.FilePath)
		lines := strings.Split(string(content), "\n")
		if ref.Line-1 < len(lines) {
			line := lines[ref.Line-1]
			if ref.Col < len(line) && ref.EndCol <= len(line) {
				text := line[ref.Col:ref.EndCol]
				t.Logf("%d: %q at %s:%d:%d-%d:%d",
					i, text, filepath.Base(ref.FilePath), ref.Line, ref.Col, ref.EndLine, ref.EndCol)
			}
		}
	}

	// Проверяем ссылки на интерфейс UserInterface
	interfaceRefs, err := idx.FindReferences("App\\Contracts\\UserInterface")
	if err != nil {
		t.Fatalf("failed to find interface references: %v", err)
	}

	t.Logf("Found %d references to App\\Contracts\\UserInterface:", len(interfaceRefs))
	for i, ref := range interfaceRefs {
		content, _ := os.ReadFile(ref.FilePath)
		lines := strings.Split(string(content), "\n")
		if ref.Line-1 < len(lines) {
			line := lines[ref.Line-1]
			if ref.Col < len(line) && ref.EndCol <= len(line) {
				text := line[ref.Col:ref.EndCol]
				t.Logf("%d: %q at %s:%d:%d-%d:%d",
					i, text, filepath.Base(ref.FilePath), ref.Line, ref.Col, ref.EndLine, ref.EndCol)
			}
		}
	}

	// Ожидаем найти ссылки на User в интерфейсе
	var foundUserInInterface bool
	for _, ref := range refs {
		if strings.Contains(ref.FilePath, "UserInterface.php") {
			foundUserInInterface = true
			t.Logf("Found User reference in interface at line %d", ref.Line)
		}
	}

	if !foundUserInInterface {
		t.Error("Expected to find User references in interface file")
	}

	// Ожидаем найти ссылки на UserInterface в сервисе
	var foundInterfaceInService bool
	for _, ref := range interfaceRefs {
		if strings.Contains(ref.FilePath, "UserService.php") {
			foundInterfaceInService = true
			t.Logf("Found UserInterface reference in service at line %d", ref.Line)
		}
	}

	if !foundInterfaceInService {
		t.Error("Expected to find UserInterface references in service file")
	}
}
