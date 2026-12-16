package analysis

import (
	"context"
	"strings"
	"testing"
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
