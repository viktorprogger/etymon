package analysis

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ws12FollowupTimeout keeps the structural-explosion red path short while
// leaving ample room for a bounded implementation.
const ws12FollowupTimeout = 2 * time.Second

func ws12FollowupMethodReturnTypes(t *testing.T, src string) map[string]Type {
	t.Helper()

	doc, err := Parse(context.Background(), []byte(src), "ws12_followup_signature.php")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols: %v", err)
	}

	out := make(map[string]Type)
	for _, sym := range symbols {
		if sym.Kind != SymbolKindMethod {
			continue
		}
		out[sym.Name] = sym.ReturnType
	}
	return out
}

// TYPE-1 follow-up: PHPDoc signature extraction must propagate budget overflow
// as whole-expression unknown. It must not return a partial union member (`Foo`)
// or a partial generic wrapper (`array<mixed>`) for an over-budget expression.
func TestWS12FollowupSignatureExtractionOverBudgetWholeUnknown(t *testing.T) {
	dnf := ws12PathologicalDNFExpr(ws12PathologicalDim)
	src := `<?php
class C {
    /** @return Foo|` + dnf + ` */
    public function unionWithOverBudget() {}

    /** @return array<` + dnf + `> */
    public function genericOverBudget() {}

    /** @return int|string */
    public function normal() {}
}
`
	returnTypes := ws12FollowupMethodReturnTypes(t, src)

	t.Run("union with over-budget intersection is whole unknown", func(t *testing.T) {
		got, ok := returnTypes["C::unionWithOverBudget"]
		if !ok {
			t.Fatalf("method symbol C::unionWithOverBudget not extracted; got %v", ws12FollowupMethodNames(returnTypes))
		}
		ws12AssertWholeUnknown(t, "C::unionWithOverBudget", got)
	})

	t.Run("generic over-budget argument is whole unknown not array<mixed>", func(t *testing.T) {
		got, ok := returnTypes["C::genericOverBudget"]
		if !ok {
			t.Fatalf("method symbol C::genericOverBudget not extracted; got %v", ws12FollowupMethodNames(returnTypes))
		}
		ws12AssertWholeUnknown(t, "C::genericOverBudget", got)
	})

	t.Run("normal return type stays exact", func(t *testing.T) {
		got, ok := returnTypes["C::normal"]
		if !ok {
			t.Fatalf("method symbol C::normal not extracted; got %v", ws12FollowupMethodNames(returnTypes))
		}
		if rendered := got.String(); rendered != "int|string" {
			t.Fatalf("C::normal return type = %q, want %q", rendered, "int|string")
		}
	})
}

func ws12FollowupMethodNames(returnTypes map[string]Type) []string {
	names := make([]string, 0, len(returnTypes))
	for name := range returnTypes {
		names = append(names, name)
	}
	return names
}

// ws12FollowupChainedGenericBindings builds:
//
//	T0 -> A0|A1|...|A(k-1)
//	T1 -> P<T0,...,T0> (k arguments)
//	...
//	T_levels -> P<T(level-1),...>
//
// Substituting T_levels structurally expands k^levels generic arguments even
// though every top-level union stays at one branch.
func ws12FollowupChainedGenericBindings(k, levels int) TemplateBindings {
	unionParts := make([]string, k)
	for i := 0; i < k; i++ {
		unionParts[i] = fmt.Sprintf("A%d", i)
	}
	bindings := TemplateBindings{
		"T0": ParseCanonicalType(strings.Join(unionParts, "|")),
	}
	for level := 1; level <= levels; level++ {
		args := make([]string, k)
		prev := fmt.Sprintf("T%d", level-1)
		for i := range args {
			args[i] = prev
		}
		bindings[fmt.Sprintf("T%d", level)] = ParseCanonicalType("P<" + strings.Join(args, ",") + ">")
	}
	return bindings
}

// TYPE-1 follow-up: nested generic template substitution must account for
// structural size growth, not only top-level union branch products. A chained
// binding of generic wrappers must terminate within the budget, degrade the
// whole expression to canonical unknown, and never emit a huge partial type.
func TestWS12FollowupStructuralGenericSubstitutionIsBoundedWholeUnknown(t *testing.T) {
	const (
		k      = 12
		levels = 7
	)
	bindings := ws12FollowupChainedGenericBindings(k, levels)
	expr := ParseCanonicalType("T7")

	got := ws12RunBounded(t, fmt.Sprintf("Substitute(T7) with %d-way %d-level generic chain", k, levels),
		ws12FollowupTimeout, func() Type {
			return expr.Substitute(bindings)
		})
	ws12AssertWholeUnknown(t, "Substitute(T7 generic chain)", got)
}
