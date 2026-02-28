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
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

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

func TestExtractNamespaceAndAliases_TreeSitter(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

use Illuminate\Database\Eloquent\Model;
use App\Contracts\HasName as NameContract;
use App\Foo\{Bar, Baz as Qux};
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

	info := ExtractNamespaceAndAliases(src)
	if info == nil {
		t.Fatalf("expected namespace info")
	}
	if info.Namespace != "App\\Models" {
		t.Fatalf("unexpected namespace: %q", info.Namespace)
	}

	if got := info.Aliases["Model"]; got != "Illuminate\\Database\\Eloquent\\Model" {
		t.Fatalf("unexpected alias Model -> %q", got)
	}
	if got := info.Aliases["NameContract"]; got != "App\\Contracts\\HasName" {
		t.Fatalf("unexpected alias NameContract -> %q", got)
	}
	if got := info.Aliases["Bar"]; got != "App\\Foo\\Bar" {
		t.Fatalf("unexpected alias Bar -> %q", got)
	}
	if got := info.Aliases["Qux"]; got != "App\\Foo\\Baz" {
		t.Fatalf("unexpected alias Qux -> %q", got)
	}
}

func TestExtractSymbolsTreeSitter_InstanceofUsage(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

final class Controller {
    public function run(mixed $x): void {
        if ($x instanceof Language) {
        }
    }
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
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	found := false
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && s.Name == "App\\Models\\Language" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected usage symbol for instanceof Language")
	}
}

func TestExtractSymbolsTreeSitter_ExtendsImplementsAndTraitUse_ShortNames(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

trait TT {}
interface I1 {}
class Base {}

final class C extends Base implements I1 {
    use TT;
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
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	need := map[string]bool{
		"App\\Models\\Base": false,
		"App\\Models\\I1":   false,
		"App\\Models\\TT":   false,
	}
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if _, ok := need[s.Name]; ok {
			need[s.Name] = true
		}
	}

	for name, ok := range need {
		if !ok {
			t.Fatalf("expected usage symbol for %s", name)
		}
	}
}

func TestExtractFirstClassLikeName(t *testing.T) {
	src := []byte(`<?php
namespace A;

trait T {}

class C {}
`)

	name := ExtractFirstClassLikeName(src)
	if name != "T" {
		t.Fatalf("unexpected first class-like name: %q", name)
	}
}

func TestExtractNamespaceNameByteRange(t *testing.T) {
	src := []byte("<?php\n\nnamespace App\\Models;\n\nclass X {}\n")

	start, end, ok := ExtractNamespaceNameByteRange(src)
	if !ok {
		t.Fatalf("expected range")
	}
	if start < 0 || end <= start || end > len(src) {
		t.Fatalf("invalid range: %d..%d", start, end)
	}
	if got := string(src[start:end]); got != "App\\Models" {
		t.Fatalf("unexpected namespace text: %q", got)
	}
}

func TestFindNamespaceBaseReplacements(t *testing.T) {
	src := []byte("<?php\n" +
		"namespace App\\Foo\\Bar;\n" +
		"use App\\Foo\\Baz;\n" +
		"use App\\Foo\\Qux as QQ;\n" +
		"use App\\Foo\\{A, B as C};\n" +
		"$x = \\App\\Foo\\Bar\\Z::class;\n")

	locs := FindNamespaceBaseReplacements(src, "App\\Foo")
	if len(locs) == 0 {
		t.Fatalf("expected replacements")
	}

	for _, loc := range locs {
		if loc[0] < 0 || loc[1] <= loc[0] || loc[1] > len(src) {
			t.Fatalf("invalid loc: %#v", loc)
		}
		if got := string(src[loc[0]:loc[1]]); got != "App\\Foo" {
			t.Fatalf("unexpected match: %q", got)
		}
	}
}
