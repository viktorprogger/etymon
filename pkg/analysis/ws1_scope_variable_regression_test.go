package analysis

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const ws1ScopePreamble = `<?php
namespace App;

class ScopeA {
    public function uniqueA(): ScopeB {}
    public function items(): array {}
    public function check(): bool {}
    public function ready(): bool {}
}

class ScopeB {
    public function uniqueB(): void {}
    public function items(): array {}
    public function check(): bool {}
    public function ready(): bool {}
}
`

func resolveWS1Usages(t *testing.T, body string) (resolved, bare []string) {
	t.Helper()

	src := ws1ScopePreamble + "\n" + body + "\n"
	doc, err := Parse(context.Background(), []byte(src), "ws1_scope.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	return classifyUsages(ResolveLocalUsageTypes(doc, symbols))
}

func TestWS1Scope1SwitchBodiesAreWalked(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		resolved []string
		bare     []string
	}{
		{
			name: "case and default member calls resolve",
			body: `function switchBody(ScopeA $a, int $mode): void {
    switch ($mode) {
        case 1:
            $a->uniqueA();
            break;
        default:
            $a->uniqueA();
    }
}`,
			resolved: []string{"App\\ScopeA::uniqueA", "App\\ScopeA::uniqueA"},
		},
		{
			name: "assignment inside case updates post-switch scope",
			body: `function switchAssignment(): void {
    $a = new ScopeB();
    switch (1) {
        case 1:
            $a = new ScopeA();
            break;
    }
    $a->uniqueA();
}`,
			resolved: []string{"App\\ScopeA::uniqueA"},
		},
		{
			name: "assignment only inside case reaches post-switch scope",
			body: `function switchCaseOnly(): void {
    switch (1) {
        case 1:
            $a = new ScopeA();
            break;
    }
    $a->uniqueA();
}`,
			resolved: []string{"App\\ScopeA::uniqueA"},
		},
		{
			name: "case results merge after switch",
			body: `function switchMerged(): void {
    switch (1) {
        case 1:
            $x = new ScopeA();
            break;
        case 2:
            $x = new ScopeB();
            break;
    }
    $x->uniqueA();
    $x->uniqueB();
}`,
			resolved: []string{"App\\ScopeA::uniqueA", "App\\ScopeB::uniqueB"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, bare := resolveWS1Usages(t, tt.body)
			if !reflect.DeepEqual(resolved, tt.resolved) {
				t.Fatalf("resolved usages = %v, want %v (bare = %v)", resolved, tt.resolved, bare)
			}
			if !reflect.DeepEqual(bare, tt.bare) {
				t.Fatalf("bare usages = %v, want %v", bare, tt.bare)
			}
		})
	}
}

func TestWS1Scope2LoopHeadersUseEntryEnvironment(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		resolved []string
	}{
		{
			name:     "foreach collection before body",
			body:     `function foreachHeader(ScopeA $a): void { foreach ($a->items() as $item) { $a = new ScopeB(); } }`,
			resolved: []string{"App\\ScopeA::items"},
		},
		{
			name:     "for condition before body",
			body:     `function forHeader(ScopeA $a): void { for ($i = 0; $a->check(); $i++) { $a = new ScopeB(); } }`,
			resolved: []string{"App\\ScopeA::check"},
		},
		{
			name:     "while condition before body",
			body:     `function whileHeader(ScopeA $a): void { while ($a->ready()) { $a = new ScopeB(); } }`,
			resolved: []string{"App\\ScopeA::ready"},
		},
		{
			name:     "do while condition after body",
			body:     `function doWhileBody(ScopeA $a): void { do { $a = new ScopeB(); } while ($a->ready()); }`,
			resolved: []string{"App\\ScopeB::ready"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, bare := resolveWS1Usages(t, tt.body)
			if !reflect.DeepEqual(resolved, tt.resolved) {
				t.Fatalf("resolved usages = %v, want %v (bare = %v)", resolved, tt.resolved, bare)
			}
		})
	}
}

// TestWS1Scope2ForUpdateRunsAfterBody pins the for-loop evaluation order: the
// update expression runs after the body, so the first iteration body still sees
// the pre-loop type of $a. Walking the update before the body retypes $a as
// ScopeB inside the body and resolves $a->uniqueA() against the wrong class.
func TestWS1Scope2ForUpdateRunsAfterBody(t *testing.T) {
	body := `function forUpdateOrder(): void {
    $a = new ScopeA();
    for ($i = 0; $a->check(); $a = new ScopeB()) {
        $a->uniqueA();
        $a->uniqueB();
    }
    $a->uniqueB();
}`

	resolved, bare := resolveWS1Usages(t, body)
	if !slices.Contains(resolved, "App\\ScopeA::check") {
		t.Fatalf("loop condition must resolve against ScopeA, got resolved = %v (bare = %v)", resolved, bare)
	}
	for _, usage := range resolved {
		if strings.Contains(usage, "ScopeB::uniqueA") {
			t.Fatalf("$a->uniqueA() must not resolve against the post-update ScopeB type, got resolved = %v (bare = %v)", resolved, bare)
		}
	}
	// The body executes before the update expression, so $a is still ScopeA on
	// the first iteration. A fix that drops the update walk would pass the body
	// assertion but lose the ScopeB type after the loop.
	if !slices.Contains(resolved, "App\\ScopeA::uniqueA") {
		t.Fatalf("loop body must resolve $a->uniqueA() against ScopeA, got resolved = %v (bare = %v)", resolved, bare)
	}
	if !slices.Contains(resolved, "App\\ScopeB::uniqueB") {
		t.Fatalf("post-loop $a->uniqueB() must resolve against the update expression type, got resolved = %v (bare = %v)", resolved, bare)
	}
}

func TestWS1Scope3AnonymousClassDoesNotInheritOuterThis(t *testing.T) {
	body := `class ScopeAnonymousHost {
    public int $prop = 0;
    public function uniqueOuter(): void {}
    public function build(): void {
        $anon = new class {
            public function go(): void {
                $this->prop;
                $this->uniqueOuter();
            }
        };
    }
}`

	resolved, bare := resolveWS1Usages(t, body)
	if len(resolved) != 0 {
		t.Fatalf("anonymous class $this must not resolve to outer class members, got resolved = %v", resolved)
	}
	wantBare := []string{"prop", "uniqueOuter"}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v", bare, wantBare)
	}
}

// TestWS1Scope3AnonymousClassConstructorArgumentsUseEnclosingScope ensures the
// argument list of `new class(...)` is evaluated in the enclosing scope: $a and
// $this keep their enclosing types there, while the anonymous class body itself
// still inherits no outer class binding.
func TestWS1Scope3AnonymousClassConstructorArgumentsUseEnclosingScope(t *testing.T) {
	body := `class ScopeAnonArgsHost {
    public function hostOnly(): void {}
    public function build(ScopeA $a): void {
        $anon = new class($a->uniqueA(), $this->hostOnly()) {
            public function go(): void {
                $this->hostOnly();
                $this->uniqueA();
            }
        };
    }
}`

	resolved, bare := resolveWS1Usages(t, body)
	wantResolved := []string{"App\\ScopeA::uniqueA", "App\\ScopeAnonArgsHost::hostOnly"}
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v (bare = %v)", resolved, wantResolved, bare)
	}
	wantBare := []string{"hostOnly", "uniqueA"}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v (resolved = %v)", bare, wantBare, resolved)
	}
}

func TestWS1Scope4NestedNamedFunctionDoesNotBindThis(t *testing.T) {
	body := `class ScopeInnerHost {
    public int $prop = 0;
    public function outer(): void {
        function inner(): void {
            $this->prop;
        }
    }
}`

	resolved, bare := resolveWS1Usages(t, body)
	if len(resolved) != 0 {
		t.Fatalf("nested named function $this must not bind the enclosing class, got resolved = %v", resolved)
	}
	wantBare := []string{"prop"}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v", bare, wantBare)
	}
}

func TestWS1Ren2RenameFromArrowFunctionRenamesOuterBinding(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $h = fn() => $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 3), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 3 {
		t.Fatalf("arrow-function selection must rename the outer binding and arrow occurrence, got %d: %+v", len(edits), edits)
	}
	for _, text := range renamedTexts(t, edits) {
		if text != "$renamed" {
			t.Errorf("unexpected replacement %q", text)
		}
	}
}

func TestWS1Ren2RenameFromNestedClosureUseChainRenamesAllLayers(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $g = function () use ($x) {
        echo $x;
        $h = function () use ($x) { return $x; };
    };
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 6), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 6 {
		t.Fatalf("nested use-chain selection must rename every linked occurrence, got %d: %+v", len(edits), edits)
	}
	for _, text := range renamedTexts(t, edits) {
		if text != "$renamed" {
			t.Errorf("unexpected replacement %q", text)
		}
	}
}

// ws1ExpectedEdits turns 1-based occurrences of "$x" in src into the exact
// edits a rename to text must produce, in ascending offset order.
func ws1ExpectedEdits(t *testing.T, src, text string, occurrences ...int) []RangeEdit {
	t.Helper()
	edits := make([]RangeEdit, 0, len(occurrences))
	for _, nth := range occurrences {
		start := offsetOf(t, src, "$x", nth)
		edits = append(edits, RangeEdit{Start: start, End: start + len("$x"), Text: text})
	}
	return edits
}

func ws1AssertEdits(t *testing.T, edits, want []RangeEdit) {
	t.Helper()
	if !reflect.DeepEqual(edits, want) {
		t.Fatalf("rename edits = %+v, want %+v", edits, want)
	}
}

func TestWS1Ren2ArrowParameterShadowingDoesNotRenameOuter(t *testing.T) {
	// Occurrences of "$x": 1 outer parameter, 2 outer use, 3 arrow parameter,
	// 4 arrow body.
	src := `<?php
function f($x) {
    echo $x;
    $h = fn($x) => $x;
}
`

	// Selecting inside the arrow scope renames only the arrow parameter and its
	// body; the offsets prove the outer binding is untouched.
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 4), "shadowed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	ws1AssertEdits(t, edits, ws1ExpectedEdits(t, src, "$shadowed", 3, 4))

	// Selecting the outer binding renames the outer parameter and its use, and
	// must skip the arrow parameter and body that shadow it.
	outerDoc := parseVariablesDoc(t, src)
	outerEdits, err := CollectVariableRenameEdits(outerDoc, offsetOf(t, src, "$x", 1), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits(outer) failed: %v", err)
	}
	ws1AssertEdits(t, outerEdits, ws1ExpectedEdits(t, src, "$renamed", 1, 2))
}

func TestWS1Ren2ArrowParameterShadowingFromArrowParameterRenamesArrowScopeOnly(t *testing.T) {
	// Selecting the shadowing arrow parameter itself must not climb out to the
	// outer binding either.
	src := `<?php
function f($x) {
    echo $x;
    $h = fn($x) => $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 3), "shadowed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	ws1AssertEdits(t, edits, ws1ExpectedEdits(t, src, "$shadowed", 3, 4))
}

func TestWS1Ren3RenameSkipsUncapturedClosureVariables(t *testing.T) {
	src := `<?php
function f($x) {
    echo $x;
    $local = function () { $x = 1; return $x; };
    $global = function () { global $x; return $x; };
    $other = 2;
    $capturesOther = function () use ($other) { $x = 3; return $x; };
    echo $x;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$x", 1), "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits failed: %v", err)
	}
	if len(edits) != 3 {
		t.Fatalf("outer rename must skip uncaptured closure-local/global variables, got %d: %+v", len(edits), edits)
	}
	for _, text := range renamedTexts(t, edits) {
		if text != "$renamed" {
			t.Errorf("unexpected replacement %q", text)
		}
	}
}

func TestWS1Var1ByRefPromotedPropertyRejectedByVariablePath(t *testing.T) {
	src := `<?php
class P {
    public function __construct(private int &$dep) {}
    public function run(): void {
        $local = 1;
        echo $local;
    }
}
`
	doc := parseVariablesDoc(t, src)
	offset := offsetOf(t, src, "$dep", 1) + 1
	if _, _, _, err := VariableAt(doc, offset); !errors.Is(err, ErrNoVariableAtPosition) {
		t.Errorf("VariableAt(by-ref promoted property) error = %v, want ErrNoVariableAtPosition", err)
	}
	if _, err := CollectVariableRenameEdits(doc, offset, "renamed"); !errors.Is(err, ErrNoVariableAtPosition) {
		t.Errorf("CollectVariableRenameEdits(by-ref promoted property) error = %v, want ErrNoVariableAtPosition", err)
	}

	// Ordinary by-reference parameters remain local variables.
	funcSrc := `<?php
function byRef(&$value) {
    echo $value;
}
`
	funcDoc := parseVariablesDoc(t, funcSrc)
	funcOffset := offsetOf(t, funcSrc, "$value", 1) + 1
	if name, _, _, err := VariableAt(funcDoc, funcOffset); err != nil || name != "value" {
		t.Errorf("VariableAt(by-ref parameter) = (%q, %v), want (\"value\", nil)", name, err)
	}
	edits, err := CollectVariableRenameEdits(funcDoc, funcOffset, "renamed")
	if err != nil {
		t.Fatalf("CollectVariableRenameEdits(by-ref parameter) failed: %v", err)
	}
	if len(edits) != 2 {
		t.Fatalf("by-ref parameter rename = %d edits, want 2: %+v", len(edits), edits)
	}
}
