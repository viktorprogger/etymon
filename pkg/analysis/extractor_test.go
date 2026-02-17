package analysis

import (
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	treesitter "github.com/tree-sitter/go-tree-sitter"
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

func TestExtractUnqualifiedNamesWithKind(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected []UnqualifiedName
	}{
		{
			name: "class usage",
			content: `<?php
use Some\Ns\Foo;
use function Some\Ns\bar;
use const Some\Ns\BAZ;

class Test {
    public function method() {
        $obj = new Foo();
        bar();
        echo BAZ;
        $other = new AnotherClass();
    }
}`,
			expected: []UnqualifiedName{
				{Name: "AnotherClass", Kind: UseKindClass},
				{Name: "Foo", Kind: UseKindClass},
				{Name: "BAZ", Kind: UseKindConstant},
				{Name: "bar", Kind: UseKindFunction},
			},
		},
		{
			name: "namespaced calls should be ignored",
			content: `<?php
class Test {
    public function method() {
        $obj = new \Some\Ns\Foo();
        \Some\Ns\bar();
        echo \Some\Ns\BAZ;
    }
}`,
			expected: []UnqualifiedName{},
		},
		{
			name: "class constants and ::class",
			content: `<?php
use Some\Class;

class Test {
    public function method() {
        echo Class::CONSTANT;
        echo Class::class;
    }
}`,
			expected: []UnqualifiedName{
				{Name: "Class", Kind: UseKindClass},
				{Name: "CONSTANT", Kind: UseKindConstant},
			},
		},
		{
			name: "function calls with various contexts",
			content: `<?php
use function Some\external_func;

class Test {
    public function method() {
        external_func();
        internal_func();
        $this->privateMethod();
    }
}

function internal_func() {
    global_func();
}`,
			expected: []UnqualifiedName{
				{Name: "external_func", Kind: UseKindFunction},
				{Name: "global_func", Kind: UseKindFunction},
				{Name: "internal_func", Kind: UseKindFunction},
			},
		},
		{
			name: "const declarations and usage",
			content: `<?php
const GLOBAL_CONST = 1;

class Test {
    const CLASS_CONST = 2;
    
    public function method() {
        echo GLOBAL_CONST;
        echo self::CLASS_CONST;
        echo EXTERNAL_CONST;
    }
}`,
			expected: []UnqualifiedName{
				{Name: "EXTERNAL_CONST", Kind: UseKindConstant},
				{Name: "GLOBAL_CONST", Kind: UseKindConstant},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ExtractUnqualifiedNamesWithKind([]byte(tt.content))
			// Sort both results for consistent comparison
			sort.Slice(result, func(i, j int) bool {
				if result[i].Name != result[j].Name {
					return result[i].Name < result[j].Name
				}
				return result[i].Kind < result[j].Kind
			})
			sort.Slice(tt.expected, func(i, j int) bool {
				if tt.expected[i].Name != tt.expected[j].Name {
					return tt.expected[i].Name < tt.expected[j].Name
				}
				return tt.expected[i].Kind < tt.expected[j].Kind
			})
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestFindUseDeclarations(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected []UseDeclaration
	}{
		{
			name: "simple class uses",
			content: `<?php
use Some\Ns\Foo;
use Some\Ns\Bar as Baz;
use Another\Thing;`,
			expected: []UseDeclaration{
				{
					Kind:    UseKindClass,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Some\\Ns\\Foo", Alias: "Foo"},
					},
				},
				{
					Kind:    UseKindClass,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Some\\Ns\\Bar", Alias: "Baz"},
					},
				},
				{
					Kind:    UseKindClass,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Another\\Thing", Alias: "Thing"},
					},
				},
			},
		},
		{
			name: "function and constant uses",
			content: `<?php
use function Some\Ns\foo;
use function Another\Ns\bar as baz;
use const Some\Ns\CONSTANT;
use const Another\Ns\OTHER as ALIAS;`,
			expected: []UseDeclaration{
				{
					Kind:    UseKindFunction,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Some\\Ns\\foo", Alias: "foo"},
					},
				},
				{
					Kind:    UseKindFunction,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Another\\Ns\\bar", Alias: "baz"},
					},
				},
				{
					Kind:    UseKindConstant,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Some\\Ns\\CONSTANT", Alias: "CONSTANT"},
					},
				},
				{
					Kind:    UseKindConstant,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Another\\Ns\\OTHER", Alias: "ALIAS"},
					},
				},
			},
		},
		{
			name: "group use for classes",
			content: `<?php
use Some\Ns\{Foo, Bar as Baz, Another\Thing};`,
			expected: []UseDeclaration{
				{
					Kind:       UseKindClass,
					IsGroup:    true,
					BasePrefix: "Some\\Ns",
					Members: []UseMember{
						{FullName: "Some\\Ns\\Foo", Alias: "Foo"},
						{FullName: "Some\\Ns\\Bar", Alias: "Baz"},
						{FullName: "Some\\Ns\\Another\\Thing", Alias: "Thing"},
					},
				},
			},
		},
		{
			name: "group use for functions",
			content: `<?php
use function Some\Ns\{foo, bar as baz, another\func};`,
			expected: []UseDeclaration{
				{
					Kind:       UseKindFunction,
					IsGroup:    true,
					BasePrefix: "Some\\Ns",
					Members: []UseMember{
						{FullName: "Some\\Ns\\foo", Alias: "foo"},
						{FullName: "Some\\Ns\\bar", Alias: "baz"},
						{FullName: "Some\\Ns\\another\\func", Alias: "func"},
					},
				},
			},
		},
		{
			name: "mixed simple and group uses",
			content: `<?php
use Simple\Class;
use function Some\Ns\{func1, func2};
use const Some\Ns\CONST1;
use Group\Ns\{Class1, Class2 as C2};`,
			expected: []UseDeclaration{
				{
					Kind:    UseKindClass,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Simple\\Class", Alias: "Class"},
					},
				},
				{
					Kind:       UseKindFunction,
					IsGroup:    true,
					BasePrefix: "Some\\Ns",
					Members: []UseMember{
						{FullName: "Some\\Ns\\func1", Alias: "func1"},
						{FullName: "Some\\Ns\\func2", Alias: "func2"},
					},
				},
				{
					Kind:    UseKindConstant,
					IsGroup: false,
					Members: []UseMember{
						{FullName: "Some\\Ns\\CONST1", Alias: "CONST1"},
					},
				},
				{
					Kind:       UseKindClass,
					IsGroup:    true,
					BasePrefix: "Group\\Ns",
					Members: []UseMember{
						{FullName: "Group\\Ns\\Class1", Alias: "Class1"},
						{FullName: "Group\\Ns\\Class2", Alias: "C2"},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := FindUseDeclarations([]byte(tt.content))
			// Normalize ranges for comparison
			for i := range result {
				for j := range result[i].Members {
					result[i].Members[j].Range = [2]int{}
				}
				result[i].Range = [2]int{}
			}
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestParseUseDeclaration(t *testing.T) {
	content := `<?php
use function Some\Ns\{foo, bar as baz};
`
	doc, err := Parse(context.Background(), []byte(content), "")
	assert.NoError(t, err)
	assert.NotNil(t, doc)
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	assert.NotNil(t, root)

	// Find the use declaration
	var useDecl *treesitter.Node
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n != nil && n.Kind() == "namespace_use_declaration" {
			useDecl = n
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)

	assert.NotNil(t, useDecl)

	decl := parseUseDeclaration(useDecl, []byte(content))
	assert.NotNil(t, decl)
	assert.Equal(t, UseKindFunction, decl.Kind)
	assert.True(t, decl.IsGroup)
	assert.Equal(t, "Some\\Ns", decl.BasePrefix)
	assert.Len(t, decl.Members, 2)
	assert.Equal(t, "Some\\Ns\\foo", decl.Members[0].FullName)
	assert.Equal(t, "foo", decl.Members[0].Alias)
	assert.Equal(t, "Some\\Ns\\bar", decl.Members[1].FullName)
	assert.Equal(t, "baz", decl.Members[1].Alias)
}
