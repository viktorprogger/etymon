package analysis

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// This file contains black-box regression contracts for namespace/import and
// qualified-name resolution. It intentionally asserts observable extraction
// results (declaration names, parent/interface relations, usage names, alias
// tables and exact usage spans) rather than private helper behavior.

func oracleParseDoc(t *testing.T, src string, requireClean bool) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "oracle_namespace_resolution.php")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse returned nil document/tree")
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})
	if requireClean {
		root := doc.Tree.RootNode()
		if root == nil {
			t.Fatalf("document root is nil")
		}
		if root.HasError() {
			t.Fatalf("fixture unexpectedly produced a parse tree with errors")
		}
	}
	return doc
}

func oracleExtract(t *testing.T, src string, requireClean bool) (*Document, []Symbol) {
	t.Helper()
	doc := oracleParseDoc(t, src, requireClean)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols failed: %v", err)
	}
	return doc, symbols
}

func oracleUsages(symbols []Symbol) []Symbol {
	out := make([]Symbol, 0, len(symbols))
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			out = append(out, s)
		}
	}
	return out
}

func oracleSymbolNames(symbols []Symbol, kind SymbolKind) []string {
	var names []string
	for _, s := range symbols {
		if s.Kind == kind {
			names = append(names, s.Name)
		}
	}
	sort.Strings(names)
	return names
}

func oracleRequireSymbol(t *testing.T, symbols []Symbol, kind SymbolKind, name, parent string) Symbol {
	t.Helper()
	for _, s := range symbols {
		if s.Kind != kind || s.Name != name {
			continue
		}
		if parent != "" && s.ParentName != parent {
			t.Errorf("%s %q ParentName = %q, want %q", kind, name, s.ParentName, parent)
		}
		return s
	}
	t.Errorf("missing %s symbol %q; %s symbols = %v", kind, name, kind, oracleSymbolNames(symbols, kind))
	return Symbol{}
}

func oracleSpanInStatement(t *testing.T, src, statement, token string) (int, int) {
	t.Helper()
	if count := strings.Count(src, statement); count != 1 {
		t.Fatalf("statement %q must occur exactly once in fixture, found %d", statement, count)
	}
	if count := strings.Count(statement, token); count != 1 {
		t.Fatalf("token %q must occur exactly once in statement %q, found %d", token, statement, count)
	}
	statementStart := strings.Index(src, statement)
	tokenOffset := strings.Index(statement, token)
	start := statementStart + tokenOffset
	end := start + len(token)
	if got := src[start:end]; got != token {
		t.Fatalf("resolved span %q, want token %q", got, token)
	}
	return start, end
}

func oracleSpanInContext(t *testing.T, src, prefix, token, suffix string) (int, int) {
	t.Helper()
	needle := prefix + token + suffix
	if count := strings.Count(src, needle); count != 1 {
		t.Fatalf("context %q must occur exactly once in fixture, found %d", needle, count)
	}
	start := strings.Index(src, needle) + len(prefix)
	end := start + len(token)
	if got := src[start:end]; got != token {
		t.Fatalf("resolved span %q, want token %q", got, token)
	}
	return start, end
}

func oracleAssertUsageAtRange(t *testing.T, doc *Document, symbols []Symbol, start, end int, wantName string) {
	t.Helper()
	var matches []Symbol
	for _, s := range oracleUsages(symbols) {
		if int(s.Range.StartByte) == start && int(s.Range.EndByte) == end {
			matches = append(matches, s)
		}
	}
	tokenText := string(doc.Content[start:end])
	if len(matches) == 0 {
		t.Errorf("missing usage for %q at [%d,%d); usages = %v", tokenText, start, end, oracleUsageSummary(doc, symbols))
		return
	}
	if len(matches) != 1 {
		t.Errorf("expected exactly 1 usage for %q at [%d,%d), got %d: %v", tokenText, start, end, len(matches), oracleUsageSummary(doc, symbols))
		return
	}
	if matches[0].Name != wantName {
		t.Errorf("usage %q at [%d,%d) resolved to %q, want %q", tokenText, start, end, matches[0].Name, wantName)
	}
}

func oracleAssertUsageAt(t *testing.T, doc *Document, symbols []Symbol, statement, token, wantName string) {
	t.Helper()
	start, end := oracleSpanInStatement(t, string(doc.Content), statement, token)
	oracleAssertUsageAtRange(t, doc, symbols, start, end, wantName)
}

func oracleUsageSummary(doc *Document, symbols []Symbol) []string {
	var out []string
	for _, s := range oracleUsages(symbols) {
		start := int(s.Range.StartByte)
		end := int(s.Range.EndByte)
		text := ""
		if start >= 0 && end <= len(doc.Content) && start <= end {
			text = string(doc.Content[start:end])
		}
		out = append(out, fmt.Sprintf("[%d,%d)%q=%q", start, end, text, s.Name))
	}
	return out
}

type oracleUsageRow struct {
	start int
	end   int
	name  string
}

func oracleExpectedRow(t *testing.T, src, statement, token, name string) oracleUsageRow {
	t.Helper()
	start, end := oracleSpanInStatement(t, src, statement, token)
	return oracleUsageRow{start: start, end: end, name: name}
}

func oracleRowsToStrings(src string, rows []oracleUsageRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, fmt.Sprintf("[%d,%d)%q=%q", row.start, row.end, src[row.start:row.end], row.name))
	}
	sort.Strings(out)
	return out
}

func oracleAssertImportSiteRows(t *testing.T, src string, doc *Document, symbols []Symbol, beforeMarker string, want []oracleUsageRow) {
	t.Helper()
	limit := strings.Index(src, beforeMarker)
	if limit < 0 {
		t.Fatalf("marker %q not found in fixture", beforeMarker)
	}
	var got []oracleUsageRow
	for _, s := range oracleUsages(symbols) {
		start := int(s.Range.StartByte)
		end := int(s.Range.EndByte)
		if start < limit {
			got = append(got, oracleUsageRow{start: start, end: end, name: s.Name})
		}
	}
	sort.Slice(got, func(i, j int) bool {
		if got[i].start != got[j].start {
			return got[i].start < got[j].start
		}
		if got[i].end != got[j].end {
			return got[i].end < got[j].end
		}
		return got[i].name < got[j].name
	})
	sort.Slice(want, func(i, j int) bool {
		if want[i].start != want[j].start {
			return want[i].start < want[j].start
		}
		if want[i].end != want[j].end {
			return want[i].end < want[j].end
		}
		return want[i].name < want[j].name
	})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("import-site usage rows mismatch\n got: %v\nwant: %v", oracleRowsToStrings(src, got), oracleRowsToStrings(src, want))
	}
}

func oracleRequireAlias(t *testing.T, label string, table map[string]string, key, want string) {
	t.Helper()
	got, ok := table[key]
	if !ok {
		t.Errorf("%s missing alias %q (want %q); table = %v", label, key, want, table)
		return
	}
	if got != want {
		t.Errorf("%s alias %q = %q, want %q", label, key, got, want)
	}
}

func oracleSortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// TestOracleBracedNamespacesIsolateAliasesAndMembers pins that sibling braced
// namespaces resolve usages and member owners against their own namespace and
// alias table, without leaking aliases between blocks.
func TestOracleBracedNamespacesIsolateAliasesAndMembers(t *testing.T) {
	src := `<?php
namespace A {
    use Vendor\Alpha\Thing as Shared;
    class C {
        public $p;
        public function m(Shared $fromA): void {}
    }
}
namespace B {
    use Vendor\Beta\Thing as Shared;
    class D {
        public $p;
        public function m(Shared $fromB, Local $local): void {}
    }
}
`
	doc, symbols := oracleExtract(t, src, true)

	oracleRequireSymbol(t, symbols, SymbolKindClass, `A\C`, ``)
	oracleRequireSymbol(t, symbols, SymbolKindProperty, `A\C::$p`, `A\C`)
	oracleRequireSymbol(t, symbols, SymbolKindMethod, `A\C::m`, `A\C`)
	oracleRequireSymbol(t, symbols, SymbolKindClass, `B\D`, ``)
	oracleRequireSymbol(t, symbols, SymbolKindProperty, `B\D::$p`, `B\D`)
	oracleRequireSymbol(t, symbols, SymbolKindMethod, `B\D::m`, `B\D`)

	oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromA): void {}`, `Shared`, `Vendor\Alpha\Thing`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromB, Local $local): void {}`, `Shared`, `Vendor\Beta\Thing`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromB, Local $local): void {}`, `Local`, `B\Local`)
}

// TestOracleUnnamedGlobalNamespaceIsNotInherited pins that declarations and
// usages in `namespace { ... }` stay global regardless of whether the unnamed
// block appears before or after named blocks, and that aliases from named
// blocks do not leak into it (or vice versa).
func TestOracleUnnamedGlobalNamespaceIsNotInherited(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "named block before global block",
			src: `<?php
namespace Named {
    use Vendor\NamedThing as Shared;
    class InNamed {
        public function m(Shared $fromNamed): void {}
    }
}
namespace {
    use Vendor\GlobalThing as Shared;
    class GlobalClass {
        public $p;
        public function m(Shared $fromGlobal, Local $local, Thing $unimported): void {}
    }
}
`,
		},
		{
			name: "global block before named block",
			src: `<?php
namespace {
    use Vendor\GlobalThing as Shared;
    class GlobalClass {
        public $p;
        public function m(Shared $fromGlobal, Local $local, Thing $unimported): void {}
    }
}
namespace Named {
    use Vendor\NamedThing as Shared;
    class InNamed {
        public function m(Shared $fromNamed): void {}
    }
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, symbols := oracleExtract(t, tc.src, true)

			oracleRequireSymbol(t, symbols, SymbolKindClass, `Named\InNamed`, ``)
			oracleRequireSymbol(t, symbols, SymbolKindMethod, `Named\InNamed::m`, `Named\InNamed`)
			oracleRequireSymbol(t, symbols, SymbolKindClass, `GlobalClass`, ``)
			oracleRequireSymbol(t, symbols, SymbolKindProperty, `GlobalClass::$p`, `GlobalClass`)
			oracleRequireSymbol(t, symbols, SymbolKindMethod, `GlobalClass::m`, `GlobalClass`)

			oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromNamed): void {}`, `Shared`, `Vendor\NamedThing`)
			oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromGlobal, Local $local, Thing $unimported): void {}`, `Shared`, `Vendor\GlobalThing`)
			oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromGlobal, Local $local, Thing $unimported): void {}`, `Local`, `Local`)
			oracleAssertUsageAt(t, doc, symbols, `public function m(Shared $fromGlobal, Local $local, Thing $unimported): void {}`, `Thing`, `Thing`)
		})
	}
}

// TestOracleSemicolonNamespacesScopeDeclarationsAndAliases pins that each
// semicolon namespace declaration owns following declarations and usages until
// the next namespace declaration, including its own alias table.
func TestOracleSemicolonNamespacesScopeDeclarationsAndAliases(t *testing.T) {
	src := `<?php
namespace A;
use Vendor\One;
use Vendor\Shared as Alias;
class C {
    public $p;
    public function m(One $x, Alias $y): void {}
}
namespace B;
use Vendor\Two;
use Vendor\OtherShared as Alias;
class D {
    public $p;
    public function m(Two $x, Alias $y, Local $z): void {}
}
function g(Other $x): void {}
`
	doc, symbols := oracleExtract(t, src, true)

	oracleRequireSymbol(t, symbols, SymbolKindClass, `A\C`, ``)
	oracleRequireSymbol(t, symbols, SymbolKindProperty, `A\C::$p`, `A\C`)
	oracleRequireSymbol(t, symbols, SymbolKindMethod, `A\C::m`, `A\C`)
	oracleRequireSymbol(t, symbols, SymbolKindClass, `B\D`, ``)
	oracleRequireSymbol(t, symbols, SymbolKindProperty, `B\D::$p`, `B\D`)
	oracleRequireSymbol(t, symbols, SymbolKindMethod, `B\D::m`, `B\D`)
	oracleRequireSymbol(t, symbols, SymbolKindFunction, `B\g`, ``)

	oracleAssertUsageAt(t, doc, symbols, `public function m(One $x, Alias $y): void {}`, `Alias`, `Vendor\Shared`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Two $x, Alias $y, Local $z): void {}`, `Alias`, `Vendor\OtherShared`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Two $x, Alias $y, Local $z): void {}`, `Local`, `B\Local`)
	oracleAssertUsageAt(t, doc, symbols, `function g(Other $x): void {}`, `Other`, `B\Other`)
}

// TestOracleRelativeQualifiedNamesAndFirstSegmentAliases pins PHP relative
// qualified-name resolution: the first segment is translated through the
// current class/namespace import table and the result is prefixed by the
// enclosing namespace; leading-backslash names stay global and keep their
// leading backslash.
func TestOracleRelativeQualifiedNamesAndFirstSegmentAliases(t *testing.T) {
	t.Run("relative qualified class names in a named namespace", func(t *testing.T) {
		src := `<?php
namespace PhpParser;
class C {
    public function m(Node\Name $a): void { new Node\Name(); }
}
`
		doc, symbols := oracleExtract(t, src, true)
		oracleAssertUsageAt(t, doc, symbols, `public function m(Node\Name $a): void`, `Node\Name`, `PhpParser\Node\Name`)
		oracleAssertUsageAt(t, doc, symbols, `new Node\Name();`, `Node\Name`, `PhpParser\Node\Name`)
	})

	t.Run("first segment alias expansion and namespace fallback", func(t *testing.T) {
		src := `<?php
namespace Ns;
use Symfony\Polyfill\Mbstring as p;
use Vendor\Pkg as Poly;
function run(p\Mbstring $a, Poly\Sub $b, Sub\p\Mbstring $c): void {}
`
		doc, symbols := oracleExtract(t, src, true)
		oracleAssertUsageAt(t, doc, symbols, `function run(p\Mbstring $a,`, `p\Mbstring`, `Symfony\Polyfill\Mbstring\Mbstring`)
		oracleAssertUsageAt(t, doc, symbols, `Poly\Sub $b`, `Poly\Sub`, `Vendor\Pkg\Sub`)
		oracleAssertUsageAt(t, doc, symbols, `Sub\p\Mbstring $c`, `Sub\p\Mbstring`, `Ns\Sub\p\Mbstring`)
	})

	t.Run("leading backslash stays global and is preserved", func(t *testing.T) {
		src := `<?php
namespace Ns;
function run(\Node\Name $a): void { new \Node\Name(); }
`
		doc, symbols := oracleExtract(t, src, true)
		oracleAssertUsageAt(t, doc, symbols, `function run(\Node\Name $a): void`, `\Node\Name`, `\Node\Name`)
		oracleAssertUsageAt(t, doc, symbols, `new \Node\Name();`, `\Node\Name`, `\Node\Name`)
	})

	t.Run("alias expansion only applies to a matching class alias first segment", func(t *testing.T) {
		src := `<?php
namespace Ns;
use Vendor\Thing as Alias;
use const Vendor\Pkg\FLAG as ConstAlias;
function run(Alias\Sub $a, Sub\Alias $b, ConstAlias\Sub $c): void {}
`
		doc, symbols := oracleExtract(t, src, true)
		oracleAssertUsageAt(t, doc, symbols, `function run(Alias\Sub $a,`, `Alias\Sub`, `Vendor\Thing\Sub`)
		oracleAssertUsageAt(t, doc, symbols, `Sub\Alias $b`, `Sub\Alias`, `Ns\Sub\Alias`)
		oracleAssertUsageAt(t, doc, symbols, `ConstAlias\Sub $c`, `ConstAlias\Sub`, `Ns\ConstAlias\Sub`)
	})
}

// TestOracleConstAndBinaryQualifiedNames pins qualified-name resolution in
// constant expressions and instanceof operands, including alias expansion and
// leading-backslash preservation.
func TestOracleConstAndBinaryQualifiedNames(t *testing.T) {
	src := `<?php
namespace Relay;
use Vendor\Pkg as P;
use const Vendor\FLAG as F;
function run($a): void {
    $x = Attributes\RedisCommand . P\SOME_CONST . F . LocalConst . \GlobalConst;
    $y = $a instanceof Attributes\RedisCommand;
}
`
	doc, symbols := oracleExtract(t, src, true)
	const constStmt = `$x = Attributes\RedisCommand . P\SOME_CONST . F . LocalConst . \GlobalConst;`
	oracleAssertUsageAt(t, doc, symbols, constStmt, `Attributes\RedisCommand`, `Relay\Attributes\RedisCommand`)
	oracleAssertUsageAt(t, doc, symbols, constStmt, `P\SOME_CONST`, `Vendor\Pkg\SOME_CONST`)
	oracleAssertUsageAt(t, doc, symbols, constStmt, `F`, `Vendor\FLAG`)
	oracleAssertUsageAt(t, doc, symbols, constStmt, `LocalConst`, `Relay\LocalConst`)
	oracleAssertUsageAt(t, doc, symbols, constStmt, `\GlobalConst`, `\GlobalConst`)

	oracleAssertUsageAt(t, doc, symbols, `$y = $a instanceof Attributes\RedisCommand;`, `Attributes\RedisCommand`, `Relay\Attributes\RedisCommand`)
}

// TestOracleDeclarationRelationsUseLocalNamespaceAndAliases pins that
// extends/implements clauses, trait-use clauses and trait adaptations use the
// enclosing namespace and alias table, not a document-wide alias/namespace.
func TestOracleDeclarationRelationsUseLocalNamespaceAndAliases(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Base as B;
use Vendor\Contract as ContractAlias;
class Child extends B\Parent implements Iface\Contract, ContractAlias\Extra {
    use Local\Helper, B\OtherHelper {
        Local\Helper::n insteadof B\OtherHelper;
        B\OtherHelper::m as protected renamed;
    }
}
interface Sub extends Iface\Base {}
`
	doc, symbols := oracleExtract(t, src, true)

	child := oracleRequireSymbol(t, symbols, SymbolKindClass, `App\Child`, ``)
	if got, want := child.ParentName, `Vendor\Base\Parent`; got != want {
		t.Errorf("App\\Child ParentName = %q, want %q", got, want)
	}
	if got, want := oracleSortedStrings(child.Interfaces), oracleSortedStrings([]string{`App\Iface\Contract`, `Vendor\Contract\Extra`}); !reflect.DeepEqual(got, want) {
		t.Errorf("App\\Child Interfaces = %v, want %v", got, want)
	}

	sub := oracleRequireSymbol(t, symbols, SymbolKindInterface, `App\Sub`, ``)
	if got, want := oracleSortedStrings(sub.Interfaces), []string{`App\Iface\Base`}; !reflect.DeepEqual(got, want) {
		t.Errorf("App\\Sub Interfaces = %v, want %v", got, want)
	}

	var gotTraits []string
	for _, s := range symbols {
		if s.Kind == SymbolKindTraitUse {
			gotTraits = append(gotTraits, s.Name+"|"+s.ParentName)
		}
	}
	sort.Strings(gotTraits)
	wantTraits := []string{
		`App\Child|App\Local\Helper`,
		`App\Child|Vendor\Base\OtherHelper`,
	}
	if !reflect.DeepEqual(gotTraits, wantTraits) {
		t.Errorf("trait-use edges = %v, want %v", gotTraits, wantTraits)
	}

	var gotAliases []string
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitAlias {
			continue
		}
		gotAliases = append(gotAliases, fmt.Sprintf("%s|%s|%s|%s|%s|%t",
			s.Name, s.ParentName, s.MethodName, s.AliasName, s.Visibility, s.Excluded))
	}
	sort.Strings(gotAliases)
	wantAliases := []string{
		`App\Child|App\Local\Helper|n|||false`,
		`App\Child|Vendor\Base\OtherHelper|m|renamed|protected|false`,
		`App\Child|Vendor\Base\OtherHelper|n|||true`,
	}
	if !reflect.DeepEqual(gotAliases, wantAliases) {
		t.Errorf("trait-alias edges = %v, want %v", gotAliases, wantAliases)
	}

	oracleAssertUsageAt(t, doc, symbols, `use Local\Helper, B\OtherHelper {`, `Local\Helper`, `App\Local\Helper`)
	oracleAssertUsageAt(t, doc, symbols, `use Local\Helper, B\OtherHelper {`, `B\OtherHelper`, `Vendor\Base\OtherHelper`)
	start, end := oracleSpanInContext(t, src, `Local\Helper::`, `n`, ` insteadof`)
	oracleAssertUsageAtRange(t, doc, symbols, start, end, `App\Local\Helper::n`)
	start, end = oracleSpanInContext(t, src, `B\OtherHelper::`, `m`, ` as protected renamed;`)
	oracleAssertUsageAtRange(t, doc, symbols, start, end, `Vendor\Base\OtherHelper::m`)
}

// TestOracleImportClausesEmitCanonicalUsagesAndAliases pins that every use
// clause (single, group, class, function, const, aliased, single-segment and
// leading-backslash) emits one canonical import usage at its exact name token,
// registers its alias, and cannot be used by subsequent code.
func TestOracleImportClausesEmitCanonicalUsagesAndAliases(t *testing.T) {
	src := `<?php
namespace App;
use SingleClass;
use SingleOther as SO;
use const SINGLE_CONST;
use const SingleConst as SC;
use function singleFunc;
use function SingleFunc as SF;
use Qualified\Target as QT;
use function Qualified\fn as qf;
use const Qualified\FLAG as QFLAG;
use Prefix\{ClassA, function funcA, const CONST_A, ClassB as AliasB, function funcB as fb, const CONST_B as CB};
use \Lead\Thing;
use \Lead\{GroupA, function groupFn, const GROUP_C, GroupB as GB};

function useImports(): void {
    new SingleClass();
    new SO();
    new AliasB();
    new GB();
    $a = SINGLE_CONST . SC . CONST_A . CB . GROUP_C;
    singleFunc();
    groupFn();
}
`
	doc, symbols := oracleExtract(t, src, true)

	const prefixGroup = `use Prefix\{ClassA, function funcA, const CONST_A, ClassB as AliasB, function funcB as fb, const CONST_B as CB};`
	const leadGroup = `use \Lead\{GroupA, function groupFn, const GROUP_C, GroupB as GB};`
	wantImportRows := []oracleUsageRow{
		oracleExpectedRow(t, src, `use SingleClass;`, `SingleClass`, `SingleClass`),
		oracleExpectedRow(t, src, `use SingleOther as SO;`, `SingleOther`, `SingleOther`),
		oracleExpectedRow(t, src, `use const SINGLE_CONST;`, `SINGLE_CONST`, `SINGLE_CONST`),
		oracleExpectedRow(t, src, `use const SingleConst as SC;`, `SingleConst`, `SingleConst`),
		oracleExpectedRow(t, src, `use function singleFunc;`, `singleFunc`, `singleFunc`),
		oracleExpectedRow(t, src, `use function SingleFunc as SF;`, `SingleFunc`, `SingleFunc`),
		oracleExpectedRow(t, src, `use Qualified\Target as QT;`, `Qualified\Target`, `Qualified\Target`),
		oracleExpectedRow(t, src, `use function Qualified\fn as qf;`, `Qualified\fn`, `Qualified\fn`),
		oracleExpectedRow(t, src, `use const Qualified\FLAG as QFLAG;`, `Qualified\FLAG`, `Qualified\FLAG`),
		oracleExpectedRow(t, src, prefixGroup, `ClassA`, `Prefix\ClassA`),
		oracleExpectedRow(t, src, prefixGroup, `funcA`, `Prefix\funcA`),
		oracleExpectedRow(t, src, prefixGroup, `CONST_A`, `Prefix\CONST_A`),
		oracleExpectedRow(t, src, prefixGroup, `ClassB`, `Prefix\ClassB`),
		oracleExpectedRow(t, src, prefixGroup, `funcB`, `Prefix\funcB`),
		oracleExpectedRow(t, src, prefixGroup, `CONST_B`, `Prefix\CONST_B`),
		oracleExpectedRow(t, src, `use \Lead\Thing;`, `\Lead\Thing`, `Lead\Thing`),
		oracleExpectedRow(t, src, leadGroup, `GroupA`, `Lead\GroupA`),
		oracleExpectedRow(t, src, leadGroup, `groupFn`, `Lead\groupFn`),
		oracleExpectedRow(t, src, leadGroup, `GROUP_C`, `Lead\GROUP_C`),
		oracleExpectedRow(t, src, leadGroup, `GroupB`, `Lead\GroupB`),
	}
	oracleAssertImportSiteRows(t, src, doc, symbols, `function useImports`, wantImportRows)

	info := CachedNamespaceInfo(doc)
	if info == nil {
		t.Fatalf("cached namespace info is nil")
	}
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `SingleClass`, `SingleClass`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `SO`, `SingleOther`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `QT`, `Qualified\Target`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `ClassA`, `Prefix\ClassA`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `AliasB`, `Prefix\ClassB`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `Thing`, `Lead\Thing`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `GroupA`, `Lead\GroupA`)
	oracleRequireAlias(t, "ClassAliases", info.ClassAliases, `GB`, `Lead\GroupB`)

	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `SINGLE_CONST`, `SINGLE_CONST`)
	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `SC`, `SingleConst`)
	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `QFLAG`, `Qualified\FLAG`)
	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `CONST_A`, `Prefix\CONST_A`)
	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `CB`, `Prefix\CONST_B`)
	oracleRequireAlias(t, "ConstAliases", info.ConstAliases, `GROUP_C`, `Lead\GROUP_C`)

	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `singleFunc`, `singleFunc`)
	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `SF`, `SingleFunc`)
	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `qf`, `Qualified\fn`)
	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `funcA`, `Prefix\funcA`)
	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `fb`, `Prefix\funcB`)
	oracleRequireAlias(t, "FunctionAliases", info.FunctionAliases, `groupFn`, `Lead\groupFn`)

	oracleAssertUsageAt(t, doc, symbols, `new SingleClass();`, `SingleClass`, `SingleClass`)
	oracleAssertUsageAt(t, doc, symbols, `new SO();`, `SO`, `SingleOther`)
	oracleAssertUsageAt(t, doc, symbols, `new AliasB();`, `AliasB`, `Prefix\ClassB`)
	oracleAssertUsageAt(t, doc, symbols, `new GB();`, `GB`, `Lead\GroupB`)
	const constUse = `$a = SINGLE_CONST . SC . CONST_A . CB . GROUP_C;`
	oracleAssertUsageAt(t, doc, symbols, constUse, `SINGLE_CONST`, `SINGLE_CONST`)
	oracleAssertUsageAt(t, doc, symbols, constUse, `SC`, `SingleConst`)
	oracleAssertUsageAt(t, doc, symbols, constUse, `CONST_A`, `Prefix\CONST_A`)
	oracleAssertUsageAt(t, doc, symbols, constUse, `CB`, `Prefix\CONST_B`)
	oracleAssertUsageAt(t, doc, symbols, constUse, `GROUP_C`, `Lead\GROUP_C`)
	oracleAssertUsageAt(t, doc, symbols, `singleFunc();`, `singleFunc`, `singleFunc`)
	oracleAssertUsageAt(t, doc, symbols, `groupFn();`, `groupFn`, `Lead\groupFn`)
}

// TestOracleMalformedUseDeclarationsDoNotInventImportsOrAliases pins that
// syntactically incomplete use declarations do not fabricate usable aliases or
// usage rows with malformed names.
func TestOracleMalformedUseDeclarationsDoNotInventImportsOrAliases(t *testing.T) {
	t.Run("trailing backslash", func(t *testing.T) {
		src := `<?php
namespace App;
use Foo\;
class C {}
`
		doc, symbols := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info != nil {
			if target, ok := info.ClassAliases["Foo"]; ok {
				t.Errorf("malformed use Foo\\; registered alias Foo -> %q", target)
			}
		}
		for _, s := range oracleUsages(symbols) {
			if s.Name == "Foo" || s.Name == `Foo\` {
				t.Errorf("malformed use Foo\\; emitted bogus usage %q", s.Name)
			}
		}
	})

	t.Run("malformed group base", func(t *testing.T) {
		src := `<?php
namespace App;
use \{Bar};
class C {}
`
		doc, symbols := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info != nil {
			for key, target := range info.ClassAliases {
				if strings.ContainsAny(key, "{}") || strings.ContainsAny(target, "{}") {
					t.Errorf("malformed group base registered bogus alias %q -> %q", key, target)
				}
			}
		}
		for _, s := range oracleUsages(symbols) {
			if strings.ContainsAny(s.Name, "{}") {
				t.Errorf("malformed group base emitted bogus usage %q", s.Name)
			}
		}
	})

	t.Run("empty group", func(t *testing.T) {
		src := `<?php
namespace App;
use Broken\{;
class C {}
`
		doc, _ := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info != nil {
			for key := range info.ClassAliases {
				if key == "Broken" {
					t.Errorf("malformed empty group registered alias %q", key)
				}
			}
		}
	})

	t.Run("unterminated mixed group", func(t *testing.T) {
		src := `<?php
namespace App;
use Broken\{A,;
class C {}
`
		doc, _ := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info == nil {
			return
		}
		for _, key := range []string{"A", "C", "Broken"} {
			if target, ok := info.ClassAliases[key]; ok {
				t.Errorf("malformed unterminated group registered alias %q -> %q", key, target)
			}
		}
	})

	t.Run("missing alias after as", func(t *testing.T) {
		src := `<?php
namespace App;
use Broken\{A as };
class C {}
`
		doc, _ := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info == nil {
			return
		}
		if target, ok := info.ClassAliases["A"]; ok {
			t.Errorf("malformed missing alias registered alias A -> %q", target)
		}
	})

	t.Run("double namespace separator", func(t *testing.T) {
		src := `<?php
namespace App;
use Foo\\Bar;
class C {}
`
		doc, symbols := oracleExtract(t, src, false)
		info := CachedNamespaceInfo(doc)
		if info != nil {
			if target, ok := info.ClassAliases["Bar"]; ok {
				t.Errorf("malformed double separator registered alias Bar -> %q", target)
			}
		}
		for _, s := range oracleUsages(symbols) {
			if strings.Contains(s.Name, `\\`) {
				t.Errorf("malformed double separator emitted bogus usage %q", s.Name)
			}
		}
	})
}

// TestOracleNamespaceRelativeFunctionCallUsesEnclosingNamespace pins the
// existing namespace\helper() contract in braced, semicolon and unnamed global
// namespaces, and ensures a class-like relative name is never emitted as a
// literal namespace\... usage.
func TestOracleNamespaceRelativeFunctionCallUsesEnclosingNamespace(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "braced namespace",
			src: `<?php
namespace A {
    function helper(): void {}
}
namespace B {
    function run(): void { namespace\helper(); }
}
`,
			want: `B\helper`,
		},
		{
			name: "semicolon namespace",
			src: `<?php
namespace A;
function helper(): void {}
namespace B;
function run(): void { namespace\helper(); }
`,
			want: `B\helper`,
		},
		{
			name: "unnamed global namespace after named block",
			src: `<?php
namespace Named {
    function helper(): void {}
}
namespace {
    function run(): void { namespace\helper(); }
}
`,
			want: `helper`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, symbols := oracleExtract(t, tc.src, true)
			oracleAssertUsageAt(t, doc, symbols, `function run(): void { namespace\helper(); }`, `namespace\helper`, tc.want)
		})
	}

	t.Run("class-like relative name is not emitted literally", func(t *testing.T) {
		src := `<?php
namespace App;
class C {
    public function m(namespace\Thing $a): void { new namespace\Other(); }
}
`
		_, symbols := oracleExtract(t, src, true)
		for _, s := range oracleUsages(symbols) {
			if strings.HasPrefix(s.Name, `namespace\`) || strings.Contains(s.Name, `\namespace\`) {
				t.Errorf("class-like relative name emitted literal usage %q", s.Name)
			}
		}
	})
}

// TestOracleSingleNamespaceBehaviorPreserved guards the existing single
// namespace contract while multi-namespace and qualified-name resolution
// changes are introduced.
func TestOracleSingleNamespaceBehaviorPreserved(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Thing;
class C {
    public function m(Thing $a, Local $b): void { new Local(); }
}
function f(): void {}
`
	doc, symbols := oracleExtract(t, src, true)
	oracleRequireSymbol(t, symbols, SymbolKindClass, `App\C`, ``)
	oracleRequireSymbol(t, symbols, SymbolKindMethod, `App\C::m`, `App\C`)
	oracleRequireSymbol(t, symbols, SymbolKindFunction, `App\f`, ``)

	oracleAssertUsageAt(t, doc, symbols, `use Vendor\Thing;`, `Vendor\Thing`, `Vendor\Thing`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Thing $a, Local $b): void`, `Thing`, `Vendor\Thing`)
	oracleAssertUsageAt(t, doc, symbols, `public function m(Thing $a, Local $b): void`, `Local`, `App\Local`)
	oracleAssertUsageAt(t, doc, symbols, `new Local();`, `Local`, `App\Local`)
}
