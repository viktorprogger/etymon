package store

import (
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func classSymbolAt(name, path string) analysis.Symbol {
	sym := testSymbol(name, analysis.SymbolKindClass, "", 0)
	sym.FilePath = path
	return sym
}

func deltaTestMethod(name, returnType string) analysis.Symbol {
	return analysis.Symbol{
		Name:       name,
		Kind:       analysis.SymbolKindMethod,
		ParentName: "App\\Foo",
		FilePath:   "/a.php",
		ReturnType: analysis.ParseCanonicalType(returnType),
	}
}

func TestReindexFilesWithDeltas(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "deltas.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	first, err := storage.ReindexFilesWithDeltas([]FileSymbols{{
		FilePath: "/a.php",
		MtimeNs:  1,
		Size:     10,
		Symbols: []analysis.Symbol{
			classSymbolAt("App\\Foo", "/a.php"),
			deltaTestMethod("App\\Foo::bar", "int"),
			deltaTestMethod("App\\Foo::gone", "string"),
		},
		Deps: []string{"App\\Dep"},
	}})
	if err != nil {
		t.Fatalf("first reindex failed: %v", err)
	}
	if len(first) != 1 || first[0].BodyChanged {
		t.Fatalf("new file must not be body-only: %+v", first)
	}
	if len(first[0].OldSignatures) != 0 || len(first[0].NewSignatures) != 3 {
		t.Fatalf("unexpected first delta: %+v", first[0])
	}
	if len(first[0].OldDeps) != 0 {
		t.Fatalf("new file must have no old deps: %+v", first[0])
	}

	same, err := storage.ReindexFilesWithDeltas([]FileSymbols{{
		FilePath: "/a.php",
		MtimeNs:  2,
		Size:     10,
		Symbols: []analysis.Symbol{
			classSymbolAt("App\\Foo", "/a.php"),
			deltaTestMethod("App\\Foo::bar", "int"),
			deltaTestMethod("App\\Foo::gone", "string"),
		},
		Deps: []string{"App\\Dep"},
	}})
	if err != nil {
		t.Fatalf("second reindex failed: %v", err)
	}
	if !same[0].BodyChanged {
		t.Fatalf("unchanged signatures must be body-only: %+v", same[0])
	}
	if len(same[0].OldDeps) != 1 || same[0].OldDeps[0] != "App\\Dep" {
		t.Fatalf("old deps not captured: %+v", same[0])
	}

	changed, err := storage.ReindexFilesWithDeltas([]FileSymbols{{
		FilePath: "/a.php",
		MtimeNs:  3,
		Size:     10,
		Symbols: []analysis.Symbol{
			classSymbolAt("App\\Foo", "/a.php"),
			deltaTestMethod("App\\Foo::bar", "string"),
		},
		Deps: []string{"App\\Other"},
	}})
	if err != nil {
		t.Fatalf("third reindex failed: %v", err)
	}
	if changed[0].BodyChanged {
		t.Fatalf("changed return type must not be body-only: %+v", changed[0])
	}
	if _, ok := changed[0].OldSignatures[signatureKey(Signature{Name: "App\\Foo::gone", Kind: "method"})]; !ok {
		t.Fatalf("removed signature missing from old map: %+v", changed[0])
	}
	if _, ok := changed[0].NewSignatures[signatureKey(Signature{Name: "App\\Foo::gone", Kind: "method"})]; ok {
		t.Fatalf("removed signature still in new map: %+v", changed[0])
	}
	oldBar := changed[0].OldSignatures[signatureKey(Signature{Name: "App\\Foo::bar", Kind: "method"})]
	newBar := changed[0].NewSignatures[signatureKey(Signature{Name: "App\\Foo::bar", Kind: "method"})]
	if oldBar.ReturnType != "int" || newBar.ReturnType != "string" {
		t.Fatalf("return type delta wrong: old=%q new=%q", oldBar.ReturnType, newBar.ReturnType)
	}

	deps, err := storage.FileDependencies("/a.php")
	if err != nil {
		t.Fatalf("FileDependencies failed: %v", err)
	}
	if len(deps) != 1 || deps[0] != "App\\Other" {
		t.Fatalf("stale dependency survived reindex: %v", deps)
	}
}

func TestFilesDependingOnAny(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "reverse.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	files := []FileSymbols{
		{FilePath: "/a.php", MtimeNs: 1, Size: 1, Deps: []string{"App\\Foo", "App\\Bar"}},
		{FilePath: "/b.php", MtimeNs: 1, Size: 1, Deps: []string{"app\\foo"}},
		{FilePath: "/c.php", MtimeNs: 1, Size: 1, Deps: []string{"App\\Baz"}},
	}
	if err := storage.ReindexFiles(files); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	got, err := storage.FilesDependingOn("App\\Foo")
	if err != nil {
		t.Fatalf("FilesDependingOn failed: %v", err)
	}
	if len(got) != 2 || got[0] != "/a.php" || got[1] != "/b.php" {
		t.Fatalf("FilesDependingOn = %v, want [/a.php /b.php]", got)
	}

	got, err = storage.FilesDependingOnAny([]string{"App\\Bar", "App\\Baz", "App\\Bar"})
	if err != nil {
		t.Fatalf("FilesDependingOnAny failed: %v", err)
	}
	if len(got) != 2 || got[0] != "/a.php" || got[1] != "/c.php" {
		t.Fatalf("FilesDependingOnAny = %v, want [/a.php /c.php]", got)
	}

	got, err = storage.FilesDependingOnAny(nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("FilesDependingOnAny(nil) = %v, %v", got, err)
	}
}

func TestFileStateOriginAndStubLifecycle(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "origin.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	stubClass := testSymbol("PDO", analysis.SymbolKindClass, "", 0)
	stubClass.FilePath = "/stubs/PDO.php"
	workspaceClass := testSymbol("PDO", analysis.SymbolKindClass, "", 0)
	workspaceClass.FilePath = "/project/PDO.php"

	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "stub", OriginRoot: "/stubs", Symbols: []analysis.Symbol{stubClass}},
	}); err != nil {
		t.Fatalf("stub ReindexFiles failed: %v", err)
	}

	upToDate, err := storage.BatchCheckFilesUpToDate([]FileCheckInfo{
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "stub", OriginRoot: "/stubs"},
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "workspace"},
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "stub", OriginRoot: "/other"},
	})
	if err != nil {
		t.Fatalf("BatchCheckFilesUpToDate failed: %v", err)
	}
	if !upToDate["/stubs/PDO.php"] {
		t.Fatalf("expected the origin-matching entry to be up to date: %v", upToDate)
	}
	// The map is keyed by path, so check origin mismatches directly through a
	// single-entry query each.
	for _, info := range []FileCheckInfo{
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "workspace"},
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "stub", OriginRoot: "/other"},
	} {
		res, err := storage.BatchCheckFilesUpToDate([]FileCheckInfo{info})
		if err != nil {
			t.Fatalf("BatchCheckFilesUpToDate failed: %v", err)
		}
		if res["/stubs/PDO.php"] {
			t.Fatalf("origin mismatch must reindex: %+v", info)
		}
	}

	// Workspace wins over a stub for the same FQCN.
	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/project/PDO.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{workspaceClass}},
	}); err != nil {
		t.Fatalf("workspace ReindexFiles failed: %v", err)
	}
	def, err := storage.FindDefinition("PDO")
	if err != nil {
		t.Fatalf("FindDefinition failed: %v", err)
	}
	if def.FilePath != "/project/PDO.php" {
		t.Fatalf("definition = %s, want the workspace file", def.FilePath)
	}

	// Stub usage positions are never returned by references.
	if err := storage.ReplaceFileUsages("/stubs/PDO.php", []analysis.Symbol{usageSymbol("PDO::m", 0, 0, 0, 3)}); err != nil {
		t.Fatalf("stub usages failed: %v", err)
	}
	if err := storage.ReplaceFileUsages("/project/caller.php", []analysis.Symbol{usageSymbol("PDO::m", 0, 0, 0, 3)}); err != nil {
		t.Fatalf("workspace usages failed: %v", err)
	}
	refs, err := storage.FindReferences("PDO::m")
	if err != nil {
		t.Fatalf("FindReferences failed: %v", err)
	}
	if len(refs) != 1 || refs[0].FilePath != "/project/caller.php" {
		t.Fatalf("references must filter stub files: %+v", refs)
	}

	// Removing the stub root drops its rows but keeps workspace files.
	if err := storage.ClearStubsNotUnder([]string{"/elsewhere"}); err != nil {
		t.Fatalf("ClearStubsNotUnder failed: %v", err)
	}
	if _, err := storage.FindSymbolByName("PDO"); err != nil {
		// The stub class is gone; the workspace one remains.
		t.Fatalf("workspace symbol removed with the stub: %v", err)
	}
	symbols, err := storage.GetSymbolsByFile("/stubs/PDO.php")
	if err != nil {
		t.Fatalf("GetSymbolsByFile failed: %v", err)
	}
	if len(symbols) != 0 {
		t.Fatalf("stub rows survived ClearStubsNotUnder: %+v", symbols)
	}
}

func TestTemplateParamsRoundTrip(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "templates.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	sym := testSymbol("App\\Collection", analysis.SymbolKindClass, "", 0)
	sym.TemplateParams = analysis.ParseTemplateParams("T;U=array<int,App\\Foo>")
	if err := storage.ReindexFiles([]FileSymbols{{FilePath: "/test.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{sym}}}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	info, err := storage.FindSymbolByName("App\\Collection")
	if err != nil {
		t.Fatalf("FindSymbolByName failed: %v", err)
	}
	if info.TemplateParams != "T;U=array<int,App\\Foo>" {
		t.Fatalf("TemplateParams = %q", info.TemplateParams)
	}
}

func TestClearStubsNotUnderEmptyRemovesAllStubs(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "clearstubs.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()
	stub := testSymbol("PDO", analysis.SymbolKindClass, "", 0)
	stub.FilePath = "/stubs/PDO.php"
	ws := testSymbol("App\\Foo", analysis.SymbolKindClass, "", 0)
	ws.FilePath = "/project/Foo.php"
	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/stubs/PDO.php", MtimeNs: 1, Size: 1, Origin: "stub", OriginRoot: "/stubs", Symbols: []analysis.Symbol{stub}},
		{FilePath: "/project/Foo.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{ws}},
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}
	if err := storage.ClearStubsNotUnder(nil); err != nil {
		t.Fatalf("ClearStubsNotUnder(nil) failed: %v", err)
	}
	if rows, _ := storage.GetSymbolsByFile("/stubs/PDO.php"); len(rows) != 0 {
		t.Fatalf("stub rows survived: %+v", rows)
	}
	if rows, _ := storage.GetSymbolsByFile("/project/Foo.php"); len(rows) == 0 {
		t.Fatal("workspace rows were removed")
	}
}
