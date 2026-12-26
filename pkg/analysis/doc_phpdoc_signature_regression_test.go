package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Regression tests for WS-5 (DOC-1 .. DOC-12) plus the range/kind contract
// helpers used by WS-10 (FindPhpDocEditsForMemberKind) and WS-12
// (FindPhpDocTypeRanges).

// docExtractSymbols parses src and returns extracted symbols keyed by name.
func docExtractSymbols(t *testing.T, src string) map[string]Symbol {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "doc_regression.php")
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

// docApplyEdits applies PHPDoc edits to src after sorting them by offset and
// validating that they do not overlap or fall outside src.
func docApplyEdits(t *testing.T, src []byte, edits []PhpDocEdit) string {
	t.Helper()
	sorted := make([]PhpDocEdit, len(edits))
	copy(sorted, edits)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	out := make([]byte, 0, len(src))
	prev := 0
	for i, e := range sorted {
		if e.Start < prev || e.End < e.Start || e.End > len(src) {
			t.Fatalf("edit #%d has invalid or overlapping range: %#v (prev end %d)", i, e, prev)
		}
		out = append(out, src[prev:e.Start]...)
		out = append(out, e.Text...)
		prev = e.End
	}
	out = append(out, src[prev:]...)
	return string(out)
}

func docSymbolField(t *testing.T, syms map[string]Symbol, name, field string) string {
	t.Helper()
	sym, ok := syms[name]
	if !ok {
		t.Fatalf("symbol %q not found", name)
	}
	switch field {
	case "return":
		return sym.ReturnType.String()
	case "declared":
		return sym.DeclaredType.String()
	case "params":
		return sym.ParamTypes
	}
	t.Fatalf("unknown symbol field %q", field)
	return ""
}

// DOC-1: a @template description must not become part of the template name or
// bound, including when the description text contains "of" or "as".
func TestDOC1TemplateDescriptionsDoNotAlterNamesOrBounds(t *testing.T) {
	cases := []struct {
		comment string
		want    string
	}{
		{"/** @template T The type of item */", "T"},
		{"/** @template T The item as described */", "T"},
		{"/** @template T as Foo the item of thing */", "T=Foo"},
		{"/** @template T of Foo The type of item */", "T=Foo"},
		{"/** @template T of Foo value as array */", "T=Foo"},
	}
	for _, tc := range cases {
		if got := ExtractTemplateParams(tc.comment).String(); got != tc.want {
			t.Errorf("ExtractTemplateParams(%q) = %q, want %q", tc.comment, got, tc.want)
		}
	}
}

// DOC-2: member PHPDoc edits must distinguish property references from method
// references. The isProperty flag selects the member kind.
func TestDOC2FindPhpDocEditsForMemberKindSeparatesPropertyAndMethod(t *testing.T) {
	src := []byte(`<?php
/**
 * @var Foo::$bar property reference
 * @var Foo::bar() method call
 * @var Foo::bar method reference
 * @var $this->bar property on this
 * @var $this->bar() method call on this
 * @var \Foo::$bar fq property
 * @var \Foo::bar() fq method
 * @var Other\Foo::$bar other class property
 * @var \Other\Foo::$bar fq other class property
 * @var Foo::$barExtra property prefix
 * @var $this->barExtra this prefix
 */
class C {}
`)

	propertyWant := `<?php
/**
 * @var Foo::$baz property reference
 * @var Foo::bar() method call
 * @var Foo::bar method reference
 * @var $this->baz property on this
 * @var $this->bar() method call on this
 * @var \Foo::$baz fq property
 * @var \Foo::bar() fq method
 * @var Other\Foo::$bar other class property
 * @var \Other\Foo::$bar fq other class property
 * @var Foo::$barExtra property prefix
 * @var $this->barExtra this prefix
 */
class C {}
`
	methodWant := `<?php
/**
 * @var Foo::$bar property reference
 * @var Foo::baz() method call
 * @var Foo::baz method reference
 * @var $this->bar property on this
 * @var $this->baz() method call on this
 * @var \Foo::$bar fq property
 * @var \Foo::baz() fq method
 * @var Other\Foo::$bar other class property
 * @var \Other\Foo::$bar fq other class property
 * @var Foo::$barExtra property prefix
 * @var $this->barExtra this prefix
 */
class C {}
`

	if got := docApplyEdits(t, src, FindPhpDocEditsForMemberKind(src, "Foo", "bar", "baz", true)); got != propertyWant {
		t.Errorf("isProperty=true edits produced:\n%s\nwant:\n%s", got, propertyWant)
	}
	if got := docApplyEdits(t, src, FindPhpDocEditsForMemberKind(src, "Foo", "bar", "baz", false)); got != methodWant {
		t.Errorf("isProperty=false edits produced:\n%s\nwant:\n%s", got, methodWant)
	}
}

// DOC-2: a fully qualified oldClass selects both the FQN and leading-backslash
// forms and never edits a longer qualified name that merely ends in oldClass.
func TestDOC2FindPhpDocEditsForMemberKindFullyQualifiedClass(t *testing.T) {
	src := []byte(`<?php
/**
 * @var App\Foo::$bar property
 * @var \App\Foo::$bar fq property
 * @var \App\Foo::bar() fq method
 * @var Other\App\Foo::$bar other property
 */
class C {}
`)

	propertyWant := `<?php
/**
 * @var App\Foo::$baz property
 * @var \App\Foo::$baz fq property
 * @var \App\Foo::bar() fq method
 * @var Other\App\Foo::$bar other property
 */
class C {}
`
	methodWant := `<?php
/**
 * @var App\Foo::$bar property
 * @var \App\Foo::$bar fq property
 * @var \App\Foo::baz() fq method
 * @var Other\App\Foo::$bar other property
 */
class C {}
`

	if got := docApplyEdits(t, src, FindPhpDocEditsForMemberKind(src, "App\\Foo", "bar", "baz", true)); got != propertyWant {
		t.Errorf("isProperty=true edits produced:\n%s\nwant:\n%s", got, propertyWant)
	}
	if got := docApplyEdits(t, src, FindPhpDocEditsForMemberKind(src, "App\\Foo", "bar", "baz", false)); got != methodWant {
		t.Errorf("isProperty=false edits produced:\n%s\nwant:\n%s", got, methodWant)
	}
}

// DOC-3: @return $this resolves to the declaring class.
func TestDOC3ReturnThisResolvesToDeclaringClass(t *testing.T) {
	src := `<?php
namespace App;

class Widget {
    /** @return $this */
    public function fluent() {}
}

class Other {
    /** @return $this */
    public function untyped() {}
}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\Widget::fluent", "return"); got != "App\\Widget" {
		t.Errorf("@return $this on App\\Widget::fluent = %q, want %q", got, "App\\Widget")
	}
	if got := docSymbolField(t, syms, "App\\Other::untyped", "return"); got != "App\\Other" {
		t.Errorf("@return $this on App\\Other::untyped = %q, want %q", got, "App\\Other")
	}
}

// DOC-3: @return $this enables a fluent member chain.
func TestDOC3ReturnThisEnablesFluentChain(t *testing.T) {
	src := varTypesPreamble + `
class Fluent {
    /** @return $this */
    public function next() {}
}

function docFluentChain() {
    $f = new Fluent();
    $f->next()->next();
}
`
	resolved, bare := resolveInferenceUsages(t, src, nil)
	want := []string{"App\\Fluent::next", "App\\Fluent::next"}
	if !reflect.DeepEqual(resolved, want) {
		t.Fatalf("resolved usages = %v, want %v", resolved, want)
	}
	if len(bare) != 0 {
		t.Fatalf("bare usages = %v, want none", bare)
	}
}

// DOC-4: @param-out and @param-later-invoked-callable are not @param tags and
// must never contribute a parameter type.
func TestDOC4ParamOutAndLaterInvokedCallableNotParsedAsParam(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @param-out $a string
 * @param-later-invoked-callable $cb
 */
function f($a, $cb) {}

/**
 * @psalm-param string $a
 * @phpstan-param string $cb
 */
function g($a, $cb) {}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\f", "params"); got != "$a=;$cb=" {
		t.Errorf("@param-out/@param-later-invoked-callable polluted params: got %q, want %q", got, "$a=;$cb=")
	}
	if got := docSymbolField(t, syms, "App\\g", "params"); got != "$a=string;$cb=string" {
		t.Errorf("valid @psalm-param/@phpstan-param lost: got %q, want %q", got, "$a=string;$cb=string")
	}
}

// DOC-5: variadic and by-ref @param names retain their types.
func TestDOC5VariadicAndByRefParamNamesRetainTypes(t *testing.T) {
	src := `<?php
namespace App;

use Foo\Bar;

/**
 * @param string ...$args
 */
function documentedVariadic(...$args) {}

/**
 * @param Bar &$ref
 */
function documentedByRef(&$ref) {}

function undocumentedVariadic(...$args) {}
function undocumentedByRef(&$ref) {}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\documentedVariadic", "params"); got != "$args=string" {
		t.Errorf("variadic @param = %q, want %q", got, "$args=string")
	}
	if got := docSymbolField(t, syms, "App\\documentedByRef", "params"); got != "$ref=Foo\\Bar" {
		t.Errorf("by-ref @param = %q, want %q", got, "$ref=Foo\\Bar")
	}
	if got := docSymbolField(t, syms, "App\\undocumentedVariadic", "params"); got != "$args=" {
		t.Errorf("undocumented variadic params = %q, want %q", got, "$args=")
	}
	if got := docSymbolField(t, syms, "App\\undocumentedByRef", "params"); got != "$ref=" {
		t.Errorf("undocumented by-ref params = %q, want %q", got, "$ref=")
	}
}

// DOC-6: a promoted constructor property falls back to the constructor's
// @param type when it has no native hint; a native hint still wins.
func TestDOC6PromotedConstructorPropertyReceivesParamFallback(t *testing.T) {
	src := `<?php
namespace App;

use Foo\Baz;

class C {
    /**
     * @param Baz $p
     * @param string $s
     */
    public function __construct(public $p, public $s, public $u) {}
}

class D {
    /** @param Baz $q */
    public function __construct(public int $q) {}
}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\C::$p", "declared"); got != "Foo\\Baz" {
		t.Errorf("promoted property App\\C::$p declared = %q, want %q", got, "Foo\\Baz")
	}
	if got := docSymbolField(t, syms, "App\\C::$s", "declared"); got != "string" {
		t.Errorf("promoted property App\\C::$s declared = %q, want %q", got, "string")
	}
	if got := docSymbolField(t, syms, "App\\C::$u", "declared"); got != "" {
		t.Errorf("undocumented promoted property App\\C::$u declared = %q, want unknown", got)
	}
	if got := docSymbolField(t, syms, "App\\C::__construct", "params"); got != "$p=Foo\\Baz;$s=string;$u=" {
		t.Errorf("constructor params = %q, want %q", got, "$p=Foo\\Baz;$s=string;$u=")
	}
	if got := docSymbolField(t, syms, "App\\D::$q", "declared"); got != "int" {
		t.Errorf("natively typed promoted property App\\D::$q declared = %q, want %q", got, "int")
	}
}

// DOC-7: class-level @property supplies the type of a declared property with
// no native hint; a native hint still wins and the doc does not leak to other
// classes.
func TestDOC7ClassLevelPropertyDocFallback(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @property \Vendor\Magic $magic
 * @property \Vendor\Magic $typed
 */
class C {
    public $magic;
    public int $typed;
}

class D {
    public $magic;
    public $other;
}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\C::$magic", "declared"); got != "Vendor\\Magic" {
		t.Errorf("class-level @property fallback App\\C::$magic = %q, want %q", got, "Vendor\\Magic")
	}
	if got := docSymbolField(t, syms, "App\\C::$typed", "declared"); got != "int" {
		t.Errorf("native hint must win for App\\C::$typed, got %q, want %q", got, "int")
	}
	if got := docSymbolField(t, syms, "App\\D::$magic", "declared"); got != "" {
		t.Errorf("class-level @property leaked to same-named App\\D::$magic = %q, want unknown", got)
	}
	if got := docSymbolField(t, syms, "App\\D::$other", "declared"); got != "" {
		t.Errorf("class-level @property leaked to App\\D::$other = %q, want unknown", got)
	}
}

// DOC-8: __construct always returns its enclosing class; a PHPDoc @return must
// not override it.
func TestDOC8ConstructReturnNotOverriddenByPhpDoc(t *testing.T) {
	src := `<?php
namespace App;

class C {
    /** @return void */
    public function __construct() {}
}

class D {
    public function __construct() {}
}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\C::__construct", "return"); got != "App\\C" {
		t.Errorf("@return void on App\\C::__construct = %q, want %q", got, "App\\C")
	}
	if got := docSymbolField(t, syms, "App\\D::__construct", "return"); got != "App\\D" {
		t.Errorf("implicit return of App\\D::__construct = %q, want %q", got, "App\\D")
	}
}

// DOC-9: one @var that names a variable applies only to that property, not to
// every property in the same declaration.
func TestDOC9VarWithoutNameAppliesToSingleProperty(t *testing.T) {
	src := `<?php
namespace App;

use Foo\Bar;

class C {
    /** @var Bar $a */
    public $a, $b;
}

class D {
    /** @var Bar */
    public $c, $d;
}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\C::$a", "declared"); got != "Foo\\Bar" {
		t.Errorf("App\\C::$a declared = %q, want %q", got, "Foo\\Bar")
	}
	if got := docSymbolField(t, syms, "App\\C::$b", "declared"); got != "" {
		t.Errorf("@var naming $a must not type App\\C::$b, got %q", got)
	}
	// An @var without a variable name still applies to the whole declaration.
	if got := docSymbolField(t, syms, "App\\D::$c", "declared"); got != "Foo\\Bar" {
		t.Errorf("App\\D::$c declared = %q, want %q", got, "Foo\\Bar")
	}
	if got := docSymbolField(t, syms, "App\\D::$d", "declared"); got != "Foo\\Bar" {
		t.Errorf("App\\D::$d declared = %q, want %q", got, "Foo\\Bar")
	}
}

// DOC-10: @param descriptions are not types, and a callable signature type is
// kept while preserving the parameter name.
func TestDOC10ParamGrammarGaps(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @param $x The value
 */
function described($x) {}

/**
 * @param callable(int):string $cb
 */
function callbacky($cb) {}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\described", "params"); got != "$x=" {
		t.Errorf("@param $x description must not become a type: got %q, want %q", got, "$x=")
	}
	if got := docSymbolField(t, syms, "App\\callbacky", "params"); got != "$cb=callable" {
		t.Errorf("@param callable(int):string must keep the callable type: got %q, want %q", got, "$cb=callable")
	}
}

// DOC-11: same-line tags and duplicates are parsed deterministically.
func TestDOC11SameLineAndDuplicateTags(t *testing.T) {
	if got := ExtractTemplateParams("/** @template T @template U */").String(); got != "T;U" {
		t.Errorf("same-line templates = %q, want %q", got, "T;U")
	}
	if got := ExtractTemplateParams("/** @template T @template T of Foo */").String(); got != "T=Foo" {
		t.Errorf("same-line duplicate template = %q, want %q", got, "T=Foo")
	}
	ns := &NamespaceInfo{Namespace: "App"}
	if got := ExtractTemplateArgs("/** @template T @extends Base<T> */", ns, "App\\Child"); got != "App\\Base<T>" {
		t.Errorf("same-line @template/@extends = %q, want %q", got, "App\\Base<T>")
	}

	src := `<?php
namespace App;

/** @param int $a @param string $b @return bool */
function f($a, $b) {}
`
	syms := docExtractSymbols(t, src)
	if got := docSymbolField(t, syms, "App\\f", "params"); got != "$a=int;$b=string" {
		t.Errorf("same-line params = %q, want %q", got, "$a=int;$b=string")
	}
	if got := docSymbolField(t, syms, "App\\f", "return"); got != "bool" {
		t.Errorf("same-line @return = %q, want %q", got, "bool")
	}
}

// DOC-12: an empty /**/ docblock must not extend the next docblock scan over
// intervening source code.
func TestDOC12EmptyDocBlockDoesNotEditCode(t *testing.T) {
	src := []byte(`<?php
/**/
class C {
    public function f() {
        return $this->bar;
    }
}
/** @var Foo::$bar */
`)

	memberEdits := FindPhpDocEditsForMember(src, "Foo", "bar", "baz")
	if got := docApplyEdits(t, src, memberEdits); got != `<?php
/**/
class C {
    public function f() {
        return $this->bar;
    }
}
/** @var Foo::$baz */
` {
		t.Errorf("FindPhpDocEditsForMember with empty /**/ produced:\n%s", got)
	}

	kindEdits := FindPhpDocEditsForMemberKind(src, "Foo", "bar", "baz", true)
	if got := docApplyEdits(t, src, kindEdits); got != `<?php
/**/
class C {
    public function f() {
        return $this->bar;
    }
}
/** @var Foo::$baz */
` {
		t.Errorf("FindPhpDocEditsForMemberKind with empty /**/ produced:\n%s", got)
	}

	symbolSrc := []byte(`<?php
namespace App;
/**/
class C {
    public function api(): \App\Foo {}
}
/** @var \App\Foo $x */
`)
	symbolEdits := FindPhpDocEditsForSymbol(symbolSrc, "App\\Foo", "App\\Bar")
	if got := docApplyEdits(t, symbolSrc, symbolEdits); got != `<?php
namespace App;
/**/
class C {
    public function api(): \App\Foo {}
}
/** @var \App\Bar $x */
` {
		t.Errorf("FindPhpDocEditsForSymbol with empty /**/ produced:\n%s", got)
	}
}

// Legacy PHPDoc edit scanning must continue to rewrite type tokens that are
// the whole value of a @template tag (the bare form without an "of"/"as"
// bound), while preserving the tag and template-name syntax. Each token must
// be edited exactly once with no overlapping edits.
func TestDOCLegacyPhpDocEditsForSymbolRewriteTypeTokenTemplates(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @template \App\Foo
 * @phpstan-template \App\Foo
 * @psalm-template \App\Foo
 * @template T of \App\Foo
 */
class C {}
`)
	want := `<?php
namespace App;

/**
 * @template \App2\Foo
 * @phpstan-template \App2\Foo
 * @psalm-template \App2\Foo
 * @template T of \App2\Foo
 */
class C {}
`

	edits := FindPhpDocEditsForSymbol(src, "App\\Foo", "App2\\Foo")
	if len(edits) != 4 {
		t.Fatalf("expected exactly one edit per template type token (4), got %d: %+v", len(edits), edits)
	}
	for i, e := range edits {
		if e.Start < 0 || e.End <= e.Start || e.End > len(src) {
			t.Fatalf("edit #%d invalid range: %#v", i, e)
		}
		if got := string(src[e.Start:e.End]); got != `\App\Foo` {
			t.Errorf("edit #%d covers %q, want %q", i, got, `\App\Foo`)
		}
		if e.Text != `\App2\Foo` {
			t.Errorf("edit #%d text = %q, want %q", i, e.Text, `\App2\Foo`)
		}
	}
	if got := docApplyEdits(t, src, edits); got != want {
		t.Errorf("FindPhpDocEditsForSymbol produced:\n%s\nwant:\n%s", got, want)
	}
}

// Legacy PHPDoc edit scanning must handle template type tokens in the same
// docblock as ordinary @param/@return/@var type tags, yielding one clean edit
// per occurrence.
func TestDOCLegacyPhpDocEditsMixedTemplateAndValueTags(t *testing.T) {
	src := []byte(`<?php
namespace App;

/**
 * @template \App\Foo
 * @phpstan-template \App\Foo
 * @psalm-template \App\Foo
 * @param Foo $arg
 * @return Foo
 * @var Foo $stored
 */
class C {}
`)
	want := `<?php
namespace App;

/**
 * @template \App\Bar
 * @phpstan-template \App\Bar
 * @psalm-template \App\Bar
 * @param Bar $arg
 * @return Bar
 * @var Bar $stored
 */
class C {}
`

	edits := FindPhpDocEditsForSymbol(src, "App\\Foo", "App\\Bar")
	if len(edits) != 6 {
		t.Fatalf("expected exactly one edit per type token (6), got %d: %+v", len(edits), edits)
	}
	if got := docApplyEdits(t, src, edits); got != want {
		t.Errorf("FindPhpDocEditsForSymbol produced:\n%s\nwant:\n%s", got, want)
	}
}

// Range helper: FindPhpDocTypeRanges returns the exact type-expression spans of
// supported tags, excluding tag names, variable names, and descriptions, in
// source order and without overlaps.
func TestDOCFindPhpDocTypeRanges(t *testing.T) {
	src := []byte(`<?php
/**
 * @template T of \Vendor\Base The type of item
 * @param \Vendor\Param $p parameter description
 * @var array<int, \Vendor\Item> $items trailing description
 * @return \Vendor\One|\Vendor\Two union description
 * @property \Vendor\Magic $m
 * @extends \Vendor\Parent<int>
 * @implements \Vendor\Iface
 * @template U
 */
class C {}
`)
	want := []string{
		`\Vendor\Base`,
		`\Vendor\Param`,
		`array<int, \Vendor\Item>`,
		`\Vendor\One|\Vendor\Two`,
		`\Vendor\Magic`,
		`\Vendor\Parent<int>`,
		`\Vendor\Iface`,
	}

	ranges := FindPhpDocTypeRanges(src)
	if len(ranges) != len(want) {
		var got []string
		for _, r := range ranges {
			if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
				t.Fatalf("invalid range %#v in %v", r, ranges)
			}
			got = append(got, string(src[r.Start:r.End]))
		}
		t.Fatalf("FindPhpDocTypeRanges returned %d ranges %q, want %d %q", len(ranges), got, len(want), want)
	}
	prevEnd := 0
	for i, r := range ranges {
		if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
			t.Fatalf("range #%d invalid: %#v", i, r)
		}
		if i > 0 && r.Start < prevEnd {
			t.Fatalf("range #%d %#v overlaps previous end %d", i, r, prevEnd)
		}
		prevEnd = r.End
		if got := string(src[r.Start:r.End]); got != want[i] {
			t.Errorf("range #%d = %q, want %q", i, got, want[i])
		}
		if strings.ContainsRune(string(src[r.Start:r.End]), '$') {
			t.Errorf("range #%d = %q must exclude variable names", i, src[r.Start:r.End])
		}
	}
}

// Range helper boundaries: single-line docblocks, nullable and union types,
// non-docblock comments, content without PHPDoc, and an empty /**/ block before
// real code.
func TestDOCFindPhpDocTypeRangesBoundaries(t *testing.T) {
	src := []byte(`<?php
/** @return ?\Vendor\Maybe */
/**/
class C {
    /** @return \Vendor\Real */
    public function f() {}
}
/* @return \Vendor\NotADoc */
// @return \Vendor\AlsoNotADoc
`)
	want := []string{`?\Vendor\Maybe`, `\Vendor\Real`}
	ranges := FindPhpDocTypeRanges(src)
	if len(ranges) != len(want) {
		var got []string
		for _, r := range ranges {
			got = append(got, string(src[r.Start:r.End]))
		}
		t.Fatalf("FindPhpDocTypeRanges = %q, want %q", got, want)
	}
	for i, r := range ranges {
		if got := string(src[r.Start:r.End]); got != want[i] {
			t.Errorf("range #%d = %q, want %q", i, got, want[i])
		}
	}

	if got := FindPhpDocTypeRanges([]byte("<?php\nclass C {}\n")); len(got) != 0 {
		t.Errorf("content without PHPDoc returned %v, want none", got)
	}
	if got := FindPhpDocTypeRanges([]byte("<?php\n/** no type tags */\nclass C {}\n")); len(got) != 0 {
		t.Errorf("docblock without type tags returned %v, want none", got)
	}
}
