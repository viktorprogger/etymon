package analysis

import (
	"context"
	"reflect"
	"testing"
)

// Exp10 characterization: these tests pin the current observable behavior of
// namespace/alias extraction, trait-use edge emission and PHPDoc usage
// extraction. They are intentionally written against the pre-Exp10
// implementation so the performance refactor cannot change semantics.

func exp10Parse(t *testing.T, src string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "exp10.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("document tree is nil")
	}
	t.Cleanup(func() { doc.Tree.Close() })
	return doc
}

func exp10ExtractSymbols(t *testing.T, src string) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(exp10Parse(t, src))
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	return symbols
}

// traitEdge is the comparable projection of the trait_use/trait_alias symbol
// metadata that the index consumes.
type traitEdge struct {
	Kind       SymbolKind
	Class      string
	Trait      string
	Method     string
	Alias      string
	Visibility string
	Excluded   bool
}

func traitEdges(symbols []Symbol) []traitEdge {
	out := make([]traitEdge, 0)
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitUse && s.Kind != SymbolKindTraitAlias {
			continue
		}
		out = append(out, traitEdge{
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

func usageNames(symbols []Symbol) []string {
	out := make([]string, 0)
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			out = append(out, s.Name)
		}
	}
	return out
}

func countUsage(symbols []Symbol, name string) int {
	n := 0
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && s.Name == name {
			n++
		}
	}
	return n
}

// TestExp10TraitUseEdgesAndOrdering pins the exact trait_use/trait_alias edge
// sequence for a class with multiple traits and every adaptation form, and
// that the edges are appended after all query-emitted symbols.
func TestExp10TraitUseEdgesAndOrdering(t *testing.T) {
	src := `<?php
namespace App;

trait Alpha { public function foo() {} public function bar() {} }
trait Beta { public function foo() {} }
trait Gamma { public function baz() {} }

class UsesTraits {
    use Alpha, Beta {
        Beta::foo insteadof Alpha;
        Alpha::foo as betaFoo;
        Alpha::bar as protected;
        Beta::foo as public betaPublic;
    }
    use Gamma;
}
`

	symbols := exp10ExtractSymbols(t, src)

	firstEdge := -1
	for i, s := range symbols {
		if s.Kind != SymbolKindTraitUse && s.Kind != SymbolKindTraitAlias {
			if firstEdge >= 0 {
				t.Fatalf("non-trait symbol %q (%s) emitted after trait edges at %d", s.Name, s.Kind, i)
			}
			continue
		}
		if firstEdge < 0 {
			firstEdge = i
		}
	}
	if firstEdge < 0 {
		t.Fatalf("expected trait use edges")
	}

	want := []traitEdge{
		{Kind: SymbolKindTraitUse, Class: "App\\UsesTraits", Trait: "App\\Alpha"},
		{Kind: SymbolKindTraitUse, Class: "App\\UsesTraits", Trait: "App\\Beta"},
		{Kind: SymbolKindTraitAlias, Class: "App\\UsesTraits", Trait: "App\\Beta", Method: "foo"},
		{Kind: SymbolKindTraitAlias, Class: "App\\UsesTraits", Trait: "App\\Alpha", Method: "foo", Excluded: true},
		{Kind: SymbolKindTraitAlias, Class: "App\\UsesTraits", Trait: "App\\Alpha", Method: "foo", Alias: "betaFoo"},
		{Kind: SymbolKindTraitAlias, Class: "App\\UsesTraits", Trait: "App\\Alpha", Method: "bar", Visibility: "protected"},
		{Kind: SymbolKindTraitAlias, Class: "App\\UsesTraits", Trait: "App\\Beta", Method: "foo", Alias: "betaPublic", Visibility: "public"},
		{Kind: SymbolKindTraitUse, Class: "App\\UsesTraits", Trait: "App\\Gamma"},
	}
	got := traitEdges(symbols)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trait edges = %#v, want %#v", got, want)
	}

	// Each syntactic edge must appear exactly once.
	seen := make(map[traitEdge]bool, len(got))
	for _, e := range got {
		if seen[e] {
			t.Fatalf("duplicate trait edge: %#v", e)
		}
		seen[e] = true
	}

	// Extraction is deterministic across independent parses.
	for n := 0; n < 3; n++ {
		if again := traitEdges(exp10ExtractSymbols(t, src)); !reflect.DeepEqual(again, want) {
			t.Fatalf("run %d: trait edges = %#v, want %#v", n, again, want)
		}
	}
}

// TestExp10TraitUseQualifiedNames pins how qualified and nested trait names
// are recorded: relative qualified names are prefixed with the enclosing
// namespace (their first segment may still resolve through a class alias),
// leading-backslash names stay global with the leading backslash preserved,
// and simple names are namespace/alias resolved.
func TestExp10TraitUseQualifiedNames(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Pkg\Aliased;

class Q {
    use \Vendor\Pkg\Alpha;
    use Vendor\Pkg\Beta, Local;
    use Deep\Nested\Gamma;
    use Aliased;
}
`

	want := []traitEdge{
		{Kind: SymbolKindTraitUse, Class: "App\\Q", Trait: "\\Vendor\\Pkg\\Alpha"},
		{Kind: SymbolKindTraitUse, Class: "App\\Q", Trait: "App\\Vendor\\Pkg\\Beta"},
		{Kind: SymbolKindTraitUse, Class: "App\\Q", Trait: "App\\Local"},
		{Kind: SymbolKindTraitUse, Class: "App\\Q", Trait: "App\\Deep\\Nested\\Gamma"},
		{Kind: SymbolKindTraitUse, Class: "App\\Q", Trait: "Vendor\\Pkg\\Aliased"},
	}
	got := traitEdges(exp10ExtractSymbols(t, src))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trait edges = %#v, want %#v", got, want)
	}
}

// TestExp10AnonymousClassTraitUseNotAttributed pins that a trait use inside an
// anonymous class produces no edge for the outer named class (and no edge at
// all, since the anonymous class has no stable owner name).
func TestExp10AnonymousClassTraitUseNotAttributed(t *testing.T) {
	src := `<?php
namespace App;
trait T { public function t() {} }
class Outer {
    public function make() {
        return new class {
            use T;
            public function inner() {}
        };
    }
}
`

	symbols := exp10ExtractSymbols(t, src)

	if edges := traitEdges(symbols); len(edges) != 0 {
		t.Fatalf("anonymous-class trait use must not emit edges, got %#v", edges)
	}
	for _, s := range symbols {
		if s.Kind == SymbolKindMethod && (s.Name == "App\\Outer::inner" || s.Name == "App\\Outer::make::inner") {
			t.Fatalf("anonymous-class method attributed to outer class: %+v", s)
		}
		if s.Kind == SymbolKindMethod && s.ParentName == "App\\Outer" && s.Name != "App\\Outer::make" {
			t.Fatalf("unexpected method attributed to Outer: %+v", s)
		}
	}

	var sawOuterMake bool
	for _, s := range symbols {
		if s.Kind == SymbolKindMethod && s.Name == "App\\Outer::make" {
			sawOuterMake = true
		}
	}
	if !sawOuterMake {
		t.Fatalf("expected Outer::make to be indexed")
	}
	if countUsage(symbols, "App\\T") == 0 {
		t.Fatalf("expected query-emitted usage of App\\T; usages = %v", usageNames(symbols))
	}
}

// TestExp10NamespaceAndAliases pins the namespace and alias semantics the
// extractor relies on, including nested namespaces, multiple bracketed blocks,
// group uses and duplicate aliases.
func TestExp10NamespaceAndAliases(t *testing.T) {
	t.Run("nested namespace resolves locally", func(t *testing.T) {
		src := `<?php
namespace Outer {
    namespace Inner {
        class C {}
        function m(Local $x): void {}
    }
}
`
		info := ExtractNamespaceAndAliases([]byte(src))
		if info == nil {
			t.Fatalf("expected namespace info")
		}
		// Global namespace info is the first non-empty namespace, not the
		// concatenated enclosing namespace.
		if info.Namespace != "Outer" {
			t.Fatalf("Namespace = %q, want Outer", info.Namespace)
		}

		symbols := exp10ExtractSymbols(t, src)
		wantNames := map[string]SymbolKind{
			"Outer\\Inner\\C":     SymbolKindClass,
			"Outer\\Inner\\m":     SymbolKindFunction,
			"Outer\\Inner\\Local": SymbolKindUsage,
		}
		for name, kind := range wantNames {
			found := false
			for _, s := range symbols {
				if s.Name == name && s.Kind == kind {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing %s symbol %q; symbols = %+v", kind, name, symbols)
			}
		}
	})

	t.Run("bracketed blocks first non-empty namespace wins globally", func(t *testing.T) {
		src := `<?php
namespace {
    use G\X;
}
namespace First {
    use A\One;
    class C1 {}
}
namespace Second {
    use B\Two;
    class C2 {}
}
`
		info := ExtractNamespaceAndAliases([]byte(src))
		if info == nil {
			t.Fatalf("expected namespace info")
		}
		if info.Namespace != "First" {
			t.Fatalf("Namespace = %q, want First (first non-empty block)", info.Namespace)
		}
		wantAliases := map[string]string{
			"X":   "G\\X",
			"One": "A\\One",
			"Two": "B\\Two",
		}
		for alias, full := range wantAliases {
			if got := info.Aliases[alias]; got != full {
				t.Fatalf("alias %q = %q, want %q (aliases=%v)", alias, got, full, info.Aliases)
			}
		}

		symbols := exp10ExtractSymbols(t, src)
		// Each class resolves against its own enclosing block, not the global
		// NamespaceInfo namespace.
		for _, name := range []string{"First\\C1", "Second\\C2"} {
			found := false
			for _, s := range symbols {
				if s.Kind == SymbolKindClass && s.Name == name {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing class %q; symbols = %+v", name, symbols)
			}
		}
	})

	t.Run("group use aliases", func(t *testing.T) {
		src := `<?php
namespace App;
use Foo\{Bar, Baz as Qux};
use Foo\Sub\{A, B as C};
class K {
    public function m(Bar $b, Qux $q, A $a, C $c): void {}
}
`
		info := ExtractNamespaceAndAliases([]byte(src))
		wantAliases := map[string]string{
			"Bar": "Foo\\Bar",
			"Qux": "Foo\\Baz",
			"A":   "Foo\\Sub\\A",
			"C":   "Foo\\Sub\\B",
		}
		for alias, full := range wantAliases {
			if got := info.Aliases[alias]; got != full {
				t.Fatalf("alias %q = %q, want %q (aliases=%v)", alias, got, full, info.Aliases)
			}
		}

		symbols := exp10ExtractSymbols(t, src)
		for _, full := range wantAliases {
			if countUsage(symbols, full) == 0 {
				t.Fatalf("missing resolved usage %q; usages = %v", full, usageNames(symbols))
			}
		}
		for _, bare := range []string{"Bar", "Qux", "A", "C"} {
			if countUsage(symbols, bare) != 0 {
				t.Fatalf("short alias %q leaked as unresolved usage; usages = %v", bare, usageNames(symbols))
			}
		}
	})

	t.Run("later alias overwrites earlier", func(t *testing.T) {
		src := `<?php
namespace App;
use Foo\First as Dup;
use Foo\Second as Dup;
class C {
    public function m(Dup $x): Dup {}
}
`
		info := ExtractNamespaceAndAliases([]byte(src))
		if got := info.Aliases["Dup"]; got != "Foo\\Second" {
			t.Fatalf("Dup alias = %q, want Foo\\Second (last wins)", got)
		}

		symbols := exp10ExtractSymbols(t, src)
		// One usage comes from the first use clause itself, one from the second
		// use clause, and two from the method signature. The signature must use
		// the later binding.
		if got := countUsage(symbols, "Foo\\First"); got != 1 {
			t.Fatalf("Foo\\First usages = %d, want 1 (only the use clause); usages = %v", got, usageNames(symbols))
		}
		if got := countUsage(symbols, "Foo\\Second"); got != 3 {
			t.Fatalf("Foo\\Second usages = %d, want 3 (use clause + param + return); usages = %v", got, usageNames(symbols))
		}
		if got := countUsage(symbols, "Dup"); got != 0 {
			t.Fatalf("alias token leaked as usage %d times; usages = %v", got, usageNames(symbols))
		}
	})
}

// TestExp10PhpDocUsageWithCachedNamespaceInfo pins PHPDoc usage extraction
// against the document's cached NamespaceInfo: imported short names resolve
// through aliases, fully-qualified names are kept, and builtins are skipped.
// It also pins that extraction does not mutate the cached info.
func TestExp10PhpDocUsageWithCachedNamespaceInfo(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Pkg\Thing;
use Vendor\Other as O;
/**
 * @param Thing $a
 * @param O $b
 * @param \Full\Qualified $c
 * @param int $d
 * @return Thing
 */
function f($a, $b, $c, $d) {}
`

	doc := exp10Parse(t, src)
	infoBefore := buildNamespaceInfoFromDoc(doc)
	if infoBefore == nil {
		t.Fatalf("expected namespace info")
	}

	got := ExtractPhpDocUsageSymbols(doc)
	want := []string{
		"Vendor\\Pkg\\Thing",
		"Vendor\\Other",
		"Full\\Qualified",
		"Vendor\\Pkg\\Thing",
	}
	if names := usageNames(got); !reflect.DeepEqual(names, want) {
		t.Fatalf("phpdoc usage names = %v, want %v", names, want)
	}
	for _, name := range usageNames(got) {
		if name == "int" {
			t.Fatalf("builtin int must be skipped")
		}
	}

	// Repeated extraction on the same document is deterministic.
	if again := usageNames(ExtractPhpDocUsageSymbols(doc)); !reflect.DeepEqual(again, want) {
		t.Fatalf("second extraction = %v, want %v", again, want)
	}

	// The document caches one NamespaceInfo and extraction must not mutate it.
	infoAfter := buildNamespaceInfoFromDoc(doc)
	if infoAfter != infoBefore {
		t.Fatalf("namespace info was not reused from the document cache")
	}
	if infoAfter.Namespace != "App" {
		t.Fatalf("Namespace = %q, want App", infoAfter.Namespace)
	}
	wantAliases := map[string]string{
		"Thing": "Vendor\\Pkg\\Thing",
		"O":     "Vendor\\Other",
	}
	if !reflect.DeepEqual(infoAfter.Aliases, wantAliases) {
		t.Fatalf("aliases mutated by phpdoc extraction: %v, want %v", infoAfter.Aliases, wantAliases)
	}
}

// TestExp10CachedNamespaceInfoAfterExtractSymbols pins that symbol extraction
// populates the document namespace cache, that the cached value is correct and
// stable, and that it agrees with the standalone content scan.
func TestExp10CachedNamespaceInfoAfterExtractSymbols(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Pkg\Thing;
use Vendor\Other as O;
class C {}
`

	doc := exp10Parse(t, src)
	if _, err := ExtractSymbols(doc); err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	cached := CachedNamespaceInfo(doc)
	if cached == nil {
		t.Fatalf("CachedNamespaceInfo is nil after ExtractSymbols")
	}
	if cached.Namespace != "App" {
		t.Fatalf("Namespace = %q, want App", cached.Namespace)
	}
	wantAliases := map[string]string{
		"Thing": "Vendor\\Pkg\\Thing",
		"O":     "Vendor\\Other",
	}
	if !reflect.DeepEqual(cached.Aliases, wantAliases) {
		t.Fatalf("aliases = %v, want %v", cached.Aliases, wantAliases)
	}

	// Repeated calls return the same cached value without rescanning.
	for n := 0; n < 3; n++ {
		if again := CachedNamespaceInfo(doc); again != cached {
			t.Fatalf("call %d returned a different NamespaceInfo pointer", n)
		}
	}

	standalone := ExtractNamespaceAndAliases([]byte(src))
	if standalone == nil {
		t.Fatalf("ExtractNamespaceAndAliases returned nil")
	}
	if cached.Namespace != standalone.Namespace {
		t.Fatalf("cached Namespace = %q, standalone = %q", cached.Namespace, standalone.Namespace)
	}
	if !reflect.DeepEqual(cached.Aliases, standalone.Aliases) {
		t.Fatalf("cached aliases = %v, standalone = %v", cached.Aliases, standalone.Aliases)
	}
}

// exp10HitUsages projects the member-call usages that resolution rewrites to a
// concrete `Class::hit` binding.
func exp10HitUsages(symbols []Symbol) []string {
	out := make([]string, 0)
	for _, name := range usageNames(symbols) {
		if len(name) > len("::hit") && name[len(name)-len("::hit"):] == "::hit" {
			out = append(out, name)
		}
	}
	return out
}

// TestExp10ResolveUsageTypesWithNamespaceInfoContext pins that an explicitly
// supplied NamespaceInfo drives parameter/alias resolution instead of the
// document's own context, and that nil falls back to the document context.
func TestExp10ResolveUsageTypesWithNamespaceInfoContext(t *testing.T) {
	src := `<?php
namespace DocNs;
use DocNs\Target as Alias;
class Target { public function hit(): void {} }
class Caller {
    public function run(Alias $a): void { $a->hit(); }
}
`

	doc := exp10Parse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	if CachedNamespaceInfo(doc) == nil {
		t.Fatalf("document namespace info was not cached")
	}

	// Only the supplied-context target exists in the external lookup; the
	// document-context target is declared locally.
	lookup := &fakeLookup{methods: map[string]Type{
		"otherns\\target::hit": namedClassType("void"),
	}}

	nilInfo := exp10HitUsages(ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, nil))
	if !reflect.DeepEqual(nilInfo, []string{"DocNs\\Target::hit"}) {
		t.Fatalf("nil NamespaceInfo usages = %v, want [DocNs\\Target::hit]", nilInfo)
	}

	supplied := &NamespaceInfo{
		Namespace: "OtherNs",
		Aliases:   map[string]string{"Alias": "OtherNs\\Target"},
	}
	suppliedInfo := exp10HitUsages(ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, supplied))
	if !reflect.DeepEqual(suppliedInfo, []string{"OtherNs\\Target::hit"}) {
		t.Fatalf("supplied NamespaceInfo usages = %v, want [OtherNs\\Target::hit]", suppliedInfo)
	}
	for _, name := range suppliedInfo {
		if name == "DocNs\\Target::hit" {
			t.Fatalf("stale document-context binding %q was applied", name)
		}
	}

	// The supplied info is treated as read-only.
	if supplied.Namespace != "OtherNs" || !reflect.DeepEqual(supplied.Aliases, map[string]string{"Alias": "OtherNs\\Target"}) {
		t.Fatalf("supplied NamespaceInfo was mutated: %+v", supplied)
	}
}
