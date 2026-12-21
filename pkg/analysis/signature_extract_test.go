package analysis

import (
	"context"
	"testing"
)

func TestSignatureExtraction(t *testing.T) {
	src := []byte(`<?php
namespace App;

use Foo\Bar as B;

interface I {
    public function save(B $b): ?B;
}

trait T {
    private ?B $traitProp;

    /** @return B|int */
    public function helper(): void {}
}

class X extends Base implements I {
    private ?B $prop;

    /** @var B|int */
    public $docProp;

    public function __construct(private int $n, protected B $b, private int &$ref) {}

    /** @return B|int */
    public function m(int $a, B $b): ?B {
        return $b;
    }

    /** @return B */
    public function noHint() {}

    public function union(): B|int {}
}
`)

	doc, err := Parse(context.Background(), src, "signatures.php")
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
		{symbol: "App\\X::m", field: "return", want: "Foo\\Bar"},
		{symbol: "App\\X::__construct", field: "return", want: "App\\X"},
		{symbol: "App\\X::__construct", field: "params", want: "$n=int;$b=Foo\\Bar;$ref=int"},
		{symbol: "App\\X::$prop", field: "declared", want: "Foo\\Bar"},
		{symbol: "App\\X::$docProp", field: "declared", want: "Foo\\Bar|int"},
		{symbol: "App\\I::save", field: "return", want: "Foo\\Bar"},
		{symbol: "App\\T::$traitProp", field: "declared", want: "Foo\\Bar"},
		{symbol: "App\\T::helper", field: "return", want: "void"},
		{symbol: "App\\X::noHint", field: "return", want: "Foo\\Bar"},
		{symbol: "App\\X::union", field: "return", want: "Foo\\Bar|int"},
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
			case "declared":
				got = sym.DeclaredType.String()
			case "params":
				got = sym.ParamTypes
			}
			if got != tt.want {
				t.Fatalf("%s %s type = %q, want %q", tt.symbol, tt.field, got, tt.want)
			}
		})
	}
}
