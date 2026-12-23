package analysis

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseTypeExpr(t *testing.T) {
	ns := &NamespaceInfo{
		Namespace: "App",
		Aliases:   map[string]string{"Alias": "Vendor\\Pkg"},
	}

	tests := []struct {
		name  string
		input string
		self  string
		want  string
	}{
		{name: "simple class", input: "Foo", want: "App\\Foo"},
		{name: "leading backslash", input: "\\Foo\\Bar", want: "Foo\\Bar"},
		{name: "nullable shorthand", input: "?Foo", want: "App\\Foo"},
		{name: "union with null", input: "Foo|null", want: "App\\Foo"},
		{name: "only null", input: "null", want: ""},
		{name: "union", input: "Foo|Bar", want: "App\\Foo|App\\Bar"},
		{name: "union with builtin", input: "int|Foo", want: "int|App\\Foo"},
		{name: "intersection", input: "Foo&Bar", want: "App\\Foo&App\\Bar"},
		{name: "dnf", input: "(Foo&Bar)|Baz", want: "App\\Foo&App\\Bar|App\\Baz"},
		{name: "generic array", input: "array<int, Foo>", want: "array<int,App\\Foo>"},
		{name: "nested generic", input: "array<int, list<Foo>>", want: "array<int,list<App\\Foo>>"},
		{name: "array shorthand", input: "Foo[]", want: "array<App\\Foo>"},
		{name: "class string", input: "class-string<Foo>", want: "class-string<App\\Foo>"},
		{name: "self", input: "self", self: "App\\X", want: "App\\X"},
		{name: "static", input: "static", self: "App\\X", want: "App\\X"},
		{name: "this", input: "$this", self: "App\\X", want: "App\\X"},
		{name: "parent marker", input: "parent", want: "parent"},
		{name: "parent union", input: "parent|Foo", want: "parent|App\\Foo"},
		{name: "simple alias", input: "Alias", want: "Vendor\\Pkg"},
		{name: "namespace relative", input: "namespace\\Foo", want: "App\\Foo"},
		{name: "builtin case", input: "INT", want: "int"},
		{name: "surrounding spaces", input: "  Foo  ", want: "App\\Foo"},
		{name: "array shape unsupported", input: "array{foo: int}", want: ""},
		{name: "open generic", input: "Foo<", want: "App\\Foo"},
		{name: "pipe only", input: "|", want: ""},
		{name: "empty parens", input: "()", want: ""},
		{name: "empty", input: "", want: ""},
		{name: "nullable builtin", input: "?int", want: "int"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseTypeExpr(tt.input, ns, tt.self).String()
			if got != tt.want {
				t.Fatalf("ParseTypeExpr(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseTypeExprRoundTrip(t *testing.T) {
	canonical := []string{
		"App\\Foo|App\\Bar",
		"App\\Foo&App\\Bar",
		"array<int,App\\Foo>",
		"class-string<App\\Foo>",
		"parent|int",
		"int",
	}
	for _, want := range canonical {
		t.Run(want, func(t *testing.T) {
			got := ParseCanonicalType(want).String()
			if got != want {
				t.Fatalf("round trip of %q = %q", want, got)
			}
		})
	}
}

func TestParsePHPDocTypeTag(t *testing.T) {
	ns := &NamespaceInfo{Namespace: "App"}

	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "type then variable", value: "Foo $x", want: "App\\Foo"},
		{name: "variable then type", value: "$x Foo", want: "App\\Foo"},
		{name: "type then description", value: "Foo some description", want: "App\\Foo"},
		{name: "generic with spaces", value: "array<int, Foo> $items", want: "array<int,App\\Foo>"},
		{name: "variable only", value: "$x", want: ""},
		{name: "empty", value: "  ", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParsePHPDocTypeTag(tt.value, ns, "").String()
			if got != tt.want {
				t.Fatalf("ParsePHPDocTypeTag(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestTypeClassNames(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		topLevel []string
		all      []string
	}{
		{
			name:     "union",
			input:    "App\\Foo|App\\Bar",
			topLevel: []string{"App\\Bar", "App\\Foo"},
			all:      []string{"App\\Bar", "App\\Foo"},
		},
		{
			name:     "intersection",
			input:    "App\\Foo&App\\Bar",
			topLevel: []string{"App\\Bar", "App\\Foo"},
			all:      []string{"App\\Bar", "App\\Foo"},
		},
		{
			name:     "generic container hides argument from top level",
			input:    "array<App\\Foo>",
			topLevel: nil,
			all:      []string{"App\\Foo"},
		},
		{
			name:     "generic class argument",
			input:    "App\\Collection<App\\Foo|App\\Bar>",
			topLevel: []string{"App\\Collection"},
			all:      []string{"App\\Bar", "App\\Collection", "App\\Foo"},
		},
		{
			name:     "markers and builtins excluded",
			input:    "parent|int",
			topLevel: nil,
			all:      nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			typ := ParseCanonicalType(tt.input)
			if got := typ.TopLevelClassNames(); !reflect.DeepEqual(got, tt.topLevel) {
				t.Fatalf("TopLevelClassNames() = %v, want %v", got, tt.topLevel)
			}
			if got := typ.AllClassNames(); !reflect.DeepEqual(got, tt.all) {
				t.Fatalf("AllClassNames() = %v, want %v", got, tt.all)
			}
		})
	}
}

func TestElementAndKeyType(t *testing.T) {
	traversable := func(class string) bool {
		return class == "App\\Collection"
	}

	cases := []struct {
		in      string
		element string
		key     string
	}{
		{"array<App\\Foo>", "App\\Foo", "int"},
		{"array<string,App\\Foo>", "App\\Foo", "string"},
		{"list<App\\Foo>", "App\\Foo", "int"},
		{"iterable<App\\Foo>", "App\\Foo", ""},
		{"iterable<string,App\\Foo>", "App\\Foo", "string"},
		// class-string is a string: indexing yields a character, and foreach
		// over a string is invalid, so it is not a container.
		{"class-string<App\\Foo>", "", ""},
		{"array<int,list<App\\Foo>>", "list<App\\Foo>", "int"},
		{"App\\Collection<App\\Foo>", "App\\Foo", ""},
		{"App\\NotIterable<App\\Foo>", "", ""},
		{"App\\Collection", "", ""},
		{"string", "", ""},
		{"array<App\\Foo>|string", "", ""},
	}
	for _, tc := range cases {
		typ := ParseCanonicalType(tc.in)
		if got := typ.ElementTypeWith(traversable).String(); got != tc.element {
			t.Errorf("ElementType(%s) = %q, want %q", tc.in, got, tc.element)
		}
		if got := typ.KeyType().String(); got != tc.key {
			t.Errorf("KeyType(%s) = %q, want %q", tc.in, got, tc.key)
		}
	}
}

func TestTemplateParamsRoundTrip(t *testing.T) {
	cases := []string{"", "T", "T=iterable", "T;U=array<int,App\\Foo>"}
	for _, text := range cases {
		params := ParseTemplateParams(text)
		if got := params.String(); got != text {
			t.Errorf("round trip %q = %q", text, got)
		}
	}
	if got := ParseTemplateParams(";=;T;;").String(); got != "T" {
		t.Errorf("malformed parse = %q, want T", got)
	}
}

func TestTemplateSubstitute(t *testing.T) {
	bindings := TemplateBindings{
		"T": ParseCanonicalType("App\\Foo"),
		"U": ParseCanonicalType("App\\Bar|int"),
	}
	cases := []struct {
		in   string
		want string
	}{
		{"T", "App\\Foo"},
		{"Collection<T>", "Collection<App\\Foo>"},
		{"T|null", "App\\Foo"},
		{"T&App\\Base", "App\\Foo&App\\Base"},
		{"U", "App\\Bar|int"},
		{"Collection<U>", "Collection<App\\Bar|int>"},
		{"Unknown", "Unknown"},
	}
	for _, tc := range cases {
		if got := ParseCanonicalType(tc.in).Substitute(bindings).String(); got != tc.want {
			t.Errorf("Substitute(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}

	unbound := TemplateBindings{"T": {}}
	if got := ParseCanonicalType("T").Substitute(unbound).String(); got != "" {
		t.Errorf("unbound template = %q, want unknown", got)
	}

	cyclic := TemplateBindings{
		"T": ParseCanonicalType("Collection<U>"),
		"U": ParseCanonicalType("T"),
	}
	if got := ParseCanonicalType("T").Substitute(cyclic).String(); strings.Contains(got, "T") || strings.Contains(got, "U") {
		t.Errorf("cyclic template left a declared name: %q", got)
	}

	// A name not declared in the bindings is an ordinary class, not a template.
	if got := ParseCanonicalType("T").Substitute(TemplateBindings{"U": ParseCanonicalType("int")}).String(); got != "T" {
		t.Errorf("undeclared name = %q, want T", got)
	}
}
