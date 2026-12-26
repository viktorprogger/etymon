package analysis

import (
	"context"
	"strings"
	"testing"
)

// TestParse1NullsafePropertyAccessUsages pins PARSE-1: a nullsafe property
// access (`$x?->prop` / `$this?->prop`) must extract the bare member name like
// member_access_expression rather than a namespace-resolved `App\prop` usage.
// Afterwards local resolution must still bind `$this?->prop` to the declared
// property exactly like `$this->prop`.
func TestParse1NullsafePropertyAccessUsages(t *testing.T) {
	const src = `<?php
namespace App;

class C {
    public string $beta = '';

    public function run($x): void {
        $x?->alpha;
        $this->beta;
        $this?->beta;
        $x?->delta();
    }
}
`
	doc, err := Parse(context.Background(), []byte(src), "nullsafe_property.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parsed document tree is nil")
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	// usageAt returns the usage symbol covering the token [offset, offset+len).
	usageAt := func(t *testing.T, list []Symbol, offset, length int) Symbol {
		t.Helper()
		for _, s := range list {
			if s.Kind != SymbolKindUsage {
				continue
			}
			if int(s.Range.StartByte) == offset && int(s.Range.EndByte) == offset+length {
				return s
			}
		}
		t.Fatalf("no usage symbol spanning [%d,%d) %q; usages=%v",
			offset, offset+length, src[offset:offset+length], parse1UsageNames(list))
		return Symbol{}
	}
	offsetAfter := func(t *testing.T, marker, token string) int {
		t.Helper()
		idx := strings.Index(src, marker)
		if idx < 0 {
			t.Fatalf("marker %q not found in fixture", marker)
		}
		start := idx + strings.Index(marker, token)
		if start < 0 {
			t.Fatalf("token %q not in marker %q", token, marker)
		}
		return start
	}

	const (
		alphaMarker   = "$x?->alpha"
		memberMarker  = "$this->beta"
		nullMarker    = "$this?->beta"
		callMarker    = "$x?->delta()"
		alphaToken    = "alpha"
		betaToken     = "beta"
		deltaToken    = "delta"
		propertyToken = "$beta"
	)

	alphaOff := offsetAfter(t, alphaMarker, alphaToken)
	memberOff := offsetAfter(t, memberMarker, betaToken)
	nullOff := offsetAfter(t, nullMarker, betaToken)
	callOff := offsetAfter(t, callMarker, deltaToken)

	// Extractor-level contract: member property names are stored bare, matching
	// `$x->prop` and `$this->prop`.
	extracted := []struct {
		name   string
		offset int
		token  string
		want   string
	}{
		{name: "namespaced nullsafe property", offset: alphaOff, token: alphaToken, want: "alpha"},
		{name: "plain $this property baseline", offset: memberOff, token: betaToken, want: "beta"},
		{name: "$this nullsafe property", offset: nullOff, token: betaToken, want: "beta"},
		{name: "nullsafe method call stays bare", offset: callOff, token: deltaToken, want: "delta"},
	}
	for _, tc := range extracted {
		got := usageAt(t, symbols, tc.offset, len(tc.token))
		if got.Name != tc.want {
			t.Errorf("%s: extracted usage name = %q, want %q", tc.name, got.Name, tc.want)
		}
	}
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if s.Name == "App\\alpha" || s.Name == "App\\beta" || s.Name == "App\\delta" {
			t.Errorf("nullsafe member usage leaked namespace-resolved name %q", s.Name)
		}
	}

	// Resolution-level contract: nullsafe $this property access resolves to the
	// same class property as plain $this property access.
	resolved := ResolveLocalUsageTypes(doc, symbols)
	resolvedExtracted := []struct {
		name   string
		offset int
		token  string
		want   string
	}{
		{name: "namespaced nullsafe property stays bare", offset: alphaOff, token: alphaToken, want: "alpha"},
		{name: "plain $this property resolution", offset: memberOff, token: betaToken, want: "App\\C::" + propertyToken},
		{name: "$this nullsafe property resolution", offset: nullOff, token: betaToken, want: "App\\C::" + propertyToken},
		{name: "nullsafe method call stays bare after resolution", offset: callOff, token: deltaToken, want: "delta"},
	}
	for _, tc := range resolvedExtracted {
		got := usageAt(t, resolved, tc.offset, len(tc.token))
		if got.Name != tc.want {
			t.Errorf("%s: resolved usage name = %q, want %q", tc.name, got.Name, tc.want)
		}
	}
	for _, s := range resolved {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if s.Name == "App\\alpha" || s.Name == "App\\beta" || s.Name == "App\\delta" {
			t.Errorf("resolved nullsafe member usage leaked namespace-resolved name %q", s.Name)
		}
	}
}

func parse1UsageNames(symbols []Symbol) []string {
	names := make([]string, 0, len(symbols))
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			names = append(names, s.Name)
		}
	}
	return names
}
