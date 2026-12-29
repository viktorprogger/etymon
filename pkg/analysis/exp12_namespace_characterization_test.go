package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Exp12 characterization: these tests pin namespace-local resolution behavior
// through Parse + ExtractSymbols. Each namespace block (braced, nested, or
// semicolon-delimited) owns its own declarations, usages, and alias table.

func exp12Parse(t *testing.T, src string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "exp12.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("document tree is nil")
	}
	t.Cleanup(func() { doc.Tree.Close() })
	return doc
}

func exp12Extract(t *testing.T, src string) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(exp12Parse(t, src))
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	return symbols
}

// exp12Decl is the comparable projection of declaration symbols. Usages and
// trait edges are projected separately.
type exp12Decl struct {
	Kind       SymbolKind
	Name       string
	Parent     string
	Interfaces string
}

func exp12DeclCounts(symbols []Symbol) map[exp12Decl]int {
	counts := make(map[exp12Decl]int)
	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum,
			SymbolKindFunction, SymbolKindMethod, SymbolKindProperty:
			counts[exp12Decl{
				Kind:       s.Kind,
				Name:       s.Name,
				Parent:     s.ParentName,
				Interfaces: strings.Join(s.Interfaces, ","),
			}]++
		}
	}
	return counts
}

func exp12CheckDecls(t *testing.T, symbols []Symbol, want []exp12Decl) {
	t.Helper()
	got := exp12DeclCounts(symbols)
	wantCounts := make(map[exp12Decl]int, len(want))
	for _, d := range want {
		wantCounts[d]++
	}
	if !reflect.DeepEqual(got, wantCounts) {
		t.Fatalf("declaration symbols mismatch\n got: %v\nwant: %v", got, wantCounts)
	}
}

func exp12UsageSet(symbols []Symbol) []string {
	seen := make(map[string]struct{})
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			seen[s.Name] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func exp12CheckUsageSet(t *testing.T, symbols []Symbol, want, forbidden []string) {
	t.Helper()
	got := exp12UsageSet(symbols)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if !reflect.DeepEqual(got, wantSorted) {
		t.Fatalf("usage names = %v, want %v", got, wantSorted)
	}
	have := make(map[string]struct{}, len(got))
	for _, name := range got {
		have[name] = struct{}{}
	}
	for _, name := range forbidden {
		if _, ok := have[name]; ok {
			t.Fatalf("unexpected usage %q; usages = %v", name, got)
		}
	}
}

func exp12Find(t *testing.T, symbols []Symbol, kind SymbolKind, name string) Symbol {
	t.Helper()
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			return s
		}
	}
	t.Fatalf("missing %s symbol %q; symbols = %+v", kind, name, symbols)
	return Symbol{}
}

type exp12TraitEdge struct {
	Kind       SymbolKind
	Class      string
	Trait      string
	Method     string
	Alias      string
	Visibility string
	Excluded   bool
}

func exp12TraitEdges(symbols []Symbol) []exp12TraitEdge {
	out := make([]exp12TraitEdge, 0)
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitUse && s.Kind != SymbolKindTraitAlias {
			continue
		}
		out = append(out, exp12TraitEdge{
			Kind:       s.Kind,
			Class:      s.Name,
			Trait:      s.ParentName,
			Method:     s.MethodName,
			Alias:      s.AliasName,
			Visibility: s.Visibility,
			Excluded:   s.Excluded,
		})
	}
	return out
}

// TestExp12BracedSiblingNamespaces pins that every declaration and usage in a
// braced namespace is prefixed by that block's namespace, and that methods and
// properties are owned by the enclosing class.
func TestExp12BracedSiblingNamespaces(t *testing.T) {
	src := `<?php
namespace A {
    use Vendor\Lib;
    class C {}
    interface I {}
    trait T {}
    enum E {}
    function f(Thing $x): void {}
    class Holder {
        public $p;
        public function m(Other $o): void {}
    }
}
namespace B {
    interface J {}
    trait U {}
    enum F {}
    class D {}
    function g(Thing $x): void {}
}
`
	symbols := exp12Extract(t, src)

	exp12CheckDecls(t, symbols, []exp12Decl{
		{Kind: SymbolKindClass, Name: "A\\C"},
		{Kind: SymbolKindInterface, Name: "A\\I"},
		{Kind: SymbolKindTrait, Name: "A\\T"},
		{Kind: SymbolKindEnum, Name: "A\\E"},
		{Kind: SymbolKindFunction, Name: "A\\f"},
		{Kind: SymbolKindClass, Name: "A\\Holder"},
		{Kind: SymbolKindProperty, Name: "A\\Holder::$p", Parent: "A\\Holder"},
		{Kind: SymbolKindMethod, Name: "A\\Holder::m", Parent: "A\\Holder"},
		{Kind: SymbolKindInterface, Name: "B\\J"},
		{Kind: SymbolKindTrait, Name: "B\\U"},
		{Kind: SymbolKindEnum, Name: "B\\F"},
		{Kind: SymbolKindClass, Name: "B\\D"},
		{Kind: SymbolKindFunction, Name: "B\\g"},
	})

	exp12CheckUsageSet(t, symbols,
		[]string{"Vendor\\Lib", "A\\Thing", "A\\Other", "B\\Thing"},
		[]string{"Thing", "Other", "Lib"})
}

// TestExp12SemicolonSiblingNamespaces pins per-block semicolon namespace
// scoping: declarations and usages following `namespace B;` belong to B, each
// block has its own alias table, and nothing leaks across the boundary.
func TestExp12SemicolonSiblingNamespaces(t *testing.T) {
	src := `<?php
namespace A;
use Vendor\One;
class C { public function m(One $x): void {} }
namespace B;
use Vendor\Two;
class D { public function m(Two $x): void {} }
function g(Other $x): void {}
`
	doc := exp12Parse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	exp12CheckDecls(t, symbols, []exp12Decl{
		{Kind: SymbolKindClass, Name: "A\\C"},
		{Kind: SymbolKindMethod, Name: "A\\C::m", Parent: "A\\C"},
		{Kind: SymbolKindClass, Name: "B\\D"},
		{Kind: SymbolKindMethod, Name: "B\\D::m", Parent: "B\\D"},
		{Kind: SymbolKindFunction, Name: "B\\g"},
	})

	exp12CheckUsageSet(t, symbols,
		[]string{"Vendor\\One", "Vendor\\Two", "B\\Other"},
		[]string{"One", "Two", "Other", "A\\Other", "A\\Two", "B\\One"})

	info := CachedNamespaceInfo(doc)
	if info == nil {
		t.Fatalf("namespace info was not cached")
	}
	if info.Namespace != "A" {
		t.Fatalf("cached namespace = %q, want A (first non-empty)", info.Namespace)
	}
}

// TestExp12NestedNamespaceScoping pins per-block scoping for nested braced
// namespaces: everything inside the inner block (declarations, members,
// parents, interfaces, usages, and trait edges) resolves against the
// concatenated scope Outer\Inner, while declarations after the inner block
// continue to resolve against Outer and never inherit the Inner prefix.
func TestExp12NestedNamespaceScoping(t *testing.T) {
	src := `<?php
namespace Outer {
    class Before {}
    namespace Inner {
        interface Contract {}
        class Base {}
        trait Helper { public function help() {} }
        class Inside extends Base implements Contract {
            use Helper;
            public $p;
            public function m(Dep $d): void {}
        }
    }
    class After {}
    function outerFn(OuterDep $x): void {}
}
`
	symbols := exp12Extract(t, src)

	exp12CheckDecls(t, symbols, []exp12Decl{
		{Kind: SymbolKindClass, Name: "Outer\\Before"},
		{Kind: SymbolKindInterface, Name: "Outer\\Inner\\Contract"},
		{Kind: SymbolKindClass, Name: "Outer\\Inner\\Base"},
		{Kind: SymbolKindTrait, Name: "Outer\\Inner\\Helper"},
		{Kind: SymbolKindMethod, Name: "Outer\\Inner\\Helper::help", Parent: "Outer\\Inner\\Helper"},
		{Kind: SymbolKindClass, Name: "Outer\\Inner\\Inside", Parent: "Outer\\Inner\\Base", Interfaces: "Outer\\Inner\\Contract"},
		{Kind: SymbolKindProperty, Name: "Outer\\Inner\\Inside::$p", Parent: "Outer\\Inner\\Inside"},
		{Kind: SymbolKindMethod, Name: "Outer\\Inner\\Inside::m", Parent: "Outer\\Inner\\Inside"},
		{Kind: SymbolKindClass, Name: "Outer\\After"},
		{Kind: SymbolKindFunction, Name: "Outer\\outerFn"},
	})

	exp12CheckUsageSet(t, symbols,
		[]string{
			"Outer\\Inner\\Base",
			"Outer\\Inner\\Contract",
			"Outer\\Inner\\Helper",
			"Outer\\Inner\\Dep",
			"Outer\\OuterDep",
		},
		[]string{"Outer\\Inner\\After", "Outer\\Inner\\outerFn", "Outer\\Inner\\OuterDep"})

	wantEdges := []exp12TraitEdge{
		{Kind: SymbolKindTraitUse, Class: "Outer\\Inner\\Inside", Trait: "Outer\\Inner\\Helper"},
	}
	if got := exp12TraitEdges(symbols); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("trait edges = %#v, want %#v", got, wantEdges)
	}
}

// TestExp12GlobalNamespaceFallback pins global-block semantics: top-level
// declarations and usages outside any braced namespace stay global, both before
// and after named blocks, while each named block keeps its own prefix.
func TestExp12GlobalNamespaceFallback(t *testing.T) {
	src := `<?php
class GlobalBefore {}
function globalFn(GlobalDep $x): void {}
namespace N {
    class Inside {}
}
namespace M {
    class InM {}
}
class GlobalAfter {}
function globalAfter(AfterDep $x): void {}
`
	doc := exp12Parse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	exp12CheckDecls(t, symbols, []exp12Decl{
		{Kind: SymbolKindClass, Name: "GlobalBefore"},
		{Kind: SymbolKindFunction, Name: "globalFn"},
		{Kind: SymbolKindClass, Name: "N\\Inside"},
		{Kind: SymbolKindClass, Name: "M\\InM"},
		{Kind: SymbolKindClass, Name: "GlobalAfter"},
		{Kind: SymbolKindFunction, Name: "globalAfter"},
	})

	exp12CheckUsageSet(t, symbols,
		[]string{"GlobalDep", "AfterDep"},
		[]string{"N\\GlobalDep", "N\\AfterDep", "M\\GlobalDep", "M\\AfterDep"})

	info := CachedNamespaceInfo(doc)
	if info == nil {
		t.Fatalf("namespace info was not cached")
	}
	if info.Namespace != "N" {
		t.Fatalf("cached namespace = %q, want N (first non-empty)", info.Namespace)
	}
}

// TestExp12UsageNamespaceCapture pins how a usage token is resolved: simple
// names get the enclosing namespace, aliases resolve through use declarations,
// relative qualified names are prefixed with the enclosing namespace (with
// alias expansion on the first segment), and leading-backslash names stay
// global with the leading backslash preserved.
func TestExp12UsageNamespaceCapture(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		want      []string
		forbidden []string
	}{
		{
			name: "unqualified in method and function",
			src: `<?php
namespace App;
class C { public function m(Local $a): void { new Local(); } }
function f(Also $b): void {}
`,
			want:      []string{"App\\Local", "App\\Also"},
			forbidden: []string{"Local", "Also"},
		},
		{
			name: "fully qualified stays global",
			src: `<?php
namespace App;
class C { public function m(\Fully\Qualified $a): void { new \Fully\Qualified(); } }
`,
			want:      []string{"\\Fully\\Qualified"},
			forbidden: []string{"Fully\\Qualified", "App\\Fully\\Qualified"},
		},
		{
			name: "alias from use declaration",
			src: `<?php
namespace App;
use Vendor\Pkg\Aliased as Alias;
class C { public function m(Alias $a): void { new Alias(); } }
`,
			want:      []string{"Vendor\\Pkg\\Aliased"},
			forbidden: []string{"Alias", "App\\Alias"},
		},
		{
			name: "qualified without leading backslash gets enclosing namespace",
			src: `<?php
namespace App;
class C { public function m(Sub\Thing $a): void { new Sub\Thing(); } }
`,
			want:      []string{"App\\Sub\\Thing"},
			forbidden: []string{"Sub\\Thing", "Thing"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp12CheckUsageSet(t, exp12Extract(t, tc.src), tc.want, tc.forbidden)
		})
	}
}

// TestExp12NamespacedInheritancePhpDoc pins inheritance, trait adaptation and
// PHPDoc template extraction inside a braced namespace.
func TestExp12NamespacedInheritancePhpDoc(t *testing.T) {
	src := `<?php
namespace App {
    use Vendor\Base;
    trait Helper { public function help() {} }
    interface Contract {}
    /**
     * @template T of object
     * @extends Base<T>
     */
    class Child extends Base implements Contract {
        use Helper {
            Helper::help as protected renamed;
        }
    }
}
`
	symbols := exp12Extract(t, src)

	exp12CheckDecls(t, symbols, []exp12Decl{
		{Kind: SymbolKindTrait, Name: "App\\Helper"},
		{Kind: SymbolKindMethod, Name: "App\\Helper::help", Parent: "App\\Helper"},
		{Kind: SymbolKindInterface, Name: "App\\Contract"},
		{Kind: SymbolKindClass, Name: "App\\Child", Parent: "Vendor\\Base", Interfaces: "App\\Contract"},
	})

	child := exp12Find(t, symbols, SymbolKindClass, "App\\Child")
	if got, want := child.TemplateParams.String(), "T=object"; got != want {
		t.Fatalf("template params = %q, want %q", got, want)
	}
	if got, want := child.TemplateArgs, "Vendor\\Base<T>"; got != want {
		t.Fatalf("template args = %q, want %q", got, want)
	}

	wantEdges := []exp12TraitEdge{
		{Kind: SymbolKindTraitUse, Class: "App\\Child", Trait: "App\\Helper"},
		{Kind: SymbolKindTraitAlias, Class: "App\\Child", Trait: "App\\Helper", Method: "help", Alias: "renamed", Visibility: "protected"},
	}
	if got := exp12TraitEdges(symbols); !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("trait edges = %#v, want %#v", got, wantEdges)
	}
}
