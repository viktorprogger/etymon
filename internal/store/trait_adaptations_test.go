package store

import (
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func traitAliasSymbol(class, trait, method, alias, visibility string, excluded bool) analysis.Symbol {
	return analysis.Symbol{
		Name:       class,
		Kind:       analysis.SymbolKindTraitAlias,
		ParentName: trait,
		MethodName: method,
		AliasName:  alias,
		Visibility: visibility,
		Excluded:   excluded,
		FilePath:   "/test.php",
	}
}

func TestTraitAdaptationsRoundTripAndClearFile(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "traits.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\A", analysis.SymbolKindTrait, "", 1),
		testSymbol("App\\B", analysis.SymbolKindTrait, "", 2),
		traitAliasSymbol("App\\C", "App\\A", "foo", "", "", false),
		traitAliasSymbol("App\\C", "App\\B", "foo", "", "", true),
		traitAliasSymbol("App\\C", "App\\B", "foo", "bar", "", false),
		traitAliasSymbol("App\\C", "App\\A", "baz", "", "private", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	rows, err := storage.TraitAdaptations("App\\C")
	if err != nil {
		t.Fatalf("TraitAdaptations failed: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("expected 4 adaptation rows, got %d: %+v", len(rows), rows)
	}
	found := false
	for _, row := range rows {
		if row.TraitName == "App\\B" && row.MethodName == "foo" && row.AliasName == "bar" {
			found = true
		}
	}
	if !found {
		t.Fatalf("alias row not round-tripped: %+v", rows)
	}

	if err := storage.ClearFile("/test.php"); err != nil {
		t.Fatalf("ClearFile failed: %v", err)
	}
	rows, err = storage.TraitAdaptations("App\\C")
	if err != nil {
		t.Fatalf("TraitAdaptations after clear failed: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("ClearFile left adaptation rows: %+v", rows)
	}
}

func TestTraitAliasLookup(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "alias.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\A", analysis.SymbolKindTrait, "", 1),
		testSymbol("App\\B", analysis.SymbolKindTrait, "", 2),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\A", FilePath: "/test.php"},
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\B", FilePath: "/test.php"},
		{Name: "App\\A::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("int")},
		{Name: "App\\B::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\B", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("string")},
		traitAliasSymbol("App\\C", "App\\B", "foo", "bar", "", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if typ, ok, err := storage.MethodReturnType("App\\C", "foo"); err != nil || !ok || typ != "int" {
		t.Fatalf("unadapted foo = (%q, %v, %v), want int", typ, ok, err)
	}
	if typ, ok, err := storage.MethodReturnType("App\\C", "bar"); err != nil || !ok || typ != "string" {
		t.Fatalf("alias bar = (%q, %v, %v), want string", typ, ok, err)
	}
	if typ, ok, err := storage.MethodReturnType("App\\C", "BAR"); err != nil || !ok || typ != "string" {
		t.Fatalf("alias lookup must be case-insensitive: (%q, %v, %v)", typ, ok, err)
	}
}

func TestTraitInsteadofExcludesTrait(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "instead.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\A", analysis.SymbolKindTrait, "", 1),
		testSymbol("App\\B", analysis.SymbolKindTrait, "", 2),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\A", FilePath: "/test.php"},
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\B", FilePath: "/test.php"},
		{Name: "App\\A::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("int")},
		{Name: "App\\B::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\B", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("string")},
		traitAliasSymbol("App\\C", "App\\B", "foo", "", "", false),
		traitAliasSymbol("App\\C", "App\\A", "foo", "", "", true),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if typ, ok, err := storage.MethodReturnType("App\\C", "foo"); err != nil || !ok || typ != "string" {
		t.Fatalf("foo = (%q, %v, %v), want string from B", typ, ok, err)
	}
}

func TestTraitAliasVisibilityInDescendant(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "visibility.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\D", analysis.SymbolKindClass, "App\\C", 1),
		testSymbol("App\\A", analysis.SymbolKindTrait, "", 2),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\A", FilePath: "/test.php"},
		{Name: "App\\A::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("int")},
		traitAliasSymbol("App\\C", "App\\A", "foo", "hidden", "private", false),
		traitAliasSymbol("App\\C", "App\\A", "foo", "shown", "public", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if ok, err := storage.HasMethod("App\\C", "hidden"); err != nil || !ok {
		t.Fatalf("private alias must be visible on the declaring class: ok=%v err=%v", ok, err)
	}
	if ok, err := storage.HasMethod("App\\D", "hidden"); err != nil || ok {
		t.Fatalf("private alias must not be visible in a descendant: ok=%v err=%v", ok, err)
	}
	if ok, err := storage.HasMethod("App\\D", "shown"); err != nil || !ok {
		t.Fatalf("public alias must be visible in a descendant: ok=%v err=%v", ok, err)
	}
}

func TestTraitAliasNestedAndChain(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "nested.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\T", analysis.SymbolKindTrait, "", 1),
		testSymbol("App\\U", analysis.SymbolKindTrait, "", 2),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T", FilePath: "/test.php"},
		{Name: "App\\T", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\U", FilePath: "/test.php"},
		{Name: "App\\U::deep", Kind: analysis.SymbolKindMethod, ParentName: "App\\U", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("bool")},
		traitAliasSymbol("App\\C", "App\\U", "deep", "first", "", false),
		traitAliasSymbol("App\\C", "App\\U", "first", "second", "", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	if typ, ok, err := storage.MethodReturnType("App\\C", "deep"); err != nil || !ok || typ != "bool" {
		t.Fatalf("nested trait method = (%q, %v, %v), want bool", typ, ok, err)
	}
	if typ, ok, err := storage.MethodReturnType("App\\C", "second"); err != nil || !ok || typ != "bool" {
		t.Fatalf("alias chain = (%q, %v, %v), want bool", typ, ok, err)
	}
}

func TestTraitAliasPropertyNamesStayCaseSensitive(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "prop.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		{Name: "App\\C::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\C", FilePath: "/test.php", DeclaredType: analysis.ParseCanonicalType("int")},
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}
	if ok, err := storage.HasProperty("App\\C", "value"); err != nil || !ok {
		t.Fatalf("exact property must resolve: ok=%v err=%v", ok, err)
	}
	if ok, err := storage.HasProperty("App\\C", "VALUE"); err != nil || ok {
		t.Fatalf("property lookup must stay case-sensitive: ok=%v err=%v", ok, err)
	}
}

func TestTraitAdaptationsKeepExclusionAndVisibilityAliasDistinct(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "collision.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\T", analysis.SymbolKindTrait, "", 1),
		testSymbol("App\\U", analysis.SymbolKindTrait, "", 2),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\U", FilePath: "/test.php"},
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T", FilePath: "/test.php"},
		{Name: "App\\T::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("int")},
		{Name: "App\\U::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\U", FilePath: "/test.php", ReturnType: analysis.ParseCanonicalType("string")},
		traitAliasSymbol("App\\C", "App\\T", "foo", "", "", false),
		traitAliasSymbol("App\\C", "App\\U", "foo", "", "", true),
		traitAliasSymbol("App\\C", "App\\U", "foo", "", "private", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	rows, err := storage.TraitAdaptations("App\\C")
	if err != nil {
		t.Fatalf("TraitAdaptations failed: %v", err)
	}
	if len(rows) != 3 {
		t.Errorf("expected 3 distinct adaptation rows, got %d: %+v", len(rows), rows)
	}

	type adaptationKey struct {
		trait, method, alias, visibility string
		excluded                         bool
	}
	got := make(map[adaptationKey]bool, len(rows))
	for _, row := range rows {
		got[adaptationKey{row.TraitName, row.MethodName, row.AliasName, row.Visibility, row.Excluded}] = true
	}
	for _, want := range []adaptationKey{
		{"App\\T", "foo", "", "", false},
		{"App\\U", "foo", "", "", true},
		{"App\\U", "foo", "", "private", false},
	} {
		if !got[want] {
			t.Errorf("missing adaptation row %+v; got %+v", want, rows)
		}
	}

	if typ, ok, err := storage.MethodReturnType("App\\C", "foo"); err != nil || !ok || typ != "int" {
		t.Fatalf("foo = (%q, %v, %v), want int from excluded-winner T", typ, ok, err)
	}
}
