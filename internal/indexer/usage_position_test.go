package indexer

import (
	"strings"
	"testing"
)

// The index stores usage columns 0-based (tree-sitter columns) while lines are
// 1-based. An LSP position is 0-based for both, so a request on the character
// right after an identifier must still resolve that identifier, and a request
// on the character right before it must not.
func TestGetSymbolAtPositionUsageColumnBoundaries(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Foo.php", `<?php
namespace App;
class Foo {
    public static function bar(): void {}
}
`)
	src := `<?php
use App\Foo;
Foo::bar();
`
	caller := writePHPFile(t, dir, "caller.php", src)

	idx := newCrossFileIndexer(t, dir)
	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}

	line := -1
	for i, l := range strings.Split(src, "\n") {
		if strings.Contains(l, "bar") {
			line = i
			break
		}
	}
	if line < 0 {
		t.Fatal("bar not found in source")
	}
	start := strings.Index(strings.Split(src, "\n")[line], "bar")

	tests := []struct {
		name    string
		col     int
		wantHit bool
	}{
		{"first character", start, true},
		{"last character", start + len("bar") - 1, true},
		{"right after the identifier", start + len("bar"), true},
		{"right before the identifier", start - 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sym, err := idx.GetSymbolAtPosition(caller, line, tt.col)
			hit := err == nil && sym != nil && sym.Name == "App\\Foo::bar"
			if hit != tt.wantHit {
				t.Fatalf("GetSymbolAtPosition(line %d, col %d) hit=%v (sym=%+v, err=%v), want hit=%v",
					line, tt.col, hit, sym, err, tt.wantHit)
			}
		})
	}
}
