package analysis

import (
	"fmt"
	"strings"
	"testing"
)

// TYPE-6: stripTemplates must strip declared template references recursively
// through generic arguments, and substitution must not leave declared template
// names behind when it reaches the depth bound. Undeclared short names are
// ordinary class names and must not be guessed as templates.
func TestType6StripTemplatesRecursiveThroughGenericArgs(t *testing.T) {
	declared := TemplateBindings{"T": ParseCanonicalType("App\\Foo")}
	unboundDeclared := TemplateBindings{"T": {}}

	cases := []struct {
		name     string
		input    string
		bindings TemplateBindings
		want     string
	}{
		{
			name:     "top level template removed",
			input:    "T|int",
			bindings: declared,
			want:     "int",
		},
		{
			name:     "declared template in generic arg replaced by unknown slot",
			input:    "array<int,T>",
			bindings: declared,
			want:     "array<int,mixed>",
		},
		{
			name:     "declared template nested through generic args",
			input:    "array<int,list<T>>",
			bindings: declared,
			want:     "array<int,list<mixed>>",
		},
		{
			name:     "declared template deeply nested through generic args",
			input:    "array<array<T>>",
			bindings: declared,
			want:     "array<array<mixed>>",
		},
		{
			name:     "declared template with unknown binding value is still stripped",
			input:    "array<int,T>",
			bindings: unboundDeclared,
			want:     "array<int,mixed>",
		},
		{
			// Stripping only removes the declared template member; the sibling
			// union member and the first generic argument are preserved.
			name:     "template union inside generic arg keeps remaining member",
			input:    "array<int,T|Foo>",
			bindings: declared,
			want:     "array<int,Foo>",
		},
		{
			name:     "undeclared name is not guessed as template",
			input:    "array<int,U>",
			bindings: declared,
			want:     "array<int,U>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripTemplates(ParseCanonicalType(tc.input), tc.bindings).String()
			if got != tc.want {
				t.Fatalf("stripTemplates(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestType6SubstituteNilPreservesGenericStructure(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		bindings TemplateBindings
		want     string
	}{
		{
			name:     "nil bindings preserve generic args",
			input:    "array<int,App\\Foo>",
			bindings: nil,
			want:     "array<int,App\\Foo>",
		},
		{
			name:     "empty bindings preserve declared-looking names",
			input:    "array<int,T>",
			bindings: TemplateBindings{},
			want:     "array<int,T>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseCanonicalType(tc.input).Substitute(tc.bindings).String()
			if got != tc.want {
				t.Fatalf("Substitute(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestType6SubstituteDepthCutoffRemovesDeclaredTemplates(t *testing.T) {
	bindings := TemplateBindings{}
	const chainLen = MaxTemplateDepth + 4
	for i := 0; i < chainLen; i++ {
		next := "ONLYTEMPLATE"
		if i+1 < chainLen {
			next = fmt.Sprintf("TPL%d", i+1)
		}
		bindings[fmt.Sprintf("TPL%d", i)] = ParseCanonicalType("array<" + next + ">")
	}
	bindings["ONLYTEMPLATE"] = ParseCanonicalType("array<array<App\\Foo>>")

	got := ParseCanonicalType("TPL0").Substitute(bindings)
	rendered := got.String()
	if rendered == "" {
		t.Fatal("depth cutoff substitution produced unknown, want remaining generic structure")
	}
	if strings.Contains(rendered, "TPL") {
		t.Fatalf("depth cutoff left declared template name in %q", rendered)
	}
	if strings.Contains(rendered, "ONLYTEMPLATE") {
		t.Fatalf("depth cutoff left declared template name in %q", rendered)
	}
	if strings.Contains(rendered, "<>") {
		t.Fatalf("depth cutoff produced malformed generic %q", rendered)
	}
	if round := ParseCanonicalType(rendered).String(); round != rendered {
		t.Fatalf("depth cutoff result %q does not round-trip: %q", rendered, round)
	}
}

// TYPE-7: partially unknown generic arguments must keep their positions and
// have a stable canonical String/ParseCanonicalType round trip.
func TestType7PartialUnknownGenericArgsRoundTrip(t *testing.T) {
	unbound := TemplateBindings{"T": {}}
	cases := []struct {
		name     string
		input    string
		bindings TemplateBindings
		want     string
	}{
		{
			name:     "array trailing unknown value",
			input:    "array<int,T>",
			bindings: unbound,
			want:     "array<int,mixed>",
		},
		{
			name:     "array unknown key preserves known value",
			input:    "array<T,int>",
			bindings: unbound,
			want:     "array<mixed,int>",
		},
		{
			name:     "list unknown element",
			input:    "list<T>",
			bindings: unbound,
			want:     "list<mixed>",
		},
		{
			name:     "nested generic keeps partial unknown arg",
			input:    "array<int,Collection<T>>",
			bindings: unbound,
			want:     "array<int,Collection<mixed>>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseCanonicalType(tc.input).Substitute(tc.bindings)
			rendered := got.String()
			if rendered != tc.want {
				t.Fatalf("Substitute(%q) = %q, want %q", tc.input, rendered, tc.want)
			}
			if strings.Contains(rendered, "<>") || strings.Contains(rendered, ",,") {
				t.Fatalf("Substitute(%q) produced malformed generic %q", tc.input, rendered)
			}
			if round := ParseCanonicalType(rendered).String(); round != rendered {
				t.Fatalf("canonical %q does not round-trip: %q", rendered, round)
			}
		})
	}

	// The leading key position must still be int after parsing the round trip.
	sub := ParseCanonicalType("array<int,T>").Substitute(unbound)
	if got := sub.KeyType().String(); got != "int" {
		t.Fatalf("array<int,T> key type = %q, want int", got)
	}
	if got := ParseCanonicalType(sub.String()).KeyType().String(); got != "int" {
		t.Fatalf("round-tripped array<int,T> key type = %q, want int", got)
	}
}

// TYPE-8: unknown generic arguments must not be dropped or shift later
// arguments into the wrong position.
func TestType8UnknownGenericArgsPreserveArityAndPositions(t *testing.T) {
	ns := &NamespaceInfo{Namespace: "App"}
	cases := []struct {
		name         string
		input        string
		container    string
		wantCanon    string
		knownArgIdx  int
		wantKnownArg string
	}{
		{
			name:         "null key does not shift value into first position",
			input:        "array<null,Foo>",
			container:    "array",
			wantCanon:    "array<mixed,App\\Foo>",
			knownArgIdx:  1,
			wantKnownArg: "App\\Foo",
		},
		{
			name:         "unsupported array shape arg does not shift string",
			input:        "Foo<array{a:int},string>",
			container:    "App\\Foo",
			wantCanon:    "App\\Foo<mixed,string>",
			knownArgIdx:  1,
			wantKnownArg: "string",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			typ := ParseTypeExpr(tc.input, ns, "")
			if got := typ.String(); got != tc.wantCanon {
				t.Fatalf("ParseTypeExpr(%q) = %q, want %q", tc.input, got, tc.wantCanon)
			}
			if len(typ.Union) != 1 || len(typ.Union[0].Members) != 1 {
				t.Fatalf("ParseTypeExpr(%q) produced unexpected type %#v", tc.input, typ)
			}
			member := typ.Union[0].Members[0]
			if member.Name != tc.container {
				t.Fatalf("ParseTypeExpr(%q) container = %q, want %q", tc.input, member.Name, tc.container)
			}
			if len(member.Args) != 2 {
				t.Fatalf("ParseTypeExpr(%q) arg count = %d, want 2", tc.input, len(member.Args))
			}
			if got := member.Args[tc.knownArgIdx].String(); got != tc.wantKnownArg {
				t.Fatalf("ParseTypeExpr(%q) arg[%d] = %q, want %q", tc.input, tc.knownArgIdx, got, tc.wantKnownArg)
			}
			firstArg := member.Args[0].String()
			if firstArg != "" && firstArg != "mixed" && firstArg != "unknown" {
				t.Fatalf("ParseTypeExpr(%q) unknown arg position = %q, want unknown placeholder", tc.input, firstArg)
			}
			if round := ParseCanonicalType(tc.wantCanon).String(); round != tc.wantCanon {
				t.Fatalf("canonical %q does not round-trip: %q", tc.wantCanon, round)
			}
		})
	}
}

// TYPE-9: postfix [] on an unknown primary must stay unknown instead of
// emitting a malformed, non-idempotent array<> type.
func TestType9PostfixArrayOnUnknownPrimary(t *testing.T) {
	ns := &NamespaceInfo{Namespace: "App"}
	inputs := []string{
		"array{a:int}[]",
		"array{a:int}[][]",
		"()[]",
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			got := ParseTypeExpr(input, ns, "")
			if !got.IsUnknown() {
				t.Fatalf("ParseTypeExpr(%q) = %q, want unknown", input, got.String())
			}
			rendered := got.String()
			if strings.Contains(rendered, "<>") {
				t.Fatalf("ParseTypeExpr(%q) emitted malformed generic %q", input, rendered)
			}
			if rendered != "" {
				t.Fatalf("ParseTypeExpr(%q) = %q, want empty canonical unknown", input, rendered)
			}
			if round := ParseCanonicalType(rendered).String(); round != rendered {
				t.Fatalf("unknown canonical %q does not round-trip: %q", rendered, round)
			}
		})
	}

	// Known primaries must still support the array shorthand.
	if got := ParseTypeExpr("Foo[]", ns, "").String(); got != "array<App\\Foo>" {
		t.Fatalf("ParseTypeExpr(Foo[]) = %q, want %q", got, "array<App\\Foo>")
	}
}
