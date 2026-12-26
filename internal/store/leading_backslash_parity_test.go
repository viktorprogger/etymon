package store

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// leadingBackslashRelationNames checks the exact set of symbol names returned
// by a relation lookup, ignoring row order. Local helper names share the
// leadingBackslash prefix so they cannot collide with existing test helpers.
func leadingBackslashRelationNames(t *testing.T, label string, lookup func() ([]SymbolInfo, error), want ...string) {
	t.Helper()
	got, err := lookup()
	if err != nil {
		t.Fatalf("%s failed: %v", label, err)
	}
	names := make([]string, 0, len(got))
	for _, sym := range got {
		names = append(names, sym.Name)
	}
	sort.Strings(names)
	wantNames := append([]string(nil), want...)
	sort.Strings(wantNames)
	if !slices.Equal(names, wantNames) {
		t.Errorf("%s names = %v, want %v (rows %+v)", label, names, wantNames, got)
	}
}

// TestLeadingBackslashStoreParitySymbolMetadata pins parity between the SQL
// Lookup oracle and SnapshotLookup for symbol metadata queried with a leading
// global namespace separator.
func TestLeadingBackslashStoreParitySymbolMetadata(t *testing.T) {
	storage := newSnapshotStorage(t)

	foo := snapshotSymbol("App\\Foo", analysis.SymbolKindClass, "", 0)
	foo.TemplateParams = analysis.ParseTemplateParams("T")
	foo.TemplateArgs = "App\\Base"
	ctor := snapshotSymbol("App\\Foo::__construct", analysis.SymbolKindMethod, "App\\Foo", 1)
	ctor.ParamTypes = "$x=int;$y=string"

	if err := storage.IndexSymbols([]analysis.Symbol{foo, ctor}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	for _, query := range []string{"App\\Foo", "\\App\\Foo"} {
		t.Run("template_params/"+query, func(t *testing.T) {
			checkString(t, "TemplateParamsOf("+query+")",
				snap.TemplateParamsOf(query).String(),
				oracle.TemplateParamsOf(query).String(),
				"T")
		})
		t.Run("template_args/"+query, func(t *testing.T) {
			checkString(t, "TemplateArgsOf("+query+")",
				templateArgsText(snap.TemplateArgsOf(query)),
				templateArgsText(oracle.TemplateArgsOf(query)),
				"App\\Base")
		})
	}

	for _, query := range []string{"App\\Foo::__construct", "\\App\\Foo::__construct"} {
		t.Run("param_types/"+query, func(t *testing.T) {
			checkString(t, "ParamTypesOf("+query+")",
				callParamsText(snap.ParamTypesOf(query)),
				callParamsText(oracle.ParamTypesOf(query)),
				"$x=int;$y=string")
		})
	}
}

// TestLeadingBackslashStoreParityFunctionReturnType pins SQL/Snapshot parity
// for function return-type lookups whose argument starts with a leading
// backslash.
func TestLeadingBackslashStoreParityFunctionReturnType(t *testing.T) {
	storage := newSnapshotStorage(t)

	helper := snapshotSymbol("App\\helper", analysis.SymbolKindFunction, "", 0)
	helper.ReturnType = analysis.ParseCanonicalType("int")
	if err := storage.IndexSymbols([]analysis.Symbol{helper}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	for _, query := range []string{"App\\helper", "app\\HELPER", "\\App\\helper", "\\app\\HELPER"} {
		t.Run(query, func(t *testing.T) {
			got, gotOK := snap.FunctionReturnType(query)
			oracleGot, oracleOK := oracle.FunctionReturnType(query)
			checkType(t, "FunctionReturnType("+query+")", got, gotOK, oracleGot, oracleOK, "int", true)
		})
	}
}

// TestLeadingBackslashStoreParityDirectRelations pins normalization of
// leading-backslash arguments for the direct relation lookup APIs.
func TestLeadingBackslashStoreParityDirectRelations(t *testing.T) {
	storage := newNavigationStorage(t)

	impl := testSymbol("App\\Impl", analysis.SymbolKindClass, "", 1)
	impl.Interfaces = []string{"App\\I"}
	if err := storage.IndexSymbols([]analysis.Symbol{
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
		impl,
		testSymbol("App\\Base", analysis.SymbolKindClass, "", 2),
		testSymbol("App\\Child", analysis.SymbolKindClass, "App\\Base", 3),
		testSymbol("App\\I::work", analysis.SymbolKindMethod, "App\\I", 4),
		testSymbol("App\\Impl::work", analysis.SymbolKindMethod, "App\\Impl", 5),
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	cases := []struct {
		label  string
		lookup func() ([]SymbolInfo, error)
		want   []string
	}{
		{
			label:  "FindImplementations(App\\I)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindImplementations("App\\I") },
			want:   []string{"App\\Impl"},
		},
		{
			label:  "FindImplementations(\\App\\I)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindImplementations("\\App\\I") },
			want:   []string{"App\\Impl"},
		},
		{
			label:  "FindInterfacesImplementedByClass(App\\Impl)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindInterfacesImplementedByClass("App\\Impl") },
			want:   []string{"App\\I"},
		},
		{
			label:  "FindInterfacesImplementedByClass(\\App\\Impl)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindInterfacesImplementedByClass("\\App\\Impl") },
			want:   []string{"App\\I"},
		},
		{
			label:  "FindChildren(App\\Base)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindChildren("App\\Base") },
			want:   []string{"App\\Child"},
		},
		{
			label:  "FindChildren(\\App\\Base)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindChildren("\\App\\Base") },
			want:   []string{"App\\Child"},
		},
		{
			label:  "FindParents(App\\Child)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindParents("App\\Child") },
			want:   []string{"App\\Base"},
		},
		{
			label:  "FindParents(\\App\\Child)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindParents("\\App\\Child") },
			want:   []string{"App\\Base"},
		},
		{
			label: "FindMethodInterfaceImplementation(App\\I::work, App\\Impl)",
			lookup: func() ([]SymbolInfo, error) {
				return storage.FindMethodInterfaceImplementation("App\\I::work", "App\\Impl")
			},
			want: []string{"App\\I::work"},
		},
		{
			label: "FindMethodInterfaceImplementation(\\App\\I::work, App\\Impl)",
			lookup: func() ([]SymbolInfo, error) {
				return storage.FindMethodInterfaceImplementation("\\App\\I::work", "App\\Impl")
			},
			want: []string{"App\\I::work"},
		},
		{
			label: "FindMethodInterfaceImplementation(App\\I::work, \\App\\Impl)",
			lookup: func() ([]SymbolInfo, error) {
				return storage.FindMethodInterfaceImplementation("App\\I::work", "\\App\\Impl")
			},
			want: []string{"App\\I::work"},
		},
		{
			label: "FindMethodInterfaceImplementation(\\App\\I::work, \\App\\Impl)",
			lookup: func() ([]SymbolInfo, error) {
				return storage.FindMethodInterfaceImplementation("\\App\\I::work", "\\App\\Impl")
			},
			want: []string{"App\\I::work"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			leadingBackslashRelationNames(t, tc.label, tc.lookup, tc.want...)
		})
	}
}

// TestLeadingBackslashStoreParityWriteNormalization pins the write-side
// normalization contract (IndexFormatVersion 30): declarations, relations,
// trait adaptations, and file dependencies written with a leading global
// namespace separator are stored canonical so relation reads can use the
// *_lower indexes without read-side CASE normalization.
func TestLeadingBackslashStoreParityWriteNormalization(t *testing.T) {
	storage := newNavigationStorage(t)

	base := testSymbol("\\App\\NormBase", analysis.SymbolKindClass, "", 0)
	child := testSymbol("\\App\\NormChild", analysis.SymbolKindClass, "\\App\\NormBase", 1)
	iface := testSymbol("\\App\\NormIface", analysis.SymbolKindInterface, "", 2)
	impl := testSymbol("\\App\\NormImpl", analysis.SymbolKindClass, "", 3)
	impl.Interfaces = []string{"\\App\\NormIface"}
	trait := testSymbol("\\App\\NormTrait", analysis.SymbolKindTrait, "", 4)
	traitUser := testSymbol("\\App\\NormUser", analysis.SymbolKindClass, "", 5)
	traitUse := analysis.Symbol{
		Name:       "\\App\\NormUser",
		Kind:       analysis.SymbolKindTraitUse,
		ParentName: "\\App\\NormTrait",
		FilePath:   "/test.php",
	}
	alias := traitAliasSymbol("\\App\\NormUser", "\\App\\NormTrait", "foo", "bar", "", false)
	alias.FilePath = "/test.php"

	if err := storage.IndexSymbols([]analysis.Symbol{base, child, iface, impl, trait, traitUser, traitUse, alias}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	// No persisted relation, declaration, or dependency column may keep a
	// leading global namespace separator.
	for _, query := range []string{
		`SELECT name FROM symbols`,
		`SELECT COALESCE(parent_name, '') FROM symbols`,
		`SELECT child_name FROM inheritance`,
		`SELECT parent_name FROM inheritance`,
		`SELECT class_name FROM implementations`,
		`SELECT interface_name FROM implementations`,
		`SELECT class_name FROM trait_uses`,
		`SELECT trait_name FROM trait_uses`,
		`SELECT class_name FROM trait_aliases`,
		`SELECT trait_name FROM trait_aliases`,
		`SELECT dep_fqcn FROM file_deps`,
	} {
		rows, err := storage.DB().Query(query)
		if err != nil {
			t.Fatalf("query %q failed: %v", query, err)
		}
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				rows.Close()
				t.Fatalf("scan %q failed: %v", query, err)
			}
			if strings.HasPrefix(value, "\\") {
				rows.Close()
				t.Errorf("query %q stored unnormalized value %q", query, value)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("iterate %q failed: %v", query, err)
		}
		rows.Close()
	}

	cases := []struct {
		label  string
		lookup func() ([]SymbolInfo, error)
		want   []string
	}{
		{
			label:  "FindParents(App\\NormChild)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindParents("App\\NormChild") },
			want:   []string{"App\\NormBase"},
		},
		{
			label:  "FindChildren(App\\NormBase)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindChildren("App\\NormBase") },
			want:   []string{"App\\NormChild"},
		},
		{
			label:  "FindInterfacesImplementedByClass(App\\NormImpl)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindInterfacesImplementedByClass("App\\NormImpl") },
			want:   []string{"App\\NormIface"},
		},
		{
			label:  "FindImplementations(App\\NormIface)",
			lookup: func() ([]SymbolInfo, error) { return storage.FindImplementations("App\\NormIface") },
			want:   []string{"App\\NormImpl"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			leadingBackslashRelationNames(t, tc.label, tc.lookup, tc.want...)
		})
	}

	adaptations, err := storage.TraitAdaptations("App\\NormUser")
	if err != nil {
		t.Fatalf("TraitAdaptations failed: %v", err)
	}
	if len(adaptations) != 1 || adaptations[0].TraitName != "App\\NormTrait" || adaptations[0].AliasName != "bar" {
		t.Fatalf("TraitAdaptations = %+v, want one canonical App\\NormTrait alias bar row", adaptations)
	}
}
