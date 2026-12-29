package analysis

import (
	"context"
	"reflect"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// r4ProjectPreamble declares the parent class and trait used by the recovered
// class fixtures. They live in the same resolved project as the child class so
// inherited members must resolve to their real declaring owners.
const r4ProjectPreamble = `<?php
namespace App;

class ParentBase {
    public $inheritedProperty;
    public function inheritedMethod(): void {}
}

trait SharedTrait {
    public $traitProperty;
    public function traitMethod(): void {}
}
`

func r4ProjectSource(body string) string {
	return r4ProjectPreamble + "\n" + body + "\n"
}

const r4RecoveredChildBody = `class Child extends ParentBase {
    use SharedTrait;

    private $_field;
    public $parametersResolver;

    public function ownMethod(): void {}
    public function parametersResolver(): void {}
    public function genuineProbeMethod(): void {}
    public $genuineProbeProperty;

    public function normalHost(): void {
        $this->ownMethod();
        function genuineNested(): void {
            $this->genuineProbeMethod();
            $this->genuineProbeProperty;
            $this->missingNestedMember();
        }
    }

    private function _readXf($recordData) {
        if ($recordData) {
            $x = 1;
            private function recoveredMethod() {
                $this->inheritedMethod();
                $this->traitMethod();
                $this->ownMethod();
                $this->inheritedProperty;
                $this->traitProperty;
                $this->_field;
                $this->parametersResolver;
                $this->missingRecoveredMember();
                $closure = function () {
                    $this->inheritedMethod();
                };
                function genuineInRecovered(): void {
                    $this->genuineProbeMethod();
                    $this->genuineProbeProperty;
                }
            }
            private static function recoveredStatic() {
                $this->inheritedMethod();
                $this->inheritedProperty;
            }
            private function _readFormula() {
                $this->inheritedMethod();
                $first = 1;
                private function nestedRecoveredMethod() {
                    $this->traitMethod();
                    $this->_field;
                }
            }
        }
        $this->ownMethod();
    }
}`

// r4LookupFor builds the resolution lookup from the fixture's own declarations
// (parent class, trait, and member owners), mirroring the existing test project
// style without depending on an external corpus or storage layer.
func r4LookupFor(t *testing.T, symbols []Symbol) *ws2Lookup {
	t.Helper()

	lookup := &ws2Lookup{
		fakeLookup: &fakeLookup{
			methods:   map[string]Type{},
			props:     map[string]Type{},
			funcs:     map[string]Type{},
			parents:   map[string]string{},
			ancestors: map[string][]string{},
		},
		methodOwners:   map[string][2]string{},
		propertyOwners: map[string]string{},
	}

	type typeInfo struct {
		name         string
		directParent string
		traits       []string
		methods      map[string]Symbol // lowercase member -> declaration
		props        map[string]Symbol // exact property name -> declaration
	}
	types := map[string]*typeInfo{}
	typeFor := func(name string) *typeInfo {
		key := strings.ToLower(name)
		if types[key] == nil {
			types[key] = &typeInfo{
				name:    name,
				methods: map[string]Symbol{},
				props:   map[string]Symbol{},
			}
		}
		return types[key]
	}

	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindClass, SymbolKindInterface, SymbolKindTrait, SymbolKindEnum:
			info := typeFor(s.Name)
			info.name = s.Name
			if s.Kind == SymbolKindClass && s.ParentName != "" {
				info.directParent = s.ParentName
			}
		case SymbolKindTraitUse:
			info := typeFor(s.Name)
			info.traits = append(info.traits, s.ParentName)
		case SymbolKindMethod:
			info := typeFor(s.ParentName)
			info.methods[strings.ToLower(shortMemberName(s.Name))] = s
		case SymbolKindProperty:
			info := typeFor(s.ParentName)
			info.props[strings.TrimPrefix(shortMemberName(s.Name), "$")] = s
		}
	}

	var ancestorOrder func(name string, seen map[string]bool, out *[]string)
	ancestorOrder = func(name string, seen map[string]bool, out *[]string) {
		info := types[strings.ToLower(name)]
		if info == nil {
			return
		}
		key := strings.ToLower(info.name)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		*out = append(*out, info.name)
		for _, trait := range info.traits {
			ancestorOrder(trait, seen, out)
		}
		if info.directParent != "" {
			ancestorOrder(info.directParent, seen, out)
		}
	}

	for key, info := range types {
		var order []string
		ancestorOrder(info.name, map[string]bool{}, &order)
		lookup.ancestors[key] = order
		if info.directParent != "" {
			lookup.parents[key] = info.directParent
		}
		for _, ancestor := range order {
			ancestorInfo := types[strings.ToLower(ancestor)]
			if ancestorInfo == nil {
				continue
			}
			for member, decl := range ancestorInfo.methods {
				memberKey := strings.ToLower(info.name + "::" + member)
				if _, exists := lookup.methods[memberKey]; exists {
					continue
				}
				lookup.methods[memberKey] = decl.ReturnType
				lookup.methodOwners[memberKey] = [2]string{ancestorInfo.name, shortMemberName(decl.Name)}
			}
			for property, decl := range ancestorInfo.props {
				memberKey := strings.ToLower(info.name) + "::" + property
				if _, exists := lookup.props[memberKey]; exists {
					continue
				}
				lookup.props[memberKey] = decl.DeclaredType
				lookup.propertyOwners[memberKey] = ancestorInfo.name
			}
		}
	}
	return lookup
}

func r4Resolve(t *testing.T, src string) (*Document, []Symbol, []string, []string) {
	t.Helper()

	doc, err := Parse(context.Background(), []byte(src), "r4_scope_owner.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
		}
	})

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	resolvedSymbols := ResolveUsageTypes(doc, symbols, r4LookupFor(t, symbols))
	resolved, bare := classifyUsages(resolvedSymbols)
	return doc, symbols, resolved, bare
}

func r4AssertUsages(t *testing.T, resolved, bare, wantResolved, wantBare []string) {
	t.Helper()
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v (bare = %v)", resolved, wantResolved, bare)
	}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v (resolved = %v)", bare, wantBare, resolved)
	}
}

func r4FindNamedNodes(n *treesitter.Node, kind string, out *[]*treesitter.Node) {
	if n == nil {
		return
	}
	if n.Kind() == kind {
		*out = append(*out, n)
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		r4FindNamedNodes(n.NamedChild(i), kind, out)
	}
}

func r4Text(doc *Document, n *treesitter.Node) string {
	if n == nil {
		return ""
	}
	r := n.Range()
	if r.EndByte <= r.StartByte || int(r.EndByte) > len(doc.Content) {
		return ""
	}
	return string(doc.Content[r.StartByte:r.EndByte])
}

func r4DeclarationName(doc *Document, n *treesitter.Node) string {
	if n == nil {
		return ""
	}
	if name := n.ChildByFieldName("name"); name != nil {
		return r4Text(doc, name)
	}
	return ""
}

func r4PreviousNamedSibling(n *treesitter.Node) *treesitter.Node {
	parent := n.Parent()
	if parent == nil {
		return nil
	}
	for i := uint(0); i < parent.NamedChildCount(); i++ {
		child := parent.NamedChild(i)
		if child.Id() != n.Id() {
			continue
		}
		if i == 0 {
			return nil
		}
		return parent.NamedChild(i - 1)
	}
	return nil
}

func r4HasClassAncestor(n *treesitter.Node) bool {
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Kind() == "class_declaration" {
			return true
		}
	}
	return false
}

// r4AssertRecoveredShape verifies the parser produced the recovery tree shape
// this suite targets: a class method body containing function_definition nodes
// preceded by an ERROR sibling holding only the visibility/static modifiers.
func r4AssertRecoveredShape(t *testing.T, doc *Document, name, modifierPrefix string) *treesitter.Node {
	t.Helper()

	var functions []*treesitter.Node
	r4FindNamedNodes(doc.Tree.RootNode(), "function_definition", &functions)
	for _, fn := range functions {
		if r4DeclarationName(doc, fn) != name {
			continue
		}
		if parent := fn.Parent(); parent == nil || parent.Kind() != "compound_statement" {
			t.Fatalf("recovered function %q parent = %v, want compound_statement (not declaration_list)", name, parent)
		}
		if !r4HasClassAncestor(fn) {
			t.Fatalf("recovered function %q has no class_declaration ancestor", name)
		}
		prev := r4PreviousNamedSibling(fn)
		if prev == nil || prev.Kind() != "ERROR" {
			t.Fatalf("recovered function %q previous sibling = %v, want ERROR with modifiers", name, prev)
		}
		got := strings.TrimSpace(r4Text(doc, prev))
		if got != modifierPrefix {
			t.Fatalf("recovered function %q modifier ERROR = %q, want %q", name, got, modifierPrefix)
		}
		return fn
	}
	t.Fatalf("recovered function_definition %q not found", name)
	return nil
}

func TestR4RecoveredFixtureShape(t *testing.T) {
	doc, _, _, _ := r4Resolve(t, r4ProjectSource(r4RecoveredChildBody))

	r4AssertRecoveredShape(t, doc, "recoveredMethod", "private")
	r4AssertRecoveredShape(t, doc, "recoveredStatic", "private static")
	r4AssertRecoveredShape(t, doc, "_readFormula", "private")
	r4AssertRecoveredShape(t, doc, "nestedRecoveredMethod", "private")

	var methods []*treesitter.Node
	r4FindNamedNodes(doc.Tree.RootNode(), "method_declaration", &methods)
	foundReadXf := false
	for _, method := range methods {
		if r4DeclarationName(doc, method) != "_readXf" {
			continue
		}
		foundReadXf = true
		if parent := method.Parent(); parent == nil || parent.Kind() != "declaration_list" {
			t.Fatalf("recovered parent method _readXf parent = %v, want declaration_list", parent)
		}
	}
	if !foundReadXf {
		t.Fatal("method_declaration _readXf not found")
	}

	// Genuine nested functions have no modifier ERROR sibling and must stay
	// distinguishable from the recovered methods above.
	var functions []*treesitter.Node
	r4FindNamedNodes(doc.Tree.RootNode(), "function_definition", &functions)
	for _, fn := range functions {
		name := r4DeclarationName(doc, fn)
		if name != "genuineNested" && name != "genuineInRecovered" {
			continue
		}
		if parent := fn.Parent(); parent == nil || parent.Kind() != "compound_statement" {
			t.Fatalf("genuine nested function %q parent = %v, want compound_statement", name, parent)
		}
		if prev := r4PreviousNamedSibling(fn); prev != nil && prev.Kind() == "ERROR" && strings.Contains(r4Text(doc, prev), "private") {
			t.Fatalf("genuine nested function %q must not be preceded by a private modifier ERROR, got %q", name, r4Text(doc, prev))
		}
	}
}

func TestR4RecoveredMethodScopeAndOwners(t *testing.T) {
	doc, _, resolved, bare := r4Resolve(t, r4ProjectSource(r4RecoveredChildBody))
	r4AssertRecoveredShape(t, doc, "recoveredMethod", "private")
	r4AssertRecoveredShape(t, doc, "recoveredStatic", "private static")
	r4AssertRecoveredShape(t, doc, "_readFormula", "private")
	r4AssertRecoveredShape(t, doc, "nestedRecoveredMethod", "private")

	wantResolved := []string{
		"App\\Child::ownMethod",
		"App\\ParentBase::inheritedMethod",
		"App\\SharedTrait::traitMethod",
		"App\\Child::ownMethod",
		"App\\ParentBase::$inheritedProperty",
		"App\\SharedTrait::$traitProperty",
		"App\\Child::$_field",
		"App\\Child::$parametersResolver",
		"App\\ParentBase::inheritedMethod",
		"App\\ParentBase::inheritedMethod",
		"App\\SharedTrait::traitMethod",
		"App\\Child::$_field",
		"App\\Child::ownMethod",
	}
	wantBare := []string{
		"genuineProbeMethod",
		"genuineProbeProperty",
		"missingNestedMember",
		"missingRecoveredMember",
		"genuineProbeMethod",
		"genuineProbeProperty",
		"inheritedMethod",
		"inheritedProperty",
	}
	r4AssertUsages(t, resolved, bare, wantResolved, wantBare)

	for _, usage := range resolved {
		if usage == "App\\Child::inheritedMethod" || usage == "App\\Child::traitMethod" {
			t.Fatalf("recovered method usage must resolve to the inherited declaration, got provisional %q", usage)
		}
	}
	for _, usage := range bare {
		if usage == "" {
			t.Fatal("unexpected empty bare usage")
		}
	}
}

func TestR4GenuineNestedFunctionStaysUnbound(t *testing.T) {
	body := `class Child extends ParentBase {
    use SharedTrait;

    private $_field;
    public $probeProperty;

    public function ownMethod(): void {}
    public function probeMethod(): void {}

    public function normalHost(): void {
        function genuineNested(): void {
            $this->probeMethod();
            $this->probeProperty;
            $this->inheritedMethod();
            $this->traitMethod();
        }
    }

    private function _readXf($recordData) {
        if ($recordData) {
            $x = 1;
            private function recoveredMethod() {
                $first = 1;
                function genuineInRecovered(): void {
                    $this->probeMethod();
                    $this->probeProperty;
                }
            }
        }
    }
}`
	doc, symbols, resolved, bare := r4Resolve(t, r4ProjectSource(body))
	r4AssertRecoveredShape(t, doc, "recoveredMethod", "private")

	wantBare := []string{
		"probeMethod",
		"probeProperty",
		"inheritedMethod",
		"traitMethod",
		"probeMethod",
		"probeProperty",
	}
	r4AssertUsages(t, resolved, bare, nil, wantBare)

	decls := map[string]SymbolKind{}
	for _, s := range symbols {
		switch s.Kind {
		case SymbolKindMethod, SymbolKindFunction:
			decls[s.Name] = s.Kind
			if s.Kind == SymbolKindFunction && strings.Contains(s.Name, "::") {
				t.Fatalf("function declaration %q must not carry a class owner", s.Name)
			}
		}
	}
	for _, method := range []string{"App\\Child::normalHost", "App\\Child::ownMethod"} {
		if decls[method] != SymbolKindMethod {
			t.Fatalf("declaration %q kind = %q, want method", method, decls[method])
		}
	}
	for _, fn := range []string{"App\\genuineNested", "App\\genuineInRecovered", "App\\recoveredMethod"} {
		if decls[fn] != SymbolKindFunction {
			t.Fatalf("declaration %q kind = %q, want function", fn, decls[fn])
		}
	}
}

func TestR4UnboundThisNeverEmitsProvisionalOwner(t *testing.T) {
	t.Run("top level", func(t *testing.T) {
		body := `function topLevelHost(): void {
    $this->topProbe();
    $this->topProbeProperty;
}`
		_, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		r4AssertUsages(t, resolved, bare, nil, []string{"topProbe", "topProbeProperty"})
	})

	t.Run("static method", func(t *testing.T) {
		body := `class Child extends ParentBase {
    use SharedTrait;

    public $probeProperty;
    public function probeMethod(): void {}

    public static function staticHost(): void {
        $this->probeMethod();
        $this->probeProperty;
        $this->inheritedMethod();
        $this->traitMethod();
    }
}`
		_, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		r4AssertUsages(t, resolved, bare, nil, []string{
			"probeMethod",
			"probeProperty",
			"inheritedMethod",
			"traitMethod",
		})
	})

	t.Run("anonymous class inside method", func(t *testing.T) {
		body := `class Child extends ParentBase {
    public $parametersResolver;
    public function parametersResolver(): void {}
    public function outerOnly(): void {}

    public function build(): void {
        $anon = new class {
            public function inner(): void {
                $this->parametersResolver();
                $this->parametersResolver;
                $this->outerOnly();
                $this->inheritedMethod();
            }
        };
    }
}`
		_, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		r4AssertUsages(t, resolved, bare, nil, []string{
			"parametersResolver",
			"parametersResolver",
			"outerOnly",
			"inheritedMethod",
		})
	})

	t.Run("anonymous class inside recovered method", func(t *testing.T) {
		body := `class Child extends ParentBase {
    public $parametersResolver;
    public function parametersResolver(): void {}
    public function outerOnly(): void {}

    private function _readXf($recordData) {
        if ($recordData) {
            $x = 1;
            private function recoveredMethod() {
                $anon = new class {
                    public function inner(): void {
                        $this->parametersResolver();
                        $this->parametersResolver;
                        $this->outerOnly();
                        $this->inheritedMethod();
                    }
                };
            }
        }
    }
}`
		doc, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		r4AssertRecoveredShape(t, doc, "recoveredMethod", "private")
		r4AssertUsages(t, resolved, bare, nil, []string{
			"parametersResolver",
			"parametersResolver",
			"outerOnly",
			"inheritedMethod",
		})
	})

	t.Run("genuine nested function", func(t *testing.T) {
		body := `class Child extends ParentBase {
    public $probeProperty;
    public function probeMethod(): void {}

    public function host(): void {
        function genuineNested(): void {
            $this->probeMethod();
            $this->probeProperty;
        }
    }
}`
		_, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		r4AssertUsages(t, resolved, bare, nil, []string{"probeMethod", "probeProperty"})
	})
}

func TestR4RecoveryConservatism(t *testing.T) {
	t.Run("mixed modifier error is not a recovered method", func(t *testing.T) {
		for _, malformed := range []string{
			"private weird",
			"public static $broken",
		} {
			t.Run(malformed, func(t *testing.T) {
				body := `class Child extends ParentBase {
    public $probeProperty;
    public function probeMethod(): void {}

    public function host($flag): void {
        if ($flag) {
            ` + malformed + `
            function helper(): void {
                $this->probeMethod();
                $this->probeProperty;
            }
        }
    }
}`
				doc, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
				var helpers []*treesitter.Node
				r4FindNamedNodes(doc.Tree.RootNode(), "function_definition", &helpers)
				found := false
				for _, helper := range helpers {
					if r4DeclarationName(doc, helper) != "helper" {
						continue
					}
					found = true
					if parent := helper.Parent(); parent == nil || parent.Kind() != "compound_statement" {
						t.Fatalf("helper parent = %v, want compound_statement", parent)
					}
					prev := r4PreviousNamedSibling(helper)
					if prev == nil || prev.Kind() != "ERROR" {
						t.Fatalf("helper previous sibling = %v, want ERROR mix", prev)
					}
					if got := strings.TrimSpace(r4Text(doc, prev)); got != malformed {
						t.Fatalf("helper ERROR text = %q, want %q", got, malformed)
					}
				}
				if !found {
					t.Fatal("helper function_definition not found")
				}
				r4AssertUsages(t, resolved, bare, nil, []string{"probeMethod", "probeProperty"})
			})
		}
	})

	t.Run("no class ancestor stays unbound", func(t *testing.T) {
		body := `function outerHost($flag): void {
    if ($flag) {
        private function fakeRecovered(): void {
            $this->probeMethod();
        }
    }
}`
		doc, _, resolved, bare := r4Resolve(t, r4ProjectSource(body))
		var recovered []*treesitter.Node
		r4FindNamedNodes(doc.Tree.RootNode(), "function_definition", &recovered)
		found := false
		for _, fn := range recovered {
			if r4DeclarationName(doc, fn) != "fakeRecovered" {
				continue
			}
			found = true
			if parent := fn.Parent(); parent == nil || parent.Kind() != "compound_statement" {
				t.Fatalf("fakeRecovered parent = %v, want compound_statement", parent)
			}
			if prev := r4PreviousNamedSibling(fn); prev == nil || prev.Kind() != "ERROR" || strings.TrimSpace(r4Text(doc, prev)) != "private" {
				t.Fatalf("fakeRecovered previous sibling must be the private modifier ERROR, got %v", prev)
			}
		}
		if !found {
			t.Fatal("fakeRecovered function_definition not found")
		}
		r4AssertUsages(t, resolved, bare, nil, []string{"probeMethod"})
	})
}

func TestR4DeclarationSymbolsUnchanged(t *testing.T) {
	_, symbols, _, _ := r4Resolve(t, r4ProjectSource(r4RecoveredChildBody))

	// The declaration-level contract: normal methods stay class members, while
	// recovered and genuine nested function nodes keep their existing bare
	// SymbolKindFunction symbols (no class-owner prefix).
	got := map[string]SymbolKind{}
	for _, s := range symbols {
		if s.Kind != SymbolKindMethod && s.Kind != SymbolKindFunction {
			continue
		}
		got[s.Name] = s.Kind
		if s.Kind == SymbolKindFunction && strings.Contains(s.Name, "::") {
			t.Fatalf("function declaration %q must not carry a class owner", s.Name)
		}
		if s.Kind == SymbolKindFunction && s.ParentName != "" {
			t.Fatalf("function declaration %q ParentName = %q, want empty", s.Name, s.ParentName)
		}
	}

	// Build the expected map only from the fixture's real declarations.
	want := map[string]SymbolKind{
		"App\\ParentBase::inheritedMethod": SymbolKindMethod,
		"App\\SharedTrait::traitMethod":    SymbolKindMethod,
		"App\\Child::ownMethod":            SymbolKindMethod,
		"App\\Child::parametersResolver":   SymbolKindMethod,
		"App\\Child::genuineProbeMethod":   SymbolKindMethod,
		"App\\Child::normalHost":           SymbolKindMethod,
		"App\\Child::_readXf":              SymbolKindMethod,
		"App\\recoveredMethod":             SymbolKindFunction,
		"App\\genuineNested":               SymbolKindFunction,
		"App\\genuineInRecovered":          SymbolKindFunction,
		"App\\recoveredStatic":             SymbolKindFunction,
		"App\\_readFormula":                SymbolKindFunction,
		"App\\nestedRecoveredMethod":       SymbolKindFunction,
	}
	for name, kind := range want {
		if got[name] != kind {
			t.Errorf("declaration %q kind = %q, want %q", name, got[name], kind)
		}
	}
	for _, name := range []string{
		"App\\Child::recoveredMethod",
		"App\\Child::recoveredStatic",
		"App\\Child::_readFormula",
		"App\\Child::genuineNested",
		"App\\Child::genuineInRecovered",
		"App\\Child::nestedRecoveredMethod",
	} {
		if _, ok := got[name]; ok {
			t.Errorf("function declaration must not be class-owned: %q", name)
		}
	}
}
