package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Regression tests for WS5/R7: byte-content PHPDoc consumers must only see
// real PHPDoc blocks, never fake `/** ... */` sequences embedded in PHP
// strings, heredocs, nowdocs, line comments, or ordinary block comments.
// Bare-docblock snippets without `<?php` remain supported.

const (
	r7RealBeforeDoc   = `/** @var \Real\Before $x */`
	r7RealAfterDoc    = `/** @return \Real\After */`
	r7RealBeforeToken = `\Real\Before`
	r7RealAfterToken  = `\Real\After`
)

type r7Span struct {
	start int
	end   int
}

type r7RangeRow struct {
	start int
	end   int
	text  string
}

type r7UsageRow struct {
	name  string
	span  string
	start int
	end   int
}

type r7EditRow struct {
	start int
	end   int
	old   string
	new   string
}

type r7LexicalFixture struct {
	name               string
	src                string
	fakeStart          int
	fakeEnd            int
	beforeTokStart     int
	afterTokStart      int
	fakeContainerLabel string
}

func r7ParseDoc(t *testing.T, src []byte) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), src, "r7_phpdoc_string_literals.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse returned nil document/tree")
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})
	if root := doc.Tree.RootNode(); root != nil && root.HasError() {
		t.Fatalf("fixture has PHP parse errors:\n%s", src)
	}
	return doc
}

func r7RangeRows(t *testing.T, src []byte) []r7RangeRow {
	t.Helper()
	ranges := FindPhpDocTypeRanges(src)
	rows := make([]r7RangeRow, 0, len(ranges))
	for i, r := range ranges {
		if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
			t.Fatalf("FindPhpDocTypeRanges returned invalid range [%d,%d) for content length %d", r.Start, r.End, len(src))
		}
		if i > 0 && r.Start < rows[i-1].end {
			t.Fatalf("FindPhpDocTypeRanges returned overlapping/unsorted ranges: %+v before [%d,%d)", rows[i-1], r.Start, r.End)
		}
		rows = append(rows, r7RangeRow{start: r.Start, end: r.End, text: string(src[r.Start:r.End])})
	}
	return rows
}

func r7RangeTexts(t *testing.T, src []byte) []string {
	t.Helper()
	rows := r7RangeRows(t, src)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.text
	}
	return out
}

func r7UsageRows(t *testing.T, src []byte) []r7UsageRow {
	t.Helper()
	doc := r7ParseDoc(t, src)
	usages := ExtractPhpDocUsageSymbols(doc)
	rows := make([]r7UsageRow, 0, len(usages))
	for _, usage := range usages {
		start, end := int(usage.Range.StartByte), int(usage.Range.EndByte)
		if start < 0 || end > len(src) || start >= end {
			t.Fatalf("PHPDoc usage %q has invalid range [%d,%d) for content length %d", usage.Name, start, end, len(src))
		}
		rows = append(rows, r7UsageRow{
			name:  usage.Name,
			span:  string(src[start:end]),
			start: start,
			end:   end,
		})
	}
	return rows
}

func r7EditRows(t *testing.T, src []byte, edits []PhpDocEdit) []r7EditRow {
	t.Helper()
	rows := make([]r7EditRow, 0, len(edits))
	for _, edit := range edits {
		if edit.Start < 0 || edit.End > len(src) || edit.Start >= edit.End {
			t.Fatalf("PHPDoc edit has invalid range [%d,%d) for content length %d", edit.Start, edit.End, len(src))
		}
		rows = append(rows, r7EditRow{
			start: edit.Start,
			end:   edit.End,
			old:   string(src[edit.Start:edit.End]),
			new:   edit.Text,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].start < rows[j].start })
	for i := 1; i < len(rows); i++ {
		if rows[i].start < rows[i-1].end {
			t.Fatalf("PHPDoc edits overlap: %+v then %+v", rows[i-1], rows[i])
		}
	}
	return rows
}

func r7ApplyEdits(t *testing.T, src []byte, edits []PhpDocEdit) string {
	t.Helper()
	ordered := append([]PhpDocEdit(nil), edits...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Start < ordered[j].Start })
	out := make([]byte, 0, len(src))
	prev := 0
	for _, edit := range ordered {
		if edit.Start < prev || edit.End < edit.Start || edit.End > len(src) {
			t.Fatalf("invalid or overlapping PHPDoc edit %+v (prev end %d, content length %d)", edit, prev, len(src))
		}
		out = append(out, src[prev:edit.Start]...)
		out = append(out, edit.Text...)
		prev = edit.End
	}
	out = append(out, src[prev:]...)
	return string(out)
}

func r7BuildExprFixture(name, fakeExpr string) r7LexicalFixture {
	prefix := "<?php\nnamespace R7Lex;\n" + r7RealBeforeDoc + "\n$fake = "
	suffix := ";\n" + r7RealAfterDoc + "\n$done = 1;\n"
	return r7BuildFixture(name, prefix, fakeExpr, suffix, "string expression")
}

func r7BuildStatementsFixture(name, fakeStatements string) r7LexicalFixture {
	prefix := "<?php\nnamespace R7Lex;\n" + r7RealBeforeDoc + "\n"
	suffix := "\n" + r7RealAfterDoc + "\n$done = 1;\n"
	return r7BuildFixture(name, prefix, fakeStatements, suffix, "comment/statement region")
}

func r7BuildFixture(name, prefix, fake, suffix, label string) r7LexicalFixture {
	src := prefix + fake + suffix
	beforeDoc := strings.Index(src, r7RealBeforeDoc)
	afterDoc := strings.LastIndex(src, r7RealAfterDoc)
	if beforeDoc < 0 || afterDoc < 0 || afterDoc < len(prefix)+len(fake) {
		panic("r7 fixture missing real docblocks")
	}
	beforeTokStart := beforeDoc + strings.Index(r7RealBeforeDoc, r7RealBeforeToken)
	afterTokStart := afterDoc + strings.Index(r7RealAfterDoc, r7RealAfterToken)
	return r7LexicalFixture{
		name:               name,
		src:                src,
		fakeStart:          len(prefix),
		fakeEnd:            len(prefix) + len(fake),
		beforeTokStart:     beforeTokStart,
		afterTokStart:      afterTokStart,
		fakeContainerLabel: label,
	}
}

func r7BuildFakeOnlyExprFixture(name, fakeExpr string) r7LexicalFixture {
	prefix := "<?php\nnamespace R7Lex;\n$fake = "
	suffix := ";\n$done = 1;\n"
	return r7LexicalFixture{
		name:               name,
		src:                prefix + fakeExpr + suffix,
		fakeStart:          len(prefix),
		fakeEnd:            len(prefix) + len(fakeExpr),
		fakeContainerLabel: "string expression",
	}
}

func r7RequireNoEdits(t *testing.T, src []byte, label string, edits []PhpDocEdit) {
	t.Helper()
	if len(edits) != 0 {
		t.Errorf("%s = %+v, want no edits", label, r7EditRows(t, src, edits))
	}
}

func r7AssertFakeOffsetsOutsidePhpDoc(t *testing.T, fx r7LexicalFixture) {
	t.Helper()
	src := []byte(fx.src)
	for off := fx.fakeStart; off < fx.fakeEnd; off++ {
		if IsOffsetInsidePhpDoc(src, off) {
			start := off - 20
			if start < fx.fakeStart {
				start = fx.fakeStart
			}
			end := off + 20
			if end > fx.fakeEnd {
				end = fx.fakeEnd
			}
			t.Errorf("IsOffsetInsidePhpDoc(%d) = true inside fake %s (offset %d in fixture %q)", off, fx.fakeContainerLabel, off-fx.fakeStart, fx.src[start:end])
			break
		}
	}
}

func r7AssertZeroFakeFacts(t *testing.T, fx r7LexicalFixture) {
	t.Helper()
	src := []byte(fx.src)
	_ = r7ParseDoc(t, src)

	if ranges := r7RangeRows(t, src); len(ranges) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %+v, want no ranges from fake %s", ranges, fx.fakeContainerLabel)
	}
	if usages := r7UsageRows(t, src); len(usages) != 0 {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want no usages from fake %s", usages, fx.fakeContainerLabel)
	}
	r7AssertFakeOffsetsOutsidePhpDoc(t, fx)

	r7RequireNoEdits(t, src, "FindPhpDocEditsForSymbol(Real\\Before)",
		FindPhpDocEditsForSymbol(src, "Real\\Before", "Real\\Renamed"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForSymbol(Fake\\Only)",
		FindPhpDocEditsForSymbol(src, "Fake\\Only", "Fake\\Renamed"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForNamespaceBase",
		FindPhpDocEditsForNamespaceBase(src, "Real", "NewBase"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForFullyQualifiedSymbolReplacement",
		FindPhpDocEditsForFullyQualifiedSymbolReplacement(src, "Real\\Before", "Replacement"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForFunction",
		FindPhpDocEditsForFunction(src, "Fake\\LinkFn", "Fake\\RenamedFn"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForFunctionWithLookup",
		FindPhpDocEditsForFunctionWithLookup(src, "Fake\\LinkFn", "Fake\\RenamedFn", nil))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForMember",
		FindPhpDocEditsForMember(src, "Fake\\Owner", "member", "renamedMember"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForMemberKind(property)",
		FindPhpDocEditsForMemberKind(src, "Fake\\Owner", "member", "renamedMember", true))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForMemberKind(method)",
		FindPhpDocEditsForMemberKind(src, "Fake\\Owner", "method", "renamedMethod", false))

	for _, fullName := range []string{"Real\\Before", "Fake\\Only", "bool\\n", "void\\n"} {
		if PhpDocHasTypeReference(src, fullName) {
			t.Errorf("PhpDocHasTypeReference(%q) = true for fake-only %s", fullName, fx.fakeContainerLabel)
		}
	}
}

func r7CheckLexicalFixture(t *testing.T, fx r7LexicalFixture) {
	t.Helper()
	src := []byte(fx.src)
	_ = r7ParseDoc(t, src)

	// Every byte in the fake string/comment region is outside any PHPDoc.
	r7AssertFakeOffsetsOutsidePhpDoc(t, fx)
	// Both real docblocks around the fake region remain live PHPDoc blocks.
	for _, off := range []int{fx.beforeTokStart, fx.afterTokStart} {
		if !IsOffsetInsidePhpDoc(src, off) {
			t.Errorf("IsOffsetInsidePhpDoc(%d) = false for real docblock token at %q", off, string(src[off:off+len(r7RealBeforeToken)]))
		}
	}

	// Ranges: exactly the two real docblocks, in source order with exact offsets.
	ranges := r7RangeRows(t, src)
	wantRangeTexts := []string{r7RealBeforeToken, r7RealAfterToken}
	gotRangeTexts := make([]string, len(ranges))
	for i, row := range ranges {
		gotRangeTexts[i] = row.text
	}
	if !reflect.DeepEqual(gotRangeTexts, wantRangeTexts) {
		t.Errorf("FindPhpDocTypeRanges texts = %q, want %q", gotRangeTexts, wantRangeTexts)
	} else {
		if ranges[0].start != fx.beforeTokStart || ranges[1].start != fx.afterTokStart {
			t.Errorf("FindPhpDocTypeRanges positions = [%d,%d], want real offsets [%d,%d]", ranges[0].start, ranges[1].start, fx.beforeTokStart, fx.afterTokStart)
		}
	}

	// Usages: exactly the two real type usages, no fake names or backslash-n types.
	usages := r7UsageRows(t, src)
	wantUsages := []r7UsageRow{
		{name: "Real\\Before", span: r7RealBeforeToken, start: fx.beforeTokStart, end: fx.beforeTokStart + len(r7RealBeforeToken)},
		{name: "Real\\After", span: r7RealAfterToken, start: fx.afterTokStart, end: fx.afterTokStart + len(r7RealAfterToken)},
	}
	if !reflect.DeepEqual(usages, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", usages, wantUsages)
	}
	for _, usage := range usages {
		if strings.Contains(usage.name, "Fake") || strings.Contains(usage.span, "Fake") {
			t.Errorf("fake PHPDoc usage leaked: %+v", usage)
		}
		if strings.Contains(usage.name, "bool\\n") || strings.Contains(usage.name, "void\\n") {
			t.Errorf("escaped newline standalone type leaked as usage: %+v", usage)
		}
	}

	// FindPhpDocEditsForSymbol edits only the real occurrence of Real\Before.
	symbolEdits := FindPhpDocEditsForSymbol(src, "Real\\Before", "Real\\Renamed")
	wantSymbolEdits := []r7EditRow{{
		start: fx.beforeTokStart,
		end:   fx.beforeTokStart + len(r7RealBeforeToken),
		old:   r7RealBeforeToken,
		new:   `\Real\Renamed`,
	}}
	gotSymbolEdits := r7EditRows(t, src, symbolEdits)
	if !reflect.DeepEqual(gotSymbolEdits, wantSymbolEdits) {
		t.Errorf("FindPhpDocEditsForSymbol(Real\\Before -> Real\\Renamed) = %+v, want %+v", gotSymbolEdits, wantSymbolEdits)
	}
	if len(gotSymbolEdits) == len(wantSymbolEdits) {
		wantApplied := fx.src[:fx.beforeTokStart] + `\Real\Renamed` + fx.src[fx.beforeTokStart+len(r7RealBeforeToken):]
		if got := r7ApplyEdits(t, src, symbolEdits); got != wantApplied {
			t.Errorf("applied symbol edits = %q, want %q", got, wantApplied)
		}
	}

	// Namespace base replacement edits both real FQNs and no fake bytes.
	nsEdits := FindPhpDocEditsForNamespaceBase(src, "Real", "NewBase")
	wantNSStart := fx.beforeTokStart + len(r7RealBeforeToken)
	wantNSEnd := fx.afterTokStart + len(r7RealAfterToken)
	wantNSEdits := []r7EditRow{
		{
			start: fx.beforeTokStart,
			end:   wantNSStart,
			old:   r7RealBeforeToken,
			new:   `\NewBase\Before`,
		},
		{
			start: fx.afterTokStart,
			end:   wantNSEnd,
			old:   r7RealAfterToken,
			new:   `\NewBase\After`,
		},
	}
	gotNSEdits := r7EditRows(t, src, nsEdits)
	if !reflect.DeepEqual(gotNSEdits, wantNSEdits) {
		t.Errorf("FindPhpDocEditsForNamespaceBase = %+v, want %+v", gotNSEdits, wantNSEdits)
	} else {
		applied := r7ApplyEdits(t, src, nsEdits)
		if fakeText := fx.src[fx.fakeStart:fx.fakeEnd]; !strings.Contains(applied, fakeText) {
			t.Errorf("namespace base edits changed fake %s\nfake text: %q\napplied: %q", fx.fakeContainerLabel, fakeText, applied)
		}
		if !strings.Contains(applied, `/** @var \NewBase\Before $x */`) {
			t.Errorf("namespace base edits did not rename real before docblock:\n%s", applied)
		}
		if !strings.Contains(applied, `/** @return \NewBase\After */`) {
			t.Errorf("namespace base edits did not rename real after docblock:\n%s", applied)
		}
	}

	// Fully-qualified replacement also targets only the real docblock.
	fqnEdits := FindPhpDocEditsForFullyQualifiedSymbolReplacement(src, "Real\\Before", "Replacement")
	wantFQNEdits := []r7EditRow{{
		start: fx.beforeTokStart,
		end:   fx.beforeTokStart + len(r7RealBeforeToken),
		old:   r7RealBeforeToken,
		new:   "Replacement",
	}}
	gotFQNEdits := r7EditRows(t, src, fqnEdits)
	if !reflect.DeepEqual(gotFQNEdits, wantFQNEdits) {
		t.Errorf("FindPhpDocEditsForFullyQualifiedSymbolReplacement = %+v, want %+v", gotFQNEdits, wantFQNEdits)
	}

	// Has-reference helpers agree with the lexical classification.
	if !PhpDocHasTypeReference(src, "Real\\Before") {
		t.Errorf("PhpDocHasTypeReference(Real\\Before) = false, want true for real docblock")
	}
	if PhpDocHasTypeReference(src, "Fake\\Only") {
		t.Errorf("PhpDocHasTypeReference(Fake\\Only) = true, want false for fake %s", fx.fakeContainerLabel)
	}
	if PhpDocHasTypeReference(src, "bool\\n") {
		t.Errorf("PhpDocHasTypeReference(bool\\n) = true, want false for fake %s", fx.fakeContainerLabel)
	}
	if PhpDocHasTypeReference(src, "void\\n") {
		t.Errorf("PhpDocHasTypeReference(void\\n) = true, want false for fake %s", fx.fakeContainerLabel)
	}
	r7RequireNoEdits(t, src, "FindPhpDocEditsForFunction(Fake\\LinkFn)",
		FindPhpDocEditsForFunction(src, "Fake\\LinkFn", "Fake\\RenamedFn"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForMember(Fake\\Owner::$member)",
		FindPhpDocEditsForMember(src, "Fake\\Owner", "member", "renamedMember"))
	r7RequireNoEdits(t, src, "FindPhpDocEditsForMemberKind(Fake\\Owner::method)",
		FindPhpDocEditsForMemberKind(src, "Fake\\Owner", "method", "renamedMethod", false))
}

func TestR7QuotedStringFakeDocBlocks(t *testing.T) {
	cases := []struct {
		name     string
		fakeExpr string
	}{
		{
			name:     "single quoted",
			fakeExpr: `'/** @var \Real\Before $x */ /** @see \Fake\LinkFn() */ /** @see \Fake\Owner::$member */ /** @see \Fake\Owner::method() */ /** @return \Fake\Only */'`,
		},
		{
			name:     "single quoted escaped quote and backslash",
			fakeExpr: `'prefix \' /** @var \Real\Before $x */ C:\\path /** @see \Fake\LinkFn() */ /** @see \Fake\Owner::$member */ /** @see \Fake\Owner::method() */ /** @return \Fake\Only */'`,
		},
		{
			name:     "double quoted",
			fakeExpr: `"/** @var \Real\Before $x */ /** @see \Fake\LinkFn() */ /** @see \Fake\Owner::$member */ /** @see \Fake\Owner::method() */ /** @return \Fake\Only */"`,
		},
		{
			name:     "double quoted escaped quote and backslash",
			fakeExpr: `"prefix \" /** @var \Real\Before $x */ C:\\path /** @see \Fake\LinkFn() */ /** @see \Fake\Owner::$member */ /** @see \Fake\Owner::method() */ /** @return \Fake\Only */ end \\\""`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name+"/fake only", func(t *testing.T) {
			fx := r7BuildFakeOnlyExprFixture(tc.name, tc.fakeExpr)
			r7AssertZeroFakeFacts(t, fx)
		})
		t.Run(tc.name+"/real docblocks around fake string", func(t *testing.T) {
			fx := r7BuildExprFixture(tc.name, tc.fakeExpr)
			r7CheckLexicalFixture(t, fx)
		})
	}
}

func TestR7HeredocNowdocFakeDocBlocks(t *testing.T) {
	cases := []struct {
		name     string
		fakeExpr string
	}{
		{
			name: "heredoc",
			fakeExpr: `<<<TXT
/** @var \Real\Before $x */
/** @see \Fake\LinkFn() */
/** @see \Fake\Owner::$member */
/** @see \Fake\Owner::method() */
/** @return \Fake\Only */
TXT`,
		},
		{
			name: "nowdoc",
			fakeExpr: `<<<'TXT'
/** @var \Real\Before $x */
/** @see \Fake\LinkFn() */
/** @see \Fake\Owner::$member */
/** @see \Fake\Owner::method() */
/** @return \Fake\Only */
TXT`,
		},
		{
			name: "quoted heredoc label",
			fakeExpr: `<<<"DOC"
/** @var \Real\Before $x */
/** @see \Fake\LinkFn() */
/** @see \Fake\Owner::$member */
/** @see \Fake\Owner::method() */
/** @return \Fake\Only */
DOC`,
		},
		{
			name: "indented flexible heredoc closing delimiter",
			fakeExpr: `<<<TXT
    /** @var \Real\Before $x */
    /** @see \Fake\LinkFn() */
    /** @see \Fake\Owner::$member */
    /** @see \Fake\Owner::method() */
    /** @return \Fake\Only */
    TXT`,
		},
		{
			name: "indented flexible nowdoc closing delimiter",
			fakeExpr: `<<<'TXT'
    /** @var \Real\Before $x */
    /** @see \Fake\LinkFn() */
    /** @see \Fake\Owner::$member */
    /** @see \Fake\Owner::method() */
    /** @return \Fake\Only */
    TXT`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name+"/fake only", func(t *testing.T) {
			fx := r7BuildFakeOnlyExprFixture(tc.name, tc.fakeExpr)
			r7AssertZeroFakeFacts(t, fx)
		})
		t.Run(tc.name+"/real docblocks around fake heredoc", func(t *testing.T) {
			fx := r7BuildExprFixture(tc.name, tc.fakeExpr)
			r7CheckLexicalFixture(t, fx)
		})
	}
}

func TestR7StringsWithClosingDelimiterAndUnclosedOpener(t *testing.T) {
	cases := []struct {
		name     string
		fakeExpr string
	}{
		{
			name:     "closed delimiter inside single quoted string",
			fakeExpr: `'prefix */ suffix'`,
		},
		{
			name:     "unclosed opener inside single quoted string",
			fakeExpr: `'prefix /** @var \Real\Before $x unclosed \Fake\Only'`,
		},
		{
			name:     "unclosed opener inside double quoted string with escaped quote",
			fakeExpr: `"prefix \" /** @var \Real\Before $x unclosed \Fake\Only"`,
		},
		{
			name:     "closed fake then unclosed opener in same string",
			fakeExpr: `'prefix /** @var \Real\Before $x */ then /** @return \Fake\Only unclosed'`,
		},
		{
			name:     "closing delimiter then unclosed opener in double quoted string",
			fakeExpr: `"prefix */ suffix /** @var \Real\Before $x unclosed \Fake\Only"`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fx := r7BuildExprFixture(tc.name, tc.fakeExpr)
			r7CheckLexicalFixture(t, fx)
		})
	}
}

func TestR7CommentsWithFakeDocBlocks(t *testing.T) {
	cases := []struct {
		name     string
		comments string
	}{
		{
			name: "line hash and block comments",
			comments: `// /** @var \Real\Before $x */ /** @see \Fake\LinkFn() */
# /** @see \Fake\Owner::$member */ /** @return \Fake\Only */
/* prefix /** @see \Fake\Owner::method() */`,
		},
		{
			name: "unclosed opener in line comments before real docblock",
			comments: `// /** @var \Real\Before $x unclosed
# /** @return \Fake\Only unclosed`,
		},
		{
			name:     "ordinary block comment with nested opener",
			comments: `/* prefix /** @var \Real\Before $x */`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fx := r7BuildStatementsFixture(tc.name, tc.comments)
			r7CheckLexicalFixture(t, fx)
		})
	}
}

func TestR7EmptyDocBlockEdgeCasesWithStringsAndComments(t *testing.T) {
	src := `<?php
namespace R7Lex;
` + r7RealBeforeDoc + `
$inString = '/**/';
$fake = '/** @var \Real\Before $x */ /** @return \Fake\Only */';
/**/
/* /**/
// /**/
` + r7RealAfterDoc + `
$done = 1;
`
	bytesSrc := []byte(src)
	_ = r7ParseDoc(t, bytesSrc)

	// The non-doc regions containing /**/ must not be classified as PHPDoc.
	for _, container := range []string{`'/**/'`, `'/** @var \Real\Before $x */ /** @return \Fake\Only */'`, `/* /**/`, `// /**/`} {
		start := strings.Index(src, container)
		if start < 0 {
			t.Fatalf("fixture missing container %q", container)
		}
		for off := start; off < start+len(container); off++ {
			if IsOffsetInsidePhpDoc(bytesSrc, off) {
				t.Errorf("IsOffsetInsidePhpDoc(%d) = true inside %q", off, container)
				break
			}
		}
	}

	beforeStart := strings.Index(src, r7RealBeforeDoc)
	beforeTok := beforeStart + strings.Index(r7RealBeforeDoc, r7RealBeforeToken)
	afterStart := strings.LastIndex(src, r7RealAfterDoc)
	afterTok := afterStart + strings.Index(r7RealAfterDoc, r7RealAfterToken)
	if !IsOffsetInsidePhpDoc(bytesSrc, beforeTok) || !IsOffsetInsidePhpDoc(bytesSrc, afterTok) {
		t.Errorf("real docblocks around /**/ edges must be classified as PHPDoc")
	}

	wantRanges := []string{r7RealBeforeToken, r7RealAfterToken}
	if got := r7RangeTexts(t, bytesSrc); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
	wantUsages := []r7UsageRow{
		{name: "Real\\Before", span: r7RealBeforeToken, start: beforeTok, end: beforeTok + len(r7RealBeforeToken)},
		{name: "Real\\After", span: r7RealAfterToken, start: afterTok, end: afterTok + len(r7RealAfterToken)},
	}
	if got := r7UsageRows(t, bytesSrc); !reflect.DeepEqual(got, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", got, wantUsages)
	}

	edits := FindPhpDocEditsForSymbol(bytesSrc, "Real\\Before", "Real\\Renamed")
	wantEdits := []r7EditRow{{
		start: beforeTok,
		end:   beforeTok + len(r7RealBeforeToken),
		old:   r7RealBeforeToken,
		new:   `\Real\Renamed`,
	}}
	if got := r7EditRows(t, bytesSrc, edits); !reflect.DeepEqual(got, wantEdits) {
		t.Errorf("FindPhpDocEditsForSymbol = %+v, want %+v", got, wantEdits)
	}
	if PhpDocHasTypeReference(bytesSrc, "Fake\\Only") {
		t.Errorf("PhpDocHasTypeReference(Fake\\Only) = true around /**/ edges")
	}
}

func TestR7BackslashNTypesNeverBecomeUsages(t *testing.T) {
	src := `<?php
namespace R7Escapes;
` + r7RealBeforeDoc + `
$singleEscapedNewline = '/** @var bool\n @return void\n */';
$doubleEscapedNewline = "/** @var bool\n @return void\n */";
$heredocEscapedNewline = <<<TXT
/** @var bool\n @return void\n */
TXT;
$singleRealNewline = '/** @var bool
 * @return void
 */';
$doubleRealNewline = "/** @var bool
 * @return void
 */";
$heredocRealNewline = <<<TXT
/** @var bool
 * @return void
 */
TXT;
` + r7RealAfterDoc + `
$done = 1;
`
	bytesSrc := []byte(src)
	_ = r7ParseDoc(t, bytesSrc)

	// Fake string regions containing backslash-n and real-newline types are not PHPDoc.
	fakeContainers := []string{
		`'/** @var bool\n @return void\n */'`,
		`"/** @var bool\n @return void\n */"`,
		"TXT\n/** @var bool\\n @return void\\n */\nTXT",
		"'/** @var bool\n * @return void\n */'",
		"\"/** @var bool\n * @return void\n */\"",
		"TXT\n/** @var bool\n * @return void\n */\nTXT",
	}
	searchFrom := 0
	for _, container := range fakeContainers {
		rel := strings.Index(src[searchFrom:], container)
		if rel < 0 {
			t.Fatalf("fixture missing fake container %q after offset %d", container, searchFrom)
		}
		start := searchFrom + rel
		for off := start; off < start+len(container); off++ {
			if IsOffsetInsidePhpDoc(bytesSrc, off) {
				t.Errorf("IsOffsetInsidePhpDoc(%d) = true inside escaped/newline fake %q", off, container)
				break
			}
		}
		searchFrom = start + len(container)
	}

	beforeStart := strings.Index(src, r7RealBeforeDoc)
	beforeTok := beforeStart + strings.Index(r7RealBeforeDoc, r7RealBeforeToken)
	afterStart := strings.LastIndex(src, r7RealAfterDoc)
	afterTok := afterStart + strings.Index(r7RealAfterDoc, r7RealAfterToken)

	wantRanges := []string{r7RealBeforeToken, r7RealAfterToken}
	if got := r7RangeTexts(t, bytesSrc); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}
	usages := r7UsageRows(t, bytesSrc)
	wantUsages := []r7UsageRow{
		{name: "Real\\Before", span: r7RealBeforeToken, start: beforeTok, end: beforeTok + len(r7RealBeforeToken)},
		{name: "Real\\After", span: r7RealAfterToken, start: afterTok, end: afterTok + len(r7RealAfterToken)},
	}
	if !reflect.DeepEqual(usages, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", usages, wantUsages)
	}
	for _, usage := range usages {
		for _, bad := range []string{"bool", "void", `\n`} {
			if strings.Contains(usage.name, bad) || strings.Contains(usage.span, bad) {
				t.Errorf("fake escaped/newline standalone type %q leaked as usage %+v", bad, usage)
			}
		}
	}
	if PhpDocHasTypeReference(bytesSrc, "bool\\n") || PhpDocHasTypeReference(bytesSrc, "void\\n") {
		t.Errorf("PhpDocHasTypeReference reported bool\\n/void\\n from fake strings")
	}
	edits := FindPhpDocEditsForSymbol(bytesSrc, "Real\\Before", "Real\\Renamed")
	if got := len(edits); got != 1 {
		t.Errorf("FindPhpDocEditsForSymbol(Real\\Before) returned %d edits (%+v), want 1 real edit", got, r7EditRows(t, bytesSrc, edits))
	}
}

func TestR7AllByteConsumersAgreeOnLexicalBlocks(t *testing.T) {
	src := `<?php
namespace R7Consumers;
use Real\Keep;

$fakeSingle = '/** @var Keep $x */ /** @see \Real\LinkFn() */ /** @see \Real\Owner::$member */ /** @see \Real\Owner::method() */';
$fakeDouble = "/** @return bool\n */ /** @see \Real\Owner::method() */";
$fakeHeredoc = <<<TXT
/**
 * @var \Real\Keep $x
 * @see \Real\LinkFn()
 * @see \Real\Owner::$member
 * @see \Real\Owner::method()
 */
TXT;
/* /** @var \Real\Keep @see \Real\LinkFn() */
// /** @see \Real\Owner::method() */

/** @return \Real\Keep */
function realTypeBefore() {}

/** @var Keep $short */
$realShort = null;

/**
 * @see \Real\LinkFn()
 * @see \Real\Owner::$member
 * @see \Real\Owner::method()
 */
class RealConsumer {}
`
	bytesSrc := []byte(src)
	_ = r7ParseDoc(t, bytesSrc)

	// All fake containers are outside PHPDoc; every real docblock tag token is inside.
	for _, container := range []string{
		`'/** @var Keep $x */ /** @see \Real\LinkFn() */ /** @see \Real\Owner::$member */ /** @see \Real\Owner::method() */'`,
		`"/** @return bool\n */ /** @see \Real\Owner::method() */"`,
		"TXT\n/**\n * @var \\Real\\Keep $x\n * @see \\Real\\LinkFn()\n * @see \\Real\\Owner::$member\n * @see \\Real\\Owner::method()\n */\nTXT",
		`/* /** @var \Real\Keep @see \Real\LinkFn() */`,
		`// /** @see \Real\Owner::method() */`,
	} {
		start := strings.Index(src, container)
		if start < 0 {
			t.Fatalf("fixture missing fake container %q", container)
		}
		for off := start; off < start+len(container); off++ {
			if IsOffsetInsidePhpDoc(bytesSrc, off) {
				t.Errorf("IsOffsetInsidePhpDoc(%d) = true inside fake container %q", off, container)
				break
			}
		}
	}
	realTypeBeforeStart := strings.Index(src, "/** @return \\Real\\Keep */")
	realShortStart := strings.Index(src, "/** @var Keep $short */")
	realConsumerStart := strings.Index(src, "/**\n * @see \\Real\\LinkFn()")
	if realTypeBeforeStart < 0 || realShortStart < 0 || realConsumerStart < 0 {
		t.Fatalf("fixture missing real docblock markers")
	}
	realKeepTok := realTypeBeforeStart + strings.Index("/** @return \\Real\\Keep */", `\Real\Keep`)
	realShortTok := realShortStart + strings.Index("/** @var Keep $short */", "Keep")
	realLinkTok := realConsumerStart + strings.Index("/**\n * @see \\Real\\LinkFn()", `\Real\LinkFn`)
	for _, off := range []int{realKeepTok, realShortTok, realLinkTok} {
		if !IsOffsetInsidePhpDoc(bytesSrc, off) {
			t.Errorf("IsOffsetInsidePhpDoc(%d) = false for real PHPDoc token", off)
		}
	}

	// Ranges cover only the real type tags.
	wantRanges := []string{`\Real\Keep`, "Keep"}
	if got := r7RangeTexts(t, bytesSrc); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	// Usages: two real class type usages plus the real function link.
	wantUsages := []r7UsageRow{
		{name: "Real\\Keep", span: `\Real\Keep`, start: realKeepTok, end: realKeepTok + len(`\Real\Keep`)},
		{name: "Real\\Keep", span: "Keep", start: realShortTok, end: realShortTok + len("Keep")},
		{name: "Real\\LinkFn", span: `\Real\LinkFn`, start: realLinkTok, end: realLinkTok + len(`\Real\LinkFn`)},
	}
	usages := r7UsageRows(t, bytesSrc)
	if !reflect.DeepEqual(usages, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %+v", usages, wantUsages)
	}
	for _, usage := range usages {
		if strings.Contains(usage.name, "bool\\n") || strings.Contains(usage.name, "void\\n") {
			t.Errorf("fake escaped newline type leaked as usage: %+v", usage)
		}
	}

	// AST metadata from the real docblock agrees with the raw PHPDoc API.
	syms := r7ExtractSymbols(t, src)
	realFn, ok := syms[`R7Consumers\realTypeBefore`]
	if !ok {
		t.Fatalf("realTypeBefore symbol missing")
	}
	if got := realFn.ReturnType.String(); got != "Real\\Keep" {
		t.Errorf("realTypeBefore ReturnType = %q, want %q", got, "Real\\Keep")
	}

	// Symbol edits rename both real type occurrences and nothing inside fake regions.
	symbolEdits := FindPhpDocEditsForSymbol(bytesSrc, "Real\\Keep", "Real\\Renamed")
	wantSymbolEdits := []r7EditRow{
		{start: realKeepTok, end: realKeepTok + len(`\Real\Keep`), old: `\Real\Keep`, new: `\Real\Renamed`},
		{start: realShortTok, end: realShortTok + len("Keep"), old: "Keep", new: "Renamed"},
	}
	gotSymbolEdits := r7EditRows(t, bytesSrc, symbolEdits)
	if !reflect.DeepEqual(gotSymbolEdits, wantSymbolEdits) {
		t.Errorf("FindPhpDocEditsForSymbol(Real\\Keep) = %+v, want %+v", gotSymbolEdits, wantSymbolEdits)
	}
	if len(gotSymbolEdits) == len(wantSymbolEdits) {
		applied := r7ApplyEdits(t, bytesSrc, symbolEdits)
		for _, fake := range []string{
			`'/** @var Keep $x */ /** @see \Real\LinkFn() */ /** @see \Real\Owner::$member */ /** @see \Real\Owner::method() */'`,
			"TXT\n/**\n * @var \\Real\\Keep $x\n * @see \\Real\\LinkFn()\n * @see \\Real\\Owner::$member\n * @see \\Real\\Owner::method()\n */\nTXT",
			`/* /** @var \Real\Keep @see \Real\LinkFn() */`,
		} {
			if !strings.Contains(applied, fake) {
				t.Errorf("symbol edits changed fake container %q\napplied:\n%s", fake, applied)
			}
		}
		if !strings.Contains(applied, `/** @return \Real\Renamed */`) || !strings.Contains(applied, `/** @var Renamed $short */`) {
			t.Errorf("symbol edits did not update real docblocks:\n%s", applied)
		}
	}

	// Namespace base and FQN replacement target only real FQN type usage.
	nsEdits := FindPhpDocEditsForNamespaceBase(bytesSrc, "Real", "NewReal")
	wantNSEdits := []r7EditRow{{
		start: realKeepTok,
		end:   realKeepTok + len(`\Real\Keep`),
		old:   `\Real\Keep`,
		new:   `\NewReal\Keep`,
	}}
	if got := r7EditRows(t, bytesSrc, nsEdits); !reflect.DeepEqual(got, wantNSEdits) {
		t.Errorf("FindPhpDocEditsForNamespaceBase = %+v, want %+v", got, wantNSEdits)
	}
	fqnEdits := FindPhpDocEditsForFullyQualifiedSymbolReplacement(bytesSrc, "Real\\Keep", "Replacement")
	wantFQNEdits := []r7EditRow{{
		start: realKeepTok,
		end:   realKeepTok + len(`\Real\Keep`),
		old:   `\Real\Keep`,
		new:   "Replacement",
	}}
	if got := r7EditRows(t, bytesSrc, fqnEdits); !reflect.DeepEqual(got, wantFQNEdits) {
		t.Errorf("FindPhpDocEditsForFullyQualifiedSymbolReplacement = %+v, want %+v", got, wantFQNEdits)
	}

	// Function reference edits: only the real @see link is renamed.
	fnEdits := FindPhpDocEditsForFunction(bytesSrc, "Real\\LinkFn", "Real\\RenamedFn")
	wantFnEdits := []r7EditRow{{
		start: realLinkTok,
		end:   realLinkTok + len(`\Real\LinkFn`),
		old:   `\Real\LinkFn`,
		new:   `\Real\RenamedFn`,
	}}
	gotFnEdits := r7EditRows(t, bytesSrc, fnEdits)
	if !reflect.DeepEqual(gotFnEdits, wantFnEdits) {
		t.Errorf("FindPhpDocEditsForFunction = %+v, want %+v", gotFnEdits, wantFnEdits)
	}
	gotFnLookupEdits := FindPhpDocEditsForFunctionWithLookup(bytesSrc, "Real\\LinkFn", "Real\\RenamedFn", func(candidate string) bool {
		return candidate == `Real\LinkFn`
	})
	if got := r7EditRows(t, bytesSrc, gotFnLookupEdits); !reflect.DeepEqual(got, wantFnEdits) {
		t.Errorf("FindPhpDocEditsForFunctionWithLookup = %+v, want %+v", got, wantFnEdits)
	}

	// Member edits: only the real member occurrences are renamed.
	realMemberTok := realConsumerStart + strings.Index(src[realConsumerStart:], "member")
	realMethodTok := realConsumerStart + strings.Index(src[realConsumerStart:], "method")
	memberEdits := FindPhpDocEditsForMember(bytesSrc, "Real\\Owner", "member", "renamedMember")
	wantMemberEdits := []r7EditRow{{
		start: realMemberTok,
		end:   realMemberTok + len("member"),
		old:   "member",
		new:   "renamedMember",
	}}
	if got := r7EditRows(t, bytesSrc, memberEdits); !reflect.DeepEqual(got, wantMemberEdits) {
		t.Errorf("FindPhpDocEditsForMember = %+v, want %+v", got, wantMemberEdits)
	}
	propEdits := FindPhpDocEditsForMemberKind(bytesSrc, "Real\\Owner", "member", "renamedMember", true)
	if got := r7EditRows(t, bytesSrc, propEdits); !reflect.DeepEqual(got, wantMemberEdits) {
		t.Errorf("FindPhpDocEditsForMemberKind(property) = %+v, want %+v", got, wantMemberEdits)
	}
	methodEdits := FindPhpDocEditsForMemberKind(bytesSrc, "Real\\Owner", "method", "renamedMethod", false)
	wantMethodEdits := []r7EditRow{{
		start: realMethodTok,
		end:   realMethodTok + len("method"),
		old:   "method",
		new:   "renamedMethod",
	}}
	if got := r7EditRows(t, bytesSrc, methodEdits); !reflect.DeepEqual(got, wantMethodEdits) {
		t.Errorf("FindPhpDocEditsForMemberKind(method) = %+v, want %+v", got, wantMethodEdits)
	}

	// Has-reference helpers agree with the same classification.
	if !PhpDocHasTypeReference(bytesSrc, "Real\\Keep") {
		t.Errorf("PhpDocHasTypeReference(Real\\Keep) = false, want true")
	}
	if !PhpDocHasResolvableShortTypeReference(bytesSrc, "Real\\Keep") {
		t.Errorf("PhpDocHasResolvableShortTypeReference(Real\\Keep) = false, want true from real Keep")
	}
	for _, fakeName := range []string{"Fake\\Only", "bool\\n", "void\\n"} {
		if PhpDocHasTypeReference(bytesSrc, fakeName) {
			t.Errorf("PhpDocHasTypeReference(%q) = true, want false", fakeName)
		}
	}

	fakeShortOnly := []byte(`<?php
namespace R7Consumers;
use Real\Keep;

$fake = '/** @var Keep $x */';
`)
	if PhpDocHasResolvableShortTypeReference(fakeShortOnly, "Real\\Keep") {
		t.Errorf("PhpDocHasResolvableShortTypeReference = true from fake short alias in string")
	}
	if PhpDocHasTypeReference(fakeShortOnly, "Real\\Keep") {
		t.Errorf("PhpDocHasTypeReference = true from fake short alias in string")
	}
}

func TestR7ASTMetadataFromRealDocBlocksAfterFakeStrings(t *testing.T) {
	src := `<?php
namespace App\Meta;

class DocTarget {
    public string $fakeSingle = '/** @var \Vendor\FakeDeclared */';
    public string $fakeDouble = "/** @return \Vendor\FakeReturned */";
    public string $fakeHeredoc = <<<TXT
/** @param \Vendor\FakeParam $p */
/** @var \Vendor\FakeDeclared */
TXT;

    /** @var \Vendor\Declared */
    public $declared;

    /** @return \Vendor\Returned */
    public function fetch() {}

    /** @param \Vendor\Param $p */
    public function accept($p) {}
}

$globalFake = '/** @template U of \Vendor\FakeBound */';

/**
 * @template T of \Vendor\Bound
 * @extends \Vendor\Base<T>
 */
class GenericTarget {}
`
	syms := r7ExtractSymbols(t, src)

	checks := []struct {
		symbol string
		field  string
		want   string
	}{
		{symbol: `App\Meta\DocTarget::$declared`, field: "DeclaredType", want: "Vendor\\Declared"},
		{symbol: `App\Meta\DocTarget::fetch`, field: "ReturnType", want: "Vendor\\Returned"},
		{symbol: `App\Meta\DocTarget::accept`, field: "ParamTypes", want: "$p=Vendor\\Param"},
		{symbol: `App\Meta\GenericTarget`, field: "TemplateParams", want: "T=Vendor\\Bound"},
		{symbol: `App\Meta\GenericTarget`, field: "TemplateArgs", want: "Vendor\\Base<T>"},
	}
	for _, check := range checks {
		sym, ok := syms[check.symbol]
		if !ok {
			t.Errorf("symbol %q not found", check.symbol)
			continue
		}
		var got string
		switch check.field {
		case "DeclaredType":
			got = sym.DeclaredType.String()
		case "ReturnType":
			got = sym.ReturnType.String()
		case "ParamTypes":
			got = sym.ParamTypes
		case "TemplateParams":
			got = sym.TemplateParams.String()
		case "TemplateArgs":
			got = sym.TemplateArgs
		default:
			t.Fatalf("unknown field %q", check.field)
		}
		if got != check.want {
			t.Errorf("%s %s = %q, want %q", check.symbol, check.field, got, check.want)
		}
	}
}

func TestR7ASTAndRawPHPDocAPIsAgreeAfterFakeStrings(t *testing.T) {
	src := `<?php
namespace App\Meta;

class DocTarget {
    public string $fakeSingle = '/** @var \Vendor\FakeDeclared */';
    public string $fakeDouble = "/** @return \Vendor\FakeReturned */";
    public string $fakeHeredoc = <<<TXT
/** @param \Vendor\FakeParam $p */
/** @var \Vendor\FakeDeclared */
TXT;

    /** @var \Vendor\Declared */
    public $declared;

    /** @return \Vendor\Returned */
    public function fetch() {}

    /** @param \Vendor\Param $p */
    public function accept($p) {}
}

$globalFake = '/** @template U of \Vendor\FakeBound */';

/**
 * @template T of \Vendor\Bound
 * @extends \Vendor\Base<T>
 */
class GenericTarget {}
`
	bytesSrc := []byte(src)
	syms := r7ExtractSymbols(t, src)
	declared := syms[`App\Meta\DocTarget::$declared`].DeclaredType.String()
	ret := syms[`App\Meta\DocTarget::fetch`].ReturnType.String()
	params := syms[`App\Meta\DocTarget::accept`].ParamTypes
	bound := syms[`App\Meta\GenericTarget`].TemplateParams.String()
	extends := syms[`App\Meta\GenericTarget`].TemplateArgs

	// Raw ranges must correspond only to the real docblocks that feed AST metadata.
	wantRanges := []string{`\Vendor\Declared`, `\Vendor\Returned`, `\Vendor\Param`, `\Vendor\Bound`, `\Vendor\Base<T>`}
	if got := r7RangeTexts(t, bytesSrc); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	// Raw usages must contain the real types and no fake string types.
	usages := r7UsageRows(t, bytesSrc)
	wantUsages := []r7UsageRow{
		{name: "Vendor\\Declared", span: `\Vendor\Declared`},
		{name: "Vendor\\Returned", span: `\Vendor\Returned`},
		{name: "Vendor\\Param", span: `\Vendor\Param`},
		{name: "Vendor\\Bound", span: `\Vendor\Bound`},
		{name: "Vendor\\Base", span: `\Vendor\Base`},
	}
	if len(usages) != len(wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %+v, want %d real usages %+v", usages, len(wantUsages), wantUsages)
	} else {
		for i, want := range wantUsages {
			if usages[i].name != want.name || usages[i].span != want.span {
				t.Errorf("usage[%d] = {name:%q span:%q}, want {name:%q span:%q}", i, usages[i].name, usages[i].span, want.name, want.span)
			}
		}
	}
	for _, usage := range usages {
		if strings.Contains(usage.name, "Fake") || strings.Contains(usage.span, "Fake") {
			t.Errorf("fake string type leaked into raw PHPDoc usages: %+v", usage)
		}
	}

	// Agreement between AST metadata and raw PHPDoc APIs for real docblocks.
	for _, want := range []string{declared, ret, `Vendor\Param`, `Vendor\Bound`, extends} {
		if !strings.Contains(strings.Join(wantRanges, "\n"), want) && want != params && !strings.Contains(params, want) {
			t.Errorf("AST metadata value %q not represented by raw ranges %q or params %q", want, wantRanges, params)
		}
	}
	if strings.Contains(declared, "Fake") || strings.Contains(ret, "Fake") || strings.Contains(params, "Fake") || strings.Contains(bound, "Fake") || strings.Contains(extends, "Fake") {
		t.Errorf("AST metadata captured fake string docblock: declared=%q ret=%q params=%q bound=%q extends=%q", declared, ret, params, bound, extends)
	}
}

func TestR7BareDocBlockSnippetCompatibility(t *testing.T) {
	// Bare docblock snippet without <?php, matching FR3 block-only fixtures.
	functionSnippet := []byte(`/**
 * @see \App\Foo
 * @uses \App\Foo()
 * @link \App\Foo
 */`)
	edits := FindPhpDocEditsForFunction(functionSnippet, `\App\Foo`, `App\Bar`)
	if len(edits) != 3 {
		t.Fatalf("FindPhpDocEditsForFunction bare snippet edits = %#v, want three", edits)
	}
	if got, want := r7ApplyEdits(t, functionSnippet, edits), `/**
 * @see \App\Bar
 * @uses \App\Bar()
 * @link \App\Bar
 */`; got != want {
		t.Errorf("bare function link snippet edited to %q, want %q", got, want)
	}

	symbolSnippet := []byte("/** @var \\App\\Foo $x */")
	wantRanges := []string{`\App\Foo`}
	if got := r7RangeTexts(t, symbolSnippet); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges bare snippet = %q, want %q", got, wantRanges)
	}
	wantSymbolEdits := []r7EditRow{{
		start: strings.Index(string(symbolSnippet), `\App\Foo`),
		end:   strings.Index(string(symbolSnippet), `\App\Foo`) + len(`\App\Foo`),
		old:   `\App\Foo`,
		new:   `\App\Bar`,
	}}
	if got := r7EditRows(t, symbolSnippet, FindPhpDocEditsForSymbol(symbolSnippet, "App\\Foo", "App\\Bar")); !reflect.DeepEqual(got, wantSymbolEdits) {
		t.Errorf("FindPhpDocEditsForSymbol bare snippet = %+v, want %+v", got, wantSymbolEdits)
	}
	if got := r7EditRows(t, symbolSnippet, FindPhpDocEditsForNamespaceBase(symbolSnippet, "App", "Vendor")); !reflect.DeepEqual(got, []r7EditRow{{
		start: wantSymbolEdits[0].start,
		end:   wantSymbolEdits[0].end,
		old:   `\App\Foo`,
		new:   `\Vendor\Foo`,
	}}) {
		t.Errorf("FindPhpDocEditsForNamespaceBase bare snippet = %+v", got)
	}
	if !PhpDocHasTypeReference(symbolSnippet, "App\\Foo") {
		t.Errorf("PhpDocHasTypeReference bare snippet = false, want true")
	}

	memberSnippet := []byte(`/**
 * @var Foo::$bar
 * @return Foo::bar()
 */`)
	memberEdits := FindPhpDocEditsForMember(memberSnippet, "Foo", "bar", "baz")
	if len(memberEdits) != 2 {
		t.Fatalf("FindPhpDocEditsForMember bare snippet edits = %#v, want two", memberEdits)
	}
	typeSnippet := []byte(`/** @return \App\Foo */`)
	at := strings.Index(string(typeSnippet), `\App\Foo`)
	if !IsOffsetInsidePhpDoc(typeSnippet, at) {
		t.Errorf("IsOffsetInsidePhpDoc bare snippet type offset = false, want true")
	}
}

func r7ExtractSymbols(t *testing.T, src string) map[string]Symbol {
	t.Helper()
	doc := r7ParseDoc(t, []byte(src))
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
