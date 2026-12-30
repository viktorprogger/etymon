package analysis

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// cycle11DeclarationLookup is a fakeLookup with the optional declaration
// capability and recording for both function-call proof paths. All resolver
// lookup methods are inherited from fakeLookup (ResolutionLookup).
type cycle11DeclarationLookup struct {
	*fakeLookup
	existsCalls []string
	returnCalls []string
}

var _ TypeLookup = (*cycle11DeclarationLookup)(nil)
var _ FunctionDeclarationLookup = (*cycle11DeclarationLookup)(nil)
var _ ResolutionLookup = (*cycle11DeclarationLookup)(nil)

func (l *cycle11DeclarationLookup) FunctionExists(function string) bool {
	l.existsCalls = append(l.existsCalls, function)
	if l.fakeLookup == nil {
		return false
	}
	_, ok := l.fakeLookup.funcs[strings.ToLower(function)]
	return ok
}

func (l *cycle11DeclarationLookup) FunctionReturnType(function string) (Type, bool) {
	l.returnCalls = append(l.returnCalls, function)
	if l.fakeLookup == nil {
		return Type{}, false
	}
	return l.fakeLookup.FunctionReturnType(function)
}

// cycle11LegacyLookup deliberately lacks FunctionDeclarationLookup so the
// historical FunctionReturnType fallback is exercised.
type cycle11LegacyLookup struct {
	*fakeLookup
	returnCalls []string
}

var _ TypeLookup = (*cycle11LegacyLookup)(nil)
var _ ResolutionLookup = (*cycle11LegacyLookup)(nil)

func (l *cycle11LegacyLookup) FunctionReturnType(function string) (Type, bool) {
	l.returnCalls = append(l.returnCalls, function)
	if l.fakeLookup == nil {
		return Type{}, false
	}
	return l.fakeLookup.FunctionReturnType(function)
}

func cycle11CopyFuncs(funcs map[string]Type) map[string]Type {
	out := make(map[string]Type, len(funcs))
	for k, v := range funcs {
		out[strings.ToLower(k)] = v
	}
	return out
}

func cycle11Funcs(names ...string) map[string]Type {
	out := make(map[string]Type, len(names))
	for _, name := range names {
		out[strings.ToLower(name)] = Type{}
	}
	return out
}

func cycle11NewDeclarationLookup(funcs map[string]Type) *cycle11DeclarationLookup {
	return &cycle11DeclarationLookup{fakeLookup: &fakeLookup{funcs: cycle11CopyFuncs(funcs)}}
}

func cycle11NewLegacyLookup(funcs map[string]Type) *cycle11LegacyLookup {
	return &cycle11LegacyLookup{fakeLookup: &fakeLookup{funcs: cycle11CopyFuncs(funcs)}}
}

func cycle11LookupKinds() []struct {
	name string
	make func(map[string]Type) TypeLookup
} {
	return []struct {
		name string
		make func(map[string]Type) TypeLookup
	}{
		{
			name: "declaration",
			make: func(funcs map[string]Type) TypeLookup {
				return cycle11NewDeclarationLookup(funcs)
			},
		},
		{
			name: "legacy",
			make: func(funcs map[string]Type) TypeLookup {
				return cycle11NewLegacyLookup(funcs)
			},
		},
	}
}

func cycle11Parse(t *testing.T, src, path string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), path)
	if err != nil {
		t.Fatalf("Parse(%q): %v", path, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%q) returned nil document or tree", path)
	}
	t.Cleanup(func() { doc.Tree.Close() })
	return doc
}

func cycle11Extract(t *testing.T, doc *Document) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols(%q): %v", doc.Path, err)
	}
	return symbols
}

func cycle11CloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cycle11CloneType(in Type) Type {
	if in.Union == nil {
		return Type{}
	}
	out := Type{Union: make([]Conjunct, len(in.Union))}
	for i, conj := range in.Union {
		members := make([]NamedType, len(conj.Members))
		for j, member := range conj.Members {
			var args []Type
			if member.Args != nil {
				args = make([]Type, len(member.Args))
				for k, arg := range member.Args {
					args[k] = cycle11CloneType(arg)
				}
			}
			members[j] = NamedType{Name: member.Name, Args: args, Builtin: member.Builtin}
		}
		out.Union[i] = Conjunct{Members: members}
	}
	return out
}

func cycle11CloneSymbols(in []Symbol) []Symbol {
	if in == nil {
		return nil
	}
	out := make([]Symbol, len(in))
	for i, sym := range in {
		out[i] = sym
		out[i].Interfaces = cycle11CloneStrings(sym.Interfaces)
		out[i].FunctionCandidates = cycle11CloneStrings(sym.FunctionCandidates)
		out[i].ReturnType = cycle11CloneType(sym.ReturnType)
		out[i].DeclaredType = cycle11CloneType(sym.DeclaredType)
		if sym.TemplateParams != nil {
			params := make(TemplateParams, len(sym.TemplateParams))
			for j, param := range sym.TemplateParams {
				params[j] = TemplateParam{Name: param.Name, Bound: cycle11CloneType(param.Bound)}
			}
			out[i].TemplateParams = params
		}
	}
	return out
}

func cycle11Sequential(doc *Document, symbols []Symbol, lookup TypeLookup, nsInfo *NamespaceInfo) []Symbol {
	resolved := ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, nsInfo)
	return ResolveFunctionCallUsages(doc, resolved, lookup, nsInfo)
}

// cycle11RunPairWithLookups parses fresh documents for both sides, extracts
// symbols independently, checks full symbol slice equivalence and verifies both
// input symbol slices and document content remain immutable.
func cycle11RunPairWithLookups(
	t *testing.T,
	src, path string,
	refLookup, combLookup TypeLookup,
	nsFor func(*Document) *NamespaceInfo,
) (refOut, combOut []Symbol) {
	t.Helper()
	refDoc := cycle11Parse(t, src, path)
	combDoc := cycle11Parse(t, src, path)

	refExtracted := cycle11Extract(t, refDoc)
	combExtracted := cycle11Extract(t, combDoc)
	if !reflect.DeepEqual(refExtracted, combExtracted) {
		t.Fatalf("fresh extraction mismatch for %s:\nref:  %#v\ncomb: %#v", path, refExtracted, combExtracted)
	}

	refInput := cycle11CloneSymbols(refExtracted)
	combInput := cycle11CloneSymbols(combExtracted)
	refSnapshot := cycle11CloneSymbols(refInput)
	combSnapshot := cycle11CloneSymbols(combInput)
	refContent := append([]byte(nil), refDoc.Content...)
	combContent := append([]byte(nil), combDoc.Content...)

	var refNs, combNs *NamespaceInfo
	if nsFor != nil {
		refNs = nsFor(refDoc)
		combNs = nsFor(combDoc)
	}

	refOut = cycle11Sequential(refDoc, refInput, refLookup, refNs)
	combOut = ResolveUsageTypesAndFunctionCallUsages(combDoc, combInput, combLookup, combNs)

	if !reflect.DeepEqual(combOut, refOut) {
		t.Fatalf("combined output differs from sequential reference for %s\nref:  %#v\ncomb: %#v", path, refOut, combOut)
	}
	if !reflect.DeepEqual(refInput, refSnapshot) {
		t.Fatalf("sequential input symbols were mutated for %s\nbefore: %#v\nafter:  %#v", path, refSnapshot, refInput)
	}
	if !reflect.DeepEqual(combInput, combSnapshot) {
		t.Fatalf("combined input symbols were mutated for %s\nbefore: %#v\nafter:  %#v", path, combSnapshot, combInput)
	}
	if !bytes.Equal(refDoc.Content, refContent) {
		t.Fatalf("sequential document content was mutated for %s", path)
	}
	if !bytes.Equal(combDoc.Content, combContent) {
		t.Fatalf("combined document content was mutated for %s", path)
	}
	return refOut, combOut
}

func cycle11RunPair(
	t *testing.T,
	src, path string,
	makeLookup func() TypeLookup,
	nsFor func(*Document) *NamespaceInfo,
) (refOut, combOut []Symbol) {
	t.Helper()
	return cycle11RunPairWithLookups(t, src, path, makeLookup(), makeLookup(), nsFor)
}

func cycle11UsageNames(symbols []Symbol) []string {
	out := make([]string, 0)
	for _, sym := range symbols {
		if sym.Kind == SymbolKindUsage {
			out = append(out, sym.Name)
		}
	}
	return out
}

func cycle11UsageNameCount(symbols []Symbol, want string) int {
	count := 0
	for _, sym := range symbols {
		if sym.Kind == SymbolKindUsage && sym.Name == want {
			count++
		}
	}
	return count
}

func cycle11AssertUsagesPresent(t *testing.T, symbols []Symbol, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if count := cycle11UsageNameCount(symbols, want); count == 0 {
			t.Errorf("missing usage %q in %v", want, cycle11UsageNames(symbols))
		}
	}
}

func cycle11AssertUsagesAbsent(t *testing.T, symbols []Symbol, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if count := cycle11UsageNameCount(symbols, bad); count != 0 {
			t.Errorf("unexpected usage %q (count %d) in %v", bad, count, cycle11UsageNames(symbols))
		}
	}
}

func TestCycle11BasicFunctionCallSemantics(t *testing.T) {
	fixtures := []struct {
		name       string
		src        string
		funcs      map[string]Type
		wantUsages []string
	}{
		{
			name: "unqualified namespace first proven wins",
			src:  "<?php\nnamespace App;\nfunction run(): void { helper(); }\n",
			funcs: cycle11Funcs(
				`App\helper`,
				`helper`,
			),
			wantUsages: []string{`App\helper`},
		},
		{
			name:       "unqualified global fallback",
			src:        "<?php\nnamespace App;\nfunction run(): void { helper(); }\n",
			funcs:      cycle11Funcs("helper"),
			wantUsages: []string{"helper"},
		},
		{
			name:       "unqualified unresolved dropped",
			src:        "<?php\nnamespace App;\nfunction run(): void { helper(); }\n",
			funcs:      cycle11Funcs(),
			wantUsages: []string{},
		},
		{
			name:       "namespace relative proven",
			src:        "<?php\nnamespace App;\nfunction run(): void { namespace\\helper(); }\n",
			funcs:      cycle11Funcs(`App\helper`),
			wantUsages: []string{`App\helper`},
		},
		{
			name:       "namespace relative unresolved dropped",
			src:        "<?php\nnamespace App;\nfunction run(): void { namespace\\helper(); }\n",
			funcs:      cycle11Funcs("helper"),
			wantUsages: []string{},
		},
		{
			name:       "qualified in namespace",
			src:        "<?php\nnamespace App;\nfunction run(): void { Vendor\\helper(); }\n",
			funcs:      cycle11Funcs(`App\Vendor\helper`),
			wantUsages: []string{`App\Vendor\helper`},
		},
		{
			name:       "qualified unresolved dropped",
			src:        "<?php\nnamespace App;\nfunction run(): void { Vendor\\helper(); }\n",
			funcs:      cycle11Funcs(`Vendor\helper`),
			wantUsages: []string{},
		},
		{
			name:       "qualified class alias first segment",
			src:        "<?php\nnamespace App;\nuse Lib\\Thing as Thing;\nfunction run(): void { Thing\\helper(); }\n",
			funcs:      cycle11Funcs(`Lib\Thing\helper`),
			wantUsages: []string{`Lib\Thing`, `Lib\Thing\helper`},
		},
		{
			name:       "absolute",
			src:        "<?php\nnamespace App;\nfunction run(): void { \\helper(); }\n",
			funcs:      cycle11Funcs("helper"),
			wantUsages: []string{"helper"},
		},
		{
			name:       "function alias case insensitive",
			src:        "<?php\nnamespace App;\nuse function Lib\\helper;\nfunction run(): void { HELPER(); helper(); }\n",
			funcs:      cycle11Funcs(`Lib\helper`),
			wantUsages: []string{`Lib\helper`, `Lib\helper`, `Lib\helper`},
		},
		{
			name:       "explicit function alias call is not a usage edit",
			src:        "<?php\nnamespace App;\nuse function Lib\\helper as h;\nfunction run(): void { h(); H(); }\n",
			funcs:      cycle11Funcs(`Lib\helper`),
			wantUsages: []string{`Lib\helper`},
		},
		{
			name:       "class import is not function alias only import target proven",
			src:        "<?php\nnamespace App;\nuse Lib\\helper;\nfunction run(): void { helper(); }\n",
			funcs:      cycle11Funcs(`Lib\helper`),
			wantUsages: []string{`Lib\helper`},
		},
		{
			name:       "class import is not function alias global fallback",
			src:        "<?php\nnamespace App;\nuse Lib\\helper;\nfunction run(): void { helper(); }\n",
			funcs:      cycle11Funcs(`Lib\helper`, "helper"),
			wantUsages: []string{`Lib\helper`, "helper"},
		},
		{
			name:       "unresolved drops only call usage",
			src:        "<?php\nnamespace App;\nuse function Lib\\present;\nfunction run(): void { present(); missing(); }\n",
			funcs:      cycle11Funcs(`Lib\present`),
			wantUsages: []string{`Lib\present`, `Lib\present`},
		},
		{
			name:       "nested calls both proven",
			src:        "<?php\nnamespace App;\nfunction run(): void { foo(bar()); }\n",
			funcs:      cycle11Funcs(`App\foo`, `App\bar`),
			wantUsages: []string{`App\foo`, `App\bar`},
		},
		{
			name:       "nested outer unresolved inner preserved",
			src:        "<?php\nnamespace App;\nfunction run(): void { foo(bar()); }\n",
			funcs:      cycle11Funcs(`App\bar`),
			wantUsages: []string{`App\bar`},
		},
		{
			name:       "nested inner unresolved outer preserved",
			src:        "<?php\nnamespace App;\nfunction run(): void { foo(bar()); }\n",
			funcs:      cycle11Funcs(`App\foo`),
			wantUsages: []string{`App\foo`},
		},
		{
			name:       "callable expression proven inner",
			src:        "<?php\nnamespace App;\nfunction run(): void { (foo())(); }\n",
			funcs:      cycle11Funcs(`App\foo`),
			wantUsages: []string{`App\foo`},
		},
		{
			name:       "callable expression unresolved inner dropped",
			src:        "<?php\nnamespace App;\nfunction run(): void { (foo())(); }\n",
			funcs:      cycle11Funcs(),
			wantUsages: []string{},
		},
		{
			name:       "multiple calls same and different candidates",
			src:        "<?php\nnamespace App;\nfunction run(): void { foo(); foo(); bar(); }\n",
			funcs:      cycle11Funcs(`App\foo`, `App\bar`),
			wantUsages: []string{`App\foo`, `App\foo`, `App\bar`},
		},
	}

	for _, kind := range cycle11LookupKinds() {
		for _, fixture := range fixtures {
			t.Run(kind.name+"/"+fixture.name, func(t *testing.T) {
				funcs := fixture.funcs
				makeLookup := func() TypeLookup { return kind.make(funcs) }
				ref, comb := cycle11RunPair(t, fixture.src, "cycle11-basic.php", makeLookup, nil)
				if got := cycle11UsageNames(ref); !reflect.DeepEqual(got, fixture.wantUsages) {
					t.Fatalf("sequential usage names = %v, want %v", got, fixture.wantUsages)
				}
				if got := cycle11UsageNames(comb); !reflect.DeepEqual(got, fixture.wantUsages) {
					t.Fatalf("combined usage names = %v, want %v", got, fixture.wantUsages)
				}
			})
		}
	}
}

func TestCycle11FirstProvenCandidateStopsProofLookup(t *testing.T) {
	t.Run("namespace candidate wins without global lookup", func(t *testing.T) {
		src := "<?php\nnamespace App;\nfunction run(): void { helper(); }\n"
		funcs := cycle11Funcs(`App\helper`, "helper")
		refLookup := cycle11NewDeclarationLookup(funcs)
		combLookup := cycle11NewDeclarationLookup(funcs)
		ref, comb := cycle11RunPairWithLookups(t, src, "cycle11-first-proven.php", refLookup, combLookup, nil)
		wantProof := []string{`App\helper`}
		if !reflect.DeepEqual(refLookup.existsCalls, wantProof) {
			t.Fatalf("sequential proof calls = %v, want %v", refLookup.existsCalls, wantProof)
		}
		if !reflect.DeepEqual(combLookup.existsCalls, wantProof) {
			t.Fatalf("combined proof calls = %v, want %v", combLookup.existsCalls, wantProof)
		}
		if len(refLookup.returnCalls) != 0 || len(combLookup.returnCalls) != 0 {
			t.Fatalf("declaration lookup unexpectedly used FunctionReturnType: ref=%v comb=%v", refLookup.returnCalls, combLookup.returnCalls)
		}
		cycle11AssertUsagesPresent(t, ref, `App\helper`)
		cycle11AssertUsagesPresent(t, comb, `App\helper`)
	})

	t.Run("global fallback proves after namespace candidate fails", func(t *testing.T) {
		src := "<?php\nnamespace App;\nfunction run(): void { helper(); }\n"
		funcs := cycle11Funcs("helper")
		refLookup := cycle11NewDeclarationLookup(funcs)
		combLookup := cycle11NewDeclarationLookup(funcs)
		ref, comb := cycle11RunPairWithLookups(t, src, "cycle11-global-fallback.php", refLookup, combLookup, nil)
		wantProof := []string{`App\helper`, "helper"}
		if !reflect.DeepEqual(refLookup.existsCalls, wantProof) {
			t.Fatalf("sequential proof calls = %v, want %v", refLookup.existsCalls, wantProof)
		}
		if !reflect.DeepEqual(combLookup.existsCalls, wantProof) {
			t.Fatalf("combined proof calls = %v, want %v", combLookup.existsCalls, wantProof)
		}
		cycle11AssertUsagesPresent(t, ref, "helper")
		cycle11AssertUsagesPresent(t, comb, "helper")
		cycle11AssertUsagesAbsent(t, comb, `App\helper`)
	})
}

const cycle11StatefulDeclarationSource = `<?php
namespace App;
use function Lib\aliased;
#[Attr(attrCall())]
function top($p = defaultCall()): void {
    bodyCall();
    first(second());
    Lib\qualified();
    \globalCall();
    namespace\relativeCall();
    aliased();
    if (ifCall()) {
        inIf();
    }
    switch (switchCall()) {
        case caseCall():
            break;
    }
    $m = match (matchCall()) {
        armCall() => armBodyCall(),
    };
    for (forInit(); forCond(); forUpdate()) {
        inFor();
    }
    while (whileCall()) {
        inWhile();
    }
    foreach (foreachCall() as $v) {
        inForeach();
    }
    $assigned = assignCall();
    missingCall();
}
`

func TestCycle11LegacyLookupFunctionReturnTypeFallback(t *testing.T) {
	src := "<?php\nnamespace App;\nfunction run(): void { helper(); emptyRet(); missing(); }\n"
	// helper is proven through a non-empty returned Type, emptyRet is proven
	// through a present map entry whose Type is the zero value, and missing
	// returns ok=false for every candidate.
	funcs := map[string]Type{
		"helper":   namedClassType("App\\Ret"),
		"emptyret": {},
	}
	refLookup := cycle11NewLegacyLookup(funcs)
	combLookup := cycle11NewLegacyLookup(funcs)
	if _, ok := interface{}(refLookup).(FunctionDeclarationLookup); ok {
		t.Fatalf("legacy lookup unexpectedly implements FunctionDeclarationLookup")
	}
	ref, comb := cycle11RunPairWithLookups(t, src, "cycle11-legacy-fallback.php", refLookup, combLookup, nil)
	wantCalls := []string{
		`App\helper`, "helper",
		`App\emptyRet`, "emptyRet",
		`App\missing`, "missing",
	}
	if !reflect.DeepEqual(refLookup.returnCalls, wantCalls) {
		t.Fatalf("sequential legacy FunctionReturnType calls = %v, want %v", refLookup.returnCalls, wantCalls)
	}
	if !reflect.DeepEqual(combLookup.returnCalls, wantCalls) {
		t.Fatalf("combined legacy FunctionReturnType calls = %v, want %v", combLookup.returnCalls, wantCalls)
	}
	for _, out := range [][]Symbol{ref, comb} {
		if got := cycle11UsageNames(out); !reflect.DeepEqual(got, []string{"helper", "emptyRet"}) {
			t.Fatalf("legacy fallback usage names = %v, want [helper emptyRet]", got)
		}
	}
}

func TestCycle11StatefulProofOrderDeclarationLookup(t *testing.T) {
	funcs := cycle11Funcs(
		`App\attrCall`,
		`App\defaultCall`,
		`App\bodyCall`,
		`App\first`,
		"second",
		`App\Lib\qualified`,
		"globalCall",
		`App\relativeCall`,
		`Lib\aliased`,
		`App\ifCall`,
		`App\inIf`,
		`App\switchCall`,
		`App\caseCall`,
		`App\matchCall`,
		`App\armCall`,
		`App\armBodyCall`,
		`App\forInit`,
		`App\forCond`,
		`App\forUpdate`,
		`App\inFor`,
		`App\whileCall`,
		`App\inWhile`,
		`App\foreachCall`,
		`App\inForeach`,
		`App\assignCall`,
	)
	refLookup := cycle11NewDeclarationLookup(funcs)
	combLookup := cycle11NewDeclarationLookup(funcs)
	ref, comb := cycle11RunPairWithLookups(
		t,
		cycle11StatefulDeclarationSource,
		"cycle11-stateful-decl.php",
		refLookup,
		combLookup,
		nil,
	)

	wantProof := []string{
		`App\attrCall`,
		`App\defaultCall`,
		`App\bodyCall`,
		`App\first`,
		`App\second`,
		"second",
		`App\Lib\qualified`,
		"globalCall",
		`App\relativeCall`,
		`Lib\aliased`,
		`App\ifCall`,
		`App\inIf`,
		`App\switchCall`,
		`App\caseCall`,
		`App\matchCall`,
		`App\armCall`,
		`App\armBodyCall`,
		`App\forInit`,
		`App\forCond`,
		`App\forUpdate`,
		`App\inFor`,
		`App\whileCall`,
		`App\inWhile`,
		`App\foreachCall`,
		`App\inForeach`,
		`App\assignCall`,
		`App\missingCall`,
		"missingCall",
	}
	if !reflect.DeepEqual(refLookup.existsCalls, wantProof) {
		t.Fatalf("sequential proof calls = %v, want %v", refLookup.existsCalls, wantProof)
	}
	if !reflect.DeepEqual(combLookup.existsCalls, wantProof) {
		t.Fatalf("combined proof calls = %v, want %v", combLookup.existsCalls, wantProof)
	}
	if !reflect.DeepEqual(combLookup.returnCalls, refLookup.returnCalls) {
		t.Fatalf("resolver FunctionReturnType call sequence changed\nref:  %v\ncomb: %v", refLookup.returnCalls, combLookup.returnCalls)
	}
	cycle11AssertUsagesPresent(t, ref,
		`App\defaultCall`, `App\bodyCall`, `App\first`, "second", `App\Lib\qualified`,
		"globalCall", `App\relativeCall`, `Lib\aliased`, `App\ifCall`, `App\inIf`,
		`App\switchCall`, `App\caseCall`, `App\matchCall`, `App\armCall`, `App\armBodyCall`,
		`App\forInit`, `App\forCond`, `App\forUpdate`, `App\inFor`, `App\whileCall`,
		`App\inWhile`, `App\foreachCall`, `App\inForeach`, `App\assignCall`,
	)
	cycle11AssertUsagesAbsent(t, comb, `App\missingCall`)
	cycle11AssertUsagesPresent(t, comb,
		`App\defaultCall`, `App\bodyCall`, `App\first`, "second", `App\Lib\qualified`,
		"globalCall", `App\relativeCall`, `Lib\aliased`, `App\ifCall`, `App\inIf`,
		`App\switchCall`, `App\caseCall`, `App\matchCall`, `App\armCall`, `App\armBodyCall`,
		`App\forInit`, `App\forCond`, `App\forUpdate`, `App\inFor`, `App\whileCall`,
		`App\inWhile`, `App\foreachCall`, `App\inForeach`, `App\assignCall`,
	)
}

const cycle11StatefulLegacySource = `<?php
namespace App;
use function Lib\aliased;
use Lib\Thing as Thing;
#[Attr(attrCall())]
function top(): void {
    bodyCall();
    first(second());
    Thing\helper();
    \globalCall();
    namespace\relativeCall();
    aliased();
    if (ifCall()) {
        inIf();
    }
    switch (switchCall()) {
        case caseCall():
            break;
    }
    match (matchCall()) {
        armCall() => armBody(),
        default => fallbackBody(),
    };
    for (forInit(); forCond(); forUpdate()) {
        inFor();
    }
    while (whileCall()) {
        inWhile();
    }
    do {
        inDo();
    } while (doCall());
    foo/**/(commentArg());
    missingCall();
}
`

func TestCycle11StatefulProofOrderLegacyLookup(t *testing.T) {
	funcs := cycle11Funcs(
		`App\attrCall`,
		"bodyCall",
		`App\first`,
		"second",
		`Lib\Thing\helper`,
		"globalCall",
		`App\relativeCall`,
		`Lib\aliased`,
		`App\ifCall`,
		`App\inIf`,
		`App\switchCall`,
		`App\caseCall`,
		`App\matchCall`,
		`App\armCall`,
		`App\armBody`,
		`App\fallbackBody`,
		`App\forInit`,
		`App\forCond`,
		`App\forUpdate`,
		`App\inFor`,
		`App\whileCall`,
		`App\inWhile`,
		`App\inDo`,
		`App\doCall`,
		"foo",
		`App\commentArg`,
	)
	refLookup := cycle11NewLegacyLookup(funcs)
	combLookup := cycle11NewLegacyLookup(funcs)
	if _, ok := interface{}(combLookup).(FunctionDeclarationLookup); ok {
		t.Fatalf("legacy lookup test type unexpectedly implements FunctionDeclarationLookup")
	}
	ref, comb := cycle11RunPairWithLookups(
		t,
		cycle11StatefulLegacySource,
		"cycle11-stateful-legacy.php",
		refLookup,
		combLookup,
		nil,
	)

	wantProof := []string{
		`App\attrCall`,
		`App\bodyCall`,
		"bodyCall",
		`App\first`,
		`App\second`,
		"second",
		`Lib\Thing\helper`,
		"globalCall",
		`App\relativeCall`,
		`Lib\aliased`,
		`App\ifCall`,
		`App\inIf`,
		`App\switchCall`,
		`App\caseCall`,
		`App\matchCall`,
		`App\armCall`,
		`App\armBody`,
		`App\fallbackBody`,
		`App\forInit`,
		`App\forCond`,
		`App\forUpdate`,
		`App\inFor`,
		`App\whileCall`,
		`App\inWhile`,
		`App\inDo`,
		`App\doCall`,
		`App\foo`,
		"foo",
		`App\commentArg`,
		`App\missingCall`,
		"missingCall",
	}
	if !reflect.DeepEqual(refLookup.returnCalls, wantProof) {
		t.Fatalf("sequential FunctionReturnType calls = %v, want %v", refLookup.returnCalls, wantProof)
	}
	if !reflect.DeepEqual(combLookup.returnCalls, wantProof) {
		t.Fatalf("combined FunctionReturnType calls = %v, want %v", combLookup.returnCalls, wantProof)
	}
	cycle11AssertUsagesPresent(t, ref,
		"bodyCall", "second", `Lib\Thing\helper`, "globalCall", `App\relativeCall`,
		`Lib\aliased`, `App\ifCall`, `App\inIf`, `App\switchCall`, `App\caseCall`,
		`App\matchCall`, `App\armCall`, `App\armBody`, `App\fallbackBody`,
		`App\forInit`, `App\forCond`, `App\forUpdate`, `App\inFor`, `App\whileCall`,
		`App\inWhile`, `App\inDo`, `App\doCall`, "foo", `App\commentArg`,
	)
	cycle11AssertUsagesAbsent(t, comb, `App\bodyCall`, `App\second`, `App\foo`, `App\missingCall`)
	cycle11AssertUsagesPresent(t, comb,
		"bodyCall", "second", `Lib\Thing\helper`, "globalCall", `App\relativeCall`,
		`Lib\aliased`, `App\ifCall`, `App\inIf`, `App\switchCall`, `App\caseCall`,
		`App\matchCall`, `App\armCall`, `App\armBody`, `App\fallbackBody`,
		`App\forInit`, `App\forCond`, `App\forUpdate`, `App\inFor`, `App\whileCall`,
		`App\inWhile`, `App\inDo`, `App\doCall`, "foo", `App\commentArg`,
	)
}

func TestCycle11SkippedResolverRegionsWithFunctionCalls(t *testing.T) {
	fixtures := []struct {
		name        string
		src         string
		funcs       map[string]Type
		wantPresent []string
		wantAbsent  []string
		wantCounts  map[string]int
	}{
		{
			name: "if elseif else conditions comments inline html",
			src: `<?php
namespace App;
function run(): void {
    if (ifCond()) /** @var IfComment $c */ {
        ifBody();
    } elseif (elseIfCond()) {
        elseIfBody();
    } else /** doc */ {
        elseBody();
    }
    if (missingCond()) {
        missingBody();
    }
    ?>inline html text<?php
    if (afterHtmlCond()) {
        afterHtmlBody();
    }
}
`,
			funcs: cycle11Funcs(
				"ifCond", "ifBody", "elseIfCond", "elseIfBody", "elseBody",
				"afterHtmlCond", "afterHtmlBody",
			),
			wantPresent: []string{
				"ifCond", "ifBody", "elseIfCond", "elseIfBody", "elseBody",
				"afterHtmlCond", "afterHtmlBody",
			},
			wantAbsent: []string{
				`App\ifCond`, `App\ifBody`, `App\elseIfCond`, `App\elseIfBody`,
				`App\elseBody`, `App\afterHtmlCond`, `App\afterHtmlBody`,
				`App\missingCond`, `App\missingBody`,
			},
		},
		{
			name: "switch cases and match arms",
			src: `<?php
namespace App;
function run(): void {
    switch (switchCond()) /** doc */ {
        case caseCond():
            caseBody();
            break;
        default:
            defaultBody();
    }
    $m = match (matchCond()) /** doc */ {
        armCond() => armBody(),
        default => matchDefaultBody(),
    };
    match (standaloneMatchCond()) {
        standaloneArm() => standaloneArmBody(),
        default => missingMatchBody(),
    };
}
`,
			funcs: cycle11Funcs(
				"switchCond", "caseCond", "caseBody", "defaultBody",
				"matchCond", "armCond", "armBody", "matchDefaultBody",
				"standaloneMatchCond", "standaloneArm", "standaloneArmBody",
			),
			wantPresent: []string{
				"switchCond", "caseCond", "caseBody", "defaultBody",
				"matchCond", "armCond", "armBody", "matchDefaultBody",
				"standaloneMatchCond", "standaloneArm", "standaloneArmBody",
			},
			wantAbsent: []string{
				`App\switchCond`, `App\caseCond`, `App\caseBody`, `App\defaultBody`,
				`App\matchCond`, `App\armCond`, `App\armBody`, `App\matchDefaultBody`,
				`App\standaloneMatchCond`, `App\standaloneArm`, `App\standaloneArmBody`,
				`App\missingMatchBody`,
			},
		},
		{
			name: "try catch finally and catch types",
			src: `<?php
namespace App;
function run(): void {
    try {
        tryBody();
    } /** doc */ catch (CatchA|CatchB $e) /** doc */ {
        catchBody();
        missingCatchBody();
    } /** doc */ finally {
        finallyBody();
    }
}
`,
			funcs: cycle11Funcs("tryBody", "catchBody", "finallyBody"),
			wantPresent: []string{
				"tryBody", "catchBody", "finallyBody", `App\CatchA`, `App\CatchB`,
			},
			wantAbsent: []string{
				`App\tryBody`, `App\catchBody`, `App\finallyBody`, `App\missingCatchBody`,
			},
		},
		{
			name: "for foreach while do",
			src: `<?php
namespace App;
function run(): void {
    for (forInit(); forCond(); forUpdate()) {
        forBody();
    }
    foreach (foreachCollection() as $k => $v) {
        foreachBody();
        missingLoopBody();
    }
    while (whileCond()) /** doc */ {
        whileBody();
    }
    do {
        doBody();
    } while (doCond());
}
`,
			funcs: cycle11Funcs(
				"forInit", "forCond", "forUpdate", "forBody",
				"foreachCollection", "foreachBody",
				"whileCond", "whileBody", "doBody", "doCond",
			),
			wantPresent: []string{
				"forInit", "forCond", "forUpdate", "forBody",
				"foreachCollection", "foreachBody",
				"whileCond", "whileBody", "doBody", "doCond",
			},
			wantAbsent: []string{
				`App\forInit`, `App\forCond`, `App\forUpdate`, `App\forBody`,
				`App\foreachCollection`, `App\foreachBody`,
				`App\whileCond`, `App\whileBody`, `App\doBody`, `App\doCond`,
				`App\missingLoopBody`,
			},
		},
		{
			name: "assignment right left and extras",
			src: `<?php
namespace App;
function run(): void {
    $a = assignRight();
    $arr[assignLeftIndex()] = assignRight2();
    $aug += augRight();
    $b = &byRefRight();
    $c = /** doc */ assignCommented();
    missingAssign();
}
`,
			funcs: cycle11Funcs(
				"assignRight", "assignLeftIndex", "assignRight2",
				"augRight", "byRefRight", "assignCommented",
			),
			wantPresent: []string{
				"assignRight", "assignLeftIndex", "assignRight2",
				"augRight", "byRefRight", "assignCommented",
			},
			wantAbsent: []string{
				`App\assignRight`, `App\assignLeftIndex`, `App\assignRight2`,
				`App\augRight`, `App\byRefRight`, `App\assignCommented`,
				`App\missingAssign`,
			},
		},
		{
			name: "comments around function names",
			src: `<?php
namespace App;
function run(): void {
    foo/**/(commentArg());
    bar /* c */ (otherArg());
    missingFn/**/(missingArg());
}
`,
			funcs:       cycle11Funcs("foo", "commentArg", "bar", "otherArg"),
			wantPresent: []string{"foo", "commentArg", "bar", "otherArg"},
			wantAbsent: []string{
				`App\foo`, `App\commentArg`, `App\bar`, `App\otherArg`,
				`App\missingFn`, `App\missingArg`,
			},
		},
		{
			name: "function method closure arrow headers",
			src: `<?php
namespace App;
use Vendor\Attr as AttrAlias;
#[AttrAlias(attrArg(), droppedHeader())]
class Holder {
    #[MethodAttr(methodArg())]
    public function method(
        /** @var ParamDoc $p */
        #[ParamAttr(paramAttrArg())]
        P $p = defaultFn(defaultArg()),
        int $n = commentAround()
    ): RetType {
        $closure = function ($x = closureDefault()) use ($p): ClosureReturn {
            return helperInBody();
        };
        $arrow = fn($a = arrowDefault()) => arrowBody();
        return $closure($p);
    }
}
function topLevel(
    #[TopParamAttr(topParamAttrArg())] TopParam $p = topDefault()
): TopReturn {
    return new TopBody();
    missingInBody();
}
`,
			funcs: cycle11Funcs(
				"attrArg", "methodArg", "paramAttrArg",
				"defaultFn", "defaultArg", "commentAround",
				"closureDefault", "helperInBody", "arrowDefault", "arrowBody",
				"topParamAttrArg", "topDefault",
			),
			wantPresent: []string{
				"attrArg", "methodArg", "paramAttrArg",
				"defaultFn", "defaultArg", "commentAround",
				"closureDefault", "helperInBody", "arrowDefault", "arrowBody",
				"topParamAttrArg", "topDefault",
			},
			wantAbsent: []string{
				`App\attrArg`, `App\methodArg`, `App\paramAttrArg`,
				`App\defaultFn`, `App\defaultArg`, `App\commentAround`,
				`App\closureDefault`, `App\helperInBody`, `App\arrowDefault`,
				`App\arrowBody`, `App\topParamAttrArg`, `App\topDefault`,
				`App\droppedHeader`, `App\missingInBody`,
			},
		},
		{
			name: "multiple braced and nested namespaces per span context",
			src: `<?php
namespace A {
use function LibA\fn;
function callA(): void { fn(); namespace\relA(); shared(); missingA(); }
}
namespace B {
use function LibB\fn;
function callB(): void { fn(); namespace\relB(); shared(); missingB(); }
}
namespace Outer {
namespace Inner {
use function LibI\fnI;
function callI(): void { fnI(); shared(); missingInner(); }
}
}
`,
			funcs: cycle11Funcs(`LibA\fn`, `LibB\fn`, `A\relA`, `B\relB`, `LibI\fnI`, "shared"),
			wantPresent: []string{
				`LibA\fn`, `LibB\fn`, `A\relA`, `B\relB`, `LibI\fnI`, "shared",
			},
			wantAbsent: []string{
				`A\shared`, `B\shared`, `Outer\Inner\shared`,
				`App\missingA`, `App\missingB`, `App\missingInner`,
				`A\missingA`, `B\missingB`, `Outer\Inner\missingInner`,
			},
			wantCounts: map[string]int{"shared": 3},
		},
		{
			name: "multiple semicolon namespaces per span context",
			src: `<?php
namespace A;
use function LibA\fn;
function callA(): void { fn(); shared(); missingA(); }
namespace B;
use function LibB\fn;
function callB(): void { fn(); shared(); missingB(); }
`,
			funcs: cycle11Funcs(`LibA\fn`, `LibB\fn`, "shared"),
			wantPresent: []string{
				`LibA\fn`, `LibB\fn`, "shared",
			},
			wantAbsent: []string{
				`A\shared`, `B\shared`, `A\missingA`, `B\missingB`,
			},
			wantCounts: map[string]int{"shared": 2},
		},
		{
			name: "malformed return type call-like usage unchanged",
			src: `<?php
namespace App;
function broken(): returnCall() {}
`,
			funcs:       cycle11Funcs(),
			wantPresent: []string{`App\returnCall`},
			wantAbsent:  []string{},
		},
		{
			name: "malformed default header still scans calls",
			src: `<?php
namespace App;
function broken($x = defCall() {
    bodyCall();
}
`,
			funcs:       cycle11Funcs("defCall", "bodyCall"),
			wantPresent: []string{"defCall", "bodyCall"},
			wantAbsent:  []string{`App\defCall`, `App\bodyCall`},
		},
		{
			name: "malformed if condition and body still scan calls",
			src: `<?php
namespace App;
function broken() { if (cond() {
    inside();
}
`,
			funcs:       cycle11Funcs("cond", "inside"),
			wantPresent: []string{"cond", "inside"},
			wantAbsent:  []string{`App\cond`, `App\inside`},
		},
		{
			name: "truncated file still scans completed call",
			src: `<?php
namespace App;
function broken() { helper(); missing();
`,
			funcs:       cycle11Funcs(),
			wantPresent: []string{},
			wantAbsent:  []string{`App\helper`, `App\missing`},
		},
		{
			name: "truncated file proven global fallback",
			src: `<?php
namespace App;
function broken() { helper();
`,
			funcs:       cycle11Funcs("helper"),
			wantPresent: []string{"helper"},
			wantAbsent:  []string{`App\helper`},
		},
	}

	for _, kind := range cycle11LookupKinds() {
		for _, fixture := range fixtures {
			t.Run(kind.name+"/"+fixture.name, func(t *testing.T) {
				funcs := fixture.funcs
				makeLookup := func() TypeLookup { return kind.make(funcs) }
				_, comb := cycle11RunPair(t, fixture.src, "cycle11-skipped.php", makeLookup, nil)
				cycle11AssertUsagesPresent(t, comb, fixture.wantPresent...)
				cycle11AssertUsagesAbsent(t, comb, fixture.wantAbsent...)
				for name, want := range fixture.wantCounts {
					if got := cycle11UsageNameCount(comb, name); got != want {
						t.Fatalf("usage %q count = %d, want %d in %v", name, got, want, cycle11UsageNames(comb))
					}
				}
			})
		}
	}
}

const cycle11CombinedInteractionSource = `<?php
namespace App;
use function Lib\helper;
use function Lib\aliasHelper as ah;
#[ClassAttr(attrCall())]
class Service {
    public static $staticProp;
    public $prop;
    public function method(): void {}
    public static function make(): self { return new self(); }
    public function run(Local $local): void {
        $this->method();
        $this->prop;
        $local->go();
        $created = new Local();
        $created->chain();
        Service::make();
        Service::$staticProp;
        helper();
        ah();
        missing();
        foo(bar());
        $x = helper();
        $x->run();
    }
}
class Local {
    public function go(): void {}
    public function chain(): void {}
}
class Result {
    public function run(): void {}
}
`

func cycle11CombinedBaseLookup() *fakeLookup {
	return &fakeLookup{
		methods: map[string]Type{
			`app\service::method`: {},
			`app\service::make`:   namedClassType("App\\Service"),
			`app\local::go`:       {},
			`app\local::chain`:    {},
			`app\result::run`:     {},
		},
		props: map[string]Type{
			`app\service::$prop`:       {},
			`app\service::$staticprop`: {},
			`app\local::$prop`:         {},
		},
		funcs: map[string]Type{
			`lib\helper`:      namedClassType("App\\Result"),
			`lib\aliashelper`: {},
			`app\attrcall`:    {},
			`app\foo`:         {},
			`app\bar`:         {},
		},
	}
}

func TestCycle11CombinedResolverAndFunctionCallInteractions(t *testing.T) {
	lookupKinds := []struct {
		name string
		make func() TypeLookup
	}{
		{
			name: "declaration",
			make: func() TypeLookup {
				return &cycle11DeclarationLookup{fakeLookup: cycle11CombinedBaseLookup()}
			},
		},
		{
			name: "legacy",
			make: func() TypeLookup {
				return &cycle11LegacyLookup{fakeLookup: cycle11CombinedBaseLookup()}
			},
		},
	}
	nsModes := []struct {
		name  string
		nsFor func(*Document) *NamespaceInfo
	}{
		{name: "nil nsInfo", nsFor: nil},
		{
			name: "explicit nsInfo",
			nsFor: func(*Document) *NamespaceInfo {
				return ExtractNamespaceAndAliases([]byte(cycle11CombinedInteractionSource))
			},
		},
	}
	for _, lk := range lookupKinds {
		for _, nsMode := range nsModes {
			t.Run(lk.name+"/"+nsMode.name, func(t *testing.T) {
				mk := lk.make
				ref, comb := cycle11RunPair(t, cycle11CombinedInteractionSource, "cycle11-combined.php", mk, nsMode.nsFor)
				for _, out := range [][]Symbol{ref, comb} {
					cycle11AssertUsagesPresent(t, out,
						`App\Service::method`, `App\Service::$prop`, `App\Local::go`,
						`App\Local::chain`, `App\Service::make`, `Lib\helper`,
						`App\attrCall`, `App\foo`, `App\bar`, `App\Result::run`,
					)
					cycle11AssertUsagesAbsent(t, out, `App\missing`, `App\ah`, "ah")
				}
				if got := cycle11UsageNameCount(comb, `App\Result::run`); got != 1 {
					t.Fatalf("expected one resolver-rewritten helper() receiver call to App\\Result::run, got %d in %v", got, cycle11UsageNames(comb))
				}
				if got := cycle11UsageNameCount(comb, `App\Service::$prop`); got != 1 {
					t.Fatalf("expected one $this->prop rewrite, got %d in %v", got, cycle11UsageNames(comb))
				}
			})
		}
	}
}

func TestCycle11ExplicitNamespaceInfoOverride(t *testing.T) {
	src := `<?php
namespace App;
use function Lib\helper;
class Service {
    public $prop;
    public function method(): void {}
    public function run() {
        $this->method();
        $this->prop;
        helper();
        foo();
    }
}
`
	funcs := cycle11Funcs(`Other\helper`, `App\foo`, "foo")
	nilRef, nilComb := cycle11RunPair(t, src, "cycle11-explicit-nil.php",
		func() TypeLookup { return cycle11NewDeclarationLookup(funcs) }, nil)
	_ = nilRef

	explicit := &NamespaceInfo{
		Namespace:       "Override",
		Aliases:         map[string]string{},
		ClassAliases:    map[string]string{},
		FunctionAliases: map[string]string{"helper": `Other\helper`},
		ConstAliases:    map[string]string{},
	}
	explicitSnapshot := &NamespaceInfo{
		Namespace:       explicit.Namespace,
		Aliases:         map[string]string{},
		ClassAliases:    map[string]string{},
		FunctionAliases: map[string]string{"helper": explicit.FunctionAliases["helper"]},
		ConstAliases:    map[string]string{},
	}
	nsFor := func(*Document) *NamespaceInfo { return explicit }
	refLookup := cycle11NewDeclarationLookup(funcs)
	combLookup := cycle11NewDeclarationLookup(funcs)
	expRef, expComb := cycle11RunPairWithLookups(t, src, "cycle11-explicit-override.php", refLookup, combLookup, nsFor)

	if !reflect.DeepEqual(expComb, expRef) {
		t.Fatalf("explicit nsInfo combined differs from sequential")
	}
	if reflect.DeepEqual(cycle11UsageNames(nilComb), cycle11UsageNames(expComb)) {
		t.Fatalf("expected explicit nsInfo override to change resolver output; both were %v", cycle11UsageNames(expComb))
	}
	cycle11AssertUsagesPresent(t, expComb, "method", "prop", `App\foo`, `Lib\helper`)
	cycle11AssertUsagesAbsent(t, expComb, `App\Service::$prop`, `Override\Service::$prop`, `Other\helper`)
	cycle11AssertUsagesPresent(t, nilComb, `App\Service::$prop`, `App\Service::method`)
	if explicit.Namespace != explicitSnapshot.Namespace ||
		!reflect.DeepEqual(explicit.Aliases, explicitSnapshot.Aliases) ||
		!reflect.DeepEqual(explicit.ClassAliases, explicitSnapshot.ClassAliases) ||
		!reflect.DeepEqual(explicit.FunctionAliases, explicitSnapshot.FunctionAliases) ||
		!reflect.DeepEqual(explicit.ConstAliases, explicitSnapshot.ConstAliases) {
		t.Fatalf("explicit NamespaceInfo was mutated: got %#v", explicit)
	}
}

func TestCycle11NamespaceContextCacheFreshPostExtractionExplicit(t *testing.T) {
	src := `<?php
namespace A {
use function LibA\fn;
function callA(): void { fn(); namespace\relA(); shared(); missingA(); }
}
namespace B {
use function LibB\fn;
function callB(): void { fn(); namespace\relB(); shared(); missingB(); }
}
`
	funcs := cycle11Funcs(`LibA\fn`, `LibB\fn`, `A\relA`, `B\relB`, "shared")

	contextSignature := func(doc *Document) []string {
		contexts := phpDocNamespaceContextsFromDoc(doc)
		out := make([]string, 0, len(contexts))
		for _, ctx := range contexts {
			ns := ""
			if ctx.Info != nil {
				ns = ctx.Info.Namespace
			}
			out = append(out, fmt.Sprintf("%d:%d:%s", ctx.Start, ctx.End, ns))
		}
		return out
	}

	// Fresh fallback path: contexts and namespace info are populated lazily by
	// the resolution passes, with symbols extracted from a separate document.
	symDocRef := cycle11Parse(t, src, "cycle11-ns.php")
	freshRefDoc := cycle11Parse(t, src, "cycle11-ns.php")
	freshRefSymbols := cycle11Extract(t, symDocRef)
	freshRefLookup := cycle11NewDeclarationLookup(funcs)
	freshRef := cycle11Sequential(freshRefDoc, cycle11CloneSymbols(freshRefSymbols), freshRefLookup, nil)

	symDocComb := cycle11Parse(t, src, "cycle11-ns.php")
	freshCombDoc := cycle11Parse(t, src, "cycle11-ns.php")
	freshCombSymbols := cycle11Extract(t, symDocComb)
	freshCombLookup := cycle11NewDeclarationLookup(funcs)
	freshCombInput := cycle11CloneSymbols(freshCombSymbols)
	freshCombSnapshot := cycle11CloneSymbols(freshCombInput)
	freshComb := ResolveUsageTypesAndFunctionCallUsages(freshCombDoc, freshCombInput, freshCombLookup, nil)

	if !reflect.DeepEqual(freshComb, freshRef) {
		t.Fatalf("fresh combined differs from fresh sequential\nref:  %#v\ncomb: %#v", freshRef, freshComb)
	}
	if !reflect.DeepEqual(freshCombInput, freshCombSnapshot) {
		t.Fatalf("fresh combined mutated input symbols")
	}
	cycle11AssertUsagesPresent(t, freshComb, `LibA\fn`, `LibB\fn`, `A\relA`, `B\relB`, "shared")
	cycle11AssertUsagesAbsent(t, freshComb, `A\shared`, `B\shared`, `A\missingA`, `B\missingB`)
	if got := contextSignature(freshCombDoc); !reflect.DeepEqual(got, contextSignature(freshRefDoc)) {
		t.Fatalf("fresh context cache mismatch\nref:  %v\ncomb: %v", contextSignature(freshRefDoc), got)
	}

	// Repeating the combined call on the already-populated document must be stable.
	freshCombRepeated := ResolveUsageTypesAndFunctionCallUsages(
		freshCombDoc,
		cycle11CloneSymbols(freshCombSymbols),
		cycle11NewDeclarationLookup(funcs),
		nil,
	)
	if !reflect.DeepEqual(freshCombRepeated, freshComb) {
		t.Fatalf("repeated combined call changed result\nfirst:  %#v\nsecond: %#v", freshComb, freshCombRepeated)
	}

	// Post-ExtractSymbols path: extraction seeds the namespace info and context
	// caches from query controls instead of the fallback scans.
	postRefDoc := cycle11Parse(t, src, "cycle11-ns.php")
	postRefSymbols := cycle11Extract(t, postRefDoc)
	postRef := cycle11Sequential(postRefDoc, cycle11CloneSymbols(postRefSymbols), cycle11NewDeclarationLookup(funcs), nil)

	postCombDoc := cycle11Parse(t, src, "cycle11-ns.php")
	postCombSymbols := cycle11Extract(t, postCombDoc)
	postCombInput := cycle11CloneSymbols(postCombSymbols)
	postCombSnapshot := cycle11CloneSymbols(postCombInput)
	postComb := ResolveUsageTypesAndFunctionCallUsages(postCombDoc, postCombInput, cycle11NewDeclarationLookup(funcs), nil)

	if !reflect.DeepEqual(postComb, postRef) {
		t.Fatalf("post-extraction combined differs from sequential\nref:  %#v\ncomb: %#v", postRef, postComb)
	}
	if !reflect.DeepEqual(postComb, freshComb) {
		t.Fatalf("post-extraction combined differs from fresh combined\npost:  %#v\nfresh: %#v", postComb, freshComb)
	}
	if !reflect.DeepEqual(postCombInput, postCombSnapshot) {
		t.Fatalf("post-extraction combined mutated input symbols")
	}
	if !reflect.DeepEqual(contextSignature(postCombDoc), contextSignature(freshCombDoc)) {
		t.Fatalf("post-extraction contexts differ from fresh contexts\npost:  %v\nfresh: %v", contextSignature(postCombDoc), contextSignature(freshCombDoc))
	}

	// Explicit read-only namespace info supplied to both paths.
	explicitInfo := ExtractNamespaceAndAliases([]byte(src))
	explicitRefDoc := cycle11Parse(t, src, "cycle11-ns.php")
	explicitCombDoc := cycle11Parse(t, src, "cycle11-ns.php")
	explicitRefSymbols := cycle11CloneSymbols(cycle11Extract(t, explicitRefDoc))
	explicitCombSymbols := cycle11CloneSymbols(cycle11Extract(t, explicitCombDoc))
	explicitRef := cycle11Sequential(explicitRefDoc, explicitRefSymbols, cycle11NewDeclarationLookup(funcs), explicitInfo)
	explicitComb := ResolveUsageTypesAndFunctionCallUsages(
		explicitCombDoc,
		explicitCombSymbols,
		cycle11NewDeclarationLookup(funcs),
		explicitInfo,
	)
	if !reflect.DeepEqual(explicitComb, explicitRef) {
		t.Fatalf("explicit nsInfo combined differs from sequential\nref:  %#v\ncomb: %#v", explicitRef, explicitComb)
	}
	if !reflect.DeepEqual(explicitComb, freshComb) {
		t.Fatalf("explicit nsInfo combined differs from fresh combined\nref:  %#v\ncomb: %#v", explicitComb, freshComb)
	}
}

func TestCycle11NonUsageSymbolsOutsideSpansAndImmutability(t *testing.T) {
	src := "<?php\nnamespace App;\nuse function Lib\\present;\nfunction run(): void { present(); missing(); }\n"
	funcs := cycle11Funcs(`Lib\present`)

	refDoc := cycle11Parse(t, src, "cycle11-preserve.php")
	combDoc := cycle11Parse(t, src, "cycle11-preserve.php")
	refExtracted := cycle11Extract(t, refDoc)
	combExtracted := cycle11Extract(t, combDoc)

	findUsage := func(t *testing.T, doc *Document, symbols []Symbol, text string) Symbol {
		t.Helper()
		for _, sym := range symbols {
			if sym.Kind != SymbolKindUsage {
				continue
			}
			if int(sym.Range.EndByte) <= len(doc.Content) &&
				string(doc.Content[sym.Range.StartByte:sym.Range.EndByte]) == text {
				return sym
			}
		}
		t.Fatalf("usage with text %q not found in %#v", text, symbols)
		return Symbol{}
	}

	refPresent := findUsage(t, refDoc, refExtracted, "present")
	combPresent := findUsage(t, combDoc, combExtracted, "present")
	refMissing := findUsage(t, refDoc, refExtracted, "missing")
	combMissing := findUsage(t, combDoc, combExtracted, "missing")

	addSynthetics := func(symbols []Symbol, present, missing Symbol) []Symbol {
		out := cycle11CloneSymbols(symbols)
		out = append(out,
			Symbol{Name: "Keep\\NonUsagePresent", Kind: SymbolKindFunction, Range: present.Range, FilePath: present.FilePath},
			Symbol{Name: "SyntheticPresentInsideSpan", Kind: SymbolKindUsage, Range: present.Range, FilePath: present.FilePath},
			Symbol{Name: "Keep\\NonUsageMissing", Kind: SymbolKindClass, Range: missing.Range, FilePath: missing.FilePath},
			Symbol{Name: "SyntheticMissingInsideSpan", Kind: SymbolKindUsage, Range: missing.Range, FilePath: missing.FilePath},
			Symbol{Name: "Keep\\OutsideUsage", Kind: SymbolKindUsage, Range: Range{StartByte: 0, EndByte: 1}, FilePath: present.FilePath},
		)
		return out
	}
	refInput := addSynthetics(refExtracted, refPresent, refMissing)
	combInput := addSynthetics(combExtracted, combPresent, combMissing)
	refSnapshot := cycle11CloneSymbols(refInput)
	combSnapshot := cycle11CloneSymbols(combInput)

	refOut := cycle11Sequential(refDoc, refInput, cycle11NewDeclarationLookup(funcs), nil)
	combOut := ResolveUsageTypesAndFunctionCallUsages(combDoc, combInput, cycle11NewDeclarationLookup(funcs), nil)

	if !reflect.DeepEqual(combOut, refOut) {
		t.Fatalf("combined output differs from sequential\nref:  %#v\ncomb: %#v", refOut, combOut)
	}
	if !reflect.DeepEqual(refInput, refSnapshot) || !reflect.DeepEqual(combInput, combSnapshot) {
		t.Fatalf("input symbols mutated\nref before: %#v\nref after: %#v\ncomb before: %#v\ncomb after: %#v",
			refSnapshot, refInput, combSnapshot, combInput)
	}

	var sawNonUsagePresent, sawNonUsageMissing, sawSyntheticPresent, sawOutside bool
	for _, sym := range combOut {
		switch sym.Name {
		case "Keep\\NonUsagePresent":
			sawNonUsagePresent = sym.Kind == SymbolKindFunction && sym.Range == combPresent.Range
		case "Keep\\NonUsageMissing":
			sawNonUsageMissing = sym.Kind == SymbolKindClass && sym.Range == combMissing.Range
		case "SyntheticPresentInsideSpan":
			// Every usage inside a proven span is rewritten to the proven candidate.
			sawSyntheticPresent = sym.Kind == SymbolKindUsage
		case "Keep\\OutsideUsage":
			sawOutside = sym.Kind == SymbolKindUsage && sym.Range.StartByte == 0 && sym.Range.EndByte == 1
		}
	}
	if !sawNonUsagePresent || !sawNonUsageMissing {
		t.Fatalf("non-usage symbols inside call spans were not preserved: %#v", combOut)
	}
	if !sawSyntheticPresent {
		// The synthetic usage inside the proven call span must be rewritten, not
		// left under its old name; it was renamed to Lib\present by the span loop.
		cycle11AssertUsagesPresent(t, combOut, `Lib\present`)
	}
	if !sawOutside {
		t.Fatalf("usage outside call spans was not preserved: %#v", combOut)
	}
	if cycle11UsageNameCount(combOut, "SyntheticPresentInsideSpan") != 0 {
		t.Fatalf("synthetic usage inside proven span kept its old name: %v", cycle11UsageNames(combOut))
	}
	if cycle11UsageNameCount(combOut, "SyntheticMissingInsideSpan") != 0 {
		t.Fatalf("synthetic usage inside unresolved span was not dropped: %v", cycle11UsageNames(combOut))
	}
	if cycle11UsageNameCount(combOut, `App\missing`) != 0 {
		t.Fatalf("unresolved call usage was not dropped: %v", cycle11UsageNames(combOut))
	}
	if cycle11UsageNameCount(combOut, "Keep\\OutsideUsage") != 1 {
		t.Fatalf("outside usage count changed: %v", cycle11UsageNames(combOut))
	}
	// Returned slice must be independent from the input backing slice when a
	// non-nil lookup runs the second stage.
	if len(combOut) > 0 {
		combOut[0].Name = "MutatedOutputOnly"
		if combInput[0].Name == "MutatedOutputOnly" {
			t.Fatalf("mutating output slice element changed input symbols")
		}
	}
}

func cycle11ManualSymbols() []Symbol {
	return []Symbol{
		{Name: `App\helper`, Kind: SymbolKindUsage, Range: Range{StartByte: 44, EndByte: 50}, FilePath: "manual.php"},
		{Name: `App\decl`, Kind: SymbolKindFunction, Range: Range{StartByte: 30, EndByte: 34}, FilePath: "manual.php"},
		{Name: "OutsideUsage", Kind: SymbolKindUsage, Range: Range{StartByte: 0, EndByte: 1}, FilePath: "manual.php"},
	}
}

func TestCycle11DegenerateInputs(t *testing.T) {
	t.Run("nil document", func(t *testing.T) {
		input := cycle11ManualSymbols()
		snapshot := cycle11CloneSymbols(input)
		lookup := cycle11NewDeclarationLookup(cycle11Funcs("helper"))
		combOut := ResolveUsageTypesAndFunctionCallUsages(nil, input, lookup, nil)
		if !reflect.DeepEqual(input, snapshot) {
			t.Fatalf("nil document input mutated")
		}
		if !reflect.DeepEqual(combOut, snapshot) {
			t.Fatalf("nil document combined = %#v, want input %#v", combOut, snapshot)
		}
		refOut := cycle11Sequential(nil, cycle11CloneSymbols(snapshot), lookup, nil)
		if !reflect.DeepEqual(combOut, refOut) {
			t.Fatalf("nil document combined differs from sequential\nref:  %#v\ncomb: %#v", refOut, combOut)
		}
		if len(lookup.existsCalls) != 0 {
			t.Fatalf("nil document unexpectedly called lookup: %v", lookup.existsCalls)
		}
		if got := ResolveUsageTypesAndFunctionCallUsages(nil, nil, nil, nil); len(got) != 0 {
			t.Fatalf("nil document/symbols/lookup returned %#v", got)
		}
	})

	t.Run("nil tree document", func(t *testing.T) {
		doc := &Document{Path: "nil-tree.php", Content: []byte("<?php\nnamespace App;\nfunction run(): void { helper(); }\n")}
		if doc.Tree != nil {
			t.Fatalf("expected nil tree")
		}
		input := cycle11ManualSymbols()
		snapshot := cycle11CloneSymbols(input)
		lookup := cycle11NewDeclarationLookup(cycle11Funcs("helper"))
		combOut := ResolveUsageTypesAndFunctionCallUsages(doc, input, lookup, nil)
		if !reflect.DeepEqual(input, snapshot) {
			t.Fatalf("nil tree input mutated")
		}
		if !reflect.DeepEqual(combOut, snapshot) {
			t.Fatalf("nil tree combined = %#v, want input %#v", combOut, snapshot)
		}
		refOut := cycle11Sequential(doc, cycle11CloneSymbols(snapshot), lookup, nil)
		if !reflect.DeepEqual(combOut, refOut) {
			t.Fatalf("nil tree combined differs from sequential\nref:  %#v\ncomb: %#v", refOut, combOut)
		}
		if len(lookup.existsCalls) != 0 {
			t.Fatalf("nil tree unexpectedly called lookup: %v", lookup.existsCalls)
		}
		if !bytes.Equal(doc.Content, []byte("<?php\nnamespace App;\nfunction run(): void { helper(); }\n")) {
			t.Fatalf("nil tree document content mutated")
		}
	})

	t.Run("parsed empty tree", func(t *testing.T) {
		doc := cycle11Parse(t, "", "empty.php")
		if doc.Tree == nil || doc.Tree.RootNode() == nil {
			t.Fatalf("expected non-nil parsed empty root")
		}
		input := cycle11ManualSymbols()
		snapshot := cycle11CloneSymbols(input)
		lookup := cycle11NewDeclarationLookup(cycle11Funcs("helper"))
		combOut := ResolveUsageTypesAndFunctionCallUsages(doc, input, lookup, nil)
		refOut := cycle11Sequential(doc, cycle11CloneSymbols(snapshot), lookup, nil)
		if !reflect.DeepEqual(combOut, refOut) {
			t.Fatalf("empty tree combined differs from sequential\nref:  %#v\ncomb: %#v", refOut, combOut)
		}
		if !reflect.DeepEqual(combOut, snapshot) {
			t.Fatalf("empty tree output changed symbols: %#v", combOut)
		}
		if !reflect.DeepEqual(input, snapshot) {
			t.Fatalf("empty tree input mutated")
		}
		if len(lookup.existsCalls) != 0 {
			t.Fatalf("empty tree unexpectedly called lookup: %v", lookup.existsCalls)
		}
		emptySymbols, err := ExtractSymbols(doc)
		if err != nil {
			t.Fatalf("ExtractSymbols(empty): %v", err)
		}
		if len(emptySymbols) != 0 {
			t.Fatalf("expected no symbols from empty tree, got %#v", emptySymbols)
		}
		emptyRef := cycle11Sequential(doc, cycle11CloneSymbols(emptySymbols), cycle11NewDeclarationLookup(nil), nil)
		emptyComb := ResolveUsageTypesAndFunctionCallUsages(doc, cycle11CloneSymbols(emptySymbols), cycle11NewDeclarationLookup(nil), nil)
		if !reflect.DeepEqual(emptyComb, emptyRef) {
			t.Fatalf("empty symbols combined differs from sequential")
		}
	})

	t.Run("no php content fixtures", func(t *testing.T) {
		for _, src := range []string{"", "plain text", "<?php\n", "<?php echo 1;", "<!-- html -->", "<?php\nnamespace App;\n"} {
			t.Run(fmt.Sprintf("%q", src), func(t *testing.T) {
				funcs := cycle11Funcs("helper")
				ref, comb := cycle11RunPair(t, src, "cycle11-nophp.php",
					func() TypeLookup { return cycle11NewDeclarationLookup(funcs) }, nil)
				if got := cycle11UsageNames(ref); len(got) != 0 {
					t.Fatalf("expected no usages for %q, got %v", src, got)
				}
				if got := cycle11UsageNames(comb); len(got) != 0 {
					t.Fatalf("expected no usages for %q, got %v", src, got)
				}
			})
		}
	})

	t.Run("nil lookup still resolves local member usages but leaves calls untouched", func(t *testing.T) {
		src := `<?php
namespace App;
class Local {
    public function go(): void {}
    public function run(): void {
        $x = new Local();
        $x->go();
        helper();
    }
}
`
		ref, comb := cycle11RunPairWithLookups(t, src, "cycle11-nil-lookup.php", nil, nil, nil)
		if !reflect.DeepEqual(comb, ref) {
			t.Fatalf("nil lookup combined differs from sequential")
		}
		cycle11AssertUsagesPresent(t, comb, `App\Local::go`, `App\helper`)
		cycle11AssertUsagesAbsent(t, comb, `App\Local::$prop`, "helper")
	})

	t.Run("nil lookup no proof calls", func(t *testing.T) {
		src := "<?php\nnamespace App;\nfunction run(): void { helper(); missing(); }\n"
		ref, comb := cycle11RunPairWithLookups(t, src, "cycle11-nil-lookup-simple.php", nil, nil, nil)
		cycle11AssertUsagesPresent(t, ref, `App\helper`, `App\missing`)
		cycle11AssertUsagesPresent(t, comb, `App\helper`, `App\missing`)
	})
}

func TestCycle11StandaloneResolveFunctionCallUsagesBehavior(t *testing.T) {
	src := "<?php\nnamespace App;\nuse function Lib\\present;\nfunction run(): void { present(); missing(); }\n"
	doc := cycle11Parse(t, src, "cycle11-standalone.php")
	symbols := cycle11Extract(t, doc)
	snapshot := cycle11CloneSymbols(symbols)
	lookup := cycle11NewLegacyLookup(cycle11Funcs(`Lib\present`))
	out := ResolveFunctionCallUsages(doc, cycle11CloneSymbols(symbols), lookup, nil)
	if !reflect.DeepEqual(symbols, snapshot) {
		t.Fatalf("ResolveFunctionCallUsages mutated input symbols")
	}
	if got := cycle11UsageNames(out); !reflect.DeepEqual(got, []string{`Lib\present`, `Lib\present`}) {
		t.Fatalf("standalone legacy usage names = %v, want [Lib\\present Lib\\present]", got)
	}
	if len(out) != len(snapshot)-1 {
		t.Fatalf("standalone output length = %d, want %d", len(out), len(snapshot)-1)
	}
	if !reflect.DeepEqual(lookup.returnCalls, []string{`Lib\present`, `App\missing`, "missing"}) {
		t.Fatalf("standalone legacy lookup calls = %v", lookup.returnCalls)
	}

	declLookup := cycle11NewDeclarationLookup(cycle11Funcs(`Lib\present`))
	declOut := ResolveFunctionCallUsages(doc, cycle11CloneSymbols(symbols), declLookup, nil)
	if got := cycle11UsageNames(declOut); !reflect.DeepEqual(got, []string{`Lib\present`, `Lib\present`}) {
		t.Fatalf("standalone declaration usage names = %v", got)
	}
	if !reflect.DeepEqual(declLookup.existsCalls, []string{`Lib\present`, `App\missing`, "missing"}) {
		t.Fatalf("standalone declaration lookup calls = %v", declLookup.existsCalls)
	}
	if len(declLookup.returnCalls) != 0 {
		t.Fatalf("standalone declaration lookup called FunctionReturnType: %v", declLookup.returnCalls)
	}

	nilLookupOut := ResolveFunctionCallUsages(doc, cycle11CloneSymbols(symbols), nil, nil)
	if !reflect.DeepEqual(nilLookupOut, snapshot) {
		t.Fatalf("standalone nil lookup output changed symbols: %#v", nilLookupOut)
	}
}
