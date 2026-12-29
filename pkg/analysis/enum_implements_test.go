package analysis

import (
	"context"
	"reflect"
	"testing"
)

func extractEnumTestSymbols(t *testing.T, src, filename string) []Symbol {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), filename)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parse returned nil document/tree")
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("ExtractSymbolsTreeSitter error: %v", err)
	}
	return symbols
}

// TestEnumImplementsInterfaceResolution pins that enum implements clauses are
// resolved through the same namespace, import alias, relative qualified name,
// and leading-backslash FQN rules as class implements clauses, preserving
// source order.
func TestEnumImplementsInterfaceResolution(t *testing.T) {
	src := `<?php
namespace App\Domain;

use Vendor\Contracts\First as FirstAlias;
use Vendor\Contracts\Second;

enum Status: string implements FirstAlias, Sub\Relative, \Global\Contracts\Third, Second {
    case Active = 'active';
    case Inactive = 'inactive';
}
`
	symbols := extractEnumTestSymbols(t, src, "enum_implements.php")

	var enumSymbols []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindEnum {
			enumSymbols = append(enumSymbols, s)
		}
	}
	if len(enumSymbols) != 1 {
		t.Fatalf("expected exactly one enum symbol, got %d: %+v", len(enumSymbols), enumSymbols)
	}

	enum := enumSymbols[0]
	if enum.Name != `App\Domain\Status` {
		t.Fatalf("enum Name = %q, want %q", enum.Name, `App\Domain\Status`)
	}
	if enum.Kind != SymbolKindEnum {
		t.Fatalf("enum Kind = %q, want %q", enum.Kind, SymbolKindEnum)
	}
	if enum.ParentName != "" {
		t.Fatalf("enum ParentName = %q, want empty", enum.ParentName)
	}

	wantInterfaces := []string{
		`Vendor\Contracts\First`,
		`App\Domain\Sub\Relative`,
		`\Global\Contracts\Third`,
		`Vendor\Contracts\Second`,
	}
	if !reflect.DeepEqual(enum.Interfaces, wantInterfaces) {
		t.Fatalf("enum Interfaces = %#v, want %#v", enum.Interfaces, wantInterfaces)
	}
}

// TestEnumWithoutInterfacesPreservesDeclaration pins that pure and backed enums
// without an implements clause keep extracting their declaration with an empty
// interface list even when enum cases and a backing type are present.
func TestEnumWithoutInterfacesPreservesDeclaration(t *testing.T) {
	src := `<?php
namespace App\Model;

enum Plain {
    case One;
    case Two;
}

enum Backed: int {
    case Ready = 1;
    case Done = 2;
}
`
	symbols := extractEnumTestSymbols(t, src, "enum_plain.php")

	byName := make(map[string]Symbol)
	for _, s := range symbols {
		if s.Kind != SymbolKindEnum {
			continue
		}
		byName[s.Name] = s
	}
	if len(byName) != 2 {
		t.Fatalf("expected exactly two enum symbols, got %d: %+v", len(byName), byName)
	}

	for _, name := range []string{`App\Model\Plain`, `App\Model\Backed`} {
		enum, ok := byName[name]
		if !ok {
			t.Fatalf("missing enum declaration %q; got %+v", name, byName)
		}
		if enum.ParentName != "" {
			t.Errorf("%s ParentName = %q, want empty", name, enum.ParentName)
		}
		if len(enum.Interfaces) != 0 {
			t.Errorf("%s Interfaces = %#v, want empty", name, enum.Interfaces)
		}
	}
}

// TestEnumImplementsInterfaceMalformedClause pins that a malformed enum body
// does not discard a syntactically intact implements clause, mirroring how
// class declarations recover the same partial source.
func TestEnumImplementsInterfaceMalformedClause(t *testing.T) {
	t.Run("malformed body keeps resolved clause", func(t *testing.T) {
		src := `<?php
namespace App\Broken;

enum Partial: string implements Contracts\First, \Vendor\Second {
    case Broken = ;
}
`
		symbols := extractEnumTestSymbols(t, src, "enum_partial.php")

		var enum *Symbol
		for i := range symbols {
			if symbols[i].Kind == SymbolKindEnum && symbols[i].Name == `App\Broken\Partial` {
				enum = &symbols[i]
				break
			}
		}
		if enum == nil {
			var enumNames []string
			for _, s := range symbols {
				if s.Kind == SymbolKindEnum {
					enumNames = append(enumNames, s.Name)
				}
			}
			t.Fatalf("missing partial enum declaration App\\Broken\\Partial; got enums %v", enumNames)
		}
		if enum.ParentName != "" {
			t.Fatalf("partial enum ParentName = %q, want empty", enum.ParentName)
		}
		want := []string{`App\Broken\Contracts\First`, `\Vendor\Second`}
		if !reflect.DeepEqual(enum.Interfaces, want) {
			t.Fatalf("partial enum Interfaces = %#v, want %#v", enum.Interfaces, want)
		}
	})

	t.Run("empty clause yields no interfaces", func(t *testing.T) {
		src := `<?php
namespace App\Broken;

enum EmptyClause implements {
    case Broken;
}
`
		symbols := extractEnumTestSymbols(t, src, "enum_empty_clause.php")

		var enum *Symbol
		for i := range symbols {
			if symbols[i].Kind == SymbolKindEnum && symbols[i].Name == `App\Broken\EmptyClause` {
				enum = &symbols[i]
				break
			}
		}
		if enum == nil {
			t.Fatalf("missing enum declaration App\\Broken\\EmptyClause")
		}
		if len(enum.Interfaces) != 0 {
			t.Fatalf("EmptyClause Interfaces = %#v, want empty", enum.Interfaces)
		}
	})
}
