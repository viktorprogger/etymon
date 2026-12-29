package analysis

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// Black-box contract tests for Cycle D: offset-preserving parser recovery for
// narrow lowercase PHPStorm reserved-keyword stub declarations. The approved
// target forms are `class object`, `function clone`, and `interface iterable`
// (plus `interface ... extends iterable`). Recovery must preserve original
// byte offsets, line/column points, PHPDoc/native metadata, and raw scanner
// visibility without mutating Document.Content or caller-owned bytes.

func rsrParse(t *testing.T, src, path string) *Document {
	t.Helper()
	original := []byte(src)
	content := append([]byte(nil), original...)
	doc, err := Parse(context.Background(), content, path)
	if err != nil {
		t.Fatalf("Parse(%s) error: %v", path, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%s) returned nil document/tree", path)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})
	if doc.Tree.RootNode() == nil {
		t.Fatalf("Parse(%s) returned tree with nil root", path)
	}
	if !bytes.Equal(doc.Content, original) {
		t.Fatalf("Parse(%s) changed Document.Content:\ngot  %q\nwant %q", path, doc.Content, original)
	}
	if !bytes.Equal(content, original) {
		t.Fatalf("Parse(%s) mutated caller content:\ngot  %q\nwant %q", path, content, original)
	}
	if len(doc.Content) != len(src) {
		t.Fatalf("Parse(%s) changed byte length: got %d want %d", path, len(doc.Content), len(src))
	}
	if got, want := bytes.Count(doc.Content, []byte("\n")), strings.Count(src, "\n"); got != want {
		t.Fatalf("Parse(%s) changed newline count: got %d want %d", path, got, want)
	}
	return doc
}

func rsrExtract(t *testing.T, doc *Document, src string) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols(%s) error: %v", doc.Path, err)
	}
	if !bytes.Equal(doc.Content, []byte(src)) {
		t.Errorf("ExtractSymbols(%s) changed Document.Content:\ngot  %q\nwant %q", doc.Path, doc.Content, src)
	}
	return symbols
}

func rsrNodeHasParseError(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	if n.IsError() || n.IsMissing() {
		return true
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if rsrNodeHasParseError(n.Child(i)) {
			return true
		}
	}
	return false
}

func rsrAssertCleanParse(t *testing.T, doc *Document, src string) {
	t.Helper()
	root := doc.Tree.RootNode()
	if root == nil {
		t.Errorf("parse root is nil for\n%s", src)
		return
	}
	if rsrNodeHasParseError(root) {
		t.Errorf("expected clean parse without ERROR/MISSING nodes; sexp = %s", root.ToSexp())
	}
}

func rsrAssertStillHasParseError(t *testing.T, doc *Document, label string) {
	t.Helper()
	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("%s: parse root is nil", label)
	}
	if !rsrNodeHasParseError(root) {
		t.Errorf("%s: expected malformed source to keep ERROR/MISSING nodes; sexp = %s", label, root.ToSexp())
	}
}

func rsrPoint(src string, offset int) Point {
	row, col := 0, 0
	for i := 0; i < offset && i < len(src); i++ {
		if src[i] == '\n' {
			row++
			col = 0
			continue
		}
		col++
	}
	return Point{Row: row, Column: col}
}

func rsrSafeSlice(src string, start, end int) string {
	if start < 0 || end < start || end > len(src) {
		return fmt.Sprintf("<invalid [%d,%d) for len %d>", start, end, len(src))
	}
	return src[start:end]
}

func rsrAssertRange(t *testing.T, label, src string, r Range, wantStart, wantEnd int) {
	t.Helper()
	if wantStart < 0 || wantEnd > len(src) || wantStart >= wantEnd {
		t.Fatalf("%s: invalid expected range [%d,%d) for %d-byte fixture", label, wantStart, wantEnd, len(src))
	}
	if int(r.StartByte) != wantStart || int(r.EndByte) != wantEnd {
		t.Errorf("%s range bytes = [%d,%d), want [%d,%d) (text %q, want %q)",
			label, r.StartByte, r.EndByte, wantStart, wantEnd,
			rsrSafeSlice(src, int(r.StartByte), int(r.EndByte)), src[wantStart:wantEnd])
	}
	if want := rsrPoint(src, wantStart); r.StartPoint != want {
		t.Errorf("%s start point = %+v, want %+v", label, r.StartPoint, want)
	}
	if want := rsrPoint(src, wantEnd); r.EndPoint != want {
		t.Errorf("%s end point = %+v, want %+v", label, r.EndPoint, want)
	}
}

func rsrSpanInContext(t *testing.T, src, prefix, token, suffix string) (int, int) {
	t.Helper()
	needle := prefix + token + suffix
	if count := strings.Count(src, needle); count != 1 {
		t.Fatalf("context %q must occur exactly once in fixture, found %d", needle, count)
	}
	start := strings.Index(src, needle) + len(prefix)
	end := start + len(token)
	if got := src[start:end]; got != token {
		t.Fatalf("span [%d,%d) = %q, want token %q", start, end, got, token)
	}
	return start, end
}

func rsrSummary(symbols []Symbol) []string {
	out := make([]string, 0, len(symbols))
	for _, s := range symbols {
		out = append(out, fmt.Sprintf("%s %q [%d,%d)", s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte))
	}
	sort.Strings(out)
	return out
}

func rsrFindOne(t *testing.T, symbols []Symbol, kind SymbolKind, name string) (Symbol, bool) {
	t.Helper()
	var matches []Symbol
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		t.Errorf("expected exactly one %s symbol %q, got %d; symbols=%v", kind, name, len(matches), rsrSummary(symbols))
		return Symbol{}, false
	}
	return matches[0], true
}

func rsrAssertSymbolAt(t *testing.T, src string, symbols []Symbol, kind SymbolKind, name, prefix, token, suffix string) (Symbol, bool) {
	t.Helper()
	start, end := rsrSpanInContext(t, src, prefix, token, suffix)
	sym, ok := rsrFindOne(t, symbols, kind, name)
	if !ok {
		return Symbol{}, false
	}
	rsrAssertRange(t, fmt.Sprintf("%s %s", kind, name), src, sym.Range, start, end)
	return sym, true
}

func rsrAssertUsageAt(t *testing.T, src string, symbols []Symbol, prefix, token, suffix, wantName string) (Symbol, bool) {
	t.Helper()
	start, end := rsrSpanInContext(t, src, prefix, token, suffix)
	var matches []Symbol
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if int(s.Range.StartByte) == start && int(s.Range.EndByte) == end {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		t.Errorf("expected exactly one usage at [%d,%d) for %q (prefix %q, suffix %q), got %d; symbols=%v",
			start, end, token, prefix, suffix, len(matches), rsrSummary(symbols))
		return Symbol{}, false
	}
	usage := matches[0]
	rsrAssertRange(t, fmt.Sprintf("usage %q", token), src, usage.Range, start, end)
	if usage.Name != wantName {
		t.Errorf("usage %q at [%d,%d) has name %q, want %q", token, start, end, usage.Name, wantName)
	}
	return usage, true
}

func rsrCountKind(symbols []Symbol, kind SymbolKind) int {
	count := 0
	for _, s := range symbols {
		if s.Kind == kind {
			count++
		}
	}
	return count
}

func rsrAssertNoTargetSymbol(t *testing.T, label string, symbols []Symbol, target string) {
	t.Helper()
	for _, s := range symbols {
		if s.Name == target || s.ParentName == target || strings.HasPrefix(s.Name, target+"::") {
			t.Errorf("%s: malformed target produced symbol %s %q parent=%q range=[%d,%d)",
				label, s.Kind, s.Name, s.ParentName, s.Range.StartByte, s.Range.EndByte)
		}
	}
}

func rsrAssertNoSymbolCovering(t *testing.T, label string, symbols []Symbol, start, end int) {
	t.Helper()
	for _, s := range symbols {
		if int(s.Range.StartByte) < end && start < int(s.Range.EndByte) {
			t.Errorf("%s: unexpected symbol %s %q range=[%d,%d) overlaps [%d,%d)",
				label, s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte, start, end)
		}
	}
}

func rsrAssertStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", label, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d] = %q, want %q (full %v)", label, i, got[i], want[i], got)
		}
	}
}

// TestReservedStubRecovery_ClassObjectStub pins `class object` recovery:
// one fully qualified class, methods attached to it (not false top-level
// functions), exact original ranges/usages, and preserved PHPDoc/native
// metadata plus following declarations.
func TestReservedStubRecovery_ClassObjectStub(t *testing.T) {
	const src = `<?php
namespace ___PHPSTORM_HELPERS {
    /**
     * @template T of object
     */
    class object {
        /** @var string */
        public $__toString;

        public function __construct() {}

        /**
         * @template U
         * @return string
         */
        public function __toString(): string { return $this->__toString; }

        public function format(object $value): string { return (string) $value; }

        public function helper(): void {}

        public function run(): void {
            $this->helper();
            $this->prop;
        }

        /** @var string */
        public $prop;
    }
}

class After {}
`

	doc := rsrParse(t, src, "phpstorm_class_object_stub.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	classSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `___PHPSTORM_HELPERS\object`, "    class ", "object", " {")
	if ok {
		if len(classSym.TemplateParams) != 1 || classSym.TemplateParams[0].Name != "T" || classSym.TemplateParams[0].Bound.String() != "object" {
			t.Errorf("recovered class PHPDoc TemplateParams = %+v, want single T bound object", classSym.TemplateParams)
		}
		if classSym.ParentName != "" {
			t.Errorf("recovered class ParentName = %q, want empty", classSym.ParentName)
		}
	}

	propertySym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindProperty, `___PHPSTORM_HELPERS\object::$__toString`, "public ", "$__toString", ";")
	if ok && propertySym.DeclaredType.String() != "string" {
		t.Errorf("recovered property PHPDoc DeclaredType = %q, want %q", propertySym.DeclaredType.String(), "string")
	}

	ctorSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `___PHPSTORM_HELPERS\object::__construct`, "function ", "__construct", "()")
	if ok && ctorSym.ReturnType.String() != `___PHPSTORM_HELPERS\object` {
		t.Errorf("recovered constructor ReturnType = %q, want %q", ctorSym.ReturnType.String(), `___PHPSTORM_HELPERS\object`)
	}

	toStringSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `___PHPSTORM_HELPERS\object::__toString`, "function ", "__toString", "(): string")
	if ok {
		if toStringSym.ReturnType.String() != "string" {
			t.Errorf("recovered __toString ReturnType = %q, want %q", toStringSym.ReturnType.String(), "string")
		}
		if len(toStringSym.TemplateParams) != 1 || toStringSym.TemplateParams[0].Name != "U" {
			t.Errorf("recovered __toString TemplateParams = %+v, want single U", toStringSym.TemplateParams)
		}
	}

	formatSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `___PHPSTORM_HELPERS\object::format`, "function ", "format", "(")
	if ok {
		if formatSym.ReturnType.String() != "string" {
			t.Errorf("recovered format ReturnType = %q, want %q", formatSym.ReturnType.String(), "string")
		}
		if formatSym.ParamTypes != "$value=object" {
			t.Errorf("recovered format ParamTypes = %q, want %q", formatSym.ParamTypes, "$value=object")
		}
	}

	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `___PHPSTORM_HELPERS\object::helper`, "function ", "helper", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `___PHPSTORM_HELPERS\object::run`, "function ", "run", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindProperty, `___PHPSTORM_HELPERS\object::$prop`, "public ", "$prop", ";")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, "After", "\nclass ", "After", " {")

	rsrAssertUsageAt(t, src, symbols, "$this->", "helper", "();", `___PHPSTORM_HELPERS\object::helper`)
	rsrAssertUsageAt(t, src, symbols, "$this->", "prop", ";", "prop")

	resolved := ResolveLocalUsageTypes(doc, symbols)
	rsrAssertUsageAt(t, src, resolved, "$this->", "prop", ";", `___PHPSTORM_HELPERS\object::$prop`)

	// No class-stub method may leak as a false top-level function
	// (`___PHPSTORM_HELPERS\__construct`, `...\__toString`, etc.).
	if got := rsrCountKind(symbols, SymbolKindFunction); got != 0 {
		t.Errorf("class object recovery produced %d false top-level function symbol(s); symbols=%v", got, rsrSummary(symbols))
	}
}

// TestReservedStubRecovery_FunctionClone pins `function clone` recovery with
// exact range, native/PHPDoc metadata, clean parse, and unaffected ordinary
// clone expressions and following declarations.
func TestReservedStubRecovery_FunctionClone(t *testing.T) {
	const src = `<?php
namespace Stub;

class Before {}

/**
 * @template T
 * @param object $object
 * @param array $withProperties
 * @return object
 */
function clone(object $object, array $withProperties = []): object {
    $copy = clone $object;
    return $copy;
}

class After {
    public function useClone(object $object): object {
        return clone $object;
    }
}
`

	doc := rsrParse(t, src, "stub_function_clone.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `Stub\clone`, "function ", "clone", "(")
	if ok {
		if fn.ParentName != "" {
			t.Errorf("recovered function ParentName = %q, want empty", fn.ParentName)
		}
		if fn.ReturnType.String() != "object" {
			t.Errorf("recovered function ReturnType = %q, want %q", fn.ReturnType.String(), "object")
		}
		if fn.ParamTypes != "$object=object;$withProperties=array" {
			t.Errorf("recovered function ParamTypes = %q, want %q", fn.ParamTypes, "$object=object;$withProperties=array")
		}
		if len(fn.TemplateParams) != 1 || fn.TemplateParams[0].Name != "T" {
			t.Errorf("recovered function TemplateParams = %+v, want single T", fn.TemplateParams)
		}
	}

	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\Before`, "class ", "Before", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\After`, "class ", "After", " {")
	useClone, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\After::useClone`, "function ", "useClone", "(")
	if ok {
		if useClone.ReturnType.String() != "object" || useClone.ParamTypes != "$object=object" {
			t.Errorf("following method metadata = ret %q params %q, want object / $object=object", useClone.ReturnType.String(), useClone.ParamTypes)
		}
	}

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("function clone fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && strings.Contains(strings.ToLower(s.Name), "clone") {
			t.Errorf("ordinary clone expression leaked usage symbol %q at [%d,%d); symbols=%v", s.Name, s.Range.StartByte, s.Range.EndByte, rsrSummary(symbols))
		}
	}
}

// TestReservedStubRecovery_InterfaceIterable pins `interface iterable`,
// `interface Traversable extends iterable`, and untouched iterable type hints.
func TestReservedStubRecovery_InterfaceIterable(t *testing.T) {
	const src = `<?php
namespace Stub;

interface iterable {}

interface Traversable extends iterable {}

function consumeIterable(iterable $items, object $obj): iterable {
    return $items;
}

class After {}
`

	doc := rsrParse(t, src, "stub_interface_iterable.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	iface, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `Stub\iterable`, "interface ", "iterable", " {}")
	if ok {
		if iface.ParentName != "" {
			t.Errorf("recovered interface ParentName = %q, want empty", iface.ParentName)
		}
		if len(iface.Interfaces) != 0 {
			t.Errorf("recovered interface Interfaces = %v, want empty", iface.Interfaces)
		}
	}

	traversable, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `Stub\Traversable`, "interface ", "Traversable", " extends")
	if ok {
		rsrAssertStrings(t, "Traversable.Interfaces", traversable.Interfaces, []string{`Stub\iterable`})
	}
	rsrAssertUsageAt(t, src, symbols, "extends ", "iterable", " {}", `Stub\iterable`)

	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `Stub\consumeIterable`, "function ", "consumeIterable", "(")
	if ok {
		if fn.ReturnType.String() != "iterable" {
			t.Errorf("consumeIterable ReturnType = %q, want %q", fn.ReturnType.String(), "iterable")
		}
		if fn.ParamTypes != "$items=iterable;$obj=object" {
			t.Errorf("consumeIterable ParamTypes = %q, want %q", fn.ParamTypes, "$items=iterable;$obj=object")
		}
	}
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\After`, "class ", "After", " {")

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("interface iterable fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
}

// TestReservedStubRecovery_MultipleReservedNamespaces pins multiple reserved
// declarations across namespaces in one file, preserving namespace ownership
// and following declarations.
func TestReservedStubRecovery_MultipleReservedNamespaces(t *testing.T) {
	const src = `<?php
namespace A {
    class object {
        public function ping(): void {}
    }
}

namespace B {
    function clone(object $object, array $withProperties = []): object { return $object; }

    interface iterable {}

    interface Traversable extends iterable {}

    class After {
        public function run(): iterable { return []; }
    }
}
`

	doc := rsrParse(t, src, "stub_multiple_namespaces.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `A\object`, "    class ", "object", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `A\object::ping`, "function ", "ping", "()")

	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `B\clone`, "function ", "clone", "(")
	if ok && fn.ReturnType.String() != "object" {
		t.Errorf("B\\clone ReturnType = %q, want %q", fn.ReturnType.String(), "object")
	}
	rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `B\iterable`, "    interface ", "iterable", " {}")

	traversable, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `B\Traversable`, "interface ", "Traversable", " extends")
	if ok {
		rsrAssertStrings(t, "B\\Traversable.Interfaces", traversable.Interfaces, []string{`B\iterable`})
	}
	rsrAssertUsageAt(t, src, symbols, "extends ", "iterable", " {}", `B\iterable`)
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `B\After`, "class ", "After", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `B\After::run`, "function ", "run", "(")

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("multiple-reserved fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	for _, s := range symbols {
		if s.Kind == SymbolKindFunction && s.Name == `A\ping` {
			t.Errorf("recovered class method leaked as top-level function A\\ping; symbols=%v", rsrSummary(symbols))
		}
	}
}

// TestReservedStubRecovery_CRLFWhitespaceIndentation pins offset and point
// preservation under CRLF, leading indentation, tabs, and multi-space gaps.
func TestReservedStubRecovery_CRLFWhitespaceIndentation(t *testing.T) {
	const src = "<?php\r\n" +
		"namespace Stub;\r\n" +
		"interface   iterable {}\r\n" +
		"class\tobject {\r\n" +
		"\tpublic function clone(): void {}\r\n" +
		"\tpublic function m(): void {}\r\n" +
		"}\r\n" +
		"function clone(\r\n" +
		"\tobject $object,\r\n" +
		"\tarray $withProperties = []\r\n" +
		"): object {\r\n" +
		"\treturn $object;\r\n" +
		"}\r\n" +
		"class After {}\r\n"

	doc := rsrParse(t, src, "stub_crlf_whitespace.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `Stub\iterable`, "interface   ", "iterable", " {}")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\object`, "class\t", "object", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\object::clone`, "public function ", "clone", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\object::m`, "public function ", "m", "()")

	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `Stub\clone`, "\r\nfunction ", "clone", "(\r\n")
	if ok {
		if fn.ReturnType.String() != "object" || fn.ParamTypes != "$object=object;$withProperties=array" {
			t.Errorf("CRLF recovered clone metadata = ret %q params %q", fn.ReturnType.String(), fn.ParamTypes)
		}
	}
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\After`, "class ", "After", " {}")

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("CRLF fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
}

// TestReservedStubRecovery_CombinesWithFlexibleHeredocRecovery pins that
// reserved-keyword recovery composes with existing flexible heredoc recovery
// in the same file without losing offsets/usages/declarations.
func TestReservedStubRecovery_CombinesWithFlexibleHeredocRecovery(t *testing.T) {
	const src = `<?php
namespace App;

class QueryBuilder {
    public function select(): string {
        $sql = <<<SQL
SELECT *
FROM users
SQL . ' ' . $this->column();
        return $sql;
    }

    public function column(): string { return 'id'; }
}

class object {
    public function ping(): void {}
}

function clone(object $object, array $withProperties = []): object {
    return $object;
}

interface iterable {}

class After {}
`

	doc := rsrParse(t, src, "stub_with_flexible_heredoc.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\QueryBuilder`, "class ", "QueryBuilder", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::select`, "function ", "select", "(")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::column`, "function ", "column", "(")
	rsrAssertUsageAt(t, src, symbols, "SQL . ' ' . $this->", "column", "();", `App\QueryBuilder::column`)

	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\object`, "class ", "object", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\object::ping`, "function ", "ping", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `App\clone`, "function ", "clone", "(")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `App\iterable`, "interface ", "iterable", " {}")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\After`, "class ", "After", " {")

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("combined recovery fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	for _, s := range symbols {
		if s.Kind == SymbolKindFunction && s.Name == `App\ping` {
			t.Errorf("recovered class method leaked as top-level function App\\ping; symbols=%v", rsrSummary(symbols))
		}
	}
}

// TestReservedStubRecovery_RangesMetadataInvariantsAndRawScanners pins that
// recovery preserves original source bytes/offsets, PHPDoc metadata, and raw
// scanner visibility (PHPDoc ranges/usages and use-clause scanners).
func TestReservedStubRecovery_RangesMetadataInvariantsAndRawScanners(t *testing.T) {
	const src = `<?php
namespace Stub;

use Vendor\Thing;
use function Vendor\helper;

/**
 * @template T of object
 */
class object {
    /**
     * @param Thing $value
     * @return string
     */
    public function render(object $value): string {
        return '';
    }
}

function clone(object $object, array $withProperties = []): object {
    return $object;
}

interface iterable {}
`

	doc := rsrParse(t, src, "stub_ranges_metadata_raw.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	classSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\object`, "class ", "object", " {")
	if ok {
		if len(classSym.TemplateParams) != 1 || classSym.TemplateParams[0].Name != "T" || classSym.TemplateParams[0].Bound.String() != "object" {
			t.Errorf("class object TemplateParams = %+v, want single T bound object", classSym.TemplateParams)
		}
	}
	renderSym, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\object::render`, "function ", "render", "(")
	if ok {
		if renderSym.ReturnType.String() != "string" || renderSym.ParamTypes != "$value=object" {
			t.Errorf("render metadata = ret %q params %q, want string / $value=object", renderSym.ReturnType.String(), renderSym.ParamTypes)
		}
	}
	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `Stub\clone`, "function ", "clone", "(")
	if ok && (fn.ReturnType.String() != "object" || fn.ParamTypes != "$object=object;$withProperties=array") {
		t.Errorf("clone metadata = ret %q params %q", fn.ReturnType.String(), fn.ParamTypes)
	}
	rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `Stub\iterable`, "interface ", "iterable", " {}")

	// Raw PHPDoc scanners keep seeing original docblock type spans.
	templateObjStart, templateObjEnd := rsrSpanInContext(t, src, "@template T of ", "object", "\n")
	paramThingStart, paramThingEnd := rsrSpanInContext(t, src, "@param ", "Thing", " $value")
	returnStringStart, returnStringEnd := rsrSpanInContext(t, src, "@return ", "string", "\n")

	typeRangeFound := func(start, end int) bool {
		for _, r := range FindPhpDocTypeRanges(doc.Content) {
			if r.Start == start && r.End == end {
				return true
			}
		}
		return false
	}
	for _, want := range []struct {
		label string
		start int
		end   int
	}{
		{"template object", templateObjStart, templateObjEnd},
		{"param Thing", paramThingStart, paramThingEnd},
		{"return string", returnStringStart, returnStringEnd},
	} {
		if !typeRangeFound(want.start, want.end) {
			t.Errorf("FindPhpDocTypeRanges(doc.Content) missing original %s span [%d,%d) (%q); ranges=%+v",
				want.label, want.start, want.end, src[want.start:want.end], FindPhpDocTypeRanges(doc.Content))
		}
		if !IsOffsetInsidePhpDoc(doc.Content, want.start) {
			t.Errorf("IsOffsetInsidePhpDoc(doc.Content, %d) = false for original %s docblock", want.start, want.label)
		}
	}
	if !IsOffsetInsidePhpDoc(doc.Content, templateObjStart) {
		t.Errorf("IsOffsetInsidePhpDoc(doc.Content, %d) = false for @template docblock", templateObjStart)
	}

	docUsages := ExtractPhpDocUsageSymbols(doc)
	foundDocThing := false
	for _, u := range docUsages {
		if u.Kind != SymbolKindUsage || u.Name != `Vendor\Thing` {
			continue
		}
		if int(u.Range.StartByte) != paramThingStart || int(u.Range.EndByte) != paramThingEnd {
			t.Errorf("PHPDoc usage Vendor\\Thing range = [%d,%d), want [%d,%d)",
				u.Range.StartByte, u.Range.EndByte, paramThingStart, paramThingEnd)
			continue
		}
		foundDocThing = true
	}
	if !foundDocThing {
		t.Errorf("ExtractPhpDocUsageSymbols(doc) missing Vendor\\Thing at [%d,%d); usages=%v",
			paramThingStart, paramThingEnd, rsrSummary(docUsages))
	}

	// Raw use-clause scanners report original byte spans, unchanged by recovery.
	useThingStart, useThingEnd := rsrSpanInContext(t, src, "use ", `Vendor\Thing`, ";")
	clauseRanges := FindUseClauseNameRanges(doc.Content, `Vendor\Thing`)
	if len(clauseRanges) != 1 || clauseRanges[0] != [2]int{useThingStart, useThingEnd} {
		t.Errorf("FindUseClauseNameRanges(Vendor\\Thing) = %v, want [%d %d]", clauseRanges, useThingStart, useThingEnd)
	}

	fnUseStart, fnUseEnd := rsrSpanInContext(t, src, "use function ", `Vendor\helper`, ";")
	funcClauseRanges := FindFunctionUseClauseNameRanges(doc.Content, `Vendor\helper`)
	if len(funcClauseRanges) != 1 || funcClauseRanges[0] != [2]int{fnUseStart, fnUseEnd} {
		t.Errorf("FindFunctionUseClauseNameRanges(Vendor\\helper) = %v, want [%d %d]", funcClauseRanges, fnUseStart, fnUseEnd)
	}

	useDeclStart, useDeclEnd := rsrSpanInContext(t, src, "", "use Vendor\\Thing;", "\n")
	nsUseRanges := FindUseStatementsByNamespace(doc.Content, "Vendor")
	if len(nsUseRanges) != 1 || nsUseRanges[0] != [2]int{useDeclStart, useDeclEnd} {
		t.Errorf("FindUseStatementsByNamespace(Vendor) = %v, want [%d %d]", nsUseRanges, useDeclStart, useDeclEnd)
	}
}

// TestReservedStubRecovery_LookalikesAndSemiReservedMembersUntouched pins that
// valid lookalike declarations/identifiers, type hints, clone expressions, and
// semi-reserved class member names are left untouched.
func TestReservedStubRecovery_LookalikesAndSemiReservedMembersUntouched(t *testing.T) {
	const src = `<?php
namespace Stub;

class objectLike {
    public $object;
    public $clone;
    public $iterable;

    public function clone(): void {}
    public function object(): void {}
    public function iterable(): void {}

    public function useTypes(object $o, iterable $it, int $clone): void {
        $copy = clone $o;
        $this->clone();
        $this->object();
        $this->iterable();
    }
}

function cloneIt(object $object, array $withProperties = []): object {
    return clone $object;
}

interface iterableLike extends iterable {}
`

	doc := rsrParse(t, src, "stub_lookalikes.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)

	rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\objectLike`, "class ", "objectLike", " {")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindProperty, `Stub\objectLike::$object`, "public ", "$object", ";")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindProperty, `Stub\objectLike::$clone`, "public ", "$clone", ";")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindProperty, `Stub\objectLike::$iterable`, "public ", "$iterable", ";")

	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\objectLike::clone`, "public function ", "clone", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\objectLike::object`, "public function ", "object", "()")
	rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\objectLike::iterable`, "public function ", "iterable", "()")
	useTypes, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Stub\objectLike::useTypes`, "public function ", "useTypes", "(")
	if ok {
		if useTypes.ReturnType.String() != "void" {
			t.Errorf("useTypes ReturnType = %q, want void", useTypes.ReturnType.String())
		}
		if useTypes.ParamTypes != "$o=object;$it=iterable;$clone=int" {
			t.Errorf("useTypes ParamTypes = %q, want %q", useTypes.ParamTypes, "$o=object;$it=iterable;$clone=int")
		}
	}

	rsrAssertUsageAt(t, src, symbols, "$this->", "clone", "();", `Stub\objectLike::clone`)
	rsrAssertUsageAt(t, src, symbols, "$this->", "object", "();", `Stub\objectLike::object`)
	rsrAssertUsageAt(t, src, symbols, "$this->", "iterable", "();", `Stub\objectLike::iterable`)

	cloneExprStart, cloneExprEnd := rsrSpanInContext(t, src, "$copy = ", "clone", " $o;")
	rsrAssertNoSymbolCovering(t, "clone expression", symbols, cloneExprStart, cloneExprEnd)

	fn, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindFunction, `Stub\cloneIt`, "function ", "cloneIt", "(")
	if ok {
		if fn.ReturnType.String() != "object" || fn.ParamTypes != "$object=object;$withProperties=array" {
			t.Errorf("cloneIt metadata = ret %q params %q", fn.ReturnType.String(), fn.ParamTypes)
		}
	}
	iface, ok := rsrAssertSymbolAt(t, src, symbols, SymbolKindInterface, `Stub\iterableLike`, "interface ", "iterableLike", " extends")
	if ok {
		rsrAssertStrings(t, "iterableLike.Interfaces", iface.Interfaces, []string{`Stub\iterable`})
	}
	rsrAssertUsageAt(t, src, symbols, "extends ", "iterable", " {}", `Stub\iterable`)

	if got := rsrCountKind(symbols, SymbolKindFunction); got != 1 {
		t.Errorf("lookalike fixture has %d function symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	if got := rsrCountKind(symbols, SymbolKindClass); got != 1 {
		t.Errorf("lookalike fixture has %d class symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	if got := rsrCountKind(symbols, SymbolKindInterface); got != 1 {
		t.Errorf("lookalike fixture has %d interface symbols, want exactly 1; symbols=%v", got, rsrSummary(symbols))
	}
	for _, s := range symbols {
		switch {
		case s.Kind == SymbolKindFunction && (s.Name == "clone" || s.Name == `Stub\clone` || s.Name == "object" || s.Name == `Stub\object` || s.Name == "iterable" || s.Name == `Stub\iterable`):
			t.Errorf("semi-reserved member name leaked as top-level function %q; symbols=%v", s.Name, rsrSummary(symbols))
		case s.Kind == SymbolKindClass || s.Kind == SymbolKindInterface || s.Kind == SymbolKindTrait || s.Kind == SymbolKindEnum:
			if s.Name == `Stub\object` || s.Name == `Stub\clone` || s.Name == `Stub\iterable` {
				t.Errorf("lookalike declaration gained recovered %s symbol %q; symbols=%v", s.Kind, s.Name, rsrSummary(symbols))
			}
		}
	}
}

// TestReservedStubRecovery_ReservedLookalikesInNonCodeProduceNoSymbols pins
// that reserved declaration text in comments, strings, heredocs/nowdocs, and
// inline HTML never yields recovery symbols.
func TestReservedStubRecovery_ReservedLookalikesInNonCodeProduceNoSymbols(t *testing.T) {
	const src = `<?php
namespace Stub;
// class object { public function fake() {} }
# function clone(object $x): object {}
/* interface iterable {} */
$s1 = 'class object { public function fake() {} }';
$s2 = "function clone(): void {}";
$h = <<<TXT
interface iterable {}
class object {}
function clone() {}
TXT;
$n = <<<'TXT'
class object {}
function clone() {}
interface iterable {}
TXT;
?>
<p>class object { } function clone() { } interface iterable { }</p>
<?php
$after = 1;
`

	doc := rsrParse(t, src, "stub_literals_inline_html.php")
	rsrAssertCleanParse(t, doc, src)
	symbols := rsrExtract(t, doc, src)
	if len(symbols) != 0 {
		t.Errorf("reserved-keyword lookalikes in comments/strings/heredocs/inline HTML produced %d symbol(s): %v",
			len(symbols), rsrSummary(symbols))
	}
}

// TestReservedStubRecovery_MalformedTargetsStayErroneousAndConservative pins
// that malformed/incomplete target forms remain syntactically erroneous and
// never become clean recovered declarations or fabricated symbols.
func TestReservedStubRecovery_MalformedTargetsStayErroneousAndConservative(t *testing.T) {
	t.Run("unclosed_class_object", func(t *testing.T) {
		const src = `<?php
namespace Stub;
class object {
    public function m(): void {}
`
		doc := rsrParse(t, src, "stub_malformed_class_object.php")
		rsrAssertStillHasParseError(t, doc, "unclosed class object")
		symbols := rsrExtract(t, doc, src)

		rsrAssertNoTargetSymbol(t, "unclosed class object", symbols, `Stub\object`)
		for _, s := range symbols {
			switch s.Kind {
			case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum, SymbolKindMethod:
				t.Errorf("unclosed class object produced recovered %s symbol %q [%d,%d); symbols=%v",
					s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte, rsrSummary(symbols))
			}
		}
	})

	t.Run("incomplete_function_clone", func(t *testing.T) {
		const src = `<?php
namespace Stub;
function clone(
`
		doc := rsrParse(t, src, "stub_malformed_function_clone.php")
		rsrAssertStillHasParseError(t, doc, "incomplete function clone")
		symbols := rsrExtract(t, doc, src)

		rsrAssertNoTargetSymbol(t, "incomplete function clone", symbols, `Stub\clone`)
		if len(symbols) != 0 {
			t.Errorf("incomplete function clone produced fabricated symbol(s): %v", rsrSummary(symbols))
		}
	})

	t.Run("incomplete_interface_iterable_extends", func(t *testing.T) {
		const src = `<?php
namespace Stub;
interface iterable extends
class After {}
`
		doc := rsrParse(t, src, "stub_malformed_interface_iterable.php")
		rsrAssertStillHasParseError(t, doc, "incomplete interface iterable extends")
		symbols := rsrExtract(t, doc, src)

		rsrAssertNoTargetSymbol(t, "incomplete interface iterable extends", symbols, `Stub\iterable`)
		if got := rsrCountKind(symbols, SymbolKindInterface); got != 0 {
			t.Errorf("incomplete interface iterable extends produced %d interface symbol(s); symbols=%v", got, rsrSummary(symbols))
		}
		for _, s := range symbols {
			if s.Name == "class" || s.Name == `Stub\class` || s.ParentName == `Stub\class` {
				t.Errorf("malformed interface target fabricated symbol from trailing class keyword: %s %q parent=%q; symbols=%v",
					s.Kind, s.Name, s.ParentName, rsrSummary(symbols))
			}
		}
		rsrAssertSymbolAt(t, src, symbols, SymbolKindClass, `Stub\After`, "class ", "After", " {")
	})
}

// TestReservedStubRecovery_UnapprovedCaseAndKeywordFormsStayConservative pins
// that only the narrow approved lowercase target forms are recovered; case
// variants and other reserved keywords stay conservative and erroneous.
func TestReservedStubRecovery_UnapprovedCaseAndKeywordFormsStayConservative(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{name: "capitalized_class_object", src: "<?php\nnamespace Stub;\nclass Object {}\n"},
		{name: "uppercase_class_object", src: "<?php\nnamespace Stub;\nCLASS OBJECT {}\n"},
		{name: "capitalized_function_clone", src: "<?php\nnamespace Stub;\nfunction Clone(): void {}\n"},
		{name: "capitalized_interface_iterable", src: "<?php\nnamespace Stub;\ninterface Iterable {}\n"},
		{name: "other_keyword_class_mixed", src: "<?php\nnamespace Stub;\nclass mixed {}\n"},
		{name: "other_keyword_interface_callable", src: "<?php\nnamespace Stub;\ninterface callable {}\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := rsrParse(t, tc.src, tc.name+".php")
			rsrAssertStillHasParseError(t, doc, tc.name)
			symbols := rsrExtract(t, doc, tc.src)
			if len(symbols) != 0 {
				t.Errorf("%s unexpectedly recovered/fabricated symbols: %v", tc.name, rsrSummary(symbols))
			}
		})
	}
}
