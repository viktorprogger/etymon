package analysis

import (
	"bytes"
	"testing"
)

func TestIsOffsetInsideUseDeclaration(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\Bar;\n\nclass X {}\n")
	inside := bytes.Index(src, []byte("Foo\\Bar"))
	if inside < 0 {
		t.Fatalf("failed to locate Foo\\Bar")
	}
	if !IsOffsetInsideUseDeclaration(src, inside) {
		t.Fatalf("expected offset to be inside use declaration")
	}

	outside := bytes.Index(src, []byte("class X"))
	if outside < 0 {
		t.Fatalf("failed to locate class")
	}
	if IsOffsetInsideUseDeclaration(src, outside) {
		t.Fatalf("expected offset to be outside use declaration")
	}
}

func TestFindUseClauseNameRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\Bar;\nuse Foo\\Baz as B;\n\nclass X {}\n")

	ranges := FindUseClauseNameRanges(src, "Foo\\Bar")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(ranges))
	}
	got := string(src[ranges[0][0]:ranges[0][1]])
	if got != "Foo\\Bar" {
		t.Fatalf("unexpected range text: %q", got)
	}

	ranges = FindUseClauseNameRanges(src, "\\Foo\\Baz")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range for Baz, got %d", len(ranges))
	}
	got = string(src[ranges[0][0]:ranges[0][1]])
	if got != "Foo\\Baz" {
		t.Fatalf("unexpected range text for Baz: %q", got)
	}
}

func TestFindUseClauseRangeCovering(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\Bar;\n\nclass X {}\n")
	off := bytes.Index(src, []byte("Foo\\Bar"))
	if off < 0 {
		t.Fatalf("failed to locate Foo\\Bar")
	}

	clauseRange, ok := FindUseClauseRangeCovering(src, off, off+len("Foo\\Bar"))
	if !ok {
		t.Fatalf("expected to find covering use clause")
	}
	clause := string(src[clauseRange[0]:clauseRange[1]])
	if clause != "Foo\\Bar" {
		t.Fatalf("unexpected covered clause text: %q", clause)
	}
}

func TestFindGroupUseClauseRelativeBaseRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse App\\{Old\\A, Old\\B as BB};\n")

	ranges, newRel := FindGroupUseClauseRelativeBaseRanges(src, "App\\Old", "App\\New")
	if newRel != "New" {
		t.Fatalf("unexpected newRel: %q", newRel)
	}
	if len(ranges) != 2 {
		t.Fatalf("expected 2 ranges, got %d", len(ranges))
	}

	for _, r := range ranges {
		got := string(src[r[0]:r[1]])
		if got != "Old" {
			t.Fatalf("expected relative segment to be 'Old', got %q", got)
		}
	}
}

func TestFindNamespaceBaseReplacements(t *testing.T) {
	src := []byte("<?php\nnamespace App\\Old\\Part;\n\nclass X {}\n")

	repls := FindNamespaceBaseReplacements(src, "App\\Old")
	if len(repls) != 1 {
		t.Fatalf("expected 1 replacement range, got %d", len(repls))
	}
	got := string(src[repls[0][0]:repls[0][1]])
	if got != "App\\Old" {
		t.Fatalf("unexpected replacement text: %q", got)
	}
}

func TestFindSimpleUseDeclarationByteRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\Bar;\nuse Foo\\Baz as B;\nuse Foo\\{Qux, Quux};\n")

	ranges := FindSimpleUseDeclarationByteRanges(src, "Foo\\Bar")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(ranges))
	}
	got := string(src[ranges[0][0]:ranges[0][1]])
	if got != "use Foo\\Bar;\n" {
		t.Fatalf("unexpected extracted text: %q", got)
	}

	if got := FindSimpleUseDeclarationByteRanges(src, "Foo\\Baz"); len(got) != 0 {
		t.Fatalf("expected 0 ranges for aliased import, got %d", len(got))
	}

	if got := FindSimpleUseDeclarationByteRanges(src, "Foo\\Qux"); len(got) != 0 {
		t.Fatalf("expected 0 ranges for group import, got %d", len(got))
	}
}

func TestFindGroupUseClauseNameRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\{Bar, Baz as B};\n")

	ranges := FindGroupUseClauseNameRanges(src, "Foo\\Bar")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(ranges))
	}
	got := string(src[ranges[0][0]:ranges[0][1]])
	if got != "Bar" {
		t.Fatalf("unexpected text: %q", got)
	}

	ranges = FindGroupUseClauseNameRanges(src, "Foo\\Baz")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range for Baz, got %d", len(ranges))
	}
	got = string(src[ranges[0][0]:ranges[0][1]])
	if got != "Baz" {
		t.Fatalf("unexpected text for Baz: %q", got)
	}
}

func TestFindGroupUseBaseRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\{Bar, Baz};\n")

	ranges := FindGroupUseBaseRanges(src, "Foo", "Foo\\Bar")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(ranges))
	}
	got := string(src[ranges[0][0]:ranges[0][1]])
	if got != "Foo" {
		t.Fatalf("unexpected base text: %q", got)
	}

	if got := FindGroupUseBaseRanges(src, "Bar", "Foo\\Bar"); len(got) != 0 {
		t.Fatalf("expected 0 ranges for non-matching base, got %d", len(got))
	}
}

func TestFindFullyQualifiedNameRanges(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\n$y = new \\Foo\\Bar();\n$z = new \\Foo\\Bar\\Baz();\n")

	ranges := FindFullyQualifiedNameRanges(src, "Foo\\Bar")
	if len(ranges) != 1 {
		t.Fatalf("expected 1 range, got %d", len(ranges))
	}
	got := string(src[ranges[0][0]:ranges[0][1]])
	if got != "Foo\\Bar" {
		t.Fatalf("unexpected fq text: %q", got)
	}
}

func TestFindUseStatementsByNamespace(t *testing.T) {
	src := []byte("<?php\nnamespace App\\X;\n\nuse Foo\\Bar;\nuse Foo\\Baz as B;\nuse App\\X\\Z;\n")

	ranges := FindUseStatementsByNamespace(src, "Foo")
	if len(ranges) != 2 {
		t.Fatalf("expected 2 uses for Foo, got %d", len(ranges))
	}
	got1 := string(src[ranges[0][0]:ranges[0][1]])
	got2 := string(src[ranges[1][0]:ranges[1][1]])

	need := map[string]bool{
		"use Foo\\Bar;":      false,
		"use Foo\\Baz as B;": false,
	}
	for _, got := range []string{got1, got2} {
		if _, ok := need[got]; ok {
			need[got] = true
			continue
		}
		t.Fatalf("unexpected use: %q", got)
	}
	for k, ok := range need {
		if !ok {
			t.Fatalf("missing expected use: %q", k)
		}
	}
}
