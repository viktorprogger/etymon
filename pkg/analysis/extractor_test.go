package analysis

import (
	"context"
	"testing"
)

func TestExtractSymbolsTreeSitter_ClassAndMethod(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

use Illuminate\Database\Eloquent\Model;
use App\Contracts\HasName;

class User extends Model implements HasName {
    public string $name;

    public function getName(): string {
        return $this->name;
    }
}

$u = new User();
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	var (
		foundClass     bool
		foundMethod    bool
		foundProperty  bool
		userParent     string
		userInterfaces []string
	)

	for _, s := range symbols {
		t.Logf("symbol: %s (%s) parent=%s interfaces=%v", s.Name, s.Kind, s.ParentName, s.Interfaces)
		switch s.Kind {
		case SymbolKindClass:
			if s.Name == "App\\Models\\User" {
				foundClass = true
				userParent = s.ParentName
				userInterfaces = s.Interfaces
			}
		case SymbolKindMethod:
			if s.Name == "App\\Models\\User::getName" {
				foundMethod = true
			}
		case SymbolKindProperty:
			if s.Name == "App\\Models\\User::$name" {
				foundProperty = true
			}
		}
	}

	if !foundClass {
		t.Fatalf("expected class symbol for App\\Models\\User")
	}
	if !foundMethod {
		t.Fatalf("expected method symbol for App\\Models\\User::getName")
	}
	if !foundProperty {
		t.Fatalf("expected property symbol for App\\Models\\User::$name")
	}

	if userParent != "Illuminate\\Database\\Eloquent\\Model" {
		t.Fatalf("unexpected parent: %q", userParent)
	}
	if len(userInterfaces) != 1 || userInterfaces[0] != "App\\Contracts\\HasName" {
		t.Fatalf("unexpected interfaces: %#v", userInterfaces)
	}
}

func TestExtractSymbolsTreeSitter_Function(t *testing.T) {
	src := []byte(`<?php
namespace App\Support;

function helper(): void {
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	found := false
	for _, s := range symbols {
		if s.Kind == SymbolKindFunction && s.Name == "App\\Support\\helper" {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("expected function symbol for App\\Support\\helper")
	}
}
