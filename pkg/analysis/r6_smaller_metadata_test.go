package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Regression tests for WS6a: non-$this variable tokens in PHPDoc type positions
// are never accepted as types, ranges, edits, or usages, while $this remains a
// valid type token and real types still work.

func r6smParse(t *testing.T, src []byte) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), src, "r6_smaller_metadata.php")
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

func r6smExtractSymbols(t *testing.T, src string) map[string]Symbol {
	t.Helper()
	doc := r6smParse(t, []byte(src))
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	byName := make(map[string]Symbol, len(symbols))
	for _, symbol := range symbols {
		byName[symbol.Name] = symbol
	}
	return byName
}

func r6smSymbolField(t *testing.T, syms map[string]Symbol, symbol, field string) string {
	t.Helper()
	sym, ok := syms[symbol]
	if !ok {
		t.Fatalf("symbol %q not found", symbol)
	}
	switch field {
	case "return":
		return sym.ReturnType.String()
	case "declared":
		return sym.DeclaredType.String()
	case "params":
		return sym.ParamTypes
	case "template":
		return sym.TemplateParams.String()
	case "templateArgs":
		return sym.TemplateArgs
	}
	t.Fatalf("unknown symbol field %q", field)
	return ""
}

func r6smRangeRows(t *testing.T, src []byte) []PhpDocTypeRange {
	t.Helper()
	ranges := FindPhpDocTypeRanges(src)
	for i, r := range ranges {
		if r.Start < 0 || r.End > len(src) || r.Start >= r.End {
			t.Fatalf("FindPhpDocTypeRanges returned invalid range [%d,%d) for content length %d", r.Start, r.End, len(src))
		}
		if i > 0 && r.Start < ranges[i-1].End {
			t.Fatalf("FindPhpDocTypeRanges returned overlapping/unsorted ranges: [%d,%d) after [%d,%d)", r.Start, r.End, ranges[i-1].Start, ranges[i-1].End)
		}
	}
	return ranges
}

func r6smRangeTexts(t *testing.T, src []byte) []string {
	t.Helper()
	rows := r6smRangeRows(t, src)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = string(src[row.Start:row.End])
	}
	return out
}

type r6smUsageRow struct {
	name  string
	span  string
	start int
	end   int
}

func r6smUsageRows(t *testing.T, src []byte) []r6smUsageRow {
	t.Helper()
	doc := r6smParse(t, src)
	usages := ExtractPhpDocUsageSymbols(doc)
	rows := make([]r6smUsageRow, 0, len(usages))
	for _, usage := range usages {
		start, end := int(usage.Range.StartByte), int(usage.Range.EndByte)
		if start < 0 || end > len(src) || start >= end {
			t.Fatalf("PHPDoc usage %q has invalid range [%d,%d) for content length %d", usage.Name, start, end, len(src))
		}
		rows = append(rows, r6smUsageRow{
			name:  usage.Name,
			span:  string(src[start:end]),
			start: start,
			end:   end,
		})
	}
	return rows
}

func r6smUsageSummaries(rows []r6smUsageRow) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.name + "@" + row.span
	}
	return out
}

type r6smEditRow struct {
	start       int
	end         int
	old         string
	replacement string
}

func r6smEditRows(t *testing.T, src []byte, edits []PhpDocEdit) []r6smEditRow {
	t.Helper()
	rows := make([]r6smEditRow, 0, len(edits))
	for i, edit := range edits {
		if edit.Start < 0 || edit.End > len(src) || edit.Start >= edit.End {
			t.Fatalf("edit #%d has invalid range [%d,%d) for content length %d", i, edit.Start, edit.End, len(src))
		}
		rows = append(rows, r6smEditRow{
			start:       edit.Start,
			end:         edit.End,
			old:         string(src[edit.Start:edit.End]),
			replacement: edit.Text,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].start != rows[j].start {
			return rows[i].start < rows[j].start
		}
		return rows[i].end < rows[j].end
	})
	for i := 1; i < len(rows); i++ {
		if rows[i].start < rows[i-1].end {
			t.Fatalf("edits overlap: [%d,%d) and [%d,%d)", rows[i-1].start, rows[i-1].end, rows[i].start, rows[i].end)
		}
	}
	return rows
}

func r6smEditSummaries(rows []r6smEditRow) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.old + "->" + row.replacement
	}
	return out
}

func r6smTokenOccurrences(src []byte, token string) [][2]int {
	var out [][2]int
	for offset := 0; offset <= len(src)-len(token); {
		idx := strings.Index(string(src[offset:]), token)
		if idx < 0 {
			break
		}
		start := offset + idx
		out = append(out, [2]int{start, start + len(token)})
		offset = start + len(token)
	}
	return out
}

func r6smAssertNoRangesOverlapToken(t *testing.T, src []byte, token, label string) {
	t.Helper()
	ranges := r6smRangeRows(t, src)
	occurrences := r6smTokenOccurrences(src, token)
	for _, r := range ranges {
		for _, occ := range occurrences {
			if r.Start < occ[1] && r.End > occ[0] {
				t.Errorf("%s: range %q [%d,%d) overlaps forbidden token %q at [%d,%d)", label, string(src[r.Start:r.End]), r.Start, r.End, token, occ[0], occ[1])
			}
		}
	}
}

func r6smAssertNoEditsOverlapToken(t *testing.T, src []byte, token, label string, edits []PhpDocEdit) {
	t.Helper()
	occurrences := r6smTokenOccurrences(src, token)
	for _, edit := range edits {
		for _, occ := range occurrences {
			if edit.Start < occ[1] && edit.End > occ[0] {
				t.Errorf("%s: edit %q->%q [%d,%d) overlaps forbidden token %q at [%d,%d)", label, string(src[edit.Start:edit.End]), edit.Text, edit.Start, edit.End, token, occ[0], occ[1])
			}
		}
	}
}

func r6smAssertNoUsagesOverlapToken(t *testing.T, src []byte, token, label string, usages []r6smUsageRow) {
	t.Helper()
	occurrences := r6smTokenOccurrences(src, token)
	for _, usage := range usages {
		for _, occ := range occurrences {
			if usage.start < occ[1] && usage.end > occ[0] {
				t.Errorf("%s: usage %q [%d,%d)=%q overlaps forbidden token %q at [%d,%d)", label, usage.name, usage.start, usage.end, usage.span, token, occ[0], occ[1])
			}
		}
	}
}

func r6smAssertZeroEdits(t *testing.T, label string, src []byte, edits []PhpDocEdit) {
	t.Helper()
	if len(edits) != 0 {
		t.Errorf("%s returned %d edits %v, want none", label, len(edits), r6smEditSummaries(r6smEditRows(t, src, edits)))
	}
}

func TestR6SmallerMetadataReturnVariableIsNotType(t *testing.T) {
	t.Run("php_excel_xmlwriter_get_data", func(t *testing.T) {
		src := []byte(`<?php
class PHPExcel_Shared_XMLWriter {
    /** @return $data */
    public function getData() {}

    /** @return $data trailing description */
    public function getDataDescribed() {}
}
`)
		syms := r6smExtractSymbols(t, string(src))
		for _, symbol := range []string{
			"PHPExcel_Shared_XMLWriter::getData",
			"PHPExcel_Shared_XMLWriter::getDataDescribed",
		} {
			if got := r6smSymbolField(t, syms, symbol, "return"); got != "" {
				t.Errorf("%s ReturnType = %q, want empty", symbol, got)
			}
		}

		if ranges := r6smRangeTexts(t, src); len(ranges) != 0 {
			t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", ranges)
		}
		usages := r6smUsageRows(t, src)
		if len(usages) != 0 {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want no usages", r6smUsageSummaries(usages))
		}

		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(data)", src,
			FindPhpDocEditsForSymbol(src, "data", "renamedData"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMember(data)", src,
			FindPhpDocEditsForMember(src, "PHPExcel_Shared_XMLWriter", "data", "renamedData"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property)", src,
			FindPhpDocEditsForMemberKind(src, "PHPExcel_Shared_XMLWriter", "data", "renamedData", true))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method)", src,
			FindPhpDocEditsForMemberKind(src, "PHPExcel_Shared_XMLWriter", "data", "renamedData", false))

		r6smAssertNoRangesOverlapToken(t, src, "$data", "PHPExcel getData")
		r6smAssertNoEditsOverlapToken(t, src, "$data", "PHPExcel getData",
			FindPhpDocEditsForSymbol(src, "data", "renamedData"))
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "PHPExcel getData", usages)
	})

	t.Run("return_variable_contract", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
use Vendor\Thing;
use Vendor\Payload as data;

class XMLWriter {
    /** @return $data */
    public function getData() {}

    /** @return $data trailing description */
    public function getDataDescribed() {}

    /** @return ?$data */
    public function nullableData() {}

    /** @return $data|Thing */
    public function unionStartingWithData() {}

    /** @return Thing|$data */
    public function unionEndingWithData() {}

    /** @return array<int, $data> */
    public function genericData() {}

    /** @return $this */
    public function fluent() {}

    /** @return $this trailing description */
    public function fluentDescribed() {}

    /** @return Thing description */
    public function realThing() {}
}
`)
		syms := r6smExtractSymbols(t, string(src))

		type metadataCase struct {
			symbol string
			want   string
		}
		for _, tc := range []metadataCase{
			{symbol: "App\\XMLWriter::getData", want: ""},
			{symbol: "App\\XMLWriter::getDataDescribed", want: ""},
			{symbol: "App\\XMLWriter::nullableData", want: ""},
			{symbol: "App\\XMLWriter::unionStartingWithData", want: ""},
			{symbol: "App\\XMLWriter::unionEndingWithData", want: ""},
			{symbol: "App\\XMLWriter::genericData", want: ""},
			{symbol: "App\\XMLWriter::fluent", want: "App\\XMLWriter"},
			{symbol: "App\\XMLWriter::fluentDescribed", want: "App\\XMLWriter"},
			{symbol: "App\\XMLWriter::realThing", want: "Vendor\\Thing"},
		} {
			if got := r6smSymbolField(t, syms, tc.symbol, "return"); got != tc.want {
				t.Errorf("%s ReturnType = %q, want %q", tc.symbol, got, tc.want)
			}
		}

		wantRanges := []string{"$this", "$this", "Thing"}
		if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
			t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
		}

		usages := r6smUsageRows(t, src)
		wantUsages := []string{"Vendor\\Thing@Thing"}
		if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
		}

		dataEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\renamedData")
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\data)", src, dataEdits)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Payload)", src,
			FindPhpDocEditsForSymbol(src, "Vendor\\Payload", "Vendor\\RenamedPayload"))

		thingEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
		wantThingEdits := []string{"Thing->RenamedThing"}
		if got := r6smEditSummaries(thingEdits); !reflect.DeepEqual(got, wantThingEdits) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, wantThingEdits)
		}

		r6smAssertZeroEdits(t, "FindPhpDocEditsForMember(data)", src,
			FindPhpDocEditsForMember(src, "App\\XMLWriter", "data", "renamedData"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property)", src,
			FindPhpDocEditsForMemberKind(src, "App\\XMLWriter", "data", "renamedData", true))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method)", src,
			FindPhpDocEditsForMemberKind(src, "App\\XMLWriter", "data", "renamedData", false))

		if !PhpDocHasTypeReference(src, "Vendor\\Thing") {
			t.Errorf("PhpDocHasTypeReference(Vendor\\Thing) = false, want true")
		}
		if PhpDocHasTypeReference(src, "Vendor\\Payload") {
			t.Errorf("PhpDocHasTypeReference(Vendor\\Payload) = true, want false")
		}
		if PhpDocHasTypeReference(src, "App\\data") {
			t.Errorf("PhpDocHasTypeReference(App\\data) = true, want false")
		}

		r6smAssertNoRangesOverlapToken(t, src, "$data", "return variable contract")
		r6smAssertNoEditsOverlapToken(t, src, "$data", "return variable contract", dataEdits)
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "return variable contract", usages)
	})
}

func TestR6SmallerMetadataThrowsVariableIsNotType(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\RealException;
use Vendor\Error as e;

class Thrower {
    /** @throws $e */
    public function bare() {}

    /** @throws $e trailing description */
    public function described() {}

    /** @throws RealException $e description */
    public function real() {}

    /** @throws \Vendor\QualifiedException $e */
    public function qualified() {}
}
`)
	syms := r6smExtractSymbols(t, string(src))
	for _, symbol := range []string{
		"App\\Thrower::bare",
		"App\\Thrower::described",
		"App\\Thrower::real",
		"App\\Thrower::qualified",
	} {
		if got := r6smSymbolField(t, syms, symbol, "return"); got != "" {
			t.Errorf("%s ReturnType = %q, want empty", symbol, got)
		}
	}
	for _, symbol := range syms {
		for field, value := range map[string]string{
			"ReturnType":   symbol.ReturnType.String(),
			"DeclaredType": symbol.DeclaredType.String(),
			"ParamTypes":   symbol.ParamTypes,
		} {
			if strings.Contains(value, "$e") {
				t.Errorf("%s %s = %q, must not contain invalid $e", symbol.Name, field, value)
			}
		}
	}

	wantRanges := []string{"RealException", "\\Vendor\\QualifiedException"}
	if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	usages := r6smUsageRows(t, src)
	wantUsages := []string{
		"Vendor\\RealException@RealException",
		"Vendor\\QualifiedException@\\Vendor\\QualifiedException",
	}
	if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
	}

	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\e)", src,
		FindPhpDocEditsForSymbol(src, "App\\e", "App\\renamedE"))
	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Error)", src,
		FindPhpDocEditsForSymbol(src, "Vendor\\Error", "Vendor\\RenamedError"))
	r6smAssertZeroEdits(t, "FindPhpDocEditsForMember(e)", src,
		FindPhpDocEditsForMember(src, "App\\Thrower", "e", "renamedE"))
	r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property)", src,
		FindPhpDocEditsForMemberKind(src, "App\\Thrower", "e", "renamedE", true))
	r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method)", src,
		FindPhpDocEditsForMemberKind(src, "App\\Thrower", "e", "renamedE", false))

	realEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\RealException", "Vendor\\RenamedException"))
	if got, want := r6smEditSummaries(realEdits), []string{"RealException->RenamedException"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\RealException) = %q, want %q", got, want)
	}

	r6smAssertNoRangesOverlapToken(t, src, "$e", "throws variable")
	r6smAssertNoEditsOverlapToken(t, src, "$e", "throws variable",
		FindPhpDocEditsForSymbol(src, "App\\e", "App\\renamedE"))
	r6smAssertNoUsagesOverlapToken(t, src, "$e", "throws variable", usages)

	doc := r6smParse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	_, withDeps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	collected := CollectTypeDependencies(doc, symbols)
	if !reflect.DeepEqual(withDeps, collected) {
		t.Fatalf("ResolveLocalUsageTypesWithDeps = %v, CollectTypeDependencies = %v", withDeps, collected)
	}
	depSet := make(map[string]struct{}, len(collected))
	for _, dep := range collected {
		if strings.Contains(dep, "$") {
			t.Errorf("dependency %q contains invalid $ token", dep)
		}
		depSet[strings.TrimPrefix(dep, "\\")] = struct{}{}
	}
	for _, want := range []string{"Vendor\\RealException", "Vendor\\QualifiedException"} {
		if _, ok := depSet[want]; !ok {
			t.Errorf("dependencies %v missing %q", collected, want)
		}
	}
	for _, forbidden := range []string{
		"e", "App\\e", "E", "App\\E", "Vendor\\Error",
		"data", "App\\data", "Vendor\\Payload",
	} {
		if _, ok := depSet[forbidden]; ok {
			t.Errorf("dependencies %v unexpectedly contain %q", collected, forbidden)
		}
	}
}

func TestR6SmallerMetadataOtherTypePositionsRejectVariables(t *testing.T) {
	t.Run("param", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
use Vendor\Payload as data;
use Vendor\Thing;

class Params {
    /** @param $data */
    public function onlyVar($data) {}

    /** @param $data $e */
    public function varAsType($data, $e) {}

    /** @param $data int description */
    public function legacyVarFirst($data) {}

    /** @param int $data */
    public function validFormal($data) {}

    /** @param Thing $data description */
    public function typedFormal($data) {}

    /** @param callable(int $data): Thing $cb */
    public function callableFormal($cb) {}
}
`)
		syms := r6smExtractSymbols(t, string(src))
		wantParams := map[string]string{
			"App\\Params::onlyVar":        "$data=",
			"App\\Params::varAsType":      "$data=;$e=",
			"App\\Params::legacyVarFirst": "$data=int",
			"App\\Params::validFormal":    "$data=int",
			"App\\Params::typedFormal":    "$data=Vendor\\Thing",
			"App\\Params::callableFormal": "$cb=callable",
		}
		for symbol, want := range wantParams {
			if got := r6smSymbolField(t, syms, symbol, "params"); got != want {
				t.Errorf("%s ParamTypes = %q, want %q", symbol, got, want)
			}
		}

		wantRanges := []string{
			"int",
			"int",
			"Thing",
			"callable(int $data): Thing",
		}
		if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
			t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
		}

		usages := r6smUsageRows(t, src)
		wantUsages := []string{
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
		}
		if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
		}

		dataEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\renamedData")
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\data)", src, dataEdits)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Payload)", src,
			FindPhpDocEditsForSymbol(src, "Vendor\\Payload", "Vendor\\RenamedPayload"))

		thingEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
		if got, want := r6smEditSummaries(thingEdits), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
		}

		r6smAssertZeroEdits(t, "FindPhpDocEditsForMember(data)", src,
			FindPhpDocEditsForMember(src, "App\\Params", "data", "renamedData"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property)", src,
			FindPhpDocEditsForMemberKind(src, "App\\Params", "data", "renamedData", true))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method)", src,
			FindPhpDocEditsForMemberKind(src, "App\\Params", "data", "renamedData", false))

		// The valid callable formal range legitimately spans the whole signature,
		// but no separate span/edit/usage may target the formal token itself.
		for _, r := range r6smRangeRows(t, src) {
			text := string(src[r.Start:r.End])
			if text == "$data" {
				t.Errorf("FindPhpDocTypeRanges emitted standalone formal token range %q", text)
			}
			if strings.Contains(text, "$data") && text != "callable(int $data): Thing" {
				t.Errorf("FindPhpDocTypeRanges emitted unexpected range %q containing formal token", text)
			}
		}
		r6smAssertNoEditsOverlapToken(t, src, "$data", "param positions", dataEdits)
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "param positions", usages)
	})

	t.Run("var_and_property", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
use Vendor\Payload as data;
use Vendor\Thing;

class VarBareOnly {
    /** @var $data */
    public $data;
}

class VarAsType {
    /** @var $data $e */
    public $data;
}

class VarLegacy {
    /** @var $data int description */
    public $data;
}

class VarTyped {
    /** @var Thing $data description */
    public $data;
}

/** @property $data */
class PropBareOnly {
    public $data;
}

/** @property $data $e */
class PropAsType {
    public $data;
}

/** @property $data int description */
class PropLegacy {
    public $data;
}

/** @property Thing $data description */
class PropTyped {
    public $data;
}
`)
		syms := r6smExtractSymbols(t, string(src))
		wantDeclared := map[string]string{
			"App\\VarBareOnly::$data":  "",
			"App\\VarAsType::$data":    "",
			"App\\VarLegacy::$data":    "int",
			"App\\VarTyped::$data":     "Vendor\\Thing",
			"App\\PropBareOnly::$data": "",
			"App\\PropAsType::$data":   "",
			"App\\PropLegacy::$data":   "int",
			"App\\PropTyped::$data":    "Vendor\\Thing",
		}
		for symbol, want := range wantDeclared {
			if got := r6smSymbolField(t, syms, symbol, "declared"); got != want {
				t.Errorf("%s DeclaredType = %q, want %q", symbol, got, want)
			}
		}

		wantRanges := []string{"int", "Thing", "int", "Thing"}
		if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
			t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
		}

		usages := r6smUsageRows(t, src)
		wantUsages := []string{
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
		}
		if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
		}

		dataEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\renamedData")
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\data)", src, dataEdits)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Payload)", src,
			FindPhpDocEditsForSymbol(src, "Vendor\\Payload", "Vendor\\RenamedPayload"))

		thingEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
		if got, want := r6smEditSummaries(thingEdits), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
		}

		for _, class := range []string{
			"App\\VarBareOnly", "App\\VarAsType", "App\\VarLegacy", "App\\VarTyped",
			"App\\PropBareOnly", "App\\PropAsType", "App\\PropLegacy", "App\\PropTyped",
		} {
			r6smAssertZeroEdits(t, "FindPhpDocEditsForMember("+class+")", src,
				FindPhpDocEditsForMember(src, class, "data", "renamedData"))
			r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property, "+class+")", src,
				FindPhpDocEditsForMemberKind(src, class, "data", "renamedData", true))
			r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method, "+class+")", src,
				FindPhpDocEditsForMemberKind(src, class, "data", "renamedData", false))
		}

		r6smAssertNoRangesOverlapToken(t, src, "$data", "var/property positions")
		r6smAssertNoEditsOverlapToken(t, src, "$data", "var/property positions", dataEdits)
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "var/property positions", usages)
	})

	t.Run("extends_implements_template_and_callable", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
use Vendor\Payload as data;
use Vendor\Error as e;
use Vendor\Thing;

/** @extends $data */
class ExtendsVar {}

/** @implements $e */
class ImplementsVar {}

/** @template T of $data */
class TemplateVar {}

/** @extends Thing */
class ExtendsValid {}

/** @implements Thing */
class ImplementsValid {}

class CallableReturns {
    /** @return callable(int): $data */
    public function returnVar() {}

    /** @return callable(array<int, $data>): void */
    public function nestedVar() {}
}
`)
		syms := r6smExtractSymbols(t, string(src))
		for _, tc := range []struct {
			symbol string
			field  string
			want   string
		}{
			{symbol: "App\\ExtendsVar", field: "templateArgs", want: ""},
			{symbol: "App\\ImplementsVar", field: "templateArgs", want: ""},
			{symbol: "App\\TemplateVar", field: "template", want: "T"},
			{symbol: "App\\ExtendsValid", field: "templateArgs", want: "Vendor\\Thing"},
			{symbol: "App\\ImplementsValid", field: "templateArgs", want: "Vendor\\Thing"},
			{symbol: "App\\CallableReturns::returnVar", field: "return", want: ""},
			{symbol: "App\\CallableReturns::nestedVar", field: "return", want: ""},
		} {
			if got := r6smSymbolField(t, syms, tc.symbol, tc.field); got != tc.want {
				t.Errorf("%s %s = %q, want %q", tc.symbol, tc.field, got, tc.want)
			}
		}

		wantRanges := []string{"Thing", "Thing"}
		if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
			t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
		}

		usages := r6smUsageRows(t, src)
		wantUsages := []string{
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
		}
		if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
		}

		dataEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\renamedData")
		eEdits := FindPhpDocEditsForSymbol(src, "App\\e", "App\\renamedE")
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\data)", src, dataEdits)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\e)", src, eEdits)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Payload)", src,
			FindPhpDocEditsForSymbol(src, "Vendor\\Payload", "Vendor\\RenamedPayload"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Error)", src,
			FindPhpDocEditsForSymbol(src, "Vendor\\Error", "Vendor\\RenamedError"))

		thingEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
		if got, want := r6smEditSummaries(thingEdits), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
		}

		r6smAssertZeroEdits(t, "FindPhpDocEditsForMember(ExtendsVar)", src,
			FindPhpDocEditsForMember(src, "App\\ExtendsVar", "data", "renamedData"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property, ImplementsVar)", src,
			FindPhpDocEditsForMemberKind(src, "App\\ImplementsVar", "e", "renamedE", true))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method, CallableReturns)", src,
			FindPhpDocEditsForMemberKind(src, "App\\CallableReturns", "data", "renamedData", false))

		r6smAssertNoRangesOverlapToken(t, src, "$data", "other type positions")
		r6smAssertNoRangesOverlapToken(t, src, "$e", "other type positions")
		r6smAssertNoEditsOverlapToken(t, src, "$data", "other type positions", dataEdits)
		r6smAssertNoEditsOverlapToken(t, src, "$e", "other type positions", eEdits)
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "other type positions", usages)
		r6smAssertNoUsagesOverlapToken(t, src, "$e", "other type positions", usages)
	})
}

func TestR6SmallerMetadataPositiveControls(t *testing.T) {
	t.Run("real_types_alongside_invalid_docblocks", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
use Vendor\Payload as data;
use Vendor\Thing;

class Positive {
    /** @return $data */
    public function invalidReturn() {}

    /** @return Thing description */
    public function validReturn() {}

    /** @param $p (int) description */
    public function validLegacyParam($p) {}

    /** @param Thing $p */
    public function validTypedParam($p) {}

    /** @var Thing $p */
    public $p;

    /** @throws Thing $e description */
    public function validThrows() {}

    /** @return $this */
    public function validThis() {}

    /** @return callable(int $data): Thing */
    public function validCallable() {}
}

/** @extends Thing */
class PositiveChild {}

/** @template T of Thing */
class PositiveTemplate {}
`)
		syms := r6smExtractSymbols(t, string(src))
		for _, tc := range []struct {
			symbol string
			field  string
			want   string
		}{
			{symbol: "App\\Positive::invalidReturn", field: "return", want: ""},
			{symbol: "App\\Positive::validReturn", field: "return", want: "Vendor\\Thing"},
			{symbol: "App\\Positive::validLegacyParam", field: "params", want: "$p=int"},
			{symbol: "App\\Positive::validTypedParam", field: "params", want: "$p=Vendor\\Thing"},
			{symbol: "App\\Positive::$p", field: "declared", want: "Vendor\\Thing"},
			{symbol: "App\\Positive::validThis", field: "return", want: "App\\Positive"},
			{symbol: "App\\Positive::validCallable", field: "return", want: "callable"},
			{symbol: "App\\PositiveChild", field: "templateArgs", want: "Vendor\\Thing"},
			{symbol: "App\\PositiveTemplate", field: "template", want: "T=Thing"},
		} {
			if got := r6smSymbolField(t, syms, tc.symbol, tc.field); got != tc.want {
				t.Errorf("%s %s = %q, want %q", tc.symbol, tc.field, got, tc.want)
			}
		}

		wantRanges := []string{
			"Thing",
			"(int)",
			"Thing",
			"Thing",
			"Thing",
			"$this",
			"callable(int $data): Thing",
			"Thing",
			"Thing",
		}
		if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
			t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
		}

		usages := r6smUsageRows(t, src)
		wantUsages := []string{
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
			"Vendor\\Thing@Thing",
		}
		if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
			t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
		}

		thingEdits := r6smEditRows(t, src, FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
		wantEdits := make([]string, len(wantUsages))
		for i := range wantEdits {
			wantEdits[i] = "Thing->RenamedThing"
		}
		if got := r6smEditSummaries(thingEdits); !reflect.DeepEqual(got, wantEdits) {
			t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, wantEdits)
		}

		dataEdits := FindPhpDocEditsForSymbol(src, "App\\data", "App\\renamedData")
		r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(App\\data)", src, dataEdits)
		r6smAssertNoEditsOverlapToken(t, src, "$data", "positive controls", dataEdits)
		r6smAssertNoUsagesOverlapToken(t, src, "$data", "positive controls", usages)
	})

	t.Run("member_edits_still_work", func(t *testing.T) {
		src := []byte(`<?php
namespace App;
/**
 * @var RealWriter::$data
 * @var $this->data
 */
class RealWriter {
    public $data;
}
`)
		memberEdits := r6smEditRows(t, src, FindPhpDocEditsForMember(src, "App\\RealWriter", "data", "payload"))
		if got, want := r6smEditSummaries(memberEdits), []string{"data->payload", "data->payload"}; !reflect.DeepEqual(got, want) {
			t.Errorf("FindPhpDocEditsForMember = %q, want %q", got, want)
		}
		propertyEdits := r6smEditRows(t, src, FindPhpDocEditsForMemberKind(src, "App\\RealWriter", "data", "payload", true))
		if got, want := r6smEditSummaries(propertyEdits), []string{"data->payload", "data->payload"}; !reflect.DeepEqual(got, want) {
			t.Errorf("FindPhpDocEditsForMemberKind(property) = %q, want %q", got, want)
		}
		methodEdits := FindPhpDocEditsForMemberKind(src, "App\\RealWriter", "data", "payload", false)
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method)", src, methodEdits)
	})
}

// Regression tests for WS6b: by-reference and variadic PHPDoc parameters keep
// declaration-side normalized metadata keys ($logger/$values) while markers
// stay out of type ranges, edits, usages, and dependencies.

func TestR6SmallerMetadataByRefParamTypes(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing;

/** @param int &$logger */
function typeFirst(&$logger) {}

/** @param int & $logger */
function typeFirstSpaced(&$logger) {}

/** @param $logger int */
function varFirst(&$logger) {}

/** @param &$logger int */
function varFirstByRef(&$logger) {}

/** @param Thing &$logger */
function classTypeFirst(&$logger) {}

/** @param $logger Thing */
function classVarFirst(&$logger) {}
`)
	syms := r6smExtractSymbols(t, string(src))
	wantParams := map[string]string{
		"App\\typeFirst":       "$logger=int",
		"App\\typeFirstSpaced": "$logger=int",
		"App\\varFirst":        "$logger=int",
		"App\\varFirstByRef":   "$logger=int",
		"App\\classTypeFirst":  "$logger=Vendor\\Thing",
		"App\\classVarFirst":   "$logger=Vendor\\Thing",
	}
	for symbol, want := range wantParams {
		if got := r6smSymbolField(t, syms, symbol, "params"); got != want {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, want)
		}
	}

	wantRanges := []string{"int", "int", "int", "int", "Thing", "Thing"}
	if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	usages := r6smUsageRows(t, src)
	wantUsages := []string{
		"Vendor\\Thing@Thing",
		"Vendor\\Thing@Thing",
	}
	if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
	}

	thingEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing")
	if got, want := r6smEditSummaries(r6smEditRows(t, src, thingEdits)), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
	}

	r6smAssertNoRangesOverlapToken(t, src, "$logger", "by-ref param types")
	r6smAssertNoRangesOverlapToken(t, src, "&", "by-ref param types")
	r6smAssertNoEditsOverlapToken(t, src, "$logger", "by-ref param types", thingEdits)
	r6smAssertNoEditsOverlapToken(t, src, "&", "by-ref param types", thingEdits)
	r6smAssertNoUsagesOverlapToken(t, src, "$logger", "by-ref param types", usages)
	r6smAssertNoUsagesOverlapToken(t, src, "&", "by-ref param types", usages)
}

func TestR6SmallerMetadataByRefVariadicMarkers(t *testing.T) {
	tests := []struct {
		name       string
		native     string
		doc        string
		wantParams string
		wantRanges []string
	}{
		{
			name:       "variadic_plain",
			native:     "...$values",
			doc:        "@param int ...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "variadic_byref_marker",
			native:     "...$values",
			doc:        "@param int &...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "byref_variadic_native_plain_marker",
			native:     "&...$values",
			doc:        "@param int ...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "byref_variadic_native_byref_marker",
			native:     "&...$values",
			doc:        "@param int &...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "spaced_ellipsis",
			native:     "&...$values",
			doc:        "@param int ... $values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "spaced_amp_spread",
			native:     "&...$values",
			doc:        "@param int & ...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "spaced_spread_var",
			native:     "&...$values",
			doc:        "@param int &... $values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "spaced_all",
			native:     "&...$values",
			doc:        "@param int & ... $values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "reversed_markers",
			native:     "&...$values",
			doc:        "@param int ... &$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "reversed_markers_spaced",
			native:     "&...$values",
			doc:        "@param int ... & $values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "compact_reversed_markers",
			native:     "&...$values",
			doc:        "@param int ...&$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "compact_reversed_markers_spaced_var",
			native:     "&...$values",
			doc:        "@param int ...& $values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "compact_type_amp_spread",
			native:     "&...$values",
			doc:        "@param int&...$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "compact_type_spread_amp",
			native:     "&...$values",
			doc:        "@param int...&$values",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "variable_first_spread",
			native:     "&...$values",
			doc:        "@param ...$values int",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "variable_first_amp_spread",
			native:     "&...$values",
			doc:        "@param &...$values int",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "variable_first_reversed",
			native:     "&...$values",
			doc:        "@param ... &$values int",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "variable_first_spaced",
			native:     "&...$values",
			doc:        "@param & ... $values int",
			wantParams: "$values=int",
			wantRanges: []string{"int"},
		},
		{
			name:       "malformed_dotted_marker_rejected",
			native:     "...$values",
			doc:        "@param int ..$values",
			wantParams: "$values=",
			wantRanges: []string{},
		},
		{
			name:       "malformed_overdotted_marker_rejected",
			native:     "&...$values",
			doc:        "@param int ....$values",
			wantParams: "$values=",
			wantRanges: []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte("<?php\nnamespace App;\n/** " + tt.doc + " */\nfunction g(" + tt.native + ") {}\n")
			syms := r6smExtractSymbols(t, string(src))
			if got := r6smSymbolField(t, syms, "App\\g", "params"); got != tt.wantParams {
				t.Errorf("%s ParamTypes = %q, want %q", tt.doc, got, tt.wantParams)
			}
			if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, tt.wantRanges) {
				t.Errorf("%s FindPhpDocTypeRanges = %q, want %q", tt.doc, got, tt.wantRanges)
			}
			if usages := r6smUsageRows(t, src); len(usages) != 0 {
				t.Errorf("%s ExtractPhpDocUsageSymbols = %q, want no usages", tt.doc, r6smUsageSummaries(usages))
			}
			r6smAssertNoRangesOverlapToken(t, src, "$values", tt.doc)
			r6smAssertNoRangesOverlapToken(t, src, "&", tt.doc)
			r6smAssertNoRangesOverlapToken(t, src, "...", tt.doc)
		})
	}
}

func TestR6SmallerMetadataByRefMultiParamMetadata(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Multi {
    /**
     * @template T of object
     * @param int $a
     * @param string &$b
     * @param class-string<T> &$c
     * @param T ...$rest
     */
    public function aligned($a, &$b, string &$c, object ...$rest) {}

    /**
     * @param int $a
     * @param string &$b
     */
    public function nativePrecedence(string $a, int &$b, bool ...$rest) {}

    /**
     * @template T of object
     * @param class-string<T> $c
     * @return T
     */
    public function genericTemplate(string $c): object {}
}
`)
	syms := r6smExtractSymbols(t, string(src))
	for _, tc := range []struct {
		symbol string
		field  string
		want   string
	}{
		{symbol: "App\\Multi::aligned", field: "params", want: "$a=int;$b=string;$c=class-string<T>;$rest=T"},
		{symbol: "App\\Multi::aligned", field: "template", want: "T=object"},
		{symbol: "App\\Multi::nativePrecedence", field: "params", want: "$a=string;$b=int;$rest=bool"},
		{symbol: "App\\Multi::genericTemplate", field: "params", want: "$c=class-string<T>"},
		{symbol: "App\\Multi::genericTemplate", field: "return", want: "T"},
		{symbol: "App\\Multi::genericTemplate", field: "template", want: "T=object"},
	} {
		if got := r6smSymbolField(t, syms, tc.symbol, tc.field); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.symbol, tc.field, got, tc.want)
		}
	}

	wantRanges := []string{
		"object",
		"int",
		"string",
		"class-string<T>",
		"T",
		"int",
		"string",
		"object",
		"class-string<T>",
		"T",
	}
	if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	if usages := r6smUsageRows(t, src); len(usages) != 0 {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want no usages", r6smUsageSummaries(usages))
	}
	r6smAssertNoRangesOverlapToken(t, src, "&", "multi-param metadata")
	r6smAssertNoRangesOverlapToken(t, src, "...", "multi-param metadata")
}

func TestR6SmallerMetadataByRefRangesEditsUsagesDeps(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing;
use Vendor\Phantom as logger;
use Vendor\Other as values;

class Consumer {
    /**
     * @param Thing &$logger
     * @param Thing &...$values
     * @param \Vendor\Extra ...$extras
     */
    public function consume(&$logger, &...$values, ...$extras) {}
}
`)
	syms := r6smExtractSymbols(t, string(src))
	if got, want := r6smSymbolField(t, syms, "App\\Consumer::consume", "params"), "$logger=Vendor\\Thing;$values=Vendor\\Thing;$extras=Vendor\\Extra"; got != want {
		t.Errorf("App\\Consumer::consume ParamTypes = %q, want %q", got, want)
	}

	wantRanges := []string{"Thing", "Thing", "\\Vendor\\Extra"}
	if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	usages := r6smUsageRows(t, src)
	wantUsages := []string{
		"Vendor\\Thing@Thing",
		"Vendor\\Thing@Thing",
		"Vendor\\Extra@\\Vendor\\Extra",
	}
	if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
	}

	thingEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing")
	if got, want := r6smEditSummaries(r6smEditRows(t, src, thingEdits)), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
	}
	extraEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Extra", "Vendor\\RenamedExtra")
	if got, want := r6smEditSummaries(r6smEditRows(t, src, extraEdits)), []string{"\\Vendor\\Extra->\\Vendor\\RenamedExtra"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Extra) = %q, want %q", got, want)
	}

	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Phantom)", src,
		FindPhpDocEditsForSymbol(src, "Vendor\\Phantom", "Vendor\\RenamedPhantom"))
	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Other)", src,
		FindPhpDocEditsForSymbol(src, "Vendor\\Other", "Vendor\\RenamedOther"))
	for _, member := range []struct {
		class   string
		oldName string
	}{
		{class: "App\\Consumer", oldName: "logger"},
		{class: "App\\Consumer", oldName: "values"},
		{class: "App\\Consumer", oldName: "extras"},
	} {
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMember("+member.oldName+")", src,
			FindPhpDocEditsForMember(src, member.class, member.oldName, "renamed"))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(property, "+member.oldName+")", src,
			FindPhpDocEditsForMemberKind(src, member.class, member.oldName, "renamed", true))
		r6smAssertZeroEdits(t, "FindPhpDocEditsForMemberKind(method, "+member.oldName+")", src,
			FindPhpDocEditsForMemberKind(src, member.class, member.oldName, "renamed", false))
	}

	allEdits := append(append([]PhpDocEdit{}, thingEdits...), extraEdits...)
	for _, token := range []string{"$logger", "$values", "$extras", "&$logger", "&...$values", "...$extras"} {
		r6smAssertNoRangesOverlapToken(t, src, token, "by-ref consistency")
		r6smAssertNoEditsOverlapToken(t, src, token, "by-ref consistency", allEdits)
		r6smAssertNoUsagesOverlapToken(t, src, token, "by-ref consistency", usages)
	}

	doc := r6smParse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	_, withDeps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	collected := CollectTypeDependencies(doc, symbols)
	if !reflect.DeepEqual(withDeps, collected) {
		t.Fatalf("ResolveLocalUsageTypesWithDeps = %v, CollectTypeDependencies = %v", withDeps, collected)
	}
	depSet := make(map[string]struct{}, len(collected))
	for _, dep := range collected {
		if strings.Contains(dep, "$") || strings.Contains(dep, "&") || strings.Contains(dep, "...") {
			t.Errorf("dependency %q contains invalid marker or variable token", dep)
		}
		depSet[strings.TrimPrefix(dep, "\\")] = struct{}{}
	}
	for _, want := range []string{"Vendor\\Thing", "Vendor\\Extra"} {
		if _, ok := depSet[want]; !ok {
			t.Errorf("dependencies %v missing %q", collected, want)
		}
	}
	for _, forbidden := range []string{
		"Vendor\\Phantom", "Vendor\\Other",
		"logger", "values", "Phantom", "Other",
		"$logger", "&$logger", "$values", "...$values", "&...$values",
	} {
		if _, ok := depSet[forbidden]; ok {
			t.Errorf("dependencies %v unexpectedly contain %q", collected, forbidden)
		}
	}
}

func TestR6SmallerMetadataByRefThisNegative(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing;

class ThisNegative {
    /** @param int &$this */
    public function typeFirstRef(&$value) {}

    /** @param int & $this */
    public function typeFirstSpacedRef(&$value) {}

    /** @param int $this */
    public function typeFirstBare(&$value) {}

    /** @param $this int */
    public function variableFirst(&$value) {}

    /** @param &$this int */
    public function variableFirstRef(&$value) {}

    /** @param Thing &$this */
    public function classRef(&$value) {}

    /** @param Thing &...$this */
    public function classVariadicRef(&...$value) {}
}
`)

	for _, comment := range []string{
		"/** @param int &$this */",
		"/** @param int & $this */",
		"/** @param int $this */",
		"/** @param $this int */",
		"/** @param &$this int */",
		"/** @param Thing &$this */",
		"/** @param Thing &...$this */",
	} {
		params := phpDocParamTypes(comment, nil, "App\\ThisNegative", nil)
		if _, ok := params["$this"]; ok {
			t.Errorf("phpDocParamTypes(%s) recorded $this key with type %q, want no $this entry", comment, params["$this"].String())
		}
		if len(params) != 0 {
			t.Errorf("phpDocParamTypes(%s) = %v, want no parameter entries", comment, params)
		}
	}

	syms := r6smExtractSymbols(t, string(src))
	for _, symbol := range []string{
		"App\\ThisNegative::typeFirstRef",
		"App\\ThisNegative::typeFirstSpacedRef",
		"App\\ThisNegative::typeFirstBare",
		"App\\ThisNegative::variableFirst",
		"App\\ThisNegative::variableFirstRef",
		"App\\ThisNegative::classRef",
		"App\\ThisNegative::classVariadicRef",
	} {
		if got := r6smSymbolField(t, syms, symbol, "params"); got != "$value=" {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, "$value=")
		}
	}
	for _, symbol := range syms {
		for field, value := range map[string]string{
			"ReturnType":   symbol.ReturnType.String(),
			"DeclaredType": symbol.DeclaredType.String(),
			"ParamTypes":   symbol.ParamTypes,
		} {
			if strings.Contains(value, "$this") {
				t.Errorf("%s %s = %q, must not contain $this", symbol.Name, field, value)
			}
		}
	}

	if got := r6smRangeTexts(t, src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	usages := r6smUsageRows(t, src)
	if len(usages) != 0 {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want no usages", r6smUsageSummaries(usages))
	}
	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Thing)", src,
		FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))

	doc := r6smParse(t, src)
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	if deps := CollectTypeDependencies(doc, symbols); len(deps) != 0 {
		t.Errorf("CollectTypeDependencies = %v, want no dependencies from invalid $this parameter docs", deps)
	}
}

func TestR6SmallerMetadataByRefNativeDeclarations(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing;

class AmpResolverLike {
    public function __construct(
        private array &$dnsMap,
        string ...$values
    ) {}

    /** Resolve configured entries. */
    public function described(string &$label, int ...$counts) {}

    public function byRefNative(array &$logger, Thing &$thing) {}

    public function variadicNative(string ...$values) {}

    public function byRefVariadic(Thing &...$items) {}
}
`)
	syms := r6smExtractSymbols(t, string(src))
	wantParams := map[string]string{
		"App\\AmpResolverLike::__construct":    "$dnsMap=array;$values=string",
		"App\\AmpResolverLike::described":      "$label=string;$counts=int",
		"App\\AmpResolverLike::byRefNative":    "$logger=array;$thing=Vendor\\Thing",
		"App\\AmpResolverLike::variadicNative": "$values=string",
		"App\\AmpResolverLike::byRefVariadic":  "$items=Vendor\\Thing",
	}
	for symbol, want := range wantParams {
		if got := r6smSymbolField(t, syms, symbol, "params"); got != want {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, want)
		}
	}

	if got := r6smRangeTexts(t, src); len(got) != 0 {
		t.Errorf("FindPhpDocTypeRanges = %q, want no ranges", got)
	}
	if usages := r6smUsageRows(t, src); len(usages) != 0 {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want no usages", r6smUsageSummaries(usages))
	}
	r6smAssertZeroEdits(t, "FindPhpDocEditsForSymbol(Vendor\\Thing)", src,
		FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing"))
}

func TestR6SmallerMetadataByRefPositiveControls(t *testing.T) {
	src := []byte(`<?php
namespace App;
use Vendor\Thing;

class Positive {
    /** @param int $normal */
    public function normalInt($normal) {}

    /** @param Thing $normalThing */
    public function normalClass($normalThing) {}

    /** @param $legacyInt int description */
    public function legacyInt($legacyInt) {}

    /** @param $legacyParen (int) description */
    public function legacyParen($legacyParen) {}

    /** @param $legacyClass (Thing) description */
    public function legacyClass($legacyClass) {}

    /** @return $this */
    public function fluent() {}
}
`)
	syms := r6smExtractSymbols(t, string(src))
	wantParams := map[string]string{
		"App\\Positive::normalInt":   "$normal=int",
		"App\\Positive::normalClass": "$normalThing=Vendor\\Thing",
		"App\\Positive::legacyInt":   "$legacyInt=int",
		"App\\Positive::legacyParen": "$legacyParen=int",
		"App\\Positive::legacyClass": "$legacyClass=Vendor\\Thing",
		"App\\Positive::fluent":      "",
	}
	for symbol, want := range wantParams {
		if got := r6smSymbolField(t, syms, symbol, "params"); got != want {
			t.Errorf("%s ParamTypes = %q, want %q", symbol, got, want)
		}
	}
	if got := r6smSymbolField(t, syms, "App\\Positive::fluent", "return"); got != "App\\Positive" {
		t.Errorf("App\\Positive::fluent ReturnType = %q, want %q", got, "App\\Positive")
	}

	wantRanges := []string{"int", "Thing", "int", "(int)", "(Thing)", "$this"}
	if got := r6smRangeTexts(t, src); !reflect.DeepEqual(got, wantRanges) {
		t.Errorf("FindPhpDocTypeRanges = %q, want %q", got, wantRanges)
	}

	usages := r6smUsageRows(t, src)
	wantUsages := []string{
		"Vendor\\Thing@Thing",
		"Vendor\\Thing@Thing",
	}
	if got := r6smUsageSummaries(usages); !reflect.DeepEqual(got, wantUsages) {
		t.Errorf("ExtractPhpDocUsageSymbols = %q, want %q", got, wantUsages)
	}

	thingEdits := FindPhpDocEditsForSymbol(src, "Vendor\\Thing", "Vendor\\RenamedThing")
	if got, want := r6smEditSummaries(r6smEditRows(t, src, thingEdits)), []string{"Thing->RenamedThing", "Thing->RenamedThing"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindPhpDocEditsForSymbol(Vendor\\Thing) = %q, want %q", got, want)
	}
}
