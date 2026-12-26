package analysis

import (
	"context"
	"strings"
	"testing"
)

// TestTraitAdaptationLeadingBackslashRecovery pins NEW-006: a trait-use block
// with fully-qualified leading-backslash trait names in both the use list and
// its adaptation clause must still recover the enclosing class and all of its
// declarations, usages, trait_use edges, and trait_alias rows. Byte ranges must
// stay on the original source content, with leading backslashes preserved as
// the existing qualified-trait extraction contract does.
func TestTraitAdaptationLeadingBackslashRecovery(t *testing.T) {
	const src = `<?php
namespace App;
class C {
    use \Vendor\T1, \Vendor\T2, \Vendor\T3 {
        \Vendor\T1::foo insteadof \Vendor\T2, \Vendor\T3;
    }
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	const filePath = "trait_leading_backslash.php"

	doc, err := Parse(context.Background(), []byte(src), filePath)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parsed document tree is nil")
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("parsed root node is nil")
	}

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	wantPoint := func(offset int) Point {
		row, col := 0, 0
		for i := 0; i < offset; i++ {
			if src[i] == '\n' {
				row++
				col = 0
				continue
			}
			col++
		}
		return Point{Row: row, Column: col}
	}

	checkRange := func(t *testing.T, label string, r Range, start, end int) {
		t.Helper()
		if int(r.StartByte) != start || int(r.EndByte) != end {
			t.Errorf("%s range bytes = [%d,%d), want [%d,%d) (text %q)", label, r.StartByte, r.EndByte, start, end, src[int(r.StartByte):int(r.EndByte)])
		}
		if want := wantPoint(start); r.StartPoint != want {
			t.Errorf("%s range start point = %+v, want %+v", label, r.StartPoint, want)
		}
		if want := wantPoint(end); r.EndPoint != want {
			t.Errorf("%s range end point = %+v, want %+v", label, r.EndPoint, want)
		}
	}

	t.Run("parse_keeps_class_declaration", func(t *testing.T) {
		if sexp := root.ToSexp(); !strings.Contains(sexp, "(class_declaration") {
			t.Errorf("parse tree lost class_declaration; sexp = %s", sexp)
		}
	})

	t.Run("declarations_and_member_ranges", func(t *testing.T) {
		kindCounts := map[SymbolKind]int{}
		for _, s := range symbols {
			if s.Kind != SymbolKindUsage {
				kindCounts[s.Kind]++
			}
		}
		for _, want := range []struct {
			kind SymbolKind
			n    int
		}{
			{SymbolKindClass, 1},
			{SymbolKindInterface, 0},
			{SymbolKindTrait, 0},
			{SymbolKindEnum, 0},
			{SymbolKindFunction, 0},
			{SymbolKindMethod, 1},
			{SymbolKindProperty, 1},
			{SymbolKindTraitUse, 3},
			{SymbolKindTraitAlias, 3},
		} {
			if got := kindCounts[want.kind]; got != want.n {
				t.Errorf("symbol count for kind %q = %d, want %d (all symbols: %+v)", want.kind, got, want.n, symbols)
			}
		}

		classStart := strings.Index(src, "class C") + len("class ")
		propertyStart := strings.Index(src, "$value = 0")
		methodNameStart := strings.Index(src, "function readC") + len("function ")

		findOne := func(kind SymbolKind, name string) (Symbol, bool) {
			var matches []Symbol
			for _, s := range symbols {
				if s.Kind == kind && s.Name == name {
					matches = append(matches, s)
				}
			}
			if len(matches) != 1 {
				t.Errorf("expected exactly one %s symbol %q, got %d", kind, name, len(matches))
				return Symbol{}, false
			}
			return matches[0], true
		}

		if s, ok := findOne(SymbolKindClass, `App\C`); ok {
			checkRange(t, "class App\\C", s.Range, classStart, classStart+len("C"))
			if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "C" {
				t.Errorf("class range text = %q, want %q", got, "C")
			}
		}
		if s, ok := findOne(SymbolKindProperty, `App\C::$value`); ok {
			if s.ParentName != `App\C` {
				t.Errorf("property parent = %q, want %q", s.ParentName, `App\C`)
			}
			checkRange(t, "property App\\C::$value", s.Range, propertyStart, propertyStart+len("$value"))
			if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "$value" {
				t.Errorf("property range text = %q, want %q", got, "$value")
			}
		}
		if s, ok := findOne(SymbolKindMethod, `App\C::readC`); ok {
			if s.ParentName != `App\C` {
				t.Errorf("method parent = %q, want %q", s.ParentName, `App\C`)
			}
			checkRange(t, "method App\\C::readC", s.Range, methodNameStart, methodNameStart+len("readC"))
			if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "readC" {
				t.Errorf("method range text = %q, want %q", got, "readC")
			}
		}

		for _, s := range symbols {
			if s.Kind == SymbolKindUsage {
				continue
			}
			start, end := int(s.Range.StartByte), int(s.Range.EndByte)
			if start < 0 || end > len(src) || start >= end {
				t.Errorf("symbol %s %q has invalid byte range [%d,%d) for %d-byte source", s.Kind, s.Name, start, end, len(src))
				continue
			}
			if want := wantPoint(start); s.Range.StartPoint != want {
				t.Errorf("symbol %s %q start point = %+v, want %+v", s.Kind, s.Name, s.Range.StartPoint, want)
			}
			if want := wantPoint(end); s.Range.EndPoint != want {
				t.Errorf("symbol %s %q end point = %+v, want %+v", s.Kind, s.Name, s.Range.EndPoint, want)
			}
		}
	})

	t.Run("trait_use_rows", func(t *testing.T) {
		wantTraits := []string{`\Vendor\T1`, `\Vendor\T2`, `\Vendor\T3`}
		var got []Symbol
		for _, s := range symbols {
			if s.Kind == SymbolKindTraitUse {
				got = append(got, s)
			}
		}
		if len(got) != len(wantTraits) {
			t.Fatalf("got %d trait_use rows, want %d: %+v", len(got), len(wantTraits), got)
		}
		for i, wantTrait := range wantTraits {
			s := got[i]
			if s.Name != `App\C` {
				t.Errorf("trait_use[%d] class = %q, want %q", i, s.Name, `App\C`)
			}
			if s.ParentName != wantTrait {
				t.Errorf("trait_use[%d] trait = %q, want %q", i, s.ParentName, wantTrait)
			}
			start := strings.Index(src, wantTrait)
			checkRange(t, "trait_use "+wantTrait, s.Range, start, start+len(wantTrait))
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != wantTrait {
				t.Errorf("trait_use[%d] range text = %q, want %q", i, gotText, wantTrait)
			}
		}
	})

	t.Run("trait_alias_rows", func(t *testing.T) {
		want := []struct {
			trait    string
			excluded bool
		}{
			{`\Vendor\T1`, false},
			{`\Vendor\T2`, true},
			{`\Vendor\T3`, true},
		}
		const clause = `\Vendor\T1::foo insteadof \Vendor\T2, \Vendor\T3`
		clauseStart := strings.Index(src, clause)
		if clauseStart < 0 {
			t.Fatalf("fixture missing adaptation clause %q", clause)
		}
		clauseEnd := clauseStart + len(clause)

		var got []Symbol
		for _, s := range symbols {
			if s.Kind == SymbolKindTraitAlias {
				got = append(got, s)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("got %d trait_alias rows, want %d: %+v", len(got), len(want), got)
		}
		for i, w := range want {
			s := got[i]
			if s.Name != `App\C` {
				t.Errorf("trait_alias[%d] class = %q, want %q", i, s.Name, `App\C`)
			}
			if s.ParentName != w.trait {
				t.Errorf("trait_alias[%d] trait = %q, want %q", i, s.ParentName, w.trait)
			}
			if s.MethodName != "foo" {
				t.Errorf("trait_alias[%d] method = %q, want %q", i, s.MethodName, "foo")
			}
			if s.Excluded != w.excluded {
				t.Errorf("trait_alias[%d] excluded = %v, want %v", i, s.Excluded, w.excluded)
			}
			if s.AliasName != "" || s.Visibility != "" {
				t.Errorf("trait_alias[%d] unexpected alias/visibility = %q/%q", i, s.AliasName, s.Visibility)
			}
			checkRange(t, "trait_alias clause", s.Range, clauseStart, clauseEnd)
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != clause {
				t.Errorf("trait_alias[%d] range text = %q, want %q", i, gotText, clause)
			}
		}
	})

	t.Run("this_property_usage", func(t *testing.T) {
		const access = `$this->value`
		accessStart := strings.Index(src, access)
		if accessStart < 0 {
			t.Fatalf("fixture missing %q", access)
		}
		valueStart := accessStart + len(`$this->`)
		valueEnd := valueStart + len("value")

		var raw []Symbol
		for _, s := range symbols {
			if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
				raw = append(raw, s)
			}
		}
		if len(raw) != 1 {
			t.Fatalf("got %d usage symbols at $this->value, want 1: %+v", len(raw), raw)
		}
		if raw[0].Name != "value" {
			t.Errorf("raw usage name = %q, want %q", raw[0].Name, "value")
		}

		resolved := ResolveLocalUsageTypes(doc, symbols)
		var resolvedAt []Symbol
		for _, s := range resolved {
			if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
				resolvedAt = append(resolvedAt, s)
			}
		}
		if len(resolvedAt) != 1 {
			t.Fatalf("got %d resolved usage symbols at $this->value, want 1: %+v", len(resolvedAt), resolvedAt)
		}
		if resolvedAt[0].Name != `App\C::$value` {
			t.Errorf("resolved $this->value usage = %q, want %q", resolvedAt[0].Name, `App\C::$value`)
		}
	})
}
