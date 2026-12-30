package store

import (
	"fmt"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// These black-box characterization tests pin the exact observable behavior of
// SnapshotLookup's member lookup methods against the SQL-backed Lookup oracle.
// They exist so an in-memory member-lookup fast path cannot diverge from
// resolveMember's policy on hierarchy, trait, case, duplicate, or origin rules.

func snapshotMethodSymbol(name, parent string, line int, ret string) analysis.Symbol {
	s := snapshotSymbol(name, analysis.SymbolKindMethod, parent, line)
	if ret != "" {
		s.ReturnType = analysis.ParseCanonicalType(ret)
	}
	return s
}

func snapshotPropertySymbol(name, parent string, line int, typ string) analysis.Symbol {
	s := snapshotSymbol(name, analysis.SymbolKindProperty, parent, line)
	if typ != "" {
		s.DeclaredType = analysis.ParseCanonicalType(typ)
	}
	return s
}

type characterizationMethodCase struct {
	name         string
	class        string
	member       string
	wantExists   bool
	wantType     string
	wantTypeOK   bool
	wantOwner    string
	wantDeclared string
}

type characterizationPropertyCase struct {
	name       string
	class      string
	property   string
	wantExists bool
	wantType   string
	wantTypeOK bool
	wantOwner  string
}

func checkCharacterizationMethod(t *testing.T, snap *SnapshotLookup, oracle *Lookup, tc characterizationMethodCase) {
	t.Helper()
	label := tc.class + "::" + tc.member

	checkBool(t, "HasMethod "+label,
		snap.HasMethod(tc.class, tc.member), oracle.HasMethod(tc.class, tc.member), tc.wantExists)

	gotType, gotOK := snap.MethodReturnType(tc.class, tc.member)
	oracleType, oracleOK := oracle.MethodReturnType(tc.class, tc.member)
	checkType(t, "MethodReturnType "+label, gotType, gotOK, oracleType, oracleOK, tc.wantType, tc.wantTypeOK)

	gotOwner, gotDeclared, gotOwnerOK := snap.MethodOwner(tc.class, tc.member)
	oracleOwner, oracleDeclared, oracleOwnerOK := oracle.MethodOwner(tc.class, tc.member)
	checkOwner(t, "MethodOwner "+label, gotOwner, gotDeclared, gotOwnerOK,
		oracleOwner, oracleDeclared, oracleOwnerOK,
		tc.wantOwner, tc.wantDeclared, tc.wantExists)
}

func checkCharacterizationProperty(t *testing.T, snap *SnapshotLookup, oracle *Lookup, tc characterizationPropertyCase) {
	t.Helper()
	label := tc.class + "::$" + tc.property

	checkBool(t, "HasProperty "+label,
		snap.HasProperty(tc.class, tc.property), oracle.HasProperty(tc.class, tc.property), tc.wantExists)

	gotType, gotOK := snap.PropertyType(tc.class, tc.property)
	oracleType, oracleOK := oracle.PropertyType(tc.class, tc.property)
	checkType(t, "PropertyType "+label, gotType, gotOK, oracleType, oracleOK, tc.wantType, tc.wantTypeOK)

	gotOwner, gotOwnerOK := snap.PropertyOwner(tc.class, tc.property)
	oracleOwner, oracleOwnerOK := oracle.PropertyOwner(tc.class, tc.property)
	checkStringOK(t, "PropertyOwner "+label, gotOwner, gotOwnerOK, oracleOwner, oracleOwnerOK, tc.wantOwner, tc.wantExists)
}

func checkCharacterizationMethods(t *testing.T, snap *SnapshotLookup, oracle *Lookup, cases []characterizationMethodCase) {
	t.Helper()
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			checkCharacterizationMethod(t, snap, oracle, tc)
		})
	}
}

func checkCharacterizationProperties(t *testing.T, snap *SnapshotLookup, oracle *Lookup, cases []characterizationPropertyCase) {
	t.Helper()
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			checkCharacterizationProperty(t, snap, oracle, tc)
		})
	}
}

func TestSnapshotLookupMemberCharacterizationHierarchyAndTraits(t *testing.T) {
	storage := newSnapshotStorage(t)

	child := snapshotSymbol("App\\Child", analysis.SymbolKindClass, "App\\Parent", 2)
	child.Interfaces = []string{"App\\Iface"}
	iface := snapshotSymbol("App\\Iface", analysis.SymbolKindInterface, "App\\BaseIface", 3)

	symbols := []analysis.Symbol{
		snapshotSymbol("App\\Grand", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("App\\Parent", analysis.SymbolKindClass, "App\\Grand", 1),
		child,
		iface,
		snapshotSymbol("App\\BaseIface", analysis.SymbolKindInterface, "", 4),
		snapshotSymbol("App\\Trait", analysis.SymbolKindTrait, "", 5),
		snapshotSymbol("App\\Inner", analysis.SymbolKindTrait, "", 6),
		snapshotSymbol("App\\Trait", analysis.SymbolKindTraitUse, "App\\Inner", 7),
		snapshotSymbol("App\\Child", analysis.SymbolKindTraitUse, "App\\Trait", 8),
		snapshotSymbol("App\\Other", analysis.SymbolKindClass, "", 19),

		snapshotSymbol("App\\Mixed", analysis.SymbolKindClass, "", 20),
		snapshotSymbol("App\\TraA", analysis.SymbolKindTrait, "", 21),
		snapshotSymbol("App\\TraB", analysis.SymbolKindTrait, "", 22),
		snapshotSymbol("App\\Mixed", analysis.SymbolKindTraitUse, "App\\TraA", 23),
		snapshotSymbol("App\\Mixed", analysis.SymbolKindTraitUse, "App\\TraB", 24),

		snapshotMethodSymbol("App\\Grand::grandMethod", "App\\Grand", 30, "App\\GrandReturn"),
		snapshotMethodSymbol("App\\Parent::parentMethod", "App\\Parent", 31, "int"),
		snapshotMethodSymbol("App\\Iface::ifaceMethod", "App\\Iface", 32, "bool"),
		snapshotMethodSymbol("App\\BaseIface::contract", "App\\BaseIface", 33, "string"),
		snapshotMethodSymbol("App\\Inner::nestedTraitMethod", "App\\Inner", 34, "float"),
		snapshotMethodSymbol("App\\Trait::traitMethod", "App\\Trait", 35, "App\\TraitReturn"),
		snapshotMethodSymbol("App\\Child::ownMethod", "App\\Child", 36, "App\\ChildReturn"),
		snapshotMethodSymbol("App\\Child::untyped", "App\\Child", 37, ""),
		snapshotMethodSymbol("App\\TraA::foo", "App\\TraA", 38, "int"),
		snapshotMethodSymbol("App\\TraB::foo", "App\\TraB", 39, "string"),
		snapshotMethodSymbol("App\\TraA::uniqueA", "App\\TraA", 40, "bool"),
		snapshotMethodSymbol("App\\Other::otherOnly", "App\\Other", 41, "OtherReturn"),
		traitAliasSymbol("App\\Mixed", "App\\TraA", "foo", "", "", true),
		traitAliasSymbol("App\\Mixed", "App\\TraB", "foo", "bar", "", false),

		snapshotPropertySymbol("App\\Child::$ownProp", "App\\Child", 50, "App\\PropType"),
		snapshotPropertySymbol("App\\Grand::$grandProp", "App\\Grand", 51, "string"),
		snapshotPropertySymbol("App\\Parent::$parentProp", "App\\Parent", 52, "int"),
		snapshotPropertySymbol("App\\Trait::$traitProp", "App\\Trait", 53, "float"),
		snapshotPropertySymbol("App\\Inner::$nestedProp", "App\\Inner", 54, "bool"),
		snapshotPropertySymbol("App\\BaseIface::$ifaceProp", "App\\BaseIface", 55, "App\\IfaceProp"),
		snapshotPropertySymbol("App\\Child::$untypedProp", "App\\Child", 56, ""),
		snapshotPropertySymbol("App\\Child::$flag", "App\\Child", 57, "int"),
		snapshotPropertySymbol("App\\Child::$Flag", "App\\Child", 58, "string"),
		snapshotPropertySymbol("App\\Other::$otherProp", "App\\Other", 59, "OtherProp"),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	t.Run("child methods", func(t *testing.T) {
		cases := []characterizationMethodCase{
			{"own case-insensitive", "App\\Child", "OWNMETHOD", true, "App\\ChildReturn", true, "App\\Child", "ownMethod"},
			{"own leading-slash class", "\\app\\child", "ownmethod", true, "App\\ChildReturn", true, "App\\Child", "ownMethod"},
			{"parent", "app\\child", "parentmethod", true, "int", true, "App\\Parent", "parentMethod"},
			{"grandparent", "App\\Child", "grandMethod", true, "App\\GrandReturn", true, "App\\Grand", "grandMethod"},
			{"direct interface", "App\\Child", "IFACEMETHOD", true, "bool", true, "App\\Iface", "ifaceMethod"},
			{"inherited interface", "App\\Child", "contract", true, "string", true, "App\\BaseIface", "contract"},
			{"trait", "App\\Child", "traitmethod", true, "App\\TraitReturn", true, "App\\Trait", "traitMethod"},
			{"nested trait", "App\\Child", "nestedTraitMethod", true, "float", true, "App\\Inner", "nestedTraitMethod"},
			{"untyped method exists", "App\\Child", "untyped", true, "", false, "App\\Child", "untyped"},
			{"missing member", "App\\Child", "nope", false, "", false, "", ""},
			{"unrelated member", "App\\Child", "otherOnly", false, "", false, "", ""},
			{"missing class", "App\\Missing", "anything", false, "", false, "", ""},
		}
		checkCharacterizationMethods(t, snap, oracle, cases)
	})

	t.Run("mixed trait adaptations", func(t *testing.T) {
		cases := []characterizationMethodCase{
			{"insteadof winner", "App\\Mixed", "foo", true, "string", true, "App\\TraB", "foo"},
			{"insteadof winner uppercase", "App\\Mixed", "FOO", true, "string", true, "App\\TraB", "foo"},
			{"alias", "App\\Mixed", "bar", true, "string", true, "App\\TraB", "foo"},
			{"alias uppercase", "App\\Mixed", "BAR", true, "string", true, "App\\TraB", "foo"},
			{"excluded trait other method", "App\\Mixed", "uniqueA", true, "bool", true, "App\\TraA", "uniqueA"},
			{"missing member", "App\\Mixed", "nope", false, "", false, "", ""},
		}
		checkCharacterizationMethods(t, snap, oracle, cases)
	})

	t.Run("child properties", func(t *testing.T) {
		cases := []characterizationPropertyCase{
			{"own class case-insensitive", "\\app\\child", "ownProp", true, "App\\PropType", true, "App\\Child"},
			{"parent", "app\\child", "parentProp", true, "int", true, "App\\Parent"},
			{"grandparent", "App\\Child", "grandProp", true, "string", true, "App\\Grand"},
			{"trait", "App\\Child", "traitProp", true, "float", true, "App\\Trait"},
			{"nested trait", "App\\Child", "nestedProp", true, "bool", true, "App\\Inner"},
			{"interface", "App\\Child", "ifaceProp", true, "App\\IfaceProp", true, "App\\BaseIface"},
			{"untyped property exists", "App\\Child", "untypedProp", true, "", false, "App\\Child"},
			{"case-sensitive exact lower", "App\\Child", "flag", true, "int", true, "App\\Child"},
			{"case-sensitive exact upper", "App\\Child", "Flag", true, "string", true, "App\\Child"},
			{"case mismatch missing", "App\\Child", "FLAG", false, "", false, ""},
			{"missing member", "App\\Child", "nope", false, "", false, ""},
			{"unrelated property", "App\\Child", "otherProp", false, "", false, ""},
			{"missing class", "App\\Missing", "ownProp", false, "", false, ""},
		}
		checkCharacterizationProperties(t, snap, oracle, cases)
	})
}

func TestSnapshotLookupMemberCharacterizationPrecedence(t *testing.T) {
	t.Run("own trait parent interface", func(t *testing.T) {
		storage := newSnapshotStorage(t)

		class := snapshotSymbol("Prec\\C", analysis.SymbolKindClass, "Prec\\P", 0)
		class.Interfaces = []string{"Prec\\I"}
		symbols := []analysis.Symbol{
			class,
			snapshotSymbol("Prec\\P", analysis.SymbolKindClass, "", 1),
			snapshotSymbol("Prec\\I", analysis.SymbolKindInterface, "", 2),
			snapshotSymbol("Prec\\T", analysis.SymbolKindTrait, "", 3),
			snapshotSymbol("Prec\\C", analysis.SymbolKindTraitUse, "Prec\\T", 4),

			snapshotMethodSymbol("Prec\\C::own", "Prec\\C", 10, "FromC"),
			snapshotMethodSymbol("Prec\\T::own", "Prec\\T", 11, "FromT"),
			snapshotMethodSymbol("Prec\\P::own", "Prec\\P", 12, "FromP"),
			snapshotMethodSymbol("Prec\\I::own", "Prec\\I", 13, "FromI"),
			snapshotMethodSymbol("Prec\\T::traitWins", "Prec\\T", 14, "FromT"),
			snapshotMethodSymbol("Prec\\P::traitWins", "Prec\\P", 15, "FromP"),
			snapshotMethodSymbol("Prec\\P::parentWins", "Prec\\P", 16, "FromP"),
			snapshotMethodSymbol("Prec\\I::parentWins", "Prec\\I", 17, "FromI"),
			snapshotMethodSymbol("Prec\\I::ifaceOnly", "Prec\\I", 18, "FromI"),

			snapshotPropertySymbol("Prec\\C::$own", "Prec\\C", 20, "PropC"),
			snapshotPropertySymbol("Prec\\T::$own", "Prec\\T", 21, "PropT"),
			snapshotPropertySymbol("Prec\\P::$own", "Prec\\P", 22, "PropP"),
			snapshotPropertySymbol("Prec\\T::$traitWins", "Prec\\T", 23, "PropT"),
			snapshotPropertySymbol("Prec\\P::$traitWins", "Prec\\P", 24, "PropP"),
			snapshotPropertySymbol("Prec\\P::$parentWins", "Prec\\P", 25, "PropP"),
			snapshotPropertySymbol("Prec\\I::$parentWins", "Prec\\I", 26, "PropI"),
			snapshotPropertySymbol("Prec\\I::$ifaceOnly", "Prec\\I", 27, "PropI"),
		}
		if err := storage.IndexSymbols(symbols); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		snap := mustSnapshot(t, storage)
		oracle := NewLookup(storage)

		t.Run("methods", func(t *testing.T) {
			checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
				{"own wins", "Prec\\C", "own", true, "FromC", true, "Prec\\C", "own"},
				{"trait beats parent", "Prec\\C", "traitWins", true, "FromT", true, "Prec\\T", "traitWins"},
				{"parent beats interface", "Prec\\C", "parentWins", true, "FromP", true, "Prec\\P", "parentWins"},
				{"interface only", "Prec\\C", "ifaceOnly", true, "FromI", true, "Prec\\I", "ifaceOnly"},
			})
		})
		t.Run("properties", func(t *testing.T) {
			checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
				{"own wins", "Prec\\C", "own", true, "PropC", true, "Prec\\C"},
				{"trait beats parent", "Prec\\C", "traitWins", true, "PropT", true, "Prec\\T"},
				{"parent beats interface", "Prec\\C", "parentWins", true, "PropP", true, "Prec\\P"},
				{"interface only", "Prec\\C", "ifaceOnly", true, "PropI", true, "Prec\\I"},
			})
		})
	})

	t.Run("multiple trait and interface order", func(t *testing.T) {
		storage := newSnapshotStorage(t)

		class := snapshotSymbol("Multi\\C", analysis.SymbolKindClass, "", 0)
		class.Interfaces = []string{"Multi\\I1", "Multi\\I2"}
		symbols := []analysis.Symbol{
			class,
			snapshotSymbol("Multi\\T1", analysis.SymbolKindTrait, "", 1),
			snapshotSymbol("Multi\\T2", analysis.SymbolKindTrait, "", 2),
			snapshotSymbol("Multi\\I1", analysis.SymbolKindInterface, "", 3),
			snapshotSymbol("Multi\\I2", analysis.SymbolKindInterface, "", 4),
			snapshotSymbol("Multi\\C", analysis.SymbolKindTraitUse, "Multi\\T1", 5),
			snapshotSymbol("Multi\\C", analysis.SymbolKindTraitUse, "Multi\\T2", 6),

			snapshotMethodSymbol("Multi\\T1::dupe", "Multi\\T1", 10, "FirstTrait"),
			snapshotMethodSymbol("Multi\\T2::dupe", "Multi\\T2", 11, "SecondTrait"),
			snapshotMethodSymbol("Multi\\I1::contract", "Multi\\I1", 12, "FirstInterface"),
			snapshotMethodSymbol("Multi\\I2::contract", "Multi\\I2", 13, "SecondInterface"),
			snapshotPropertySymbol("Multi\\T1::$p", "Multi\\T1", 20, "FirstProp"),
			snapshotPropertySymbol("Multi\\T2::$p", "Multi\\T2", 21, "SecondProp"),
		}
		if err := storage.IndexSymbols(symbols); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		snap := mustSnapshot(t, storage)
		oracle := NewLookup(storage)

		t.Run("methods", func(t *testing.T) {
			checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
				{"first trait wins", "Multi\\C", "dupe", true, "FirstTrait", true, "Multi\\T1", "dupe"},
				{"first interface wins", "Multi\\C", "contract", true, "FirstInterface", true, "Multi\\I1", "contract"},
			})
		})
		t.Run("properties", func(t *testing.T) {
			checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
				{"first trait wins", "Multi\\C", "p", true, "FirstProp", true, "Multi\\T1"},
			})
		})
	})
}

func TestSnapshotLookupMemberCharacterizationCycles(t *testing.T) {
	t.Run("inheritance cycle", func(t *testing.T) {
		storage := newSnapshotStorage(t)

		symbols := []analysis.Symbol{
			snapshotSymbol("Cycle\\A", analysis.SymbolKindClass, "Cycle\\B", 0),
			snapshotSymbol("Cycle\\B", analysis.SymbolKindClass, "Cycle\\A", 1),

			snapshotMethodSymbol("Cycle\\A::both", "Cycle\\A", 10, "FromA"),
			snapshotMethodSymbol("Cycle\\B::both", "Cycle\\B", 11, "FromB"),
			snapshotMethodSymbol("Cycle\\B::onlyB", "Cycle\\B", 12, "OnlyB"),
			snapshotMethodSymbol("Cycle\\A::onlyA", "Cycle\\A", 13, "OnlyA"),

			snapshotPropertySymbol("Cycle\\A::$both", "Cycle\\A", 20, "PropA"),
			snapshotPropertySymbol("Cycle\\B::$both", "Cycle\\B", 21, "PropB"),
			snapshotPropertySymbol("Cycle\\B::$onlyB", "Cycle\\B", 22, "OnlyBProp"),
			snapshotPropertySymbol("Cycle\\A::$onlyA", "Cycle\\A", 23, "OnlyAProp"),
		}
		if err := storage.IndexSymbols(symbols); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		snap := mustSnapshot(t, storage)
		oracle := NewLookup(storage)

		t.Run("methods", func(t *testing.T) {
			checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
				{"A own wins", "Cycle\\A", "both", true, "FromA", true, "Cycle\\A", "both"},
				{"A reaches B", "Cycle\\A", "onlyB", true, "OnlyB", true, "Cycle\\B", "onlyB"},
				{"B own wins", "Cycle\\B", "both", true, "FromB", true, "Cycle\\B", "both"},
				{"B reaches A", "Cycle\\B", "onlyA", true, "OnlyA", true, "Cycle\\A", "onlyA"},
			})
		})
		t.Run("properties", func(t *testing.T) {
			checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
				{"A own wins", "Cycle\\A", "both", true, "PropA", true, "Cycle\\A"},
				{"A reaches B", "Cycle\\A", "onlyB", true, "OnlyBProp", true, "Cycle\\B"},
				{"B own wins", "Cycle\\B", "both", true, "PropB", true, "Cycle\\B"},
				{"B reaches A", "Cycle\\B", "onlyA", true, "OnlyAProp", true, "Cycle\\A"},
			})
		})
	})

	t.Run("trait cycle", func(t *testing.T) {
		storage := newSnapshotStorage(t)

		symbols := []analysis.Symbol{
			snapshotSymbol("Cycle\\T1", analysis.SymbolKindTrait, "", 0),
			snapshotSymbol("Cycle\\T2", analysis.SymbolKindTrait, "", 1),
			snapshotSymbol("Cycle\\TC", analysis.SymbolKindClass, "", 2),
			snapshotSymbol("Cycle\\T1", analysis.SymbolKindTraitUse, "Cycle\\T2", 3),
			snapshotSymbol("Cycle\\T2", analysis.SymbolKindTraitUse, "Cycle\\T1", 4),
			snapshotSymbol("Cycle\\TC", analysis.SymbolKindTraitUse, "Cycle\\T1", 5),

			snapshotMethodSymbol("Cycle\\T2::cyc", "Cycle\\T2", 10, "CycReturn"),
			snapshotPropertySymbol("Cycle\\T2::$cycProp", "Cycle\\T2", 11, "CycPropType"),
		}
		if err := storage.IndexSymbols(symbols); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}

		snap := mustSnapshot(t, storage)
		oracle := NewLookup(storage)

		checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
			{"method through cycle", "Cycle\\TC", "cyc", true, "CycReturn", true, "Cycle\\T2", "cyc"},
			{"missing method through cycle", "Cycle\\TC", "missing", false, "", false, "", ""},
		})
		checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
			{"property through cycle", "Cycle\\TC", "cycProp", true, "CycPropType", true, "Cycle\\T2"},
			{"missing property through cycle", "Cycle\\TC", "missing", false, "", false, ""},
		})
	})
}

func TestSnapshotLookupMemberCharacterizationDuplicatesAndCaseVariants(t *testing.T) {
	storage := newSnapshotStorage(t)

	symbols := []analysis.Symbol{
		snapshotSymbol("Dup\\CaseMix", analysis.SymbolKindClass, "", 0),

		snapshotMethodSymbol("Dup\\CaseMix::DoWork", "Dup\\CaseMix", 10, "FirstReturn"),
		snapshotMethodSymbol("Dup\\CaseMix::dowork", "Dup\\CaseMix", 20, "SecondReturn"),
		snapshotMethodSymbol("Dup\\CaseMix::DOWORK", "Dup\\CaseMix", 30, "ThirdReturn"),

		snapshotPropertySymbol("Dup\\CaseMix::$value", "Dup\\CaseMix", 11, "int"),
		snapshotPropertySymbol("Dup\\CaseMix::$Value", "Dup\\CaseMix", 12, "string"),
		snapshotPropertySymbol("Dup\\CaseMix::$VALUE", "Dup\\CaseMix", 13, "bool"),
		snapshotPropertySymbol("Dup\\CaseMix::$value", "Dup\\CaseMix", 14, "float"),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
		{"lowest line case variant wins lower query", "Dup\\CaseMix", "dowork", true, "FirstReturn", true, "Dup\\CaseMix", "DoWork"},
		{"lowest line case variant wins upper query", "Dup\\CaseMix", "DOWORK", true, "FirstReturn", true, "Dup\\CaseMix", "DoWork"},
		{"lowest line case variant wins exact query", "Dup\\CaseMix", "DoWork", true, "FirstReturn", true, "Dup\\CaseMix", "DoWork"},
	})
	checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
		{"exact lower picks lowest line", "Dup\\CaseMix", "value", true, "int", true, "Dup\\CaseMix"},
		{"exact upper", "Dup\\CaseMix", "Value", true, "string", true, "Dup\\CaseMix"},
		{"exact all upper", "Dup\\CaseMix", "VALUE", true, "bool", true, "Dup\\CaseMix"},
		{"mixed case missing", "Dup\\CaseMix", "vaLue", false, "", false, ""},
	})
}

func TestSnapshotLookupMemberCharacterizationWorkspaceStubPrecedence(t *testing.T) {
	storage := newSnapshotStorage(t)

	stubSymbols := []analysis.Symbol{
		snapshotSymbol("Dup\\Thing", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("Stub\\Base", analysis.SymbolKindClass, "", 1),
		snapshotMethodSymbol("Dup\\Thing::Work", "Dup\\Thing", 2, "StubReturn"),
		snapshotMethodSymbol("Dup\\Thing::stubOnly", "Dup\\Thing", 3, "StubOnlyReturn"),
		snapshotMethodSymbol("Stub\\Base::baseMethod", "Stub\\Base", 4, "BaseReturn"),
		snapshotPropertySymbol("Dup\\Thing::$shared", "Dup\\Thing", 5, "StubProp"),
		snapshotPropertySymbol("Dup\\Thing::$stubOnlyProp", "Dup\\Thing", 6, "StubOnlyProp"),
		snapshotPropertySymbol("Dup\\Thing::$CaseOnly", "Dup\\Thing", 7, "StubCaseProp"),
		snapshotPropertySymbol("Stub\\Base::$baseProp", "Stub\\Base", 8, "BaseProp"),
	}
	workspaceSymbols := []analysis.Symbol{
		snapshotSymbol("Dup\\Thing", analysis.SymbolKindClass, "Stub\\Base", 10),
		snapshotMethodSymbol("Dup\\Thing::work", "Dup\\Thing", 11, "WsReturn"),
		snapshotPropertySymbol("Dup\\Thing::$shared", "Dup\\Thing", 12, "WsProp"),
		snapshotPropertySymbol("Dup\\Thing::$caseonly", "Dup\\Thing", 13, "WsCaseProp"),
	}
	if err := storage.ReindexFiles([]FileSymbols{
		snapshotFileSymbols("/stubs/dup.php", OriginStub, stubSymbols...),
		snapshotFileSymbols("/ws/dup.php", OriginWorkspace, workspaceSymbols...),
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
		{"workspace method wins over stub case variant", "Dup\\Thing", "WORK", true, "WsReturn", true, "Dup\\Thing", "work"},
		{"stub-only method fallback", "Dup\\Thing", "stubOnly", true, "StubOnlyReturn", true, "Dup\\Thing", "stubOnly"},
		{"workspace class inherits stub parent method", "Dup\\Thing", "baseMethod", true, "BaseReturn", true, "Stub\\Base", "baseMethod"},
		{"missing method", "Dup\\Thing", "missing", false, "", false, "", ""},
	})
	checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
		{"workspace property wins over stub", "Dup\\Thing", "shared", true, "WsProp", true, "Dup\\Thing"},
		{"stub-only property fallback", "Dup\\Thing", "stubOnlyProp", true, "StubOnlyProp", true, "Dup\\Thing"},
		{"property case stays distinct stub", "Dup\\Thing", "CaseOnly", true, "StubCaseProp", true, "Dup\\Thing"},
		{"property case stays distinct workspace", "Dup\\Thing", "caseonly", true, "WsCaseProp", true, "Dup\\Thing"},
		{"workspace class inherits stub parent property", "Dup\\Thing", "baseProp", true, "BaseProp", true, "Stub\\Base"},
		{"missing property", "Dup\\Thing", "missing", false, "", false, ""},
	})
}

func TestSnapshotLookupMemberCharacterizationRepeatedLeadingSeparators(t *testing.T) {
	storage := newSnapshotStorage(t)

	symbols := []analysis.Symbol{
		snapshotSymbol("Rep\\Parent", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("Rep\\Child", analysis.SymbolKindClass, "Rep\\Parent", 1),
		snapshotSymbol("Rep\\Trait", analysis.SymbolKindTrait, "", 2),
		snapshotSymbol("Rep\\Child", analysis.SymbolKindTraitUse, "Rep\\Trait", 3),

		snapshotMethodSymbol("Rep\\Child::ownMethod", "Rep\\Child", 10, "ChildReturn"),
		snapshotMethodSymbol("Rep\\Parent::parentMethod", "Rep\\Parent", 11, "int"),
		snapshotMethodSymbol("Rep\\Trait::traitMethod", "Rep\\Trait", 12, "TraitReturn"),

		snapshotPropertySymbol("Rep\\Child::$ownProp", "Rep\\Child", 20, "ChildProp"),
		snapshotPropertySymbol("Rep\\Parent::$parentProp", "Rep\\Parent", 21, "int"),
		snapshotPropertySymbol("Rep\\Trait::$traitProp", "Rep\\Trait", 22, "TraitProp"),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	for _, separators := range []int{2, 3, 4} {
		class := strings.Repeat("\\", separators) + "Rep\\Child"
		t.Run(fmt.Sprintf("leading_separators_%d", separators), func(t *testing.T) {
			checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
				{"direct method", class, "ownMethod", true, "ChildReturn", true, "Rep\\Child", "ownMethod"},
				{"inherited method", class, "parentMethod", true, "int", true, "Rep\\Parent", "parentMethod"},
				{"trait method", class, "traitMethod", true, "TraitReturn", true, "Rep\\Trait", "traitMethod"},
			})
			checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
				{"direct property", class, "ownProp", true, "ChildProp", true, "Rep\\Child"},
				{"inherited property", class, "parentProp", true, "int", true, "Rep\\Parent"},
				{"trait property", class, "traitProp", true, "TraitProp", true, "Rep\\Trait"},
			})
		})
	}
}

func TestSnapshotLookupMemberCharacterizationUnqualifiedTraitAlias(t *testing.T) {
	storage := newSnapshotStorage(t)

	symbols := []analysis.Symbol{
		snapshotSymbol("Unqualified\\Child", analysis.SymbolKindClass, "", 0),
		snapshotSymbol("Unqualified\\TraitA", analysis.SymbolKindTrait, "", 1),
		snapshotSymbol("Unqualified\\TraitB", analysis.SymbolKindTrait, "", 2),
		snapshotSymbol("Unqualified\\Child", analysis.SymbolKindTraitUse, "Unqualified\\TraitA", 3),
		snapshotSymbol("Unqualified\\Child", analysis.SymbolKindTraitUse, "Unqualified\\TraitB", 4),
		snapshotMethodSymbol("Unqualified\\TraitA::foo", "Unqualified\\TraitA", 10, "int"),
		snapshotMethodSymbol("Unqualified\\TraitB::foo", "Unqualified\\TraitB", 11, "string"),
		// Unqualified adaptation (`foo as bar`) has no explicit trait name.
		traitAliasSymbol("Unqualified\\Child", "", "foo", "bar", "", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
		{"unqualified alias resolves first used trait", "Unqualified\\Child", "bar", true, "int", true, "Unqualified\\TraitA", "foo"},
		{"unqualified alias case-insensitive", "Unqualified\\Child", "BAR", true, "int", true, "Unqualified\\TraitA", "foo"},
		{"original method still resolves", "Unqualified\\Child", "foo", true, "int", true, "Unqualified\\TraitA", "foo"},
		{"missing member", "Unqualified\\Child", "missing", false, "", false, "", ""},
	})
}

func TestSnapshotLookupMemberCharacterizationDepthCap(t *testing.T) {
	storage := newSnapshotStorage(t)

	const chainLen = maxGraphDepth + 10
	symbols := make([]analysis.Symbol, 0, chainLen+4)
	for i := 0; i < chainLen; i++ {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("Depth\\C%d", i-1)
		}
		symbols = append(symbols, snapshotSymbol(fmt.Sprintf("Depth\\C%d", i), analysis.SymbolKindClass, parent, i))
	}
	root := fmt.Sprintf("Depth\\C%d", chainLen-1)
	boundary := fmt.Sprintf("Depth\\C%d", chainLen-1-maxGraphDepth)
	symbols = append(symbols,
		snapshotMethodSymbol("Depth\\C0::tooDeepMethod", "Depth\\C0", 200, "TooDeepReturn"),
		snapshotMethodSymbol(boundary+"::boundaryMethod", boundary, 201, "BoundaryReturn"),
		snapshotPropertySymbol("Depth\\C0::$tooDeepProp", "Depth\\C0", 202, "TooDeepProp"),
		snapshotPropertySymbol(boundary+"::$boundaryProp", boundary, 203, "BoundaryProp"),
	)
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap := mustSnapshot(t, storage)
	oracle := NewLookup(storage)

	checkCharacterizationMethods(t, snap, oracle, []characterizationMethodCase{
		{"member beyond depth cap", root, "tooDeepMethod", false, "", false, "", ""},
		{"member at depth cap", root, "boundaryMethod", true, "BoundaryReturn", true, boundary, "boundaryMethod"},
	})
	checkCharacterizationProperties(t, snap, oracle, []characterizationPropertyCase{
		{"property beyond depth cap", root, "tooDeepProp", false, "", false, ""},
		{"property at depth cap", root, "boundaryProp", true, "BoundaryProp", true, boundary},
	})
}
