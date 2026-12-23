package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func testSymbol(name string, kind analysis.SymbolKind, parent string, line int) analysis.Symbol {
	return analysis.Symbol{
		Name:       name,
		Kind:       kind,
		ParentName: parent,
		FilePath:   "/test.php",
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: line, Column: 0},
			EndPoint:   analysis.Point{Row: line, Column: 5},
		},
	}
}

func TestAncestorGraphAndMemberLookup(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	child := testSymbol("App\\Child", analysis.SymbolKindClass, "App\\Parent", 1)
	child.Interfaces = []string{"App\\Iface"}
	symbols := []analysis.Symbol{
		testSymbol("App\\Grand", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Parent", analysis.SymbolKindClass, "App\\Grand", 1),
		child,
		testSymbol("App\\Iface", analysis.SymbolKindInterface, "", 3),
		testSymbol("App\\Trait", analysis.SymbolKindTrait, "", 4),
		{Name: "App\\Child", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\Trait", FilePath: "/test.php"},
		{Name: "App\\Parent::inherited", Kind: analysis.SymbolKindMethod, ParentName: "App\\Parent", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("App\\FromParent")},
		{Name: "App\\Iface::contract", Kind: analysis.SymbolKindMethod, ParentName: "App\\Iface", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("string")},
		{Name: "App\\Trait::shared", Kind: analysis.SymbolKindMethod, ParentName: "App\\Trait", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("int")},
		{Name: "App\\Child::Own", Kind: analysis.SymbolKindMethod, ParentName: "App\\Child", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("float")},
		{Name: "App\\Child::$prop", Kind: analysis.SymbolKindProperty, ParentName: "App\\Child", FilePath: "/test.php", DeclaredType: analysis.ParseCanonicalType("App\\PropType")},
		{Name: "App\\Parent::$inheritedProp", Kind: analysis.SymbolKindProperty, ParentName: "App\\Parent", FilePath: "/test.php", DeclaredType: analysis.ParseCanonicalType("int")},
		{Name: "App\\helper", Kind: analysis.SymbolKindFunction, FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("App\\HelperReturn")},
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	ancestors, err := storage.FindAncestors("App\\Child")
	if err != nil {
		t.Fatalf("FindAncestors failed: %v", err)
	}
	wantAncestors := map[string]bool{"App\\Child": true, "App\\Trait": true, "App\\Parent": true, "App\\Grand": true, "App\\Iface": true}
	for _, name := range ancestors {
		if !wantAncestors[name] {
			t.Fatalf("unexpected ancestor %q", name)
		}
		delete(wantAncestors, name)
	}
	if len(wantAncestors) != 0 {
		t.Fatalf("missing ancestors: %v", wantAncestors)
	}

	descendants, err := storage.FindDescendants("App\\Grand")
	if err != nil {
		t.Fatalf("FindDescendants failed: %v", err)
	}
	wantDescendants := map[string]bool{"App\\Grand": true, "App\\Parent": true, "App\\Child": true}
	for _, name := range descendants {
		delete(wantDescendants, name)
	}
	if len(wantDescendants) != 0 {
		t.Fatalf("missing descendants: %v", wantDescendants)
	}

	tests := []struct {
		name   string
		lookup func() (string, bool, error)
		want   string
		wantOK bool
	}{
		{"own method is case-insensitive", func() (string, bool, error) { return storage.MethodReturnType("app\\child", "own") }, "float", true},
		{"inherited from parent", func() (string, bool, error) { return storage.MethodReturnType("App\\Child", "inherited") }, "App\\FromParent", true},
		{"inherited from interface", func() (string, bool, error) { return storage.MethodReturnType("App\\Child", "contract") }, "string", true},
		{"inherited from trait", func() (string, bool, error) { return storage.MethodReturnType("App\\Child", "shared") }, "int", true},
		{"missing method", func() (string, bool, error) { return storage.MethodReturnType("App\\Child", "nope") }, "", false},
		{"own property", func() (string, bool, error) { return storage.PropertyType("App\\Child", "prop") }, "App\\PropType", true},
		{"inherited property", func() (string, bool, error) { return storage.PropertyType("App\\Child", "inheritedProp") }, "int", true},
		{"property is case-sensitive", func() (string, bool, error) { return storage.PropertyType("App\\Child", "Prop") }, "", false},
		{"function is case-insensitive", func() (string, bool, error) { return storage.FunctionReturnType("app\\HELPER") }, "App\\HelperReturn", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := tt.lookup()
			if err != nil {
				t.Fatalf("lookup error: %v", err)
			}
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("lookup = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}

	has, err := storage.HasMethod("App\\Child", "INHERITED")
	if err != nil || !has {
		t.Fatalf("HasMethod = %v, %v; want true, nil", has, err)
	}
	has, err = storage.HasProperty("App\\Child", "inheritedprop")
	if err != nil || has {
		t.Fatalf("HasProperty must be case-sensitive: got %v, %v", has, err)
	}
}

func TestLookupDegradesToUnresolvedOnClosedStorage(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	lookup := NewLookup(storage)
	if err := storage.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// The analysis contract has no error channel, so a storage failure must
	// degrade to unresolved instead of panicking or reporting a bogus hit.
	if _, ok := lookup.MethodReturnType("App\\A", "m"); ok {
		t.Fatal("MethodReturnType must degrade to unresolved")
	}
	if lookup.HasMethod("App\\A", "m") {
		t.Fatal("HasMethod must degrade to unresolved")
	}
	if _, ok := lookup.Ancestors("App\\A"); ok {
		t.Fatal("Ancestors must degrade to unresolved")
	}
	if _, _, ok := lookup.MethodOwner("App\\A", "m"); ok {
		t.Fatal("MethodOwner must degrade to unresolved")
	}
	if params := lookup.TemplateParamsOf("App\\A"); params != nil {
		t.Fatalf("TemplateParamsOf must degrade to unresolved, got %+v", params)
	}
}

func TestAncestorCycleTerminates(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "cycle.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\A", analysis.SymbolKindClass, "App\\B", 0),
		testSymbol("App\\B", analysis.SymbolKindClass, "App\\A", 1),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	ancestors, err := storage.FindAncestors("App\\A")
	if err != nil {
		t.Fatalf("FindAncestors on a cycle failed: %v", err)
	}
	if len(ancestors) != 2 {
		t.Fatalf("cycle ancestors = %v, want exactly A and B", ancestors)
	}
}

func TestAncestorDepthCap(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "depth.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	const chain = maxGraphDepth + 10
	symbols := make([]analysis.Symbol, 0, chain)
	for i := 0; i < chain; i++ {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("App\\C%d", i-1)
		}
		symbols = append(symbols, testSymbol(fmt.Sprintf("App\\C%d", i), analysis.SymbolKindClass, parent, i))
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	ancestors, err := storage.FindAncestors(fmt.Sprintf("App\\C%d", chain-1))
	if err != nil {
		t.Fatalf("FindAncestors failed: %v", err)
	}
	if len(ancestors) > maxGraphDepth+1 {
		t.Fatalf("depth cap not enforced: got %d ancestors", len(ancestors))
	}
}

func TestReplaceFileUsages(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "usages.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	usage := func(name string, line int) analysis.Symbol {
		return analysis.Symbol{
			Name:     name,
			Kind:     analysis.SymbolKindUsage,
			FilePath: "/a.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: line, Column: 1},
				EndPoint:   analysis.Point{Row: line, Column: 4},
			},
		}
	}

	if err := storage.IndexSymbols([]analysis.Symbol{usage("Old", 0)}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	// Failure injection: a read-only database makes the delete fail and must
	// leave the previous rows untouched.
	if _, err := storage.db.Exec("PRAGMA query_only = ON"); err != nil {
		t.Fatalf("failed to set query_only: %v", err)
	}
	if err := storage.ReplaceFileUsages("/a.php", []analysis.Symbol{usage("New", 1)}); err == nil {
		t.Fatalf("expected ReplaceFileUsages to fail on a read-only database")
	}
	if _, err := storage.db.Exec("PRAGMA query_only = OFF"); err != nil {
		t.Fatalf("failed to reset query_only: %v", err)
	}

	survived, err := storage.FindUsagesByFile("/a.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	if len(survived) != 1 || survived[0].SymbolName != "Old" {
		t.Fatalf("old usages did not survive a failed replace: %v", survived)
	}

	if err := storage.ReplaceFileUsages("/a.php", []analysis.Symbol{usage("New", 1)}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}
	replaced, err := storage.FindUsagesByFile("/a.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	if len(replaced) != 1 || replaced[0].SymbolName != "New" {
		t.Fatalf("usages were not replaced: %v", replaced)
	}
}
