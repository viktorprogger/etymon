package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// r2ParseClean parses src and requires a clean tree-sitter tree.
func r2ParseClean(t *testing.T, path, src string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), path)
	if err != nil {
		t.Fatalf("Parse(%s) failed: %v", path, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%s) returned nil document tree", path)
	}
	t.Cleanup(func() { doc.Tree.Close() })
	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("Parse(%s) returned nil root node", path)
	}
	if root.HasError() {
		t.Fatalf("Parse(%s) produced a tree with errors", path)
	}
	return doc
}

// r2UsageSymbols extracts symbols and keeps only SymbolKindUsage rows.
func r2UsageSymbols(t *testing.T, doc *Document) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols failed: %v", err)
	}
	usages := make([]Symbol, 0, len(symbols))
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage {
			usages = append(usages, symbol)
		}
	}
	return usages
}

// r2UsagesAfter returns usage rows at or after the region marker. For these
// fixtures the marker is the function declaration, which excludes import-site
// usages from the use declarations while retaining parameter types and body
// constant expressions.
func r2UsagesAfter(t *testing.T, src, marker string, usages []Symbol) []Symbol {
	t.Helper()
	offset := strings.Index(src, marker)
	if offset < 0 {
		t.Fatalf("region marker %q not found in fixture", marker)
	}
	out := make([]Symbol, 0, len(usages))
	for _, usage := range usages {
		if int(usage.Range.StartByte) >= offset {
			out = append(out, usage)
		}
	}
	return out
}

func r2UsageNamesSorted(usages []Symbol) []string {
	seen := make(map[string]struct{}, len(usages))
	for _, usage := range usages {
		seen[usage.Name] = struct{}{}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func r2AssertUsageNameSet(t *testing.T, label string, usages []Symbol, want []string) {
	t.Helper()
	got := r2UsageNamesSorted(usages)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if !reflect.DeepEqual(got, wantSorted) {
		t.Fatalf("%s names = %v, want %v", label, got, wantSorted)
	}
}

func r2AssertUsageAbsent(t *testing.T, label string, usages []Symbol, forbidden ...string) {
	t.Helper()
	names := r2UsageNamesSorted(usages)
	for _, usage := range usages {
		for _, name := range forbidden {
			if usage.Name == name {
				t.Errorf("%s contains forbidden usage %q at [%d,%d); names=%v",
					label, name, usage.Range.StartByte, usage.Range.EndByte, names)
			}
		}
	}
}

// r2AssertUsageAt checks the single usage symbol spanning token inside marker.
func r2AssertUsageAt(t *testing.T, src, marker, token, want string, usages []Symbol) {
	t.Helper()
	markerOffset := strings.Index(src, marker)
	if markerOffset < 0 {
		t.Fatalf("marker %q not found in fixture", marker)
	}
	tokenOffset := strings.Index(marker, token)
	if tokenOffset < 0 {
		t.Fatalf("token %q not found in marker %q", token, marker)
	}
	start := markerOffset + tokenOffset
	end := start + len(token)
	for _, usage := range usages {
		if int(usage.Range.StartByte) == start && int(usage.Range.EndByte) == end {
			if usage.Name != want {
				t.Errorf("usage %q in %q resolved to %q, want %q", token, marker, usage.Name, want)
			}
			return
		}
	}
	t.Errorf("missing usage for token %q in %q at [%d,%d); usage names=%v",
		token, marker, start, end, r2UsageNamesSorted(usages))
}

// r2AssertStringMapEqual compares an alias table exactly and reports both
// sides on mismatch so classification bugs are easy to diagnose.
func r2AssertStringMapEqual(t *testing.T, label string, got, want map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", label, got, want)
	}
}

// r2AssertStringMapKeysAbsent checks that none of keys leaked into got.
func r2AssertStringMapKeysAbsent(t *testing.T, label string, got map[string]string, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if value, ok := got[key]; ok {
			t.Errorf("%s unexpectedly contains %q -> %q; full map=%#v", label, key, value, got)
		}
	}
}

// r2AssertStringMapEmpty requires an alias table to have no entries.
func r2AssertStringMapEmpty(t *testing.T, label string, got map[string]string) {
	t.Helper()
	if len(got) != 0 {
		t.Errorf("%s = %#v, want empty", label, got)
	}
}

// TestR2UseConstAliasResolution pins audit R2: `use const` aliases must resolve
// bare constant usages (including grouped and aliased imports) while class,
// function, and constant import tables stay separate, and alias matching is
// case-sensitive like PHP constant names.
func TestR2UseConstAliasResolution(t *testing.T) {
	const mainSrc = `<?php
namespace Fixture;
use const PHP_EOL;
use const Vendor\Pkg\FLAG as LOCAL_FLAG;
use const Vendor\Pkg\{GROUP_FLAG as LOCAL_GROUP};
use Vendor\Thing as SAME;
use const Vendor\ConstOnly as TypeAlias;

function combine(TypeAlias $arg): string {
    $a = PHP_EOL . LOCAL_FLAG;
    $b = LOCAL_GROUP . SAME;
    return $a . $b . (string)$arg;
}
`

	t.Run("const aliases and separate symbol tables", func(t *testing.T) {
		doc := r2ParseClean(t, "r2_const_alias_main.php", mainSrc)
		usages := r2UsageSymbols(t, doc)
		fnUsages := r2UsagesAfter(t, mainSrc, "function combine", usages)

		r2AssertUsageNameSet(t, "function usages", fnUsages, []string{
			`PHP_EOL`,
			`Vendor\Pkg\FLAG`,
			`Vendor\Pkg\GROUP_FLAG`,
			`Fixture\SAME`,
			`Fixture\TypeAlias`,
		})
		r2AssertUsageAbsent(t, "function usages", fnUsages,
			`Fixture\PHP_EOL`,
			`Fixture\LOCAL_FLAG`,
			`Fixture\LOCAL_GROUP`,
			`Vendor\Thing`,
			`Vendor\ConstOnly`,
		)
		// Qualified fallbacks must not leak anywhere in the document.
		r2AssertUsageAbsent(t, "document usages", usages,
			`Fixture\PHP_EOL`,
			`Fixture\LOCAL_FLAG`,
			`Fixture\LOCAL_GROUP`,
		)

		// Location checks prove the targets come from the expression usages,
		// not from the import declaration tokens above the function.
		r2AssertUsageAt(t, mainSrc, `$a = PHP_EOL . LOCAL_FLAG;`, "PHP_EOL", `PHP_EOL`, usages)
		r2AssertUsageAt(t, mainSrc, `$a = PHP_EOL . LOCAL_FLAG;`, "LOCAL_FLAG", `Vendor\Pkg\FLAG`, usages)
		r2AssertUsageAt(t, mainSrc, `$b = LOCAL_GROUP . SAME;`, "LOCAL_GROUP", `Vendor\Pkg\GROUP_FLAG`, usages)
		r2AssertUsageAt(t, mainSrc, `$b = LOCAL_GROUP . SAME;`, "SAME", `Fixture\SAME`, usages)
		r2AssertUsageAt(t, mainSrc, `function combine(TypeAlias $arg)`, "TypeAlias", `Fixture\TypeAlias`, usages)
	})

	t.Run("const alias exact case resolves", func(t *testing.T) {
		const src = `<?php
namespace Fixture;
use const Vendor\Pkg\CASE_FLAG as local_flag;
function f(): string {
    return local_flag . '';
}
`
		doc := r2ParseClean(t, "r2_const_alias_exact_case.php", src)
		usages := r2UsageSymbols(t, doc)
		fnUsages := r2UsagesAfter(t, src, "function f", usages)

		r2AssertUsageNameSet(t, "function usages", fnUsages, []string{
			`Vendor\Pkg\CASE_FLAG`,
		})
		r2AssertUsageAbsent(t, "function usages", fnUsages, `Fixture\local_flag`, `Fixture\LOCAL_FLAG`)
		r2AssertUsageAt(t, src, `return local_flag . '';`, "local_flag", `Vendor\Pkg\CASE_FLAG`, usages)
	})

	t.Run("const alias wrong case falls back to namespace", func(t *testing.T) {
		const src = `<?php
namespace Fixture;
use const Vendor\Pkg\CASE_FLAG as local_flag;
function f(): string {
    return LOCAL_FLAG . '';
}
`
		doc := r2ParseClean(t, "r2_const_alias_wrong_case.php", src)
		usages := r2UsageSymbols(t, doc)
		fnUsages := r2UsagesAfter(t, src, "function f", usages)

		r2AssertUsageNameSet(t, "function usages", fnUsages, []string{
			`Fixture\LOCAL_FLAG`,
		})
		r2AssertUsageAbsent(t, "function usages", fnUsages, `Vendor\Pkg\CASE_FLAG`)
		r2AssertUsageAt(t, src, `return LOCAL_FLAG . '';`, "LOCAL_FLAG", `Fixture\LOCAL_FLAG`, usages)
	})

	t.Run("flat comma const declarations classify every clause", func(t *testing.T) {
		const src = `<?php
namespace Fixture;
use const First\FLAG as DUP, Second\OTHER as MULTI;
use const PlainA, PlainB as PB;
function f(): string {
    return MULTI . PB . DUP;
}
`
		doc := r2ParseClean(t, "r2_const_alias_flat_comma.php", src)

		info := ExtractNamespaceAndAliases([]byte(src))
		if info == nil {
			t.Fatalf("ExtractNamespaceAndAliases returned nil")
		}
		r2AssertStringMapEqual(t, "ConstAliases", info.ConstAliases, map[string]string{
			"DUP":    `First\FLAG`,
			"MULTI":  `Second\OTHER`,
			"PlainA": "PlainA",
			"PB":     "PlainB",
		})
		r2AssertStringMapKeysAbsent(t, "ClassAliases", info.ClassAliases,
			"MULTI", "PB", "DUP", "PlainA", "PlainB")
		r2AssertStringMapEmpty(t, "FunctionAliases", info.FunctionAliases)

		usages := r2UsageSymbols(t, doc)
		fnUsages := r2UsagesAfter(t, src, "function f", usages)
		r2AssertUsageNameSet(t, "function usages", fnUsages, []string{
			`First\FLAG`,
			`Second\OTHER`,
			`PlainB`,
		})
		r2AssertUsageAbsent(t, "function usages", fnUsages,
			`Fixture\MULTI`,
			`Fixture\PB`,
			`Fixture\DUP`,
		)
		r2AssertUsageAt(t, src, `return MULTI . PB . DUP;`, "MULTI", `Second\OTHER`, usages)
		r2AssertUsageAt(t, src, `return MULTI . PB . DUP;`, "PB", `PlainB`, usages)
		r2AssertUsageAt(t, src, `return MULTI . PB . DUP;`, "DUP", `First\FLAG`, usages)
	})

	t.Run("flat comma function declarations classify every clause", func(t *testing.T) {
		const src = `<?php
namespace Fixture;
use function First\fnA as fDUP, Second\fnB as fMULTI;
function callBoth(): void { fDUP(); fMULTI(); }
`
		_ = r2ParseClean(t, "r2_function_alias_flat_comma.php", src)

		info := ExtractNamespaceAndAliases([]byte(src))
		if info == nil {
			t.Fatalf("ExtractNamespaceAndAliases returned nil")
		}
		r2AssertStringMapEqual(t, "FunctionAliases", info.FunctionAliases, map[string]string{
			"fDUP":   `First\fnA`,
			"fMULTI": `Second\fnB`,
		})
		r2AssertStringMapKeysAbsent(t, "ClassAliases", info.ClassAliases, "fDUP", "fMULTI")
		r2AssertStringMapEmpty(t, "ConstAliases", info.ConstAliases)
	})

	t.Run("mixed group clauses keep per-clause import types", func(t *testing.T) {
		const src = `<?php
namespace Fixture;
use Tools\{const GC, PlainClass as PC, function gf as GF};
function run(): string { return GC . GF(); }
`
		_ = r2ParseClean(t, "r2_use_group_mixed_types.php", src)

		info := ExtractNamespaceAndAliases([]byte(src))
		if info == nil {
			t.Fatalf("ExtractNamespaceAndAliases returned nil")
		}
		r2AssertStringMapEqual(t, "ConstAliases", info.ConstAliases, map[string]string{
			"GC": `Tools\GC`,
		})
		r2AssertStringMapEqual(t, "FunctionAliases", info.FunctionAliases, map[string]string{
			"GF": `Tools\gf`,
		})
		r2AssertStringMapEqual(t, "ClassAliases", info.ClassAliases, map[string]string{
			"PC": `Tools\PlainClass`,
		})
		r2AssertStringMapKeysAbsent(t, "ClassAliases", info.ClassAliases, "GC")
		r2AssertStringMapKeysAbsent(t, "ConstAliases", info.ConstAliases, "PC", "GF")
	})
}
