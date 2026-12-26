package store

import (
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func traitUseSymbol(user, trait, filePath string, line int) analysis.Symbol {
	return analysis.Symbol{
		Name:       user,
		Kind:       analysis.SymbolKindTraitUse,
		ParentName: trait,
		FilePath:   filePath,
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: line, Column: 0},
			EndPoint:   analysis.Point{Row: line, Column: 5},
		},
	}
}

func propertyDeclSymbol(owner, filePath string, line int) analysis.Symbol {
	return analysis.Symbol{
		Name:       owner + "::$value",
		Kind:       analysis.SymbolKindProperty,
		ParentName: owner,
		FilePath:   filePath,
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: line, Column: 0},
			EndPoint:   analysis.Point{Row: line, Column: 5},
		},
	}
}

func usageAt(filePath, name string, line int) analysis.Symbol {
	symbol := usageSymbol(name, line, 0, line, 10)
	symbol.FilePath = filePath
	return symbol
}

func indexUsageRows(t *testing.T, storage *Storage, rows ...analysis.Symbol) {
	t.Helper()
	byFile := make(map[string][]analysis.Symbol)
	files := make([]string, 0)
	for _, row := range rows {
		if _, ok := byFile[row.FilePath]; !ok {
			files = append(files, row.FilePath)
		}
		byFile[row.FilePath] = append(byFile[row.FilePath], row)
	}
	for _, file := range files {
		if err := storage.ReplaceFileUsages(file, byFile[file]); err != nil {
			t.Fatalf("ReplaceFileUsages(%s) failed: %v", file, err)
		}
	}
}

func assertMemberFamily(t *testing.T, storage *Storage, class, member string, want ...string) {
	t.Helper()
	family, err := storage.MemberFamily(class, member)
	if err != nil {
		t.Fatalf("MemberFamily(%s, %s) failed: %v", class, member, err)
	}
	got := make([]string, 0, len(family))
	for _, info := range family {
		got = append(got, info.Name)
	}
	sort.Strings(got)
	wantSorted := slices.Clone(want)
	sort.Strings(wantSorted)
	if !slices.Equal(got, wantSorted) {
		t.Fatalf("MemberFamily(%s, %s) = %v, want %v (rows %+v)", class, member, got, wantSorted, family)
	}
}

func assertAncestorSet(t *testing.T, storage *Storage, class string, want ...string) {
	t.Helper()
	ancestors, err := storage.FindAncestors(class)
	if err != nil {
		t.Fatalf("FindAncestors(%s) failed: %v", class, err)
	}
	got := slices.Clone(ancestors)
	sort.Strings(got)
	wantSorted := slices.Clone(want)
	sort.Strings(wantSorted)
	if !slices.Equal(got, wantSorted) {
		t.Fatalf("FindAncestors(%s) = %v, want %v", class, got, wantSorted)
	}
}

func assertUsagePositionsUnique(t *testing.T, label string, usages []UsageInfo) {
	t.Helper()
	seen := make(map[string]bool, len(usages))
	for _, usage := range usages {
		key := fmt.Sprintf("%s|%d|%d|%d|%d", usage.FilePath, usage.Line, usage.Col, usage.EndLine, usage.EndCol)
		if seen[key] {
			t.Fatalf("%s returned duplicate usage position %s: %+v", label, key, usages)
		}
		seen[key] = true
	}
}

func assertFindAllReferences(t *testing.T, storage *Storage, name string, want ...string) []UsageInfo {
	t.Helper()
	refs, err := storage.FindAllReferences(name)
	if err != nil {
		t.Fatalf("FindAllReferences(%s) failed: %v", name, err)
	}
	label := "FindAllReferences(" + name + ")"
	assertNavigationUsageNames(t, label, refs, want...)
	assertUsagePositionsUnique(t, label, refs)
	return refs
}

func assertFindReferences(t *testing.T, storage *Storage, name string, want ...string) []UsageInfo {
	t.Helper()
	refs, err := storage.FindReferences(name)
	if err != nil {
		t.Fatalf("FindReferences(%s) failed: %v", name, err)
	}
	assertNavigationUsageNames(t, "FindReferences("+name+")", refs, want...)
	return refs
}

func TestMemberFamilyAndReferencesAcrossTraitsAndHierarchies(t *testing.T) {
	t.Run("trait_declared_property", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 1),
			testSymbol("App\\U", analysis.SymbolKindClass, "", 2),
			traitUseSymbol("App\\C", "App\\T", "/c.php", 2),
			propertyDeclSymbol("App\\T", "/t.php", 4),
			propertyDeclSymbol("App\\U", "/u.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t.php", "App\\T::$value", 0),
			usageAt("/c.php", "\\App\\T::$value", 10),
			usageAt("/c.php", "App\\C::$value", 11),
			usageAt("/u.php", "App\\U::$value", 10),
		)

		assertMemberFamily(t, storage, "App\\C", "$value", "App\\T::$value")
		assertMemberFamily(t, storage, "App\\T", "$value", "App\\T::$value")

		assertFindAllReferences(t, storage, "App\\T::$value",
			"App\\T::$value", "\\App\\T::$value", "App\\C::$value")
		assertFindReferences(t, storage, "App\\T::$value",
			"App\\T::$value", "\\App\\T::$value")
	})

	t.Run("class_redeclares_trait_property", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 1),
			traitUseSymbol("App\\C", "App\\T", "/c.php", 2),
			propertyDeclSymbol("App\\T", "/t.php", 4),
			propertyDeclSymbol("App\\C", "/c.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t.php", "App\\T::$value", 0),
			usageAt("/t.php", "\\App\\T::$value", 1),
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
		)

		wantFamily := []string{"App\\C::$value", "App\\T::$value"}
		assertMemberFamily(t, storage, "App\\C", "$value", wantFamily...)
		assertMemberFamily(t, storage, "App\\T", "$value", wantFamily...)

		wantAll := []string{
			"App\\C::$value", "App\\T::$value",
			"\\App\\C::$value", "\\App\\T::$value",
		}
		fromT := assertFindAllReferences(t, storage, "App\\T::$value", wantAll...)
		fromC := assertFindAllReferences(t, storage, "App\\C::$value", wantAll...)
		if !slices.Equal(fromT, fromC) {
			t.Fatalf("FindAllReferences must be identical from T and C: T=%+v C=%+v", fromT, fromC)
		}

		assertFindReferences(t, storage, "App\\T::$value",
			"App\\T::$value", "\\App\\T::$value")
		assertFindReferences(t, storage, "App\\C::$value",
			"App\\C::$value", "\\App\\C::$value")
	})

	t.Run("trait_on_parent_class", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\P", analysis.SymbolKindClass, "", 1),
			testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 2),
			traitUseSymbol("App\\P", "App\\T", "/p.php", 2),
			propertyDeclSymbol("App\\T", "/t.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t.php", "App\\T::$value", 0),
			usageAt("/t.php", "\\App\\T::$value", 1),
			usageAt("/p.php", "App\\P::$value", 0),
			usageAt("/p.php", "\\App\\P::$value", 1),
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
		)

		assertMemberFamily(t, storage, "App\\P", "$value", "App\\T::$value")
		assertMemberFamily(t, storage, "App\\C", "$value", "App\\T::$value")

		wantAll := []string{
			"App\\C::$value", "App\\P::$value", "App\\T::$value",
			"\\App\\C::$value", "\\App\\P::$value", "\\App\\T::$value",
		}
		assertFindAllReferences(t, storage, "App\\C::$value", wantAll...)
		assertFindAllReferences(t, storage, "App\\T::$value", wantAll...)
		assertFindReferences(t, storage, "App\\T::$value",
			"App\\T::$value", "\\App\\T::$value")
	})

	t.Run("trait_chain_three_levels", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\T3", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 2),
			testSymbol("App\\C", analysis.SymbolKindClass, "", 3),
			traitUseSymbol("App\\T2", "App\\T3", "/t2.php", 2),
			traitUseSymbol("App\\T1", "App\\T2", "/t1.php", 2),
			traitUseSymbol("App\\C", "App\\T1", "/c.php", 2),
			propertyDeclSymbol("App\\T3", "/t3.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t3.php", "App\\T3::$value", 0),
			usageAt("/t3.php", "\\App\\T3::$value", 1),
			usageAt("/t2.php", "App\\T2::$value", 0),
			usageAt("/t1.php", "App\\T1::$value", 0),
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
		)

		assertAncestorSet(t, storage, "App\\C",
			"App\\C", "App\\T1", "App\\T2", "App\\T3")
		assertAncestorSet(t, storage, "App\\T1",
			"App\\T1", "App\\T2", "App\\T3")

		for _, class := range []string{"App\\C", "App\\T1", "App\\T2", "App\\T3"} {
			assertMemberFamily(t, storage, class, "$value", "App\\T3::$value")
		}

		wantAll := []string{
			"App\\C::$value", "App\\T1::$value", "App\\T2::$value", "App\\T3::$value",
			"\\App\\C::$value", "\\App\\T3::$value",
		}
		var first []UsageInfo
		for i, class := range []string{"App\\C", "App\\T1", "App\\T2", "App\\T3"} {
			refs := assertFindAllReferences(t, storage, class+"::$value", wantAll...)
			if i == 0 {
				first = refs
				continue
			}
			if !slices.Equal(first, refs) {
				t.Fatalf("FindAllReferences(%s::$value) differs from C: %+v vs %+v", class, refs, first)
			}
		}

		assertFindReferences(t, storage, "App\\T3::$value",
			"App\\T3::$value", "\\App\\T3::$value")
	})

	t.Run("shared_trait_merge", func(t *testing.T) {
		t.Run("trait_declares_only", func(t *testing.T) {
			storage := newNavigationStorage(t)

			if err := storage.IndexSymbols([]analysis.Symbol{
				testSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
				testSymbol("App\\A", analysis.SymbolKindClass, "", 1),
				testSymbol("App\\B", analysis.SymbolKindClass, "", 2),
				testSymbol("App\\U", analysis.SymbolKindClass, "", 3),
				traitUseSymbol("App\\A", "App\\T", "/a.php", 2),
				traitUseSymbol("App\\B", "App\\T", "/b.php", 2),
				propertyDeclSymbol("App\\T", "/t.php", 4),
				propertyDeclSymbol("App\\U", "/u.php", 4),
			}); err != nil {
				t.Fatalf("IndexSymbols failed: %v", err)
			}

			indexUsageRows(t, storage,
				usageAt("/t.php", "App\\T::$value", 0),
				usageAt("/t.php", "\\App\\T::$value", 1),
				usageAt("/a.php", "App\\A::$value", 0),
				usageAt("/b.php", "App\\B::$value", 0),
				usageAt("/u.php", "App\\U::$value", 0),
			)

			for _, class := range []string{"App\\A", "App\\B", "App\\T"} {
				assertMemberFamily(t, storage, class, "$value", "App\\T::$value")
				assertFindAllReferences(t, storage, class+"::$value",
					"App\\A::$value", "App\\B::$value", "App\\T::$value", "\\App\\T::$value")
			}
			assertFindReferences(t, storage, "App\\T::$value",
				"App\\T::$value", "\\App\\T::$value")
			assertFindReferences(t, storage, "App\\A::$value", "App\\A::$value")
		})

		t.Run("classes_redeclare", func(t *testing.T) {
			storage := newNavigationStorage(t)

			if err := storage.IndexSymbols([]analysis.Symbol{
				testSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
				testSymbol("App\\A", analysis.SymbolKindClass, "", 1),
				testSymbol("App\\B", analysis.SymbolKindClass, "", 2),
				testSymbol("App\\U", analysis.SymbolKindClass, "", 3),
				traitUseSymbol("App\\A", "App\\T", "/a.php", 2),
				traitUseSymbol("App\\B", "App\\T", "/b.php", 2),
				propertyDeclSymbol("App\\T", "/t.php", 4),
				propertyDeclSymbol("App\\A", "/a.php", 4),
				propertyDeclSymbol("App\\B", "/b.php", 4),
				propertyDeclSymbol("App\\U", "/u.php", 4),
			}); err != nil {
				t.Fatalf("IndexSymbols failed: %v", err)
			}

			indexUsageRows(t, storage,
				usageAt("/t.php", "App\\T::$value", 0),
				usageAt("/t.php", "\\App\\T::$value", 1),
				usageAt("/a.php", "App\\A::$value", 0),
				usageAt("/a.php", "\\App\\A::$value", 1),
				usageAt("/b.php", "App\\B::$value", 0),
				usageAt("/b.php", "\\App\\B::$value", 1),
				usageAt("/u.php", "App\\U::$value", 0),
			)

			wantFamily := []string{"App\\A::$value", "App\\B::$value", "App\\T::$value"}
			wantAll := []string{
				"App\\A::$value", "App\\B::$value", "App\\T::$value",
				"\\App\\A::$value", "\\App\\B::$value", "\\App\\T::$value",
			}
			for _, class := range []string{"App\\A", "App\\B", "App\\T"} {
				assertMemberFamily(t, storage, class, "$value", wantFamily...)
				assertFindAllReferences(t, storage, class+"::$value", wantAll...)
			}
			assertFindReferences(t, storage, "App\\A::$value",
				"App\\A::$value", "\\App\\A::$value")
		})
	})

	t.Run("distinct_traits_unrelated_roots", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\TA", analysis.SymbolKindTrait, "", 0),
			testSymbol("App\\TB", analysis.SymbolKindTrait, "", 1),
			testSymbol("App\\A", analysis.SymbolKindClass, "", 2),
			testSymbol("App\\B", analysis.SymbolKindClass, "", 3),
			traitUseSymbol("App\\A", "App\\TA", "/a.php", 2),
			traitUseSymbol("App\\B", "App\\TB", "/b.php", 2),
			propertyDeclSymbol("App\\TA", "/ta.php", 4),
			propertyDeclSymbol("App\\TB", "/tb.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/ta.php", "App\\TA::$value", 0),
			usageAt("/ta.php", "\\App\\TA::$value", 1),
			usageAt("/a.php", "App\\A::$value", 0),
			usageAt("/tb.php", "App\\TB::$value", 0),
			usageAt("/tb.php", "\\App\\TB::$value", 1),
			usageAt("/b.php", "App\\B::$value", 0),
		)

		assertMemberFamily(t, storage, "App\\A", "$value", "App\\TA::$value")
		assertMemberFamily(t, storage, "App\\B", "$value", "App\\TB::$value")

		assertFindAllReferences(t, storage, "App\\A::$value",
			"App\\A::$value", "App\\TA::$value", "\\App\\TA::$value")
		assertFindAllReferences(t, storage, "App\\B::$value",
			"App\\B::$value", "App\\TB::$value", "\\App\\TB::$value")
		assertFindReferences(t, storage, "App\\TA::$value",
			"App\\TA::$value", "\\App\\TA::$value")
	})

	t.Run("siblings_share_parent_distinct_traits", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\A", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\B", analysis.SymbolKindClass, "App\\P", 2),
			testSymbol("App\\TA", analysis.SymbolKindTrait, "", 3),
			testSymbol("App\\TB", analysis.SymbolKindTrait, "", 4),
			traitUseSymbol("App\\A", "App\\TA", "/a.php", 2),
			traitUseSymbol("App\\B", "App\\TB", "/b.php", 2),
			propertyDeclSymbol("App\\TA", "/ta.php", 4),
			propertyDeclSymbol("App\\TB", "/tb.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/ta.php", "App\\TA::$value", 0),
			usageAt("/ta.php", "\\App\\TA::$value", 1),
			usageAt("/a.php", "App\\A::$value", 0),
			usageAt("/tb.php", "App\\TB::$value", 0),
			usageAt("/tb.php", "\\App\\TB::$value", 1),
			usageAt("/b.php", "App\\B::$value", 0),
		)

		// Property families are carrier-aware: P declares no $value and
		// inherits none, so P blocks traversal between its children. A and B
		// therefore sit in unrelated families (A <-> TA and B <-> TB), and
		// FindAllReferences for a property must stay inside the caller's
		// carrier-connected family instead of walking the ancestor/descendant
		// closure through property-less P.
		assertMemberFamily(t, storage, "App\\A", "$value", "App\\TA::$value")
		assertMemberFamily(t, storage, "App\\B", "$value", "App\\TB::$value")
		assertMemberFamily(t, storage, "App\\P", "$value")

		assertFindAllReferences(t, storage, "App\\A::$value",
			"App\\A::$value", "App\\TA::$value", "\\App\\TA::$value")
		assertFindAllReferences(t, storage, "App\\B::$value",
			"App\\B::$value", "App\\TB::$value", "\\App\\TB::$value")
		assertFindReferences(t, storage, "App\\TA::$value",
			"App\\TA::$value", "\\App\\TA::$value")
		assertFindReferences(t, storage, "App\\TB::$value",
			"App\\TB::$value", "\\App\\TB::$value")
	})

	t.Run("pure_inheritance_split_propertyless_parent", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\A", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\A2", analysis.SymbolKindClass, "App\\A", 2),
			testSymbol("App\\B", analysis.SymbolKindClass, "App\\P", 3),
			testSymbol("App\\Other", analysis.SymbolKindClass, "", 4),
			propertyDeclSymbol("App\\A", "/a.php", 4),
			propertyDeclSymbol("App\\A2", "/a2.php", 4),
			propertyDeclSymbol("App\\B", "/b.php", 4),
			propertyDeclSymbol("App\\Other", "/other.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/a.php", "App\\A::$value", 0),
			usageAt("/a.php", "\\App\\A::$value", 1),
			usageAt("/a2.php", "App\\A2::$value", 0),
			usageAt("/a2.php", "\\App\\A2::$value", 1),
			usageAt("/b.php", "App\\B::$value", 0),
			usageAt("/b.php", "\\App\\B::$value", 1),
			usageAt("/other.php", "App\\Other::$value", 0),
			usageAt("/other.php", "\\App\\Other::$value", 1),
		)

		// Pure inheritance split through property-less P: A declares $value
		// and A2 extends A (redeclaring it), so both carry the property and
		// form one family. B also extends P but is separated from A by P,
		// which carries no $value, so B is its own family. Other is unrelated.
		assertMemberFamily(t, storage, "App\\P", "$value")
		assertMemberFamily(t, storage, "App\\A", "$value", "App\\A::$value", "App\\A2::$value")
		assertMemberFamily(t, storage, "App\\A2", "$value", "App\\A::$value", "App\\A2::$value")
		assertMemberFamily(t, storage, "App\\B", "$value", "App\\B::$value")
		assertMemberFamily(t, storage, "App\\Other", "$value", "App\\Other::$value")

		wantA := []string{
			"App\\A::$value", "App\\A2::$value",
			"\\App\\A::$value", "\\App\\A2::$value",
		}
		fromA := assertFindAllReferences(t, storage, "App\\A::$value", wantA...)
		fromA2 := assertFindAllReferences(t, storage, "App\\A2::$value", wantA...)
		if !slices.Equal(fromA, fromA2) {
			t.Fatalf("FindAllReferences must be identical from A and A2: A=%+v A2=%+v", fromA, fromA2)
		}
		assertFindAllReferences(t, storage, "App\\B::$value",
			"App\\B::$value", "\\App\\B::$value")
		assertFindAllReferences(t, storage, "App\\Other::$value",
			"App\\Other::$value", "\\App\\Other::$value")
		assertFindReferences(t, storage, "App\\A::$value",
			"App\\A::$value", "\\App\\A::$value")
		assertFindReferences(t, storage, "App\\B::$value",
			"App\\B::$value", "\\App\\B::$value")
	})

	t.Run("siblings_share_parent_redeclared", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\A", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\B", analysis.SymbolKindClass, "App\\P", 2),
			testSymbol("App\\Other", analysis.SymbolKindClass, "", 3),
			propertyDeclSymbol("App\\P", "/p.php", 4),
			propertyDeclSymbol("App\\A", "/a.php", 4),
			propertyDeclSymbol("App\\B", "/b.php", 4),
			propertyDeclSymbol("App\\Other", "/other.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/p.php", "App\\P::$value", 0),
			usageAt("/p.php", "\\App\\P::$value", 1),
			usageAt("/a.php", "App\\A::$value", 0),
			usageAt("/a.php", "\\App\\A::$value", 1),
			usageAt("/b.php", "App\\B::$value", 0),
			usageAt("/b.php", "\\App\\B::$value", 1),
			usageAt("/other.php", "App\\Other::$value", 0),
			usageAt("/other.php", "\\App\\Other::$value", 1),
		)

		wantFamily := []string{"App\\A::$value", "App\\B::$value", "App\\P::$value"}
		assertMemberFamily(t, storage, "App\\A", "$value", wantFamily...)
		assertMemberFamily(t, storage, "App\\B", "$value", wantFamily...)

		assertFindAllReferences(t, storage, "App\\P::$value",
			"App\\A::$value", "App\\B::$value", "App\\P::$value",
			"\\App\\A::$value", "\\App\\B::$value", "\\App\\P::$value")
		assertFindReferences(t, storage, "App\\A::$value",
			"App\\A::$value", "\\App\\A::$value")
	})

	t.Run("three_level_class_chain", func(t *testing.T) {
		storage := newNavigationStorage(t)

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
			testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 1),
			testSymbol("App\\G", analysis.SymbolKindClass, "App\\C", 2),
			testSymbol("App\\Sib", analysis.SymbolKindClass, "App\\P", 3),
			testSymbol("App\\Other", analysis.SymbolKindClass, "", 4),
			propertyDeclSymbol("App\\P", "/p.php", 4),
			propertyDeclSymbol("App\\C", "/c.php", 4),
			propertyDeclSymbol("App\\G", "/g.php", 4),
			propertyDeclSymbol("App\\Sib", "/sib.php", 4),
			propertyDeclSymbol("App\\Other", "/other.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/p.php", "App\\P::$value", 0),
			usageAt("/p.php", "\\App\\P::$value", 1),
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
			usageAt("/g.php", "App\\G::$value", 0),
			usageAt("/g.php", "\\App\\G::$value", 1),
			usageAt("/sib.php", "App\\Sib::$value", 0),
			usageAt("/other.php", "App\\Other::$value", 0),
			usageAt("/other.php", "\\App\\Other::$value", 1),
			// Overlap: two family owners share one position. Deduplication is by
			// position, and ORDER BY symbol_name visits App\C before App\G, so
			// the C row wins and the G row at this position is dropped.
			usageAt("/overlap.php", "App\\C::$value", 0),
			usageAt("/overlap.php", "App\\G::$value", 0),
		)

		wantFamily := []string{"App\\C::$value", "App\\G::$value", "App\\P::$value", "App\\Sib::$value"}
		for _, class := range []string{"App\\P", "App\\C", "App\\G", "App\\Sib"} {
			assertMemberFamily(t, storage, class, "$value", wantFamily...)
		}
		assertMemberFamily(t, storage, "App\\Other", "$value", "App\\Other::$value")

		wantAll := []string{
			"App\\C::$value", "App\\C::$value", "App\\G::$value", "App\\P::$value", "App\\Sib::$value",
			"\\App\\C::$value", "\\App\\G::$value", "\\App\\P::$value",
		}
		fromP := assertFindAllReferences(t, storage, "App\\P::$value", wantAll...)
		fromG := assertFindAllReferences(t, storage, "App\\G::$value", wantAll...)
		if !slices.Equal(fromP, fromG) {
			t.Fatalf("FindAllReferences must be identical from P and G: P=%+v G=%+v", fromP, fromG)
		}

		assertFindReferences(t, storage, "App\\P::$value",
			"App\\P::$value", "\\App\\P::$value")
	})

	t.Run("interface_extends_does_not_merge_implementors", func(t *testing.T) {
		storage := newNavigationStorage(t)

		i2 := testSymbol("App\\I2", analysis.SymbolKindInterface, "", 1)
		i2.Interfaces = []string{"App\\I1"}
		c := testSymbol("App\\C", analysis.SymbolKindClass, "", 2)
		c.Interfaces = []string{"App\\I2"}
		d := testSymbol("App\\D", analysis.SymbolKindClass, "", 3)
		d.Interfaces = []string{"App\\I1"}

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\I1", analysis.SymbolKindInterface, "", 0),
			i2,
			c,
			d,
			propertyDeclSymbol("App\\C", "/c.php", 4),
			propertyDeclSymbol("App\\D", "/d.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
			usageAt("/d.php", "App\\D::$value", 0),
			usageAt("/d.php", "\\App\\D::$value", 1),
		)

		assertAncestorSet(t, storage, "App\\I2", "App\\I1", "App\\I2")
		assertMemberFamily(t, storage, "App\\C", "$value", "App\\C::$value")
		assertMemberFamily(t, storage, "App\\D", "$value", "App\\D::$value")

		assertFindAllReferences(t, storage, "App\\C::$value",
			"App\\C::$value", "\\App\\C::$value")
		assertFindAllReferences(t, storage, "App\\D::$value",
			"App\\D::$value", "\\App\\D::$value")
		assertFindReferences(t, storage, "App\\C::$value",
			"App\\C::$value", "\\App\\C::$value")
	})

	t.Run("combined_interface_inheritance_trait", func(t *testing.T) {
		storage := newNavigationStorage(t)

		i2 := testSymbol("App\\I2", analysis.SymbolKindInterface, "", 1)
		i2.Interfaces = []string{"App\\I1"}
		d := testSymbol("App\\D", analysis.SymbolKindClass, "", 2)
		d.Interfaces = []string{"App\\I1"}
		p := testSymbol("App\\P", analysis.SymbolKindClass, "", 4)
		p.Interfaces = []string{"App\\I2"}

		if err := storage.IndexSymbols([]analysis.Symbol{
			testSymbol("App\\I1", analysis.SymbolKindInterface, "", 0),
			i2,
			d,
			testSymbol("App\\T3", analysis.SymbolKindTrait, "", 3),
			testSymbol("App\\T2", analysis.SymbolKindTrait, "", 5),
			testSymbol("App\\T1", analysis.SymbolKindTrait, "", 6),
			p,
			testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 7),
			testSymbol("App\\G", analysis.SymbolKindClass, "App\\C", 8),
			traitUseSymbol("App\\T2", "App\\T3", "/t2.php", 2),
			traitUseSymbol("App\\T1", "App\\T2", "/t1.php", 2),
			traitUseSymbol("App\\P", "App\\T1", "/p.php", 2),
			propertyDeclSymbol("App\\D", "/d.php", 4),
			propertyDeclSymbol("App\\T3", "/t3.php", 4),
			propertyDeclSymbol("App\\C", "/c.php", 4),
			propertyDeclSymbol("App\\G", "/g.php", 4),
		}); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		indexUsageRows(t, storage,
			usageAt("/t3.php", "App\\T3::$value", 0),
			usageAt("/t3.php", "\\App\\T3::$value", 1),
			usageAt("/c.php", "App\\C::$value", 0),
			usageAt("/c.php", "\\App\\C::$value", 1),
			usageAt("/g.php", "App\\G::$value", 0),
			usageAt("/g.php", "\\App\\G::$value", 1),
			usageAt("/d.php", "App\\D::$value", 0),
			usageAt("/d.php", "\\App\\D::$value", 1),
		)

		wantFamily := []string{"App\\C::$value", "App\\G::$value", "App\\T3::$value"}
		for _, class := range []string{"App\\P", "App\\C", "App\\G", "App\\T3"} {
			assertMemberFamily(t, storage, class, "$value", wantFamily...)
		}
		assertMemberFamily(t, storage, "App\\D", "$value", "App\\D::$value")

		wantAll := []string{
			"App\\C::$value", "App\\G::$value", "App\\T3::$value",
			"\\App\\C::$value", "\\App\\G::$value", "\\App\\T3::$value",
		}
		fromT3 := assertFindAllReferences(t, storage, "App\\T3::$value", wantAll...)
		fromC := assertFindAllReferences(t, storage, "App\\C::$value", wantAll...)
		fromG := assertFindAllReferences(t, storage, "App\\G::$value", wantAll...)
		if !slices.Equal(fromT3, fromC) || !slices.Equal(fromT3, fromG) {
			t.Fatalf("FindAllReferences must be identical from T3, C, and G: T3=%+v C=%+v G=%+v", fromT3, fromC, fromG)
		}

		assertFindReferences(t, storage, "App\\T3::$value",
			"App\\T3::$value", "\\App\\T3::$value")
	})
}
