package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMoveClass_Positive_UnrelatedFunctionAndConstGroupImportsPreserved(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "New", "Consumer.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App\\New;\n"+
		"use function App\\New\\{helper as h};\n"+
		"use const App\\New\\{LIMIT as L};\n"+
		"function run(\\App\\Foo $f){ return h()+L; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App\\New")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"use function App\\New\\{helper as h};",
		"use const App\\New\\{LIMIT as L};",
	} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("expected unrelated import %q preserved exactly once, got: %q", want, got)
		}
	}
}
