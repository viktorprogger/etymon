package indexer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewManagerPerFolderUsesConfiguredDBPath(t *testing.T) {
	root := t.TempDir()
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	customPath := filepath.Join(t.TempDir(), "custom", "index.db")
	defaultPath := getDefaultDBPath(root)
	if _, err := os.Stat(defaultPath); !os.IsNotExist(err) {
		t.Fatalf("default database path already exists or could not be checked: %s (%v)", defaultPath, err)
	}

	manager, err := NewManager(ManagerConfig{
		Mode:           ModePerFolder,
		WorkspaceRoots: []string{root},
		RootPath:       root,
		DBPath:         customPath,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer manager.Stop()

	if _, err := os.Stat(customPath); err != nil {
		t.Fatalf("configured database was not created at %s: %v", customPath, err)
	}
	if _, err := os.Stat(defaultPath); !os.IsNotExist(err) {
		t.Fatalf("per-folder manager used default database path %s: %v", defaultPath, err)
	}
}
