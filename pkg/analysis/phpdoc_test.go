package analysis

import (
	"strings"
	"testing"
)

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

func TestFindPhpDocEditsForNamespaceBase_ReplacesBaseAndPrefix(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n/** @var \\Old\\Base $a */\n/** @var \\Old\\Base\\X\\Y $b */\n/** @var \\Old\\BaseZ $c */\n")

	edits := FindPhpDocEditsForNamespaceBase(src, "Old\\Base", "New\\Base")
	if len(edits) != 2 {
		t.Fatalf("expected 2 edits, got %d", len(edits))
	}

	seenBase := false
	seenPrefix := false
	for _, e := range edits {
		if e.Start < 0 || e.End <= e.Start || e.End > len(src) {
			t.Fatalf("invalid edit range: %#v", e)
		}
		oldTok := string(src[e.Start:e.End])
		switch e.Text {
		case "\\New\\Base":
			seenBase = true
			if oldTok != "\\Old\\Base" {
				t.Fatalf("expected old token \\\\Old\\\\Base, got %q", oldTok)
			}
		case "\\New\\Base\\X\\Y":
			seenPrefix = true
			if oldTok != "\\Old\\Base\\X\\Y" {
				t.Fatalf("expected old token \\\\Old\\\\Base\\\\X\\\\Y, got %q", oldTok)
			}
		default:
			t.Fatalf("unexpected replacement text: %q", e.Text)
		}
	}
	if !seenBase {
		t.Fatalf("expected base replacement")
	}
	if !seenPrefix {
		t.Fatalf("expected prefix replacement")
	}
}

func TestFindPhpDocEditsForFullyQualifiedSymbolReplacement_ReplacesOnlyFQN(t *testing.T) {
	src := []byte("<?php\nnamespace App;\nuse A\\Foo;\n/** @var \\A\\Foo $a */\n/** @return Foo */\n")

	edits := FindPhpDocEditsForFullyQualifiedSymbolReplacement(src, "A\\Foo", "FooAlias")
	if len(edits) != 1 {
		t.Fatalf("expected 1 edit, got %d", len(edits))
	}
	if edits[0].Text != "FooAlias" {
		t.Fatalf("expected replacement FooAlias, got %q", edits[0].Text)
	}
	oldTok := string(src[edits[0].Start:edits[0].End])
	if oldTok != "\\A\\Foo" {
		t.Fatalf("expected old token \\\\A\\\\Foo, got %q", oldTok)
	}
}

func TestPhpDocHasResolvableShortTypeReference_SameNamespace(t *testing.T) {
	src := []byte("<?php\nnamespace A;\n/** @return Foo */\n")
	if !PhpDocHasResolvableShortTypeReference(src, "A\\Foo") {
		t.Fatalf("expected short reference to be resolvable in same namespace")
	}
}

func TestPhpDocHasResolvableShortTypeReference_Alias_IsNotResolvable(t *testing.T) {
	src := []byte("<?php\nnamespace B;\nuse A\\Foo as X;\n/** @return X */\n")
	if PhpDocHasResolvableShortTypeReference(src, "A\\Foo") {
		t.Fatalf("did not expect alias token X to be treated as resolvable short ref for A\\Foo")
	}

	src2 := []byte("<?php\nnamespace B;\nuse A\\Foo as X;\n/** @return Foo */\n")
	if PhpDocHasResolvableShortTypeReference(src2, "A\\Foo") {
		t.Fatalf("did not expect Foo to be resolvable when only alias X is imported")
	}
}

func TestFindPhpDocEditsForSymbol_DocblockFormatsAndParamDescription_NotRenamed(t *testing.T) {
	src := []byte("<?php\nnamespace B;\nuse A\\Foo;\n/**\n * @param Foo $a Foo description\n * @return Foo\n */\n/** @return Foo */\n")

	edits := FindPhpDocEditsForSymbol(src, "A\\Foo", "A\\Bar")
	if len(edits) < 3 {
		t.Fatalf("expected at least 3 edits, got %d", len(edits))
	}
	for _, e := range edits {
		if e.Text != "Bar" {
			t.Fatalf("expected Bar replacement for short types, got %q", e.Text)
		}
		oldTok := string(src[e.Start:e.End])
		if oldTok != "Foo" {
			t.Fatalf("expected old token Foo, got %q", oldTok)
		}
	}
	idx := strings.Index(string(src), "Foo description")
	if idx < 0 {
		t.Fatalf("expected to find Foo description")
	}
	for _, e := range edits {
		if e.Start >= idx && e.Start < idx+len("Foo description") {
			t.Fatalf("did not expect edit inside param description, got edit at %d..%d", e.Start, e.End)
		}
	}
}

func TestFindPhpDocEditsForSymbol_InlineLink_IsUpdated(t *testing.T) {
	src := []byte("<?php\nnamespace B;\nuse A\\Foo;\n/** {@link Foo} */\n")
	edits := FindPhpDocEditsForSymbol(src, "A\\Foo", "A\\Bar")
	if len(edits) != 1 {
		t.Fatalf("expected 1 edit, got %d", len(edits))
	}
	if edits[0].Text != "Bar" {
		t.Fatalf("expected Bar replacement, got %q", edits[0].Text)
	}
}

func TestFindPhpDocEditsForSymbol_TokenBoundary_NoSubstringMatch(t *testing.T) {
	src := []byte("<?php\nnamespace A;\n/** @return FooBar */\n")
	edits := FindPhpDocEditsForSymbol(src, "A\\Foo", "A\\Baz")
	if len(edits) != 0 {
		t.Fatalf("expected no edits, got %d", len(edits))
	}
}

func TestFindPhpDocEditsForMember(t *testing.T) {
	src := []byte(`<?php
/**
 * @var Foo::bar
 * @return \Foo::bar()
 * @param $this->bar
 * @var Other\Foo::bar
 * @var \Other\Foo::bar
 */
function f() {}
`)
	edits := FindPhpDocEditsForMember(src, "Foo", "bar", "baz")
	if len(edits) != 3 {
		t.Fatalf("expected 3 member edits, got %d: %+v", len(edits), edits)
	}
	for _, edit := range edits {
		if string(src[edit.Start:edit.End]) != "bar" {
			t.Errorf("edit must cover only the member token, got %q", src[edit.Start:edit.End])
		}
		if edit.Text != "baz" {
			t.Errorf("edit text = %q, want baz", edit.Text)
		}
	}
}

func TestExtractTemplateParams(t *testing.T) {
	cases := []struct {
		comment string
		want    string
	}{
		{"/** @template T */", "T"},
		{"/** @template T of Foo */", "T=Foo"},
		{"/** @template T of array<int,Foo> */", "T=array<int,Foo>"},
		{"/** @template-covariant T */", "T"},
		{"/** @phpstan-template T */", "T"},
		{"/** @psalm-template U */", "U"},
		{"/** @template T,U */", "T;U"},
		{"/** @template T of Foo\n * @template T of Bar */", "T=Bar"},
		{"/** @template */", ""},
		{"/** @template U of T\n * @template T */", "U=T;T"},
		{"/** no templates */", ""},
	}
	for _, tc := range cases {
		if got := ExtractTemplateParams(tc.comment).String(); got != tc.want {
			t.Errorf("ExtractTemplateParams(%q) = %q, want %q", tc.comment, got, tc.want)
		}
	}
}

func TestExtractTemplateArgs(t *testing.T) {
	ns := &NamespaceInfo{Namespace: "App"}
	cases := []struct {
		comment string
		want    string
	}{
		{"/** @extends Collection<int> */", "App\\Collection<int>"},
		{"/** @implements I<string> */", "App\\I<string>"},
		{"/** @template T\n * @extends Base<T> */", "App\\Base<T>"},
		{"/** @template-extends Collection<int> */", "App\\Collection<int>"},
		{"/** @phpstan-implements I<int>\n * @psalm-extends Base<string> */", "App\\I<int>;App\\Base<string>"},
		{"/** no template args */", ""},
	}
	for _, tc := range cases {
		if got := ExtractTemplateArgs(tc.comment, ns, "App\\Child"); got != tc.want {
			t.Errorf("ExtractTemplateArgs(%q) = %q, want %q", tc.comment, got, tc.want)
		}
	}
}
