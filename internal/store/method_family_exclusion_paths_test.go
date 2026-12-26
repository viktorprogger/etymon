package store

import (
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// methodExclusionUsage finds a reference row by file and canonical symbol name.
func methodExclusionUsage(refs []UsageInfo, filePath, symbolName string) *UsageInfo {
	for i := range refs {
		if refs[i].FilePath == filePath && refs[i].SymbolName == symbolName {
			return &refs[i]
		}
	}
	return nil
}

// requireMethodExclusionUsage asserts a reference row exists at the exact
// 1-based position stored by ReplaceFileUsages.
func requireMethodExclusionUsage(t *testing.T, label string, refs []UsageInfo, filePath, symbolName string, line, col, endLine, endCol int) {
	t.Helper()
	usage := methodExclusionUsage(refs, filePath, symbolName)
	if usage == nil {
		t.Errorf("%s: missing %s usage at %s; got %+v", label, symbolName, filePath, refs)
		return
	}
	if usage.Line != line || usage.Col != col || usage.EndLine != endLine || usage.EndCol != endCol {
		t.Errorf("%s: %s usage at %s = (%d:%d-%d:%d), want (%d:%d-%d:%d); got %+v",
			label, symbolName, filePath,
			usage.Line, usage.Col, usage.EndLine, usage.EndCol,
			line, col, endLine, endCol, refs)
	}
}

// requireNoMethodExclusionUsage asserts a canonical usage did not leak into
// the reference result.
func requireNoMethodExclusionUsage(t *testing.T, label string, refs []UsageInfo, filePath, symbolName string) {
	t.Helper()
	if usage := methodExclusionUsage(refs, filePath, symbolName); usage != nil {
		t.Errorf("%s: leaked excluded consumer winner usage %+v", label, *usage)
	}
}

// TestMethodReferenceExclusionPaths pins the method-reference exclusion
// contract on graphs with alternate paths: when C uses T1 and T2 and excludes
// T2::foo with `insteadof`, C's canonical App\T1::foo winner usages must not
// leak into FindAllReferences("App\T2::foo") through an alternate path that
// avoids the direct C-T2 edge.
func TestMethodReferenceExclusionPaths(t *testing.T) {
	t.Run("alternate_interface_path_bypass", func(t *testing.T) {
		storage := newNavigationStorage(t)

		c := testSymbol("App\\C", analysis.SymbolKindClass, "", 1)
		c.Interfaces = []string{"App\\I"}
		d := testSymbol("App\\D", analysis.SymbolKindClass, "", 2)
		d.Interfaces = []string{"App\\I"}

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
			c,
			d,
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 3),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 4),
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\D", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\T1::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\T2::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T2", FilePath: "/test.php"},
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\T1::foo", 10, 4, 10, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/D.php", []analysis.Symbol{
			usageSymbol("App\\T2::foo", 20, 8, 20, 11),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/D.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T2::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/D.php", "App\\T2::foo", 21, 8, 21, 11)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/CFoo.php", "App\\T1::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T2::foo) = %+v, want only direct T2 usage", refs)
		}

		// Control: querying the winner trait still includes the winner usage.
		t1Refs, err := storage.FindAllReferences("App\\T1::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T1::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T1::foo)", t1Refs,
			"/ws/CFoo.php", "App\\T1::foo", 11, 4, 11, 7)
	})

	t.Run("nested_trait_chain_bypass", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 2),
			testSymbol("App\\D", analysis.SymbolKindClass, "", 3),
			{Name: "App\\T1", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\D", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\T1::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\T2::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T2", FilePath: "/test.php"},
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\T1::foo", 30, 2, 30, 5),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/D.php", []analysis.Symbol{
			usageSymbol("App\\T2::foo", 40, 6, 40, 9),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/D.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T2::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/D.php", "App\\T2::foo", 41, 6, 41, 9)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/CFoo.php", "App\\T1::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T2::foo) = %+v, want only direct T2 usage", refs)
		}

		// Control: querying the winner trait still includes the winner usage.
		t1Refs, err := storage.FindAllReferences("App\\T1::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T1::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T1::foo)", t1Refs,
			"/ws/CFoo.php", "App\\T1::foo", 31, 2, 31, 5)
	})

	t.Run("shared_consumer_second_path", func(t *testing.T) {
		storage := newNavigationStorage(t)

		c := testSymbol("App\\C", analysis.SymbolKindClass, "", 1)
		c.Interfaces = []string{"App\\I"}
		d := testSymbol("App\\D", analysis.SymbolKindClass, "", 2)
		d.Interfaces = []string{"App\\I"}
		e := testSymbol("App\\E", analysis.SymbolKindClass, "", 3)
		e.Interfaces = []string{"App\\I"}

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
			c,
			d,
			e,
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 4),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 5),
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\D", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			// E consumes both traits without exclusions, adding a second path
			// between T2 and C that does not cross the excluded C-T2 edge.
			{Name: "App\\E", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\E", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T2", FilePath: "/test.php"},
			{Name: "App\\T1::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\T2::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T2", FilePath: "/test.php"},
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\T1::foo", 50, 2, 50, 5),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/D.php", []analysis.Symbol{
			usageSymbol("App\\T2::foo", 60, 6, 60, 9),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/D.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T2::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/D.php", "App\\T2::foo", 61, 6, 61, 9)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/CFoo.php", "App\\T1::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T2::foo) = %+v, want only direct T2 usage", refs)
		}
	})

	t.Run("nested_winner_composition_bypass", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T0", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 2),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 3),
			testSymbol("App\\D", analysis.SymbolKindClass, "", 4),
			// T1 composes T0 without declaring foo itself, so C's winner
			// resolves to T0 through the nested T1 use.
			testSymbol("App\\T1", analysis.SymbolKindTraitUse, "App\\T0", 5),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T1", 6),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T2", 7),
			testSymbol("App\\D", analysis.SymbolKindTraitUse, "App\\T2", 8),
			{Name: "App\\T0::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T0", FilePath: "/test.php"},
			{Name: "App\\T2::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T2", FilePath: "/test.php"},
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\T0::foo", 70, 4, 70, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/D.php", []analysis.Symbol{
			usageSymbol("App\\T2::foo", 80, 8, 80, 11),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/D.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T2::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/D.php", "App\\T2::foo", 81, 8, 81, 11)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/CFoo.php", "App\\T0::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T2::foo) = %+v, want only direct T2 usage", refs)
		}

		// Control: querying the nested winner T0 still includes C's canonical
		// T0 usage; only the excluded T2 query blocks it.
		t0Refs, err := storage.FindAllReferences("App\\T0::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T0::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T0::foo)", t0Refs,
			"/ws/CFoo.php", "App\\T0::foo", 71, 4, 71, 7)
	})

	t.Run("nested_excluded_trait_composition", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T0", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 2),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 3),
			testSymbol("App\\D", analysis.SymbolKindClass, "", 4),
			// T2 composes T0 without declaring foo itself, so D's foo usage
			// resolves to T0 through the nested T2 use.
			testSymbol("App\\T2", analysis.SymbolKindTraitUse, "App\\T0", 5),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T1", 6),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T2", 7),
			testSymbol("App\\D", analysis.SymbolKindTraitUse, "App\\T2", 8),
			{Name: "App\\T0::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T0", FilePath: "/test.php"},
			{Name: "App\\T1::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T1", FilePath: "/test.php"},
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\T1::foo", 90, 4, 90, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/Dfoo.php", []analysis.Symbol{
			usageSymbol("App\\T0::foo", 100, 6, 100, 9),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/Dfoo.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T0::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T0::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T0::foo)", refs,
			"/ws/Dfoo.php", "App\\T0::foo", 101, 6, 101, 9)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T0::foo)", refs,
			"/ws/CFoo.php", "App\\T1::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T0::foo) = %+v, want only direct T0 usage", refs)
		}

		// Control: the non-excluded winner query still includes C's T1 usage.
		t1Refs, err := storage.FindAllReferences("App\\T1::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T1::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T1::foo)", t1Refs,
			"/ws/CFoo.php", "App\\T1::foo", 91, 4, 91, 7)
	})

	t.Run("descendant_override_of_excluding_consumer", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 2),
			testSymbol("App\\D", analysis.SymbolKindClass, "App\\C", 3),
			testSymbol("App\\E", analysis.SymbolKindClass, "", 4),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T1", 5),
			testSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T2", 6),
			testSymbol("App\\E", analysis.SymbolKindTraitUse, "App\\T2", 7),
			{Name: "App\\T1::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T1", FilePath: "/test.php"},
			{Name: "App\\T2::foo", Kind: analysis.SymbolKindMethod, ParentName: "App\\T2", FilePath: "/test.php"},
			testSymbol("App\\C::foo", analysis.SymbolKindMethod, "App\\C", 8),
			testSymbol("App\\D::foo", analysis.SymbolKindMethod, "App\\D", 9),
			traitAliasSymbol("App\\C", "App\\T1", "foo", "", "", false),
			traitAliasSymbol("App\\C", "App\\T2", "foo", "", "", true),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/CFoo.php", []analysis.Symbol{
			usageSymbol("App\\C::foo", 110, 4, 110, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/CFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/DFoo.php", []analysis.Symbol{
			usageSymbol("App\\D::foo", 120, 4, 120, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/DFoo.php) failed: %v", err)
		}
		if err := storage.ReplaceFileUsages("/ws/EFoo.php", []analysis.Symbol{
			usageSymbol("App\\T2::foo", 130, 4, 130, 7),
		}); err != nil {
			t.Fatalf("ReplaceFileUsages(/ws/EFoo.php) failed: %v", err)
		}

		refs, err := storage.FindAllReferences("App\\T2::foo")
		if err != nil {
			t.Fatalf("FindAllReferences(App\\T2::foo) failed: %v", err)
		}
		requireMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/EFoo.php", "App\\T2::foo", 131, 4, 131, 7)
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/CFoo.php", "App\\C::foo")
		requireNoMethodExclusionUsage(t, "FindAllReferences(App\\T2::foo)", refs,
			"/ws/DFoo.php", "App\\D::foo")
		if len(refs) != 1 {
			t.Errorf("FindAllReferences(App\\T2::foo) = %+v, want only direct T2 usage", refs)
		}
	})
}
