package analysis

import (
	"context"
	"strings"
	"testing"
)

func TestR1DeclarationNamesIgnoreUseClassAliases(t *testing.T) {
	src := `<?php
namespace Fixture;

use Fixture\Metrics\Metrics;
use Fixture\Other\AliasClass as LocalClass;
use Fixture\Other\AliasIface as LocalIface;
use Fixture\Other\AliasTrait as LocalTrait;
use Fixture\Other\AliasEnum as LocalEnum;

function metrics(): void {}
class LocalClass {
    public string $prop;
    public function method(): void { $this->method(); }
}
interface LocalIface {}
trait LocalTrait {}
enum LocalEnum {}
`
	doc, err := Parse(context.Background(), []byte(src), "r1_declaration_alias.php")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil || root.HasError() {
		t.Fatalf("expected parse without errors, root.HasError=%v", root != nil && root.HasError())
	}

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols failed: %v", err)
	}

	got := make(map[SymbolKind][]string)
	for _, symbol := range symbols {
		switch symbol.Kind {
		case SymbolKindFunction, SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
			got[symbol.Kind] = append(got[symbol.Kind], symbol.Name)
		}
	}

	want := map[SymbolKind]string{
		SymbolKindFunction:  `Fixture\metrics`,
		SymbolKindClass:     `Fixture\LocalClass`,
		SymbolKindInterface: `Fixture\LocalIface`,
		SymbolKindTrait:     `Fixture\LocalTrait`,
		SymbolKindEnum:      `Fixture\LocalEnum`,
	}
	forbidden := map[SymbolKind]string{
		SymbolKindFunction:  `Fixture\Metrics\Metrics`,
		SymbolKindClass:     `Fixture\Other\AliasClass`,
		SymbolKindInterface: `Fixture\Other\AliasIface`,
		SymbolKindTrait:     `Fixture\Other\AliasTrait`,
		SymbolKindEnum:      `Fixture\Other\AliasEnum`,
	}

	for kind, wantName := range want {
		names := got[kind]
		foundExpected := false
		for _, name := range names {
			if name == forbidden[kind] {
				t.Errorf("%s declaration was renamed to alias target %q; got %v", kind, forbidden[kind], names)
			}
			if name == wantName {
				foundExpected = true
			}
		}
		if !foundExpected {
			t.Errorf("missing %s declaration %q; got %v", kind, wantName, names)
		}
		if len(names) != 1 {
			t.Errorf("expected exactly one %s declaration, got %v", kind, names)
		}
	}

	const aliasTarget = `Fixture\Other\AliasClass`
	var methodOK, propertyOK bool
	for _, symbol := range symbols {
		switch symbol.Kind {
		case SymbolKindClass, SymbolKindMethod, SymbolKindProperty:
			if strings.Contains(symbol.Name, aliasTarget) || strings.Contains(symbol.ParentName, aliasTarget) {
				t.Errorf("%s declaration references alias target %q; name=%q parent=%q", symbol.Kind, aliasTarget, symbol.Name, symbol.ParentName)
			}
		}
		if symbol.Kind == SymbolKindMethod && symbol.Name == `Fixture\LocalClass::method` && symbol.ParentName == `Fixture\LocalClass` {
			methodOK = true
		}
		if symbol.Kind == SymbolKindProperty && symbol.Name == `Fixture\LocalClass::$prop` && symbol.ParentName == `Fixture\LocalClass` {
			propertyOK = true
		}
	}
	if !methodOK {
		var methodNames []string
		for _, symbol := range symbols {
			if symbol.Kind == SymbolKindMethod {
				methodNames = append(methodNames, symbol.Name+" (parent "+symbol.ParentName+")")
			}
		}
		t.Errorf("missing method declaration %q with parent %q; got %v", `Fixture\LocalClass::method`, `Fixture\LocalClass`, methodNames)
	}
	if !propertyOK {
		var propertyNames []string
		for _, symbol := range symbols {
			if symbol.Kind == SymbolKindProperty {
				propertyNames = append(propertyNames, symbol.Name+" (parent "+symbol.ParentName+")")
			}
		}
		t.Errorf("missing property declaration %q with parent %q; got %v", `Fixture\LocalClass::$prop`, `Fixture\LocalClass`, propertyNames)
	}

	const (
		wantMethodUsage      = `Fixture\LocalClass::method`
		forbiddenMethodUsage = `Fixture\Other\AliasClass::method`
	)
	var usageNames []string
	var methodUsageOK, aliasUsageFound bool
	for _, symbol := range symbols {
		if symbol.Kind != SymbolKindUsage {
			continue
		}
		usageNames = append(usageNames, symbol.Name)
		if symbol.Name == wantMethodUsage {
			methodUsageOK = true
		}
		if symbol.Name == forbiddenMethodUsage {
			aliasUsageFound = true
		}
	}
	if !methodUsageOK {
		t.Errorf("missing method call usage %q; got usages %v", wantMethodUsage, usageNames)
	}
	if aliasUsageFound {
		t.Errorf("method call usage uses alias owner %q; got usages %v", forbiddenMethodUsage, usageNames)
	}
}
