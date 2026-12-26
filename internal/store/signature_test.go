package store

import (
	"path/filepath"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func TestSignatureRoundTrip(t *testing.T) {
	storage, err := NewStorage(filepath.Join(t.TempDir(), "signature.db"))
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	defer storage.Close()

	symbols := []analysis.Symbol{
		{
			Name:       "App\\Foo::bar",
			Kind:       analysis.SymbolKindMethod,
			ParentName: "App\\Foo",
			FilePath:   "/a.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 1, Column: 0},
				EndPoint:   analysis.Point{Row: 1, Column: 10},
			},
			ReturnType: analysis.ParseCanonicalType("App\\Baz|int"),
		},
		{
			Name:       "App\\Foo::$prop",
			Kind:       analysis.SymbolKindProperty,
			ParentName: "App\\Foo",
			FilePath:   "/a.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 2, Column: 0},
				EndPoint:   analysis.Point{Row: 2, Column: 10},
			},
			DeclaredType: analysis.ParseCanonicalType("array<int,App\\Baz>"),
		},
		{
			Name:     "App\\Foo",
			Kind:     analysis.SymbolKindClass,
			FilePath: "/a.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: 0, Column: 0},
				EndPoint:   analysis.Point{Row: 0, Column: 5},
			},
		},
	}

	err = storage.ReindexFiles([]FileSymbols{{
		FilePath: "/a.php",
		MtimeNs:  1,
		Size:     2,
		Symbols:  symbols,
	}})
	if err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	method, err := storage.FindSymbolByName("App\\Foo::bar")
	if err != nil {
		t.Fatalf("FindSymbolByName failed: %v", err)
	}
	if method.ReturnType != "App\\Baz|int" {
		t.Fatalf("ReturnType = %q, want %q", method.ReturnType, "App\\Baz|int")
	}

	byFile, err := storage.GetSymbolsByFile("/a.php")
	if err != nil {
		t.Fatalf("GetSymbolsByFile failed: %v", err)
	}
	var property *SymbolInfo
	var class *SymbolInfo
	for i := range byFile {
		switch byFile[i].Name {
		case "App\\Foo::$prop":
			property = &byFile[i]
		case "App\\Foo":
			class = &byFile[i]
		}
	}
	if property == nil {
		t.Fatalf("property symbol not found")
	}
	if property.DeclaredType != "array<int,App\\Baz>" {
		t.Fatalf("DeclaredType = %q, want %q", property.DeclaredType, "array<int,App\\Baz>")
	}
	if class == nil {
		t.Fatalf("class symbol not found")
	}
	if class.ReturnType != "" || class.DeclaredType != "" {
		t.Fatalf("expected empty signature for class, got return=%q declared=%q", class.ReturnType, class.DeclaredType)
	}
}
