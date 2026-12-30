package analysis

import (
	"context"
	"strings"
	"testing"
)

// A6: a by-reference promoted property must be extracted just like an ordinary
// promoted property. This is intentionally a behavioral red test for the
// current definition query.
func TestExtractPromotedByReferenceProperty(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Box {
    public function __construct(
        private array &$a,
        private string $label,
    ) {}
}
`)

	doc, err := Parse(context.Background(), src, "a6.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	var properties []*Symbol
	for i := range symbols {
		if symbols[i].Kind == SymbolKindProperty {
			properties = append(properties, &symbols[i])
		}
	}
	if len(properties) != 2 {
		t.Fatalf("property symbols = %d, want exactly 2 (by-ref $a and normal $label): %#v", len(properties), properties)
	}

	var byRef *Symbol
	for _, property := range properties {
		if property.Name == `App\Box::$a` {
			if byRef != nil {
				t.Fatalf("duplicate property symbol for App\\Box::$a")
			}
			byRef = property
		}
	}
	if byRef == nil {
		t.Fatal(`missing property symbol App\Box::$a`)
	}
	if got := byRef.DeclaredType.String(); got != "array" {
		t.Fatalf("App\\Box::$a declared type = %q, want %q", got, "array")
	}

	start, end := int(byRef.Range.StartByte), int(byRef.Range.EndByte)
	if start < 0 || end > len(src) || start >= end {
		t.Fatalf("App\\Box::$a has invalid range %+v", byRef.Range)
	}
	if got := string(src[start:end]); !strings.Contains(got, "$a") {
		t.Fatalf("App\\Box::$a range text = %q, want it to cover $a", got)
	}
}
