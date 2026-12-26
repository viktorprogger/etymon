package analysis

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	// ws12PathologicalDim expands to 2^18 = 262144 union branches if the
	// intersection is expanded eagerly. This is clearly over any sane expansion
	// budget while still letting the pre-fix implementation terminate quickly
	// enough for the red-phase test run.
	ws12PathologicalDim = 18

	ws12PathologicalTimeout = 5 * time.Second
)

// ws12PathologicalDNFExpr builds (A0|B0)&(A1|B1)&... whose naive Cartesian
// expansion has 2^n union branches with 2n members each.
func ws12PathologicalDNFExpr(n int) string {
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = fmt.Sprintf("(A%d|B%d)", i, i)
	}
	return strings.Join(parts, "&")
}

// ws12UnionType constructs a synthetic union directly, bypassing the parser, so
// the intersection budget is exercised even if parsing also enforces a budget.
func ws12UnionType(n int, prefix string) Type {
	out := Type{Union: make([]Conjunct, 0, n)}
	for i := 0; i < n; i++ {
		out.Union = append(out.Union, Conjunct{Members: []NamedType{{
			Name: fmt.Sprintf("%s%d", prefix, i),
		}}})
	}
	return out
}

// ws12RunBounded runs fn in a goroutine with a hard deadline so an accidental
// unbounded expansion in the pre-fix code fails the test instead of hanging it.
func ws12RunBounded[T any](t *testing.T, label string, timeout time.Duration, fn func() T) T {
	t.Helper()
	ch := make(chan T, 1)
	go func() {
		ch <- fn()
	}()
	select {
	case value := <-ch:
		return value
	case <-time.After(timeout):
		var zero T
		t.Fatalf("%s did not finish within %s", label, timeout)
		return zero
	}
}

func ws12AssertWholeUnknown(t *testing.T, label string, got Type) {
	t.Helper()
	if !got.IsUnknown() {
		t.Fatalf("%s: got %d union branch(es), want whole-expression canonical unknown", label, len(got.Union))
	}
	if rendered := got.String(); rendered != "" {
		t.Fatalf("%s: String() = %q, want canonical unknown empty string", label, rendered)
	}
	if names := got.TopLevelClassNames(); len(names) != 0 {
		t.Fatalf("%s: TopLevelClassNames() = %v, want none for unknown", label, names)
	}
	if names := got.AllClassNames(); len(names) != 0 {
		t.Fatalf("%s: AllClassNames() = %v, want none for unknown", label, names)
	}
}

// TYPE-1: pathological Cartesian DNF/intersection expansion must be bounded and
// degrade the entire expression to canonical unknown instead of returning a
// partial subset or allocating an exponential result.
func TestWS12TypeBudgetPathologicalDNFParseReturnsWholeUnknown(t *testing.T) {
	expr := ws12PathologicalDNFExpr(ws12PathologicalDim)

	cases := []struct {
		name  string
		input string
		parse func(string) Type
	}{
		{
			name:  "bare",
			input: expr,
			parse: func(in string) Type { return ParseTypeExpr(in, nil, "") },
		},
		{
			name:  "parenthesized",
			input: "(" + expr + ")",
			parse: func(in string) Type { return ParseTypeExpr(in, nil, "") },
		},
		{
			name:  "postfix array",
			input: expr + "[]",
			parse: func(in string) Type { return ParseTypeExpr(in, nil, "") },
		},
		{
			// The whole PHPDoc type expression, including the generic wrapper,
			// must degrade to unknown rather than keeping a partial array<mixed>.
			name:  "generic argument",
			input: "array<" + expr + ">",
			parse: func(in string) Type { return ParseTypeExpr(in, nil, "") },
		},
		{
			name:  "type prefix in tag value",
			input: expr + " some description",
			parse: func(in string) Type {
				got, _ := ParseTypePrefix(in, nil, "")
				return got
			},
		},
		{
			name:  "canonical parser",
			input: expr,
			parse: func(in string) Type { return ParseCanonicalType(in) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ws12RunBounded(t, "parse "+tc.name, ws12PathologicalTimeout, func() Type {
				return tc.parse(tc.input)
			})
			ws12AssertWholeUnknown(t, "ParseTypeExpr("+tc.name+")", got)
		})
	}
}

// TYPE-1: the Cartesian product budget must be checked before allocating the
// product inside intersectTypes itself, not only in the parser caller.
func TestWS12TypeBudgetPathologicalIntersectReturnsWholeUnknown(t *testing.T) {
	left := ws12UnionType(512, "L")
	right := ws12UnionType(512, "R")

	got := ws12RunBounded(t, "intersectTypes(512x512)", ws12PathologicalTimeout, func() Type {
		return intersectTypes(left, right)
	})
	ws12AssertWholeUnknown(t, "intersectTypes(512x512)", got)
}

// TYPE-1: template substitution that multiplies union branches through
// intersect/intersection products must hit the per-operation budget before
// Cartesian allocation and return whole-expression unknown.
func TestWS12TypeBudgetPathologicalTemplateSubstituteReturnsWholeUnknown(t *testing.T) {
	const n = ws12PathologicalDim

	bindings := TemplateBindings{
		"T": ParseCanonicalType("A|B"),
	}
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("U%d", i)
		parts[i] = name
		// Each Ui expands through the shared nested union binding T into
		// (A&Xi)|(B&Xi), so intersecting U0..Un multiplies to 2^n branches.
		bindings[name] = ParseCanonicalType(fmt.Sprintf("T&X%d", i))
	}
	expr := ParseCanonicalType(strings.Join(parts, "&"))

	got := ws12RunBounded(t, "Substitute(intersection of union bindings)", ws12PathologicalTimeout, func() Type {
		return expr.Substitute(bindings)
	})
	ws12AssertWholeUnknown(t, "Substitute(intersection of nested union bindings)", got)
}

// TYPE-1: nested template substitution expansion (a bound containing repeated
// references to another union template, optionally inside a generic argument)
// is bounded as one operation and degrades the whole expression to unknown.
func TestWS12TypeBudgetNestedTemplateSubstituteOverflowIsWholeUnknown(t *testing.T) {
	const n = ws12PathologicalDim

	big := strings.TrimSuffix(strings.Repeat("T&", n), "&")
	bindings := TemplateBindings{
		"T":   ParseCanonicalType("A|B"),
		"Big": ParseCanonicalType(big),
	}

	t.Run("direct nested binding", func(t *testing.T) {
		expr := ParseCanonicalType("Big")
		got := ws12RunBounded(t, "Substitute(Big)", ws12PathologicalTimeout, func() Type {
			return expr.Substitute(bindings)
		})
		ws12AssertWholeUnknown(t, "Substitute(Big)", got)
	})

	t.Run("nested binding inside generic argument", func(t *testing.T) {
		expr := ParseCanonicalType("array<Big>")
		got := ws12RunBounded(t, "Substitute(array<Big>)", ws12PathologicalTimeout, func() Type {
			return expr.Substitute(bindings)
		})
		ws12AssertWholeUnknown(t, "Substitute(array<Big>)", got)
	})
}

// TYPE-1: normal heterogeneous unions/intersections and substitutions that stay
// within budget must remain exact, and unknown postfix/generic handling must not
// regress or produce malformed canonical strings.
func TestWS12TypeBudgetWithinBudgetRemainsExact(t *testing.T) {
	ns := &NamespaceInfo{Namespace: "App"}

	parseCases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "heterogeneous intersection of unions",
			input: "(int|string)&(Foo|Bar)",
			want:  "int&App\\Foo|int&App\\Bar|string&App\\Foo|string&App\\Bar",
		},
		{
			name:  "heterogeneous union with null",
			input: "Foo|int|string|null",
			want:  "App\\Foo|int|string",
		},
		{
			name:  "dnf intersection",
			input: "(Foo|Bar)&(Baz|Qux)",
			want:  "App\\Foo&App\\Baz|App\\Foo&App\\Qux|App\\Bar&App\\Baz|App\\Bar&App\\Qux",
		},
		{
			name:  "nested generic unions",
			input: "array<int, list<Foo|Bar>>",
			want:  "array<int,list<App\\Foo|App\\Bar>>",
		},
		{
			name:  "generic intersection",
			input: "Collection<Foo|Bar>&Iterable<int>",
			want:  "App\\Collection<App\\Foo|App\\Bar>&iterable<int>",
		},
		{
			name:  "normal postfix array",
			input: "Foo[]",
			want:  "array<App\\Foo>",
		},
		{
			name:  "unsupported array shape postfix stays unknown",
			input: "array{foo: int}[]",
			want:  "",
		},
	}

	for _, tc := range parseCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseTypeExpr(tc.input, ns, "").String()
			if got != tc.want {
				t.Fatalf("ParseTypeExpr(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if strings.Contains(got, "<>") || strings.Contains(got, ",,") {
				t.Fatalf("ParseTypeExpr(%q) produced malformed canonical type %q", tc.input, got)
			}
		})
	}

	t.Run("in-budget substitution stays exact", func(t *testing.T) {
		bindings := TemplateBindings{
			"T": ParseCanonicalType("App\\Foo|App\\Bar"),
			"U": ParseCanonicalType("App\\Baz|App\\Qux"),
		}
		got := ParseCanonicalType("T&U").Substitute(bindings).String()
		want := "App\\Foo&App\\Baz|App\\Foo&App\\Qux|App\\Bar&App\\Baz|App\\Bar&App\\Qux"
		if got != want {
			t.Fatalf("Substitute(T&U) = %q, want %q", got, want)
		}
	})
}
