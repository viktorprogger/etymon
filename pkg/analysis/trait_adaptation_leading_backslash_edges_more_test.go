package analysis

import (
	"bytes"
	"context"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// TestTraitAdaptationLeadingBackslashEdgesMoreMalformedUnclosedBeforeMembers
// pins two malformed lead-backslash adaptation blocks whose `{` has no matching
// `}` before brace-less members or before the class's own closing brace.
// Recovery must not mistake the class's final `}` for the adaptation block's
// closing brace and rewrite through it: the original document content stays
// intact, no recovered class-like node carries a MISSING `}` or extends past
// the original class close, and any properly recovered class retains its
// property. Adaptation rows, when present, must never mine following member
// tokens.
func TestTraitAdaptationLeadingBackslashEdgesMoreMalformedUnclosedBeforeMembers(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		hasProperty bool
	}{
		{
			name: "property_member",
			src: `<?php
namespace App;
class C {
    use \Vendor\T1, \Vendor\T2 {
        \Vendor\T1::foo insteadof \Vendor\T2;
    public int $value = 0;
}
`,
			hasProperty: true,
		},
		{
			name: "no_member",
			src: `<?php
namespace App;
class C {
    use \Vendor\T1, \Vendor\T2 {
        \Vendor\T1::foo insteadof \Vendor\T2;
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const filePath = "trait_leading_backslash_edges_more_malformed.php"
			src := tc.src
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

			root := doc.Tree.RootNode()
			if root == nil {
				t.Fatalf("parsed root node is nil")
			}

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

			moreWantPoint := func(offset int) Point {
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
			moreCheckRange := func(label string, r Range, start, end int) {
				if int(r.StartByte) != start || int(r.EndByte) != end {
					t.Errorf("%s range bytes = [%d,%d), want [%d,%d)", label, r.StartByte, r.EndByte, start, end)
				}
				if want := moreWantPoint(start); r.StartPoint != want {
					t.Errorf("%s range start point = %+v, want %+v", label, r.StartPoint, want)
				}
				if want := moreWantPoint(end); r.EndPoint != want {
					t.Errorf("%s range end point = %+v, want %+v", label, r.EndPoint, want)
				}
			}
			moreIsClassLike := func(kind string) bool {
				switch kind {
				case "class_declaration", "anonymous_class", "trait_declaration", "enum_declaration", "interface_declaration":
					return true
				}
				return false
			}
			var moreHasMissingBrace func(*treesitter.Node) bool
			moreHasMissingBrace = func(n *treesitter.Node) bool {
				if n == nil {
					return false
				}
				if n.IsMissing() && n.Kind() == "}" {
					return true
				}
				for i := uint(0); i < n.ChildCount(); i++ {
					if moreHasMissingBrace(n.Child(i)) {
						return true
					}
				}
				return false
			}

			classClose := strings.LastIndex(src, "}")
			if classClose < 0 {
				t.Fatalf("fixture missing original class closing brace")
			}
			classCloseEnd := classClose + 1

			sawProperClass := false
			var moreWalk func(*treesitter.Node)
			moreWalk = func(n *treesitter.Node) {
				if n == nil {
					return
				}
				if moreIsClassLike(n.Kind()) {
					if moreHasMissingBrace(n) {
						t.Errorf("recovered %s contains a MISSING `}` descendant: %s", n.Kind(), n.ToSexp())
					}
					if n.Kind() == "class_declaration" {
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
								t.Errorf("recovered class body ends at %d, want original class closing brace end %d", end, classCloseEnd)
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
							if !moreHasMissingBrace(n) && end == classCloseEnd && closeOK {
								sawProperClass = true
							}
						}
					}
				}
				for i := uint(0); i < n.ChildCount(); i++ {
					moreWalk(n.Child(i))
				}
			}
			moreWalk(root)

			classStart := strings.Index(src, "class C")
			if classStart < 0 {
				t.Fatalf("fixture missing class C")
			}
			classStart += len("class ")
			propertyStart := strings.Index(src, "$value = 0")
			if tc.hasProperty && propertyStart < 0 {
				t.Fatalf("fixture missing $value property")
			}

			classSymbolSeen := false
			propertySeen := false
			for _, s := range symbols {
				if s.Kind == SymbolKindClass && s.Name == `App\C` {
					classSymbolSeen = true
					moreCheckRange("class App\\C", s.Range, classStart, classStart+len("C"))
				}
				if !sawProperClass && (s.Kind == SymbolKindProperty || s.Kind == SymbolKindMethod) {
					t.Errorf("unexpected structural symbol %s %q extracted without a properly closed recovered class", s.Kind, s.Name)
				}
				if sawProperClass && tc.hasProperty && s.Kind == SymbolKindProperty && s.Name == `App\C::$value` {
					propertySeen = true
					moreCheckRange("property App\\C::$value", s.Range, propertyStart, propertyStart+len("$value"))
				}
			}
			if classSymbolSeen && !sawProperClass {
				t.Errorf("extracted class App\\C without a properly closed class_declaration node; recovered tree = %s", root.ToSexp())
			}
			if sawProperClass && tc.hasProperty && !propertySeen {
				t.Errorf("recovered properly closed class lost property App\\C::$value; symbols: %+v", symbols)
			}

			moreForbiddenTokens := []string{"public", "function", "$value", "readc"}
			for _, s := range symbols {
				if s.Kind != SymbolKindTraitAlias {
					continue
				}
				joined := strings.ToLower(strings.Join([]string{
					s.ParentName, s.MethodName, s.AliasName, s.Visibility,
				}, " "))
				for _, token := range moreForbiddenTokens {
					if strings.Contains(joined, token) {
						t.Errorf("malformed trait_alias row %+v contains forbidden token %q", s, token)
					}
				}
				start, end := int(s.Range.StartByte), int(s.Range.EndByte)
				if start < 0 || end > len(src) || start >= end {
					t.Errorf("malformed trait_alias row %+v has invalid byte range [%d,%d) for %d-byte source", s, start, end, len(src))
					continue
				}
				rangeText := strings.ToLower(src[start:end])
				for _, token := range moreForbiddenTokens {
					if strings.Contains(rangeText, token) {
						t.Errorf("malformed trait_alias range %q contains forbidden token %q", src[start:end], token)
					}
				}
				if want := moreWantPoint(start); s.Range.StartPoint != want {
					t.Errorf("malformed trait_alias row %+v start point = %+v, want %+v", s, s.Range.StartPoint, want)
				}
				if want := moreWantPoint(end); s.Range.EndPoint != want {
					t.Errorf("malformed trait_alias row %+v end point = %+v, want %+v", s, s.Range.EndPoint, want)
				}
			}
		})
	}
}

// TestTraitAdaptationLeadingBackslashEdgesMoreLongClassHeaderRecovery pins a
// valid class whose header exceeds the lexical recovery scan's 1024-byte
// lookahead bound before the class body `{`. A long comment between `class`
// and `C` must not hide the class body from trait adaptation recovery: the
// recovered class, property, method, trait-use/trait-alias edges and
// `$this->value` usage all keep their exact original offsets, with no bogus or
// duplicate structural symbols.
func TestTraitAdaptationLeadingBackslashEdgesMoreLongClassHeaderRecovery(t *testing.T) {
	const filePath = "trait_leading_backslash_edges_more_long_header.php"
	const headerPadding = 1500
	src := `<?php
namespace App;
class /* ` + strings.Repeat("x", headerPadding) + ` */ C {
    use \Vendor\T1, \Vendor\T2, \Vendor\T3 {
        \Vendor\T1::foo insteadof \Vendor\T2, \Vendor\T3;
    }
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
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

	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("parsed root node is nil")
	}
	if sexp := root.ToSexp(); !strings.Contains(sexp, "(class_declaration") {
		t.Errorf("parse tree lost class_declaration; sexp = %s", sexp)
	}

	var moreHasParseError func(*treesitter.Node) bool
	moreHasParseError = func(n *treesitter.Node) bool {
		if n == nil {
			return false
		}
		if n.IsError() || n.IsMissing() {
			return true
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			if moreHasParseError(n.Child(i)) {
				return true
			}
		}
		return false
	}
	if moreHasParseError(root) {
		t.Errorf("recovered valid long-header class contains an ERROR or MISSING node: %s", root.ToSexp())
	}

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

	moreWantPoint := func(offset int) Point {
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
	moreCheckRange := func(label string, r Range, start, end int) {
		if int(r.StartByte) != start || int(r.EndByte) != end {
			t.Errorf("%s range bytes = [%d,%d), want [%d,%d)", label, r.StartByte, r.EndByte, start, end)
		}
		if want := moreWantPoint(start); r.StartPoint != want {
			t.Errorf("%s range start point = %+v, want %+v", label, r.StartPoint, want)
		}
		if want := moreWantPoint(end); r.EndPoint != want {
			t.Errorf("%s range end point = %+v, want %+v", label, r.EndPoint, want)
		}
	}

	moreKindCounts := map[SymbolKind]int{}
	moreStructuralCount := 0
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			continue
		}
		moreKindCounts[s.Kind]++
		moreStructuralCount++
	}
	const wantStructural = 1 + 1 + 1 + 3 + 3
	if moreStructuralCount != wantStructural {
		t.Errorf("structural symbol count = %d, want %d (all symbols: %+v)", moreStructuralCount, wantStructural, symbols)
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
		if got := moreKindCounts[want.kind]; got != want.n {
			t.Errorf("symbol count for kind %q = %d, want %d (all symbols: %+v)", want.kind, got, want.n, symbols)
		}
	}

	moreFindOne := func(kind SymbolKind, name string) (Symbol, bool) {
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

	classTail := "*/ C {"
	classTailStart := strings.Index(src, classTail)
	if classTailStart < 0 {
		t.Fatalf("fixture missing long class header tail %q", classTail)
	}
	classStart := classTailStart + len("*/ ")
	propertyStart := strings.Index(src, "$value = 0")
	if propertyStart < 0 {
		t.Fatalf("fixture missing $value property")
	}
	methodNameStart := strings.Index(src, "function readC")
	if methodNameStart < 0 {
		t.Fatalf("fixture missing readC method")
	}
	methodNameStart += len("function ")

	if s, ok := moreFindOne(SymbolKindClass, `App\C`); ok {
		moreCheckRange("class App\\C", s.Range, classStart, classStart+len("C"))
		if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "C" {
			t.Errorf("class range text = %q, want %q", got, "C")
		}
	}
	if s, ok := moreFindOne(SymbolKindProperty, `App\C::$value`); ok {
		if s.ParentName != `App\C` {
			t.Errorf("property parent = %q, want %q", s.ParentName, `App\C`)
		}
		moreCheckRange("property App\\C::$value", s.Range, propertyStart, propertyStart+len("$value"))
		if got := src[int(s.Range.StartByte):int(s.Range.EndByte)]; got != "$value" {
			t.Errorf("property range text = %q, want %q", got, "$value")
		}
	}
	if s, ok := moreFindOne(SymbolKindMethod, `App\C::readC`); ok {
		if s.ParentName != `App\C` {
			t.Errorf("method parent = %q, want %q", s.ParentName, `App\C`)
		}
		moreCheckRange("method App\\C::readC", s.Range, methodNameStart, methodNameStart+len("readC"))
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
		if want := moreWantPoint(start); s.Range.StartPoint != want {
			t.Errorf("symbol %s %q start point = %+v, want %+v", s.Kind, s.Name, s.Range.StartPoint, want)
		}
		if want := moreWantPoint(end); s.Range.EndPoint != want {
			t.Errorf("symbol %s %q end point = %+v, want %+v", s.Kind, s.Name, s.Range.EndPoint, want)
		}
	}

	wantTraits := []string{`\Vendor\T1`, `\Vendor\T2`, `\Vendor\T3`}
	var moreGotTraitUses []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindTraitUse {
			moreGotTraitUses = append(moreGotTraitUses, s)
		}
	}
	if len(moreGotTraitUses) != len(wantTraits) {
		t.Errorf("got %d trait_use rows, want %d: %+v", len(moreGotTraitUses), len(wantTraits), moreGotTraitUses)
	} else {
		for i, wantTrait := range wantTraits {
			s := moreGotTraitUses[i]
			if s.Name != `App\C` {
				t.Errorf("trait_use[%d] class = %q, want %q", i, s.Name, `App\C`)
			}
			if s.ParentName != wantTrait {
				t.Errorf("trait_use[%d] trait = %q, want %q", i, s.ParentName, wantTrait)
			}
			start := strings.Index(src, wantTrait)
			if start < 0 {
				t.Fatalf("fixture missing trait name %q", wantTrait)
			}
			moreCheckRange("trait_use "+wantTrait, s.Range, start, start+len(wantTrait))
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != wantTrait {
				t.Errorf("trait_use[%d] range text = %q, want %q", i, gotText, wantTrait)
			}
		}
	}

	const clause = `\Vendor\T1::foo insteadof \Vendor\T2, \Vendor\T3`
	clauseStart := strings.Index(src, clause)
	if clauseStart < 0 {
		t.Fatalf("fixture missing adaptation clause")
	}
	clauseEnd := clauseStart + len(clause)
	wantAliases := []struct {
		trait    string
		excluded bool
	}{
		{`\Vendor\T1`, false},
		{`\Vendor\T2`, true},
		{`\Vendor\T3`, true},
	}
	var moreGotAliases []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindTraitAlias {
			moreGotAliases = append(moreGotAliases, s)
		}
	}
	if len(moreGotAliases) != len(wantAliases) {
		t.Errorf("got %d trait_alias rows, want %d: %+v", len(moreGotAliases), len(wantAliases), moreGotAliases)
	} else {
		for i, want := range wantAliases {
			s := moreGotAliases[i]
			if s.Name != `App\C` {
				t.Errorf("trait_alias[%d] class = %q, want %q", i, s.Name, `App\C`)
			}
			if s.ParentName != want.trait {
				t.Errorf("trait_alias[%d] trait = %q, want %q", i, s.ParentName, want.trait)
			}
			if s.MethodName != "foo" {
				t.Errorf("trait_alias[%d] method = %q, want %q", i, s.MethodName, "foo")
			}
			if s.Excluded != want.excluded {
				t.Errorf("trait_alias[%d] excluded = %v, want %v", i, s.Excluded, want.excluded)
			}
			if s.AliasName != "" || s.Visibility != "" {
				t.Errorf("trait_alias[%d] unexpected alias/visibility = %q/%q", i, s.AliasName, s.Visibility)
			}
			moreCheckRange("trait_alias clause", s.Range, clauseStart, clauseEnd)
			if gotText := src[int(s.Range.StartByte):int(s.Range.EndByte)]; gotText != clause {
				t.Errorf("trait_alias[%d] range text = %q, want %q", i, gotText, clause)
			}
		}
	}

	const access = `$this->value`
	accessStart := strings.Index(src, access)
	if accessStart < 0 {
		t.Fatalf("fixture missing %q", access)
	}
	valueStart := accessStart + len(`$this->`)
	valueEnd := valueStart + len("value")

	var moreRawUsage []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
			moreRawUsage = append(moreRawUsage, s)
		}
	}
	if len(moreRawUsage) != 1 {
		t.Fatalf("got %d usage symbols at $this->value, want 1: %+v", len(moreRawUsage), moreRawUsage)
	}
	if moreRawUsage[0].Name != "value" {
		t.Errorf("raw usage name = %q, want %q", moreRawUsage[0].Name, "value")
	}
	moreCheckRange("raw usage $this->value", moreRawUsage[0].Range, valueStart, valueEnd)

	resolved := ResolveLocalUsageTypes(doc, symbols)
	var moreResolvedUsage []Symbol
	for _, s := range resolved {
		if s.Kind == SymbolKindUsage && int(s.Range.StartByte) == valueStart && int(s.Range.EndByte) == valueEnd {
			moreResolvedUsage = append(moreResolvedUsage, s)
		}
	}
	if len(moreResolvedUsage) != 1 {
		t.Fatalf("got %d resolved usage symbols at $this->value, want 1: %+v", len(moreResolvedUsage), moreResolvedUsage)
	}
	if moreResolvedUsage[0].Name != `App\C::$value` {
		t.Errorf("resolved $this->value usage = %q, want %q", moreResolvedUsage[0].Name, `App\C::$value`)
	}
}
