package indexer

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMapWorktreePath(t *testing.T) {
	tempDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tempDir); err == nil {
		tempDir = resolved
	}

	mainRepo := filepath.Join(tempDir, "main-repo")
	worktreeDir := filepath.Join(tempDir, "worktree")

	err := os.MkdirAll(mainRepo, 0755)
	if err != nil {
		t.Fatalf("Failed to create main repo: %v", err)
	}

	runCmd := func(dir string, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		return cmd.Run()
	}

	if err := runCmd(mainRepo, "git", "init"); err != nil {
		t.Fatalf("Failed to init git repo: %v", err)
	}

	if err := runCmd(mainRepo, "git", "config", "user.email", "test@example.com"); err != nil {
		t.Fatalf("Failed to config git: %v", err)
	}

	if err := runCmd(mainRepo, "git", "config", "user.name", "Test User"); err != nil {
		t.Fatalf("Failed to config git: %v", err)
	}

	testFile := filepath.Join(mainRepo, "testo.php")
	if err := os.WriteFile(testFile, []byte("<?php echo 'test';"), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	if err := runCmd(mainRepo, "git", "add", "testo.php"); err != nil {
		t.Fatalf("Failed to add file: %v", err)
	}

	if err := runCmd(mainRepo, "git", "commit", "-m", "Initial commit"); err != nil {
		t.Fatalf("Failed to commit: %v", err)
	}

	if err := runCmd(mainRepo, "git", "worktree", "add", worktreeDir); err != nil {
		t.Fatalf("Failed to add worktree: %v", err)
	}

	defer func() {
		runCmd(mainRepo, "git", "worktree", "remove", worktreeDir)
	}()

	nestedDir := filepath.Join(worktreeDir, "src", "Modules")
	if err := os.MkdirAll(nestedDir, 0755); err != nil {
		t.Fatalf("Failed to create nested dir: %v", err)
	}

	nestedFile := filepath.Join(nestedDir, "Client.php")
	if err := os.WriteFile(nestedFile, []byte("<?php echo 'nested';"), 0644); err != nil {
		t.Fatalf("Failed to create nested file: %v", err)
	}

	if err := runCmd(worktreeDir, "git", "add", "src/Modules/Client.php"); err != nil {
		t.Fatalf("Failed to add nested file: %v", err)
	}

	if err := runCmd(worktreeDir, "git", "commit", "-m", "Add nested file"); err != nil {
		t.Fatalf("Failed to commit nested file: %v", err)
	}

	tests := []struct {
		name        string
		filePath    string
		roots       []string
		expected    string
		shouldMatch bool
	}{
		{
			name:        "git worktree path mapping",
			filePath:    filepath.Join(worktreeDir, "testo.php"),
			roots:       []string{mainRepo},
			expected:    filepath.Join(mainRepo, "testo.php"),
			shouldMatch: true,
		},
		{
			name:        "git worktree with nested path",
			filePath:    nestedFile,
			roots:       []string{mainRepo},
			expected:    filepath.Join(mainRepo, "src", "Modules", "Client.php"),
			shouldMatch: true,
		},
		{
			name:        "non-worktree path",
			filePath:    filepath.Join(mainRepo, "testo.php"),
			roots:       []string{mainRepo},
			expected:    "",
			shouldMatch: false,
		},
		{
			name:        "worktree path with no matching root",
			filePath:    filepath.Join(worktreeDir, "testo.php"),
			roots:       []string{filepath.Join(tempDir, "other-repo")},
			expected:    "",
			shouldMatch: false,
		},
		{
			name:        "malformed worktree path",
			filePath:    filepath.Join(tempDir, "nonexistent", "file.php"),
			roots:       []string{mainRepo},
			expected:    "",
			shouldMatch: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := &Manager{
				indexers: make(map[string]*Indexer),
			}

			for _, root := range tt.roots {
				mgr.indexers[root] = &Indexer{}
			}

			result := mgr.mapWorktreePath(tt.filePath)

			if tt.shouldMatch {
				// First try to normalize both paths if they exist
				normalizedResult := result
				normalizedExpected := tt.expected

				if _, err := os.Stat(result); err == nil {
					if resolved, err := filepath.EvalSymlinks(result); err == nil {
						normalizedResult = resolved
					}
				}

				if _, err := os.Stat(tt.expected); err == nil {
					if resolved, err := filepath.EvalSymlinks(tt.expected); err == nil {
						normalizedExpected = resolved
					}
				}

				// If still different after normalization, try cleaning
				if normalizedResult != normalizedExpected {
					normalizedResult = filepath.Clean(normalizedResult)
					normalizedExpected = filepath.Clean(normalizedExpected)
				}

				if normalizedResult != normalizedExpected {
					t.Errorf("mapWorktreePath() = %v, want %v", result, tt.expected)
					t.Logf("filePath: %s", tt.filePath)
					t.Logf("roots: %v", tt.roots)
					t.Logf("normalized result: %s", normalizedResult)
					t.Logf("normalized expected: %s", normalizedExpected)
				}
			} else {
				if result != "" {
					t.Errorf("mapWorktreePath() should return empty string for non-matching path, got %v", result)
				}
			}
		})
	}
}

func TestGetIndexerForFileWithWorktree(t *testing.T) {
	t.Skip("Skipping git worktree test - requires actual git worktree setup")
}
