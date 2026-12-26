package indexer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFR5NestedRootSelectionSharedAndPerFolder(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "workspace")
	child := filepath.Join(parent, "packages", "child")
	siblingPrefix := filepath.Join(base, "workspace-sibling")
	for _, dir := range []string{parent, child, siblingPrefix} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	parentSpelling := filepath.Join(parent, ".", "..", "workspace")
	childSpelling := filepath.Join(child, ".")
	fileInChild := filepath.Join(child, "src", "File.php")
	fileInParent := filepath.Join(parent, "src", "File.php")
	fileInSibling := filepath.Join(siblingPrefix, "File.php")

	modes := []struct {
		name            string
		outsideFallback string
		m               *Manager
	}{
		{
			name:            "shared",
			outsideFallback: parent,
			m: &Manager{
				mode: ModeShared,
				sharedIndexer: &Indexer{
					workspaceRoots: []string{parentSpelling, childSpelling},
				},
			},
		},
		{
			name:            "perFolder",
			outsideFallback: "",
			m: &Manager{
				mode: ModePerFolder,
				indexers: map[string]*Indexer{
					parentSpelling: {},
					childSpelling:  {},
				},
			},
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			assertRoot := func(label, file, want string) {
				t.Helper()
				if want != "" {
					want = filepath.Clean(want)
				}
				for i := 0; i < 100; i++ {
					if got := tc.m.GetRootForFile(file); got != want {
						t.Fatalf("%s: GetRootForFile(%q) = %q, want %q", label, file, got, want)
					}
				}
			}
			assertRoot("child nested", fileInChild, child)
			assertRoot("parent sibling", fileInParent, parent)
			assertRoot("sibling prefix boundary", fileInSibling, tc.outsideFallback)

			if idx := tc.m.GetIndexerForFile(fileInChild); idx == nil {
				t.Fatalf("%s: GetIndexerForFile(%q) = nil, want nested indexer", tc.name, fileInChild)
			} else if tc.name == "perFolder" && idx != tc.m.indexers[childSpelling] {
				t.Fatalf("%s: GetIndexerForFile(%q) selected wrong indexer", tc.name, fileInChild)
			}
		})
	}
}

func TestFR5SharedOutsideRootKeepsFirstNormalizedFallback(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "a")
	rootB := filepath.Join(base, "b")
	m := &Manager{
		mode:          ModeShared,
		sharedIndexer: &Indexer{workspaceRoots: []string{filepath.Join(rootA, "."), rootB}},
	}
	if got := m.GetRootForFile(filepath.Join(base, "outside", "File.php")); got != filepath.Clean(rootA) {
		t.Fatalf("shared outside-root fallback = %q, want %q", got, filepath.Clean(rootA))
	}
	if got := (&Manager{mode: ModePerFolder, indexers: map[string]*Indexer{rootA: {}}}).GetRootForFile(filepath.Join(base, "outside", "File.php")); got != "" {
		t.Fatalf("per-folder outside-root = %q, want empty", got)
	}
}
