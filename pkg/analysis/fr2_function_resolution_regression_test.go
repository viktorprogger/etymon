package analysis

import (
	"context"
	"reflect"
	"testing"
)

func fr2Candidates(namespace string, aliases, functionAliases map[string]string, raw string) []string {
	r := &localResolver{ns: &NamespaceInfo{
		Namespace:       namespace,
		Aliases:         aliases,
		FunctionAliases: functionAliases,
	}}
	return r.functionCallCandidates(raw)
}

func TestFR2FunctionCallCandidatesNamespaceRelativeAndFallbackBoundaries(t *testing.T) {
	tests := []struct {
		name                     string
		ns                       string
		aliases, functionAliases map[string]string
		raw                      string
		want                     []string
	}{
		{"namespace-relative named namespace", "Other", nil, nil, `namespace\helper`, []string{`Other\helper`}},
		{"namespace-relative global namespace", "", nil, nil, `namespace\helper`, []string{"helper"}},
		{"unqualified namespaced then global", "Other", nil, nil, "helper", []string{`Other\helper`, "helper"}},
		{"unqualified global", "", nil, nil, "helper", []string{"helper"}},
		{"function alias wins", "Other", map[string]string{"helper": `Class\helper`}, map[string]string{"helper": `Lib\helper`}, "helper", []string{`Lib\helper`}},
		{"class import is not function alias", "Other", map[string]string{"helper": `Lib\helper`}, nil, "helper", []string{`Other\helper`, "helper"}},
		{"const import is not function alias", "Other", nil, nil, "helper", []string{`Other\helper`, "helper"}},
		{"qualified does not fallback", "Other", nil, nil, `Vendor\helper`, []string{`Other\Vendor\helper`}},
		{"absolute does not fallback", "Other", nil, nil, `\helper`, []string{"helper"}},
		{"namespace-relative does not fallback", "Other", nil, nil, `namespace\helper`, []string{`Other\helper`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fr2Candidates(tt.ns, tt.aliases, tt.functionAliases, tt.raw); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("candidates(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestFR2ClassAndConstImportsDoNotEnterFunctionResolution(t *testing.T) {
	info := ExtractNamespaceAndAliases([]byte(`<?php
namespace App;
use Lib\\Thing as helper;
use const Lib\\VALUE as value;
`))
	got := fr2Candidates(info.Namespace, info.Aliases, info.FunctionAliases, "helper")
	want := []string{`App\helper`, "helper"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("class import entered function candidates: %v, want %v", got, want)
	}
	got = fr2Candidates(info.Namespace, info.Aliases, info.FunctionAliases, "value")
	if !reflect.DeepEqual(got, []string{`App\value`, "value"}) {
		t.Fatalf("const import entered function candidates: %v", got)
	}
}

func TestFR2QualifiedClassAliasAndConstImportFunctionCalls(t *testing.T) {
	info := ExtractNamespaceAndAliases([]byte(`<?php
namespace App;
use Lib\Thing as Thing;
use const Lib\VALUE as VALUE;
`))
	got := FunctionCallCandidates(info, `Thing\helper`)
	want := []string{`Lib\Thing\helper`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("qualified function candidates = %v, want %v", got, want)
	}
	got = FunctionCallCandidates(info, `VALUE\helper`)
	want = []string{`App\VALUE\helper`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("const-import-qualified function candidates = %v, want %v", got, want)
	}

	src := []byte(`<?php
namespace App;
use Lib\Thing as Thing;
function run(): void { Thing\helper(); }
`)
	doc, err := Parse(context.Background(), src, "fr2-qualified.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name == `Lib\Thing\helper` {
			return
		}
	}
	t.Fatalf("qualified function usage was not extracted as %q: %+v", `Lib\Thing\helper`, symbols)
}

func TestFR2ExtractionMatchesFirstFunctionCallCandidate(t *testing.T) {
	tests := []struct {
		name, source, raw string
	}{
		{"namespace-relative", "<?php\nnamespace App;\nfunction run(): void { namespace\\helper(); }\n", `namespace\helper`},
		{"function-alias", "<?php\nnamespace App;\nuse function Lib\\helper;\nfunction run(): void { helper(); }\n", "helper"},
		{"qualified", "<?php\nnamespace App;\nfunction run(): void { Vendor\\helper(); }\n", `Vendor\helper`},
		{"absolute", "<?php\nnamespace App;\nfunction run(): void { \\helper(); }\n", `\helper`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := Parse(context.Background(), []byte(tt.source), "fr2-candidates.php")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			defer doc.Tree.Close()
			info := ExtractNamespaceAndAliases(doc.Content)
			candidates := FunctionCallCandidates(info, tt.raw)
			if len(candidates) == 0 {
				t.Fatalf("no candidates for %q", tt.raw)
			}
			symbols, err := ExtractSymbols(doc)
			if err != nil {
				t.Fatalf("extract: %v", err)
			}
			for _, symbol := range symbols {
				if symbol.Kind == SymbolKindUsage && symbol.Name == candidates[0] {
					return
				}
			}
			t.Fatalf("extracted usages did not contain first candidate %q: %+v", candidates[0], symbols)
		})
	}
}

func TestFR2ExtractsNamespaceRelativeFunctionUsageWithCanonicalFQN(t *testing.T) {
	src := []byte(`<?php
namespace Other;
function helper(): void {}
function run(): void { namespace\helper(); }
`)
	doc, err := Parse(context.Background(), src, "fr2.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name == `Other\helper` {
			return
		}
	}
	t.Fatalf("namespace-relative call did not produce usage Other\\helper: %+v", symbols)
}

func TestFR2ExtractsNamespaceRelativeFunctionUsageSyntaxVariants(t *testing.T) {
	tests := []struct {
		name string
		call string
	}{
		{"spaces around separator", `namespace \ helper()`},
		{"mixed case keyword", `NAMEspace\helper()`},
		{"block comment before separator", "namespace/**/\\helper()"},
		{"line comment before separator", "namespace//c\n\\helper()"},
		{"hash comment before separator", "namespace#c\n\\helper()"},
		{"newline before separator", "namespace\n\\helper()"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte("<?php\nnamespace Other;\nfunction helper(): void {}\nfunction run(): void { " + tt.call + "; }\n")
			doc, err := Parse(context.Background(), src, "fr2-variants.php")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			defer doc.Tree.Close()
			root := doc.Tree.RootNode()
			if root == nil {
				t.Fatalf("parsed root node is nil")
			}
			if root.HasError() {
				t.Fatalf("fixture has parse errors: %s", root.ToSexp())
			}
			symbols, err := ExtractSymbols(doc)
			if err != nil {
				t.Fatalf("extract: %v", err)
			}
			for _, symbol := range symbols {
				if symbol.Kind == SymbolKindUsage && symbol.Name == `Other\helper` {
					return
				}
			}
			t.Fatalf("variant %q did not produce usage Other\\helper: %+v", tt.call, symbols)
		})
	}
}

func TestFR2DependenciesIncludeBothOrderedFunctionFallbackCandidates(t *testing.T) {
	src := `<?php
namespace Other;
function run(): void { helper(); }
`
	doc, err := Parse(context.Background(), []byte(src), "fr2-deps.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	deps := CollectTypeDependencies(doc, symbols)
	assertFR2Contains(t, deps, `Other\helper`, "helper")
}

func assertFR2Contains(t *testing.T, values []string, wants ...string) {
	t.Helper()
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	for _, want := range wants {
		if !set[want] {
			t.Fatalf("values %v missing %q", values, want)
		}
	}
}

func TestFR2BracedMultiNamespaceCallCandidatesStayInEnclosingBlock(t *testing.T) {
	src := []byte(`<?php
namespace A {
function helper(): void {}
}
namespace B {
function helper(): void {}
function run(): void { helper(); }
}
`)
	doc, err := Parse(context.Background(), src, "fr2-braced.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	lookup := &fakeLookup{funcs: map[string]Type{
		`a\helper`: {},
		`b\helper`: {},
	}}
	resolved := ResolveFunctionCallUsages(doc, symbols, lookup, CachedNamespaceInfo(doc))
	found := make(map[string]int)
	for _, symbol := range resolved {
		if symbol.Kind == SymbolKindUsage {
			found[symbol.Name]++
		}
	}
	if found[`B\helper`] != 1 || found[`A\helper`] != 0 {
		t.Fatalf("braced namespace usages = %v, want only one B\\helper", found)
	}
	deps := CollectTypeDependencies(doc, symbols)
	if !containsFR2String(deps, `B\helper`) || containsFR2String(deps, `A\helper`) {
		t.Fatalf("braced namespace dependencies = %v, want B\\helper and no A\\helper", deps)
	}
}

func containsFR2String(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestFR2PreservesNestedNamedCallInsideUnresolvedCallableExpression(t *testing.T) {
	src := []byte(`<?php
namespace App;
function run(): void { (foo())(); }
`)
	doc, err := Parse(context.Background(), src, "fr2-nested-callable.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}

	foundExtracted := false
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage && symbol.Name == `App\foo` {
			foundExtracted = true
			break
		}
	}
	if !foundExtracted {
		t.Fatalf("nested App\\foo usage was not extracted before resolution: %+v", symbols)
	}

	lookup := &fakeLookup{funcs: map[string]Type{
		`app\foo`: {},
	}}
	resolved := ResolveFunctionCallUsages(doc, symbols, lookup, CachedNamespaceInfo(doc))

	foundInner := false
	for _, symbol := range resolved {
		if symbol.Kind != SymbolKindUsage {
			continue
		}
		if symbol.Name == `App\foo` {
			foundInner = true
		}
		if symbol.Name == `(foo())` || symbol.Name == `App\(foo())` {
			t.Fatalf("unresolved callable expression was treated as a named function: %+v", symbol)
		}
	}
	if !foundInner {
		t.Fatalf("nested App\\foo usage was dropped: %+v", resolved)
	}
}
