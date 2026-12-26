package store

import (
	"slices"
	"sort"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// TestMemberFamilyPropertyStaysOutOfInterfaceSiblings pins the property
// member-family contract: declaring the same property in two independent
// classes that only share an interface must not make them overrides of one
// another. Methods across the same interface intentionally remain a family,
// and properties inherited through a parent class remain a family.
func TestMemberFamilyPropertyStaysOutOfInterfaceSiblings(t *testing.T) {
	storage := newNavigationStorage(t)

	classA := testSymbol("App\\A", analysis.SymbolKindClass, "", 1)
	classA.Interfaces = []string{"App\\I"}
	classB := testSymbol("App\\B", analysis.SymbolKindClass, "", 2)
	classB.Interfaces = []string{"App\\I"}

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
		classA,
		classB,
		// Positive control: class inheritance keeps property overrides in one family.
		testSymbol("App\\P", analysis.SymbolKindClass, "", 3),
		testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 4),
		{Name: "App\\A::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\A", FilePath: "/a.php"},
		{Name: "App\\B::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\B", FilePath: "/b.php"},
		{Name: "App\\P::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\P", FilePath: "/p.php"},
		{Name: "App\\C::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\C", FilePath: "/c.php"},
		// Control: methods sharing an interface are intentionally one family.
		{Name: "App\\A::go", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/a.php"},
		{Name: "App\\B::go", Kind: analysis.SymbolKindMethod, ParentName: "App\\B", FilePath: "/b.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if err := storage.ReplaceFileUsages("/a.php", []analysis.Symbol{
		usageSymbol("App\\A::$value", 1, 8, 1, 14),
		usageSymbol("App\\A::go", 2, 8, 2, 10),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages(/a.php) failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/b.php", []analysis.Symbol{
		usageSymbol("App\\B::$value", 1, 8, 1, 14),
		usageSymbol("App\\B::go", 2, 8, 2, 10),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages(/b.php) failed: %v", err)
	}

	propertyFamily, err := storage.MemberFamily("App\\A", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\A, $value) failed: %v", err)
	}
	gotPropertyFamily := make([]string, 0, len(propertyFamily))
	for _, info := range propertyFamily {
		gotPropertyFamily = append(gotPropertyFamily, info.Name)
	}
	sort.Strings(gotPropertyFamily)
	wantPropertyFamily := []string{"App\\A::$value"}
	if !slices.Equal(gotPropertyFamily, wantPropertyFamily) {
		t.Fatalf("MemberFamily(App\\A, $value) = %v, want only %v; interface sibling B must not join the property family",
			gotPropertyFamily, wantPropertyFamily)
	}

	allRefs, err := storage.FindAllReferences("App\\A::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\A::$value) failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindAllReferences(App\\A::$value)", allRefs, "App\\A::$value")
	for _, ref := range allRefs {
		if ref.FilePath == "/b.php" || ref.SymbolName == "App\\B::$value" {
			t.Fatalf("FindAllReferences(App\\A::$value) leaked interface sibling B usage: %+v", ref)
		}
	}

	parentFamily, err := storage.MemberFamily("App\\C", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\C, $value) failed: %v", err)
	}
	gotParentFamily := make([]string, 0, len(parentFamily))
	for _, info := range parentFamily {
		gotParentFamily = append(gotParentFamily, info.Name)
	}
	sort.Strings(gotParentFamily)
	wantParentFamily := []string{"App\\C::$value", "App\\P::$value"}
	if !slices.Equal(gotParentFamily, wantParentFamily) {
		t.Fatalf("MemberFamily(App\\C, $value) = %v, want parent-class property family %v",
			gotParentFamily, wantParentFamily)
	}

	methodFamily, err := storage.MemberFamily("App\\A", "go")
	if err != nil {
		t.Fatalf("MemberFamily(App\\A, go) failed: %v", err)
	}
	gotMethodFamily := make([]string, 0, len(methodFamily))
	for _, info := range methodFamily {
		gotMethodFamily = append(gotMethodFamily, info.Name)
	}
	sort.Strings(gotMethodFamily)
	wantMethodFamily := []string{"App\\A::go", "App\\B::go"}
	if !slices.Equal(gotMethodFamily, wantMethodFamily) {
		t.Fatalf("MemberFamily(App\\A, go) = %v, want interface method family %v",
			gotMethodFamily, wantMethodFamily)
	}

	methodRefs, err := storage.FindAllReferences("App\\A::go")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\A::go) failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindAllReferences(App\\A::go)", methodRefs,
		"App\\A::go", "App\\B::go")
}

// TestPropertyReferencesClassCaseInsensitive pins member reference matching:
// the class segment is case-insensitive (PHP class names are), while the
// property member segment stays case-sensitive.
func TestPropertyReferencesClassCaseInsensitive(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\A", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Child", analysis.SymbolKindClass, "App\\A", 1),
		testSymbol("App\\Other", analysis.SymbolKindClass, "", 2),
		{Name: "App\\A::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\A", FilePath: "/a.php"},
		{Name: "App\\Child::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\Child", FilePath: "/child.php"},
		{Name: "App\\Other::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\Other", FilePath: "/other.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\A::$value", 0, 0, 0, 5),
		usageSymbol("\\App\\A::$value", 1, 0, 1, 6),
		usageSymbol("App\\Child::$value", 2, 0, 2, 5),
		usageSymbol("App\\Other::$value", 3, 0, 3, 5),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	for _, query := range []string{"App\\A::$value", "app\\a::$value", "\\app\\a::$value"} {
		refs, err := storage.FindReferences(query)
		if err != nil {
			t.Fatalf("FindReferences(%s) failed: %v", query, err)
		}
		assertNavigationUsageNames(t, "FindReferences("+query+")", refs,
			"App\\A::$value", "\\App\\A::$value")
	}

	for _, query := range []string{"app\\a::$VALUE", "App\\A::$Value"} {
		refs, err := storage.FindReferences(query)
		if err != nil {
			t.Fatalf("FindReferences(%s) failed: %v", query, err)
		}
		if len(refs) != 0 {
			t.Fatalf("FindReferences(%s) must not match case-different property: %+v", query, refs)
		}
	}

	for _, query := range []string{"App\\A::$value", "app\\a::$value", "\\app\\a::$value"} {
		refs, err := storage.FindAllReferences(query)
		if err != nil {
			t.Fatalf("FindAllReferences(%s) failed: %v", query, err)
		}
		assertNavigationUsageNames(t, "FindAllReferences("+query+")", refs,
			"App\\A::$value", "\\App\\A::$value", "App\\Child::$value")
	}

	for _, query := range []string{"app\\a::$VALUE", "App\\A::$Value"} {
		refs, err := storage.FindAllReferences(query)
		if err != nil {
			t.Fatalf("FindAllReferences(%s) failed: %v", query, err)
		}
		if len(refs) != 0 {
			t.Fatalf("FindAllReferences(%s) must not match case-different property: %+v", query, refs)
		}
	}
}
