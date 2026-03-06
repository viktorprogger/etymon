package analysis

import (
	"context"
	"testing"
)

func TestExtractSymbolsTreeSitter_NestedNamespaces(t *testing.T) {
	src := []byte("<?php\n" +
		"namespace RealForce\\CRM\\Presentation\\ApiExternal\\v3 {\n" +
		"    namespace Property {\n" +
		"        class PropertyController {}\n" +
		"    }\n" +
		"}\n")

	doc, err := Parse(context.Background(), src, "/tmp/PropertyController.php")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("doc/tree is nil")
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols failed: %v", err)
	}

	var found bool
	for _, s := range symbols {
		if s.Kind != SymbolKindClass {
			continue
		}
		if s.Name == "RealForce\\CRM\\Presentation\\ApiExternal\\v3\\Property\\PropertyController" {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("expected class symbol name with nested namespace")
	}
}
