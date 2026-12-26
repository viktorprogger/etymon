package analysis

import (
	"context"
	"strings"
	"testing"
)

func fr1ExtractedUsageAtCall(t *testing.T, src string, call string) []string {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "fr1.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols: %v", err)
	}
	offset := strings.Index(src, call)
	if offset < 0 {
		t.Fatalf("call %q not found", call)
	}
	var names []string
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && int(symbol.Range.StartByte) >= offset {
			names = append(names, symbol.Name)
		}
	}
	return names
}

func TestFR1RelativeQualifiedFunctionUsageUsesEnclosingNamespace(t *testing.T) {
	src := `<?php
namespace Other;
function run(): void { App\helper(); }
`
	got := fr1ExtractedUsageAtCall(t, src, `App\helper`)
	want := []string{"Other\\App\\helper"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("relative-qualified function usages = %v, want %v", got, want)
	}
}

func TestFR1RelativeQualifiedAliasWinsOverNamespacePrefix(t *testing.T) {
	src := `<?php
namespace Other;
use Vendor\App as App;
function run(): void { App\helper(); }
`
	got := fr1ExtractedUsageAtCall(t, src, `App\helper`)
	want := []string{"Vendor\\App\\helper"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("aliased relative-qualified function usages = %v, want %v", got, want)
	}
}

func TestFR1LeadingBackslashFunctionUsageRemainsGlobal(t *testing.T) {
	src := `<?php
namespace Other;
function run(): void { \App\helper(); }
`
	got := fr1ExtractedUsageAtCall(t, src, `\App\helper`)
	want := []string{"App\\helper"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("fully-qualified function usages = %v, want %v", got, want)
	}
}

func TestFR1RelativeQualifiedUsageDependencyUsesCanonicalFQN(t *testing.T) {
	src := `<?php
namespace Other;
function run(): void { App\helper(); }
`
	deps := dependenciesFor(t, src)
	assertContainsDeps(t, deps, "Other\\App\\helper")
	for _, dep := range deps {
		if dep == "App\\helper" {
			t.Fatalf("relative-qualified call created unrelated global dependency %q; deps=%v", dep, deps)
		}
	}
}
