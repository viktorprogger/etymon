package analysis

import "testing"

// TestTraitAdaptationAfterMultiExclusion pins the contract that every
// adaptation clause inside a trait-use block is extracted even when an earlier
// clause carries a 3+ target comma-separated `insteadof` exclusion list.
// For such lists tree-sitter enters ERROR recovery and truncates the
// use_declaration node at the malformed clause, so any extraction bounded by
// the node range silently drops the remaining clauses of the same `{...}`
// block (visibility and alias clauses alike).
func TestTraitAdaptationAfterMultiExclusion(t *testing.T) {
	const header = `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
trait D { public function foo(): void {} }
trait E { public function foo(): void {} }
class C {
    use A, B, D, E {
        A::foo insteadof B, D, E;
`
	exclusions := []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo"},
		{trait: "App\\B", method: "foo", excluded: true},
		{trait: "App\\D", method: "foo", excluded: true},
		{trait: "App\\E", method: "foo", excluded: true},
	}

	cases := []struct {
		name   string
		clause string
		want   extractedTraitAdaptation
	}{
		{
			name:   "visibility_clause",
			clause: "        B::foo as private;\n",
			want:   extractedTraitAdaptation{trait: "App\\B", method: "foo", visibility: "private"},
		},
		{
			name:   "named_alias_clause",
			clause: "        D::foo as dAlias;\n",
			want:   extractedTraitAdaptation{trait: "App\\D", method: "foo", alias: "dAlias"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := header + tc.clause + "    }\n}\n"
			got := extractTraitAdaptationsForTest(t, src)
			assertExtractedTraitAdaptations(t, got, append(append([]extractedTraitAdaptation{}, exclusions...), tc.want))
		})
	}
}

// TestTraitAdaptationAfterMultiExclusion_AllClauses keeps both trailing
// clauses in one block, mirroring the reported fixture, so a fix that only
// recovers a single extra clause still fails.
func TestTraitAdaptationAfterMultiExclusion_AllClauses(t *testing.T) {
	src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
trait D { public function foo(): void {} }
trait E { public function foo(): void {} }
class C {
    use A, B, D, E {
        A::foo insteadof B, D, E;
        B::foo as private;
        D::foo as dAlias;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo"},
		{trait: "App\\B", method: "foo", excluded: true},
		{trait: "App\\D", method: "foo", excluded: true},
		{trait: "App\\E", method: "foo", excluded: true},
		{trait: "App\\B", method: "foo", visibility: "private"},
		{trait: "App\\D", method: "foo", alias: "dAlias"},
	})
}
