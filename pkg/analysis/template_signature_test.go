package analysis

import (
	"context"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// A class constant access (Foo::class) has the type class-string<Foo>, not the
// plain class type.
func TestClassConstantAccessIsClassString(t *testing.T) {
	src := []byte(`<?php
namespace App;
class Payload {
    public const SOME_CONST = 1;
    public static function m(): void {}
}
class Runner {
    public static function m(): void {}
    public function fromSelf(): void {
        $c = self::class;
        $c::m();
    }
}
function run(Payload $p) {
    $c = Payload::class;
    $c::m();
    $e = $p::class;
    $e::m();
    $d = Payload::SOME_CONST;
    $d::m();
}
`)
	doc, err := Parse(context.Background(), src, "classstring.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, &fakeLookup{})
	gotResolved, _ := classifyUsages(resolved)

	counts := map[string]int{}
	for _, name := range gotResolved {
		counts[name]++
	}
	// Payload::class and $p::class are class-strings; a class constant keeps
	// the plain class type and must not resolve a static call.
	if counts["App\\Payload::m"] != 2 {
		t.Fatalf("Payload::m resolved %d times, want 2 (Payload::class and $p::class); resolved = %v", counts["App\\Payload::m"], gotResolved)
	}
	if counts["App\\Runner::m"] != 1 {
		t.Fatalf("Runner::m resolved %d times, want 1 (self::class); resolved = %v", counts["App\\Runner::m"], gotResolved)
	}
}

// When a declaration's PHPDoc type mentions one of its template parameters, it
// is the generic signature and must win over the native hint.
func TestSignatureTemplatePhpdocPrecedence(t *testing.T) {
	src := []byte(`<?php
namespace App;

interface Plain {
    /**
     * @template T of object
     * @param class-string<T> $c
     * @return T
     */
    public function plain(string $c): object;
}

interface Psalm {
    /**
     * @psalm-template T of object
     * @psalm-param class-string<T> $c
     * @return object Created object.
     * @psalm-return T
     */
    public function psalm(string $c): object;
}

interface Reversed {
    /**
     * @psalm-template T of object
     * @psalm-param class-string<T> $c
     * @param string $c
     * @psalm-return T
     */
    public function reversed(string $c): object;
}

interface NonGeneric {
    /** @return int */
    public function keep(): string;
    /** @param int $x */
    public function keepParam(string $x): void;
}
`)
	doc, err := Parse(context.Background(), src, "templatesig.php")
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

	tests := []struct {
		symbol string
		field  string
		want   string
	}{
		{symbol: "App\\Plain::plain", field: "return", want: "T"},
		{symbol: "App\\Plain::plain", field: "params", want: "$c=class-string<T>"},
		// The plain @return and the generic @psalm-return are unioned, so no
		// information is lost; T still resolves the chain.
		{symbol: "App\\Psalm::psalm", field: "return", want: "object|T"},
		{symbol: "App\\Psalm::psalm", field: "params", want: "$c=class-string<T>"},
		{symbol: "App\\Reversed::reversed", field: "return", want: "T"},
		{symbol: "App\\Reversed::reversed", field: "params", want: "$c=class-string<T>"},
		{symbol: "App\\NonGeneric::keep", field: "return", want: "string"},
		{symbol: "App\\NonGeneric::keepParam", field: "params", want: "$x=string"},
	}
	for _, tt := range tests {
		t.Run(tt.symbol+"_"+tt.field, func(t *testing.T) {
			sym, ok := byName[tt.symbol]
			if !ok {
				t.Fatalf("symbol %q not found", tt.symbol)
			}
			var got string
			switch tt.field {
			case "return":
				got = sym.ReturnType.String()
			case "params":
				got = sym.ParamTypes
			}
			if got != tt.want {
				t.Fatalf("%s %s = %q, want %q", tt.symbol, tt.field, got, tt.want)
			}
		})
	}
}

// The type of a class constant access: ::class yields class-string, a plain
// constant is unknown (never the declaring class), and an unresolvable scope
// stays unknown.
func TestClassConstantAccessExpressionTypes(t *testing.T) {
	src := []byte(`<?php
namespace App;
class Payload {
    public const SOME_CONST = 1;
}
function outside(): void {
    $a = self::class;
    $c = Payload::SOME_CONST;
    $d = Payload::class;
}
`)
	doc, err := Parse(context.Background(), src, "classconst.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	r, _ := resolveUsageTypes(doc, symbols, &fakeLookup{})

	var got []Type
	var walk func(*treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "class_constant_access_expression" {
			got = append(got, r.exprType(n))
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(doc.Tree.RootNode())

	want := []string{
		"", // self::class outside a class: unknown, never a fabricated class
		"", // Payload::SOME_CONST is a constant value, not a Payload instance
		"class-string<App\\Payload>",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d class constant expressions, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		if g := got[i].String(); g != w {
			t.Fatalf("class constant #%d = %q, want %q", i, g, w)
		}
	}
}

// A class-string is a string: indexing it yields a string character, not the
// class it names, so a member call on the result must stay unresolved.
func TestClassStringIsNotAnElementType(t *testing.T) {
	src := []byte(`<?php
namespace App;
class Payload { public function m(): void {} }
function run() {
    $c = Payload::class;
    $x = $c[0];
    $x->m();
}
`)
	doc, err := Parse(context.Background(), src, "classstringelem.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolved := ResolveUsageTypes(doc, symbols, &fakeLookup{})
	gotResolved, _ := classifyUsages(resolved)
	for _, name := range gotResolved {
		if name == "App\\Payload::m" {
			t.Fatalf("indexing a class-string produced the class type; resolved = %v", gotResolved)
		}
	}
}
