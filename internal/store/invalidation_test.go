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
