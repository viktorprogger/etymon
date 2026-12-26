package analysis

import "testing"

// TestTraitAdaptationReservedKeywordAliases pins that a valid trait alias may
// be a semi-reserved PHP keyword in alias position after `as` (e.g.
// `A::foo as list;`), even though that keyword also appears in the member or
// control-flow boundary tables. Each clause must yield exactly one alias row
// with no extra rows.
func TestTraitAdaptationReservedKeywordAliases(t *testing.T) {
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
			name:   "qualified_alias_list",
			clause: "A::foo as list;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "list"},
		},
		{
			name:   "unqualified_alias_list",
			clause: "foo as list;",
			want:   extractedTraitAdaptation{method: "foo", alias: "list"},
		},
		{
			name:   "qualified_alias_exit",
			clause: "A::foo as exit;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "exit"},
		},
		{
			name:   "qualified_alias_die",
			clause: "A::foo as die;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "die"},
		},
		{
			name:   "qualified_alias_isset",
			clause: "A::foo as isset;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "isset"},
		},
		{
			name:   "qualified_alias_empty",
			clause: "A::foo as empty;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "empty"},
		},
		{
			name:   "qualified_alias_unset",
			clause: "A::foo as unset;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "unset"},
		},
		{
			name:   "qualified_alias_eval",
			clause: "A::foo as eval;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "eval"},
		},
		{
			name:   "qualified_alias_enum",
			clause: "A::foo as enum;",
			want:   extractedTraitAdaptation{trait: "App\\A", method: "foo", alias: "enum"},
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
}

// TestTraitAdaptationReservedKeywordAliasesMalformedControl pins that a
// malformed clause using a control keyword with a non-identifier payload is
// still rejected rather than emitted as an alias row.
func TestTraitAdaptationReservedKeywordAliasesMalformedControl(t *testing.T) {
	const src = `<?php
namespace App;
trait A { public function foo(): void {} }
class C { use A {
        A::foo as foreach($xs;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, nil)
}
