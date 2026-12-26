package analysis

import (
	"context"
	"reflect"
	"sort"
	"testing"
)

func TestFR3FindPhpDocEditsForFunction_BlockOnlyReferencesExactRanges(t *testing.T) {
	src := []byte(`/**
 * @see \App\Foo
 * @uses \App\Foo()
 * @link \App\Foo
 */`)

	edits := FindPhpDocEditsForFunction(src, `\App\Foo`, `App\Bar`)
	if len(edits) != 3 {
		t.Fatalf("edits = %#v, want three block reference edits", edits)
	}
	want := []PhpDocEdit{
		{Start: 12, End: 20, Text: `\App\Bar`},
		{Start: 30, End: 38, Text: `\App\Bar`},
		{Start: 50, End: 58, Text: `\App\Bar`},
	}
	if !reflect.DeepEqual(edits, want) {
		t.Fatalf("edits = %#v, want %#v", edits, want)
	}
	if got := applyFR3PhpDocEdits(src, edits); got != `/**
 * @see \App\Bar
 * @uses \App\Bar()
 * @link \App\Bar
 */` {
		t.Fatalf("edited block = %q", got)
	}
}

func TestFR3FindPhpDocEditsForFunction_InlineQualifiedAndDisambiguatedLinks(t *testing.T) {
	src := []byte(`<?php
/** {@see \App\Foo} {@uses App\Foo()} {@link \App\Foo()} */
`)
	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Renamed")
	if len(edits) != 3 {
		t.Fatalf("edits = %#v, want three inline reference edits", edits)
	}
	if got := applyFR3PhpDocEdits(src, edits); got != `<?php
/** {@see \App\Renamed} {@uses App\Renamed()} {@link \App\Renamed()} */
` {
		t.Fatalf("edited inline links = %q", got)
	}
}

func TestFR3FindPhpDocEditsForFunction_IsolatesClassAnnotationsAndAmbiguousLinks(t *testing.T) {
	src := []byte(`<?php
namespace App;
use function App\Foo as fooAlias;
/**
 * @param Foo $value
 * @return Foo
 * @var Foo $typed
 * @extends Foo
 * @see Foo
 * @see Foo()
 * @see \App\Foo
 * @link fooAlias
 */
`)

	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
	if got := applyFR3PhpDocEdits(src, edits); got != `<?php
namespace App;
use function App\Foo as fooAlias;
/**
 * @param Foo $value
 * @return Foo
 * @var Foo $typed
 * @extends Foo
 * @see Foo
 * @see Bar()
 * @see \App\Bar
 * @link fooAlias
 */
` {
		t.Fatalf("kind-isolated PHPDoc = %q", got)
	}
}

func TestFR3FindPhpDocEditsForFunction_AliasTokenIsNotRenamed(t *testing.T) {
	src := []byte(`<?php
namespace Consumer;
use function App\Foo as localFoo;
/** {@link localFoo} {@link \App\Foo()} {@link \App\Foo} */
`)

	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
	if got := applyFR3PhpDocEdits(src, edits); got != `<?php
namespace Consumer;
use function App\Foo as localFoo;
/** {@link localFoo} {@link \App\Bar()} {@link \App\Bar} */
` {
		t.Fatalf("alias/function links = %q", got)
	}
}

func TestFR3FindPhpDocEditsForFunction_ImplicitFunctionImportShadowing(t *testing.T) {
	src := []byte(`<?php
namespace App;
use function Other\Foo;
/**
 * @see Foo()
 * @see \App\Foo()
 */
`)

	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
	if got := applyFR3PhpDocEdits(src, edits); got != `<?php
namespace App;
use function Other\Foo;
/**
 * @see Foo()
 * @see \App\Bar()
 */
` {
		t.Fatalf("implicit function import was shadowed incorrectly: %q", got)
	}
}

func TestFR3FindPhpDocEditsForFunction_GroupImportShadowing(t *testing.T) {
	src := []byte(`<?php
namespace App;
use function Other\{Foo};
/** @see Foo() */
`)
	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
	if len(edits) != 0 {
		t.Fatalf("group function import shadowing edits = %#v, want none", edits)
	}
}

func TestFR3FindPhpDocEditsForFunction_UsesCanonicalNamePolicy(t *testing.T) {
	t.Run("relative-qualified name is namespace relative", func(t *testing.T) {
		src := []byte("<?php\nnamespace App;\n/** @see App\\Foo() */\n")
		edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
		if len(edits) != 0 {
			t.Fatalf("App\\Foo inside namespace App edits = %#v, want none", edits)
		}
	})
	t.Run("class alias prefixes qualified function link", func(t *testing.T) {
		src := []byte("<?php\nnamespace Other;\nuse Vendor\\App as App;\n/** @see App\\helper() */\n")
		edits := FindPhpDocEditsForFunction(src, "Vendor\\App\\helper", "Vendor\\App\\renamed")
		if got := applyFR3PhpDocEdits(src, edits); got != "<?php\nnamespace Other;\nuse Vendor\\App as App;\n/** @see App\\renamed() */\n" {
			t.Fatalf("aliased qualified link = %q", got)
		}
	})
	t.Run("namespace-relative function link", func(t *testing.T) {
		src := []byte("<?php\nnamespace App;\n/** @see namespace\\Foo() */\n")
		edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
		if got := applyFR3PhpDocEdits(src, edits); got != "<?php\nnamespace App;\n/** @see namespace\\Bar() */\n" {
			t.Fatalf("namespace-relative link = %q", got)
		}
	})
}

func TestFR3PhpDocFunctionContextIsPerNamespaceBlock(t *testing.T) {
	src := []byte("<?php\nnamespace A;\nclass X {}\nnamespace B;\n/** @see helper() */\n")
	if edits := FindPhpDocEditsForFunction(src, "A\\helper", "A\\renamed"); len(edits) != 0 {
		t.Fatalf("namespace B link edited for A\\helper: %#v", edits)
	}

	doc, err := Parse(context.Background(), src, "fr3-context.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols := ExtractPhpDocUsageSymbols(doc)
	names := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		names = append(names, symbol.Name)
	}
	if !reflect.DeepEqual(names, []string{"B\\helper"}) {
		t.Fatalf("per-block PHPDoc usage names = %v, want [B\\helper]", names)
	}
}

func TestFR3FindPhpDocEditsForFunctionUsesEnclosingBlockNamespace(t *testing.T) {
	src := []byte("<?php\nnamespace Other;\nclass X {}\nnamespace App;\n/** @see Foo() */\n")
	edits := FindPhpDocEditsForFunction(src, "App\\Foo", "App\\Bar")
	if got := applyFR3PhpDocEdits(src, edits); got != "<?php\nnamespace Other;\nclass X {}\nnamespace App;\n/** @see Bar() */\n" {
		t.Fatalf("enclosing namespace block link = %q", got)
	}
}

func TestFR3QualifiedFunctionLinkIgnoresFunctionImportAlias(t *testing.T) {
	src := []byte("<?php\nnamespace App;\nuse function Vendor\\Foo;\n/** @see Foo\\bar() */\n")
	if edits := FindPhpDocEditsForFunction(src, "Vendor\\Foo\\bar", "Vendor\\Foo\\renamed"); len(edits) != 0 {
		t.Fatalf("qualified link used function import alias: %#v", edits)
	}
	if got := applyFR3PhpDocEdits(src, FindPhpDocEditsForFunction(src, "App\\Foo\\bar", "App\\Foo\\renamed")); got != "<?php\nnamespace App;\nuse function Vendor\\Foo;\n/** @see Foo\\renamed() */\n" {
		t.Fatalf("namespace-relative qualified link = %q", got)
	}
}

func TestFR3ClassPhpDocEditsIgnoreFunctionLinkSyntax(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n/** @param Foo $x */\n/** {@see \\App\\Foo()} */\n/** @see \\App\\Foo() */\n")
	if got := applyFR3PhpDocEdits(src, FindPhpDocEditsForSymbol(src, "App\\Foo", "App\\Bar")); got != "<?php\nnamespace App;\n/** @param Bar $x */\n/** {@see \\App\\Foo()} */\n/** @see \\App\\Foo() */\n" {
		t.Fatalf("class PHPDoc edits = %q", got)
	}
}

func TestFR3BraceNamespaceGapDocBlockUsesNoInheritedNamespace(t *testing.T) {
	src := []byte("<?php\nnamespace A {\n}\n/** @see Foo() */\nnamespace B {\n}\n")
	if edits := FindPhpDocEditsForFunction(src, "B\\Foo", "B\\Bar"); len(edits) != 0 {
		t.Fatalf("gap docblock inherited last namespace: %#v", edits)
	}
}

func TestFR3InlineAbsoluteClassLinkSurvivesPhpDocFunctionProof(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n/** {@see \\App\\Foo} */\n")
	doc, err := Parse(context.Background(), src, "fr3-class-link.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols := ExtractPhpDocUsageSymbols(doc)
	resolved := ResolvePhpDocFunctionUsageSymbols(symbols, &fakeLookup{funcs: map[string]Type{}})
	found := false
	for _, symbol := range resolved {
		if symbol.Kind == SymbolKindUsage && symbol.Name == "App\\Foo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("inline class link was dropped by function proof: %+v", resolved)
	}
}

func applyFR3PhpDocEdits(src []byte, edits []PhpDocEdit) string {
	sorted := append([]PhpDocEdit(nil), edits...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })
	out := append([]byte(nil), src...)
	for _, edit := range sorted {
		out = append(append(append([]byte(nil), out[:edit.Start]...), edit.Text...), out[edit.End:]...)
	}
	return string(out)
}
