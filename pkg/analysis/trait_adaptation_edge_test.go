package analysis

import "testing"

// TestTraitAdaptationSemiReservedKeywords pins that a target method name after
// `::` is never mistaken for the `as`/`insteadof` adaptation keyword, even when
// that method is itself named `as` or `insteadof`. Only a keyword occurring
// after the qualified target is an adaptation keyword.
func TestTraitAdaptationSemiReservedKeywords(t *testing.T) {
	const header = `<?php
namespace App;
trait A {
    public function as(): void {}
    public function insteadof(): void {}
}
trait B {
    public function as(): void {}
    public function insteadof(): void {}
}
class C {
    use A, B {
`
	const footer = "    }\n}\n"

	cases := []struct {
		name   string
		clause string
		want   []extractedTraitAdaptation
	}{
		{
			name:   "as_target_renamed",
			clause: "        A::as as renamed;\n",
			want: []extractedTraitAdaptation{
				{trait: "App\\A", method: "as", alias: "renamed"},
			},
		},
		{
			name:   "as_target_insteadof",
			clause: "        A::as insteadof B;\n",
			want: []extractedTraitAdaptation{
				{trait: "App\\A", method: "as"},
				{trait: "App\\B", method: "as", excluded: true},
			},
		},
		{
			name:   "insteadof_target_renamed",
			clause: "        A::insteadof as renamed;\n",
			want: []extractedTraitAdaptation{
				{trait: "App\\A", method: "insteadof", alias: "renamed"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractTraitAdaptationsForTest(t, header+tc.clause+footer)
			assertExtractedTraitAdaptations(t, got, tc.want)
		})
	}
}

// TestTraitAdaptationUnclosedBlockDoesNotConsumeFollowingMethod pins that a
// malformed adaptation block that is not closed before a class member must not
// let the brace scanner run into the following method body and mine `foreach
// ($xs as $x)` as an alias clause.
func TestTraitAdaptationUnclosedBlockDoesNotConsumeFollowingMethod(t *testing.T) {
	t.Run("unclosed_block_followed_by_method_with_foreach", func(t *testing.T) {
		src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A {
        A::foo insteadof B;
        public function m() {
            foreach ($xs as $x) {
                echo $x;
            }
        }
    }
}
`
		got := extractTraitAdaptationsForTest(t, src)
		assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
			{trait: "App\\A", method: "foo"},
			{trait: "App\\B", method: "foo", excluded: true},
		})
	})

	// A well-formed adaptation block surrounded by comments containing braces
	// or quotes, and followed by a method holding a brace inside a string, must
	// still yield only its real clauses.
	t.Run("well_formed_comment_and_string_braces", func(t *testing.T) {
		src := `<?php
namespace App;
trait A { public function foo(): void {} }
trait B { public function foo(): void {} }
class C {
    use A, B {
        // don't let } close the adaptation block
        A::foo insteadof B; // } trailing brace in comment
        # } hash comment brace
        /* } block comment brace */
        /* "}" and '}' quoted braces inside a block comment */
        /* B::foo as bogus; ignored clause inside a comment */
    }

    public function after(): string {
        $s = "} brace inside a string";
        return $s;
    }
}
`
		got := extractTraitAdaptationsForTest(t, src)
		assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
			{trait: "App\\A", method: "foo"},
			{trait: "App\\B", method: "foo", excluded: true},
		})
	})
}
