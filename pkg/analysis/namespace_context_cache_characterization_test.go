package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// NamespaceContextCache characterization tests pin the observable behavior of
// per-document namespace/import contexts before they are cached and derived
// from the extraction query controls. They intentionally assert only exported
// context/NamespaceInfo data and public consumer results, and compare sorted
// projections so map iteration order never affects the contract.

const namespaceContextCachePath = "namespace_context_cache.php"

func namespaceContextCacheParse(t *testing.T, src string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), namespaceContextCachePath)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", namespaceContextCachePath, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%q) returned nil document or tree", namespaceContextCachePath)
	}
	t.Cleanup(func() { doc.Tree.Close() })
	return doc
}

func namespaceContextCacheEntries(pairs ...string) []string {
	if len(pairs) == 0 {
		return nil
	}
	out := append([]string(nil), pairs...)
	sort.Strings(out)
	return out
}

func namespaceContextCacheMapEntries(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for key, value := range m {
		out = append(out, key+"="+value)
	}
	sort.Strings(out)
	return out
}

type namespaceContextCacheContext struct {
	Start           int
	End             int
	Namespace       string
	Aliases         []string
	ClassAliases    []string
	FunctionAliases []string
	ConstAliases    []string
}

func namespaceContextCacheSnapshots(t *testing.T, contexts []phpDocNamespaceContext) []namespaceContextCacheContext {
	t.Helper()
	out := make([]namespaceContextCacheContext, 0, len(contexts))
	for i, ctx := range contexts {
		if ctx.Info == nil {
			t.Fatalf("context[%d] [%d,%d) has nil NamespaceInfo", i, ctx.Start, ctx.End)
		}
		out = append(out, namespaceContextCacheContext{
			Start:           ctx.Start,
			End:             ctx.End,
			Namespace:       ctx.Info.Namespace,
			Aliases:         namespaceContextCacheMapEntries(ctx.Info.Aliases),
			ClassAliases:    namespaceContextCacheMapEntries(ctx.Info.ClassAliases),
			FunctionAliases: namespaceContextCacheMapEntries(ctx.Info.FunctionAliases),
			ConstAliases:    namespaceContextCacheMapEntries(ctx.Info.ConstAliases),
		})
	}
	return out
}

type namespaceContextCacheFixture struct {
	name string
	src  string
	want []namespaceContextCacheContext
}

func namespaceContextCacheFixtures() []namespaceContextCacheFixture {
	return []namespaceContextCacheFixture{
		{
			name: "semicolon namespaces with mixed imports and duplicate aliases",
			src: `<?php
namespace Alpha;
use Vendor\ClassOne;
use Vendor\ClassTwo as C2;
use function Vendor\fnOne;
use function Vendor\fnTwo as f2;
use const Vendor\CONST_ONE;
use const Vendor\CONST_TWO as K2;
use Vendor\First as Dup;
use Vendor\Second as Dup;
use \Lead\Thing;
use Prefix\{GroupA, function groupFn as gf, const GROUP_C as GC, GroupB as GB};
class One {}
namespace Beta;
use Vendor\BetaThing as Shared;
use function Vendor\BetaFn as f2;
class Two {}
`,
			want: []namespaceContextCacheContext{
				{Start: 0, End: 449},
				{
					Start:     6,
					End:       354,
					Namespace: "Alpha",
					Aliases: namespaceContextCacheEntries(
						`C2=Vendor\ClassTwo`,
						`CONST_ONE=Vendor\CONST_ONE`,
						`ClassOne=Vendor\ClassOne`,
						`Dup=Vendor\Second`,
						`GB=Prefix\GroupB`,
						`GC=Prefix\GROUP_C`,
						`GroupA=Prefix\GroupA`,
						`K2=Vendor\CONST_TWO`,
						`Thing=Lead\Thing`,
						`f2=Vendor\fnTwo`,
						`fnOne=Vendor\fnOne`,
						`gf=Prefix\groupFn`,
					),
					ClassAliases: namespaceContextCacheEntries(
						`C2=Vendor\ClassTwo`,
						`ClassOne=Vendor\ClassOne`,
						`Dup=Vendor\Second`,
						`GB=Prefix\GroupB`,
						`GroupA=Prefix\GroupA`,
						`Thing=Lead\Thing`,
					),
					FunctionAliases: namespaceContextCacheEntries(
						`f2=Vendor\fnTwo`,
						`fnOne=Vendor\fnOne`,
						`gf=Prefix\groupFn`,
					),
					ConstAliases: namespaceContextCacheEntries(
						`CONST_ONE=Vendor\CONST_ONE`,
						`GC=Prefix\GROUP_C`,
						`K2=Vendor\CONST_TWO`,
					),
				},
				{
					Start:     354,
					End:       449,
					Namespace: "Beta",
					Aliases: namespaceContextCacheEntries(
						`Shared=Vendor\BetaThing`,
						`f2=Vendor\BetaFn`,
					),
					ClassAliases: namespaceContextCacheEntries(
						`Shared=Vendor\BetaThing`,
					),
					FunctionAliases: namespaceContextCacheEntries(
						`f2=Vendor\BetaFn`,
					),
				},
			},
		},
		{
			name: "braced sibling nested and unnamed global namespaces",
			src: `<?php
namespace {
    use Global\Thing as Shared;
    class GlobalClass {}
}
namespace Outer {
    use Vendor\OuterThing as Shared;
    class OuterClass {}
    namespace Inner {
        use Vendor\InnerThing as Shared;
        class InnerClass {}
    }
    class AfterInner {}
}
namespace Sibling {
    use Vendor\SiblingThing as Shared;
    class SiblingClass {}
}
`,
			want: []namespaceContextCacheContext{
				{Start: 0, End: 366},
				{
					Start:        6,
					End:          76,
					Aliases:      namespaceContextCacheEntries(`Shared=Global\Thing`),
					ClassAliases: namespaceContextCacheEntries(`Shared=Global\Thing`),
				},
				{
					Start:        77,
					End:          278,
					Namespace:    "Outer",
					Aliases:      namespaceContextCacheEntries(`Shared=Vendor\OuterThing`),
					ClassAliases: namespaceContextCacheEntries(`Shared=Vendor\OuterThing`),
				},
				{
					Start:        160,
					End:          252,
					Namespace:    `Outer\Inner`,
					Aliases:      namespaceContextCacheEntries(`Shared=Vendor\InnerThing`),
					ClassAliases: namespaceContextCacheEntries(`Shared=Vendor\InnerThing`),
				},
				{
					Start:        279,
					End:          365,
					Namespace:    "Sibling",
					Aliases:      namespaceContextCacheEntries(`Shared=Vendor\SiblingThing`),
					ClassAliases: namespaceContextCacheEntries(`Shared=Vendor\SiblingThing`),
				},
			},
		},
		{
			name: "no namespace declarations uses global context only",
			src: `<?php
use Vendor\NoNsThing;
use function Vendor\noNsFn as nf;
use const Vendor\NO_NS_CONST as NC;
class Standalone {}
`,
			want: []namespaceContextCacheContext{
				{
					Start: 0,
					End:   118,
					Aliases: namespaceContextCacheEntries(
						`NC=Vendor\NO_NS_CONST`,
						`NoNsThing=Vendor\NoNsThing`,
						`nf=Vendor\noNsFn`,
					),
					ClassAliases: namespaceContextCacheEntries(
						`NoNsThing=Vendor\NoNsThing`,
					),
					FunctionAliases: namespaceContextCacheEntries(
						`nf=Vendor\noNsFn`,
					),
					ConstAliases: namespaceContextCacheEntries(
						`NC=Vendor\NO_NS_CONST`,
					),
				},
			},
		},
		{
			name: "leading backslash class function const and group imports",
			src: `<?php
namespace App;
use \Lead\Thing;
use \Lead\{GroupA, function groupFn, const GROUP_C, GroupB as GB};
`,
			want: []namespaceContextCacheContext{
				{Start: 0, End: 105},
				{
					Start:     6,
					End:       105,
					Namespace: "App",
					Aliases: namespaceContextCacheEntries(
						`GB=Lead\GroupB`,
						`GROUP_C=Lead\GROUP_C`,
						`GroupA=Lead\GroupA`,
						`Thing=Lead\Thing`,
						`groupFn=Lead\groupFn`,
					),
					ClassAliases: namespaceContextCacheEntries(
						`GB=Lead\GroupB`,
						`GroupA=Lead\GroupA`,
						`Thing=Lead\Thing`,
					),
					FunctionAliases: namespaceContextCacheEntries(
						`groupFn=Lead\groupFn`,
					),
					ConstAliases: namespaceContextCacheEntries(
						`GROUP_C=Lead\GROUP_C`,
					),
				},
			},
		},
		{
			name: "malformed trailing backslash use before next namespace",
			src: `<?php
namespace A;
use Foo\;
namespace B;
use Vendor\Thing as T;
class C {}
`,
			want: []namespaceContextCacheContext{
				{Start: 0, End: 76},
				{Start: 6, End: 29, Namespace: "A"},
				{
					Start:        29,
					End:          76,
					Namespace:    "B",
					Aliases:      namespaceContextCacheEntries(`T=Vendor\Thing`),
					ClassAliases: namespaceContextCacheEntries(`T=Vendor\Thing`),
				},
			},
		},
		{
			name: "malformed use before broken namespace declaration",
			src: `<?php
use Vendor\Before as B;
namespace Broken\;
use Vendor\After as T;
class C {}
`,
			want: []namespaceContextCacheContext{
				{
					Start:        0,
					End:          83,
					Aliases:      namespaceContextCacheEntries(`B=Vendor\Before`),
					ClassAliases: namespaceContextCacheEntries(`B=Vendor\Before`),
				},
				{
					Start:        30,
					End:          83,
					Namespace:    "Broken",
					Aliases:      namespaceContextCacheEntries(`T=Vendor\After`),
					ClassAliases: namespaceContextCacheEntries(`T=Vendor\After`),
				},
			},
		},
	}
}

func TestNamespaceContextCacheDirectContextsFromDoc(t *testing.T) {
	for _, fixture := range namespaceContextCacheFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			doc := namespaceContextCacheParse(t, fixture.src)
			got := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(doc))
			if !reflect.DeepEqual(got, fixture.want) {
				t.Fatalf("contexts mismatch\n got: %#v\nwant: %#v", got, fixture.want)
			}
		})
	}
}

func TestNamespaceContextCacheFallbackAndPostExtractionEquivalence(t *testing.T) {
	for _, fixture := range namespaceContextCacheFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			// Fresh document: contexts computed before ExtractSymbols must match
			// the direct characterization and remain stable when repeated.
			beforeDoc := namespaceContextCacheParse(t, fixture.src)
			beforeFirst := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(beforeDoc))
			beforeSecond := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(beforeDoc))
			if !reflect.DeepEqual(beforeFirst, fixture.want) {
				t.Fatalf("pre-extraction contexts mismatch\n got: %#v\nwant: %#v", beforeFirst, fixture.want)
			}
			if !reflect.DeepEqual(beforeSecond, beforeFirst) {
				t.Fatalf("repeated pre-extraction contexts changed\n first: %#v\nsecond: %#v", beforeFirst, beforeSecond)
			}

			// Separate document: ExtractSymbols populates the document's
			// query-derived namespace controls; contexts must stay identical.
			afterDoc := namespaceContextCacheParse(t, fixture.src)
			if _, err := ExtractSymbols(afterDoc); err != nil {
				t.Fatalf("ExtractSymbols error: %v", err)
			}
			afterFirst := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(afterDoc))
			afterSecond := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(afterDoc))
			if !reflect.DeepEqual(afterFirst, fixture.want) {
				t.Fatalf("post-extraction contexts mismatch\n got: %#v\nwant: %#v", afterFirst, fixture.want)
			}
			if !reflect.DeepEqual(afterSecond, afterFirst) {
				t.Fatalf("repeated post-extraction contexts changed\n first: %#v\nsecond: %#v", afterFirst, afterSecond)
			}
			if !reflect.DeepEqual(afterFirst, beforeFirst) {
				t.Fatalf("post-extraction contexts differ from pre-extraction\n pre:  %#v\npost: %#v", beforeFirst, afterFirst)
			}

			// Transitioning one document from fallback to extracted controls must
			// not alter the context slice on either side of ExtractSymbols.
			transitionDoc := namespaceContextCacheParse(t, fixture.src)
			preExtract := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(transitionDoc))
			if _, err := ExtractSymbols(transitionDoc); err != nil {
				t.Fatalf("transition ExtractSymbols error: %v", err)
			}
			postExtract := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(transitionDoc))
			if !reflect.DeepEqual(preExtract, fixture.want) || !reflect.DeepEqual(postExtract, fixture.want) {
				t.Fatalf("transition contexts mismatch\n pre:  %#v\npost: %#v\nwant: %#v", preExtract, postExtract, fixture.want)
			}
		})
	}
}

func TestNamespaceContextCacheDegenerateDocuments(t *testing.T) {
	t.Run("nil document", func(t *testing.T) {
		want := []namespaceContextCacheContext{{Start: 0, End: 0}}
		first := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(nil))
		second := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(nil))
		if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(second, want) {
			t.Fatalf("nil document contexts = %#v / %#v, want %#v", first, second, want)
		}
	})

	noTreeCases := []struct {
		name    string
		content string
		wantEnd int
	}{
		{name: "nil tree empty content", content: "", wantEnd: 0},
		{name: "nil tree non-empty content", content: "<?php\nnamespace N;", wantEnd: 18},
	}
	for _, tc := range noTreeCases {
		t.Run(tc.name, func(t *testing.T) {
			doc := &Document{Content: []byte(tc.content)}
			want := []namespaceContextCacheContext{{Start: 0, End: tc.wantEnd}}
			first := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(doc))
			second := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(doc))
			if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(second, want) {
				t.Fatalf("nil-tree contexts = %#v / %#v, want %#v", first, second, want)
			}
		})
	}

	t.Run("parsed empty content", func(t *testing.T) {
		doc, err := Parse(context.Background(), []byte{}, namespaceContextCachePath)
		if err != nil {
			t.Fatalf("Parse(empty) error: %v", err)
		}
		if doc == nil || doc.Tree == nil {
			t.Fatalf("Parse(empty) returned nil document or tree")
		}
		t.Cleanup(func() { doc.Tree.Close() })
		want := []namespaceContextCacheContext{{Start: 0, End: 0}}
		first := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(doc))
		second := namespaceContextCacheSnapshots(t, phpDocNamespaceContextsFromDoc(doc))
		if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(second, want) {
			t.Fatalf("parsed empty contexts = %#v / %#v, want %#v", first, second, want)
		}
	})
}

type namespaceContextCacheUsageRow struct {
	Name       string
	Start      uint32
	End        uint32
	Candidates []string
}

func namespaceContextCacheProjectUsages(symbols []Symbol, includeCandidates bool) []namespaceContextCacheUsageRow {
	rows := make([]namespaceContextCacheUsageRow, 0)
	for _, symbol := range symbols {
		if symbol.Kind != SymbolKindUsage {
			continue
		}
		row := namespaceContextCacheUsageRow{
			Name:  symbol.Name,
			Start: symbol.Range.StartByte,
			End:   symbol.Range.EndByte,
		}
		if includeCandidates && len(symbol.FunctionCandidates) > 0 {
			row.Candidates = append([]string(nil), symbol.FunctionCandidates...)
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Start != rows[j].Start {
			return rows[i].Start < rows[j].Start
		}
		if rows[i].End != rows[j].End {
			return rows[i].End < rows[j].End
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return strings.Join(rows[i].Candidates, "\x00") < strings.Join(rows[j].Candidates, "\x00")
	})
	if len(rows) == 0 {
		return nil
	}
	return rows
}

func namespaceContextCacheSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

type namespaceContextCacheConsumerFixture struct {
	name               string
	src                string
	wantPhpDoc         []namespaceContextCacheUsageRow
	wantDependencies   []string
	wantResolvedUsages []namespaceContextCacheUsageRow
}

func namespaceContextCacheConsumerFixtures() []namespaceContextCacheConsumerFixture {
	return []namespaceContextCacheConsumerFixture{
		{
			name: "semicolon sibling namespaces isolate imports",
			src: `<?php
namespace Alpha;
use Vendor\One\ClassA as Shared;
use function Vendor\One\helper;
use Vendor\One\DocA as DocOne;
/**
 * @param DocOne $a
 * @see helper()
 */
class A {
    public function go(Shared $x): void {
        helper();
        localA();
    }
}
namespace Beta;
use Vendor\Two\ClassB as Shared;
use function Vendor\Two\helper;
use Vendor\Two\DocB as DocTwo;
/**
 * @param DocTwo $b
 * @see helper()
 */
class B {
    public function go(Shared $x): void {
        helper();
        localB();
    }
}
`,
			wantPhpDoc: []namespaceContextCacheUsageRow{
				{Name: `Vendor\One\DocA`, Start: 133, End: 139},
				{Name: `Vendor\One\helper`, Start: 151, End: 157, Candidates: []string{`Vendor\One\helper`}},
				{Name: `Vendor\Two\DocB`, Start: 386, End: 392},
				{Name: `Vendor\Two\helper`, Start: 404, End: 410, Candidates: []string{`Vendor\Two\helper`}},
			},
			wantDependencies: []string{
				`Alpha\localA`,
				`Beta\localB`,
				`Vendor\One\ClassA`,
				`Vendor\One\DocA`,
				`Vendor\One\helper`,
				`Vendor\Two\ClassB`,
				`Vendor\Two\DocB`,
				`Vendor\Two\helper`,
				`localA`,
				`localB`,
			},
			wantResolvedUsages: []namespaceContextCacheUsageRow{
				{Name: `Vendor\One\ClassA`, Start: 27, End: 44},
				{Name: `Vendor\One\helper`, Start: 69, End: 86},
				{Name: `Vendor\One\DocA`, Start: 92, End: 107},
				{Name: `Vendor\One\ClassA`, Start: 197, End: 203},
				{Name: `Vendor\One\helper`, Start: 224, End: 230},
				{Name: `Alpha\localA`, Start: 242, End: 248},
				{Name: `Vendor\Two\ClassB`, Start: 280, End: 297},
				{Name: `Vendor\Two\helper`, Start: 322, End: 339},
				{Name: `Vendor\Two\DocB`, Start: 345, End: 360},
				{Name: `Vendor\Two\ClassB`, Start: 450, End: 456},
				{Name: `Vendor\Two\helper`, Start: 477, End: 483},
				{Name: `Beta\localB`, Start: 495, End: 501},
			},
		},
		{
			name: "braced nested and unnamed global namespaces isolate imports",
			src: `<?php
namespace {
    use Vendor\Global\Thing as Shared;
    use function Vendor\Global\helper;
    /**
     * @see helper()
     */
    class GlobalClass {
        public function go(Shared $x): void { helper(); }
    }
}
namespace Outer {
    use Vendor\Outer\Thing as Shared;
    use function Vendor\Outer\helper;
    /**
     * @see helper()
     */
    class OuterClass {
        public function go(Shared $x): void { helper(); }
    }
    namespace Inner {
        use Vendor\Inner\Thing as Shared;
        use function Vendor\Inner\helper;
        /**
         * @see helper()
         */
        class InnerClass {
            public function go(Shared $x): void { helper(); }
        }
    }
    class AfterInner {
        public function go(Shared $x): void { helper(); }
    }
}
namespace Sibling {
    use Vendor\Sibling\Thing as Shared;
    use function Vendor\Sibling\helper;
    /**
     * @see helper()
     */
    class SiblingClass {
        public function go(Shared $x): void { helper(); }
    }
}
`,
			wantPhpDoc: []namespaceContextCacheUsageRow{
				{Name: `Vendor\Global\helper`, Start: 116, End: 122, Candidates: []string{`Vendor\Global\helper`}},
				{Name: `Vendor\Outer\helper`, Start: 337, End: 343, Candidates: []string{`Vendor\Outer\helper`}},
				{Name: `Vendor\Inner\helper`, Start: 575, End: 581, Candidates: []string{`Vendor\Inner\helper`}},
				{Name: `Vendor\Sibling\helper`, Start: 910, End: 916, Candidates: []string{`Vendor\Sibling\helper`}},
			},
			wantDependencies: []string{
				`Vendor\Global\Thing`,
				`Vendor\Global\helper`,
				`Vendor\Inner\Thing`,
				`Vendor\Inner\helper`,
				`Vendor\Outer\Thing`,
				`Vendor\Outer\helper`,
				`Vendor\Sibling\Thing`,
				`Vendor\Sibling\helper`,
			},
			wantResolvedUsages: []namespaceContextCacheUsageRow{
				{Name: `Vendor\Global\Thing`, Start: 26, End: 45},
				{Name: `Vendor\Global\helper`, Start: 74, End: 94},
				{Name: `Vendor\Global\Thing`, Start: 184, End: 190},
				{Name: `Vendor\Global\helper`, Start: 203, End: 209},
				{Name: `Vendor\Outer\Thing`, Start: 249, End: 267},
				{Name: `Vendor\Outer\helper`, Start: 296, End: 315},
				{Name: `Vendor\Outer\Thing`, Start: 404, End: 410},
				{Name: `Vendor\Outer\helper`, Start: 423, End: 429},
				{Name: `Vendor\Inner\Thing`, Start: 475, End: 493},
				{Name: `Vendor\Inner\helper`, Start: 526, End: 545},
				{Name: `Vendor\Inner\Thing`, Start: 654, End: 660},
				{Name: `Vendor\Inner\helper`, Start: 673, End: 679},
				{Name: `Vendor\Outer\Thing`, Start: 751, End: 757},
				{Name: `Vendor\Outer\helper`, Start: 770, End: 776},
				{Name: `Vendor\Sibling\Thing`, Start: 818, End: 838},
				{Name: `Vendor\Sibling\helper`, Start: 867, End: 888},
				{Name: `Vendor\Sibling\Thing`, Start: 979, End: 985},
				{Name: `Vendor\Sibling\helper`, Start: 998, End: 1004},
			},
		},
		{
			name: "malformed use before namespace ordering keeps scope boundaries",
			src: `<?php
use Vendor\Before as B;
use function Vendor\Before\helper;
namespace Broken\;
use Vendor\After as T;
use function Vendor\After\helper;
/**
 * @param T $t
 * @see helper()
 */
class C {
    public function m(B $b, T $t): void {
        helper();
    }
}
`,
			wantPhpDoc: []namespaceContextCacheUsageRow{
				{Name: `Vendor\After`, Start: 155, End: 156},
				{Name: `Vendor\After\helper`, Start: 168, End: 174, Candidates: []string{`Vendor\After\helper`}},
			},
			wantDependencies: []string{
				`Broken\B`,
				`Vendor\After`,
				`Vendor\After\helper`,
			},
			wantResolvedUsages: []namespaceContextCacheUsageRow{
				{Name: `Vendor\Before`, Start: 10, End: 23},
				{Name: `Vendor\Before\helper`, Start: 43, End: 63},
				{Name: `Vendor\After`, Start: 88, End: 100},
				{Name: `Vendor\After\helper`, Start: 120, End: 139},
				{Name: `Broken\B`, Start: 213, End: 214},
				{Name: `Vendor\After`, Start: 219, End: 220},
				{Name: `Vendor\After\helper`, Start: 241, End: 247},
			},
		},
	}
}

func namespaceContextCacheLookup() *fakeLookup {
	return &fakeLookup{funcs: map[string]Type{
		`vendor\one\helper`:     {},
		`vendor\two\helper`:     {},
		`vendor\global\helper`:  {},
		`vendor\outer\helper`:   {},
		`vendor\inner\helper`:   {},
		`vendor\sibling\helper`: {},
		`vendor\before\helper`:  {},
		`vendor\after\helper`:   {},
		`alpha\locala`:          {},
		`beta\localb`:           {},
		`broken\helper`:         {},
	}}
}

func namespaceContextCacheSymbols(t *testing.T, src string) []Symbol {
	t.Helper()
	doc := namespaceContextCacheParse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols error: %v", err)
	}
	return symbols
}

func TestNamespaceContextCacheConsumersBeforeAndAfterExtraction(t *testing.T) {
	for _, fixture := range namespaceContextCacheConsumerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			// ExtractPhpDocUsageSymbols: fresh fallback vs post-ExtractSymbols.
			freshPhpDocDoc := namespaceContextCacheParse(t, fixture.src)
			freshPhpDoc := namespaceContextCacheProjectUsages(ExtractPhpDocUsageSymbols(freshPhpDocDoc), true)
			afterPhpDocDoc := namespaceContextCacheParse(t, fixture.src)
			if _, err := ExtractSymbols(afterPhpDocDoc); err != nil {
				t.Fatalf("ExtractSymbols before PHPDoc usage extraction error: %v", err)
			}
			afterPhpDoc := namespaceContextCacheProjectUsages(ExtractPhpDocUsageSymbols(afterPhpDocDoc), true)
			if !reflect.DeepEqual(freshPhpDoc, fixture.wantPhpDoc) {
				t.Fatalf("fresh PHPDoc usages mismatch\n got: %#v\nwant: %#v", freshPhpDoc, fixture.wantPhpDoc)
			}
			if !reflect.DeepEqual(afterPhpDoc, fixture.wantPhpDoc) {
				t.Fatalf("post-extraction PHPDoc usages mismatch\n got: %#v\nwant: %#v", afterPhpDoc, fixture.wantPhpDoc)
			}
			if !reflect.DeepEqual(freshPhpDoc, afterPhpDoc) {
				t.Fatalf("PHPDoc usages differ before/after extraction\n fresh: %#v\n after: %#v", freshPhpDoc, afterPhpDoc)
			}

			// CollectTypeDependencies: fresh fallback vs post-ExtractSymbols.
			freshDepsDoc := namespaceContextCacheParse(t, fixture.src)
			freshSymbols := namespaceContextCacheSymbols(t, fixture.src)
			freshDeps := namespaceContextCacheSortedStrings(CollectTypeDependencies(freshDepsDoc, freshSymbols))
			afterDepsDoc := namespaceContextCacheParse(t, fixture.src)
			afterDepsSymbols, err := ExtractSymbols(afterDepsDoc)
			if err != nil {
				t.Fatalf("ExtractSymbols before dependency collection error: %v", err)
			}
			afterDeps := namespaceContextCacheSortedStrings(CollectTypeDependencies(afterDepsDoc, afterDepsSymbols))
			if !reflect.DeepEqual(freshDeps, fixture.wantDependencies) {
				t.Fatalf("fresh dependencies mismatch\n got: %#v\nwant: %#v", freshDeps, fixture.wantDependencies)
			}
			if !reflect.DeepEqual(afterDeps, fixture.wantDependencies) {
				t.Fatalf("post-extraction dependencies mismatch\n got: %#v\nwant: %#v", afterDeps, fixture.wantDependencies)
			}
			if !reflect.DeepEqual(freshDeps, afterDeps) {
				t.Fatalf("dependencies differ before/after extraction\n fresh: %#v\n after: %#v", freshDeps, afterDeps)
			}

			// ResolveFunctionCallUsages: fresh fallback vs post-ExtractSymbols.
			freshResolveDoc := namespaceContextCacheParse(t, fixture.src)
			freshResolveSymbols := namespaceContextCacheSymbols(t, fixture.src)
			freshResolved := namespaceContextCacheProjectUsages(
				ResolveFunctionCallUsages(freshResolveDoc, freshResolveSymbols, namespaceContextCacheLookup(), nil),
				false,
			)
			afterResolveDoc := namespaceContextCacheParse(t, fixture.src)
			afterResolveSymbols, err := ExtractSymbols(afterResolveDoc)
			if err != nil {
				t.Fatalf("ExtractSymbols before function-call resolution error: %v", err)
			}
			afterResolved := namespaceContextCacheProjectUsages(
				ResolveFunctionCallUsages(
					afterResolveDoc,
					afterResolveSymbols,
					namespaceContextCacheLookup(),
					CachedNamespaceInfo(afterResolveDoc),
				),
				false,
			)
			if !reflect.DeepEqual(freshResolved, fixture.wantResolvedUsages) {
				t.Fatalf("fresh resolved usages mismatch\n got: %#v\nwant: %#v", freshResolved, fixture.wantResolvedUsages)
			}
			if !reflect.DeepEqual(afterResolved, fixture.wantResolvedUsages) {
				t.Fatalf("post-extraction resolved usages mismatch\n got: %#v\nwant: %#v", afterResolved, fixture.wantResolvedUsages)
			}
			if !reflect.DeepEqual(freshResolved, afterResolved) {
				t.Fatalf("resolved usages differ before/after extraction\n fresh: %#v\n after: %#v", freshResolved, afterResolved)
			}
		})
	}
}
