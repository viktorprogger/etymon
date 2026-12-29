package analysis

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"testing"
)

// Regression tests for audit R5: PHPDoc usage coverage for accepted
// callable/Closure signatures and legacy array-shape type expressions, while
// quoted literals, prose cleanup, and malformed shapes stay excluded.

type r5ExpectedUsage struct {
	name string
	span string
}

type r5ExpectedEdit struct {
	oldFull          string
	newFull          string
	wantSpans        []string
	wantTexts        []string
	wantAfterContain []string
}

type r5Case struct {
	name           string
	src            string
	wantRanges     []string
	wantUsages     []r5ExpectedUsage
	edits          []r5ExpectedEdit
	metaSymbol     string
	wantReturnType *string
	wantParamTypes *string
}

type r5RangeRow struct {
	start int
	end   int
	text  string
}

type r5UsageRow struct {
	name  string
	span  string
	start int
	end   int
}

func r5Ptr(s string) *string {
	return &s
}

func r5LineCol(content []byte, off int) (int, int) {
	if off < 0 {
		off = 0
	}
	if off > len(content) {
		off = len(content)
	}
	before := content[:off]
	line := bytes.Count(before, []byte("\n"))
	col := off
	if lastNL := bytes.LastIndexByte(before, '\n'); lastNL >= 0 {
		col = off - lastNL - 1
	}
	return line, col
}

func r5InsideQuotedLiteral(content []byte, off int) bool {
	var quote byte
	for i := 0; i < off && i < len(content); {
		c := content[i]
		if quote == 0 {
			if c == '\'' || c == '"' {
				quote = c
			}
			i++
			continue
		}
		if c == '\\' {
			i += 2
			continue
		}
		if c == quote {
			quote = 0
		}
		i++
	}
	return quote != 0
}

func r5RangeRows(t *testing.T, src []byte) []r5RangeRow {
	t.Helper()
	ranges := FindPhpDocTypeRanges(src)
	rows := make([]r5RangeRow, 0, len(ranges))
	for i, r := range ranges {
		if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
			t.Fatalf("FindPhpDocTypeRanges returned invalid range [%d,%d) for content length %d", r.Start, r.End, len(src))
		}
		if i > 0 && r.Start < rows[i-1].end {
			t.Fatalf("FindPhpDocTypeRanges returned overlapping/unsorted ranges: %#v before [%d,%d)", rows[i-1], r.Start, r.End)
		}
		rows = append(rows, r5RangeRow{start: r.Start, end: r.End, text: string(src[r.Start:r.End])})
	}
	return rows
}

func r5UsageRows(t *testing.T, src []byte) []r5UsageRow {
	t.Helper()
	doc, err := Parse(context.Background(), src, "r5_phpdoc_usage.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})

	usages := ExtractPhpDocUsageSymbols(doc)
	rows := make([]r5UsageRow, 0, len(usages))
	for _, usage := range usages {
		start, end := int(usage.Range.StartByte), int(usage.Range.EndByte)
		if start < 0 || end > len(src) || start >= end {
			t.Fatalf("PHPDoc usage %q has invalid range [%d,%d) for content length %d", usage.Name, start, end, len(src))
		}
		wantSL, wantSC := r5LineCol(src, start)
		wantEL, wantEC := r5LineCol(src, end)
		if usage.Range.StartPoint.Row != wantSL || usage.Range.StartPoint.Column != wantSC {
			t.Errorf("PHPDoc usage %q start point = (%d,%d), want (%d,%d)", usage.Name, usage.Range.StartPoint.Row, usage.Range.StartPoint.Column, wantSL, wantSC)
		}
		if usage.Range.EndPoint.Row != wantEL || usage.Range.EndPoint.Column != wantEC {
			t.Errorf("PHPDoc usage %q end point = (%d,%d), want (%d,%d)", usage.Name, usage.Range.EndPoint.Row, usage.Range.EndPoint.Column, wantEL, wantEC)
		}
		rows = append(rows, r5UsageRow{
			name:  usage.Name,
			span:  string(src[start:end]),
			start: start,
			end:   end,
		})
	}
	return rows
}

func r5SameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func r5ApplyEdits(src []byte, edits []PhpDocEdit) string {
	ordered := append([]PhpDocEdit(nil), edits...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Start > ordered[j].Start })
	out := append([]byte(nil), src...)
	for _, edit := range ordered {
		out = append(append(append([]byte(nil), out[:edit.Start]...), edit.Text...), out[edit.End:]...)
	}
	return string(out)
}

func r5RangesContain(rows []r5RangeRow, start, end int) bool {
	for _, r := range rows {
		if start >= r.start && end <= r.end {
			return true
		}
	}
	return false
}

func r5AssertRangePositions(t *testing.T, src []byte, rows []r5RangeRow, wantTexts []string) {
	t.Helper()
	cursor := 0
	for i, row := range rows {
		idx := strings.Index(string(src[cursor:]), wantTexts[i])
		if idx < 0 {
			t.Fatalf("expected range text %q not found in fixture after offset %d", wantTexts[i], cursor)
		}
		wantStart := cursor + idx
		wantEnd := wantStart + len(wantTexts[i])
		if row.start != wantStart || row.end != wantEnd {
			t.Errorf("range %q = [%d,%d), want [%d,%d)", row.text, row.start, row.end, wantStart, wantEnd)
		}
		cursor = wantEnd
	}
}

func r5CheckCase(t *testing.T, tc r5Case) {
	t.Helper()
	src := []byte(tc.src)

	if tc.metaSymbol != "" {
		syms := r5ExtractSymbols(t, tc.src)
		sym, ok := syms[tc.metaSymbol]
		if !ok {
			t.Fatalf("symbol %q not found", tc.metaSymbol)
		}
		if tc.wantReturnType != nil && sym.ReturnType.String() != *tc.wantReturnType {
			t.Errorf("%s ReturnType = %q, want %q", tc.metaSymbol, sym.ReturnType.String(), *tc.wantReturnType)
		}
		if tc.wantParamTypes != nil && sym.ParamTypes != *tc.wantParamTypes {
			t.Errorf("%s ParamTypes = %q, want %q", tc.metaSymbol, sym.ParamTypes, *tc.wantParamTypes)
		}
	}

	rangeRows := r5RangeRows(t, src)
	gotRangeTexts := make([]string, len(rangeRows))
	for i, row := range rangeRows {
		gotRangeTexts[i] = row.text
	}
	if !r5SameStrings(gotRangeTexts, tc.wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", gotRangeTexts, tc.wantRanges)
	} else {
		r5AssertRangePositions(t, src, rangeRows, tc.wantRanges)
	}

	usageRows := r5UsageRows(t, src)
	if len(usageRows) != len(tc.wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", usageRows, tc.wantUsages)
	} else {
		for i, usage := range usageRows {
			want := tc.wantUsages[i]
			if usage.name != want.name || usage.span != want.span {
				t.Errorf("usage[%d] = {name:%q span:%q}, want {name:%q span:%q}", i, usage.name, usage.span, want.name, want.span)
			}
		}
	}
	for _, usage := range usageRows {
		if !r5RangesContain(rangeRows, usage.start, usage.end) {
			t.Errorf("PHPDoc usage %q [%d,%d)=%q is outside accepted type ranges %+v", usage.name, usage.start, usage.end, usage.span, rangeRows)
		}
		if r5InsideQuotedLiteral(src, usage.start) {
			t.Errorf("PHPDoc usage %q [%d,%d)=%q begins inside a quoted literal", usage.name, usage.start, usage.end, usage.span)
		}
	}

	for _, ep := range tc.edits {
		edits := FindPhpDocEditsForSymbol(src, ep.oldFull, ep.newFull)
		gotSpans := make([]string, len(edits))
		gotTexts := make([]string, len(edits))
		for i, edit := range edits {
			if edit.Start < 0 || edit.End > len(src) || edit.Start >= edit.End {
				t.Fatalf("FindPhpDocEditsForSymbol(%q) returned invalid edit [%d,%d)", ep.oldFull, edit.Start, edit.End)
			}
			gotSpans[i] = string(src[edit.Start:edit.End])
			gotTexts[i] = edit.Text
			if !r5RangesContain(rangeRows, edit.Start, edit.End) {
				t.Errorf("edit for %q [%d,%d)=%q is outside accepted type ranges %+v", ep.oldFull, edit.Start, edit.End, gotSpans[i], rangeRows)
			}
			if r5InsideQuotedLiteral(src, edit.Start) {
				t.Errorf("edit for %q [%d,%d)=%q begins inside a quoted literal", ep.oldFull, edit.Start, edit.End, gotSpans[i])
			}
			matchedUsage := false
			for _, usage := range usageRows {
				if usage.start == edit.Start && usage.end == edit.End && usage.name == ep.oldFull {
					matchedUsage = true
					break
				}
			}
			if !matchedUsage {
				t.Errorf("edit for %q [%d,%d) has no matching PHPDoc usage at the same position with resolved name %q", ep.oldFull, edit.Start, edit.End, ep.oldFull)
			}
		}
		if !r5SameStrings(gotSpans, ep.wantSpans) || !r5SameStrings(gotTexts, ep.wantTexts) {
			t.Errorf("FindPhpDocEditsForSymbol(%q -> %q) = spans %q texts %q, want spans %q texts %q", ep.oldFull, ep.newFull, gotSpans, gotTexts, ep.wantSpans, ep.wantTexts)
		}
		if len(ep.wantAfterContain) > 0 {
			applied := r5ApplyEdits(src, edits)
			for _, want := range ep.wantAfterContain {
				if !strings.Contains(applied, want) {
					t.Errorf("after edits for %q -> %q, expected source to contain %q:\n%s", ep.oldFull, ep.newFull, want, applied)
				}
			}
		}
	}
}

func r5CheckMatrix(t *testing.T, cases []r5Case) {
	t.Helper()
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			r5CheckCase(t, tc)
		})
	}
}

func r5ExtractSymbols(t *testing.T, src string) map[string]Symbol {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "r5_phpdoc_symbols.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	byName := make(map[string]Symbol, len(symbols))
	for _, sym := range symbols {
		byName[sym.Name] = sym
	}
	return byName
}

func TestR5LegacyArrayShapeUsageCoverage(t *testing.T) {
	r5CheckMatrix(t, []r5Case{
		{
			name: "token model shape emits only value class",
			src: `<?php
namespace App\Db;
use RealForce\Token\Models\TokenModel;

/**
 * @return array('data' => TokenModel[], 'total' => int)
 */
function tokenRows() {}
`,
			wantRanges: []string{`array('data' => TokenModel[], 'total' => int)`},
			wantUsages: []r5ExpectedUsage{
				{name: `RealForce\Token\Models\TokenModel`, span: "TokenModel"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `RealForce\Token\Models\TokenModel`,
					newFull:          `RealForce\Token\Models\TokenModel2`,
					wantSpans:        []string{"TokenModel"},
					wantTexts:        []string{"TokenModel2"},
					wantAfterContain: []string{`array('data' => TokenModel2[], 'total' => int)`},
				},
			},
		},
		{
			name: "property shape emits only model class",
			src: `<?php
namespace App\Db;
use RealForce\Models\Property;

/**
 * @return array('is_new' => bool, 'model' => Property)
 */
function propertyRow() {}
`,
			wantRanges: []string{`array('is_new' => bool, 'model' => Property)`},
			wantUsages: []r5ExpectedUsage{
				{name: `RealForce\Models\Property`, span: "Property"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `RealForce\Models\Property`,
					newFull:          `RealForce\Models\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{`array('is_new' => bool, 'model' => Property2)`},
				},
			},
		},
		{
			name: "nested legacy shape emits nested model only",
			src: `<?php
namespace App\Db;
use RealForce\Models\Property;

/**
 * @return array('data' => array('model' => Property), 'total' => int|null)
 */
function nestedShape() {}
`,
			wantRanges: []string{`array('data' => array('model' => Property), 'total' => int|null)`},
			wantUsages: []r5ExpectedUsage{
				{name: `RealForce\Models\Property`, span: "Property"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `RealForce\Models\Property`,
					newFull:          `RealForce\Models\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{`array('data' => array('model' => Property2), 'total' => int|null)`},
				},
			},
		},
		{
			name: "mixed nullable union fqn aliases with trailing description",
			src: `<?php
namespace App\Reports;
use RealForce\Token\Models\TokenModel;
use RealForce\Models\Property;

/**
 * @return array('primary' => ?TokenModel, 'secondary' => Property|int, 'external' => \External\Thing) trailing description mentioning TokenModel
 */
function mixedShape() {}
`,
			wantRanges: []string{`array('primary' => ?TokenModel, 'secondary' => Property|int, 'external' => \External\Thing)`},
			wantUsages: []r5ExpectedUsage{
				{name: `RealForce\Token\Models\TokenModel`, span: "TokenModel"},
				{name: `RealForce\Models\Property`, span: "Property"},
				{name: `External\Thing`, span: `\External\Thing`},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `RealForce\Token\Models\TokenModel`,
					newFull:          `RealForce\Token\Models\TokenModel2`,
					wantSpans:        []string{"TokenModel"},
					wantTexts:        []string{"TokenModel2"},
					wantAfterContain: []string{"?TokenModel2", "trailing description mentioning TokenModel"},
				},
				{
					oldFull:          `RealForce\Models\Property`,
					newFull:          `RealForce\Models\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{"Property2|int"},
				},
				{
					oldFull:          `External\Thing`,
					newFull:          `External\Other`,
					wantSpans:        []string{`\External\Thing`},
					wantTexts:        []string{`\External\Other`},
					wantAfterContain: []string{`\External\Other`},
				},
			},
		},
		{
			name: "quoted keys and values in legacy shape emit only known value",
			src: `<?php
namespace App\Shapes;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @return array('TokenModel' => 'Property', 'model' => Property)
 */
function quotedShape() {}
`,
			wantRanges: []string{`array('TokenModel' => 'Property', 'model' => Property)`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Property`, span: "Property"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\Property`,
					newFull:          `Vendor\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{`array('TokenModel' => 'Property', 'model' => Property2)`},
				},
				{
					oldFull: `Vendor\TokenModel`,
					newFull: `Vendor\TokenModel2`,
				},
			},
		},
		{
			name: "quoted-only legacy shape emits no tokens",
			src: `<?php
namespace App\Shapes;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @return array('TokenModel' => 'Property')
 */
function quotedOnlyShape() {}
`,
			wantRanges: []string{`array('TokenModel' => 'Property')`},
			edits: []r5ExpectedEdit{
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
				{oldFull: `Vendor\Property`, newFull: `Vendor\Property2`},
			},
		},
		{
			name: "explicit custom alias resolves inside legacy shape",
			src: `<?php
namespace App\Shapes;
use Vendor\Real\Property as PropertyAlias;

/**
 * @return array('model' => PropertyAlias, 'total' => int|null)
 */
function aliasShape() {}
`,
			wantRanges: []string{`array('model' => PropertyAlias, 'total' => int|null)`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Real\Property`, span: "PropertyAlias"},
			},
		},
	})
}

func TestR5LegacyArrayShapeMalformedRejected(t *testing.T) {
	cases := []struct {
		name string
		tag  string
	}{
		{name: "missing arrow", tag: `@return array('data' Property)`},
		{name: "unterminated quote", tag: `@return array('data' => Property, 'total => int)`},
		{name: "unterminated paren", tag: `@return array('data' => Property`},
		{name: "missing value", tag: `@return array('data' => )`},
		{name: "extra closing paren", tag: `@return array('data' => Property))`},
		{name: "missing comma between entries", tag: `@return array('data' => Property 'total' => Other)`},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := `<?php
namespace App\Shapes;
use Vendor\Property;
use Vendor\Other;

/**
 * ` + tc.tag + `
 */
function invalidShape() {}
`
			r5CheckCase(t, r5Case{
				name:           tc.name,
				src:            src,
				metaSymbol:     `App\Shapes\invalidShape`,
				wantReturnType: r5Ptr(""),
				edits: []r5ExpectedEdit{
					{oldFull: `Vendor\Property`, newFull: `Vendor\Property2`},
					{oldFull: `Vendor\Other`, newFull: `Vendor\Other2`},
				},
			})
		})
	}
}

func TestR5CallableClosureUsageCoverage(t *testing.T) {
	r5CheckMatrix(t, []r5Case{
		{
			name: "crm closure parameter and iterable return",
			src: `<?php
namespace App\Mcp;

/**
 * @param Closure(Node\Expr\FuncCall): iterable<Node\Expr> $converter
 */
function convert($converter) {}
`,
			wantRanges: []string{`Closure(Node\Expr\FuncCall): iterable<Node\Expr>`},
			wantUsages: []r5ExpectedUsage{
				{name: `Node\Expr\FuncCall`, span: `Node\Expr\FuncCall`},
				{name: `Node\Expr`, span: `Node\Expr`},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Node\Expr\FuncCall`,
					newFull:          `Node\Expr\FuncCall2`,
					wantSpans:        []string{`Node\Expr\FuncCall`},
					wantTexts:        []string{`Node\Expr\FuncCall2`},
					wantAfterContain: []string{`Closure(Node\Expr\FuncCall2): iterable<Node\Expr>`},
				},
				{
					oldFull:          `Node\Expr`,
					newFull:          `Node\Expr2`,
					wantSpans:        []string{`Node\Expr`},
					wantTexts:        []string{`Node\Expr2`},
					wantAfterContain: []string{`iterable<Node\Expr2>`},
				},
			},
		},
		{
			name: "closure custom aliases resolve short names",
			src: `<?php
namespace App\Mcp;
use Vendor\Handler as HandlerAlias;
use Vendor\TokenResult as ResultAlias;

/**
 * @return Closure(HandlerAlias): ResultAlias
 */
function aliasClosure() {}
`,
			wantRanges: []string{`Closure(HandlerAlias): ResultAlias`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Handler`, span: "HandlerAlias"},
				{name: `Vendor\TokenResult`, span: "ResultAlias"},
			},
		},
		{
			name: "crm var and imported short names in closure signature",
			src: `<?php
namespace App\Mcp;
use Mcp\Auth\McpAuthorizationRegistryFactory;
use Mcp\Registry\McpToolRegistry;
use PhpParser\Node\Expr\FuncCall;
use PhpParser\Node\Expr;

class Service {
    /** @var Closure(McpAuthorizationRegistryFactory): McpToolRegistry $registry */
    public $registry;
}

/**
 * @param Closure(FuncCall): iterable<Expr> $converter
 */
function convert($converter) {}
`,
			wantRanges: []string{
				`Closure(McpAuthorizationRegistryFactory): McpToolRegistry`,
				`Closure(FuncCall): iterable<Expr>`,
			},
			wantUsages: []r5ExpectedUsage{
				{name: `Mcp\Auth\McpAuthorizationRegistryFactory`, span: "McpAuthorizationRegistryFactory"},
				{name: `Mcp\Registry\McpToolRegistry`, span: "McpToolRegistry"},
				{name: `PhpParser\Node\Expr\FuncCall`, span: "FuncCall"},
				{name: `PhpParser\Node\Expr`, span: "Expr"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Mcp\Auth\McpAuthorizationRegistryFactory`,
					newFull:          `Mcp\Auth\McpAuthorizationRegistryFactory2`,
					wantSpans:        []string{"McpAuthorizationRegistryFactory"},
					wantTexts:        []string{"McpAuthorizationRegistryFactory2"},
					wantAfterContain: []string{`Closure(McpAuthorizationRegistryFactory2): McpToolRegistry`},
				},
				{
					oldFull:          `Mcp\Registry\McpToolRegistry`,
					newFull:          `Mcp\Registry\McpToolRegistry2`,
					wantSpans:        []string{"McpToolRegistry"},
					wantTexts:        []string{"McpToolRegistry2"},
					wantAfterContain: []string{`Closure(McpAuthorizationRegistryFactory): McpToolRegistry2`},
				},
				{
					oldFull:          `PhpParser\Node\Expr\FuncCall`,
					newFull:          `PhpParser\Node\Expr\RenamedCall`,
					wantSpans:        []string{"FuncCall"},
					wantTexts:        []string{"RenamedCall"},
					wantAfterContain: []string{`Closure(RenamedCall): iterable<Expr>`},
				},
				{
					oldFull:          `PhpParser\Node\Expr`,
					newFull:          `PhpParser\Node\Expr2`,
					wantSpans:        []string{"Expr"},
					wantTexts:        []string{"Expr2"},
					wantAfterContain: []string{`Closure(FuncCall): iterable<Expr2>`},
				},
			},
		},
		{
			name: "callable named formals variadic grouped types and nullable union",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenResult;
use Vendor\Handler;
use Vendor\Wrapper;
use Vendor\Other;

/**
 * @param callable(int $x, string ...$rest): ?TokenResult $fn
 * @return callable((Handler|Other) $h, &$byRef): (Wrapper|TokenResult)
 */
function broad($fn) {}
`,
			wantRanges: []string{
				`callable(int $x, string ...$rest): ?TokenResult`,
				`callable((Handler|Other) $h, &$byRef): (Wrapper|TokenResult)`,
			},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\TokenResult`, span: "TokenResult"},
				{name: `Vendor\Handler`, span: "Handler"},
				{name: `Vendor\Other`, span: "Other"},
				{name: `Vendor\Wrapper`, span: "Wrapper"},
				{name: `Vendor\TokenResult`, span: "TokenResult"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\TokenResult`,
					newFull:          `Vendor\TokenResult2`,
					wantSpans:        []string{"TokenResult", "TokenResult"},
					wantTexts:        []string{"TokenResult2", "TokenResult2"},
					wantAfterContain: []string{"?TokenResult2", "(Wrapper|TokenResult2)"},
				},
				{
					oldFull:          `Vendor\Handler`,
					newFull:          `Vendor\Handler2`,
					wantSpans:        []string{"Handler"},
					wantTexts:        []string{"Handler2"},
					wantAfterContain: []string{"callable((Handler2|Other) $h, &$byRef)"},
				},
				{
					oldFull:          `Vendor\Other`,
					newFull:          `Vendor\Other2`,
					wantSpans:        []string{"Other"},
					wantTexts:        []string{"Other2"},
					wantAfterContain: []string{"(Handler|Other2) $h"},
				},
				{
					oldFull:          `Vendor\Wrapper`,
					newFull:          `Vendor\Wrapper2`,
					wantSpans:        []string{"Wrapper"},
					wantTexts:        []string{"Wrapper2"},
					wantAfterContain: []string{"(Wrapper2|TokenResult)"},
				},
			},
		},
		{
			name: "nullable and union closure returns",
			src: `<?php
namespace App\Mcp;
use Vendor\Handler;
use Vendor\TokenResult;

/**
 * @return ?Closure(Handler): TokenResult
 * @return Closure(Handler): TokenResult|null
 */
function nullableUnion() {}
`,
			wantRanges: []string{
				`?Closure(Handler): TokenResult`,
				`Closure(Handler): TokenResult|null`,
			},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Handler`, span: "Handler"},
				{name: `Vendor\TokenResult`, span: "TokenResult"},
				{name: `Vendor\Handler`, span: "Handler"},
				{name: `Vendor\TokenResult`, span: "TokenResult"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\Handler`,
					newFull:          `Vendor\Handler2`,
					wantSpans:        []string{"Handler", "Handler"},
					wantTexts:        []string{"Handler2", "Handler2"},
					wantAfterContain: []string{"?Closure(Handler2): TokenResult", "Closure(Handler2): TokenResult|null"},
				},
				{
					oldFull:          `Vendor\TokenResult`,
					newFull:          `Vendor\TokenResult2`,
					wantSpans:        []string{"TokenResult", "TokenResult"},
					wantTexts:        []string{"TokenResult2", "TokenResult2"},
					wantAfterContain: []string{"?Closure(Handler): TokenResult2", "Closure(Handler): TokenResult2|null"},
				},
			},
		},
		{
			name: "callable trailing description does not emit aliases",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenResult;
use Vendor\Handler;
use Vendor\Other;

/**
 * @param callable(Handler $h): TokenResult $fn description mentions Other
 */
function described($fn) {}
`,
			wantRanges: []string{`callable(Handler $h): TokenResult`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Handler`, span: "Handler"},
				{name: `Vendor\TokenResult`, span: "TokenResult"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\Handler`,
					newFull:          `Vendor\Handler2`,
					wantSpans:        []string{"Handler"},
					wantTexts:        []string{"Handler2"},
					wantAfterContain: []string{`callable(Handler2 $h): TokenResult $fn description mentions Other`},
				},
				{
					oldFull:          `Vendor\TokenResult`,
					newFull:          `Vendor\TokenResult2`,
					wantSpans:        []string{"TokenResult"},
					wantTexts:        []string{"TokenResult2"},
					wantAfterContain: []string{`callable(Handler $h): TokenResult2 $fn description mentions Other`},
				},
				{
					oldFull: `Vendor\Other`,
					newFull: `Vendor\Other2`,
				},
			},
		},
	})
}

func TestR5CallableQuotedLiteralNoLeak(t *testing.T) {
	r5CheckMatrix(t, []r5Case{
		{
			name: "callable quoted default and quoted return emit nothing",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @param callable(string $x = 'TokenModel'): 'Property' $cb
 */
function quotedCallable($cb) {}
`,
			wantRanges: []string{`callable(string $x = 'TokenModel'): 'Property'`},
			wantUsages: nil,
			edits: []r5ExpectedEdit{
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
				{oldFull: `Vendor\Property`, newFull: `Vendor\Property2`},
			},
		},
		{
			name: "callable quoted default does not leak but known return does",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @param callable(string $x = 'TokenModel'): Property $cb
 */
function knownReturn($cb) {}
`,
			wantRanges: []string{`callable(string $x = 'TokenModel'): Property`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Property`, span: "Property"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\Property`,
					newFull:          `Vendor\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{`callable(string $x = 'TokenModel'): Property2`},
				},
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
			},
		},
		{
			name: "curly shape quoted keys and values emit only known value",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @return array{'TokenModel': 'TokenModel', 'model': Property}
 */
function quotedCurlyShape() {}
`,
			wantRanges: []string{`array{'TokenModel': 'TokenModel', 'model': Property}`},
			wantUsages: []r5ExpectedUsage{
				{name: `Vendor\Property`, span: "Property"},
			},
			edits: []r5ExpectedEdit{
				{
					oldFull:          `Vendor\Property`,
					newFull:          `Vendor\Property2`,
					wantSpans:        []string{"Property"},
					wantTexts:        []string{"Property2"},
					wantAfterContain: []string{`array{'TokenModel': 'TokenModel', 'model': Property2}`},
				},
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
			},
		},
		{
			name: "curly shape quoted-only keys and values emit nothing",
			src: `<?php
namespace App\Mcp;
use Vendor\TokenModel;
use Vendor\Property;

/**
 * @return array{'TokenModel': 'Property'}
 */
function quotedOnlyCurlyShape() {}
`,
			wantRanges: []string{`array{'TokenModel': 'Property'}`},
			wantUsages: nil,
			edits: []r5ExpectedEdit{
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
				{oldFull: `Vendor\Property`, newFull: `Vendor\Property2`},
			},
		},
	})
}

func TestR5ProseCleanupNegativeControls(t *testing.T) {
	src := `<?php
namespace App\Prose;
use Vendor\Thing;
use Vendor\Other;

class Controls {
    /** @var string description with preg_replace() always returns string and Thing */
    public $plain;

    /** @throws \RuntimeException if \parallel\Runtime was closed */
    public function throwsDoc() {}

    /** @return string mentions PDO::ERRMODE_EXCEPTION and Yiisoft\Db\Query\QueryInterface */
    public function returnProse() {}

    /** @return string mentions Other and Thing */
    public function aliasProse() {}

    /** @param string $value prose mentions PDO::ERRMODE_EXCEPTION and Thing */
    public function paramProse($value) {}
}
`
	r5CheckCase(t, r5Case{
		name: "prose cleanup stays absent",
		src:  src,
		wantRanges: []string{
			"string",
			`\RuntimeException`,
			"string",
			"string",
			"string",
		},
		wantUsages: nil,
		edits: []r5ExpectedEdit{
			{oldFull: `Vendor\Thing`, newFull: `Vendor\Thing2`},
			{oldFull: `Vendor\Other`, newFull: `Vendor\Other2`},
			{oldFull: `parallel\Runtime`, newFull: `parallel\Runtime2`},
			{oldFull: `PDO`, newFull: `PDO2`},
			{oldFull: `Yiisoft\Db\Query\QueryInterface`, newFull: `Yiisoft\Db\Query\QueryInterface2`},
			{oldFull: `preg_replace`, newFull: `preg_replace2`},
		},
	})

	syms := r5ExtractSymbols(t, src)
	checks := []struct {
		symbol string
		field  string
		want   string
		got    func(Symbol) string
	}{
		{symbol: `App\Prose\Controls::$plain`, field: "DeclaredType", want: "string", got: func(s Symbol) string { return s.DeclaredType.String() }},
		{symbol: `App\Prose\Controls::throwsDoc`, field: "ReturnType", want: "", got: func(s Symbol) string { return s.ReturnType.String() }},
		{symbol: `App\Prose\Controls::returnProse`, field: "ReturnType", want: "string", got: func(s Symbol) string { return s.ReturnType.String() }},
		{symbol: `App\Prose\Controls::aliasProse`, field: "ReturnType", want: "string", got: func(s Symbol) string { return s.ReturnType.String() }},
		{symbol: `App\Prose\Controls::paramProse`, field: "ParamTypes", want: "$value=string", got: func(s Symbol) string { return s.ParamTypes }},
	}
	for _, check := range checks {
		sym, ok := syms[check.symbol]
		if !ok {
			t.Fatalf("symbol %q not found", check.symbol)
		}
		if got := check.got(sym); got != check.want {
			t.Errorf("%s %s = %q, want %q", check.symbol, check.field, got, check.want)
		}
	}
}

func TestR5MissingFormalParamRejected(t *testing.T) {
	r5CheckMatrix(t, []r5Case{
		{
			name: "missing formal without description rejected",
			src: `<?php
namespace App\Forms;
use Vendor\TokenModel;

/**
 * @param TokenModel
 */
function missingNoDesc($a) {}
`,
			wantRanges:     nil,
			wantUsages:     nil,
			metaSymbol:     `App\Forms\missingNoDesc`,
			wantParamTypes: r5Ptr("$a="),
			edits: []r5ExpectedEdit{
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
			},
		},
		{
			name: "missing formal with description rejected",
			src: `<?php
namespace App\Forms;
use Vendor\TokenModel;

/**
 * @param TokenModel description
 */
function missingWithDesc($b) {}
`,
			wantRanges:     nil,
			wantUsages:     nil,
			metaSymbol:     `App\Forms\missingWithDesc`,
			wantParamTypes: r5Ptr("$b="),
			edits: []r5ExpectedEdit{
				{oldFull: `Vendor\TokenModel`, newFull: `Vendor\TokenModel2`},
			},
		},
	})
}
