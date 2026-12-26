package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func TestFR2UntypedFunctionDeclarationProvesFunctionCallCandidate(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "fr2.db"))
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	defer storage.Close()

	declaration := analysis.Symbol{
		Name:     `App\helper`,
		Kind:     analysis.SymbolKindFunction,
		FilePath: "/declaration.php",
	}
	if err := storage.IndexSymbols([]analysis.Symbol{declaration}); err != nil {
		t.Fatalf("IndexSymbols: %v", err)
	}

	src := []byte(`<?php
namespace App;
function run(): void { namespace\helper(); }
`)
	doc, err := analysis.Parse(context.Background(), src, "caller.php")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols: %v", err)
	}

	check := func(t *testing.T, label string, lookup analysis.TypeLookup) {
		t.Helper()
		if _, ok := lookup.FunctionReturnType(`App\helper`); ok {
			t.Fatal(label + ": untyped declaration unexpectedly has a return type")
		}
		resolved := analysis.ResolveFunctionCallUsages(doc, symbols, lookup, analysis.CachedNamespaceInfo(doc))
		for _, symbol := range resolved {
			if symbol.Kind == analysis.SymbolKindUsage && symbol.Name == `App\helper` {
				return
			}
		}
		t.Fatalf("%s: resolved usages = %+v, want untyped App\\helper call", label, resolved)
	}

	check(t, "SQL lookup", NewLookup(storage))
	snapshot, err := NewSnapshotLookup(storage)
	if err != nil {
		t.Fatalf("NewSnapshotLookup: %v", err)
	}
	check(t, "snapshot lookup", snapshot)
}
