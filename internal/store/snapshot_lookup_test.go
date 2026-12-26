package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// The tests in this file are black-box parity tests for SnapshotLookup against
// the SQL-backed Lookup oracle. Fixtures are seeded only through exported
// Storage APIs.

func newSnapshotStorage(t *testing.T) *Storage {
	t.Helper()
	storage, err := NewStorage(filepath.Join(t.TempDir(), "snapshot.db"))
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	return storage
}

func mustSnapshot(t *testing.T, storage *Storage) *SnapshotLookup {
	t.Helper()
	snap, err := NewSnapshotLookup(storage)
	if err != nil {
		t.Fatalf("NewSnapshotLookup failed: %v", err)
	}
	return snap
}

func snapshotSymbol(name string, kind analysis.SymbolKind, parent string, line int) analysis.Symbol {
	return analysis.Symbol{
		Name:       name,
		Kind:       kind,
		ParentName: parent,
		FilePath:   "/fixture.php",
		Range: analysis.Range{
			StartPoint: analysis.Point{Row: line, Column: 0},
			EndPoint:   analysis.Point{Row: line, Column: 5},
		},
	}
}

func snapshotFileSymbols(path string, origin Origin, symbols ...analysis.Symbol) FileSymbols {
	for i := range symbols {
		symbols[i].FilePath = path
	}
	file := FileSymbols{
		FilePath: path,
		MtimeNs:  1,
		Size:     1,
		Symbols:  symbols,
		Origin:   origin.String(),
	}
	if origin.IsStub() {
		file.OriginRoot = "/stubs"
	}
	return file
}

func checkType(t *testing.T, label string, got analysis.Type, gotOK bool, oracle analysis.Type, oracleOK bool, want string, wantOK bool) {
	t.Helper()
	if gotOK != oracleOK || got.String() != oracle.String() {
		t.Errorf("%s: snapshot = (%q, %v), SQL oracle = (%q, %v)", label, got.String(), gotOK, oracle.String(), oracleOK)
	}
	if gotOK != wantOK || got.String() != want {
		t.Errorf("%s: snapshot = (%q, %v), want (%q, %v)", label, got.String(), gotOK, want, wantOK)
	}
}

func checkBool(t *testing.T, label string, got, oracle, want bool) {
	t.Helper()
	if got != oracle {
		t.Errorf("%s: snapshot = %v, SQL oracle = %v", label, got, oracle)
	}
	if got != want {
		t.Errorf("%s: snapshot = %v, want %v", label, got, want)
	}
}

func checkString(t *testing.T, label, got, oracle, want string) {
	t.Helper()
	if got != oracle {
		t.Errorf("%s: snapshot = %q, SQL oracle = %q", label, got, oracle)
	}
	if got != want {
		t.Errorf("%s: snapshot = %q, want %q", label, got, want)
	}
}

func templateArgsText(args analysis.TemplateArgs) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = arg.String()
	}
	return strings.Join(parts, ";")
}

func callParamsText(params []analysis.CallParam) string {
	parts := make([]string, len(params))
	for i, param := range params {
		parts[i] = param.Name
		if !param.Type.IsUnknown() {
			parts[i] += "=" + param.Type.String()
		}
	}
	return strings.Join(parts, ";")
}

func checkStringOK(t *testing.T, label, got string, gotOK bool, oracle string, oracleOK bool, want string, wantOK bool) {
	t.Helper()
	if got != oracle || gotOK != oracleOK {
		t.Errorf("%s: snapshot = (%q, %v), SQL oracle = (%q, %v)", label, got, gotOK, oracle, oracleOK)
	}
	if got != want || gotOK != wantOK {
		t.Errorf("%s: snapshot = (%q, %v), want (%q, %v)", label, got, gotOK, want, wantOK)
	}
}

func checkOwner(t *testing.T, label, owner, declared string, ok bool, oracleOwner, oracleDeclared string, oracleOK bool, wantOwner, wantDeclared string, wantOK bool) {
	t.Helper()
	if owner != oracleOwner || declared != oracleDeclared || ok != oracleOK {
		t.Errorf("%s: snapshot = (%q, %q, %v), SQL oracle = (%q, %q, %v)",
			label, owner, declared, ok, oracleOwner, oracleDeclared, oracleOK)
	}
	if owner != wantOwner || declared != wantDeclared || ok != wantOK {
		t.Errorf("%s: snapshot = (%q, %q, %v), want (%q, %q, %v)",
			label, owner, declared, ok, wantOwner, wantDeclared, wantOK)
	}
}

func sameStringSet(a, b []string) bool {
	set := func(names []string) []string {
		seen := make(map[string]bool, len(names))
		out := make([]string, 0, len(names))
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
		sort.Strings(out)
		return out
	}
	as, bs := set(a), set(b)
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

func checkAncestors(t *testing.T, label string, got []string, gotOK bool, oracle []string, oracleOK bool, want []string) []string {
	t.Helper()
	if gotOK != oracleOK {
		t.Errorf("%s: Ancestors ok = %v, SQL oracle ok = %v", label, gotOK, oracleOK)
	}
	if !sameStringSet(got, oracle) {
		t.Errorf("%s: Ancestors = %v, SQL oracle = %v", label, got, oracle)
	}
	if want != nil && !sameStringSet(got, want) {
		t.Errorf("%s: Ancestors = %v, want set %v", label, got, want)
	}
	return got
}

func TestSnapshotLookupEmptyStorage(t *testing.T) {
	storage := newSnapshotStorage(t)
	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	const class = "App\\Missing"

	gotType, gotOK := snap.MethodReturnType(class, "method")
	oracleType, oracleOK := oracle.MethodReturnType(class, "method")
	checkType(t, "MethodReturnType missing", gotType, gotOK, oracleType, oracleOK, "", false)

	gotType, gotOK = snap.PropertyType(class, "prop")
	oracleType, oracleOK = oracle.PropertyType(class, "prop")
	checkType(t, "PropertyType missing", gotType, gotOK, oracleType, oracleOK, "", false)

	gotType, gotOK = snap.FunctionReturnType("App\\missingFunction")
	oracleType, oracleOK = oracle.FunctionReturnType("App\\missingFunction")
	checkType(t, "FunctionReturnType missing", gotType, gotOK, oracleType, oracleOK, "", false)

	checkBool(t, "HasMethod missing", snap.HasMethod(class, "method"), oracle.HasMethod(class, "method"), false)
	checkBool(t, "HasProperty missing", snap.HasProperty(class, "prop"), oracle.HasProperty(class, "prop"), false)

	owner, declared, ok := snap.MethodOwner(class, "method")
	oracleOwner, oracleDeclared, oracleOK := oracle.MethodOwner(class, "method")
	checkOwner(t, "MethodOwner missing", owner, declared, ok, oracleOwner, oracleDeclared, oracleOK, "", "", false)

	propOwner, propOK := snap.PropertyOwner(class, "prop")
	oraclePropOwner, oraclePropOK := oracle.PropertyOwner(class, "prop")
	checkStringOK(t, "PropertyOwner missing", propOwner, propOK, oraclePropOwner, oraclePropOK, "", false)

	parent, parentOK := snap.ParentClass(class)
	oracleParent, oracleParentOK := oracle.ParentClass(class)
	checkStringOK(t, "ParentClass missing", parent, parentOK, oracleParent, oracleParentOK, "", false)

	ancestors, ancestorsOK := snap.Ancestors(class)
	oracleAncestors, oracleAncestorsOK := oracle.Ancestors(class)
	checkAncestors(t, "Ancestors missing", ancestors, ancestorsOK, oracleAncestors, oracleAncestorsOK, nil)

	checkString(t, "TemplateParamsOf missing", snap.TemplateParamsOf(class).String(), oracle.TemplateParamsOf(class).String(), "")
	checkString(t, "TemplateArgsOf missing", templateArgsText(snap.TemplateArgsOf(class)), templateArgsText(oracle.TemplateArgsOf(class)), "")
	checkString(t, "ParamTypesOf missing", callParamsText(snap.ParamTypesOf(class)), callParamsText(oracle.ParamTypesOf(class)), "")
}

func TestSnapshotLookupMembersAndTypes(t *testing.T) {
	storage := newSnapshotStorage(t)

	classSym := func(name, parent string, line int, interfaces ...string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindClass, parent, line)
		s.Interfaces = interfaces
		return s
	}
	method := func(name, parent string, line int, ret string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindMethod, parent, line)
		if ret != "" {
			s.ReturnType = analysis.ParseCanonicalType(ret)
		}
		return s
	}
	property := func(name, parent string, line int, typ string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindProperty, parent, line)
		if typ != "" {
			s.DeclaredType = analysis.ParseCanonicalType(typ)
		}
		return s
	}
	function := func(name string, line int, ret string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindFunction, "", line)
		if ret != "" {
			s.ReturnType = analysis.ParseCanonicalType(ret)
		}
		return s
	}

	symbols := []analysis.Symbol{
		classSym("App\\Grand", "", 0),
		classSym("App\\Parent", "App\\Grand", 1),
		classSym("App\\Child", "App\\Parent", 2, "App\\Iface"),
		snapshotSymbol("App\\Iface", analysis.SymbolKindInterface, "", 3),
		snapshotSymbol("App\\Trait", analysis.SymbolKindTrait, "", 4),
		snapshotSymbol("App\\Child", analysis.SymbolKindTraitUse, "App\\Trait", 5),
		method("App\\Parent::inherited", "App\\Parent", 10, "App\\FromParent"),
		method("App\\Iface::contract", "App\\Iface", 11, "string"),
		method("App\\Trait::shared", "App\\Trait", 12, "int"),
		method("App\\Child::Own", "App\\Child", 13, "float"),
		method("App\\Child::emptyRet", "App\\Child", 14, ""),
		property("App\\Child::$prop", "App\\Child", 20, "App\\PropType"),
		property("App\\Child::$untyped", "App\\Child", 21, ""),
		property("App\\Parent::$inheritedProp", "App\\Parent", 22, "int"),
		function("App\\helper", 30, "App\\HelperReturn"),
		function("App\\noReturn", 31, ""),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	methodCases := []struct {
		name, class, member, want string
		wantOK, wantHas           bool
	}{
		{"own case-insensitive", "app\\child", "own", "float", true, true},
		{"inherited parent", "App\\Child", "INHERITED", "App\\FromParent", true, true},
		{"inherited interface", "App\\Child", "contract", "string", true, true},
		{"inherited trait", "App\\Child", "shared", "int", true, true},
		{"missing", "App\\Child", "nope", "", false, false},
		{"empty return", "App\\Child", "emptyRet", "", false, true},
	}
	for _, tc := range methodCases {
		t.Run("method/"+tc.name, func(t *testing.T) {
			got, ok := snap.MethodReturnType(tc.class, tc.member)
			oracleGot, oracleOK := oracle.MethodReturnType(tc.class, tc.member)
			checkType(t, "MethodReturnType("+tc.class+","+tc.member+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
			checkBool(t, "HasMethod("+tc.class+","+tc.member+")", snap.HasMethod(tc.class, tc.member), oracle.HasMethod(tc.class, tc.member), tc.wantHas)
		})
	}

	propertyCases := []struct {
		name, prop, want string
		wantTypeOK       bool
		wantHas          bool
	}{
		{"own", "prop", "App\\PropType", true, true},
		{"case-sensitive", "Prop", "", false, false},
		{"inherited", "inheritedProp", "int", true, true},
		{"untyped", "untyped", "", false, true},
	}
	for _, tc := range propertyCases {
		t.Run("property/"+tc.name, func(t *testing.T) {
			got, ok := snap.PropertyType("App\\Child", tc.prop)
			oracleGot, oracleOK := oracle.PropertyType("App\\Child", tc.prop)
			checkType(t, "PropertyType("+tc.prop+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantTypeOK)
			checkBool(t, "HasProperty("+tc.prop+")", snap.HasProperty("App\\Child", tc.prop), oracle.HasProperty("App\\Child", tc.prop), tc.wantHas)
		})
	}

	functionCases := []struct {
		name, function, want string
		wantOK               bool
	}{
		{"case-insensitive", "app\\HELPER", "App\\HelperReturn", true},
		{"missing", "App\\missing", "", false},
		{"empty return", "App\\noReturn", "", false},
	}
	for _, tc := range functionCases {
		t.Run("function/"+tc.name, func(t *testing.T) {
			got, ok := snap.FunctionReturnType(tc.function)
			oracleGot, oracleOK := oracle.FunctionReturnType(tc.function)
			checkType(t, "FunctionReturnType("+tc.function+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
		})
	}

	ownerCases := []struct {
		name, class, member, wantOwner, wantDeclared string
		wantOK                                       bool
	}{
		{"own", "App\\Child", "Own", "App\\Child", "Own", true},
		{"inherited", "App\\Child", "INHERITED", "App\\Parent", "inherited", true},
		{"trait", "App\\Child", "shared", "App\\Trait", "shared", true},
		{"missing", "App\\Child", "nope", "", "", false},
	}
	for _, tc := range ownerCases {
		t.Run("method-owner/"+tc.name, func(t *testing.T) {
			owner, declared, ok := snap.MethodOwner(tc.class, tc.member)
			oracleOwner, oracleDeclared, oracleOK := oracle.MethodOwner(tc.class, tc.member)
			checkOwner(t, "MethodOwner("+tc.class+","+tc.member+")", owner, declared, ok, oracleOwner, oracleDeclared, oracleOK, tc.wantOwner, tc.wantDeclared, tc.wantOK)
		})
	}

	propertyOwnerCases := []struct {
		name, prop, want string
		wantOK           bool
	}{
		{"own", "prop", "App\\Child", true},
		{"inherited", "inheritedProp", "App\\Parent", true},
		{"case-sensitive", "Prop", "", false},
		{"missing", "nope", "", false},
	}
	for _, tc := range propertyOwnerCases {
		t.Run("property-owner/"+tc.name, func(t *testing.T) {
			got, ok := snap.PropertyOwner("App\\Child", tc.prop)
			oracleGot, oracleOK := oracle.PropertyOwner("App\\Child", tc.prop)
			checkStringOK(t, "PropertyOwner("+tc.prop+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
		})
	}
}

func TestSnapshotLookupParentAndAncestors(t *testing.T) {
	storage := newSnapshotStorage(t)

	child := snapshotSymbol("App\\Child", analysis.SymbolKindClass, "App\\Parent", 2)
	child.Interfaces = []string{"App\\Iface"}
	symbols := []analysis.Symbol{
		snapshotSymbol("App\\Grand", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("App\\Parent", analysis.SymbolKindClass, "App\\Grand", 1),
		child,
		snapshotSymbol("App\\Iface", analysis.SymbolKindInterface, "", 3),
		snapshotSymbol("App\\Trait", analysis.SymbolKindTrait, "", 4),
		snapshotSymbol("App\\Child", analysis.SymbolKindTraitUse, "App\\Trait", 5),
		snapshotSymbol("App\\A", analysis.SymbolKindClass, "App\\B", 10),
		snapshotSymbol("App\\B", analysis.SymbolKindClass, "App\\A", 11),
	}
	const chainLen = maxGraphDepth + 10
	for i := 0; i < chainLen; i++ {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("App\\C%d", i-1)
		}
		symbols = append(symbols, snapshotSymbol(fmt.Sprintf("App\\C%d", i), analysis.SymbolKindClass, parent, 100+i))
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	parentCases := []struct {
		class, want string
		wantOK      bool
	}{
		{"App\\Child", "App\\Parent", true},
		{"App\\Parent", "App\\Grand", true},
		{"App\\Grand", "", false},
		{"App\\Missing", "", false},
	}
	for _, tc := range parentCases {
		t.Run("parent/"+tc.class, func(t *testing.T) {
			got, ok := snap.ParentClass(tc.class)
			oracleGot, oracleOK := oracle.ParentClass(tc.class)
			checkStringOK(t, "ParentClass("+tc.class+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
		})
	}

	t.Run("ancestors", func(t *testing.T) {
		got, ok := snap.Ancestors("App\\Child")
		oracleGot, oracleOK := oracle.Ancestors("App\\Child")
		checkAncestors(t, "Ancestors(Child)", got, ok, oracleGot, oracleOK,
			[]string{"App\\Child", "App\\Parent", "App\\Grand", "App\\Iface", "App\\Trait"})
	})

	t.Run("cycle", func(t *testing.T) {
		got, ok := snap.Ancestors("App\\A")
		oracleGot, oracleOK := oracle.Ancestors("App\\A")
		checkAncestors(t, "Ancestors(cycle A)", got, ok, oracleGot, oracleOK, []string{"App\\A", "App\\B"})
	})

	t.Run("depth cap", func(t *testing.T) {
		deep := fmt.Sprintf("App\\C%d", chainLen-1)
		got, ok := snap.Ancestors(deep)
		oracleGot, oracleOK := oracle.Ancestors(deep)
		got = checkAncestors(t, "Ancestors(depth cap)", got, ok, oracleGot, oracleOK, nil)
		if len(got) > maxGraphDepth+1 {
			t.Errorf("Ancestors(%s) returned %d entries, depth cap allows at most %d", deep, len(got), maxGraphDepth+1)
		}
	})

	t.Run("missing", func(t *testing.T) {
		got, ok := snap.Ancestors("App\\Missing")
		oracleGot, oracleOK := oracle.Ancestors("App\\Missing")
		checkAncestors(t, "Ancestors(missing)", got, ok, oracleGot, oracleOK, nil)
	})
}

func TestSnapshotLookupTraitAdaptations(t *testing.T) {
	storage := newSnapshotStorage(t)

	method := func(name, parent string, line int, ret string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindMethod, parent, line)
		s.ReturnType = analysis.ParseCanonicalType(ret)
		return s
	}
	symbols := []analysis.Symbol{
		snapshotSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("App\\A", analysis.SymbolKindTrait, "", 1),
		snapshotSymbol("App\\B", analysis.SymbolKindTrait, "", 2),
		snapshotSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\A", 3),
		snapshotSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\B", 4),
		method("App\\A::foo", "App\\A", 10, "int"),
		method("App\\B::foo", "App\\B", 11, "string"),
		traitAliasSymbol("App\\C", "App\\B", "foo", "bar", "", false),
		traitAliasSymbol("App\\C", "App\\A", "foo", "", "", true),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	methodCases := []struct {
		name, member, want string
		wantOK             bool
	}{
		{"insteadof picks winner", "foo", "string", true},
		{"alias", "bar", "string", true},
		{"alias case-insensitive", "BAR", "string", true},
		{"missing alias", "nope", "", false},
	}
	for _, tc := range methodCases {
		t.Run("method/"+tc.name, func(t *testing.T) {
			got, ok := snap.MethodReturnType("App\\C", tc.member)
			oracleGot, oracleOK := oracle.MethodReturnType("App\\C", tc.member)
			checkType(t, "MethodReturnType(C,"+tc.member+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
		})
	}

	ownerCases := []struct {
		name, member, wantOwner, wantDeclared string
		wantOK                                bool
	}{
		{"insteadof owner", "foo", "App\\B", "foo", true},
		{"alias owner", "bar", "App\\B", "foo", true},
		{"alias owner case-insensitive", "BAR", "App\\B", "foo", true},
		{"missing", "nope", "", "", false},
	}
	for _, tc := range ownerCases {
		t.Run("owner/"+tc.name, func(t *testing.T) {
			owner, declared, ok := snap.MethodOwner("App\\C", tc.member)
			oracleOwner, oracleDeclared, oracleOK := oracle.MethodOwner("App\\C", tc.member)
			checkOwner(t, "MethodOwner(C,"+tc.member+")", owner, declared, ok, oracleOwner, oracleDeclared, oracleOK, tc.wantOwner, tc.wantDeclared, tc.wantOK)
		})
	}
}

func TestSnapshotLookupTraitAliasChainAndVisibility(t *testing.T) {
	storage := newSnapshotStorage(t)

	symbols := []analysis.Symbol{
		snapshotSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("App\\D", analysis.SymbolKindClass, "App\\C", 1),
		snapshotSymbol("App\\T", analysis.SymbolKindTrait, "", 2),
		snapshotSymbol("App\\U", analysis.SymbolKindTrait, "", 3),
		snapshotSymbol("App\\C", analysis.SymbolKindTraitUse, "App\\T", 4),
		snapshotSymbol("App\\T", analysis.SymbolKindTraitUse, "App\\U", 5),
		{
			Name:       "App\\U::deep",
			Kind:       analysis.SymbolKindMethod,
			ParentName: "App\\U",
			FilePath:   "/fixture.php",
			ReturnType: analysis.ParseCanonicalType("bool"),
			Range:      analysis.Range{StartPoint: analysis.Point{Row: 10}, EndPoint: analysis.Point{Row: 10, Column: 5}},
		},
		traitAliasSymbol("App\\C", "App\\U", "deep", "first", "", false),
		traitAliasSymbol("App\\C", "App\\U", "first", "second", "", false),
		traitAliasSymbol("App\\C", "App\\U", "deep", "hidden", "private", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	methodCases := []struct {
		name, class, member, want string
		wantOK                    bool
	}{
		{"nested trait original", "App\\C", "deep", "bool", true},
		{"alias", "App\\C", "first", "bool", true},
		{"alias chain", "App\\C", "second", "bool", true},
		{"private alias on declaring class", "App\\C", "hidden", "bool", true},
		{"private alias hidden from descendant", "App\\D", "hidden", "", false},
		{"public alias visible in descendant", "App\\D", "first", "bool", true},
		{"alias chain visible in descendant", "App\\D", "second", "bool", true},
	}
	for _, tc := range methodCases {
		t.Run("method/"+tc.name, func(t *testing.T) {
			got, ok := snap.MethodReturnType(tc.class, tc.member)
			oracleGot, oracleOK := oracle.MethodReturnType(tc.class, tc.member)
			checkType(t, "MethodReturnType("+tc.class+","+tc.member+")", got, ok, oracleGot, oracleOK, tc.want, tc.wantOK)
		})
	}

	ownerCases := []struct {
		name, class, member, wantOwner, wantDeclared string
		wantOK                                       bool
	}{
		{"alias chain owner", "App\\C", "second", "App\\U", "deep", true},
		{"private alias owner", "App\\C", "hidden", "App\\U", "deep", true},
		{"descendant alias owner", "App\\D", "first", "App\\U", "deep", true},
		{"descendant private alias", "App\\D", "hidden", "", "", false},
	}
	for _, tc := range ownerCases {
		t.Run("owner/"+tc.name, func(t *testing.T) {
			owner, declared, ok := snap.MethodOwner(tc.class, tc.member)
			oracleOwner, oracleDeclared, oracleOK := oracle.MethodOwner(tc.class, tc.member)
			checkOwner(t, "MethodOwner("+tc.class+","+tc.member+")", owner, declared, ok, oracleOwner, oracleDeclared, oracleOK, tc.wantOwner, tc.wantDeclared, tc.wantOK)
		})
	}
}

func TestSnapshotLookupTemplateAndSignatureAccessors(t *testing.T) {
	storage := newSnapshotStorage(t)

	generic := snapshotSymbol("App\\Generic", analysis.SymbolKindClass, "", 0)
	generic.TemplateParams = analysis.ParseTemplateParams("T=App\\Bound;U")
	generic.TemplateArgs = "App\\Parent<App\\Foo>"
	generic.ParamTypes = "$x=int;$y=string"

	method := snapshotSymbol("App\\Generic::method", analysis.SymbolKindMethod, "App\\Generic", 1)
	method.TemplateParams = analysis.ParseTemplateParams("M")
	method.TemplateArgs = "MethodArg"
	method.ParamTypes = "$a=App\\Arg"

	helper := snapshotSymbol("App\\helper", analysis.SymbolKindFunction, "", 2)
	helper.TemplateParams = analysis.ParseTemplateParams("F=App\\Bound")
	helper.ParamTypes = "$p=bool"

	property := snapshotSymbol("App\\Generic::$prop", analysis.SymbolKindProperty, "App\\Generic", 3)
	property.TemplateParams = analysis.ParseTemplateParams("P")
	property.TemplateArgs = "PropArg"
	property.ParamTypes = "$p=int"

	if err := storage.IndexSymbols([]analysis.Symbol{generic, method, helper, property}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkSymbolMeta := func(symbol, wantParams, wantArgs, wantParamTypes string) {
		t.Helper()
		gotParams := snap.TemplateParamsOf(symbol).String()
		oracleParams := oracle.TemplateParamsOf(symbol).String()
		checkString(t, "TemplateParamsOf("+symbol+")", gotParams, oracleParams, wantParams)

		gotArgs := templateArgsText(snap.TemplateArgsOf(symbol))
		oracleArgs := templateArgsText(oracle.TemplateArgsOf(symbol))
		checkString(t, "TemplateArgsOf("+symbol+")", gotArgs, oracleArgs, wantArgs)

		gotParamTypes := callParamsText(snap.ParamTypesOf(symbol))
		oracleParamTypes := callParamsText(oracle.ParamTypesOf(symbol))
		checkString(t, "ParamTypesOf("+symbol+")", gotParamTypes, oracleParamTypes, wantParamTypes)
	}

	checkSymbolMeta("App\\Generic", "T=App\\Bound;U", "App\\Parent<App\\Foo>", "$x=int;$y=string")
	checkSymbolMeta("App\\Generic::method", "M", "MethodArg", "$a=App\\Arg")
	checkSymbolMeta("App\\helper", "F=App\\Bound", "", "$p=bool")
	// PHP class-like, method, and function names resolve case-insensitively in
	// both the snapshot and the SQL oracle.
	checkSymbolMeta("app\\generic", "T=App\\Bound;U", "App\\Parent<App\\Foo>", "$x=int;$y=string")
	checkSymbolMeta("APP\\GENERIC::METHOD", "M", "MethodArg", "$a=App\\Arg")
	checkSymbolMeta("APP\\HELPER", "F=App\\Bound", "", "$p=bool")
	// Property names stay case-sensitive while their owning class segment is
	// matched case-insensitively, matching SQL FindSymbolByName.
	checkSymbolMeta("app\\generic::$prop", "P", "PropArg", "$p=int")
	checkSymbolMeta("App\\Generic::$PROP", "", "", "")
	checkSymbolMeta("App\\Missing", "", "", "")
}

func TestSnapshotLookupStubPreferenceAndImmutability(t *testing.T) {
	storage := newSnapshotStorage(t)

	classWithMeta := func(name string, line int, params, args, paramTypes string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindClass, "", line)
		s.TemplateParams = analysis.ParseTemplateParams(params)
		s.TemplateArgs = args
		s.ParamTypes = paramTypes
		return s
	}
	methodWithMeta := func(name, parent string, line int, ret, params, args, paramTypes string) analysis.Symbol {
		s := snapshotSymbol(name, analysis.SymbolKindMethod, parent, line)
		if ret != "" {
			s.ReturnType = analysis.ParseCanonicalType(ret)
		}
		s.TemplateParams = analysis.ParseTemplateParams(params)
		s.TemplateArgs = args
		s.ParamTypes = paramTypes
		return s
	}

	stub := snapshotFileSymbols("/stubs/dup.php", OriginStub,
		classWithMeta("Dup\\Thing", 0, "C=Stub", "StubClassArg", "$c=stubClass"),
		methodWithMeta("Dup\\Thing::work", "Dup\\Thing", 1, "StubReturn", "T=Stub", "StubArg", "$x=stub"),
	)
	workspace := snapshotFileSymbols("/ws/dup.php", OriginWorkspace,
		classWithMeta("Dup\\Thing", 50, "C=Workspace", "WsClassArg", "$c=wsClass"),
		methodWithMeta("Dup\\Thing::work", "Dup\\Thing", 51, "WsReturn", "T=Workspace", "WsArg", "$x=ws"),
	)
	if err := storage.ReindexFiles([]FileSymbols{stub, workspace}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	got, ok := snap.MethodReturnType("Dup\\Thing", "work")
	oracleGot, oracleOK := oracle.MethodReturnType("Dup\\Thing", "work")
	checkType(t, "MethodReturnType stub preference", got, ok, oracleGot, oracleOK, "WsReturn", true)
	checkBool(t, "HasMethod stub preference", snap.HasMethod("Dup\\Thing", "work"), oracle.HasMethod("Dup\\Thing", "work"), true)

	owner, declared, ownerOK := snap.MethodOwner("Dup\\Thing", "work")
	oracleOwner, oracleDeclared, oracleOwnerOK := oracle.MethodOwner("Dup\\Thing", "work")
	checkOwner(t, "MethodOwner stub preference", owner, declared, ownerOK, oracleOwner, oracleDeclared, oracleOwnerOK, "Dup\\Thing", "work", true)

	checkString(t, "TemplateParamsOf method stub preference", snap.TemplateParamsOf("Dup\\Thing::work").String(), oracle.TemplateParamsOf("Dup\\Thing::work").String(), "T=Workspace")
	checkString(t, "TemplateArgsOf method stub preference", templateArgsText(snap.TemplateArgsOf("Dup\\Thing::work")), templateArgsText(oracle.TemplateArgsOf("Dup\\Thing::work")), "WsArg")
	checkString(t, "ParamTypesOf method stub preference", callParamsText(snap.ParamTypesOf("Dup\\Thing::work")), callParamsText(oracle.ParamTypesOf("Dup\\Thing::work")), "$x=ws")

	checkString(t, "TemplateParamsOf class stub preference", snap.TemplateParamsOf("Dup\\Thing").String(), oracle.TemplateParamsOf("Dup\\Thing").String(), "C=Workspace")
	checkString(t, "TemplateArgsOf class stub preference", templateArgsText(snap.TemplateArgsOf("Dup\\Thing")), templateArgsText(oracle.TemplateArgsOf("Dup\\Thing")), "WsClassArg")
	checkString(t, "ParamTypesOf class stub preference", callParamsText(snap.ParamTypesOf("Dup\\Thing")), callParamsText(oracle.ParamTypesOf("Dup\\Thing")), "$c=wsClass")

	// The snapshot is immutable: declarations indexed after construction must
	// not appear in it, while the SQL oracle sees the new state.
	late := snapshotFileSymbols("/ws/late.php", OriginWorkspace,
		classWithMeta("Dup\\Late", 70, "L=Late", "LateArg", "$l=late"),
		methodWithMeta("Dup\\Thing::late", "Dup\\Thing", 71, "LateReturn", "", "", ""),
	)
	if err := storage.ReindexFiles([]FileSymbols{late}); err != nil {
		t.Fatalf("ReindexFiles late failed: %v", err)
	}

	// The snapshot must keep its old view (absent), while the oracle proves the
	// storage really changed. These cannot use the parity helpers: a correct
	// immutable snapshot intentionally disagrees with the SQL oracle here.
	if got := snap.HasMethod("Dup\\Thing", "late"); got != false {
		t.Errorf("HasMethod after snapshot is immutable: snapshot = %v, want false", got)
	}
	if got := oracle.HasMethod("Dup\\Thing", "late"); got != true {
		t.Errorf("HasMethod after reindex: SQL oracle = %v, want true", got)
	}

	got, ok = snap.MethodReturnType("Dup\\Thing", "late")
	if ok || got.String() != "" {
		t.Errorf("MethodReturnType after snapshot is immutable: snapshot = (%q, %v), want (\"\", false)", got.String(), ok)
	}
	oracleGot, oracleOK = oracle.MethodReturnType("Dup\\Thing", "late")
	if !oracleOK || oracleGot.String() != "LateReturn" {
		t.Errorf("MethodReturnType after reindex: SQL oracle = (%q, %v), want (\"LateReturn\", true)", oracleGot.String(), oracleOK)
	}

	owner, declared, ownerOK = snap.MethodOwner("Dup\\Thing", "late")
	if ownerOK || owner != "" || declared != "" {
		t.Errorf("MethodOwner after snapshot is immutable: snapshot = (%q, %q, %v), want (\"\", \"\", false)", owner, declared, ownerOK)
	}
	oracleOwner, oracleDeclared, oracleOwnerOK = oracle.MethodOwner("Dup\\Thing", "late")
	if !oracleOwnerOK || oracleOwner != "Dup\\Thing" || oracleDeclared != "late" {
		t.Errorf("MethodOwner after reindex: SQL oracle = (%q, %q, %v), want (\"Dup\\Thing\", \"late\", true)", oracleOwner, oracleDeclared, oracleOwnerOK)
	}

	if got := snap.TemplateParamsOf("Dup\\Late").String(); got != "" {
		t.Errorf("TemplateParamsOf new symbol after snapshot: snapshot = %q, want \"\"", got)
	}
	if got := oracle.TemplateParamsOf("Dup\\Late").String(); got != "L=Late" {
		t.Errorf("TemplateParamsOf new symbol after reindex: SQL oracle = %q, want \"L=Late\"", got)
	}

	if got := templateArgsText(snap.TemplateArgsOf("Dup\\Late")); got != "" {
		t.Errorf("TemplateArgsOf new symbol after snapshot: snapshot = %q, want \"\"", got)
	}
	if got := templateArgsText(oracle.TemplateArgsOf("Dup\\Late")); got != "LateArg" {
		t.Errorf("TemplateArgsOf new symbol after reindex: SQL oracle = %q, want \"LateArg\"", got)
	}

	if got := callParamsText(snap.ParamTypesOf("Dup\\Late")); got != "" {
		t.Errorf("ParamTypesOf new symbol after snapshot: snapshot = %q, want \"\"", got)
	}
	if got := callParamsText(oracle.ParamTypesOf("Dup\\Late")); got != "$l=late" {
		t.Errorf("ParamTypesOf new symbol after reindex: SQL oracle = %q, want \"$l=late\"", got)
	}

	// Existing entries whose snapshot view matches the old values keep strict
	// parity with the oracle, which still resolves the workspace declaration.
	got, ok = snap.MethodReturnType("Dup\\Thing", "work")
	oracleGot, oracleOK = oracle.MethodReturnType("Dup\\Thing", "work")
	checkType(t, "MethodReturnType existing entry after reindex", got, ok, oracleGot, oracleOK, "WsReturn", true)

	checkString(t, "TemplateParamsOf existing method after reindex", snap.TemplateParamsOf("Dup\\Thing::work").String(), oracle.TemplateParamsOf("Dup\\Thing::work").String(), "T=Workspace")
	checkString(t, "TemplateArgsOf existing method after reindex", templateArgsText(snap.TemplateArgsOf("Dup\\Thing::work")), templateArgsText(oracle.TemplateArgsOf("Dup\\Thing::work")), "WsArg")
	checkString(t, "ParamTypesOf existing method after reindex", callParamsText(snap.ParamTypesOf("Dup\\Thing::work")), callParamsText(oracle.ParamTypesOf("Dup\\Thing::work")), "$x=ws")
}

func TestSnapshotLookupDecodesEncodedColumns(t *testing.T) {
	storage := newSnapshotStorage(t)

	encoded := snapshotSymbol("App\\Encoded", analysis.SymbolKindClass, "", 0)
	encoded.TemplateArgs = "App\\First<App\\Inner>; ;<;App\\Second"
	encoded.ParamTypes = "$a=int;;$b=;=;$c=array<string,App\\Foo>"
	empty := snapshotSymbol("App\\Empty", analysis.SymbolKindClass, "", 1)
	if err := storage.IndexSymbols([]analysis.Symbol{encoded, empty}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkString(t, "TemplateArgsOf decoded",
		templateArgsText(snap.TemplateArgsOf("App\\Encoded")),
		templateArgsText(oracle.TemplateArgsOf("App\\Encoded")),
		"App\\First<App\\Inner>;App\\Second")
	checkString(t, "ParamTypesOf decoded",
		callParamsText(snap.ParamTypesOf("App\\Encoded")),
		callParamsText(oracle.ParamTypesOf("App\\Encoded")),
		"$a=int;$b;$c=array<string,App\\Foo>")

	checkString(t, "TemplateArgsOf empty",
		templateArgsText(snap.TemplateArgsOf("App\\Empty")),
		templateArgsText(oracle.TemplateArgsOf("App\\Empty")),
		"")
	checkString(t, "ParamTypesOf empty",
		callParamsText(snap.ParamTypesOf("App\\Empty")),
		callParamsText(oracle.ParamTypesOf("App\\Empty")),
		"")
	if got := snap.TemplateArgsOf("App\\Empty"); got != nil {
		t.Errorf("TemplateArgsOf empty = %v, want nil", got)
	}
	if got := snap.ParamTypesOf("App\\Empty"); got != nil {
		t.Errorf("ParamTypesOf empty = %v, want nil", got)
	}
}

// TestSnapshotLookupRowCap pins the boundary behavior of MaxSnapshotRows: a
// fixture just under the cap materializes normally, while one row less than
// the fixture size returns the sentinel before building the maps.
func TestSnapshotLookupRowCap(t *testing.T) {
	storage := newSnapshotStorage(t)

	class := snapshotSymbol("App\\Capped", analysis.SymbolKindClass, "", 0)
	class.Interfaces = []string{"App\\Iface"}
	symbols := []analysis.Symbol{
		class,
		snapshotSymbol("App\\Iface", analysis.SymbolKindInterface, "", 1),
		snapshotSymbol("App\\Trait", analysis.SymbolKindTrait, "", 2),
		snapshotSymbol("App\\Capped", analysis.SymbolKindTraitUse, "App\\Trait", 3),
		snapshotSymbol("App\\Capped::method", analysis.SymbolKindMethod, "App\\Capped", 4),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	rows, err := SnapshotRowCount(storage)
	if err != nil {
		t.Fatalf("SnapshotRowCount failed: %v", err)
	}
	if rows < 2 {
		t.Fatalf("fixture has %d snapshot rows, want at least 2", rows)
	}

	prev := MaxSnapshotRows
	t.Cleanup(func() { MaxSnapshotRows = prev })

	// Just under the cap: the snapshot is built and reports the same count.
	MaxSnapshotRows = rows + 1
	snap, err := NewSnapshotLookup(storage)
	if err != nil {
		t.Fatalf("NewSnapshotLookup with cap %d and %d rows: %v", MaxSnapshotRows, rows, err)
	}
	if got, limit := snap.RowCount(), MaxSnapshotRows; got != rows || got >= limit {
		t.Fatalf("RowCount = %d (cap %d), want %d < cap", got, limit, rows)
	}

	// Over the cap: the sentinel is returned and no snapshot is handed out.
	MaxSnapshotRows = rows - 1
	snap, err = NewSnapshotLookup(storage)
	if !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("NewSnapshotLookup over cap error = %v, want ErrSnapshotTooLarge", err)
	}
	if snap != nil {
		t.Fatalf("NewSnapshotLookup over cap returned snapshot %v, want nil", snap)
	}
}

// BenchmarkSnapshotLookup measures materializing a snapshot for a fixture of
// 500 classes, their methods, and trait-use edges. Metrics are informational:
// the fixture is O(10^3) rows and each row costs hundreds of bytes (about 800
// measured), so the expected order of magnitude is O(1 MB) per snapshot. The
// rows metric makes the fixture size explicit instead of relying on a
// wall-clock threshold.
func BenchmarkSnapshotLookup(b *testing.B) {
	storage, err := NewStorage(filepath.Join(b.TempDir(), "snapshot-bench.db"))
	if err != nil {
		b.Fatalf("NewStorage failed: %v", err)
	}
	defer func() { _ = storage.Close() }()

	const classes = 500
	symbols := make([]analysis.Symbol, 0, classes*3)
	for i := 0; i < classes; i++ {
		class := fmt.Sprintf("Bench\\C%d", i)
		symbols = append(symbols,
			snapshotSymbol(class, analysis.SymbolKindClass, "", i),
			snapshotSymbol(class+"::work", analysis.SymbolKindMethod, class, i),
		)
		if i > 0 {
			symbols = append(symbols, snapshotSymbol(class, analysis.SymbolKindTraitUse, fmt.Sprintf("Bench\\C%d", i-1), i))
		}
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		b.Fatalf("IndexSymbols failed: %v", err)
	}
	rows, err := SnapshotRowCount(storage)
	if err != nil {
		b.Fatalf("SnapshotRowCount failed: %v", err)
	}

	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap, err := NewSnapshotLookup(storage)
		if err != nil {
			b.Fatalf("NewSnapshotLookup failed: %v", err)
		}
		if got := snap.RowCount(); got != rows {
			b.Fatalf("RowCount = %d, want %d", got, rows)
		}
	}
	b.StopTimer()

	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	b.ReportMetric(float64(rows), "rows")
	if b.N > 0 {
		b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/float64(b.N), "snapshot-B/op")
	}
}
