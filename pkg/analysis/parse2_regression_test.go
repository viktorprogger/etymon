package analysis

import (
	"context"
	"strings"
	"testing"
)

// TestParse2BacktickStringSkippedByGroupUseScanner pins the lexical half of
// PARSE-2: scanLeadingBackslashGroupUses must skip backtick shell strings, so
// a `?>` embedded in a backtick string cannot exit PHP mode early and hide a
// following leading-backslash group use declaration.
func TestParse2BacktickStringSkippedByGroupUseScanner(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n$cmd = `echo ?>`;\nuse \\Vendor\\{Thing};\nclass C { public function f(): void {} }\n")

	wantSlash := strings.Index(string(src), "\\Vendor")
	if wantSlash < 0 {
		t.Fatalf("fixture missing leading-backslash group use")
	}

	ranges := scanLeadingBackslashGroupUses(src, 0, len(src))
	if len(ranges) != 1 {
		t.Fatalf("scanLeadingBackslashGroupUses() = %v, want one range at %d (backtick string must not exit PHP mode)",
			ranges, wantSlash)
	}
	if ranges[0] != [2]int{wantSlash, wantSlash + 1} {
		t.Errorf("scanLeadingBackslashGroupUses() range = %v, want [%d %d]", ranges[0], wantSlash, wantSlash+1)
	}
	if got := string(src[ranges[0][0]:ranges[0][1]]); got != "\\" {
		t.Errorf("reported range text = %q, want %q", got, "\\")
	}
}

// TestParse2BacktickStringDoesNotHideLeadingBackslashGroupUse pins PARSE-2:
// the full parse path must skip backtick shell strings so a `?>` inside one
// cannot hide the following `use \Vendor\{Thing};`. The file must recover its
// declarations instead of collapsing into ERROR nodes with no symbols.
func TestParse2BacktickStringDoesNotHideLeadingBackslashGroupUse(t *testing.T) {
	const src = "<?php\nnamespace App;\n$cmd = `echo ?>`;\nuse \\Vendor\\{Thing};\nclass C { public function f(): void {} }\n"

	doc, err := Parse(context.Background(), []byte(src), "backtick_group_use.php")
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
	if nodeContainsParseError(root) {
		t.Errorf("parse recovery left ERROR/MISSING nodes; sexp = %s", root.ToSexp())
	}

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	foundClass := false
	foundMethod := false
	for _, s := range symbols {
		switch {
		case s.Kind == SymbolKindClass && s.Name == "App\\C":
			foundClass = true
		case s.Kind == SymbolKindMethod && s.Name == "App\\C::f":
			foundMethod = true
		}
	}
	if !foundClass {
		t.Errorf("missing class symbol App\\C after backtick-shell-string recovery; symbols=%v",
			parse2SymbolSummary(symbols))
	}
	if !foundMethod {
		t.Errorf("missing method symbol App\\C::f after backtick-shell-string recovery; symbols=%v",
			parse2SymbolSummary(symbols))
	}
}

func parse2SymbolSummary(symbols []Symbol) []string {
	out := make([]string, 0, len(symbols))
	for _, s := range symbols {
		out = append(out, string(s.Kind)+" "+s.Name)
	}
	return out
}
