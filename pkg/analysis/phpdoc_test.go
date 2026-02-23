package analysis

import "testing"

func TestFindPhpDocEditsForSymbol_FullyQualifiedAndShort(t *testing.T) {
	src := []byte("<?php\nnamespace App;\nuse A\\Foo;\n/** @var \\A\\Foo $a */\n/** @return Foo */\n")

	edits := FindPhpDocEditsForSymbol(src, "A\\Foo", "A\\Bar")
	if len(edits) < 2 {
		t.Fatalf("expected at least 2 edits, got %d", len(edits))
	}

	seenFQN := false
	seenShort := false
	for _, e := range edits {
		if e.Start < 0 || e.End <= e.Start || e.End > len(src) {
			t.Fatalf("invalid edit range: %#v", e)
		}
		if e.Text == "\\A\\Bar" {
			seenFQN = true
		}
		if e.Text == "Bar" {
			seenShort = true
		}
	}
	if !seenFQN {
		t.Fatalf("expected fully-qualified edit")
	}
	if !seenShort {
		t.Fatalf("expected short-name edit")
	}
}

func TestPhpDocHasTypeReference_FullyQualified(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n/** @var \\App\\Foo $a */\n")
	if !PhpDocHasTypeReference(src, "App\\Foo") {
		t.Fatalf("expected reference to be detected")
	}
}
