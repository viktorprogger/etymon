package analysis

import (
	"context"
	"errors"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

func parseVariablesDoc(t *testing.T, src string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})
	return doc
}

// offsetOf returns the byte offset of the nth occurrence of needle (1-based).
func offsetOf(t *testing.T, src, needle string, nth int) int {
	t.Helper()
	idx := -1
	for i := 0; i < nth; i++ {
		next := strings.Index(src[idx+1:], needle)
		if next < 0 {
			t.Fatalf("%q occurrence %d not found", needle, nth)
		}
		idx = idx + 1 + next
	}
	return idx
}

func renamedTexts(t *testing.T, edits []RangeEdit) []string {
	t.Helper()
	out := make([]string, len(edits))
	for i, edit := range edits {
		out[i] = edit.Text
	}
	return out
}

func TestCollectVariableRenameEditsClosureAndArrow(t *testing.T) {
	src := `<?php
function f($x) {
    $x = 1;
    echo $x;
    $g = function () use ($x) { return $x; };
    $h = fn() => $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 1), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 6 {
		t.Fatalf("expected 6 occurrences, got %d: %+v", len(edits), edits)
	}
	for _, text := range renamedTexts(t, edits) {
		if text != "$renamed" {
			t.Errorf("unexpected replacement %q", text)
		}
	}
}

func TestCollectVariableRenameEditsSkipsShadowedClosureParameter(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $g = function ($x) { return $x; };
    echo $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 1), "outer")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 3 {
		t.Fatalf("expected only outer occurrences, got %d: %+v", len(edits), edits)
	}
}

func TestCollectVariableRenameEditsSkipsNestedNamedFunction(t *testing.T) {
	src := `<?php
function f($x) {
    function inner($x) { return $x; }
    return $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 1), "outer")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 2 {
		t.Fatalf("expected outer scope only, got %d: %+v", len(edits), edits)
	}
}

func TestCollectVariableRenameEditsBindings(t *testing.T) {
	src := `<?php
function f($items) {
    foreach ($items as $item) { echo $item; }
    try { g(); } catch (\Exception $e) { echo $e; }
    [$a, $b] = $items;
    echo $a;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "as $item", 1)+len("as ")+1, "entry")
	if err != nil || len(edits) != 2 {
		t.Fatalf("foreach rename = %d edits, err %v", len(edits), err)
	}
	edits, err = CollectVariableRenameEdits(doc, offsetOf(t, src, "catch (\\Exception $e", 1)+len("catch (\\Exception ")+1, "err")
	if err != nil || len(edits) != 2 {
		t.Fatalf("catch rename = %d edits, err %v", len(edits), err)
	}
	edits, err = CollectVariableRenameEdits(doc, offsetOf(t, src, "$a", 1), "first")
	if err != nil || len(edits) != 2 {
		t.Fatalf("list rename = %d edits, err %v", len(edits), err)
	}
}

func TestCollectVariableRenameEditsFromUseClauseRenamesOuter(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $g = function () use ($x) { return $x; };
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 3), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 4 {
		t.Fatalf("use-clause rename must include outer binding, got %d: %+v", len(edits), edits)
	}
}

func TestCollectVariableRenameEditsRejectsSpecialVariables(t *testing.T) {
	src := `<?php
function f() {
    $this->run();
    echo $_GET['a'];
}
`
	doc := parseVariablesDoc(t, src)
	if _, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$this", 1), "that"); err == nil {
		t.Fatal("expected $this to be rejected")
	}
	if _, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$_GET", 1), "params"); err == nil {
		t.Fatal("expected superglobal to be rejected")
	}
	if _, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$this", 1), "1bad"); err == nil {
		t.Fatal("expected invalid new name to be rejected")
	}
}

func TestCollectVariableRenameEditsClosureBodyFollowsUseBinding(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $g = function () use ($x) { return $x + 1; };
}
`
	doc := parseVariablesDoc(t, src)
	// Select the inner `$x` in the closure body (last occurrence).
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 4), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 4 {
		t.Fatalf("curve use-bound variable rename must cover outer and closure, got %d: %+v", len(edits), edits)
	}
}

func TestVariableRenameDeclinesPropertyDeclarations(t *testing.T) {
	src := `<?php
class P {
    public int $value = 0;
    public function __construct(private int $promoted = 1) {}
    public function run() {
        $local = 1;
        echo $local;
    }
}
`
	doc := parseVariablesDoc(t, src)
	for _, needle := range []string{"$value", "$promoted"} {
		offset := offsetOf(t, src, needle, 1) + 1
		if _, _, _, err := VariableAt(doc, offset); !errors.Is(err, ErrNoVariableAtPosition) {
			t.Errorf("VariableAt(%s) error = %v, want ErrNoVariableAtPosition", needle, err)
		}
		if _, err := CollectVariableRenameEdits(doc, offset, "renamed"); !errors.Is(err, ErrNoVariableAtPosition) {
			t.Errorf("CollectVariableRenameEdits(%s) error = %v, want ErrNoVariableAtPosition", needle, err)
		}
	}

	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$local", 1)+1, "renamed")
	if err != nil {
		t.Fatalf("local variable rename failed: %v", err)
	}
	if len(edits) != 2 {
		t.Fatalf("expected local declaration and use renamed, got %+v", edits)
	}
}

// firstNodeOfKind returns the first named node of kind in the subtree rooted
// at n, in source order.
func firstNodeOfKind(n *treesitter.Node, kind string) *treesitter.Node {
	if n == nil {
		return nil
	}
	if n.Kind() == kind {
		return n
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if found := firstNodeOfKind(n.NamedChild(i), kind); found != nil {
			return found
		}
	}
	return nil
}

func TestScopeKindPredicates(t *testing.T) {
	tests := []struct {
		kind    string
		scope   bool
		named   bool
		closure bool
	}{
		{"function_definition", true, true, false},
		{"method_declaration", true, true, false},
		{"anonymous_function", true, false, true},
		{"arrow_function", true, false, true},
		{"class_declaration", false, false, false},
		{"compound_statement", false, false, false},
	}
	for _, tt := range tests {
		if got := isScopeKind(tt.kind); got != tt.scope {
			t.Errorf("isScopeKind(%q) = %v, want %v", tt.kind, got, tt.scope)
		}
		if got := isNamedScopeKind(tt.kind); got != tt.named {
			t.Errorf("isNamedScopeKind(%q) = %v, want %v", tt.kind, got, tt.named)
		}
		if got := isClosureKind(tt.kind); got != tt.closure {
			t.Errorf("isClosureKind(%q) = %v, want %v", tt.kind, got, tt.closure)
		}
	}
}

func TestClosureUseModel(t *testing.T) {
	src := `<?php
$fn = function () use ($a, &$b, $c) { return $a + $b + $c; };
$arrow = fn() => $a;
`
	doc := parseVariablesDoc(t, src)
	closure := firstNodeOfKind(doc.Tree.RootNode(), "anonymous_function")
	if closure == nil {
		t.Fatal("anonymous function not found")
	}
	useClause := closureUseClause(closure)
	if useClause == nil {
		t.Fatal("use clause not found")
	}
	if got := strings.Join(closureUseVariableNames(useClause, doc.Content), ","); got != "$a,$b,$c" {
		t.Errorf("closure use variables = %q, want %q", got, "$a,$b,$c")
	}
	for _, name := range []string{"a", "b", "c"} {
		if !closureUseContains(closure, name, doc.Content) {
			t.Errorf("closureUseContains(%q) = false, want true", name)
		}
	}
	if closureUseContains(closure, "d", doc.Content) {
		t.Error("closureUseContains(\"d\") = true, want false")
	}

	arrow := firstNodeOfKind(doc.Tree.RootNode(), "arrow_function")
	if arrow == nil {
		t.Fatal("arrow function not found")
	}
	if closureUseClause(arrow) != nil {
		t.Error("arrow function must not have a use clause")
	}
	if names := closureUseVariableNames(closureUseClause(arrow), doc.Content); names != nil {
		t.Errorf("arrow function use variables = %v, want nil", names)
	}
}

func TestScopeIsStatic(t *testing.T) {
	tests := []struct {
		name string
		src  string
		kind string
		want bool
	}{
		{"plain closure", `<?php $f = function () {};`, "anonymous_function", false},
		{"static closure", `<?php $f = static function () {};`, "anonymous_function", true},
		{"static arrow", `<?php $f = static fn() => 1;`, "arrow_function", true},
		{"instance method", `<?php class C { public function m() {} }`, "method_declaration", false},
		{"static method", `<?php class C { public static function m() {} }`, "method_declaration", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := parseVariablesDoc(t, tt.src)
			scope := firstNodeOfKind(doc.Tree.RootNode(), tt.kind)
			if scope == nil {
				t.Fatalf("%s not found", tt.kind)
			}
			if got := scopeIsStatic(scope); got != tt.want {
				t.Errorf("scopeIsStatic() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestThisBindingFor(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		kind    string
		inClass bool
		want    thisBinding
	}{
		{"closure inherits", `<?php $f = function () {};`, "anonymous_function", true, thisInherited},
		{"static closure unbound", `<?php $f = static function () {};`, "anonymous_function", true, thisUnbound},
		{"arrow inherits", `<?php $f = fn() => 1;`, "arrow_function", true, thisInherited},
		{"method binds class", `<?php class C { public function m() {} }`, "method_declaration", true, thisFromClass},
		{"static method unbound", `<?php class C { public static function m() {} }`, "method_declaration", true, thisUnbound},
		{"function outside class unbound", `<?php function f() {}`, "function_definition", false, thisUnbound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := parseVariablesDoc(t, tt.src)
			scope := firstNodeOfKind(doc.Tree.RootNode(), tt.kind)
			if scope == nil {
				t.Fatalf("%s not found", tt.kind)
			}
			if got := thisBindingFor(scope, tt.inClass); got != tt.want {
				t.Errorf("thisBindingFor() = %v, want %v", got, tt.want)
			}
		})
	}
}
