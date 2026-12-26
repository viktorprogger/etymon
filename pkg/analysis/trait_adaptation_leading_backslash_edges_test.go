package analysis

import (
	"bytes"
	"context"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

func leadingBackslashEdgesWantPoint(src string, offset int) Point {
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

func leadingBackslashEdgesCheckRange(t *testing.T, src, label string, r Range, start, end int) {
	t.Helper()
	if int(r.StartByte) != start || int(r.EndByte) != end {
		t.Errorf("%s range bytes = [%d,%d), want [%d,%d) (text %q)", label, r.StartByte, r.EndByte, start, end, src[int(r.StartByte):int(r.EndByte)])
	}
	if want := leadingBackslashEdgesWantPoint(src, start); r.StartPoint != want {
		t.Errorf("%s range start point = %+v, want %+v", label, r.StartPoint, want)
	}
	if want := leadingBackslashEdgesWantPoint(src, end); r.EndPoint != want {
		t.Errorf("%s range end point = %+v, want %+v", label, r.EndPoint, want)
	}
}

func leadingBackslashEdgesAssertFollowedMembers(t *testing.T, src, filePath string, methodNames []string) {
	t.Helper()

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
	if sexp := root.ToSexp(); !strings.Contains(sexp, "(class_declaration") {
		t.Errorf("parse tree lost class_declaration; sexp = %s", sexp)
	}

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	kindCounts := map[SymbolKind]int{}
	structuralCount := 0
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			continue
		}
		kindCounts[s.Kind]++
		structuralCount++
	}
	wantStructural := 1 + len(methodNames) + 1 + 3 + 3
	if structuralCount != wantStructural {
		t.Errorf("structural symbol count = %d, want %d (all symbols: %+v)", structuralCount, wantStructural, symbols)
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
		{SymbolKindMethod, len(methodNames)},
		{SymbolKindProperty, 1},
		{SymbolKindTraitUse, 3},
		{SymbolKindTraitAlias, 3},
	} {
		if got := kindCounts[want.kind]; got != want.n {
			t.Errorf("symbol count for kind %q = %d, want %d (all symbols: %+v)", want.kind, got, want.n, symbols)
		}
	}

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

	classStart := strings.Index(src, "class C") + len("class ")
	if s, ok := findOne(SymbolKindClass, `App\C`); ok {
		leadingBackslashEdgesCheckRange(t, src, "class App\\C", s.Range, classStart, classStart+len("C"))
		if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "C" {
			t.Errorf("class range text = %q, want %q", got, "C")
		}
	}

	propertyStart := strings.Index(src, "$value = 0")
	if s, ok := findOne(SymbolKindProperty, `App\C::$value`); ok {
		if s.ParentName != `App\C` {
			t.Errorf("property parent = %q, want %q", s.ParentName, `App\C`)
		}
		leadingBackslashEdgesCheckRange(t, src, "property App\\C::$value", s.Range, propertyStart, propertyStart+len("$value"))
		if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "$value" {
			t.Errorf("property range text = %q, want %q", got, "$value")
		}
	}

	for _, methodName := range methodNames {
		decl := "function " + methodName + "("
		methodNameStart := strings.Index(src, decl) + len("function ")
		if s, ok := findOne(SymbolKindMethod, `App\C::`+methodName); ok {
			if s.ParentName != `App\C` {
				t.Errorf("method %s parent = %q, want %q", methodName, s.ParentName, `App\C`)
			}
			leadingBackslashEdgesCheckRange(t, src, "method App\\C::"+methodName, s.Range, methodNameStart, methodNameStart+len(methodName))
			if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != methodName {
				t.Errorf("method %s range text = %q, want %q", methodName, got, methodName)
			}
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
		if want := leadingBackslashEdgesWantPoint(src, start); s.Range.StartPoint != want {
			t.Errorf("symbol %s %q start point = %+v, want %+v", s.Kind, s.Name, s.Range.StartPoint, want)
		}
		if want := leadingBackslashEdgesWantPoint(src, end); s.Range.EndPoint != want {
			t.Errorf("symbol %s %q end point = %+v, want %+v", s.Kind, s.Name, s.Range.EndPoint, want)
		}
	}

	wantTraits := []string{`\Vendor\T1`, `\Vendor\T2`, `\Vendor\T3`}
	var gotTraitUses []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindTraitUse {
			gotTraitUses = append(gotTraitUses, s)
		}
	}
	if len(gotTraitUses) != len(wantTraits) {
		t.Errorf("got %d trait_use rows, want %d: %+v", len(gotTraitUses), len(wantTraits), gotTraitUses)
	} else {
		for i, wantTrait := range wantTraits {
			s := gotTraitUses[i]
			if s.Name != `App\C` {
				t.Errorf("trait_use[%d] class = %q, want %q", i, s.Name, `App\C`)
			}
			if s.ParentName != wantTrait {
				t.Errorf("trait_use[%d] trait = %q, want %q", i, s.ParentName, wantTrait)
			}
			start := strings.Index(src, wantTrait)
			leadingBackslashEdgesCheckRange(t, src, "trait_use "+wantTrait, s.Range, start, start+len(wantTrait))
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != wantTrait {
				t.Errorf("trait_use[%d] range text = %q, want %q", i, gotText, wantTrait)
			}
		}
	}

	const clause = `\Vendor\T1::foo insteadof \Vendor\T2, \Vendor\T3`
	clauseStart := strings.Index(src, clause)
	clauseEnd := clauseStart + len(clause)
	wantAliases := []struct {
		trait    string
		excluded bool
	}{
		{`\Vendor\T1`, false},
		{`\Vendor\T2`, true},
		{`\Vendor\T3`, true},
	}
	var gotAliases []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindTraitAlias {
			gotAliases = append(gotAliases, s)
		}
	}
	if len(gotAliases) != len(wantAliases) {
		t.Errorf("got %d trait_alias rows, want %d: %+v", len(gotAliases), len(wantAliases), gotAliases)
	} else {
		for i, w := range wantAliases {
			s := gotAliases[i]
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
			leadingBackslashEdgesCheckRange(t, src, "trait_alias clause", s.Range, clauseStart, clauseEnd)
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != clause {
				t.Errorf("trait_alias[%d] range text = %q, want %q", i, gotText, clause)
			}
		}
	}

	const access = `$this->value`
	accessStart := strings.Index(src, access)
	valueStart := accessStart + len(`$this->`)
	valueEnd := valueStart + len("value")

	var rawUsage []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
			rawUsage = append(rawUsage, s)
		}
	}
	if len(rawUsage) != 1 {
		t.Errorf("got %d usage symbols at $this->value, want 1: %+v", len(rawUsage), rawUsage)
	} else if rawUsage[0].Name != "value" {
		t.Errorf("raw usage name = %q, want %q", rawUsage[0].Name, "value")
	}

	resolved := ResolveLocalUsageTypes(doc, symbols)
	var resolvedUsage []Symbol
	for _, s := range resolved {
		if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
			resolvedUsage = append(resolvedUsage, s)
		}
	}
	if len(resolvedUsage) != 1 {
		t.Errorf("got %d resolved usage symbols at $this->value, want 1: %+v", len(resolvedUsage), resolvedUsage)
	} else if resolvedUsage[0].Name != `App\C::$value` {
		t.Errorf("resolved $this->value usage = %q, want %q", resolvedUsage[0].Name, `App\C::$value`)
	}
}

// TestTraitAdaptationLeadingBackslashEdgesFollowingStringLiteral pins that a
// leading-backslash trait adaptation clause is still recovered when a later
// method body contains a plain string literal. tree-sitter keeps the enclosing
// class declaration but nests an ERROR spanning the following members inside
// use_list, so recovery must still recover the trailing property, methods and
// `$this->value` usage with exact original offsets.
func TestTraitAdaptationLeadingBackslashEdgesFollowingStringLiteral(t *testing.T) {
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
    public function m(): string {
        return 'a';
    }
}
`
	leadingBackslashEdgesAssertFollowedMembers(t, src, "trait_leading_backslash_edges_string.php", []string{"readC", "m"})
}

// TestTraitAdaptationLeadingBackslashEdgesFollowingAttributeMethod covers the
// same recovery shape when the following method carries a PHP 8 attribute.
func TestTraitAdaptationLeadingBackslashEdgesFollowingAttributeMethod(t *testing.T) {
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
    #[Attr]
    public function m(): string {
        return 'a';
    }
}
`
	leadingBackslashEdgesAssertFollowedMembers(t, src, "trait_leading_backslash_edges_attribute.php", []string{"readC", "m"})
}

func leadingBackslashEdgesHasMissingBrace(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	if n.IsMissing() && n.Kind() == "}" {
		return true
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if leadingBackslashEdgesHasMissingBrace(n.Child(i)) {
			return true
		}
	}
	return false
}

// TestTraitAdaptationLeadingBackslashEdgesMalformedUnclosedBeforeMembers pins
// that a malformed leading-backslash adaptation block whose `{` has no matching
// `}` before the following members does not let recovery erase the members and
// the class's own closing brace. Recovery must leave Document.Content intact
// and must not produce a recovered class whose body contains a MISSING closing
// brace or whose closing brace was rewritten into whitespace.
func TestTraitAdaptationLeadingBackslashEdgesMalformedUnclosedBeforeMembers(t *testing.T) {
	const src = `<?php
namespace App;
class C {
    use \Vendor\T1, \Vendor\T2 {
        \Vendor\T1::foo insteadof \Vendor\T2;
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	const filePath = "trait_leading_backslash_edges_malformed.php"
	original := []byte(src)
	content := append([]byte(nil), original...)

	doc, err := Parse(context.Background(), content, filePath)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parsed document tree is nil")
	}
	if !bytes.Equal(doc.Content, original) {
		t.Fatalf("Document.Content mutated by Parse: got %q, want %q", doc.Content, original)
	}
	if !bytes.Equal(content, original) {
		t.Fatalf("Parse mutated caller content: got %q, want %q", content, original)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	if !bytes.Equal(doc.Content, original) {
		t.Fatalf("Document.Content mutated by ExtractSymbols: got %q, want %q", doc.Content, original)
	}
	if !bytes.Equal(content, original) {
		t.Fatalf("ExtractSymbols mutated caller content: got %q, want %q", content, original)
	}

	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("parsed root node is nil")
	}
	classClose := strings.LastIndex(src, "}")
	if classClose < 0 {
		t.Fatalf("fixture missing class closing brace")
	}
	classCloseEnd := classClose + 1

	sawProperClass := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "class_declaration" {
			if leadingBackslashEdgesHasMissingBrace(n) {
				t.Errorf("recovered class_declaration contains a MISSING `}` child/descendant: %s", n.ToSexp())
			}
			body := n.ChildByFieldName("body")
			if body == nil {
				for i := uint(0); i < n.NamedChildCount(); i++ {
					if ch := n.NamedChild(i); ch != nil && ch.Kind() == "declaration_list" {
						body = ch
						break
					}
				}
			}
			if body == nil {
				t.Errorf("recovered class_declaration has no body: %s", n.ToSexp())
			} else {
				r := body.Range()
				start, end := int(r.StartByte), int(r.EndByte)
				if start < 0 || end > len(src) || end <= start {
					t.Errorf("recovered class body range = [%d,%d), want non-zero within %d-byte source", start, end, len(src))
				}
				if end > classCloseEnd {
					t.Errorf("recovered class body range [%d,%d) extends past original class closing brace end %d", start, end, classCloseEnd)
				}
				if end != classCloseEnd {
					t.Errorf("recovered class body ends at %d, want original class closing brace end %d (body text %q)", end, classCloseEnd, src[start:end])
				}
				closeOK := false
				for i := uint(0); i < body.ChildCount(); i++ {
					ch := body.Child(i)
					if ch == nil || ch.IsMissing() || ch.Kind() != "}" {
						continue
					}
					cr := ch.Range()
					if int(cr.StartByte) == classClose && int(cr.EndByte) == classCloseEnd {
						closeOK = true
					}
				}
				if !closeOK {
					t.Errorf("recovered class body lacks a non-missing `}` at original class closing brace [%d,%d): %s", classClose, classCloseEnd, body.ToSexp())
				}
				if !leadingBackslashEdgesHasMissingBrace(n) && end == classCloseEnd && closeOK {
					sawProperClass = true
				}
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)

	classStart := strings.Index(src, "class C") + len("class ")
	classSymbolSeen := false
	propertySeen := false
	readCMethodSeen := false
	for _, s := range symbols {
		if s.Kind == SymbolKindClass && s.Name == `App\C` {
			classSymbolSeen = true
			leadingBackslashEdgesCheckRange(t, src, "class App\\C", s.Range, classStart, classStart+len("C"))
		}
		if !sawProperClass && (s.Kind == SymbolKindProperty || s.Kind == SymbolKindMethod) {
			t.Errorf("unexpected structural symbol %s %q extracted without a properly closed recovered class", s.Kind, s.Name)
		}
		if sawProperClass && s.Kind == SymbolKindProperty && s.Name == `App\C::$value` {
			propertySeen = true
		}
		if sawProperClass && s.Kind == SymbolKindMethod && s.Name == `App\C::readC` {
			readCMethodSeen = true
		}
	}
	if classSymbolSeen && !sawProperClass {
		t.Errorf("extracted class App\\C without a properly closed class_declaration node; recovered tree = %s", root.ToSexp())
	}
	if sawProperClass && (!propertySeen || !readCMethodSeen) {
		t.Errorf("recovered class body spans erased original members: property App\\C::$value present=%v, method App\\C::readC present=%v (symbols: %+v)", propertySeen, readCMethodSeen, symbols)
	}

	var rows []extractedTraitAdaptation
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitAlias {
			continue
		}
		rows = append(rows, extractedTraitAdaptation{
			trait:      s.ParentName,
			method:     s.MethodName,
			alias:      s.AliasName,
			visibility: s.Visibility,
			excluded:   s.Excluded,
		})
	}
	assertTraitAdaptationsAvoidSubstrings(t, rows, "public", "function", "$value", "readC")
}
