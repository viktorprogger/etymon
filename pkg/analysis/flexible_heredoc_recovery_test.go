package analysis

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// Black-box contract tests for Cycle C: valid PHP flexible heredoc/nowdoc
// closing identifiers followed immediately by expression continuation syntax
// (`.` with or without whitespace) must be recovered without losing source
// offsets, declarations, usages, PHPDoc metadata, or raw-scanner visibility.

func fhParse(t *testing.T, src, path string) *Document {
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
	if doc.Tree.RootNode() == nil {
		doc.Tree.Close()
		t.Fatalf("Parse(%s) returned tree with nil root", path)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})
	if !bytes.Equal(doc.Content, original) {
		t.Fatalf("Parse(%s) changed Document.Content:\ngot  %q\nwant %q", path, doc.Content, original)
	}
	if !bytes.Equal(content, original) {
		t.Fatalf("Parse(%s) mutated caller content:\ngot  %q\nwant %q", path, content, original)
	}
	return doc
}

func fhExtract(t *testing.T, doc *Document, src string) []Symbol {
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

func fhAssertCleanParse(t *testing.T, doc *Document, src string) {
	t.Helper()
	root := doc.Tree.RootNode()
	if root == nil {
		t.Errorf("parse root is nil for\n%s", src)
		return
	}
	if nodeContainsParseError(root) {
		t.Errorf("valid flexible heredoc source left ERROR/MISSING nodes; sexp = %s", root.ToSexp())
	}
}

func fhPoint(src string, offset int) Point {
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

func fhAssertRange(t *testing.T, label, src string, r Range, wantStart, wantEnd int) {
	t.Helper()
	if wantStart < 0 || wantEnd > len(src) || wantStart >= wantEnd {
		t.Fatalf("%s: invalid expected range [%d,%d) for %d-byte fixture", label, wantStart, wantEnd, len(src))
	}
	if int(r.StartByte) != wantStart || int(r.EndByte) != wantEnd {
		t.Errorf("%s range bytes = [%d,%d), want [%d,%d) (text %q, want %q)",
			label, r.StartByte, r.EndByte, wantStart, wantEnd, fhSafeSlice(src, int(r.StartByte), int(r.EndByte)), src[wantStart:wantEnd])
	}
	if want := fhPoint(src, wantStart); r.StartPoint != want {
		t.Errorf("%s start point = %+v, want %+v", label, r.StartPoint, want)
	}
	if want := fhPoint(src, wantEnd); r.EndPoint != want {
		t.Errorf("%s end point = %+v, want %+v", label, r.EndPoint, want)
	}
}

func fhSafeSlice(src string, start, end int) string {
	if start < 0 || end < start || end > len(src) {
		return fmt.Sprintf("<invalid [%d,%d) for len %d>", start, end, len(src))
	}
	return src[start:end]
}

func fhSpanInContext(t *testing.T, src, prefix, token, suffix string) (int, int) {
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

func fhSummary(symbols []Symbol) []string {
	out := make([]string, 0, len(symbols))
	for _, s := range symbols {
		out = append(out, fmt.Sprintf("%s %q [%d,%d)", s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte))
	}
	sort.Strings(out)
	return out
}

func fhFindOne(t *testing.T, symbols []Symbol, kind SymbolKind, name string) (Symbol, bool) {
	t.Helper()
	var matches []Symbol
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		t.Errorf("expected exactly one %s symbol %q, got %d; symbols=%v", kind, name, len(matches), fhSummary(symbols))
		return Symbol{}, false
	}
	return matches[0], true
}

func fhAssertSymbolAt(t *testing.T, src string, symbols []Symbol, kind SymbolKind, name, prefix, token, suffix string) (Symbol, bool) {
	t.Helper()
	start, end := fhSpanInContext(t, src, prefix, token, suffix)
	sym, ok := fhFindOne(t, symbols, kind, name)
	if !ok {
		return Symbol{}, false
	}
	fhAssertRange(t, fmt.Sprintf("%s %s", kind, name), src, sym.Range, start, end)
	return sym, true
}

func fhAssertUsageAt(t *testing.T, src string, symbols []Symbol, prefix, token, suffix, wantName string) {
	t.Helper()
	start, end := fhSpanInContext(t, src, prefix, token, suffix)
	var matches []Symbol
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if int(s.Range.StartByte) == start && int(s.Range.EndByte) == end {
			matches = append(matches, s)
		}
	}
	if len(matches) == 0 {
		t.Errorf("missing usage for %q at [%d,%d) (prefix %q, suffix %q); symbols=%v",
			token, start, end, prefix, suffix, fhSummary(symbols))
		return
	}
	if len(matches) != 1 {
		t.Errorf("expected exactly one usage at [%d,%d) for %q, got %d: %v",
			start, end, token, len(matches), fhSummary(symbols))
		return
	}
	usage := matches[0]
	fhAssertRange(t, fmt.Sprintf("usage %q", token), src, usage.Range, start, end)
	if usage.Name != wantName {
		t.Errorf("usage %q at [%d,%d) has name %q, want %q", token, start, end, usage.Name, wantName)
	}
}

func fhAssertResolvedUsageAt(t *testing.T, src string, doc *Document, symbols []Symbol, prefix, token, suffix, wantName string) {
	t.Helper()
	resolved := ResolveLocalUsageTypes(doc, symbols)
	fhAssertUsageAt(t, src, resolved, prefix, token, suffix, wantName)
}

func fhAssertNoForbiddenNames(t *testing.T, symbols []Symbol, forbiddenSubstrings ...string) {
	t.Helper()
	for _, s := range symbols {
		lower := strings.ToLower(s.Name)
		for _, bad := range forbiddenSubstrings {
			if strings.Contains(lower, strings.ToLower(bad)) {
				t.Errorf("extracted bogus symbol %s %q [%d,%d) matching forbidden %q; symbols=%v",
					s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte, bad, fhSummary(symbols))
			}
		}
	}
}

func TestFlexibleHeredocRecovery_ExpressionConcatAndFollowingDeclaration(t *testing.T) {
	const fixture = `<?php
namespace App;

class QueryBuilder {
    private string $table = 'users';

    public function select(string $type): string {
        $sql = __OPENER__
SELECT *
FROM users
SQL . ' ' . $this->buildColumnDefinition($type);
        return $sql;
    }

    /**
     * @return string
     */
    public function buildColumnDefinition(string $type) {
        return $type . $this->table;
    }
}
`

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<SQL", path: "flexible_heredoc_expression.php"},
		{name: "nowdoc", opener: "<<<'SQL'", path: "flexible_nowdoc_expression.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.Replace(fixture, "__OPENER__", variant.opener, 1)
			doc := fhParse(t, src, variant.path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\QueryBuilder`, "class ", "QueryBuilder", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindProperty, `App\QueryBuilder::$table`, "private string ", "$table", " =")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::select`, "function ", "select", "(")
			method, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::buildColumnDefinition`, "function ", "buildColumnDefinition", "(")
			if ok && method.ReturnType.String() != "string" {
				t.Errorf("following method PHPDoc return type = %q, want %q", method.ReturnType.String(), "string")
			}

			// Usages after the flexible closing line must point at original source bytes.
			fhAssertUsageAt(t, src, symbols, "$this->", "buildColumnDefinition", "($type)", `App\QueryBuilder::buildColumnDefinition`)
			fhAssertUsageAt(t, src, symbols, "return $type . $this->", "table", ";", "table")
			fhAssertResolvedUsageAt(t, src, doc, symbols, "return $type . $this->", "table", ";", `App\QueryBuilder::$table`)
		})
	}
}

func TestFlexibleHeredocRecovery_CallArgumentConcatAndHiddenPhpDoc(t *testing.T) {
	const fixture = `<?php
namespace App;

class Repository {
    private string $table = 'users';

    public function fetch(string $type): void {
        $this->execute(
            'SELECT ' . __OPENER__
SELECT *
FROM users
SQL . ' ' . $qb->buildColumnDefinition($type),
            $qb->projection()
        );
    }

    /**
     * @return string
     */
    public function hiddenDocAfterHeredoc() {
        return $this->table;
    }

    private function execute(string ...$args): void {}
}
`

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<SQL", path: "flexible_heredoc_call_arg.php"},
		{name: "nowdoc", opener: "<<<'SQL'", path: "flexible_nowdoc_call_arg.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.Replace(fixture, "__OPENER__", variant.opener, 1)
			doc := fhParse(t, src, variant.path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\Repository`, "class ", "Repository", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindProperty, `App\Repository::$table`, "private string ", "$table", " =")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Repository::fetch`, "function ", "fetch", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Repository::execute`, "function ", "execute", "(")
			hidden, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Repository::hiddenDocAfterHeredoc`, "function ", "hiddenDocAfterHeredoc", "(")
			if ok && hidden.ReturnType.String() != "string" {
				t.Errorf("hidden PHPDoc return type = %q, want %q", hidden.ReturnType.String(), "string")
			}

			// Surrounding call target, heredoc continuation calls, and following member
			// usage all keep exact original spans.
			fhAssertUsageAt(t, src, symbols, "$this->", "execute", "(", `App\Repository::execute`)
			fhAssertUsageAt(t, src, symbols, "$qb->", "buildColumnDefinition", "($type)", "buildColumnDefinition")
			fhAssertUsageAt(t, src, symbols, "$qb->", "projection", "()", "projection")
			fhAssertUsageAt(t, src, symbols, "return $this->", "table", ";", "table")
			fhAssertResolvedUsageAt(t, src, doc, symbols, "return $this->", "table", ";", `App\Repository::$table`)
		})
	}
}

// TestFlexibleHeredocRecovery_CleanParseSwallowRecovered covers the corpus
// regression where a valid flexible `.` closer is followed later in the file
// by an ordinary valid heredoc/nowdoc closer. tree-sitter skips the `.` closer,
// treats all intervening code as heredoc body, and ends the heredoc at the
// later ordinary closer. The resulting tree has no ERROR/MISSING nodes, so
// recovery must not depend on parse errors being present: the swallowed
// declaration, its PHPDoc metadata, and every continuation usage must still be
// recovered at their original source ranges.
func TestFlexibleHeredocRecovery_CleanParseSwallowRecovered(t *testing.T) {
	const fixture = `<?php
namespace App;

class QueryBuilder {
    private string $table = 'users';

    public function build(string $type): string {
        $this->replaceQuotes(
            __OPENER__
ALTER TABLE [[table]] ADD [[column]]
SQL . ' ' . $this->buildColumnDefinition($type),
        );
        return 'built';
    }

    /**
     * @return string
     */
    public function swallowedAfterFlexibleCloser() {
        return $this->tail();
    }

    public function later(string $type): string {
        return $this->replaceQuotes(
            __OPENER__
ALTER TABLE other
SQL,
            $this->table,
        );
    }

    private function replaceQuotes(string ...$args): string { return ''; }
    private function buildColumnDefinition(string $type): string { return $type; }
    public function tail(): string { return $this->table; }
}
`

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<SQL", path: "flexible_heredoc_clean_swallow.php"},
		{name: "nowdoc", opener: "<<<'SQL'", path: "flexible_nowdoc_clean_swallow.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.ReplaceAll(fixture, "__OPENER__", variant.opener)
			doc := fhParse(t, src, variant.path)

			// The baseline tree is already error-free: the failure this test
			// guards against is swallowed declarations, not parse errors.
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\QueryBuilder`, "class ", "QueryBuilder", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindProperty, `App\QueryBuilder::$table`, "private string ", "$table", " =")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::build`, "function ", "build", "(")
			swallowed, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::swallowedAfterFlexibleCloser`, "function ", "swallowedAfterFlexibleCloser", "(")
			if ok && swallowed.ReturnType.String() != "string" {
				t.Errorf("swallowed method PHPDoc return type = %q, want %q", swallowed.ReturnType.String(), "string")
			}
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::later`, "function ", "later", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::replaceQuotes`, "function ", "replaceQuotes", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::buildColumnDefinition`, "function ", "buildColumnDefinition", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\QueryBuilder::tail`, "function ", "tail", "(")

			// Usages surrounding the flexible closer, inside the swallowed
			// method, and after the later ordinary closer all keep exact
			// original source spans and names.
			fhAssertUsageAt(t, src, symbols, "\n        $this->", "replaceQuotes", "(\n            "+variant.opener, `App\QueryBuilder::replaceQuotes`)
			fhAssertUsageAt(t, src, symbols, "SQL . ' ' . $this->", "buildColumnDefinition", "($type)", `App\QueryBuilder::buildColumnDefinition`)
			fhAssertUsageAt(t, src, symbols, "return $this->", "tail", "();", `App\QueryBuilder::tail`)
			fhAssertUsageAt(t, src, symbols, "return $this->", "replaceQuotes", "(\n            "+variant.opener, `App\QueryBuilder::replaceQuotes`)
			fhAssertUsageAt(t, src, symbols, "SQL,\n            $this->", "table", ",", "table")
			fhAssertResolvedUsageAt(t, src, doc, symbols, "SQL,\n            $this->", "table", ",", `App\QueryBuilder::$table`)
			fhAssertUsageAt(t, src, symbols, "function tail(): string { return $this->", "table", "; }", "table")
			fhAssertResolvedUsageAt(t, src, doc, symbols, "function tail(): string { return $this->", "table", "; }", `App\QueryBuilder::$table`)
		})
	}
}

func TestFlexibleHeredocRecovery_NoSpaceChainsInTwoHeredocs(t *testing.T) {
	const filePath = "flexible_heredoc_nospace.php"
	const src = `<?php
namespace App;

class Renderer {
    public function render(): string {
        $line = <<<PHP
first body
PHP.$this->whitespacesConfig->getLineEnding();
        return $line;
    }

    public function between(): string {
        return $this->middleConfig->getMiddle();
    }

    public function format(): string {
        $parts = [
            <<<'EOD'
second body
EOD."\n",
            'tail',
        ];
        $suffix = $this->tailConfig->getSuffix();
        return $suffix;
    }

    /**
     * @return string
     */
    public function after() {
        return $this->afterConfig->getAfter();
    }
}
`

	doc := fhParse(t, src, filePath)
	fhAssertCleanParse(t, doc, src)
	symbols := fhExtract(t, doc, src)

	fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\Renderer`, "class ", "Renderer", " {")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Renderer::render`, "function ", "render", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Renderer::between`, "function ", "between", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Renderer::format`, "function ", "format", "(")
	after, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Renderer::after`, "function ", "after", "(")
	if ok && after.ReturnType.String() != "string" {
		t.Errorf("method after docblock ReturnType = %q, want %q", after.ReturnType.String(), "string")
	}

	// First affected heredoc: immediate `.` after closing label.
	fhAssertUsageAt(t, src, symbols, "$this->", "whitespacesConfig", "->", "whitespacesConfig")
	fhAssertUsageAt(t, src, symbols, "$this->whitespacesConfig->", "getLineEnding", "()", "getLineEnding")

	// Code between the two affected heredocs must not be swallowed.
	fhAssertUsageAt(t, src, symbols, "$this->", "middleConfig", "->", "middleConfig")
	fhAssertUsageAt(t, src, symbols, "$this->middleConfig->", "getMiddle", "()", "getMiddle")

	// Second affected nowdoc: immediate `.` followed by a quoted string and comma.
	fhAssertUsageAt(t, src, symbols, "$this->", "tailConfig", "->", "tailConfig")
	fhAssertUsageAt(t, src, symbols, "$this->tailConfig->", "getSuffix", "()", "getSuffix")

	// Code after both closers remains recoverable.
	fhAssertUsageAt(t, src, symbols, "$this->", "afterConfig", "->", "afterConfig")
	fhAssertUsageAt(t, src, symbols, "$this->afterConfig->", "getAfter", "()", "getAfter")
}

func TestFlexibleHeredocRecovery_IndentedCloserNamespaceResolution(t *testing.T) {
	fixture := "<?php\n" +
		"namespace Vendor\\Package;\n\n" +
		"use Vendor\\Package\\Concerns\\Loggable;\n\n" +
		"class Worker {\n" +
		"    use Loggable;\n\n" +
		"    public function before(): void {\n" +
		"        $this->prepare();\n" +
		"    }\n\n" +
		"    public function build(): string {\n" +
		"        $sql = __OPENER__\n" +
		"            SELECT *\n" +
		"            FROM items\n" +
		"            SQL . $this->tail();\n" +
		"        return $sql;\n" +
		"    }\n\n" +
		"    /**\n" +
		"     * @return string\n" +
		"     */\n" +
		"    public function tail() {\n" +
		"        $helper = new WorkerHelper();\n" +
		"        $this->record($helper);\n" +
		"        return 'done';\n" +
		"    }\n\n" +
		"    public function after(): void {\n" +
		"        $this->tail();\n" +
		"    }\n" +
		"}\n"

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<SQL", path: "flexible_heredoc_indented_namespace.php"},
		{name: "nowdoc", opener: "<<<'SQL'", path: "flexible_nowdoc_indented_namespace.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.Replace(fixture, "__OPENER__", variant.opener, 1)
			doc := fhParse(t, src, variant.path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `Vendor\Package\Worker`, "class ", "Worker", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Vendor\Package\Worker::before`, "function ", "before", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Vendor\Package\Worker::build`, "function ", "build", "(")
			tail, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Vendor\Package\Worker::tail`, "function ", "tail", "(")
			if ok && tail.ReturnType.String() != "string" {
				t.Errorf("tail PHPDoc return type = %q, want %q", tail.ReturnType.String(), "string")
			}
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `Vendor\Package\Worker::after`, "function ", "after", "(")

			// Namespace-qualified declarations/usages before and after the indent-flexible closer.
			fhAssertUsageAt(t, src, symbols, "$this->", "prepare", "()", `Vendor\Package\Worker::prepare`)
			fhAssertUsageAt(t, src, symbols, "SQL . $this->", "tail", "()", `Vendor\Package\Worker::tail`)
			fhAssertUsageAt(t, src, symbols, "new ", "WorkerHelper", "()", `Vendor\Package\WorkerHelper`)
			fhAssertUsageAt(t, src, symbols, "$this->", "record", "(", `Vendor\Package\Worker::record`)
			fhAssertUsageAt(t, src, symbols, "public function after(): void {\n        $this->", "tail", "()", `Vendor\Package\Worker::tail`)
		})
	}
}

func TestFlexibleHeredocRecovery_SupportedDelimitersPositiveControl(t *testing.T) {
	const fixture = `<?php
namespace App;

class Standard {
    public function run(): void {
        $semicolon = __OPENER__
semicolon body
DOC;
        $items = [
            __OPENER__
item body
DOC,
            'second',
        ];
        $this->consume(__OPENER__
paren body
DOC);
        $this->after();
    }

    public function consume(string ...$values): void {}
    public function after(): void {}
}
`

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<DOC", path: "flexible_heredoc_supported_delimiters.php"},
		{name: "nowdoc", opener: "<<<'DOC'", path: "flexible_nowdoc_supported_delimiters.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.ReplaceAll(fixture, "__OPENER__", variant.opener)
			doc := fhParse(t, src, variant.path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\Standard`, "class ", "Standard", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Standard::run`, "function ", "run", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Standard::consume`, "function ", "consume", "(")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Standard::after`, "function ", "after", "(")

			fhAssertUsageAt(t, src, symbols, "$this->", "consume", "("+variant.opener, `App\Standard::consume`)
			fhAssertUsageAt(t, src, symbols, "$this->", "after", "()", `App\Standard::after`)
		})
	}
}

func TestFlexibleHeredocRecovery_BodyIsolation(t *testing.T) {
	// Body text deliberately avoids `$` interpolation triggers: inside a real
	// heredoc an interpolated member access (`$obj->x()`) is legitimate parser
	// output, so only non-interpolated PHP-looking text can prove isolation.
	body := "class FakeBodyClass {}\n" +
		"function fakeBodyFunction(): void {}\n" +
		"use Vendor\\FakeBodyImport;\n" +
		"/** @return \\Vendor\\FakeBodyDoc */\n" +
		"public function fakeBodyMethod(): void {}\n" +
		"FakeCall::fakeBodyStaticCall();\n" +
		"<<<NESTED\n" +
		"NESTED\n"

	cases := []struct {
		name   string
		opener string
	}{
		{name: "heredoc", opener: "<<<BODY\n"},
		{name: "nowdoc", opener: "<<<'BODY'\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := "flexible_heredoc_body_isolation_" + tc.name + ".php"
			const suffix = "BODY.$this->realCall();\n" +
				"        return $sql;\n" +
				"    }\n\n" +
				"    /**\n" +
				"     * @return string\n" +
				"     */\n" +
				"    public function realAfter() {\n" +
				"        return $this->realProperty->realMethod();\n" +
				"    }\n" +
				"}\n"
			src := "<?php\n" +
				"namespace App;\n\n" +
				"class Isolated {\n" +
				"    public function render(): string {\n" +
				"        $sql = " + tc.opener +
				body +
				suffix

			doc := fhParse(t, src, path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\Isolated`, "class ", "Isolated", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Isolated::render`, "function ", "render", "(")
			realAfter, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Isolated::realAfter`, "function ", "realAfter", "(")
			if ok && realAfter.ReturnType.String() != "string" {
				t.Errorf("realAfter PHPDoc ReturnType = %q, want %q", realAfter.ReturnType.String(), "string")
			}

			// Only real code after the closing line yields declarations/usages: the
			// declarations, imports, docblock, fake heredoc markers and plain
			// PHP-looking text inside the body must not leak.
			fhAssertNoForbiddenNames(t, symbols, "fakebody", "fakestatic", "nested", "fakebodyimport", "fakebodydoc")
			fhAssertUsageAt(t, src, symbols, "BODY.$this->", "realCall", "()", `App\Isolated::realCall`)
			fhAssertUsageAt(t, src, symbols, "return $this->", "realProperty", "->", "realProperty")
			fhAssertUsageAt(t, src, symbols, "$this->realProperty->", "realMethod", "()", "realMethod")

			// PHPDoc usage extraction must likewise ignore the fake docblock in
			// the body and retain the real docblock on the following method.
			for _, usage := range ExtractPhpDocUsageSymbols(doc) {
				if strings.Contains(strings.ToLower(usage.Name), "fakebody") {
					t.Errorf("fake PHPDoc usage leaked from heredoc body: %s %q [%d,%d)",
						usage.Kind, usage.Name, usage.Range.StartByte, usage.Range.EndByte)
				}
			}

			// Raw byte scanners see original source: fake PHPDoc text inside the
			// body is still body, but the real PHPDoc after the closer is live, and
			// the flexible closing label does not truncate scanning for the file.
			fakeDocStart := strings.Index(src, "/** @return \\Vendor\\FakeBodyDoc */")
			realDocTypeText := "@return string"
			realDocTypeStart := strings.Index(src, realDocTypeText)
			if fakeDocStart < 0 || realDocTypeStart < 0 {
				t.Fatalf("fixture missing expected docblock markers (fake=%d, real=%d)", fakeDocStart, realDocTypeStart)
			}
			realTypeOffset := realDocTypeStart + strings.Index(realDocTypeText, "string")
			if IsOffsetInsidePhpDoc(doc.Content, fakeDocStart+3) {
				t.Errorf("raw PHPDoc scanner treated fake docblock inside heredoc body as real at offset %d", fakeDocStart)
			}
			if !IsOffsetInsidePhpDoc(doc.Content, realTypeOffset) {
				t.Errorf("raw PHPDoc scanner missed real docblock after flexible closer at offset %d", realTypeOffset)
			}
			ranges := FindPhpDocTypeRanges(doc.Content)
			foundRealString := false
			for _, r := range ranges {
				if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
					t.Errorf("FindPhpDocTypeRanges returned invalid range [%d,%d) for %d-byte source", r.Start, r.End, len(src))
					continue
				}
				text := src[r.Start:r.End]
				if strings.Contains(strings.ToLower(text), "fakebody") {
					t.Errorf("raw PHPDoc type scanner emitted fake body type %q at [%d,%d)", text, r.Start, r.End)
				}
				if r.Start == realTypeOffset && text == "string" {
					foundRealString = true
				}
			}
			if !foundRealString {
				t.Errorf("FindPhpDocTypeRanges did not find real %q type at offset %d; ranges=%+v", "string", realTypeOffset, ranges)
			}
		})
	}
}

// TestFlexibleHeredocRecovery_MalformedClosersStayConservative guards against
// over-recovery: a malformed closing line must never be classified as a valid
// flexible heredoc closer, so the file must stay a syntax-error document and no
// recovery step may fabricate the declarations that follow the unterminated
// body. Partial usages inside a syntax-error document are existing parser
// policy and are intentionally not asserted against here.
func TestFlexibleHeredocRecovery_MalformedClosersStayConservative(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		fakeLine    string
		bodyMarker  string
		opener      string
		openerLabel string
		swallowed   []string
	}{
		{
			name: "non-matching closing label",
			src: `<?php
namespace App;

class MalformedNonMatching {
    public function run(): void {
        $sql = <<<SQL
SELECT 1
OTHER . $this->fakeNonMatchingCall();
    }

    public function swallowedNonMatching(): void {
        $this->fakeAfterNonMatching();
    }
}
`,
			fakeLine:    "OTHER . $this->fakeNonMatchingCall();",
			bodyMarker:  "SELECT 1",
			openerLabel: "SQL",
			swallowed:   []string{"swallowedNonMatching"},
		},
		{
			name: "closing label followed by identifier character",
			src: `<?php
namespace App;

class MalformedPrefix {
    public function run(): void {
        $sql = <<<SQL
SELECT 1
SQLite . $this->fakePrefixCall();
    }

    public function swallowedPrefix(): void {
        $this->fakeAfterPrefix();
    }
}
`,
			fakeLine:    "SQLite . $this->fakePrefixCall();",
			bodyMarker:  "SELECT 1",
			openerLabel: "SQL",
			swallowed:   []string{"swallowedPrefix"},
		},
		{
			name: "nowdoc non-matching closing label",
			src: `<?php
namespace App;

class MalformedNowdocNonMatching {
    public function run(): void {
        $sql = <<<'SQL'
SELECT 1
OTHER . $this->fakeNowdocNonMatchingCall();
    }

    public function swallowedNowdocNonMatching(): void {
        $this->fakeAfterNowdocNonMatching();
    }
}
`,
			fakeLine:    "OTHER . $this->fakeNowdocNonMatchingCall();",
			bodyMarker:  "SELECT 1",
			opener:      "<<<'SQL'",
			openerLabel: "SQL",
			swallowed:   []string{"swallowedNowdocNonMatching"},
		},
		{
			name: "nowdoc closing label followed by identifier character",
			src: `<?php
namespace App;

class MalformedNowdocPrefix {
    public function run(): void {
        $sql = <<<'SQL'
SELECT 1
SQLite . $this->fakeNowdocPrefixCall();
    }

    public function swallowedNowdocPrefix(): void {
        $this->fakeAfterNowdocPrefix();
    }
}
`,
			fakeLine:    "SQLite . $this->fakeNowdocPrefixCall();",
			bodyMarker:  "SELECT 1",
			opener:      "<<<'SQL'",
			openerLabel: "SQL",
			swallowed:   []string{"swallowedNowdocPrefix"},
		},
		{
			name: "unterminated nowdoc without closing label",
			src: `<?php
namespace App;

class MalformedUnterminatedNowdoc {
    public function run(): void {
        $sql = <<<'SQL'
SELECT 1
        $this->fakeUnterminatedNowdocCall();
    }

    public function swallowedUnterminatedNowdoc(): void {
        $this->fakeAfterUnterminatedNowdoc();
    }
}
`,
			fakeLine:    "$this->fakeUnterminatedNowdocCall();",
			bodyMarker:  "SELECT 1",
			opener:      "<<<'SQL'",
			openerLabel: "SQL",
			swallowed:   []string{"swallowedUnterminatedNowdoc"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := fhParse(t, tc.src, "flexible_heredoc_malformed.php")
			symbols := fhExtract(t, doc, tc.src)

			// The malformed line must not be accepted as a closer, so the parse
			// stays broken instead of recovering into a clean document.
			if root := doc.Tree.RootNode(); root == nil || !nodeContainsParseError(root) {
				t.Errorf("malformed heredoc (false closer %q) was recovered as a clean parse", tc.fakeLine)
			}

			// Recovery must not fabricate declarations out of the unterminated
			// heredoc region, and the valid-looking method that follows the body
			// must not appear as a recovered symbol.
			bodyStart := strings.Index(tc.src, tc.bodyMarker)
			if bodyStart < 0 {
				t.Fatalf("fixture missing body marker %q", tc.bodyMarker)
			}
			for _, s := range symbols {
				if s.Kind != SymbolKindUsage && int(s.Range.StartByte) >= bodyStart {
					t.Errorf("malformed heredoc fabricated declaration %s %q at [%d,%d) from body text starting at %d; symbols=%v",
						s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte, bodyStart, fhSummary(symbols))
				}
			}
			fhAssertNoForbiddenNames(t, symbols, tc.swallowed...)

			// The raw heredoc scanner must not treat either malformed line as a
			// closing label; an unterminated heredoc consumes through EOF.
			openerText := tc.opener
			if openerText == "" {
				openerText = "<<<" + tc.openerLabel
			}
			opener := strings.Index(tc.src, openerText)
			if opener < 0 {
				t.Fatalf("fixture missing opener %q", openerText)
			}
			if got := skipPHPHeredoc([]byte(tc.src), opener); got != len(tc.src) {
				t.Errorf("skipPHPHeredoc stopped at offset %d, want EOF %d; false close line %q would be a wrong terminator",
					got, len(tc.src), tc.fakeLine)
			}
			t.Logf("baseline partial-parse symbols retained: %v", fhSummary(symbols))
		})
	}
}

// TestFlexibleHeredocRecovery_NonHeredocLookalikesIgnored pins that heredoc
// lookalike text in inline HTML, PHP strings, comments and attributes never
// participates in flexible-heredoc lexical scanning or recovery. The fixture
// includes a fake `SQL .` dot-close line followed by real code/declarations in
// each context so any recovery triggered from a lookalike would swallow or
// corrupt the following real declarations and usages.
func TestFlexibleHeredocRecovery_NonHeredocLookalikesIgnored(t *testing.T) {
	const src = `<?php
namespace App;

class LookalikeSource {
    public function singleQuotedString(): void {
        $text = 'raw start
<<<SQL
SELECT 1
SQL . fakeSingleBogus();
SQL . fakeSingleClose();
';
        $this->realAfterSingle();
    }

    public function doubleQuotedString(): void {
        $text = "raw start
<<<'SQL'
SELECT 2
SQL . fakeDoubleBogus();
SQL . fakeDoubleClose();
";
        $this->realAfterDouble();
    }

    public function comments(): void {
        // <<<SQL
        // SELECT 3
        // SQL . fakeLineCommentBogus();
        /* <<<'SQL'
        SELECT 4
        SQL . fakeBlockCommentBogus();
        */
        $this->realAfterComments();
    }

    #[Deprecated('<<<SQL
SELECT 5
SQL . fakeAttributeBogus();
')]
    public function withAttribute(): void {
        $this->realAfterAttribute();
    }

    public function realAfterSingle(): void {}
    public function realAfterDouble(): void {}
    public function realAfterComments(): void {}
    public function realAfterAttribute(): void {}
}
?>
<div>
<<<SQL
SELECT 6
SQL . fakeInlineBogus();
</div>
<?php

class AfterInlineHtml {
    public function run(): void {
        $this->realAfterInline();
    }

    public function realAfterInline(): void {}
}
`

	doc := fhParse(t, src, "flexible_heredoc_lookalikes.php")
	fhAssertCleanParse(t, doc, src)

	if closers := findFlexibleHeredocClosers([]byte(src)); len(closers) != 0 {
		t.Errorf("lexical flexible heredoc scan reported %d candidate(s) from non-heredoc lookalikes: %+v", len(closers), closers)
	}

	symbols := fhExtract(t, doc, src)
	fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\LookalikeSource`, "class ", "LookalikeSource", " {")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::singleQuotedString`, "function ", "singleQuotedString", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::doubleQuotedString`, "function ", "doubleQuotedString", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::comments`, "function ", "comments", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::withAttribute`, "function ", "withAttribute", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::realAfterSingle`, "function ", "realAfterSingle", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::realAfterDouble`, "function ", "realAfterDouble", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::realAfterComments`, "function ", "realAfterComments", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\LookalikeSource::realAfterAttribute`, "function ", "realAfterAttribute", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\AfterInlineHtml`, "class ", "AfterInlineHtml", " {")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\AfterInlineHtml::run`, "function ", "run", "(")
	fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\AfterInlineHtml::realAfterInline`, "function ", "realAfterInline", "(")

	fhAssertUsageAt(t, src, symbols, "        $this->", "realAfterSingle", "();", `App\LookalikeSource::realAfterSingle`)
	fhAssertUsageAt(t, src, symbols, "        $this->", "realAfterDouble", "();", `App\LookalikeSource::realAfterDouble`)
	fhAssertUsageAt(t, src, symbols, "        $this->", "realAfterComments", "();", `App\LookalikeSource::realAfterComments`)
	fhAssertUsageAt(t, src, symbols, "        $this->", "realAfterAttribute", "();", `App\LookalikeSource::realAfterAttribute`)
	fhAssertUsageAt(t, src, symbols, "        $this->", "realAfterInline", "();", `App\AfterInlineHtml::realAfterInline`)

	fhAssertNoForbiddenNames(t, symbols, "fake", "select", "sql")
}

func TestFlexibleHeredocRecovery_CRLFValidCloser(t *testing.T) {
	const fixture = "<?php\r\n" +
		"namespace App;\r\n\r\n" +
		"class Crlf {\r\n" +
		"    public function build(): string {\r\n" +
		"        $sql = __OPENER__\r\n" +
		"SELECT 1\r\n" +
		"SQL . $this->tail();\r\n" +
		"        return $sql;\r\n" +
		"    }\r\n\r\n" +
		"    /** @return string */\r\n" +
		"    public function tail() {\r\n" +
		"        return 'ok';\r\n" +
		"    }\r\n" +
		"}\r\n"

	for _, variant := range []struct {
		name   string
		opener string
		path   string
	}{
		{name: "heredoc", opener: "<<<SQL", path: "flexible_heredoc_crlf.php"},
		{name: "nowdoc", opener: "<<<'SQL'", path: "flexible_nowdoc_crlf.php"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			src := strings.Replace(fixture, "__OPENER__", variant.opener, 1)
			doc := fhParse(t, src, variant.path)
			fhAssertCleanParse(t, doc, src)
			symbols := fhExtract(t, doc, src)

			fhAssertSymbolAt(t, src, symbols, SymbolKindClass, `App\Crlf`, "class ", "Crlf", " {")
			fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Crlf::build`, "function ", "build", "(")
			tail, ok := fhAssertSymbolAt(t, src, symbols, SymbolKindMethod, `App\Crlf::tail`, "function ", "tail", "(")
			if ok && tail.ReturnType.String() != "string" {
				t.Errorf("CRLF fixture tail PHPDoc ReturnType = %q, want %q", tail.ReturnType.String(), "string")
			}
			fhAssertUsageAt(t, src, symbols, "SQL . $this->", "tail", "()", `App\Crlf::tail`)
		})
	}
}
