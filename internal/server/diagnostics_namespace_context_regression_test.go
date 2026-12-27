package server

import (
	"strings"
	"testing"
)

func TestFR8DiagnosticsUsePerSpanNamespaceAliases(t *testing.T) {
	const dims = 9
	parts := make([]string, dims)
	for i := range parts {
		parts[i] = "(A|X)"
	}
	expr := strings.Join(parts, "&")
	content := "<?php\nnamespace App {\nuse App\\X as A;\nclass DocA { /** @return " + expr + " */ public function run() {} }\n}\nnamespace App\\B {\nclass DocB { /** @return " + expr + " */ public function run() {} }\n}\n"
	diagnostics := typeComplexityDiagnostics([]byte(content))
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one warning in namespace B", diagnostics)
	}
	if diagnostics[0].Range.Start.Line != 6 {
		t.Fatalf("warning line = %d, want namespace B line 6", diagnostics[0].Range.Start.Line)
	}
}
