package indexer

import (
	"strings"
	"testing"
)

// Exact position lookup must not fall back to a nearby declaration; the loose
// lookup stays available for refactoring entry points.
func TestGetSymbolAtExactPositionDoesNotGuess(t *testing.T) {
	dir := t.TempDir()
	src := `<?php
namespace App;
class Foo {
    public function bar(): void {
        $x = 1;
    }
}
`
	path := writePHPFile(t, dir, "Foo.php", src)

	idx := newCrossFileIndexer(t, dir)

	lines := strings.Split(src, "\n")
	methodLine := -1
	for i, l := range lines {
		if strings.Contains(l, "bar") {
			methodLine = i
			break
		}
	}
	if methodLine < 0 {
		t.Fatal("bar not found")
	}
	methodCol := strings.Index(lines[methodLine], "bar")

	sym, err := idx.GetSymbolAtExactPosition(path, methodLine, methodCol)
	if err != nil || sym == nil || sym.Name != "App\\Foo::bar" {
		t.Fatalf("exact lookup on the method name = %+v, %v; want App\\Foo::bar", sym, err)
	}

	// Inside the body, on no symbol name.
	bodyLine, bodyCol := methodLine+1, strings.Index(lines[methodLine+1], "$x")+3
	if _, err := idx.GetSymbolAtExactPosition(path, bodyLine, bodyCol); err == nil {
		t.Fatal("exact lookup in a method body must not return a symbol")
	}

	// The coarse fallback still serves code actions and move-class.
	if sym, err := idx.GetSymbolAtPosition(path, bodyLine, bodyCol); err != nil || sym == nil {
		t.Fatalf("loose lookup = %+v, %v; want the nearest declaration", sym, err)
	}
}
