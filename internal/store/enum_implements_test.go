package store

import (
	"slices"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func enumImplementorInfo(t *testing.T, label string, lookup func() ([]SymbolInfo, error)) []SymbolInfo {
	t.Helper()
	got, err := lookup()
	if err != nil {
		t.Fatalf("%s failed: %v", label, err)
	}
	return got
}

// TestEnumImplementationsPersistAndResolve pins that enum implements relations
// are persisted into implementations, resolved by FindImplementations alongside
// classes while excluding other kinds, and readable through
// FindInterfacesImplementedByClass.
func TestEnumImplementationsPersistAndResolve(t *testing.T) {
	storage := newNavigationStorage(t)

	vendorIface := testSymbol("Vendor\\Iface", analysis.SymbolKindInterface, "", 0)
	vendorIface.FilePath = "/contracts/iface.php"
	otherIface := testSymbol("Other\\Iface", analysis.SymbolKindInterface, "", 1)
	otherIface.FilePath = "/contracts/other.php"

	// Interfaces extending an interface create implementation rows too; relation
	// lookups by implementor kind must not surface them as concrete implementors.
	subIface := testSymbol("App\\SubIface", analysis.SymbolKindInterface, "", 2)
	subIface.FilePath = "/sub_iface.php"
	subIface.Interfaces = []string{"Vendor\\Iface"}

	classImpl := testSymbol("App\\ClassImpl", analysis.SymbolKindClass, "", 3)
	classImpl.FilePath = "/class_impl.php"
	classImpl.Interfaces = []string{"Vendor\\Iface"}

	status := testSymbol("App\\Status", analysis.SymbolKindEnum, "", 4)
	status.FilePath = "/status.php"
	status.Interfaces = []string{"Vendor\\Iface", "Other\\Iface"}

	otherStatus := testSymbol("App\\OtherStatus", analysis.SymbolKindEnum, "", 5)
	otherStatus.FilePath = "/other_status.php"
	otherStatus.Interfaces = []string{"Other\\Iface"}

	if err := storage.IndexSymbols([]analysis.Symbol{
		vendorIface, otherIface, subIface, classImpl, status, otherStatus,
	}); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	ifaceNames := func(rows []SymbolInfo) []string {
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			names = append(names, row.Name)
		}
		return names
	}

	// The enum implementation edge must be stored in the implementations table.
	rows, err := storage.DB().Query(
		`SELECT interface_name FROM implementations WHERE class_name = ? ORDER BY interface_name`,
		"App\\Status")
	if err != nil {
		t.Fatalf("query implementations for enum failed: %v", err)
	}
	var storedInterfaces []string
	for rows.Next() {
		var iface string
		if err := rows.Scan(&iface); err != nil {
			rows.Close()
			t.Fatalf("scan implementations row failed: %v", err)
		}
		storedInterfaces = append(storedInterfaces, iface)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("iterate implementations rows failed: %v", err)
	}
	rows.Close()
	wantStored := []string{"Other\\Iface", "Vendor\\Iface"}
	if !slices.Equal(storedInterfaces, wantStored) {
		t.Errorf("stored implementations for App\\Status = %v, want %v", storedInterfaces, wantStored)
	}

	// FindImplementations returns classes and enums, excluding interfaces and
	// enums that implement a different interface.
	for _, tc := range []struct {
		label string
		query string
	}{
		{label: "canonical", query: "Vendor\\Iface"},
		{label: "leading backslash", query: "\\Vendor\\Iface"},
		{label: "case insensitive", query: "vendor\\IFACE"},
	} {
		t.Run("FindImplementations/"+tc.label, func(t *testing.T) {
			got := enumImplementorInfo(t, "FindImplementations("+tc.query+")", func() ([]SymbolInfo, error) {
				return storage.FindImplementations(tc.query)
			})
			names := make([]string, 0, len(got))
			byName := make(map[string]SymbolInfo, len(got))
			for _, row := range got {
				names = append(names, row.Name)
				byName[row.Name] = row
			}
			wantNames := []string{"App\\ClassImpl", "App\\Status"}
			if !slices.Equal(names, wantNames) {
				t.Fatalf("FindImplementations(%q) = %v, want %v (rows %+v)", tc.query, names, wantNames, got)
			}
			if got := byName["App\\ClassImpl"]; got.Kind != string(analysis.SymbolKindClass) || got.FilePath != "/class_impl.php" {
				t.Errorf("class implementor = %+v, want kind class path /class_impl.php", got)
			}
			if got := byName["App\\Status"]; got.Kind != string(analysis.SymbolKindEnum) || got.FilePath != "/status.php" {
				t.Errorf("enum implementor = %+v, want kind enum path /status.php", got)
			}
		})
	}

	// FindInterfacesImplementedByClass works for enums and classes alike.
	for _, tc := range []struct {
		label string
		query string
		want  []string
	}{
		{label: "enum canonical", query: "App\\Status", want: []string{"Other\\Iface", "Vendor\\Iface"}},
		{label: "enum leading backslash", query: "\\App\\Status", want: []string{"Other\\Iface", "Vendor\\Iface"}},
		{label: "enum case insensitive", query: "app\\STATUS", want: []string{"Other\\Iface", "Vendor\\Iface"}},
		{label: "other enum", query: "App\\OtherStatus", want: []string{"Other\\Iface"}},
		{label: "class unchanged", query: "App\\ClassImpl", want: []string{"Vendor\\Iface"}},
	} {
		t.Run("FindInterfacesImplementedByClass/"+tc.label, func(t *testing.T) {
			got := enumImplementorInfo(t, "FindInterfacesImplementedByClass("+tc.query+")", func() ([]SymbolInfo, error) {
				return storage.FindInterfacesImplementedByClass(tc.query)
			})
			names := ifaceNames(got)
			if !slices.Equal(names, tc.want) {
				t.Fatalf("FindInterfacesImplementedByClass(%q) = %v, want %v (rows %+v)", tc.query, names, tc.want, got)
			}
			for _, row := range got {
				if row.Kind != string(analysis.SymbolKindInterface) {
					t.Errorf("interface result %+v has kind %q, want interface", row, row.Kind)
				}
			}
		})
	}
}

// TestEnumImplementsFileDependencies pins that the enum declaration records
// each implemented interface as a file dependency so an interface change
// reindexes the enum file.
func TestEnumImplementsFileDependencies(t *testing.T) {
	storage := newNavigationStorage(t)

	vendorIface := testSymbol("Vendor\\Iface", analysis.SymbolKindInterface, "", 0)
	vendorIface.FilePath = "/contracts/iface.php"
	otherIface := testSymbol("Other\\Iface", analysis.SymbolKindInterface, "", 1)
	otherIface.FilePath = "/contracts/other.php"

	classImpl := testSymbol("App\\ClassImpl", analysis.SymbolKindClass, "", 0)
	classImpl.FilePath = "/class_impl.php"
	classImpl.Interfaces = []string{"Vendor\\Iface"}

	status := testSymbol("App\\Status", analysis.SymbolKindEnum, "", 1)
	status.FilePath = "/status.php"
	status.Interfaces = []string{"Vendor\\Iface", "Other\\Iface"}

	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/contracts/iface.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{vendorIface}},
		{FilePath: "/contracts/other.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{otherIface}},
		{FilePath: "/class_impl.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{classImpl}},
		{FilePath: "/status.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{status}},
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	deps, err := storage.FileDependencies("/status.php")
	if err != nil {
		t.Fatalf("FileDependencies(/status.php) failed: %v", err)
	}
	wantDeps := []string{"Other\\Iface", "Vendor\\Iface"}
	if !slices.Equal(deps, wantDeps) {
		t.Errorf("FileDependencies(/status.php) = %v, want %v", deps, wantDeps)
	}

	for _, tc := range []struct {
		label string
		iface string
		want  []string
	}{
		{label: "vendor interface", iface: "Vendor\\Iface", want: []string{"/class_impl.php", "/status.php"}},
		{label: "leading backslash vendor interface", iface: "\\Vendor\\Iface", want: []string{"/class_impl.php", "/status.php"}},
		{label: "enum-only interface", iface: "Other\\Iface", want: []string{"/status.php"}},
	} {
		t.Run("FilesDependingOnAny/"+tc.label, func(t *testing.T) {
			got, err := storage.FilesDependingOnAny([]string{tc.iface})
			if err != nil {
				t.Fatalf("FilesDependingOnAny(%q) failed: %v", tc.iface, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("FilesDependingOnAny(%q) = %v, want %v", tc.iface, got, tc.want)
			}
		})
	}
}
