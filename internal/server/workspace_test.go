package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsPathWithinWorkspace(t *testing.T) {
	tests := []struct {
		name          string
		path          string
		workspaceRoot string
		want          bool
	}{
		{
			name:          "exact root match",
			path:          "/workspace/src/Foo.php",
			workspaceRoot: "/workspace",
			want:          true,
		},
		{
			name:          "path equal to root",
			path:          "/workspace",
			workspaceRoot: "/workspace",
			want:          true,
		},
		{
			name:          "false prefix match (evil dir)",
			path:          "/workspace-evil/src/Foo.php",
			workspaceRoot: "/workspace",
			want:          false,
		},
		{
			name:          "sibling directory",
			path:          "/other/Foo.php",
			workspaceRoot: "/workspace",
			want:          false,
		},
		{
			name:          "empty workspace root",
			path:          "/workspace/src/Foo.php",
			workspaceRoot: "",
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isPathWithinWorkspace(tt.path, tt.workspaceRoot)
			if got != tt.want {
				t.Errorf("isPathWithinWorkspace(%q, %q) = %v, want %v", tt.path, tt.workspaceRoot, got, tt.want)
			}
		})
	}
}

func TestWalkAndReindex_ShortFilename(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a short-named file (less than 4 chars) that should not cause panic.
	shortFile := filepath.Join(tmpDir, "a")
	if err := os.WriteFile(shortFile, []byte("content"), 0o644); err != nil {
		t.Fatalf("failed to write short file: %v", err)
	}

	// Create a PHP file alongside it.
	phpFile := filepath.Join(tmpDir, "Test.php")
	if err := os.WriteFile(phpFile, []byte("<?php class Test {}"), 0o644); err != nil {
		t.Fatalf("failed to write php file: %v", err)
	}

	srv := newTestServerForRoot(t, tmpDir)
	startServerIndexer(t, srv)

	// This must not panic.
	if err := srv.walkAndReindex(tmpDir); err != nil {
		t.Fatalf("walkAndReindex returned unexpected error: %v", err)
	}
}
