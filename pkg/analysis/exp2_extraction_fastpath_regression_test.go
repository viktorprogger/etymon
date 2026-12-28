package analysis

import (
	"context"
	"testing"
)

func exp2UsageNames(symbols []Symbol) []string {
	names := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage {
			names = append(names, symbol.Name)
		}
	}
	return names
}

func exp2Parse(t *testing.T, src, path string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), path)
	if err != nil {
		t.Fatalf("Parse(%s) error: %v", path, err)
	}
	if doc == nil {
		t.Fatalf("Parse(%s) returned nil document", path)
	}
	if doc.Tree == nil {
		t.Fatalf("Parse(%s) returned document with nil tree", path)
	}
	if doc.Tree.RootNode() == nil {
		doc.Tree.Close()
		t.Fatalf("Parse(%s) returned tree with nil root", path)
	}
	t.Cleanup(doc.Tree.Close)
	return doc
}

func exp2Extract(t *testing.T, doc *Document) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols(%s) error: %v", doc.Path, err)
	}
	return symbols
}

func exp2RequireUsage(t *testing.T, symbols []Symbol, want string) Symbol {
	t.Helper()
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name == want {
			return symbol
		}
	}
	t.Fatalf("missing SymbolKindUsage %q; extracted usages = %q", want, exp2UsageNames(symbols))
	return Symbol{}
}

// TestExp2RelativeNamespaceCallSyntaxEdgeCoverage pins relative-namespace call
// extraction through Parse + ExtractSymbols for lexical edge cases that the
// fastpath must not skip.
func TestExp2RelativeNamespaceCallSyntaxEdgeCoverage(t *testing.T) {
	t.Run("php tag immediately adjacent to keyword", func(t *testing.T) {
		const src = "<?phpnamespace\\helper();\n"
		doc := exp2Parse(t, src, "exp2-adjacent-tag.php")
		root := doc.Tree.RootNode()
		if root.HasError() {
			t.Fatalf("fixture has unexpected parse errors: %s", root.ToSexp())
		}
		symbols := exp2Extract(t, doc)
		exp2RequireUsage(t, symbols, "helper")
	})

	// These four cases pin behavior-preserving characterization expectations
	// for pre-fix HEAD: stripNamespaceTrivia intentionally only strips ASCII
	// trivia, so non-ASCII trivia remains in the extracted relative-namespace
	// name. The expected values below are exact HEAD outputs, not ideal
	// canonicalization.
	cleanCases := []struct {
		name string
		call string
		want string
	}{
		{"NBSP between keyword and separator", "namespace\u00a0\\helper()", "Other\\" + "namespace \\helper"},
		{"zero-width space between keyword and separator", "namespace\u200b\\helper()", "Other\\" + "namespace​\\helper"},
		{"word joiner between keyword and separator", "namespace\u2060\\helper()", "Other\\" + "namespace⁠\\helper"},
		{"BOM between keyword and separator", "namespace\ufeff\\helper()", "Other\\" + "namespace\ufeff\\helper"},
	}
	for _, tc := range cleanCases {
		t.Run(tc.name, func(t *testing.T) {
			src := "<?php\nnamespace Other;\nfunction helper(): void {}\nfunction run(): void { " + tc.call + "; }\n"
			doc := exp2Parse(t, src, "exp2-unicode-whitespace.php")
			root := doc.Tree.RootNode()
			if root.HasError() {
				t.Fatalf("fixture has unexpected parse errors: %s", root.ToSexp())
			}
			symbols := exp2Extract(t, doc)
			exp2RequireUsage(t, symbols, tc.want)
		})
	}

	t.Run("malformed 1namespace prefix", func(t *testing.T) {
		const src = "<?php\nnamespace Other;\nfunction helper(): void {}\nfunction run(): void { 1namespace\\helper(); }\n"
		doc := exp2Parse(t, src, "exp2-malformed-prefix.php")
		// Tree-sitter reports a parse error for the leading `1`; the relative
		// call after the error is allowed to live in a tree with HasError().
		symbols := exp2Extract(t, doc)
		exp2RequireUsage(t, symbols, `Other\helper`)
	})
}

// TestExp2MalformedRelativeNamespaceInfixRecovery pins HEAD-characterized
// extraction when tree-sitter error recovery keeps arbitrary tokens between
// `namespace` and `\` inside a relative_name. The malformed fixtures are
// allowed to produce trees with HasError() true; the expected names and byte
// ranges are exact HEAD outputs.
func TestExp2MalformedRelativeNamespaceInfixRecovery(t *testing.T) {
	cases := []struct {
		name               string
		src                string
		want               string
		wantStart, wantEnd uint32
	}{
		{
			name:      "bare semicolon infix",
			src:       "<?php namespace;\\helper();\n",
			want:      "namespace;\\helper",
			wantStart: 6,
			wantEnd:   23,
		},
		{
			name:      "namespaced whitespace semicolon infix",
			src:       "<?php\nnamespace Other;\nfunction helper(): void {}\nfunction run(): void { namespace ; \\ helper(); }\n",
			want:      "Other\\namespace;\\helper",
			wantStart: 73,
			wantEnd:   93,
		},
		{
			name:      "namespaced colon infix",
			src:       "<?php\nnamespace Other;\nfunction helper(): void {}\nfunction run(): void { namespace:\\helper(); }\n",
			want:      "Other\\namespace:\\helper",
			wantStart: 73,
			wantEnd:   90,
		},
		{
			name:      "bare NUL infix",
			src:       "<?php namespace\x00\\helper();\n",
			want:      "namespace\x00\\helper",
			wantStart: 6,
			wantEnd:   23,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := exp2Parse(t, tc.src, "exp2-malformed-infix.php")
			// The malformed infix is allowed to leave root.HasError() true.
			symbols := exp2Extract(t, doc)
			usage := exp2RequireUsage(t, symbols, tc.want)
			if usage.Range.StartByte != tc.wantStart || usage.Range.EndByte != tc.wantEnd {
				t.Fatalf("usage %q range = [%d,%d), want [%d,%d)", tc.want, usage.Range.StartByte, usage.Range.EndByte, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

// TestExp2OrphanNamespaceUseClauseUsage pins canonicalization of the imported
// symbol when a malformed use declaration leaves its namespace_use_clause
// orphaned inside an ERROR node.
func TestExp2OrphanNamespaceUseClauseUsage(t *testing.T) {
	const src = "<?php namespace N; use function \\f g"
	doc := exp2Parse(t, src, "exp2-orphan-use-clause.php")
	// The malformed declaration is allowed to produce a tree with HasError().
	symbols := exp2Extract(t, doc)
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name == "f" {
			return
		}
	}
	t.Fatalf("orphan namespace_use_clause did not produce SymbolKindUsage %q; extracted usages = %q", "f", exp2UsageNames(symbols))
}
