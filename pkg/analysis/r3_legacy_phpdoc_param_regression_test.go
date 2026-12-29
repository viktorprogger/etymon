package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Regression tests for audit R3: legacy variable-first PHPDoc @param types,
// type-range consistency, and @return variable names that are not types.

func r3ExtractSymbols(t *testing.T, src string) map[string]Symbol {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "r3_legacy_phpdoc.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	byName := make(map[string]Symbol, len(symbols))
	for _, s := range symbols {
		byName[s.Name] = s
	}
	return byName
}

func r3ParamTypes(t *testing.T, syms map[string]Symbol, name string) string {
	t.Helper()
	sym, ok := syms[name]
	if !ok {
		t.Fatalf("symbol %q not found", name)
	}
	return sym.ParamTypes
}

func r3ReturnType(t *testing.T, syms map[string]Symbol, name string) string {
	t.Helper()
	sym, ok := syms[name]
	if !ok {
		t.Fatalf("symbol %q not found", name)
	}
	return sym.ReturnType.String()
}

func TestR3LegacyVariableFirstParamTypes(t *testing.T) {
	src := `<?php
namespace App;

class Probe {
    /** @param $a (int) */
    public function onlyParen($a) {}

    /** @param $b int description */
    public function proseAfterType($b) {}

    /** @param $c (int) description */
    public function parenAndProse($c) {}

    /** @param $d int */
    public function plainVarFirst($d) {}

    /** @param int $e description */
    public function typeFirst($e) {}

    /** @param $f array of ids */
    public function builtinProse($f) {}

    /** @param $g (Foo\Bar) description */
    public function parenClass($g) {}

    /** @param $h Foo\Bar description */
    public function qualifiedProse($h) {}

    /** @param $i ?int description */
    public function nullableProse($i) {}

    /** @param $j int[] description */
    public function arrayProse($j) {}

    /** @param $k int|string description */
    public function unionProse($k) {}

    /** @param $x The value */
    public function proseOnly($x) {}

    /** @param $y of the search */
    public function proseOf($y) {}

    /** @param $z Row index */
    public function proseRow($z) {}

    /** @param $l \Vendor\Thing description */
    public function fullyQualifiedProse($l) {}

    /** @param $u int|$data description */
    public function unionTailInvalid($u) {}

    /** @param int | $data $y */
    public function spacedUnion($data, $y) {}

    /** @param int | $data */
    public function spacedUnionOnly($data) {}

    /** @param int & $data $y */
    public function spacedIntersection($data, $y) {}

    /** @param int| ? $data $y */
    public function spacedNullableTail($data, $y) {}

    /** @param $x array<int, $data> description */
    public function legacyNestedInvalid($x) {}

    /** @param int &$ref description */
    public function typeFirstByRef(&$ref) {}

    /** @param int & $ref description */
    public function typeFirstSpacedByRef(&$ref) {}

    /** @param int& $ref description */
    public function typeFirstTightByRef(&$ref) {}

    /** @param int ... $args description */
    public function typeFirstSpacedVariadic(...$args) {}

    /** @param int &... $args description */
    public function typeFirstSpacedByRefVariadic(...$args) {}

    /** @param $x int&$data description */
    public function compactInvalidByRefTail($x) {}

    /** @param $x Foo\Bar&$data description */
    public function compactInvalidClassByRefTail($x) {}

    /** @param $x Closure(int $cb): void desc */
    public function legacyBareClosureCallable($x) {}

    /** @param $a Foo$data description */
    public function invalidDollarTypeName($a) {}
}

/** @param &$byRef (int) desc */
function legacyByRef(&$byRef) {}

/** @param ...$variadic string description */
function legacyVariadic(...$variadic) {}
`

	syms := r3ExtractSymbols(t, src)
	tests := []struct {
		name   string
		symbol string
		want   string
	}{
		{name: "only paren", symbol: "App\\Probe::onlyParen", want: "$a=int"},
		{name: "prose after type", symbol: "App\\Probe::proseAfterType", want: "$b=int"},
		{name: "paren and prose", symbol: "App\\Probe::parenAndProse", want: "$c=int"},
		{name: "plain variable first", symbol: "App\\Probe::plainVarFirst", want: "$d=int"},
		{name: "type first", symbol: "App\\Probe::typeFirst", want: "$e=int"},
		{name: "builtin with prose", symbol: "App\\Probe::builtinProse", want: "$f=array"},
		{name: "paren class and prose", symbol: "App\\Probe::parenClass", want: "$g=App\\Foo\\Bar"},
		{name: "qualified class and prose", symbol: "App\\Probe::qualifiedProse", want: "$h=App\\Foo\\Bar"},
		{name: "nullable and prose", symbol: "App\\Probe::nullableProse", want: "$i=int"},
		{name: "array suffix and prose", symbol: "App\\Probe::arrayProse", want: "$j=array<int>"},
		{name: "union and prose", symbol: "App\\Probe::unionProse", want: "$k=int|string"},
		{name: "prose only is not a type", symbol: "App\\Probe::proseOnly", want: "$x="},
		{name: "prose starting with of is not a type", symbol: "App\\Probe::proseOf", want: "$y="},
		{name: "prose starting with class-like word is not a type", symbol: "App\\Probe::proseRow", want: "$z="},
		{name: "fully qualified class and prose", symbol: "App\\Probe::fullyQualifiedProse", want: "$l=Vendor\\Thing"},
		{name: "invalid union tail makes whole type unknown", symbol: "App\\Probe::unionTailInvalid", want: "$u="},
		{name: "spaced union tail makes whole type unknown", symbol: "App\\Probe::spacedUnion", want: "$data=;$y="},
		{name: "spaced union-only tail makes whole type unknown", symbol: "App\\Probe::spacedUnionOnly", want: "$data="},
		{name: "spaced intersection tail makes whole type unknown", symbol: "App\\Probe::spacedIntersection", want: "$data=;$y="},
		{name: "spaced nullable union tail makes whole type unknown", symbol: "App\\Probe::spacedNullableTail", want: "$data=;$y="},
		{name: "legacy nested invalid variable tail has no type", symbol: "App\\Probe::legacyNestedInvalid", want: "$x="},
		{name: "type-first by-ref with description keeps type", symbol: "App\\Probe::typeFirstByRef", want: "$ref=int"},
		{name: "type-first spaced by-ref with description keeps type", symbol: "App\\Probe::typeFirstSpacedByRef", want: "$ref=int"},
		{name: "type-first tight by-ref with description keeps type", symbol: "App\\Probe::typeFirstTightByRef", want: "$ref=int"},
		{name: "type-first spaced variadic with description keeps type", symbol: "App\\Probe::typeFirstSpacedVariadic", want: "$args=int"},
		{name: "type-first spaced by-ref variadic with description keeps type", symbol: "App\\Probe::typeFirstSpacedByRefVariadic", want: "$args=int"},
		{name: "compact invalid by-ref tail makes whole type unknown", symbol: "App\\Probe::compactInvalidByRefTail", want: "$x="},
		{name: "compact invalid class by-ref tail makes whole type unknown", symbol: "App\\Probe::compactInvalidClassByRefTail", want: "$x="},
		{name: "legacy variable-first bare Closure callable keeps class type", symbol: "App\\Probe::legacyBareClosureCallable", want: "$x=App\\Closure"},
		{name: "invalid dollar in type name makes param type unknown", symbol: "App\\Probe::invalidDollarTypeName", want: "$a="},
		{name: "legacy by-ref", symbol: "App\\legacyByRef", want: "$byRef=int"},
		{name: "legacy variadic", symbol: "App\\legacyVariadic", want: "$variadic=string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := r3ParamTypes(t, syms, tt.symbol); got != tt.want {
				t.Errorf("%s ParamTypes = %q, want %q", tt.symbol, got, tt.want)
			}
		})
	}
}

func TestR3LegacyVariableFirstParamTypeRanges(t *testing.T) {
	src := []byte(`<?php
/**
 * @param $a (int) description
 * @param $b int description
 * @param $c Foo\Bar description
 * @param $d (Foo\Bar) description
 * @param $e int|$data description
 * @param $x The value
 * @return int|$data
 * @return $data
 * @return array<int,$data>
 * @return array<$data>
 * @return Foo< $data
 * @return int & $data
 * @return int&$data
 * @return int & $thisFoo
 * @param $x array<int, $data> description
 * @param int | $data $y
 * @param int & $data $y
 * @param $x int&$data description
 * @param $x Foo\Bar&$data description
 * @return array{'unterminated: $data}
 * @return array{'foo\': $data}
 * @return Foo<Bar, 'unterminated $data>
 * @param $x array{'unterminated: $data} description
 * @return Foo<' $data
 * @return Foo$data
 * @return Foo<Bar $data>
 */
function f($a,$b,$c,$d,$e,$x) {}
`)

	rangeForLineToken := func(line, token string) PhpDocTypeRange {
		t.Helper()
		lineStart := strings.Index(string(src), line)
		if lineStart < 0 {
			t.Fatalf("fixture line %q not found", line)
		}
		tokenOffset := strings.Index(line, token)
		if tokenOffset < 0 {
			t.Fatalf("token %q not found in fixture line %q", token, line)
		}
		start := lineStart + tokenOffset
		return PhpDocTypeRange{Start: start, End: start + len(token)}
	}

	// The valid types keep their ranges in source order. Invalid union,
	// nested-generic, and by-ref-marker tails, unterminated or escaped quotes,
	// and invalid dollar tokens in type names/generic tails must not contribute
	// ranges (not even a valid prefix), and neither may prose or variable names.
	want := []PhpDocTypeRange{
		rangeForLineToken(" * @param $a (int) description", "(int)"),
		rangeForLineToken(" * @param $b int description", "int"),
		rangeForLineToken(" * @param $c Foo\\Bar description", "Foo\\Bar"),
		rangeForLineToken(" * @param $d (Foo\\Bar) description", "(Foo\\Bar)"),
	}
	got := FindPhpDocTypeRanges(src)
	if !reflect.DeepEqual(got, want) {
		gotTexts := make([]string, len(got))
		for i, r := range got {
			if r.Start >= 0 && r.End <= len(src) && r.Start <= r.End {
				gotTexts[i] = string(src[r.Start:r.End])
			}
		}
		t.Fatalf("FindPhpDocTypeRanges = %+v (%q), want %+v", got, gotTexts, want)
	}
	if len(got) != 4 {
		t.Fatalf("FindPhpDocTypeRanges returned %d ranges, want 4", len(got))
	}
	for i, r := range got {
		text := string(src[r.Start:r.End])
		if strings.Contains(text, "$data") || strings.Contains(text, "$thisFoo") || strings.Contains(text, "The") {
			t.Errorf("range #%d = %q must not include @return variable or prose", i, text)
		}
		if strings.Contains(text, "|") {
			t.Errorf("range #%d = %q must not be emitted for an invalid union", i, text)
		}
		for _, prose := range []string{"description", "value"} {
			if strings.Contains(text, prose) {
				t.Errorf("range #%d = %q must not include prose %q", i, text, prose)
			}
		}
	}
}

func TestR3SpecialPhpDocTypeRanges(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "return this",
			src:  `<?php /** @return $this */ function f() {}`,
			want: "$this",
		},
		{
			name: "return callable signature",
			src:  `<?php /** @return callable(int $cb): string */ function f() {}`,
			want: "callable(int $cb): string",
		},
		{
			name: "param type-first by-ref with description",
			src:  `<?php /** @param int &$ref description */ function f(&$ref) {}`,
			want: "int",
		},
		{
			name: "param type-first spaced by-ref with description",
			src:  `<?php /** @param int & $ref description */ function f(&$ref) {}`,
			want: "int",
		},
		{
			name: "param type-first tight by-ref with description",
			src:  `<?php /** @param int& $ref description */ function f(&$ref) {}`,
			want: "int",
		},
		{
			name: "param type-first spaced variadic with description",
			src:  `<?php /** @param int ... $args description */ function f(...$args) {}`,
			want: "int",
		},
		{
			name: "param type-first spaced by-ref variadic with description",
			src:  `<?php /** @param int &... $args description */ function f(...$args) {}`,
			want: "int",
		},
		{
			name: "param variable-first bare Closure callable",
			src:  `<?php /** @param $x Closure(int $cb): void desc */ function f($x) {}`,
			want: "Closure(int $cb): void",
		},
		{
			name: "return this intersection",
			src:  `<?php /** @return int&$this */ function f() {}`,
			want: "int&$this",
		},
		{
			name: "return spaced this intersection",
			src:  `<?php /** @return int & $this */ function f() {}`,
			want: "int & $this",
		},
		{
			name: "param this intersection",
			src:  `<?php /** @param $x int&$this */ function f($x) {}`,
			want: "int&$this",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte(tt.src)
			wantOffset := strings.Index(tt.src, tt.want)
			if wantOffset < 0 {
				t.Fatalf("want token %q not found in fixture", tt.want)
			}
			want := []PhpDocTypeRange{{Start: wantOffset, End: wantOffset + len(tt.want)}}
			got := FindPhpDocTypeRanges(src)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("FindPhpDocTypeRanges = %+v, want %+v", got, want)
			}
		})
	}
}

func TestR3PhpDocAliasRenameAndUsageDoNotLeakIntoInvalidTypes(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as data;
/**
 * @return array<int,$data>
 * @param $x array<int, $data> description
 * @return array{'unterminated: $data}
 * @return array{'foo\': $data}
 * @return Foo<Bar, 'unterminated $data>
 * @param $x array{'unterminated: $data} description
 * @return Foo<' $data
 */
function invalid($x) {}

/**
 * @return Vendor\Thing
 */
function valid() {}
`)
	srcText := string(src)

	aliasEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\Renamed")
	if len(aliasEdits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\data) edits = %#v (texts %v), want no edits", aliasEdits, r3EditTexts(src, aliasEdits))
	}

	validDocStart := strings.Index(srcText, "/**\n * @return Vendor\\Thing")
	if validDocStart < 0 {
		t.Fatalf("valid docblock fixture not found")
	}
	validDocEndRel := strings.Index(srcText[validDocStart:], "*/")
	if validDocEndRel < 0 {
		t.Fatalf("valid docblock fixture has no closing delimiter")
	}
	validDocEnd := validDocStart + validDocEndRel + 2

	var dataSpans [][2]int
	for offset := 0; ; {
		idx := strings.Index(srcText[offset:], "$data")
		if idx < 0 {
			break
		}
		start := offset + idx
		dataSpans = append(dataSpans, [2]int{start, start + len("$data")})
		offset = start + len("$data")
	}
	if len(dataSpans) != 7 {
		t.Fatalf("fixture has %d $data occurrences, want 7", len(dataSpans))
	}

	doc, err := Parse(context.Background(), src, "r3_phpdoc_alias_no_leak.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	usages := ExtractPhpDocUsageSymbols(doc)
	validRefs := 0
	for _, usage := range usages {
		start, end := int(usage.Range.StartByte), int(usage.Range.EndByte)
		for _, span := range dataSpans {
			if start < span[1] && end > span[0] {
				t.Errorf("PHPDoc usage %q [%d,%d)=%q overlaps invalid $data at [%d,%d)", usage.Name, start, end, string(src[start:end]), span[0], span[1])
			}
		}
		if usage.Name == "Vendor\\Thing" && start >= validDocStart && end <= validDocEnd {
			validRefs++
			continue
		}
		t.Errorf("unexpected PHPDoc usage %q [%d,%d)=%q outside valid docblock", usage.Name, start, end, string(src[start:end]))
	}
	if len(usages) != 1 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols returned %d usages %v, want exactly one Vendor\\Thing usage from valid docblock", len(usages), names)
	}
	if validRefs != 1 {
		t.Errorf("valid Vendor\\Thing PHPDoc usages = %d, want 1", validRefs)
	}

	symbolEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\Other")
	if len(symbolEdits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(Vendor\\Thing) edits = %#v (texts %v), want exactly one edit in valid docblock", symbolEdits, r3EditTexts(src, symbolEdits))
	}
	symbolEdit := symbolEdits[0]
	if symbolEdit.Start < validDocStart || symbolEdit.End > validDocEnd {
		t.Fatalf("Vendor\\Thing edit [%d,%d)=%q is outside valid docblock [%d,%d)", symbolEdit.Start, symbolEdit.End, string(src[symbolEdit.Start:symbolEdit.End]), validDocStart, validDocEnd)
	}
	if symbolEdit.Text != "Vendor\\Other" {
		t.Fatalf("Vendor\\Thing edit Text = %q, want %q", symbolEdit.Text, "Vendor\\Other")
	}
	replaced := r3ApplyPhpDocEdits(src, symbolEdits)
	for _, unchanged := range []string{
		"@return array<int,$data>",
		"@param $x array<int, $data> description",
		`@return array{'unterminated: $data}`,
		`@return array{'foo\': $data}`,
		`@return Foo<Bar, 'unterminated $data>`,
		`@param $x array{'unterminated: $data} description`,
		`@return Foo<' $data`,
	} {
		if !strings.Contains(replaced, unchanged) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) changed invalid PHPDoc %q:\n%s", unchanged, replaced)
		}
	}
	if !strings.Contains(replaced, "@return Vendor\\Other") {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) did not update valid docblock:\n%s", replaced)
	}
}

func r3EditTexts(src []byte, edits []PhpDocEdit) []string {
	texts := make([]string, len(edits))
	for i, edit := range edits {
		if edit.Start >= 0 && edit.End <= len(src) && edit.Start <= edit.End {
			texts[i] = string(src[edit.Start:edit.End])
		}
	}
	return texts
}

func r3ApplyPhpDocEdits(src []byte, edits []PhpDocEdit) string {
	sorted := append([]PhpDocEdit(nil), edits...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })
	out := append([]byte(nil), src...)
	for _, edit := range sorted {
		out = append(append(append([]byte(nil), out[:edit.Start]...), edit.Text...), out[edit.End:]...)
	}
	return string(out)
}

func TestR3ReturnVariableNameIsNotType(t *testing.T) {
	src := `<?php
namespace App;

class Writer {
    /** @return $data */
    public function getData() {}

    /** @return $this */
    public function fluent() {}

    /** @return ?$data */
    public function nullableVar() {}

    /** @return $data|int */
    public function unionVar() {}

    /** @return int description */
    public function builtin() {}

    /** @return \Vendor\Thing description */
    public function qualified() {}

    /** @return int|$data */
    public function tailUnion() {}

    /** @return array<int, $data> */
    public function genericTail() {}

    /** @return array<$data> */
    public function genericOnly() {}
}

class C {
    /** @return int&$this */
    public function tightThisIntersection() {}

    /** @return int & $this */
    public function spacedThisIntersection() {}

    /** @param $x int&$this */
    public function paramThisIntersection($x) {}

    /** @return Foo$data */
    public function invalidDollarName() {}

    /** @return Foo<Bar $data> */
    public function invalidDollarGenericTail() {}

    /** @return Foo<' $data */
    public function invalidQuoteDollar() {}
}
`

	syms := r3ExtractSymbols(t, src)
	tests := []struct {
		name   string
		symbol string
		want   string
	}{
		{name: "variable name only", symbol: "App\\Writer::getData", want: ""},
		{name: "this remains self class", symbol: "App\\Writer::fluent", want: "App\\Writer"},
		{name: "nullable variable name", symbol: "App\\Writer::nullableVar", want: ""},
		{name: "union starting with variable name", symbol: "App\\Writer::unionVar", want: ""},
		{name: "builtin with description", symbol: "App\\Writer::builtin", want: "int"},
		{name: "qualified with description", symbol: "App\\Writer::qualified", want: "Vendor\\Thing"},
		{name: "invalid variable in union tail", symbol: "App\\Writer::tailUnion", want: ""},
		{name: "invalid variable in generic tail", symbol: "App\\Writer::genericTail", want: ""},
		{name: "invalid variable as only generic arg", symbol: "App\\Writer::genericOnly", want: ""},
		{name: "this intersection", symbol: "App\\C::tightThisIntersection", want: "int&App\\C"},
		{name: "spaced this intersection", symbol: "App\\C::spacedThisIntersection", want: "int&App\\C"},
		{name: "invalid dollar in return type name", symbol: "App\\C::invalidDollarName", want: ""},
		{name: "invalid dollar in return generic tail", symbol: "App\\C::invalidDollarGenericTail", want: ""},
		{name: "invalid quote dollar return type", symbol: "App\\C::invalidQuoteDollar", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := r3ReturnType(t, syms, tt.symbol); got != tt.want {
				t.Errorf("%s ReturnType = %q, want %q", tt.symbol, got, tt.want)
			}
		})
	}
	if got := r3ParamTypes(t, syms, "App\\C::paramThisIntersection"); got != "$x=int&App\\C" {
		t.Errorf("App\\C::paramThisIntersection ParamTypes = %q, want %q", got, "$x=int&App\\C")
	}
}

func r3TypeRangeTexts(src []byte) []string {
	ranges := FindPhpDocTypeRanges(src)
	texts := make([]string, len(ranges))
	for i, r := range ranges {
		if r.Start >= 0 && r.End <= len(src) && r.Start <= r.End {
			texts[i] = string(src[r.Start:r.End])
		}
	}
	return texts
}

func TestR3CallableNestedInvalidDollar(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/**
 * @return callable(array<int, $data>): void
 * @return callable(Foo<Bar $data>)
 * @param callable(array<int, $data>): void $cb
 * @return callable(array<int, $data, Alias>): Alias
 * @return callable(Foo<Alias $data>): Alias
 */
function invalidCallable($cb) {}

/**
 * @return callable(array<int, string> $cb): void
 * @return callable(int $cb): string
 */
function validCallable() {}

/**
 * @return \Vendor\Thing
 */
function validAlias() {}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ReturnType(t, syms, "App\\validCallable"); got != "callable" {
		t.Errorf("App\\validCallable ReturnType = %q, want %q", got, "callable")
	}
	if got := r3ReturnType(t, syms, "App\\validAlias"); got != "Vendor\\Thing" {
		t.Errorf("App\\validAlias ReturnType = %q, want %q", got, "Vendor\\Thing")
	}

	wantRanges := []string{
		"callable(array<int, string> $cb): void",
		"callable(int $cb): string",
		`\Vendor\Thing`,
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	srcText := string(src)
	validDocStart := strings.Index(srcText, "/**\n * @return \\Vendor\\Thing")
	if validDocStart < 0 {
		t.Fatalf("valid docblock fixture not found")
	}
	validDocEndRel := strings.Index(srcText[validDocStart:], "*/")
	if validDocEndRel < 0 {
		t.Fatalf("valid docblock fixture has no closing delimiter")
	}
	validDocEnd := validDocStart + validDocEndRel + 2

	doc, err := Parse(context.Background(), src, "r3_callable_invalid_dollar.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	usages := ExtractPhpDocUsageSymbols(doc)
	if len(usages) != 1 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols returned %d usages %v, want exactly one Vendor\\Thing usage", len(usages), names)
	} else {
		usage := usages[0]
		if usage.Name != "Vendor\\Thing" {
			t.Errorf("PHPDoc usage = %q, want %q", usage.Name, "Vendor\\Thing")
		}
		if int(usage.Range.StartByte) < validDocStart || int(usage.Range.EndByte) > validDocEnd {
			t.Errorf("PHPDoc usage %q [%d,%d)=%q is outside valid docblock [%d,%d)", usage.Name, usage.Range.StartByte, usage.Range.EndByte, string(src[usage.Range.StartByte:usage.Range.EndByte]), validDocStart, validDocEnd)
		}
	}

	aliasEdits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed")
	if len(aliasEdits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want no edits", aliasEdits, r3EditTexts(src, aliasEdits))
	}

	validEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\Other")
	if len(validEdits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(Vendor\\Thing) edits = %#v (texts %v), want exactly one edit in valid docblock", validEdits, r3EditTexts(src, validEdits))
	}
	validEdit := validEdits[0]
	if validEdit.Start < validDocStart || validEdit.End > validDocEnd {
		t.Fatalf("Vendor\\Thing edit [%d,%d)=%q is outside valid docblock [%d,%d)", validEdit.Start, validEdit.End, string(src[validEdit.Start:validEdit.End]), validDocStart, validDocEnd)
	}
	if got := string(src[validEdit.Start:validEdit.End]); got != `\Vendor\Thing` {
		t.Errorf("Vendor\\Thing edit covers %q, want %q", got, `\Vendor\Thing`)
	}
	if validEdit.Text != `\Vendor\Other` {
		t.Errorf("Vendor\\Thing edit Text = %q, want %q", validEdit.Text, `\Vendor\Other`)
	}
	replaced := r3ApplyPhpDocEdits(src, validEdits)
	for _, unchanged := range []string{
		"@return callable(array<int, $data>): void",
		"@return callable(Foo<Bar $data>)",
		"@param callable(array<int, $data>): void $cb",
		"@return callable(array<int, $data, Alias>): Alias",
		"@return callable(Foo<Alias $data>): Alias",
	} {
		if !strings.Contains(replaced, unchanged) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) changed invalid PHPDoc %q:\n%s", unchanged, replaced)
		}
	}
	if !strings.Contains(replaced, "@return \\Vendor\\Other") {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) did not update valid docblock:\n%s", replaced)
	}
}

func TestR3ShapeInvalidDollarInsideGeneric(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/**
 * @return Foo<array{bar: $data}>
 */
function shapeReturn() {}

/**
 * @return array<int, array{bar: $data}>
 */
function shapeReturnArray() {}

/**
 * @return Foo<array{bar: $data, Alias}>
 */
function shapeReturnAlias() {}

/**
 * @param array<int, array{bar: $data}> $x
 */
function shapeParam($x) {}

/**
 * @param array<int, array{bar: $data, Alias}> $y
 */
function shapeParamAlias($y) {}

/**
 * @return Foo<array{bar: Foo$data}>
 */
function shapeRawDollarName() {}
`)

	syms := r3ExtractSymbols(t, string(src))
	returnCases := []struct {
		name   string
		symbol string
	}{
		{name: "invalid variable in shape generic", symbol: "App\\shapeReturn"},
		{name: "invalid variable in array of shape", symbol: "App\\shapeReturnArray"},
		{name: "invalid variable with alias in shape generic", symbol: "App\\shapeReturnAlias"},
		{name: "embedded raw invalid dollar name in shape generic", symbol: "App\\shapeRawDollarName"},
	}
	for _, tc := range returnCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := r3ReturnType(t, syms, tc.symbol); got != "" {
				t.Errorf("%s ReturnType = %q, want unknown", tc.symbol, got)
			}
		})
	}

	paramCases := []struct {
		name   string
		symbol string
		want   string
	}{
		{name: "invalid variable in param generic shape", symbol: "App\\shapeParam", want: "$x="},
		{name: "invalid variable with alias in param generic shape", symbol: "App\\shapeParamAlias", want: "$y="},
	}
	for _, tc := range paramCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := r3ParamTypes(t, syms, tc.symbol); got != tc.want {
				t.Errorf("%s ParamTypes = %q, want %q", tc.symbol, got, tc.want)
			}
		})
	}

	if got := r3TypeRangeTexts(src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	if aliasEdits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed"); len(aliasEdits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want no edits", aliasEdits, r3EditTexts(src, aliasEdits))
	}

	doc, err := Parse(context.Background(), src, "r3_shape_invalid_dollar.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(doc); len(usages) != 0 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols = %v, want no usages", names)
	}
}

func TestR3InvalidParamSuffixRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/**
 * @param Foo $x $y
 * @param Foo $x ...$y
 * @param Alias $x $y
 * @param Alias $x ...$y
 */
function invalidSuffix($x) {}

/**
 * @param Alias $x
 */
function validParam($x) {}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ParamTypes(t, syms, "App\\invalidSuffix"); got != "$x=" {
		t.Errorf("App\\invalidSuffix ParamTypes = %q, want %q", got, "$x=")
	}
	if got := r3ParamTypes(t, syms, "App\\validParam"); got != "$x=Vendor\\Thing" {
		t.Errorf("App\\validParam ParamTypes = %q, want %q", got, "$x=Vendor\\Thing")
	}

	srcText := string(src)
	validDocStart := strings.Index(srcText, "/**\n * @param Alias $x\n")
	if validDocStart < 0 {
		t.Fatalf("valid param docblock fixture not found")
	}
	validDocEndRel := strings.Index(srcText[validDocStart:], "*/")
	if validDocEndRel < 0 {
		t.Fatalf("valid param docblock fixture has no closing delimiter")
	}
	validDocEnd := validDocStart + validDocEndRel + 2

	ranges := FindPhpDocTypeRanges(src)
	if len(ranges) != 1 {
		t.Errorf("FindPhpDocTypeRanges = %q, want exactly one valid Alias range", r3TypeRangeTexts(src))
	} else {
		if got := string(src[ranges[0].Start:ranges[0].End]); got != "Alias" {
			t.Errorf("FindPhpDocTypeRanges[0] = %q, want %q", got, "Alias")
		}
		if ranges[0].Start < validDocStart || ranges[0].End > validDocEnd {
			t.Errorf("FindPhpDocTypeRanges[0] [%d,%d)=%q is outside valid docblock [%d,%d)", ranges[0].Start, ranges[0].End, string(src[ranges[0].Start:ranges[0].End]), validDocStart, validDocEnd)
		}
	}

	if fooEdits := FindPhpDocEditsForSymbol(src, "App\\Foo", "App\\Bar"); len(fooEdits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Foo) edits = %#v (texts %v), want no edits", fooEdits, r3EditTexts(src, fooEdits))
	}
	aliasEdits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed")
	if len(aliasEdits) != 1 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want exactly one valid edit", aliasEdits, r3EditTexts(src, aliasEdits))
	} else {
		if aliasEdits[0].Start < validDocStart || aliasEdits[0].End > validDocEnd {
			t.Errorf("App\\Alias edit [%d,%d)=%q is outside valid docblock [%d,%d)", aliasEdits[0].Start, aliasEdits[0].End, string(src[aliasEdits[0].Start:aliasEdits[0].End]), validDocStart, validDocEnd)
		}
		if got := string(src[aliasEdits[0].Start:aliasEdits[0].End]); got != "Alias" {
			t.Errorf("App\\Alias edit covers %q, want %q", got, "Alias")
		}
	}

	doc, err := Parse(context.Background(), src, "r3_invalid_param_suffix.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	usages := ExtractPhpDocUsageSymbols(doc)
	if len(usages) != 1 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Fatalf("ExtractPhpDocUsageSymbols returned %d usages %v, want exactly one Vendor\\Thing usage", len(usages), names)
	}
	if usages[0].Name != "Vendor\\Thing" {
		t.Errorf("PHPDoc usage = %q, want %q", usages[0].Name, "Vendor\\Thing")
	}
	if int(usages[0].Range.StartByte) < validDocStart || int(usages[0].Range.EndByte) > validDocEnd {
		t.Errorf("PHPDoc usage %q [%d,%d)=%q is outside valid docblock [%d,%d)", usages[0].Name, usages[0].Range.StartByte, usages[0].Range.EndByte, string(src[usages[0].Range.StartByte:usages[0].Range.EndByte]), validDocStart, validDocEnd)
	}
}

func TestR3BalancedQuotedLiteralGenericLeniency(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @return Foo<'bar'>
 */
function quotedClass() {}

/**
 * @return array<int, 'bar'>
 */
function quotedArray() {}

/**
 * @return Foo<'unterminated>
 */
function unterminatedQuote() {}

/**
 * @return Foo<'bar', $data>
 */
function quotedWithDollar() {}
`)

	syms := r3ExtractSymbols(t, string(src))
	tests := []struct {
		name   string
		symbol string
		want   string
	}{
		{name: "quoted generic literal parses as base type", symbol: "App\\quotedClass", want: "App\\Foo"},
		{name: "quoted array literal arg keeps known args", symbol: "App\\quotedArray", want: "array<int>"},
		{name: "unterminated quote remains unknown", symbol: "App\\unterminatedQuote", want: ""},
		{name: "invalid dollar with quoted literal remains unknown", symbol: "App\\quotedWithDollar", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := r3ReturnType(t, syms, tt.symbol); got != tt.want {
				t.Errorf("%s ReturnType = %q, want %q", tt.symbol, got, tt.want)
			}
		})
	}

	wantRanges := []string{"Foo<'bar'>", "array<int, 'bar'>"}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Fatalf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	edits := FindPhpDocEditsForSymbol(src, "App\\Foo", "App\\Bar")
	if len(edits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(App\\Foo) edits = %#v (texts %v), want exactly one edit", edits, r3EditTexts(src, edits))
	}
	if got := string(src[edits[0].Start:edits[0].End]); got != "Foo" {
		t.Errorf("App\\Foo edit covers %q, want %q", got, "Foo")
	}
	if edits[0].Text != "Bar" {
		t.Errorf("App\\Foo edit Text = %q, want %q", edits[0].Text, "Bar")
	}
}

func TestR3CompactParamMarkers(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @param Foo&$ref
 */
function compactByRef(&$ref) {}

/**
 * @param int...$args
 */
function compactVariadic(...$args) {}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ParamTypes(t, syms, "App\\compactByRef"); got != "$ref=App\\Foo" {
		t.Errorf("App\\compactByRef ParamTypes = %q, want %q", got, "$ref=App\\Foo")
	}
	if got := r3ParamTypes(t, syms, "App\\compactVariadic"); got != "$args=int" {
		t.Errorf("App\\compactVariadic ParamTypes = %q, want %q", got, "$args=int")
	}

	wantRanges := []string{"Foo", "int"}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Fatalf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	params := phpDocParamTypes("/** @param int & $this */", nil, "", nil)
	if typ, ok := params["$this"]; ok {
		t.Errorf("phpDocParamTypes(@param int & $this) recorded $this as a formal parameter with type %q, want no $this entry", typ.String())
	}
}

func TestR3QuoteAwareTypeRanges(t *testing.T) {
	src := []byte(`<?php
/**
 * @param $x array{'a}b': int}
 * @param $x array{'a{b': int}
 * @return callable(string $s = ")"): void
 */
function f($x) {}
`)

	want := []string{
		`array{'a}b': int}`,
		`array{'a{b': int}`,
		`callable(string $s = ")"): void`,
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, want) {
		t.Fatalf("FindPhpDocTypeRanges = %q, want %q", got, want)
	}
}

func TestR3QuotedDollarContentAccepted(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/**
 * @return array{'$key': int}
 * @return Foo<'$x'>
 * @return callable(string $s = '$a'): void
 * @param callable(Alias $x = '$a'): void $cb
 * @param $x array{'$key': int}
 */
function quoted($cb, $x) {}
`)
	escapedSrc := []byte(`<?php
namespace App;

/**
 * @param $x array{'a\$b': int}
 */
function escapedShape($x) {}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ReturnType(t, syms, "App\\quoted"); got != "App\\Foo|callable" {
		t.Errorf("App\\quoted ReturnType = %q, want %q", got, "App\\Foo|callable")
	}
	if got := r3ParamTypes(t, syms, "App\\quoted"); got != "$cb=callable;$x=" {
		t.Errorf("App\\quoted ParamTypes = %q, want %q", got, "$cb=callable;$x=")
	}
	escapedSyms := r3ExtractSymbols(t, string(escapedSrc))
	if got := r3ParamTypes(t, escapedSyms, "App\\escapedShape"); got != "$x=" {
		t.Errorf("App\\escapedShape ParamTypes = %q, want %q", got, "$x=")
	}

	wantRanges := []string{
		"array{'$key': int}",
		"Foo<'$x'>",
		"callable(string $s = '$a'): void",
		"callable(Alias $x = '$a'): void",
		"array{'$key': int}",
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
	escapedRanges := []string{"array{'a\\$b': int}"}
	if got := r3TypeRangeTexts(escapedSrc); !reflect.DeepEqual(got, escapedRanges) {
		t.Errorf("FindPhpDocTypeRanges(escaped shape) = %q, want %q", got, escapedRanges)
	}

	doc, err := Parse(context.Background(), src, "r3_quoted_dollar_content.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	usages := ExtractPhpDocUsageSymbols(doc)
	if len(usages) != 1 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Fatalf("ExtractPhpDocUsageSymbols returned %d usages %v, want exactly one Vendor\\Thing usage", len(usages), names)
	}
	if usages[0].Name != "Vendor\\Thing" {
		t.Errorf("PHPDoc usage = %q, want %q", usages[0].Name, "Vendor\\Thing")
	}
	if got := string(src[usages[0].Range.StartByte:usages[0].Range.EndByte]); got != "Alias" {
		t.Errorf("PHPDoc usage covers %q, want %q", got, "Alias")
	}

	edits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Zed")
	if len(edits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %q), want exactly one edit", edits, r3EditTexts(src, edits))
	}
	if got := string(src[edits[0].Start:edits[0].End]); got != "Alias" {
		t.Errorf("App\\Alias edit covers %q, want %q", got, "Alias")
	}
	if edits[0].Text != "Zed" {
		t.Errorf("App\\Alias edit Text = %q, want %q", edits[0].Text, "Zed")
	}
}

func TestR3ParenthesizedProseParamRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Prose {
    /** @param $x (optional) the value */
    public function optional($x) {}

    /** @param $x (see docs) */
    public function seeDocs($x) {}

    /** @param $x (int) description */
    public function positive($x) {}
}
`)

	syms := r3ExtractSymbols(t, string(src))
	for _, symbol := range []string{"App\\Prose::optional", "App\\Prose::seeDocs"} {
		if got := r3ParamTypes(t, syms, symbol); got != "$x=" {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, "$x=")
		}
	}
	if got := r3ParamTypes(t, syms, "App\\Prose::positive"); got != "$x=int" {
		t.Errorf("App\\Prose::positive ParamTypes = %q, want %q", got, "$x=int")
	}

	for _, comment := range []string{
		"/** @param $x (optional) the value */",
		"/** @param $x (see docs) */",
	} {
		params := phpDocParamTypes(comment, nil, "", nil)
		if _, ok := params["$x"]; ok {
			t.Errorf("phpDocParamTypes(%q) recorded $x=%q, want no entry", comment, params["$x"].String())
		}
	}
	if params := phpDocParamTypes("/** @param $x (int) description */", nil, "", nil); params["$x"].String() != "int" {
		t.Errorf("phpDocParamTypes(@param $x (int) description) $x = %q, want %q", params["$x"].String(), "int")
	}

	wantRanges := []string{"(int)"}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
}

func TestR3VariableFirstThisFormalParamRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;

class ThisParam {
    /** @param $this Foo */
    public function bare($x) {}

    /** @param &$this Foo */
    public function byRef($x) {}

    /** @param $x int&$this */
    public function intersection($x) {}
}
`)

	syms := r3ExtractSymbols(t, string(src))
	for _, symbol := range []string{"App\\ThisParam::bare", "App\\ThisParam::byRef"} {
		if got := r3ParamTypes(t, syms, symbol); got != "$x=" {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, "$x=")
		}
	}
	if got := r3ParamTypes(t, syms, "App\\ThisParam::intersection"); got != "$x=int&App\\ThisParam" {
		t.Errorf("App\\ThisParam::intersection ParamTypes = %q, want %q", got, "$x=int&App\\ThisParam")
	}

	for _, comment := range []string{
		"/** @param $this Foo */",
		"/** @param &$this Foo */",
	} {
		params := phpDocParamTypes(comment, nil, "App\\ThisParam", nil)
		if _, ok := params["$this"]; ok {
			t.Errorf("phpDocParamTypes(%q) recorded $this=%q, want no $this entry", comment, params["$this"].String())
		}
		if len(params) != 0 {
			t.Errorf("phpDocParamTypes(%q) recorded params %v, want none", comment, params)
		}
	}

	wantRanges := []string{"int&$this"}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
}

func TestR3MalformedGenericQuoteTailAlignment(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Malformed {
    /** @return array<int */
    public function openGeneric() {}

    /** @return array<int|'bar'> */
    public function quotedUnionTail() {}

    /** @return Foo<'bar'|int> */
    public function classQuotedUnionTail() {}

    /** @return array<int, 'bar', string> */
    public function quotedMidArg() {}

    /** @param int description $x */
    public function paramProseAfterType($x) {}

    /** @param int & */
    public function paramTrailingMarker() {}
}
`)

	syms := r3ExtractSymbols(t, string(src))
	returnTests := []struct {
		symbol string
		want   string
	}{
		{symbol: "App\\Malformed::openGeneric", want: "array<int>"},
		{symbol: "App\\Malformed::quotedUnionTail", want: "array<int>"},
		{symbol: "App\\Malformed::classQuotedUnionTail", want: "App\\Foo"},
		{symbol: "App\\Malformed::quotedMidArg", want: "array<int>"},
	}
	for _, tt := range returnTests {
		if got := r3ReturnType(t, syms, tt.symbol); got != tt.want {
			t.Errorf("%s ReturnType = %q, want %q", tt.symbol, got, tt.want)
		}
	}
	if got := r3ParamTypes(t, syms, "App\\Malformed::paramProseAfterType"); got != "$x=" {
		t.Errorf("App\\Malformed::paramProseAfterType ParamTypes = %q, want %q", got, "$x=")
	}
	if got := r3ParamTypes(t, syms, "App\\Malformed::paramTrailingMarker"); got != "" {
		t.Errorf("App\\Malformed::paramTrailingMarker ParamTypes = %q, want %q", got, "")
	}

	for _, comment := range []string{
		"/** @param int description $x */",
		"/** @param int & */",
	} {
		if params := phpDocParamTypes(comment, nil, "", nil); len(params) != 0 {
			t.Errorf("phpDocParamTypes(%q) = %v, want no param type entries", comment, params)
		}
	}

	wantRanges := []string{
		"array",
		"array<int|'bar'>",
		"Foo<'bar'|int>",
		"array<int, 'bar', string>",
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
}

func TestR3TypeFirstQuotedGenericAndUnionLeniency(t *testing.T) {
	src := `<?php
namespace App;

class Quoted {
    /** @param Foo<'bar',int> $x */
    public function quotedGeneric($x) {}

    /** @param array<int,'bar',string> $x */
    public function quotedMidArg($x) {}

    /** @param int|'bar' $x */
    public function quotedUnion($x) {}
}
`

	syms := r3ExtractSymbols(t, src)
	tests := []struct {
		name   string
		symbol string
		want   string
	}{
		{name: "quoted generic arg", symbol: "App\\Quoted::quotedGeneric", want: "$x=App\\Foo"},
		{name: "quoted middle generic arg", symbol: "App\\Quoted::quotedMidArg", want: "$x=array<int>"},
		{name: "quoted union branch", symbol: "App\\Quoted::quotedUnion", want: "$x=int"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := r3ParamTypes(t, syms, tt.symbol); got != tt.want {
				t.Errorf("%s ParamTypes = %q, want %q", tt.symbol, got, tt.want)
			}
		})
	}

	wantRanges := []string{
		"Foo<'bar',int>",
		"array<int,'bar',string>",
		"int|'bar'",
	}
	if got := r3TypeRangeTexts([]byte(src)); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
}

func TestR3QuotedGenericTailWithDescriptionKeepsMetadataAndRange(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Described {
    /** @return Foo<'bar'|int> don't */
    public function apostropheUnion() {}

    /** @return Foo<'bar', int> don't */
    public function apostropheComma() {}

    /** @return Foo<'bar'|int> comments $data */
    public function descriptionVariable() {}
}
`)

	syms := r3ExtractSymbols(t, string(src))
	for _, symbol := range []string{
		"App\\Described::apostropheUnion",
		"App\\Described::apostropheComma",
		"App\\Described::descriptionVariable",
	} {
		if got := r3ReturnType(t, syms, symbol); got != "App\\Foo" {
			t.Errorf("%s ReturnType = %q, want %q", symbol, got, "App\\Foo")
		}
	}

	wantRanges := []string{
		"Foo<'bar'|int>",
		"Foo<'bar', int>",
		"Foo<'bar'|int>",
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
}

func TestR3VarAndPropertyInvalidDollarTailsDoNotBindOrLeak(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

class VarCompactData {
    /** @var Alias&$data $x */
    public $data;
}

class VarCompactX {
    /** @var Alias&$data $x */
    public $x;
}

class VarSpacedData {
    /** @var Alias & $data $x */
    public $data;
}

class VarSpacedX {
    /** @var Alias & $data $x */
    public $x;
}

/** @property Alias&$data $x */
class PropCompact {
    public $data;
    public $x;
}

/** @property Alias & $data $x */
class PropSpaced {
    public $data;
    public $x;
}
`)

	syms := r3ExtractSymbols(t, string(src))
	properties := []string{
		"App\\VarCompactData::$data",
		"App\\VarCompactX::$x",
		"App\\VarSpacedData::$data",
		"App\\VarSpacedX::$x",
		"App\\PropCompact::$data",
		"App\\PropCompact::$x",
		"App\\PropSpaced::$data",
		"App\\PropSpaced::$x",
	}
	for _, name := range properties {
		sym, ok := syms[name]
		if !ok {
			t.Fatalf("symbol %q not found", name)
		}
		if !sym.DeclaredType.IsUnknown() {
			t.Errorf("%s DeclaredType = %q, want unknown", name, sym.DeclaredType.String())
		}
	}

	ns := &NamespaceInfo{Namespace: "App", Aliases: map[string]string{"Alias": "Vendor\\Thing"}}
	for _, value := range []string{
		"Alias&$data $x",
		"Alias & $data $x",
	} {
		if typ, name, ok := parsePhpDocVarTagValue(value, ns, "App\\Probe", nil); ok {
			t.Errorf("parsePhpDocVarTagValue(%q) = type %q name %q ok=true, want no parsed type or variable", value, typ.String(), name)
		}
	}

	if got := r3TypeRangeTexts(src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	if edits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed"); len(edits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want no edits", edits, r3EditTexts(src, edits))
	}

	doc, err := Parse(context.Background(), src, "r3_var_property_invalid_tail.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(doc); len(usages) != 0 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols = %v, want no usages", names)
	}

	validSrc := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

class ValidVar {
    /** @var Alias $x */
    public $x;
}
`)
	validSyms := r3ExtractSymbols(t, string(validSrc))
	validProperty, ok := validSyms["App\\ValidVar::$x"]
	if !ok {
		t.Fatalf("symbol %q not found", "App\\ValidVar::$x")
	}
	if got := validProperty.DeclaredType.String(); got != "Vendor\\Thing" {
		t.Errorf("App\\ValidVar::$x DeclaredType = %q, want %q", got, "Vendor\\Thing")
	}
	if got := r3TypeRangeTexts(validSrc); !reflect.DeepEqual(got, []string{"Alias"}) {
		t.Errorf("FindPhpDocTypeRanges(valid) = %q, want %q", got, []string{"Alias"})
	}
	validEdits := FindPhpDocEditsForSymbol(validSrc, "App\\Alias", "App\\Renamed")
	if len(validEdits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(App\\Alias, valid) edits = %#v (texts %v), want exactly one", validEdits, r3EditTexts(validSrc, validEdits))
	}
	if got := string(validSrc[validEdits[0].Start:validEdits[0].End]); got != "Alias" {
		t.Errorf("App\\Alias valid edit covers %q, want %q", got, "Alias")
	}
	validDoc, err := Parse(context.Background(), validSrc, "r3_var_property_valid_tail.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer validDoc.Tree.Close()
	validUsages := ExtractPhpDocUsageSymbols(validDoc)
	if len(validUsages) != 1 {
		t.Fatalf("ExtractPhpDocUsageSymbols(valid) returned %d usages, want 1", len(validUsages))
	}
	if validUsages[0].Name != "Vendor\\Thing" {
		t.Errorf("valid PHPDoc usage = %q, want %q", validUsages[0].Name, "Vendor\\Thing")
	}
	if got := string(validSrc[validUsages[0].Range.StartByte:validUsages[0].Range.EndByte]); got != "Alias" {
		t.Errorf("valid PHPDoc usage covers %q, want %q", got, "Alias")
	}
}

func TestR3TemplateAndTemplateArgsInvalidDollarTailsRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

interface I {}

/**
 * @template T of Alias&$data
 */
class TemplateInvalid {}

/**
 * @extends Alias&$data
 */
class ExtendsInvalid {}

/**
 * @implements I&$data
 */
class ImplementsInvalid {}
`)

	syms := r3ExtractSymbols(t, string(src))
	templateInvalid, ok := syms["App\\TemplateInvalid"]
	if !ok {
		t.Fatalf("symbol %q not found", "App\\TemplateInvalid")
	}
	if got := templateInvalid.TemplateParams.String(); got != "T" {
		t.Errorf("App\\TemplateInvalid TemplateParams = %q, want %q", got, "T")
	}
	if len(templateInvalid.TemplateParams) == 1 && !templateInvalid.TemplateParams[0].Bound.IsUnknown() {
		t.Errorf("App\\TemplateInvalid T bound = %q, want empty", templateInvalid.TemplateParams[0].Bound.String())
	}
	if len(templateInvalid.TemplateParams) != 1 {
		t.Errorf("App\\TemplateInvalid TemplateParams count = %d, want 1", len(templateInvalid.TemplateParams))
	}

	for _, symbol := range []string{"App\\ExtendsInvalid", "App\\ImplementsInvalid"} {
		sym, ok := syms[symbol]
		if !ok {
			t.Fatalf("symbol %q not found", symbol)
		}
		if sym.TemplateArgs != "" {
			t.Errorf("%s TemplateArgs = %q, want empty", symbol, sym.TemplateArgs)
		}
		if len(ParseTemplateArgs(sym.TemplateArgs)) != 0 {
			t.Errorf("%s ParseTemplateArgs = %v, want none", symbol, ParseTemplateArgs(sym.TemplateArgs))
		}
	}

	ns := &NamespaceInfo{Namespace: "App", Aliases: map[string]string{"Alias": "Vendor\\Thing"}}
	if got := ExtractTemplateParams("/** @template T of Alias&$data */").String(); got != "T" {
		t.Errorf("ExtractTemplateParams(invalid bound) = %q, want %q", got, "T")
	}
	if got := ExtractTemplateArgs("/** @extends Alias&$data */", ns, "App\\ExtendsInvalid"); got != "" {
		t.Errorf("ExtractTemplateArgs(invalid @extends) = %q, want empty", got)
	}
	if got := ExtractTemplateArgs("/** @implements I&$data */", ns, "App\\ImplementsInvalid"); got != "" {
		t.Errorf("ExtractTemplateArgs(invalid @implements) = %q, want empty", got)
	}

	if got := r3TypeRangeTexts(src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	if edits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed"); len(edits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want no edits", edits, r3EditTexts(src, edits))
	}
	if edits := FindPhpDocEditsForSymbol(src, "App\\I", "App\\J"); len(edits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\I) edits = %#v (texts %v), want no edits", edits, r3EditTexts(src, edits))
	}

	doc, err := Parse(context.Background(), src, "r3_template_invalid_tail.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(doc); len(usages) != 0 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols = %v, want no usages", names)
	}

	validSrc := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/** @template T of Alias */
class ValidTemplateBound {}

/** @extends Alias */
class ValidExtends {}
`)
	validSyms := r3ExtractSymbols(t, string(validSrc))
	if got := validSyms["App\\ValidTemplateBound"].TemplateParams.String(); got != "T=Alias" {
		t.Errorf("App\\ValidTemplateBound TemplateParams = %q, want %q", got, "T=Alias")
	}
	if got := validSyms["App\\ValidExtends"].TemplateArgs; got != "Vendor\\Thing" {
		t.Errorf("App\\ValidExtends TemplateArgs = %q, want %q", got, "Vendor\\Thing")
	}
	if got := ExtractTemplateParams("/** @template T of Alias */").String(); got != "T=Alias" {
		t.Errorf("ExtractTemplateParams(valid bound) = %q, want %q", got, "T=Alias")
	}
	if got := ExtractTemplateArgs("/** @extends Alias */", ns, "App\\ValidExtends"); got != "Vendor\\Thing" {
		t.Errorf("ExtractTemplateArgs(valid @extends) = %q, want %q", got, "Vendor\\Thing")
	}
	if got := r3TypeRangeTexts(validSrc); !reflect.DeepEqual(got, []string{"Alias", "Alias"}) {
		t.Errorf("FindPhpDocTypeRanges(valid) = %q, want %q", got, []string{"Alias", "Alias"})
	}
	if edits := FindPhpDocEditsForSymbol(validSrc, "App\\Alias", "App\\Renamed"); len(edits) != 2 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias, valid) edits = %#v (texts %v), want 2 edits", edits, r3EditTexts(validSrc, edits))
	}
	validDoc, err := Parse(context.Background(), validSrc, "r3_template_valid_tail.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer validDoc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(validDoc); len(usages) != 2 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols(valid) = %v, want two Vendor\\Thing usages", names)
	}
}

func TestR3CallableMissingReturnTypeAccepted(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing as Alias;

/** @return callable(): */
function emptyReturn() {}

/** @return callable(Alias $cb): */
function aliasReturn() {}
`)

	syms := r3ExtractSymbols(t, string(src))
	for _, symbol := range []string{"App\\emptyReturn", "App\\aliasReturn"} {
		if got := r3ReturnType(t, syms, symbol); got != "callable" {
			t.Errorf("%s ReturnType = %q, want %q", symbol, got, "callable")
		}
	}

	wantRanges := []string{
		"callable()",
		"callable(Alias $cb)",
	}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	edits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed")
	if len(edits) != 1 {
		t.Fatalf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want exactly one", edits, r3EditTexts(src, edits))
	}
	if got := string(src[edits[0].Start:edits[0].End]); got != "Alias" {
		t.Errorf("App\\Alias edit covers %q, want %q", got, "Alias")
	}

	doc, err := Parse(context.Background(), src, "r3_callable_missing_return.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	usages := ExtractPhpDocUsageSymbols(doc)
	if len(usages) != 1 {
		t.Fatalf("ExtractPhpDocUsageSymbols returned %d usages, want 1", len(usages))
	}
	if usages[0].Name != "Vendor\\Thing" {
		t.Errorf("PHPDoc usage = %q, want %q", usages[0].Name, "Vendor\\Thing")
	}
	if got := string(src[usages[0].Range.StartByte:usages[0].Range.EndByte]); got != "Alias" {
		t.Errorf("PHPDoc usage covers %q, want %q", got, "Alias")
	}
}

func TestR3VariableFirstExtraMarkerOrVariableRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @param $x int ...$y
 * @param $x Foo\Bar ...$y
 * @param $x array ...$y
 * @param $x int $y
 */
function extraTail($x, $y) {}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ParamTypes(t, syms, "App\\extraTail"); got != "$x=;$y=" {
		t.Errorf("App\\extraTail ParamTypes = %q, want %q", got, "$x=;$y=")
	}
	if got := r3TypeRangeTexts(src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	for _, oldName := range []string{"Foo\\Bar", "App\\Foo\\Bar"} {
		if edits := FindPhpDocEditsForSymbol(src, oldName, "Foo\\Baz"); len(edits) != 0 {
			t.Errorf("FindPhpDocEditsForSymbol(%s) edits = %#v (texts %v), want no edits", oldName, edits, r3EditTexts(src, edits))
		}
	}

	doc, err := Parse(context.Background(), src, "r3_var_first_extra_tail.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(doc); len(usages) != 0 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols = %v, want no usages", names)
	}
}

func TestR3CallableFormalThisRejected(t *testing.T) {
	src := []byte(`<?php
namespace App;

/** @return callable($this) */
function bareThis() {}

/** @return callable(int $this) */
function typedThis() {}

/** @return callable(int ...$this) */
function variadicThis() {}

/** @param callable(int $this): void $cb */
function paramThis($cb) {}
`)

	syms := r3ExtractSymbols(t, string(src))
	for _, symbol := range []string{
		"App\\bareThis",
		"App\\typedThis",
		"App\\variadicThis",
	} {
		if got := r3ReturnType(t, syms, symbol); got != "" {
			t.Errorf("%s ReturnType = %q, want unknown", symbol, got)
		}
	}
	if got := r3ParamTypes(t, syms, "App\\paramThis"); got != "$cb=" {
		t.Errorf("App\\paramThis ParamTypes = %q, want %q", got, "$cb=")
	}
	if got := r3TypeRangeTexts(src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	if edits := FindPhpDocEditsForSymbol(src, "App\\Alias", "App\\Renamed"); len(edits) != 0 {
		t.Errorf("FindPhpDocEditsForSymbol(App\\Alias) edits = %#v (texts %v), want no edits", edits, r3EditTexts(src, edits))
	}
	doc, err := Parse(context.Background(), src, "r3_callable_formal_this_invalid.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if usages := ExtractPhpDocUsageSymbols(doc); len(usages) != 0 {
		names := make([]string, len(usages))
		for i, usage := range usages {
			names[i] = usage.Name
		}
		t.Errorf("ExtractPhpDocUsageSymbols = %v, want no usages", names)
	}

	controlSrc := []byte(`<?php
namespace App;

/** @return callable(array<int,$this>) */
function nestedThis() {}

/** @return callable($this $cb): void */
function formalThis() {}
`)
	controlSyms := r3ExtractSymbols(t, string(controlSrc))
	for _, symbol := range []string{"App\\nestedThis", "App\\formalThis"} {
		if got := r3ReturnType(t, controlSyms, symbol); got != "callable" {
			t.Errorf("%s ReturnType = %q, want %q", symbol, got, "callable")
		}
	}
	wantRanges := []string{
		"callable(array<int,$this>)",
		"callable($this $cb): void",
	}
	if got := r3TypeRangeTexts(controlSrc); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges(control) = %q, want %q", got, wantRanges)
	}
}

func TestR3UnclosedGenericThisTailAlignment(t *testing.T) {
	src := []byte(`<?php
namespace App;

class C {
    /** @return Foo< $this */
    public function returnThis() {}

    /** @param $x Foo< $this */
    public function paramThis($x) {}

    /** @var Foo< $this */
    public $varThis;

    /** @var Foo< $this $x */
    public $varExtra;

    /** @return Foo< int */
    public function returnInt() {}
}
`)

	syms := r3ExtractSymbols(t, string(src))
	if got := r3ReturnType(t, syms, "App\\C::returnThis"); got != "App\\Foo<App\\C>" {
		t.Errorf("App\\C::returnThis ReturnType = %q, want %q", got, "App\\Foo<App\\C>")
	}
	// §4.3: the span is the base type, while metadata keeps the leniently
	// parsed argument ($this resolves to the enclosing class).
	if got := r3ParamTypes(t, syms, "App\\C::paramThis"); got != "$x=App\\Foo<App\\C>" {
		t.Errorf("App\\C::paramThis ParamTypes = %q, want %q", got, "$x=App\\Foo<App\\C>")
	}
	varThis, ok := syms["App\\C::$varThis"]
	if !ok {
		t.Fatalf("symbol %q not found", "App\\C::$varThis")
	}
	if got := varThis.DeclaredType.String(); got != "App\\Foo<App\\C>" {
		t.Errorf("App\\C::$varThis DeclaredType = %q, want %q", got, "App\\Foo<App\\C>")
	}
	varExtra, ok := syms["App\\C::$varExtra"]
	if !ok {
		t.Fatalf("symbol %q not found", "App\\C::$varExtra")
	}
	if got := varExtra.DeclaredType.String(); got != "" {
		t.Errorf("App\\C::$varExtra DeclaredType = %q, want unknown", got)
	}
	if got := r3ReturnType(t, syms, "App\\C::returnInt"); got != "App\\Foo<int>" {
		t.Errorf("App\\C::returnInt ReturnType = %q, want %q", got, "App\\Foo<int>")
	}

	wantRanges := []string{"Foo", "Foo", "Foo", "Foo"}
	if got := r3TypeRangeTexts(src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
	extraMarker := "@var Foo< $this $x"
	extraStart := strings.Index(string(src), extraMarker)
	if extraStart < 0 {
		t.Fatalf("invalid @var fixture line not found")
	}
	extraEnd := extraStart + len(extraMarker)
	for _, r := range FindPhpDocTypeRanges(src) {
		if r.Start < extraEnd && r.End > extraStart {
			t.Errorf("FindPhpDocTypeRanges emitted %q overlapping rejected @var Foo< $this $x docblock", string(src[r.Start:r.End]))
		}
	}
}

// Cross-consumer equivalence matrix for architecture.md §4 policies. Each row
// is one PHPDoc tag occurrence checked against the four R3 consumers:
//   - signature metadata (ExtractSymbols + phpDoc param/return/var/property/
//     template/template-arg extraction),
//   - FindPhpDocTypeRanges span,
//   - FindPhpDocEditsForSymbol (positive rename target or zero edits),
//   - ExtractPhpDocUsageSymbols (positive usage or zero usages).
//
// Rejected tags must produce no metadata, range, edit, or usage; accepted tags
// must produce the exact expected values.
func TestR3CrossConsumerEquivalenceMatrix(t *testing.T) {
	cases := []r3MatrixCase{
		// 1. Legacy variable-first @param/@var with explicit types and prose rejection.
		{
			name:       "param variable-first parenthesized union explicit type with description",
			src:        r3MatrixSource("\n/** @param $x (Alias|int) description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing|int",
			wantRanges: []string{"(Alias|int)"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param variable-first nullable explicit type with description",
			src:        r3MatrixSource("\n/** @param $x ?Alias description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"?Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param variable-first bare explicit type without description",
			src:        r3MatrixSource("\n/** @param $x Alias */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param variable-first bare class-like with prose rejected",
			src:        r3MatrixSource("\n/** @param $x Alias value */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param variable-first prose only rejected",
			src:        r3MatrixSource("\n/** @param $x The value */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\The")},
			wantUsages: nil,
		},
		{
			name:       "var variable-first parenthesized union explicit type with description",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x (Alias|int) description */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing|int",
			wantRanges: []string{"(Alias|int)"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var variable-first bare explicit type without description",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x Alias */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var variable-first bare class-like with prose rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x Alias value */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var variable-first prose only rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x The value */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\The")},
			wantUsages: nil,
		},

		// 2. Quoted literals: union, generic, mid-arg, escaped quote, unterminated.
		{
			name:       "quoted literal union keeps known alias branch",
			src:        r3MatrixSource("\n/** @return Alias|'bar' */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias|'bar'"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "quoted literal generic argument keeps base alias",
			src:        r3MatrixSource("\n/** @return Alias<'bar'> */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias<'bar'>"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "quoted literal mid generic arg keeps earlier args",
			src:        r3MatrixSource("\n/** @return array<Alias, 'bar', string> */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "array<Vendor\\Thing>",
			wantRanges: []string{"array<Alias, 'bar', string>"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "quoted literal mid generic arg later args not resolved",
			src:        r3MatrixSource("\n/** @return array<int, 'bar', string> */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "array<int>",
			wantRanges: []string{"array<int, 'bar', string>"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "escaped quote balanced union keeps alias branch",
			src:        r3MatrixSource("\n/** @return Alias|'it\\'s' */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias|'it\\'s'"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "escaped quote unterminated rejects whole tag",
			src:        r3MatrixSource("\n/** @return Alias|'it\\'s */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "unterminated quoted literal rejects whole tag without alias leak",
			src:        r3MatrixSource("\n/** @return Alias|'unterminated */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 3. Callable: missing return, formal params, invalid $, and $this.
		{
			name:       "callable missing return type keeps span through paren",
			src:        r3MatrixSource("\n/** @return callable(Alias $cb): */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(Alias $cb)"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "callable missing return type with empty formal list",
			src:        r3MatrixSource("\n/** @return callable(): */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable()"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable top-level typed formal and return type",
			src:        r3MatrixSource("\n/** @return callable(Alias $cb): void */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(Alias $cb): void"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param callable untyped formal and alias return type",
			src:        r3MatrixSource("\n/** @param callable($cb): Alias $fn */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$fn=callable",
			wantRanges: []string{"callable($cb): Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param callable typed formal and return type",
			src:        r3MatrixSource("\n/** @param callable(Alias $cb): void $fn */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$fn=callable",
			wantRanges: []string{"callable(Alias $cb): void"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "callable nested invalid dollar rejects whole tag",
			src:        r3MatrixSource("\n/** @return callable(array<int, $data, Alias>): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable invalid return dollar rejects whole tag",
			src:        r3MatrixSource("\n/** @return callable(Alias $cb): $data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable bare formal this rejects whole tag",
			src:        r3MatrixSource("\n/** @return callable($this): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable typed formal this rejects whole tag",
			src:        r3MatrixSource("\n/** @return callable(int $this): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable variadic formal this rejects whole tag",
			src:        r3MatrixSource("\n/** @return callable(int ...$this): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "callable type this as formal type is valid",
			src:        r3MatrixSource("\n/** @return callable($this $cb): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable($this $cb): Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "callable nested type this in generic is valid",
			src:        r3MatrixSource("\n/** @return callable(array<int,$this>): Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(array<int,$this>): Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 4. Unclosed generics: valid tail, invalid tail, and $this leniency.
		{
			name:       "unclosed generic valid tail keeps lenient metadata with base span",
			src:        r3MatrixSource("\n/** @return Alias<int */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing<int>",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "unclosed generic invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @return Alias<int $data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "unclosed generic type this keeps lenient metadata with base span",
			src:        r3MatrixSource("\nclass C {\n\t/** @return Alias< $this */\n\tpublic function m() {}\n}\n"),
			symbol:     "App\\C::m",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing<App\\C>",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param variable-first unclosed generic type this keeps lenient metadata with base span",
			src:        r3MatrixSource("\nclass C {\n\t/** @param $x Alias< $this */\n\tpublic function m($x) {}\n}\n"),
			symbol:     "App\\C::m",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing<App\\C>",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 5. Compact/spaced &/... @param markers and extra formal rejection.
		{
			name:       "param compact by-ref marker",
			src:        r3MatrixSource("\n/** @param Alias&$ref */\nfunction f(&$ref) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$ref=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param compact variadic marker",
			src:        r3MatrixSource("\n/** @param Alias...$args */\nfunction f(...$args) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param spaced by-ref marker",
			src:        r3MatrixSource("\n/** @param Alias &$ref */\nfunction f(&$ref) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$ref=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param spaced separated by-ref marker",
			src:        r3MatrixSource("\n/** @param Alias & $ref */\nfunction f(&$ref) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$ref=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param spaced variadic marker",
			src:        r3MatrixSource("\n/** @param Alias ...$args */\nfunction f(...$args) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param spaced by-ref variadic marker",
			src:        r3MatrixSource("\n/** @param Alias &... $args */\nfunction f(...$args) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param ampersand between types remains intersection",
			src:        r3MatrixSource("\n/** @param Alias&Other $x */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing&App\\Other",
			wantRanges: []string{"Alias&Other"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param type-this intersection valid",
			src:        r3MatrixSource("\nclass C {\n\t/** @param int&$this $x */\n\tpublic function m($x) {}\n}\n"),
			symbol:     "App\\C::m",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=int&App\\C",
			wantRanges: []string{"int&$this"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param extra formal type-first rejected",
			src:        r3MatrixSource("\n/** @param Alias $x $y */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param extra formal marker-variable rejected",
			src:        r3MatrixSource("\n/** @param Alias $x ...$y */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param extra formal variable-first rejected",
			src:        r3MatrixSource("\n/** @param $x Alias $y */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 6. Tag-wide invalid dollar tails across tags and variants.
		{
			name:       "return invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @return Alias&$data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias&$data $x */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @property Alias&$data $x */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "template bound invalid dollar tail rejects bound everywhere",
			src:        r3MatrixSource("\n/** @template T of Alias&$data */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "extends invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @extends Alias&$data */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "implements invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\ninterface I {}\n/** @implements Alias&$data */\nclass C implements I {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "phpstan var invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\nclass C {\n\t/** @phpstan-var Alias&$data $x */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property-read invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @property-read Alias&$data $x */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "psalm template bound invalid dollar tail rejects bound everywhere",
			src:        r3MatrixSource("\n/** @psalm-template T of Alias&$data */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "phpstan extends invalid dollar tail rejects whole tag",
			src:        r3MatrixSource("\n/** @phpstan-extends Alias&$data */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "template bound valid accepted across consumers",
			src:        r3MatrixSource("\n/** @template T of Alias */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T=Alias",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "extends valid accepted across consumers",
			src:        r3MatrixSource("\n/** @extends Alias */\nclass C {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "implements valid accepted across consumers",
			src:        r3MatrixSource("\ninterface I {}\n/** @implements Alias */\nclass C implements I {}\n"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 7. @param/@var/@property single-formal rules and $this never formal.
		{
			name:       "param single formal accepted",
			src:        r3MatrixSource("\n/** @param Alias $x */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var single formal accepted",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property single formal accepted",
			src:        r3MatrixSource("\n/** @property Alias $x */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property variable-first single formal accepted",
			src:        r3MatrixSource("\n/** @property $x Alias */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param this never formal rejected",
			src:        r3MatrixSource("\n/** @param Alias $this */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param variable-first this never formal rejected",
			src:        r3MatrixSource("\n/** @param $this (Alias) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var this never formal type-first rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $this */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var this never formal variable-first rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $this Alias */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property this never formal type-first rejected",
			src:        r3MatrixSource("\n/** @property Alias $this */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property this never formal variable-first rejected",
			src:        r3MatrixSource("\n/** @property $this Alias */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var extra formal rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x $y */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property extra formal rejected",
			src:        r3MatrixSource("\n/** @property Alias $x $y */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "var variable-first extra formal rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x Alias $y */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "phpstan var extra formal rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @phpstan-var Alias $x $y */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "property-read this never formal rejected",
			src:        r3MatrixSource("\n/** @property-read Alias $this */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 8. Type-first @return $data reject vs @return $this accept.
		{
			name:       "return bare variable name rejected",
			src:        r3MatrixSource("\n/** @return $data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\data")},
			wantUsages: nil,
		},
		{
			name:       "return variable name with alias branch rejected without alias leak",
			src:        r3MatrixSource("\n/** @return $data|Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return alias with variable name tail rejected without alias leak",
			src:        r3MatrixSource("\n/** @return Alias|$data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return this accepted as self class type",
			src:        r3MatrixSource("\nclass C {\n\t/** @return $this */\n\tpublic function fluent() {}\n}\n"),
			symbol:     "App\\C::fluent",
			field:      r3MetaReturnType,
			wantMeta:   "App\\C",
			wantRanges: []string{"$this"},
			edits:      []r3MatrixEdit{r3NoEdit("App\\C")},
			wantUsages: nil,
		},

		// 9. Quoted shape keys, callable defaults, and quoted $/name-token opacity.
		{
			name: "quoted union literal content is opaque to edit and usage projection",
			src: r3MatrixSource(
				"\n/** @return Alias|'QuotedKey' */\nfunction f() {}\n",
				"use Vendor\\Thing as QuotedKey;",
			),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias|'QuotedKey'"},
			edits: []r3MatrixEdit{
				r3AliasEdit(),
				r3NoEdit("App\\QuotedKey"),
			},
			wantUsages: r3AliasUsage(),
		},
		{
			name: "quoted shape key containing brace balances and stays opaque",
			src: r3MatrixSource(
				"\n/** @return array{'QuotedKey}': Alias} */\nfunction f() {}\n",
				"use Vendor\\Thing as QuotedKey;",
			),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: []string{"array{'QuotedKey}': Alias}"},
			edits: []r3MatrixEdit{
				r3AliasEdit(),
				r3NoEdit("App\\QuotedKey"),
			},
			wantUsages: r3AliasUsage(),
		},
		{
			name: "callable default double-quoted string balances and stays opaque",
			src: r3MatrixSource(
				"\n/** @return callable(string $s = \"QuotedDollar)$data\"): Alias */\nfunction f() {}\n",
				"use Vendor\\Thing as QuotedDollar;",
			),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{`callable(string $s = "QuotedDollar)$data"): Alias`},
			edits: []r3MatrixEdit{
				r3AliasEdit(),
				r3NoEdit("App\\QuotedDollar"),
			},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "callable default single-quoted dollar content accepted",
			src:        r3MatrixSource("\n/** @return callable(Alias $cb = '$data'): void */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(Alias $cb = '$data'): void"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param shape quoted dollar key accepted without variable leak",
			src:        r3MatrixSource("\nclass C {\n\t/** @param $x array{'$key': Alias} */\n\tpublic function m($x) {}\n}\n"),
			symbol:     "App\\C::m",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: []string{"array{'$key': Alias}"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 10. Missing-return callable forms: an outer @param formal is bound
		// with the callable type and the span stops after ')'; the same
		// shape in @return position is an invalid variable return type
		// (§4.2, I2, I3).
		{
			name:       "param missing-return callable binds outer formal",
			src:        r3MatrixSource("\n/** @param callable(): $fn */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$fn=callable",
			wantRanges: []string{"callable()"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param missing-return callable outer formal with description",
			src:        r3MatrixSource("\n/** @param callable(): $cb description */\nfunction f($cb) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$cb=callable",
			wantRanges: []string{"callable()"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param missing-return callable with inner and outer formal",
			src:        r3MatrixSource("\n/** @param callable($cb): $fn */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$fn=callable",
			wantRanges: []string{"callable($cb)"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param missing-return callable typed alias formal with outer formal",
			src:        r3MatrixSource("\n/** @param callable(Alias $cb): $fn */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$fn=callable",
			wantRanges: []string{"callable(Alias $cb)"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "return missing-return callable with variable return rejected",
			src:        r3MatrixSource("\n/** @return callable(): $data */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\data"), r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return and param missing-return callables in one block",
			src:        r3MatrixSource("\n/**\n * @return callable():\n * @param callable(): $fn\n */\nfunction f($fn) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable()", "callable()"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 11. Legacy parenthesized bare class-like types are explicit type
		// prefixes, while parenthesized prose stays rejected (§4.9, I5).
		{
			name:       "param variable-first parenthesized bare class-like type",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x (Foo) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=App\\Foo",
			wantRanges: []string{"(Foo)"},
			edits:      []r3MatrixEdit{{old: "App\\Foo", new: "App\\Bar", wantSpans: []string{"Foo"}, wantTexts: []string{"Bar"}}},
			wantUsages: nil,
		},
		{
			name:       "param variable-first parenthesized bare class-like type with description",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x (Foo) description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=App\\Foo",
			wantRanges: []string{"(Foo)"},
			edits:      []r3MatrixEdit{{old: "App\\Foo", new: "App\\Bar", wantSpans: []string{"Foo"}, wantTexts: []string{"Bar"}}},
			wantUsages: nil,
		},
		{
			name:       "param variable-first parenthesized alias type with description",
			src:        r3MatrixSource("\n/** @param $x (Alias) description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"(Alias)"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var variable-first parenthesized bare class-like type",
			src:        r3MatrixSource("\nclass Foo {}\nclass C {\n\t/** @var $x (Foo) */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "App\\Foo",
			wantRanges: []string{"(Foo)"},
			edits:      []r3MatrixEdit{{old: "App\\Foo", new: "App\\Bar", wantSpans: []string{"Foo"}, wantTexts: []string{"Bar"}}},
			wantUsages: nil,
		},
		{
			name:       "param variable-first parenthesized prose optional rejected",
			src:        r3MatrixSource("\n/** @param $x (optional) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first parenthesized prose see docs rejected",
			src:        r3MatrixSource("\n/** @param $x (see docs) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\see")},
			wantUsages: nil,
		},

		// 12. Quoted literal union branches: the literal contributes no type
		// and the known branches around it are all preserved regardless of
		// branch order (§4.1, I4).
		{
			name:       "return quoted literal middle union keeps both known branches",
			src:        r3MatrixSource("\n/** @return Alias|'bar'|Vendor\\Other */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing|App\\Vendor\\Other",
			wantRanges: []string{"Alias|'bar'|Vendor\\Other"},
			edits: []r3MatrixEdit{
				r3AliasEdit(),
				{old: "Vendor\\Other", new: "Vendor\\Next", wantSpans: []string{"Vendor\\Other"}, wantTexts: []string{"Vendor\\Next"}},
			},
			wantUsages: []r3MatrixUsage{
				{name: "Vendor\\Thing", span: "Alias"},
				{name: "Vendor\\Other", span: "Vendor\\Other"},
			},
		},
		{
			name:       "return quoted literal leading union keeps known branch",
			src:        r3MatrixSource("\n/** @return 'bar'|Alias */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"'bar'|Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param quoted literal middle union keeps known branches",
			src:        r3MatrixSource("\n/** @param int|'bar'|Alias $x */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=int|Vendor\\Thing",
			wantRanges: []string{"int|'bar'|Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param quoted literal leading union keeps known branches",
			src:        r3MatrixSource("\n/** @param 'bar'|int|Alias $x */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=int|Vendor\\Thing",
			wantRanges: []string{"'bar'|int|Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 13. Dangling type operators reject the whole tag across all
		// consumers (§4.6, I4).
		{
			name:       "return dangling ampersand rejected",
			src:        r3MatrixSource("\n/** @return int& */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return dangling pipe rejected",
			src:        r3MatrixSource("\n/** @return int| */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return dangling comma rejected",
			src:        r3MatrixSource("\n/** @return int, */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return dangling pipe after alias rejected without alias leak",
			src:        r3MatrixSource("\n/** @return Alias| */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return dangling ampersand after alias rejected without alias leak",
			src:        r3MatrixSource("\n/** @return Alias& */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "return dangling comma after alias rejected without alias leak",
			src:        r3MatrixSource("\n/** @return Alias, */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param dangling pipe before formal rejected",
			src:        r3MatrixSource("\n/** @param int| $x */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 14. Missing formal @param rejected consistently as a shape error
		// (§2.2, I1).
		{
			name:       "param missing formal builtin type rejected",
			src:        r3MatrixSource("\n/** @param int */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param missing formal alias type rejected",
			src:        r3MatrixSource("\n/** @param Alias */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 15. Trailing description punctuation after a single formal is not
		// an extra formal: the tag stays accepted with the formal's type,
		// range, edit, and usage across @param/@var/@property.
		{
			name:       "param trailing comma after fully qualified formal accepted",
			src:        r3MatrixSource("\n/** @param \\Phalcon\\Config $firebaseConfig, */\nfunction f($firebaseConfig) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$firebaseConfig=Phalcon\\Config",
			wantRanges: []string{"\\Phalcon\\Config"},
			edits: []r3MatrixEdit{{
				old:       "Phalcon\\Config",
				new:       "Phalcon\\Renamed",
				wantSpans: []string{"\\Phalcon\\Config"},
				wantTexts: []string{"\\Phalcon\\Renamed"},
			}},
			wantUsages: []r3MatrixUsage{{name: "Phalcon\\Config", span: "\\Phalcon\\Config"}},
		},
		{
			name:       "param trailing comma before description accepted",
			src:        r3MatrixSource("\n/** @param Alias $x, description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param trailing period after formal accepted",
			src:        r3MatrixSource("\n/** @param Alias $x. */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var trailing comma after formal accepted",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x, */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property trailing comma after formal accepted",
			src:        r3MatrixSource("\n/** @property Alias $x, */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},

		// 16. Class constant type syntax is consistent at top level, inside
		// generics, and inside shapes; malformed generic/callable shapes reject.
		{
			name:       "return generic class constant wildcard accepted",
			src:        r3MatrixSource("\n/** @return array<LogLevel::*> */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "array<Vendor\\LogLevel>",
			wantRanges: []string{"array<LogLevel::*>"},
			edits: []r3MatrixEdit{{
				old:       "Vendor\\LogLevel",
				new:       "Vendor\\Level2",
				wantSpans: []string{"LogLevel"},
				wantTexts: []string{"Level2"},
			}},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return shape class constant wildcard accepted",
			src:        r3MatrixSource("\n/** @return array{type: LogLevel::*} */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: []string{"array{type: LogLevel::*}"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\type"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return top-level class constant wildcard accepted",
			src:        r3MatrixSource("\n/** @return LogLevel::* */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::*"},
			edits: []r3MatrixEdit{{
				old:       "Vendor\\LogLevel",
				new:       "Vendor\\Level2",
				wantSpans: []string{"LogLevel"},
				wantTexts: []string{"Level2"},
			}},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return generic class constant named accepted",
			src:        r3MatrixSource("\n/** @return array<LogLevel::CONST> */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "array<Vendor\\LogLevel>",
			wantRanges: []string{"array<LogLevel::CONST>"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return malformed generic leading comma rejected",
			src:        r3MatrixSource("\n/** @return Foo<, */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo")},
			wantUsages: nil,
		},
		{
			name:       "return callable empty default rejected",
			src:        r3MatrixSource("\n/** @return callable($x =) */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\callable")},
			wantUsages: nil,
		},

		// 17. Unnamed callable variadic parameters are accepted, including
		// grouped return types; the signature range runs through the return type.
		{
			name:       "return callable unnamed variadic accepted",
			src:        r3MatrixSource("\n/** @return callable(mixed...): void */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(mixed...): void"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name: "return callable unnamed variadic with grouped generator return accepted",
			src: r3MatrixSource(
				"\n/**\n * @template TUnpack\n * @template TUnpackKey\n * @return callable(mixed...): (TUnpack|Generator<TUnpackKey, TUnpack>)\n */\nfunction f() {}\n",
				"use Vendor\\Generator;",
			),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(mixed...): (TUnpack|Generator<TUnpackKey, TUnpack>)"},
			edits: []r3MatrixEdit{{
				old:       "Vendor\\Generator",
				new:       "Vendor\\Emitter",
				wantSpans: []string{"Generator"},
				wantTexts: []string{"Emitter"},
			}},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\Generator", span: "Generator"}},
		},

		// 18. Malformed backslash-only or trailing-backslash type names reject
		// across metadata, ranges, edits, and usages.
		{
			name:       "return bare backslash rejected",
			src:        r3MatrixSource("\n/** @return \\ */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo")},
			wantUsages: nil,
		},
		{
			name:       "return trailing backslash name rejected",
			src:        r3MatrixSource("\n/** @return Foo\\ */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("Foo\\")},
			wantUsages: nil,
		},

		// 19. Valid description text after a formal is accepted even when the
		// description begins with punctuation that is not a valid type tail;
		// a real extra formal is still rejected.
		{
			name:       "param description after formal starts with angle bracket html",
			src:        r3MatrixSource("\n/** @param string $locale <p>description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\p")},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with ampersand symbol reference",
			src:        r3MatrixSource("\n/** @param resource $stream &fs.file.pointer; */\nfunction f($stream) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$stream=resource",
			wantRanges: []string{"resource"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\fs")},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with pipe word optional",
			src:        r3MatrixSource("\n/** @param array $propertyIds | optional */\nfunction f($propertyIds) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$propertyIds=array",
			wantRanges: []string{"array"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with question mark",
			src:        r3MatrixSource("\n/** @param string $locale ?optional description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with greater than",
			src:        r3MatrixSource("\n/** @param string $locale >optional description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with closing square bracket",
			src:        r3MatrixSource("\n/** @param string $locale ]optional description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param description after formal starts with closing brace",
			src:        r3MatrixSource("\n/** @param string $locale }optional description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param alias type with angle bracket description keeps edit and usage",
			src:        r3MatrixSource("\n/** @param Alias $locale <p>description */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param alias type with ampersand description keeps edit and usage",
			src:        r3MatrixSource("\n/** @param Alias $stream &fs.file.pointer; */\nfunction f($stream) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$stream=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param alias type with pipe description keeps edit and usage",
			src:        r3MatrixSource("\n/** @param Alias $propertyIds | optional */\nfunction f($propertyIds) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$propertyIds=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "return description after type starts with question mark",
			src:        r3MatrixSource("\n/** @return Alias ? optional */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "return description after type starts with greater than",
			src:        r3MatrixSource("\n/** @return Alias > optional */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "return description after type starts with closing square bracket",
			src:        r3MatrixSource("\n/** @return Alias ] optional */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "return description after type starts with closing brace",
			src:        r3MatrixSource("\n/** @return Alias } optional */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var description after formal starts with angle bracket html",
			src:        r3MatrixSource("\nclass C {\n\t/** @var string $x <p>description */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\p")},
			wantUsages: nil,
		},
		{
			name:       "var description after formal starts with ampersand symbol reference",
			src:        r3MatrixSource("\nclass C {\n\t/** @var resource $stream &fs.file.pointer; */\n\tpublic $stream;\n}\n"),
			symbol:     "App\\C::$stream",
			field:      r3MetaDeclaredType,
			wantMeta:   "resource",
			wantRanges: []string{"resource"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\fs")},
			wantUsages: nil,
		},
		{
			name:       "var description after formal starts with pipe word optional",
			src:        r3MatrixSource("\nclass C {\n\t/** @var array $propertyIds | optional */\n\tpublic $propertyIds;\n}\n"),
			symbol:     "App\\C::$propertyIds",
			field:      r3MetaDeclaredType,
			wantMeta:   "array",
			wantRanges: []string{"array"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "var description after formal starts with question mark",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x ? optional */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var description after formal starts with greater than",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x > optional */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var description after formal starts with closing square bracket",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x ] optional */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "var description after formal starts with closing brace",
			src:        r3MatrixSource("\nclass C {\n\t/** @var Alias $x } optional */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property description after formal starts with angle bracket html",
			src:        r3MatrixSource("\n/** @property string $x <p>description */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "string",
			wantRanges: []string{"string"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\p")},
			wantUsages: nil,
		},
		{
			name:       "property description after formal starts with ampersand symbol reference",
			src:        r3MatrixSource("\n/** @property resource $stream &fs.file.pointer; */\nclass C {\n\tpublic $stream;\n}\n"),
			symbol:     "App\\C::$stream",
			field:      r3MetaDeclaredType,
			wantMeta:   "resource",
			wantRanges: []string{"resource"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\fs")},
			wantUsages: nil,
		},
		{
			name:       "property description after formal starts with pipe word optional",
			src:        r3MatrixSource("\n/** @property array $propertyIds | optional */\nclass C {\n\tpublic $propertyIds;\n}\n"),
			symbol:     "App\\C::$propertyIds",
			field:      r3MetaDeclaredType,
			wantMeta:   "array",
			wantRanges: []string{"array"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "property description after formal starts with question mark",
			src:        r3MatrixSource("\n/** @property Alias $x ? optional */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property description after formal starts with greater than",
			src:        r3MatrixSource("\n/** @property Alias $x > optional */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property description after formal starts with closing square bracket",
			src:        r3MatrixSource("\n/** @property Alias $x ] optional */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "property description after formal starts with closing brace",
			src:        r3MatrixSource("\n/** @property Alias $x } optional */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit()},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param extra formal variable after formal rejected",
			src:        r3MatrixSource("\n/** @param string $locale $y */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param extra formal after by-ref marker rejected despite description ampersand",
			src:        r3MatrixSource("\n/** @param Alias $locale & $y */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param extra formal after variadic marker rejected",
			src:        r3MatrixSource("\n/** @param Alias $locale ...$y */\nfunction f($locale) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$locale=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},

		// 20. Malformed class-constant syntax rejects the whole tag across
		// metadata, ranges, edits, and usages.
		{
			name:       "return malformed class constant bare separator rejected",
			src:        r3MatrixSource("\n/** @return LogLevel:: */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "param malformed class constant bare separator rejected",
			src:        r3MatrixSource("\n/** @param LogLevel:: $x */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "var malformed class constant bare separator rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var LogLevel:: $x */\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "property malformed class constant bare separator rejected",
			src:        r3MatrixSource("\n/** @property LogLevel:: $x */\nclass C {\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "template bound malformed class constant bare separator rejected",
			src:        r3MatrixSource("\n/** @template T of LogLevel:: */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "extends malformed class constant bare separator rejected",
			src:        r3MatrixSource("\n/** @extends LogLevel:: */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant numeric member rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::1 */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed chained class constant member rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::CONST::OTHER */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant member trailing backslash rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::CONST\\ */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant member leading backslash rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::\\Foo */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant triple colon rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::: */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant generic suffix rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::<int> */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return malformed class constant wildcard duplicate rejected",
			src:        r3MatrixSource("\n/** @return LogLevel::* * */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return callable malformed class constant return rejected",
			src:        r3MatrixSource("\n/** @return callable(): LogLevel:: */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "param malformed class constant formal suffix rejected",
			src:        r3MatrixSource("\n/** @param LogLevel $x:: */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},

		// 21. Double leading backslash type names reject across metadata,
		// ranges, edits, and usages.
		{
			name:       "return double leading backslash rejected",
			src:        r3MatrixSource("\n/** @return \\\\LogLevel */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "param double leading backslash rejected",
			src:        r3MatrixSource("\n/** @param \\\\LogLevel $x */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "var double leading backslash rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var \\\\LogLevel $x */\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "property double leading backslash rejected",
			src:        r3MatrixSource("\n/** @property \\\\LogLevel $x */\nclass C {\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "template bound double leading backslash rejected",
			src:        r3MatrixSource("\n/** @template T of \\\\LogLevel */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "extends double leading backslash rejected",
			src:        r3MatrixSource("\n/** @extends \\\\LogLevel */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "param variable-first double leading backslash rejected",
			src:        r3MatrixSource("\n/** @param $x \\\\LogLevel */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},
		{
			name:       "return generic argument double leading backslash rejected",
			src:        r3MatrixSource("\n/** @return array<\\\\LogLevel> */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      r3NoClassConstAliasEdits(),
			wantUsages: nil,
		},

		// 22. A single colon starts a trailing description after the formal
		// (or type in variable-first/return/var forms); malformed "::" tails
		// remain rejected (see row 20). A bare class-like word followed by a
		// trailing description is not an explicit type and rejects (I5).
		{
			name:       "param type-first single colon description accepted",
			src:        r3MatrixSource("\n/** @param int $contactTypes: integer ... */\nfunction f($contactTypes) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$contactTypes=int",
			wantRanges: []string{"int"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\integer")},
			wantUsages: nil,
		},
		{
			name:       "param type-first single colon description with alias type keeps edit and usage",
			src:        r3MatrixSource("\n/** @param Alias $x: description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Thing",
			wantRanges: []string{"Alias"},
			edits:      []r3MatrixEdit{r3AliasEdit(), r3NoEdit("App\\description")},
			wantUsages: r3AliasUsage(),
		},
		{
			name:       "param variable-first single colon description with boolean type accepted",
			src:        r3MatrixSource("\n/** @param $matchType Boolean : ... */\nfunction f($matchType) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$matchType=boolean",
			wantRanges: []string{"Boolean"},
			edits:      []r3MatrixEdit{r3NoAliasEdit()},
			wantUsages: nil,
		},
		{
			name:       "param variable-first single colon description with bare alias type rejected",
			src:        r3MatrixSource("\n/** @param $x Alias : description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first single colon description with bare class-like type rejected",
			src:        r3MatrixSource("\n/** @param $x Row : index */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Row"), r3NoEdit("App\\index")},
			wantUsages: nil,
		},
		{
			name:       "var variable-first single colon description with bare class-like type rejected",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x Row : description */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Row"), r3NoEdit("App\\description")},
			wantUsages: nil,
		},
		{
			name:       "return single colon description accepted",
			src:        r3MatrixSource("\n/** @return int: description */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "int",
			wantRanges: []string{"int"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},
		{
			name:       "var type-first single colon description accepted",
			src:        r3MatrixSource("\nclass C {\n\t/** @var int $x: description */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "int",
			wantRanges: []string{"int"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first single colon description accepted",
			src:        r3MatrixSource("\n/** @param $x int: description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=int",
			wantRanges: []string{"int"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},

		// 23. Variable-first explicit class-constant type expressions are
		// explicit types and keep the full suffix range with class-token
		// edits and usages.
		{
			name:       "param variable-first class constant type with description accepted",
			src:        r3MatrixSource("\n/** @param $x LogLevel::CONST description */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param variable-first fully qualified class constant wildcard with description accepted",
			src:        r3MatrixSource("\n/** @param $x \\Vendor\\LogLevel::* description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\LogLevel",
			wantRanges: []string{"\\Vendor\\LogLevel::*"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"\\Vendor\\LogLevel"}, wantTexts: []string{"\\Vendor\\Level2"}},
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "\\Vendor\\LogLevel"}},
		},
		{
			name:       "var variable-first class constant type with description accepted",
			src:        r3MatrixSource("\nclass C {\n\t/** @var $x LogLevel::CONST description */\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},

		// 24. A single colon description attached directly after a valid
		// class-constant type (no space) starts a description: the tag stays
		// accepted with the full range through ::CONST/::* and the colon
		// description excluded from the type range.
		{
			name:       "return class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @return LogLevel::CONST: description */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return class constant wildcard with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @return LogLevel::*: description */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::*"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param variable-first class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @param $x LogLevel::CONST: description */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param type-first class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST $x: description */\nfunction f($x) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "var type-first class constant with attached single colon description accepted",
			src:        r3MatrixSource("\nclass C {\n\t/** @var LogLevel::CONST $x: description */\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "property type-first class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @property LogLevel::CONST $x: description */\nclass C {\n\tpublic $x;\n}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "template bound class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @template T of LogLevel::CONST: description */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateParams,
			wantMeta:   "T=LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "extends class constant with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @extends LogLevel::CONST: description */\nclass C {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\C",
			field:      r3MetaTemplateArgs,
			wantMeta:   "Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "return callable class constant return with attached single colon description accepted",
			src:        r3MatrixSource("\n/** @return callable(): LogLevel::CONST: description */\nfunction f() {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "callable",
			wantRanges: []string{"callable(): LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\description"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},

		// 25. Callable signatures with an empty comma slot or repeated commas
		// reject the whole tag across metadata, ranges, edits, and usages.
		{
			name:       "return callable leading comma in formal list rejected",
			src:        r3MatrixSource("\n/** @return callable(,) */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\callable")},
			wantUsages: nil,
		},
		{
			name:       "return callable repeated comma between formals rejected",
			src:        r3MatrixSource("\n/** @return callable(int,,string): void */\nfunction f() {}\n"),
			symbol:     "App\\f",
			field:      r3MetaReturnType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\callable"), r3NoEdit("App\\int"), r3NoEdit("App\\string")},
			wantUsages: nil,
		},

		// 26. Variable-first bare implicit class-like types followed by any
		// trailing description reject across all consumers (I5), while a bare
		// entire value and explicit variable-first type forms stay accepted.
		{
			name:       "param variable-first bare class-like followed by parenthesized description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo (optional) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first bare class-like followed by bracket description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo [optional] */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first bare class-like followed by brace description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo {optional} */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first bare class-like followed by angle description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo <optional> */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first bare class-like followed by contiguous parenthesized description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo(optional) */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "var variable-first bare class-like followed by parenthesized description rejected",
			src:        r3MatrixSource("\nclass Foo {}\nclass C {\n\t/** @var $x Foo (optional) */\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "property variable-first bare class-like followed by parenthesized description rejected",
			src:        r3MatrixSource("\nclass Foo {}\n/** @property $x Foo (optional) */\nclass C {\n\tpublic $x;\n}\n"),
			symbol:     "App\\C::$x",
			field:      r3MetaDeclaredType,
			wantMeta:   "",
			wantRanges: nil,
			edits:      []r3MatrixEdit{r3NoEdit("App\\Foo"), r3NoEdit("App\\optional")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first bare class-like entire value accepted",
			src:        r3MatrixSource("\nclass Foo {}\n/** @param $x Foo */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=App\\Foo",
			wantRanges: []string{"Foo"},
			edits: []r3MatrixEdit{{
				old: "App\\Foo", new: "App\\Bar", wantSpans: []string{"Foo"}, wantTexts: []string{"Bar"},
			}},
			wantUsages: nil,
		},
		{
			name:       "param variable-first fully qualified class with description accepted",
			src:        r3MatrixSource("\n/** @param $x \\Vendor\\Foo description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=Vendor\\Foo",
			wantRanges: []string{"\\Vendor\\Foo"},
			edits: []r3MatrixEdit{{
				old: "Vendor\\Foo", new: "Vendor\\Bar", wantSpans: []string{"\\Vendor\\Foo"}, wantTexts: []string{"\\Vendor\\Bar"},
			}},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\Foo", span: "\\Vendor\\Foo"}},
		},
		{
			name:       "param variable-first union class-likes with description accepted",
			src:        r3MatrixSource("\nclass Foo {}\nclass Bar {}\n/** @param $x Foo|Bar description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=App\\Foo|App\\Bar",
			wantRanges: []string{"Foo|Bar"},
			edits: []r3MatrixEdit{
				{old: "App\\Foo", new: "App\\Baz", wantSpans: []string{"Foo"}, wantTexts: []string{"Baz"}},
				{old: "App\\Bar", new: "App\\Baz", wantSpans: []string{"Bar"}, wantTexts: []string{"Baz"}},
			},
			wantUsages: nil,
		},
		{
			name:       "param variable-first generic class-likes with description accepted",
			src:        r3MatrixSource("\nclass Foo {}\nclass Bar {}\n/** @param $x Foo<Bar> description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=App\\Foo<App\\Bar>",
			wantRanges: []string{"Foo<Bar>"},
			edits: []r3MatrixEdit{
				{old: "App\\Foo", new: "App\\Baz", wantSpans: []string{"Foo"}, wantTexts: []string{"Baz"}},
				{old: "App\\Bar", new: "App\\Baz", wantSpans: []string{"Bar"}, wantTexts: []string{"Baz"}},
			},
			wantUsages: nil,
		},
		{
			name:       "param variable-first builtin with description accepted",
			src:        r3MatrixSource("\n/** @param $x int description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=int",
			wantRanges: []string{"int"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},
		{
			name:       "param variable-first builtin generic with description accepted",
			src:        r3MatrixSource("\n/** @param $x array<int> description */\nfunction f($x) {}\n"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$x=array<int>",
			wantRanges: []string{"array<int>"},
			edits:      []r3MatrixEdit{r3NoAliasEdit(), r3NoEdit("App\\description")},
			wantUsages: nil,
		},

		// 27. Compact class-constant variadic markers bind the formal and keep
		// the type range through ::CONST/::*, while malformed dots reject the
		// whole tag across all consumers.
		{
			name:       "param compact named class constant variadic accepted",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST...$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\args"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param compact wildcard class constant variadic accepted",
			src:        r3MatrixSource("\n/** @param LogLevel::*...$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::*"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\args"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param compact by-ref variadic class constant accepted",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST&...$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\args"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param spaced variadic class constant accepted",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST ...$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=Vendor\\LogLevel",
			wantRanges: []string{"LogLevel::CONST"},
			edits: []r3MatrixEdit{
				{old: "Vendor\\LogLevel", new: "Vendor\\Level2", wantSpans: []string{"LogLevel"}, wantTexts: []string{"Level2"}},
				r3NoEdit("App\\CONST"),
				r3NoEdit("App\\args"),
			},
			wantUsages: []r3MatrixUsage{{name: "Vendor\\LogLevel", span: "LogLevel"}},
		},
		{
			name:       "param class constant two-dot variadic rejected",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST..$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=",
			wantRanges: nil,
			edits:      append(r3NoClassConstAliasEdits(), r3NoEdit("App\\CONST"), r3NoEdit("App\\args")),
			wantUsages: nil,
		},
		{
			name:       "param class constant one-dot variadic rejected",
			src:        r3MatrixSource("\n/** @param LogLevel::CONST.$args */\nfunction f(...$args) {}\n", "use Vendor\\LogLevel;"),
			symbol:     "App\\f",
			field:      r3MetaParamTypes,
			wantMeta:   "$args=",
			wantRanges: nil,
			edits:      append(r3NoClassConstAliasEdits(), r3NoEdit("App\\CONST"), r3NoEdit("App\\args")),
			wantUsages: nil,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			syms := r3ExtractSymbols(t, tc.src)
			if got := r3MatrixMetadataValue(t, syms, tc.symbol, tc.field); got != tc.wantMeta {
				t.Errorf("%s metadata = %q, want %q", tc.symbol, got, tc.wantMeta)
			}

			gotRanges := r3TypeRangeTexts(src)
			if !r3SameStrings(gotRanges, tc.wantRanges) {
				t.Errorf("FindPhpDocTypeRanges = %q, want %q", gotRanges, tc.wantRanges)
			}

			for _, ep := range tc.edits {
				edits := FindPhpDocEditsForSymbol(src, ep.old, ep.new)
				gotSpans := make([]string, len(edits))
				gotTexts := make([]string, len(edits))
				for i, edit := range edits {
					gotTexts[i] = edit.Text
					if edit.Start >= 0 && edit.End <= len(src) && edit.Start <= edit.End {
						gotSpans[i] = string(src[edit.Start:edit.End])
					}
				}
				if !r3SameStrings(gotSpans, ep.wantSpans) || !r3SameStrings(gotTexts, ep.wantTexts) {
					t.Errorf("FindPhpDocEditsForSymbol(%q -> %q) = spans %q texts %q, want spans %q texts %q", ep.old, ep.new, gotSpans, gotTexts, ep.wantSpans, ep.wantTexts)
				}
			}

			doc, err := Parse(context.Background(), src, "r3_cross_consumer_matrix.php")
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			defer doc.Tree.Close()
			usages := ExtractPhpDocUsageSymbols(doc)
			gotUsages := make([]r3MatrixUsage, len(usages))
			for i, usage := range usages {
				span := ""
				if usage.Range.StartByte <= usage.Range.EndByte && int(usage.Range.EndByte) <= len(src) {
					span = string(src[usage.Range.StartByte:usage.Range.EndByte])
				}
				gotUsages[i] = r3MatrixUsage{name: usage.Name, span: span}
			}
			if !r3SameMatrixUsages(gotUsages, tc.wantUsages) {
				t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", gotUsages, tc.wantUsages)
			}
		})
	}
}

const r3MatrixPrelude = "<?php\nnamespace App;\nuse Vendor\\Thing as Alias;\n"

func r3MatrixSource(body string, extraUses ...string) string {
	var b strings.Builder
	b.Grow(len(r3MatrixPrelude) + len(body) + 64)
	b.WriteString(r3MatrixPrelude)
	for _, use := range extraUses {
		b.WriteString(use)
		b.WriteByte('\n')
	}
	b.WriteString(body)
	return b.String()
}

type r3MetaField int

const (
	r3MetaParamTypes r3MetaField = iota
	r3MetaReturnType
	r3MetaDeclaredType
	r3MetaTemplateParams
	r3MetaTemplateArgs
)

type r3MatrixEdit struct {
	old       string
	new       string
	wantSpans []string
	wantTexts []string
}

type r3MatrixUsage struct {
	name string
	span string
}

type r3MatrixCase struct {
	name       string
	src        string
	symbol     string
	field      r3MetaField
	wantMeta   string
	wantRanges []string
	edits      []r3MatrixEdit
	wantUsages []r3MatrixUsage
}

func r3AliasEdit() r3MatrixEdit {
	return r3MatrixEdit{
		old:       "App\\Alias",
		new:       "App\\Zed",
		wantSpans: []string{"Alias"},
		wantTexts: []string{"Zed"},
	}
}

func r3NoAliasEdit() r3MatrixEdit {
	return r3MatrixEdit{old: "App\\Alias", new: "App\\Zed"}
}

func r3NoEdit(old string) r3MatrixEdit {
	return r3MatrixEdit{old: old, new: "App\\Zed"}
}

func r3NoClassConstAliasEdits() []r3MatrixEdit {
	return []r3MatrixEdit{
		{old: "Vendor\\LogLevel", new: "Vendor\\Level2"},
		{old: "App\\LogLevel", new: "App\\Level2"},
	}
}

func r3AliasUsage() []r3MatrixUsage {
	return []r3MatrixUsage{{name: "Vendor\\Thing", span: "Alias"}}
}

func r3MatrixMetadataValue(t *testing.T, syms map[string]Symbol, symbol string, field r3MetaField) string {
	t.Helper()
	sym, ok := syms[symbol]
	if !ok {
		t.Fatalf("symbol %q not found", symbol)
	}
	switch field {
	case r3MetaParamTypes:
		return sym.ParamTypes
	case r3MetaReturnType:
		return sym.ReturnType.String()
	case r3MetaDeclaredType:
		return sym.DeclaredType.String()
	case r3MetaTemplateParams:
		return sym.TemplateParams.String()
	case r3MetaTemplateArgs:
		return sym.TemplateArgs
	default:
		t.Fatalf("unknown metadata field %d", field)
		return ""
	}
}

func r3SameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func r3SameMatrixUsages(got, want []r3MatrixUsage) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
