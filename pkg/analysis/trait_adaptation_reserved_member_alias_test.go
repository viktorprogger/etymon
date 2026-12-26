package analysis

import "testing"

// TestTraitAdaptationReservedMemberKeywordAliases pins that valid PHP trait
// alias names drawn from the semi-reserved member-modifier keyword set
// (`const`, `function`, `var`) are accepted in alias position after `as`,
// even though the same words appear in the member-declaration boundary table.
// Each clause must yield exactly one alias row.
func TestTraitAdaptationReservedMemberKeywordAliases(t *testing.T) {
	const header = `<?php
namespace App;
trait A { public function foo(): void {} }
class C { use A {
`
	const footer = "    }\n}\n"

	cases := []struct {
		name   string
		clause string
		want   extractedTraitAdaptation
	}{
		{
			name:   "qualified_alias_const",
			clause: "A::foo as const;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "const"},
		},
		{
			name:   "unqualified_alias_function",
			clause: "foo as function;",
			want:   extractedTraitAdaptation{method: "foo", alias: "function"},
		},
		{
			name:   "qualified_alias_var",
			clause: "A::foo as var;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "var"},
		},
		{
			name:   "positive_control_alias_renamed",
			clause: "A::foo as renamed;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "renamed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := header + "        " + tc.clause + "\n" + footer
			got := extractTraitAdaptationsForTest(t, src)
			assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{tc.want})
		})
	}

	// A member-keyword alias must not swallow the clauses that follow it in
	// the same adaptation block.
	t.Run("mixed_block_member_keyword_then_named_alias", func(t *testing.T) {
		src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function bar(): void {} }
class C { use A, B {
        A::foo as const;
        B::bar as baz;
    }
}
`
		got := extractTraitAdaptationsForTest(t, src)
		assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
			{trait: "App\\A", method: "foo", alias: "const"},
			{trait: "App\\B", method: "bar", alias: "baz"},
		})
	})
}

// TestTraitAdaptationDanglingAsAlias pins that a dangling `as` with no alias
// payload emits no row, and that malformed `as` payloads running into a
// following member declaration are still rejected rather than consuming the
// member keyword (`public`, `function`) as an alias name.
func TestTraitAdaptationDanglingAsAlias(t *testing.T) {
	const header = `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C { use A, B {
`
	const footer = "    }\n}\n"

	t.Run("dangling_as_semicolon", func(t *testing.T) {
		src := header + "        A::foo as;\n" + footer
		got := extractTraitAdaptationsForTest(t, src)
		assertTraitAdaptationsAvoidSubstrings(t, got, "public", "function")
		assertExtractedTraitAdaptations(t, got, nil)
	})

	t.Run("unclosed_alias_before_member_declaration", func(t *testing.T) {
		src := header + "        A::foo as\n        public function m() {}\n" + footer
		got := extractTraitAdaptationsForTest(t, src)
		assertTraitAdaptationsAvoidSubstrings(t, got, "public", "function", "m")
		assertExtractedTraitAdaptations(t, got, nil)
	})

	t.Run("unclosed_alias_before_public_function", func(t *testing.T) {
		src := header + "        A::foo as public function m() {}\n" + footer
		got := extractTraitAdaptationsForTest(t, src)
		assertTraitAdaptationsAvoidSubstrings(t, got, "public", "function", "m")
		assertExtractedTraitAdaptations(t, got, nil)
	})
}
