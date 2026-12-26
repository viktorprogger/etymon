package analysis

import (
	"strings"
	"testing"
)

// assertTraitAdaptationsAvoidSubstrings reports any adaptation row whose
// serialized fields contain one of the forbidden malformed-member tokens.
func assertTraitAdaptationsAvoidSubstrings(t *testing.T, rows []extractedTraitAdaptation, forbidden ...string) {
	t.Helper()
	for _, row := range rows {
		joined := strings.ToLower(strings.Join([]string{
			row.trait, row.method, row.alias, row.visibility,
		}, " "))
		for _, token := range forbidden {
			if strings.Contains(joined, strings.ToLower(token)) {
				t.Errorf("malformed trait adaptation row %+v contains forbidden token %q", row, token)
			}
		}
	}
}

// TestTraitAdaptationMalformedMissingSemicolonBeforeProperty pins that an
// adaptation clause with a missing semicolon immediately followed by a class
// property is rejected as incomplete instead of mining the property tokens as
// additional `insteadof` exclusion rows.
func TestTraitAdaptationMalformedMissingSemicolonBeforeProperty(t *testing.T) {
	src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        A::foo insteadof B
    public $x = 1;
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertTraitAdaptationsAvoidSubstrings(t, got, "public", "function", "$x", "1")
	assertExtractedTraitAdaptations(t, got, nil)
}

// TestTraitAdaptationMalformedMissingSemicolonBeforeMethod pins that an
// adaptation clause with a missing semicolon immediately followed by a method
// declaration is rejected as incomplete instead of emitting a bogus
// `App\Bpublicfunctionm()` style exclusion row.
func TestTraitAdaptationMalformedMissingSemicolonBeforeMethod(t *testing.T) {
	src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        A::foo insteadof B
        public function m() {
            foreach ($xs as $x) {
                echo $x;
            }
        }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertTraitAdaptationsAvoidSubstrings(t, got, "public", "function", "foreach", "$x")
	assertExtractedTraitAdaptations(t, got, nil)
}

// TestTraitAdaptationMalformedUnclosedBeforeControlFlow pins that an unclosed
// adaptation block after a valid terminated clause must not mine a following
// control-flow statement such as `foreach ($xs as $x)` as an alias clause.
func TestTraitAdaptationMalformedUnclosedBeforeControlFlow(t *testing.T) {
	t.Run("foreach_statement", func(t *testing.T) {
		src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        A::foo as bar;
        foreach ($xs as $x) {
            echo $x;
        }
}
`
		got := extractTraitAdaptationsForTest(t, src)
		assertTraitAdaptationsAvoidSubstrings(t, got, "foreach", "$x")
		assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
			{trait: "App\\A", method: "foo", alias: "bar"},
		})
	})

	t.Run("if_statement", func(t *testing.T) {
		src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        A::foo as bar;
        if ($xs) {
            echo $xs;
        }
}
`
		got := extractTraitAdaptationsForTest(t, src)
		assertTraitAdaptationsAvoidSubstrings(t, got, "if", "$xs")
		assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
			{trait: "App\\A", method: "foo", alias: "bar"},
		})
	})
}

// TestTraitAdaptationMalformedAttributeIsNotComment pins that a PHP 8
// attribute directly after a terminated clause is not treated as a `#` comment
// that hides the following method declaration and lets a nested `foreach
// ($xs as $x)` body be mined as a bogus alias/dependency row.
func TestTraitAdaptationMalformedAttributeIsNotComment(t *testing.T) {
	src := `<?php
namespace App;
trait A { public function foo(): void {} }
class C {
    use A {
        A::foo as bar;
        #[Deprecated] public function m() {
            foreach ($xs as $x) {
                echo $x;
            }
        }
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertTraitAdaptationsAvoidSubstrings(t, got, "foreach", "$x", "public", "function")
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo", alias: "bar"},
	})
}

// TestTraitAdaptationMalformedPositiveControl keeps a well-formed adaptation
// block green alongside the malformed regression cases.
func TestTraitAdaptationMalformedPositiveControl(t *testing.T) {
	src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        A::foo insteadof B;
        B::foo as private;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo"},
		{trait: "App\\B", method: "foo", excluded: true},
		{trait: "App\\B", method: "foo", visibility: "private"},
	})
}
