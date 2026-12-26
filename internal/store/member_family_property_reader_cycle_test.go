package store

import (
	"slices"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// TestPropertyFamilyReaderCycleReaderOnlyTraitDirectLookup pins PJ-002 at the
// store contract level: a trait that never declares $value but is consumed by
// a single property-carrying holder family resolves directly to that family,
// while a reader-only trait shared by unrelated declaring classes is
// ambiguous and resolves to no family.
func TestPropertyFamilyReaderCycleReaderOnlyTraitDirectLookup(t *testing.T) {
	requireReaderCycleUsageAt := func(label string, usages []UsageInfo, filePath string, line, col int) {
		t.Helper()
		for _, usage := range usages {
			if usage.FilePath == filePath && usage.Line == line && usage.Col == col {
				return
			}
		}
		t.Fatalf("%s missing usage at %s:%d:%d; got %+v", label, filePath, line, col, usages)
	}

	t.Run("single_holder_family", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\TR", analysis.SymbolKindTrait, "", 2),
			traitUseSymbol("App\\C", "App\\TR", "/c.php", 2),
			propertyDeclSymbol("App\\P", "/p.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		const trUsageLine = 20
		indexUsageRows(t, storage,
			usageAt("/p.php", "App\\P::$value", 10),
			usageAt("/tr.php", "App\\P::$value", trUsageLine),
			usageAt("/c.php", "App\\C::$value", 10),
			usageAt("/caller.php", "\\App\\C::$value", 10),
		)

		assertMemberFamily(t, storage, "App\\TR", "$value", "App\\P::$value")

		wantAll := []string{
			"App\\P::$value", "App\\P::$value",
			"App\\C::$value", "\\App\\C::$value",
		}
		fromTR := assertFindAllReferences(t, storage, "App\\TR::$value", wantAll...)
		fromP := assertFindAllReferences(t, storage, "App\\P::$value", wantAll...)
		if !slices.Equal(fromTR, fromP) {
			t.Fatalf("FindAllReferences must be identical from TR and P: TR=%+v P=%+v", fromTR, fromP)
		}
		requireReaderCycleUsageAt("FindAllReferences(App\\TR::$value)", fromTR, "/tr.php", trUsageLine+1, 0)

		assertFindReferences(t, storage, "App\\TR::$value")
	})

	t.Run("ambiguous_shared_reader_only_trait", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\A", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\B", analysis.SymbolKindClass, "", 1),
			testSymbol("App\\TR2", analysis.SymbolKindTrait, "", 2),
			traitUseSymbol("App\\A", "App\\TR2", "/a.php", 2),
			traitUseSymbol("App\\B", "App\\TR2", "/b.php", 2),
			propertyDeclSymbol("App\\A", "/a.php", 4),
			propertyDeclSymbol("App\\B", "/b.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/a.php", "App\\A::$value", 10),
			usageAt("/b.php", "App\\B::$value", 10),
			// Unresolved bare usage inside the reader-only trait. It must not
			// bind to either consumer nor to App\TR2::$value.
			usageAt("/tr2.php", "$value", 10),
		)

		assertMemberFamily(t, storage, "App\\TR2", "$value")
		assertFindAllReferences(t, storage, "App\\TR2::$value")
		assertFindReferences(t, storage, "App\\TR2::$value")

		assertMemberFamily(t, storage, "App\\A", "$value", "App\\A::$value")
		assertMemberFamily(t, storage, "App\\B", "$value", "App\\B::$value")

		fromA := assertFindAllReferences(t, storage, "App\\A::$value", "App\\A::$value")
		for _, ref := range fromA {
			if ref.FilePath == "/b.php" || ref.FilePath == "/tr2.php" {
				t.Fatalf("FindAllReferences(App\\A::$value) leaked unrelated consumer usage: %+v", ref)
			}
		}

		fromB := assertFindAllReferences(t, storage, "App\\B::$value", "App\\B::$value")
		for _, ref := range fromB {
			if ref.FilePath == "/a.php" || ref.FilePath == "/tr2.php" {
				t.Fatalf("FindAllReferences(App\\B::$value) leaked unrelated consumer usage: %+v", ref)
			}
		}

		assertFindReferences(t, storage, "App\\A::$value", "App\\A::$value")
		assertFindReferences(t, storage, "App\\B::$value", "App\\B::$value")
	})
}

// TestPropertyFamilyReaderCycleNoncarrierMissingAndCycles pins PJ-008 direct
// queries: property-less carriers and missing classes resolve to no family,
// and both class-inheritance and trait-use cycles terminate with symmetric,
// duplicate-free results.
func TestPropertyFamilyReaderCycleNoncarrierMissingAndCycles(t *testing.T) {
	requireReaderCycleNoSiblingFile := func(label string, usages []UsageInfo, siblingFile string) {
		t.Helper()
		for _, usage := range usages {
			if usage.FilePath == siblingFile {
				t.Fatalf("%s leaked sibling usage %+v", label, usage)
			}
		}
	}

	t.Run("propertyless_parent_and_missing_class", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\A", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\B", analysis.SymbolKindClass, "App\\P", 2),
			propertyDeclSymbol("App\\A", "/a.php", 4),
			propertyDeclSymbol("App\\B", "/b.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/a.php", "App\\A::$value", 10),
			usageAt("/b.php", "App\\B::$value", 10),
			// Bare unresolved usage in the property-less parent must not create
			// a family or a literal reference row for App\P::$value.
			usageAt("/p.php", "$value", 10),
		)

		assertMemberFamily(t, storage, "App\\P", "$value")
		assertFindAllReferences(t, storage, "App\\P::$value")
		assertFindReferences(t, storage, "App\\P::$value")

		assertMemberFamily(t, storage, "App\\Missing", "$value")
		assertFindAllReferences(t, storage, "App\\Missing::$value")
		assertFindReferences(t, storage, "App\\Missing::$value")

		assertMemberFamily(t, storage, "App\\A", "$value", "App\\A::$value")
		assertMemberFamily(t, storage, "App\\B", "$value", "App\\B::$value")

		fromA := assertFindAllReferences(t, storage, "App\\A::$value", "App\\A::$value")
		requireReaderCycleNoSiblingFile("FindAllReferences(App\\A::$value)", fromA, "/b.php")
		fromB := assertFindAllReferences(t, storage, "App\\B::$value", "App\\B::$value")
		requireReaderCycleNoSiblingFile("FindAllReferences(App\\B::$value)", fromB, "/a.php")

		assertFindReferences(t, storage, "App\\A::$value", "App\\A::$value")
		assertFindReferences(t, storage, "App\\B::$value", "App\\B::$value")
	})

	t.Run("class_inheritance_cycle", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\CA", analysis.SymbolKindClass, "App\\CB", 0),
			testSymbol("App\\CB", analysis.SymbolKindClass, "App\\CA", 1),
			propertyDeclSymbol("App\\CA", "/ca.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/ca.php", "App\\CA::$value", 10),
			usageAt("/cb.php", "App\\CB::$value", 10),
		)

		assertMemberFamily(t, storage, "App\\CA", "$value", "App\\CA::$value")
		assertMemberFamily(t, storage, "App\\CB", "$value", "App\\CA::$value")

		wantAll := []string{"App\\CA::$value", "App\\CB::$value"}
		fromCA := assertFindAllReferences(t, storage, "App\\CA::$value", wantAll...)
		fromCB := assertFindAllReferences(t, storage, "App\\CB::$value", wantAll...)
		if len(fromCA) != len(wantAll) || len(fromCB) != len(wantAll) {
			t.Fatalf("cycle reference counts must stay finite and duplicate-free: fromCA=%+v fromCB=%+v", fromCA, fromCB)
		}
		if !slices.Equal(fromCA, fromCB) {
			t.Fatalf("FindAllReferences must be symmetric across the inheritance cycle: CA=%+v CB=%+v", fromCA, fromCB)
		}

		assertFindReferences(t, storage, "App\\CA::$value", "App\\CA::$value")
		assertFindReferences(t, storage, "App\\CB::$value", "App\\CB::$value")
	})

	t.Run("trait_use_cycle", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 2),
			traitUseSymbol("App\\T1", "App\\T2", "/t1.php", 2),
			traitUseSymbol("App\\T2", "App\\T1", "/t2.php", 2),
			traitUseSymbol("App\\C", "App\\T2", "/c.php", 2),
			propertyDeclSymbol("App\\T1", "/t1.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t1.php", "App\\T1::$value", 10),
			usageAt("/t2.php", "App\\T2::$value", 10),
			usageAt("/c.php", "App\\C::$value", 10),
			usageAt("/caller.php", "\\App\\T1::$value", 10),
		)

		for _, class := range []string{"App\\T1", "App\\T2", "App\\C"} {
			assertMemberFamily(t, storage, class, "$value", "App\\T1::$value")
		}

		wantAll := []string{
			"App\\T1::$value", "App\\T2::$value", "App\\C::$value", "\\App\\T1::$value",
		}
		var first []UsageInfo
		for i, class := range []string{"App\\T1", "App\\T2", "App\\C"} {
			refs := assertFindAllReferences(t, storage, class+"::$value", wantAll...)
			if len(refs) != len(wantAll) {
				t.Fatalf("trait cycle reference count from %s = %d, want %d: %+v", class, len(refs), len(wantAll), refs)
			}
			if i == 0 {
				first = refs
				continue
			}
			if !slices.Equal(first, refs) {
				t.Fatalf("FindAllReferences must be symmetric across the trait cycle: T1=%+v %s=%+v", first, class, refs)
			}
		}

		assertFindReferences(t, storage, "App\\T1::$value",
			"App\\T1::$value", "\\App\\T1::$value")
	})
}
