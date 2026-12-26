package store

import (
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func usageSymbol(name string, startLine, startCol, endLine, endCol int) analysis.Symbol {
	return analysis.Symbol{
		Name: name,
		Kind: analysis.SymbolKindUsage,
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: startLine, Column: startCol},
			EndPoint:   analysis.Point{Row: endLine, Column: endCol},
		},
	}
}

func newNavigationStorage(t *testing.T) *Storage {
	t.Helper()
	storage, err := NewStorage(filepath.Join(t.TempDir(), "nav.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	t.Cleanup(func() { storage.Close() })
	return storage
}

func TestUsagePositionUniqueKeepsUnionSymbols(t *testing.T) {
	storage := newNavigationStorage(t)

	symbols := []analysis.Symbol{
		usageSymbol("App\\A::m", 0, 0, 0, 5),
		usageSymbol("App\\A::m", 0, 0, 0, 5),
		usageSymbol("App\\B::m", 0, 0, 0, 5),
	}
	if err := storage.ReplaceFileUsages("/x.php", symbols); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	usages, err := storage.FindUsagesByFile("/x.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	if len(usages) != 2 {
		t.Fatalf("expected duplicate collapsed and union kept, got %+v", usages)
	}
	names := map[string]bool{}
	for _, u := range usages {
		names[u.SymbolName] = true
	}
	if !names["App\\A::m"] || !names["App\\B::m"] {
		t.Fatalf("union symbols missing: %+v", usages)
	}
}

func TestFindUsageAtPositionMultiLineAndNested(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("Outer", 0, 0, 0, 20),
		usageSymbol("Inner", 0, 5, 0, 10),
		usageSymbol("Multi", 1, 10, 3, 5),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	at := func(line, col int) string {
		t.Helper()
		u, err := storage.FindUsageAtPosition("/x.php", line, col)
		if err != nil {
			t.Fatalf("FindUsageAtPosition(%d,%d) failed: %v", line, col, err)
		}
		if u == nil {
			return ""
		}
		return u.SymbolName
	}

	// Nested ranges: the smallest enclosing range wins.
	if got := at(1, 7); got != "Inner" {
		t.Errorf("nested position = %q, want Inner", got)
	}
	// Multi-line boundaries (1-based lines).
	if got := at(2, 11); got != "Multi" {
		t.Errorf("first line = %q, want Multi", got)
	}
	if got := at(3, 0); got != "Multi" {
		t.Errorf("middle line = %q, want Multi", got)
	}
	if got := at(4, 5); got != "Multi" {
		t.Errorf("last line = %q, want Multi", got)
	}
	if got := at(4, 6); got != "" {
		t.Errorf("past last column = %q, want none", got)
	}
	if got := at(5, 0); got != "" {
		t.Errorf("past last line = %q, want none", got)
	}
}

func TestFindReferencesMemberMatching(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\A", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\B", analysis.SymbolKindClass, "", 1),
		{Name: "App\\A::m", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/a.php"},
		{Name: "App\\B::m", Kind: analysis.SymbolKindMethod, ParentName: "App\\B", FilePath: "/b.php"},
		{Name: "App\\A::$prop", Kind: analysis.SymbolKindProperty, ParentName: "App\\A", FilePath: "/a.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\A::m", 0, 0, 0, 5),
		usageSymbol("m", 1, 0, 1, 1),
		usageSymbol("App\\A::$prop", 2, 0, 2, 5),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	refs, err := storage.FindReferences("App\\A::m")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 1 || refs[0].SymbolName != "App\\A::m" {
		t.Fatalf("member references must not match bare names: %+v", refs)
	}

	refs, err = storage.FindReferences("app\\a::M")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 1 || refs[0].SymbolName != "App\\A::m" {
		t.Fatalf("method references must be case-insensitive: %+v", refs)
	}

	refs, err = storage.FindReferences("App\\A::$prop")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 1 || refs[0].SymbolName != "App\\A::$prop" {
		t.Fatalf("property references must match canonical $-prefixed usage: %+v", refs)
	}

	refs, err = storage.FindReferences("App\\A::PROP")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("property references must be case-sensitive: %+v", refs)
	}
}

func TestFindReferencesClassKeepsShortName(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\Foo", 0, 0, 0, 5),
		usageSymbol("Foo", 1, 0, 1, 3),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	refs, err := storage.FindReferences("App\\Foo")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("class references keep short-name compatibility: %+v", refs)
	}
}

func TestFindAllReferencesExpandsAncestorsAndDescendants(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
		testSymbol("App\\Impl", analysis.SymbolKindClass, "", 1),
		{Name: "App\\Impl", Kind: analysis.SymbolKindClass, ParentName: "", FilePath: "/impl.php", Interfaces: []string{"App\\I"}},
		{Name: "App\\I::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\I", FilePath: "/i.php"},
		{Name: "App\\Impl::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Impl", FilePath: "/impl.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\I::save", 0, 0, 0, 5),
		usageSymbol("App\\Impl::save", 1, 0, 1, 5),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	for _, name := range []string{"App\\I::save", "App\\Impl::save"} {
		refs, err := storage.FindAllReferences(name)
		if err != nil {
			t.Fatalf("FindAllReferences(%s) failed: %v", name, err)
		}
		if len(refs) != 2 {
			t.Fatalf("FindAllReferences(%s) = %+v, want both interface and implementation", name, refs)
		}
	}
}

func TestFindAllReferencesDedupesDiamond(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\Base", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Left", analysis.SymbolKindClass, "App\\Base", 1),
		testSymbol("App\\Right", analysis.SymbolKindClass, "App\\Base", 2),
		{Name: "App\\Leaf", Kind: analysis.SymbolKindClass, FilePath: "/leaf.php", Interfaces: []string{"App\\Left", "App\\Right"}},
		{Name: "App\\Base::run", Kind: analysis.SymbolKindMethod, ParentName: "App\\Base", FilePath: "/base.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\Leaf::run", 0, 0, 0, 5),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}

	refs, err := storage.FindAllReferences("App\\Base::run")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("diamond expansion must dedupe by position: %+v", refs)
	}
}

func TestFindMemberDefinitionPrefersNearest(t *testing.T) {
	storage := newNavigationStorage(t)

	c := testSymbol("App\\C", analysis.SymbolKindClass, "App\\P", 0)
	c.Interfaces = []string{"App\\I"}
	if err := storage.IndexSymbols([]analysis.Symbol{
		c,
		testSymbol("App\\P", analysis.SymbolKindClass, "", 1),
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 2),
		testSymbol("App\\T", analysis.SymbolKindTrait, "", 3),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T", FilePath: "/c.php"},
		{Name: "App\\C::own", Kind: analysis.SymbolKindMethod, ParentName: "App\\C", FilePath: "/c.php"},
		{Name: "App\\P::inherited", Kind: analysis.SymbolKindMethod, ParentName: "App\\P", FilePath: "/p.php"},
		{Name: "App\\I::contract", Kind: analysis.SymbolKindMethod, ParentName: "App\\I", FilePath: "/i.php"},
		{Name: "App\\T::fromTrait", Kind: analysis.SymbolKindMethod, ParentName: "App\\T", FilePath: "/t.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	cases := map[string]string{
		"own":       "App\\C::own",
		"inherited": "App\\P::inherited",
		"contract":  "App\\I::contract",
		"fromTrait": "App\\T::fromTrait",
	}
	for member, want := range cases {
		info, err := storage.FindMemberDefinition("App\\C", member)
		if err != nil {
			t.Fatalf("FindMemberDefinition(%s) failed: %v", member, err)
		}
		if info == nil || info.Name != want {
			t.Fatalf("FindMemberDefinition(%s) = %+v, want %s", member, info, want)
		}
	}
}

func TestMemberFamilyStaysInsideTypeFamily(t *testing.T) {
	storage := newNavigationStorage(t)

	base := testSymbol("App\\Base", analysis.SymbolKindClass, "", 0)
	base.Interfaces = []string{"App\\I"}
	child := testSymbol("App\\Child", analysis.SymbolKindClass, "App\\Base", 1)
	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
		base,
		child,
		testSymbol("App\\Sibling", analysis.SymbolKindClass, "", 2),
		testSymbol("App\\Trait", analysis.SymbolKindTrait, "", 3),
		{Name: "App\\Base", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\Trait", FilePath: "/base.php"},
		{Name: "App\\I::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\I", FilePath: "/i.php"},
		{Name: "App\\Base::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Base", FilePath: "/base.php"},
		{Name: "App\\Child::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Child", FilePath: "/child.php"},
		{Name: "App\\Sibling::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Sibling", FilePath: "/sibling.php"},
		{Name: "App\\Trait::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Trait", FilePath: "/trait.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	family, err := storage.MemberFamily("App\\Base", "save")
	if err != nil {
		t.Fatalf("MemberFamily failed: %v", err)
	}
	names := map[string]bool{}
	for _, info := range family {
		names[info.ParentName] = true
	}
	for _, want := range []string{"App\\Base", "App\\Child", "App\\I", "App\\Trait"} {
		if !names[want] {
			t.Errorf("family missing %s: %+v", want, family)
		}
	}
	if names["App\\Sibling"] {
		t.Errorf("family includes unrelated sibling: %+v", family)
	}
}

func TestFindAllReferencesExcludesStubOriginUsages(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\Base", analysis.SymbolKindClass, "", 0),
		{Name: "App\\Base::run", Kind: analysis.SymbolKindMethod, ParentName: "App\\Base", FilePath: "/ws/Base.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	workspaceUsage := usageSymbol("App\\Base::run", 0, 0, 0, 5)
	workspaceUsage.FilePath = "/ws/Caller.php"
	stubUsage := usageSymbol("App\\Base::run", 0, 0, 0, 5)
	stubUsage.FilePath = "/stubs/Base.php"

	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/ws/Caller.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{workspaceUsage}},
		{FilePath: "/stubs/Base.php", MtimeNs: 1, Size: 1, Origin: OriginStub.String(), OriginRoot: "/stubs", Symbols: []analysis.Symbol{stubUsage}},
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	refs, err := storage.FindAllReferences("App\\Base::run")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	if len(refs) != 1 || refs[0].FilePath != "/ws/Caller.php" {
		t.Fatalf("FindAllReferences must exclude stub-origin usages, got %+v", refs)
	}
}

func TestStubOriginRowsExcludedFromUserFacingQueries(t *testing.T) {
	storage := newNavigationStorage(t)

	stubUsage := usageSymbol("Stub\\PDO::prepare", 0, 0, 0, 10)
	stubUsage.FilePath = "/stubs/PDO.php"
	workspaceUsage := usageSymbol("App\\Service::run", 0, 0, 0, 10)
	workspaceUsage.FilePath = "/ws/Service.php"

	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: OriginStub.String(), OriginRoot: "/stubs", Symbols: []analysis.Symbol{stubUsage}},
		{FilePath: "/ws/Service.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{workspaceUsage}},
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	stubUsages, err := storage.FindUsagesByFile("/stubs/PDO.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile(stub) failed: %v", err)
	}
	if len(stubUsages) != 0 {
		t.Fatalf("stub-origin usages leaked into FindUsagesByFile: %+v", stubUsages)
	}
	if u, err := storage.FindUsageAtPosition("/stubs/PDO.php", 1, 1); err != nil {
		t.Fatalf("FindUsageAtPosition(stub) failed: %v", err)
	} else if u != nil {
		t.Fatalf("stub-origin usage leaked into FindUsageAtPosition: %+v", u)
	}

	workspaceUsages, err := storage.FindUsagesByFile("/ws/Service.php")
	if err != nil {
		t.Fatalf("FindUsagesByFile(workspace) failed: %v", err)
	}
	if len(workspaceUsages) != 1 {
		t.Fatalf("workspace usages must remain visible, got %+v", workspaceUsages)
	}
}

func assertNavigationUsageNames(t *testing.T, label string, usages []UsageInfo, want ...string) {
	t.Helper()
	got := make([]string, 0, len(usages))
	for _, u := range usages {
		got = append(got, u.SymbolName)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s names = %v, want %v (rows %+v)", label, got, want, usages)
	}
}

func TestMemberFamilyDistinguishesPropertyAndMethod(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\Save", analysis.SymbolKindClass, "", 0),
		{Name: "App\\Save::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Save", FilePath: "/save.php"},
		{Name: "App\\Save::$save", Kind: analysis.SymbolKindProperty, ParentName: "App\\Save", FilePath: "/save.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	family, err := storage.MemberFamily("App\\Save", "$save")
	if err != nil {
		t.Fatalf("MemberFamily($save) failed: %v", err)
	}
	if len(family) != 1 || family[0].Name != "App\\Save::$save" {
		t.Fatalf("MemberFamily($save) = %+v, want property App\\Save::$save", family)
	}

	family, err = storage.MemberFamily("App\\Save", "save")
	if err != nil {
		t.Fatalf("MemberFamily(save) failed: %v", err)
	}
	if len(family) != 1 || family[0].Name != "App\\Save::save" {
		t.Fatalf("MemberFamily(save) = %+v, want method App\\Save::save", family)
	}
}

func TestMemberFamilyFindsAncestorMethodDeclarationForBareName(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\Base", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Child", analysis.SymbolKindClass, "App\\Base", 1),
		{Name: "App\\Base::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Base", FilePath: "/base.php"},
		{Name: "App\\Base::$save", Kind: analysis.SymbolKindProperty, ParentName: "App\\Base", FilePath: "/base.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	family, err := storage.MemberFamily("App\\Child", "save")
	if err != nil {
		t.Fatalf("MemberFamily failed: %v", err)
	}
	if len(family) != 1 || family[0].Name != "App\\Base::save" {
		t.Fatalf("MemberFamily(Child, save) = %+v, want ancestor method App\\Base::save", family)
	}
}

func TestFindMemberDefinitionDistinguishesPropertyAndMethod(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\Save", analysis.SymbolKindClass, "", 0),
		{Name: "App\\Save::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Save", FilePath: "/save.php"},
		{Name: "App\\Save::$save", Kind: analysis.SymbolKindProperty, ParentName: "App\\Save", FilePath: "/save.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	info, err := storage.FindMemberDefinition("App\\Save", "$save")
	if err != nil {
		t.Fatalf("FindMemberDefinition($save) failed: %v", err)
	}
	if info == nil || info.Name != "App\\Save::$save" {
		t.Fatalf("FindMemberDefinition($save) = %+v, want App\\Save::$save", info)
	}

	info, err = storage.FindMemberDefinition("App\\Save", "save")
	if err != nil {
		t.Fatalf("FindMemberDefinition(save) failed: %v", err)
	}
	if info == nil || info.Name != "App\\Save::save" {
		t.Fatalf("FindMemberDefinition(save) = %+v, want App\\Save::save", info)
	}
}

func TestMemberFamilyIncludesSiblingOverrides(t *testing.T) {
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\P", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\A", analysis.SymbolKindClass, "App\\P", 1),
		testSymbol("App\\B", analysis.SymbolKindClass, "App\\P", 2),
		testSymbol("App\\Sibling", analysis.SymbolKindClass, "", 3),
		{Name: "App\\P::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\P", FilePath: "/p.php"},
		{Name: "App\\A::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\A", FilePath: "/a.php"},
		{Name: "App\\B::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\B", FilePath: "/b.php"},
		{Name: "App\\Sibling::save", Kind: analysis.SymbolKindMethod, ParentName: "App\\Sibling", FilePath: "/sibling.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	family, err := storage.MemberFamily("App\\A", "save")
	if err != nil {
		t.Fatalf("MemberFamily failed: %v", err)
	}
	got := make([]string, 0, len(family))
	for _, info := range family {
		got = append(got, info.Name)
	}
	sort.Strings(got)
	want := []string{"App\\A::save", "App\\B::save", "App\\P::save"}
	if !slices.Equal(got, want) {
		t.Fatalf("MemberFamily(A, save) = %v, want %v", got, want)
	}
}

func newMemberKindNavigationStorage(t *testing.T) *Storage {
	t.Helper()
	storage := newNavigationStorage(t)

	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Child", analysis.SymbolKindClass, "App\\C", 1),
		testSymbol("App\\Sibling", analysis.SymbolKindClass, "", 2),
		{Name: "App\\C::value", Kind: analysis.SymbolKindMethod, ParentName: "App\\C", FilePath: "/c.php"},
		{Name: "App\\C::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\C", FilePath: "/c.php"},
		{Name: "App\\Child::value", Kind: analysis.SymbolKindMethod, ParentName: "App\\Child", FilePath: "/child.php"},
		{Name: "App\\Child::$value", Kind: analysis.SymbolKindProperty, ParentName: "App\\Child", FilePath: "/child.php"},
		{Name: "App\\Sibling::value", Kind: analysis.SymbolKindMethod, ParentName: "App\\Sibling", FilePath: "/sibling.php"},
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/x.php", []analysis.Symbol{
		usageSymbol("App\\C::value", 0, 0, 0, 1),
		usageSymbol("\\App\\C::value", 1, 0, 1, 1),
		usageSymbol("App\\C::$value", 2, 0, 2, 1),
		usageSymbol("\\App\\C::$value", 3, 0, 3, 1),
		usageSymbol("App\\Child::value", 4, 0, 4, 1),
		usageSymbol("App\\Child::$value", 5, 0, 5, 1),
		usageSymbol("App\\Sibling::value", 6, 0, 6, 1),
	}); err != nil {
		t.Fatalf("ReplaceFileUsages failed: %v", err)
	}
	return storage
}

func TestFindReferencesSeparatesMethodAndPropertyMembers(t *testing.T) {
	storage := newMemberKindNavigationStorage(t)

	refs, err := storage.FindReferences("App\\C::value")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindReferences(App\\C::value)", refs,
		"App\\C::value", "\\App\\C::value")

	refs, err = storage.FindReferences("app\\c::VALUE")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindReferences(app\\c::VALUE)", refs,
		"App\\C::value", "\\App\\C::value")

	refs, err = storage.FindReferences("App\\C::$value")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindReferences(App\\C::$value)", refs,
		"App\\C::$value", "\\App\\C::$value")

	refs, err = storage.FindReferences("App\\C::$VALUE")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("property references must be case-sensitive: %+v", refs)
	}
}

func TestFindAllReferencesSeparatesMembersAndIncludesLeadingBackslash(t *testing.T) {
	storage := newMemberKindNavigationStorage(t)

	refs, err := storage.FindAllReferences("App\\C::value")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindAllReferences(App\\C::value)", refs,
		"App\\C::value", "\\App\\C::value", "App\\Child::value")

	refs, err = storage.FindAllReferences("app\\c::VALUE")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindAllReferences(app\\c::VALUE)", refs,
		"App\\C::value", "\\App\\C::value", "App\\Child::value")

	refs, err = storage.FindAllReferences("App\\C::$value")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	assertNavigationUsageNames(t, "FindAllReferences(App\\C::$value)", refs,
		"App\\C::$value", "\\App\\C::$value", "App\\Child::$value")

	refs, err = storage.FindAllReferences("App\\C::$VALUE")
	if err != nil {
		t.Fatalf("FindAllReferences failed: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("property references must be case-sensitive: %+v", refs)
	}
}
