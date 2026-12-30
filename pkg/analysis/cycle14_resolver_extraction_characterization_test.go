package analysis

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// Cycle 14 characterization tests pin the observable behavior of the analysis
// traversal, local resolver, expression-type evaluation, extraction metadata and
// type helper fast paths that Cycle 14 optimizes internally. They must pass
// unchanged on the pre-optimization implementation and on the optimized one.

func c14Parse(t *testing.T, src, path string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), path)
	if err != nil {
		t.Fatalf("Parse(%q): %v", path, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%q) returned nil document or tree", path)
	}
	t.Cleanup(func() {
		if doc.Tree != nil {
			doc.Tree.Close()
			doc.Tree = nil
		}
	})
	return doc
}

func c14ParseManual(t *testing.T, src, path string) *Document {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), path)
	if err != nil {
		t.Fatalf("Parse(%q): %v", path, err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("Parse(%q) returned nil document or tree", path)
	}
	return doc
}

func c14Extract(t *testing.T, doc *Document) []Symbol {
	t.Helper()
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("ExtractSymbols(%q): %v", doc.Path, err)
	}
	return symbols
}

func c14NodeText(doc *Document, n *treesitter.Node) string {
	if n == nil {
		return ""
	}
	return nodeText(n, doc.Content)
}

func c14FindNodesOfKind(n *treesitter.Node, kind string, out *[]*treesitter.Node) {
	if n == nil {
		return
	}
	if n.Kind() == kind {
		*out = append(*out, n)
	}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c14FindNodesOfKind(n.NamedChild(i), kind, out)
	}
}

func c14FirstNodeOfKind(n *treesitter.Node, kind string) *treesitter.Node {
	if n == nil {
		return nil
	}
	if n.Kind() == kind {
		return n
	}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		if found := c14FirstNodeOfKind(n.NamedChild(i), kind); found != nil {
			return found
		}
	}
	return nil
}

func c14DeclarationName(doc *Document, n *treesitter.Node) string {
	if n == nil {
		return ""
	}
	name := childByFieldID(n, fieldIDName)
	if name == nil {
		return ""
	}
	return c14NodeText(doc, name)
}

func c14FindNamedScope(t *testing.T, doc *Document, kind, name string) *treesitter.Node {
	t.Helper()
	var nodes []*treesitter.Node
	c14FindNodesOfKind(doc.Tree.RootNode(), kind, &nodes)
	var found *treesitter.Node
	for _, n := range nodes {
		if c14DeclarationName(doc, n) == name {
			if found != nil {
				t.Fatalf("scope %s %q found more than once", kind, name)
			}
			found = n
		}
	}
	if found == nil {
		t.Fatalf("scope %s %q not found", kind, name)
	}
	return found
}

func c14FindMemberCall(doc *Document, method string) *treesitter.Node {
	var calls []*treesitter.Node
	c14FindNodesOfKind(doc.Tree.RootNode(), "member_call_expression", &calls)
	for _, call := range calls {
		name := childByFieldID(call, fieldIDName)
		if name != nil && c14NodeText(doc, name) == method {
			return call
		}
	}
	return nil
}

func c14FindScopedCall(doc *Document, method string) *treesitter.Node {
	var calls []*treesitter.Node
	c14FindNodesOfKind(doc.Tree.RootNode(), "scoped_call_expression", &calls)
	for _, call := range calls {
		name := childByFieldID(call, fieldIDName)
		if name != nil && c14NodeText(doc, name) == method {
			return call
		}
	}
	return nil
}

func c14NearestScope(node *treesitter.Node) *treesitter.Node {
	for cur := node; cur != nil; cur = cur.Parent() {
		if isScopeKindID(cur.KindId()) {
			return cur
		}
	}
	return nil
}

// c14ClassifyUsages mirrors classifyUsages in var_types_test.go: usages are
// ordered by start byte, resolved names contain "::", and bare names are
// simple identifiers excluding "this", builtins and namespaced names.
func c14ClassifyUsages(symbols []Symbol) (resolved, bare []string) {
	type positioned struct {
		pos  uint32
		name string
	}
	var found []positioned
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		found = append(found, positioned{pos: s.Range.StartByte, name: s.Name})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].pos < found[j].pos })
	for _, f := range found {
		switch {
		case strings.Contains(f.name, "::"):
			resolved = append(resolved, f.name)
		case f.name == "this", strings.Contains(f.name, "\\"):
			continue
		default:
			if _, ok := builtinTypes[f.name]; ok {
				continue
			}
			if isSimpleIdentifier(f.name) {
				bare = append(bare, f.name)
			}
		}
	}
	return resolved, bare
}

func c14ResolveDoc(t *testing.T, src string, lookup TypeLookup) (resolved []Symbol, symbols []Symbol) {
	t.Helper()
	doc := c14Parse(t, src, "cycle14_resolve.php")
	symbols = c14Extract(t, doc)
	resolved = ResolveUsageTypes(doc, symbols, lookup)
	return resolved, symbols
}

func c14CloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func c14CloneTemplateParams(in TemplateParams) TemplateParams {
	if in == nil {
		return nil
	}
	out := make(TemplateParams, len(in))
	for i, p := range in {
		out[i] = TemplateParam{Name: p.Name, Bound: p.Bound}
	}
	return out
}

func c14CloneSymbols(in []Symbol) []Symbol {
	if in == nil {
		return nil
	}
	out := make([]Symbol, len(in))
	for i, s := range in {
		out[i] = s
		out[i].Interfaces = c14CloneStrings(s.Interfaces)
		out[i].FunctionCandidates = c14CloneStrings(s.FunctionCandidates)
		out[i].TemplateParams = c14CloneTemplateParams(s.TemplateParams)
	}
	return out
}

func c14SymbolDigest(symbols []Symbol) []string {
	out := make([]string, 0, len(symbols))
	for _, s := range symbols {
		var templates []string
		for _, p := range s.TemplateParams {
			templates = append(templates, p.Name+"="+p.Bound.String())
		}
		sort.Strings(templates)
		interfaces := c14CloneStrings(s.Interfaces)
		sort.Strings(interfaces)
		out = append(out, strings.Join([]string{
			s.FilePath,
			string(s.Kind),
			s.Name,
			s.ParentName,
			fmt.Sprintf("%d:%d:%d:%d:%d:%d", s.Range.StartByte, s.Range.EndByte, s.Range.StartPoint.Row, s.Range.StartPoint.Column, s.Range.EndPoint.Row, s.Range.EndPoint.Column),
			s.ReturnType.String(),
			s.DeclaredType.String(),
			s.ParamTypes,
			s.TemplateArgs,
			strings.Join(templates, ","),
			strings.Join(interfaces, ","),
		}, "\x00"))
	}
	return out
}

func c14SymbolByKey(t *testing.T, symbols []Symbol, kind SymbolKind, name string) Symbol {
	t.Helper()
	var matches []Symbol
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		var names []string
		for _, s := range symbols {
			names = append(names, string(s.Kind)+":"+s.Name)
		}
		t.Fatalf("symbol %s %q matched %d symbols; symbols=%v", kind, name, len(matches), names)
	}
	return matches[0]
}

func c14NewResolver(doc *Document, lookup TypeLookup) *localResolver {
	r := &localResolver{
		doc:               doc,
		ns:                buildNamespaceInfoFromDoc(doc),
		env:               ScopeTypes{},
		methods:           make(map[string]methodSignature),
		properties:        make(map[string]Type),
		functions:         make(map[string]functionSignature),
		fixes:             make(map[uint32]string),
		lookup:            lookup,
		cache:             make(map[string]lookupResult),
		deps:              make(map[string]struct{}),
		classTemplates:    make(map[string]TemplateParams),
		classTemplateArgs: make(map[string]TemplateArgs),
		templateCache:     make(map[string]TemplateParams),
		templateArgsCache: make(map[string]TemplateArgs),
		paramCache:        make(map[string][]CallParam),
	}
	if resolution, ok := lookup.(ResolutionLookup); ok {
		r.resolution = resolution
	}
	return r
}

func c14Named(name string, builtin bool) NamedType {
	return NamedType{Name: name, Builtin: builtin}
}

func c14Conjunct(members ...NamedType) Conjunct {
	return Conjunct{Members: members}
}

func c14Type(conjuncts ...Conjunct) Type {
	if len(conjuncts) == 0 {
		return Type{}
	}
	return Type{Union: conjuncts}
}

func TestCycle14NilAndDegenerateInputs(t *testing.T) {
	t.Run("nil document resolver and collectors", func(t *testing.T) {
		input := []Symbol{{Name: "Untouched", Kind: SymbolKindUsage, Range: Range{StartByte: 1, EndByte: 4}}}
		snapshot := c14CloneSymbols(input)

		if r, out := resolveUsageTypes(nil, input, nil); r != nil || !reflect.DeepEqual(out, input) {
			t.Fatalf("resolveUsageTypes(nil) = (%v, %#v), want (nil, unchanged input)", r, out)
		}
		if r, out := resolveUsageTypesWithNamespace(nil, input, nil, nil); r != nil || !reflect.DeepEqual(out, input) {
			t.Fatalf("resolveUsageTypesWithNamespace(nil) = (%v, %#v), want (nil, unchanged input)", r, out)
		}
		if out := ResolveUsageTypes(nil, input, nil); !reflect.DeepEqual(out, input) {
			t.Fatalf("ResolveUsageTypes(nil) = %#v, want unchanged input", out)
		}
		if out := ResolveUsageTypesAndFunctionCallUsages(nil, input, &fakeLookup{}, nil); !reflect.DeepEqual(out, input) {
			t.Fatalf("ResolveUsageTypesAndFunctionCallUsages(nil) = %#v, want unchanged input", out)
		}
		if out := ResolveFunctionCallUsages(nil, input, &fakeLookup{}, nil); !reflect.DeepEqual(out, input) {
			t.Fatalf("ResolveFunctionCallUsages(nil) = %#v, want unchanged input", out)
		}
		out, deps := ResolveLocalUsageTypesWithDeps(nil, input)
		if !reflect.DeepEqual(out, input) || len(deps) != 0 {
			t.Fatalf("ResolveLocalUsageTypesWithDeps(nil) = (%#v, %v), want unchanged input and no deps", out, deps)
		}
		if deps := CollectTypeDependencies(nil, input); len(deps) != 0 {
			t.Fatalf("CollectTypeDependencies(nil) = %v, want none", deps)
		}
		if !reflect.DeepEqual(input, snapshot) {
			t.Fatalf("nil document calls mutated input symbols: %#v", input)
		}
	})

	t.Run("document with nil tree", func(t *testing.T) {
		doc := &Document{Path: "cycle14_nil_tree.php", Content: []byte("<?php class A {}")}
		input := []Symbol{{Name: "Untouched", Kind: SymbolKindUsage}}
		if r, out := resolveUsageTypes(doc, input, nil); r != nil || !reflect.DeepEqual(out, input) {
			t.Fatalf("resolveUsageTypes(nil tree) = (%v, %#v), want (nil, unchanged input)", r, out)
		}
		if out := ResolveUsageTypesAndFunctionCallUsages(doc, input, &fakeLookup{}, nil); !reflect.DeepEqual(out, input) {
			t.Fatalf("ResolveUsageTypesAndFunctionCallUsages(nil tree) = %#v, want unchanged input", out)
		}
		if out := ResolveFunctionCallUsages(doc, input, &fakeLookup{}, nil); !reflect.DeepEqual(out, input) {
			t.Fatalf("ResolveFunctionCallUsages(nil tree) = %#v, want unchanged input", out)
		}
		if deps := CollectTypeDependencies(doc, input); len(deps) != 0 {
			t.Fatalf("CollectTypeDependencies(nil tree) = %v, want none", deps)
		}
	})

	t.Run("zero resolver and nil nodes", func(t *testing.T) {
		r := &localResolver{}
		r.walk(nil) // must not panic
		if got := r.exprType(nil); !got.IsUnknown() {
			t.Fatalf("exprType(nil) = %q, want unknown", got.String())
		}
		if got := enclosingNamedClass(nil, nil, nil); got != "" {
			t.Fatalf("enclosingNamedClass(nil) = %q, want empty", got)
		}
		if got := classifyFunctionScope(nil, nil, nil); got != (functionScopeContext{}) {
			t.Fatalf("classifyFunctionScope(nil) = %+v, want zero context", got)
		}
		if got := scopeThisBinding(nil, functionScopeContext{}); got != thisUnbound {
			t.Fatalf("scopeThisBinding(nil) = %v, want thisUnbound", got)
		}
		if got := thisClassAtNode(nil, nil, nil); got != "" {
			t.Fatalf("thisClassAtNode(nil) = %q, want empty", got)
		}
		if got := classScopeAtNode(nil, nil, nil); got != "" {
			t.Fatalf("classScopeAtNode(nil) = %q, want empty", got)
		}
		if got := nodeText(nil, []byte("abc")); got != "" {
			t.Fatalf("nodeText(nil) = %q, want empty", got)
		}
		if got := normalizeType(Type{}); !got.IsUnknown() {
			t.Fatalf("normalizeType(zero) = %q, want unknown", got.String())
		}
		if got := stripNamespaceTrivia(""); got != "" {
			t.Fatalf("stripNamespaceTrivia(empty) = %q, want empty", got)
		}
	})

	t.Run("nil extraction and metadata helpers", func(t *testing.T) {
		if got := signatureReturnType(nil, nil, nil, ""); !got.IsUnknown() {
			t.Fatalf("signatureReturnType(nil) = %q, want unknown", got.String())
		}
		if got := signatureDeclaredType(nil, nil, nil, ""); !got.IsUnknown() {
			t.Fatalf("signatureDeclaredType(nil) = %q, want unknown", got.String())
		}
		if got := signatureParamTypes(nil, nil, nil, ""); got != "" {
			t.Fatalf("signatureParamTypes(nil) = %q, want empty", got)
		}
		if got := precedingDocComment(nil, nil); got != "" {
			t.Fatalf("precedingDocComment(nil) = %q, want empty", got)
		}
		if got := templateNamesFor(nil, nil); got != nil {
			t.Fatalf("templateNamesFor(nil) = %v, want nil", got)
		}
		if isConstructorDeclaration(nil, nil) {
			t.Fatal("isConstructorDeclaration(nil) = true, want false")
		}
		if got := enclosingPropertyDeclaration(nil); got != nil {
			t.Fatalf("enclosingPropertyDeclaration(nil) = %v, want nil", got)
		}
		if got := enclosingClassLikeDeclaration(nil); got != nil {
			t.Fatalf("enclosingClassLikeDeclaration(nil) = %v, want nil", got)
		}
		if got := enclosingAncestorByKindID(nil, kindIDClassDeclaration); got != nil {
			t.Fatalf("enclosingAncestorByKindID(nil) = %v, want nil", got)
		}
		if decl, name := propertyDeclarationContext(nil, nil); decl != nil || name != "" {
			t.Fatalf("propertyDeclarationContext(nil) = (%v, %q), want (nil, empty)", decl, name)
		}
		if got := enclosingDeclaration(nil, "property_declaration"); got != nil {
			t.Fatalf("enclosingDeclaration(nil) = %v, want nil", got)
		}
	})

	t.Run("empty and truncated documents do not panic", func(t *testing.T) {
		for _, src := range []string{
			"",
			"<?php",
			"<?php $x =",
			"<?php class {",
			"<?php function f( { $x = new(",
			"<?php if (",
		} {
			doc := c14ParseManual(t, src, "cycle14_degenerate.php")
			symbols, err := ExtractSymbols(doc)
			if err != nil {
				doc.Tree.Close()
				t.Fatalf("ExtractSymbols(%q): %v", src, err)
			}
			before := c14CloneSymbols(symbols)
			_ = ResolveLocalUsageTypes(doc, symbols)
			_, deps := ResolveLocalUsageTypesWithDeps(doc, symbols)
			if !sort.StringsAreSorted(deps) {
				doc.Tree.Close()
				t.Fatalf("deps not sorted for %q: %v", src, deps)
			}
			_ = CollectTypeDependencies(doc, symbols)
			_ = ResolveUsageTypesAndFunctionCallUsages(doc, symbols, &fakeLookup{}, nil)
			if !reflect.DeepEqual(symbols, before) {
				doc.Tree.Close()
				t.Fatalf("degenerate resolution mutated symbols for %q", src)
			}
			doc.Tree.Close()
		}
	})
}

func TestCycle14NodeTextClamping(t *testing.T) {
	doc := c14Parse(t, "<?php\nnamespace App;\nclass Foo {}\n", "cycle14_node_text.php")
	root := doc.Tree.RootNode()
	name := c14FirstNodeOfKind(root, "name")
	if name == nil {
		t.Fatal("name node not found")
	}
	// Find the class name rather than the namespace name.
	var classNode *treesitter.Node
	var nodes []*treesitter.Node
	c14FindNodesOfKind(root, "class_declaration", &nodes)
	if len(nodes) != 1 {
		t.Fatalf("class declarations = %d, want 1", len(nodes))
	}
	classNode = childByFieldID(nodes[0], fieldIDName)
	if classNode == nil {
		t.Fatal("class name node not found")
	}
	if got := nodeText(classNode, doc.Content); got != "Foo" {
		t.Fatalf("nodeText(class name) = %q, want %q", got, "Foo")
	}
	start := int(classNode.StartByte())
	end := int(classNode.EndByte())
	if got := nodeText(classNode, doc.Content[:start+1]); got != "F" {
		t.Fatalf("nodeText(end clamped to start+1) = %q, want %q", got, "F")
	}
	if got := nodeText(classNode, doc.Content[:start]); got != "" {
		t.Fatalf("nodeText(end clamped to start) = %q, want empty", got)
	}
	if got := nodeText(classNode, doc.Content[:start-1]); got != "" {
		t.Fatalf("nodeText(content shorter than start) = %q, want empty", got)
	}
	if got := nodeText(classNode, nil); got != "" {
		t.Fatalf("nodeText(nil content) = %q, want empty", got)
	}
	if got := nodeText(classNode, doc.Content[:end]); got != "Foo" {
		t.Fatalf("nodeText(exact content) = %q, want %q", got, "Foo")
	}
	// UTF-8 bytes are handled by byte range without rune conversion.
	utf8Doc := c14Parse(t, "<?php\n/* é */ class Café {}\n", "cycle14_node_text_utf8.php")
	var utf8Classes []*treesitter.Node
	c14FindNodesOfKind(utf8Doc.Tree.RootNode(), "class_declaration", &utf8Classes)
	if len(utf8Classes) != 1 {
		t.Fatalf("utf8 class declarations = %d, want 1", len(utf8Classes))
	}
	utf8Name := childByFieldID(utf8Classes[0], fieldIDName)
	if got := nodeText(utf8Name, utf8Doc.Content); got != "Café" {
		t.Fatalf("nodeText(utf8 class name) = %q, want %q", got, "Café")
	}
}

func TestCycle14StripNamespaceTriviaTable(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"Foo", "Foo"},
		{"\\Foo", "\\Foo"},
		{"  Foo  ", "Foo"},
		{"\t\r\nFoo\f\v", "Foo"},
		{"Foo \\ Bar", "Foo\\Bar"},
		{"Foo/**/\\Bar", "Foo\\Bar"},
		{"Foo/*x*/Bar", "FooBar"},
		{"Foo//comment\nBar", "FooBar"},
		{"Foo#comment\nBar", "FooBar"},
		{"Foo//comment?>Bar", "Foo?>Bar"},
		{"Foo#comment?>Bar", "Foo?>Bar"},
		{"  \\  Foo\\Bar  ", "\\Foo\\Bar"},
		{"\\", "\\"},
		{"/", "/"},
		{"//", ""},
		{"#", ""},
		{"/**/", ""},
		{"/*/", ""},
		{"/* unterminated", ""},
		{"// unterminated", ""},
		{"# unterminated", ""},
		{"/**/A/**/", "A"},
		{"A/*a*/\\/*b*/B", "A\\B"},
		{"Über\\Ökonom", "Über\\Ökonom"},
		{"namespace\u00a0\\helper", "namespace\u00a0\\helper"},
		{"namespace\u200b\\helper", "namespace\u200b\\helper"},
		{"namespace\ufeff\\helper", "namespace\ufeff\\helper"},
		{"Foo\x00Bar", "Foo\x00Bar"},
		{"1namespace\\helper", "1namespace\\helper"},
		{"Foo\\Bar\\Baz", "Foo\\Bar\\Baz"},
	}
	for _, tc := range cases {
		if got := stripNamespaceTrivia(tc.in); got != tc.want {
			t.Errorf("stripNamespaceTrivia(%q) = %q, want %q", tc.in, got, tc.want)
		}
		// Repeated evaluation must be deterministic and idempotent.
		first := stripNamespaceTrivia(tc.in)
		if second := stripNamespaceTrivia(tc.in); second != first {
			t.Errorf("stripNamespaceTrivia(%q) not deterministic: %q vs %q", tc.in, first, second)
		}
		if again := stripNamespaceTrivia(tc.want); again != tc.want {
			// The canonical output is already trivia-free only when the input
			// did not intentionally preserve non-ASCII trivia; both preserved
			// forms are stable.
			if again != stripNamespaceTrivia(tc.in) {
				t.Errorf("stripNamespaceTrivia output for %q unstable: %q vs %q", tc.in, again, tc.want)
			}
		}
	}

	canonical := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"\\Foo", "Foo"},
		{" \\ Foo\\Bar ", "Foo\\Bar"},
		{"Foo/**/\\Bar", "Foo\\Bar"},
		{"namespace \u00a0\\helper", "namespace\u00a0\\helper"},
	}
	for _, tc := range canonical {
		if got := canonicalNamespaceText(tc.in); got != tc.want {
			t.Errorf("canonicalNamespaceText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCycle14NormalizeTypeTableAndNoMutation(t *testing.T) {
	cases := []struct {
		name string
		in   Type
		want string
	}{
		{"nil", Type{}, ""},
		{"empty conjunct", c14Type(c14Conjunct()), ""},
		{"single empty member", c14Type(c14Conjunct(c14Named("", false))), ""},
		{"single null", c14Type(c14Conjunct(c14Named("null", true))), ""},
		{"single name", c14Type(c14Conjunct(c14Named("App\\A", false))), "App\\A"},
		{"single mixed null empty", c14Type(c14Conjunct(c14Named("null", true), c14Named("", false), c14Named("App\\A", false))), "App\\A"},
		{"union null and name", c14Type(c14Conjunct(c14Named("App\\A", false)), c14Conjunct(c14Named("null", true))), "App\\A"},
		{"duplicate names", c14Type(c14Conjunct(c14Named("App\\A", false)), c14Conjunct(c14Named("App\\A", false))), "App\\A"},
		{"ordered duplicate", c14Type(c14Conjunct(c14Named("App\\B", false)), c14Conjunct(c14Named("App\\A", false)), c14Conjunct(c14Named("App\\B", false))), "App\\B|App\\A"},
		{"intersection keeps inner order", c14Type(c14Conjunct(c14Named("App\\A", false), c14Named("App\\B", false), c14Named("App\\A", false))), "App\\A&App\\B&App\\A"},
		{"intersection null filtered", c14Type(c14Conjunct(c14Named("null", true), c14Named("App\\A", false), c14Named("App\\B", false))), "App\\A&App\\B"},
		{"duplicate conjunct", c14Type(c14Conjunct(c14Named("App\\A", false), c14Named("App\\B", false)), c14Conjunct(c14Named("App\\A", false), c14Named("App\\B", false))), "App\\A&App\\B"},
		{"generic distinct args", c14Type(c14Conjunct(NamedType{Name: "App\\G", Args: []Type{c14Type(c14Conjunct(c14Named("App\\A", false)))}}), c14Conjunct(NamedType{Name: "App\\G", Args: []Type{c14Type(c14Conjunct(c14Named("App\\B", false)))}})), "App\\G<App\\A>|App\\G<App\\B>"},
		{"generic duplicate args", c14Type(c14Conjunct(NamedType{Name: "App\\G", Args: []Type{c14Type(c14Conjunct(c14Named("App\\A", false)))}}), c14Conjunct(NamedType{Name: "App\\G", Args: []Type{c14Type(c14Conjunct(c14Named("App\\A", false)))}})), "App\\G<App\\A>"},
		{"NULL uppercase kept", c14Type(c14Conjunct(c14Named("NULL", false))), "NULL"},
		{"builtin kept", c14Type(c14Conjunct(c14Named("int", true)), c14Conjunct(c14Named("App\\A", false))), "int|App\\A"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := deepCopyType(tc.in)
			got := normalizeType(tc.in)
			if got.String() != tc.want {
				t.Fatalf("normalizeType(%q) = %q, want %q", tc.in.String(), got.String(), tc.want)
			}
			if !reflect.DeepEqual(tc.in, before) {
				t.Fatalf("normalizeType mutated its input: before=%#v after=%#v", before, tc.in)
			}
			if (tc.want == "") != got.IsUnknown() {
				t.Fatalf("normalizeType(%q).IsUnknown() = %v, want %v", tc.in.String(), got.IsUnknown(), tc.want == "")
			}
			// Idempotence and deterministic cache-friendly evaluation.
			if twice := normalizeType(tc.in); !reflect.DeepEqual(got, twice) {
				t.Fatalf("normalizeType(%q) not deterministic: %#v vs %#v", tc.in.String(), got, twice)
			}
			if second := normalizeType(got); second.String() != tc.want {
				t.Fatalf("normalizeType(normalizeType) = %q, want %q", second.String(), tc.want)
			}
		})
	}

	t.Run("unionTypes does not mutate operands", func(t *testing.T) {
		a := c14Type(c14Conjunct(c14Named("App\\A", false), c14Named("null", true)))
		b := c14Type(c14Conjunct(c14Named("App\\B", false)), c14Conjunct(c14Named("App\\A", false)))
		aBefore := deepCopyType(a)
		bBefore := deepCopyType(b)
		got := unionTypes(a, b)
		if got.String() != "App\\A|App\\B" {
			t.Fatalf("unionTypes = %q, want %q", got.String(), "App\\A|App\\B")
		}
		if !reflect.DeepEqual(a, aBefore) || !reflect.DeepEqual(b, bBefore) {
			t.Fatalf("unionTypes mutated operands: a=%#v b=%#v", a, b)
		}
		if unknown := unionTypes(Type{}, a); unknown.String() != a.String() {
			t.Fatalf("unionTypes(unknown, a) = %q, want %q", unknown.String(), a.String())
		}
		if unknown := unionTypes(a, Type{}); unknown.String() != a.String() {
			t.Fatalf("unionTypes(a, unknown) = %q, want %q", unknown.String(), a.String())
		}
	})
}

func deepCopyType(t Type) Type {
	if t.Union == nil {
		return Type{}
	}
	out := Type{Union: make([]Conjunct, len(t.Union))}
	for i, c := range t.Union {
		var members []NamedType
		if c.Members != nil {
			members = make([]NamedType, len(c.Members))
			for j, m := range c.Members {
				var args []Type
				if m.Args != nil {
					args = make([]Type, len(m.Args))
					for k, a := range m.Args {
						args[k] = deepCopyType(a)
					}
				}
				members[j] = NamedType{Name: m.Name, Args: args, Builtin: m.Builtin}
			}
		}
		out.Union[i] = Conjunct{Members: members}
	}
	return out
}

func TestCycle14NumericKindAndFieldIDs(t *testing.T) {
	src := `<?php
namespace App;
use Vendor\Thing;
use Vendor\Group\{A, B as C};
#[MarkerAttr]
class C extends Base implements Iface {
    use TraitA, TraitB {
        TraitB::m insteadof TraitA;
    }
    public const K = OtherClass::CONST;
    /** doc */
    public function targetMethod(NamedParam $p): Ret {
        namespace\relCall();
        $x = new C();
        $x = ($x ? $x : clone $x);
        $x = $x[0];
        $x = $x instanceof OtherClass;
        $x = $x->prop;
        $x = $x?->prop;
        $x = $x->call();
        $x = $x?->call();
        $x = Foo::call();
        $x = Foo::$prop;
        $x = self::call();
        $call = helper(1);
        $closure = function () { return 1; };
        $arrow = fn() => 1;
        if ($x) { helper(); } elseif ($x) { helper(); } else { helper(); }
        while ($x) { helper(); }
        for ($i = 0; $i < 1; $i++) { helper(); }
        do { helper(); } while ($x);
        foreach ($x as $k => $v) { helper(); }
        switch ($x) { case 1: helper(); break; default: helper(); }
        $m = match ($x) { 1 => 1, default => 2 };
        try { helper(); } catch (Err $e) { helper(); } finally { helper(); }
        try { helper(); } catch (Err $e) {}
        $anon = new class {};
        return $x;
    }
}
interface Iface {}
trait TraitA { public function m() {} }
trait TraitB { public function m() {} }
function fnDef(): void {}
`
	doc := c14Parse(t, src, "cycle14_ids.php")
	root := doc.Tree.RootNode()
	kinds := []struct {
		kind string
		want uint16
	}{
		{"class_declaration", kindIDClassDeclaration},
		{"interface_declaration", kindIDInterfaceDeclaration},
		{"trait_declaration", kindIDTraitDeclaration},
		{"function_definition", kindIDFunctionDefinition},
		{"method_declaration", kindIDMethodDeclaration},
		{"anonymous_function", kindIDAnonymousFunction},
		{"arrow_function", kindIDArrowFunction},
		{"formal_parameters", kindIDFormalParameters},
		{"declaration_list", kindIDDeclarationList},
		{"compound_statement", kindIDCompoundStatement},
		{"if_statement", kindIDIfStatement},
		{"else_if_clause", kindIDElseIfClause},
		{"else_clause", kindIDElseClause},
		{"while_statement", kindIDWhileStatement},
		{"for_statement", kindIDForStatement},
		{"do_statement", kindIDDoStatement},
		{"foreach_statement", kindIDForeachStatement},
		{"switch_statement", kindIDSwitchStatement},
		{"switch_block", kindIDSwitchBlock},
		{"case_statement", kindIDCaseStatement},
		{"default_statement", kindIDDefaultStatement},
		{"match_expression", kindIDMatchExpression},
		{"match_block", kindIDMatchBlock},
		{"match_conditional_expression", kindIDMatchConditionalExpression},
		{"match_default_expression", kindIDMatchDefaultExpression},
		{"try_statement", kindIDTryStatement},
		{"catch_clause", kindIDCatchClause},
		{"finally_clause", kindIDFinallyClause},
		{"assignment_expression", kindIDAssignmentExpression},
		{"object_creation_expression", kindIDObjectCreationExpression},
		{"function_call_expression", kindIDFunctionCallExpression},
		{"member_call_expression", kindIDMemberCallExpression},
		{"nullsafe_member_call_expression", kindIDNullsafeMemberCallExpression},
		{"member_access_expression", kindIDMemberAccessExpression},
		{"nullsafe_member_access_expression", kindIDNullsafeMemberAccessExpression},
		{"scoped_call_expression", kindIDScopedCallExpression},
		{"scoped_property_access_expression", kindIDScopedPropertyAccessExpression},
		{"class_constant_access_expression", kindIDClassConstantAccessExpression},
		{"class_interface_clause", kindIDClassInterfaceClause},
		{"base_clause", kindIDBaseClause},
		{"use_declaration", kindIDUseDeclaration},
		{"use_instead_of_clause", kindIDUseInsteadOfClause},
		{"attribute", kindIDAttribute},
		{"namespace_use_declaration", kindIDNamespaceUseDeclaration},
		{"namespace_use_group", kindIDNamespaceUseGroup},
		{"namespace_use_clause", kindIDNamespaceUseClause},
		{"binary_expression", kindIDBinaryExpression},
		{"conditional_expression", kindIDConditionalExpression},
		{"parenthesized_expression", kindIDParenthesizedExpression},
		{"subscript_expression", kindIDSubscriptExpression},
		{"clone_expression", kindIDCloneExpression},
		{"anonymous_class", kindIDAnonymousClass},
		{"named_type", kindIDNamedType},
		{"name", kindIDName},
		{"qualified_name", kindIDQualifiedName},
		{"relative_name", kindIDRelativeName},
		{"relative_scope", kindIDRelativeScope},
		{"variable_name", kindIDVariableName},
		{"comment", kindIDComment},
	}
	for _, tc := range kinds {
		n := c14FirstNodeOfKind(root, tc.kind)
		if n == nil {
			t.Errorf("fixture missing node kind %q", tc.kind)
			continue
		}
		if tc.want == 0 {
			t.Errorf("cached kindID for %q is zero", tc.kind)
		}
		if got := n.KindId(); got != tc.want {
			t.Errorf("node %q KindId() = %d, cached kindID = %d", tc.kind, got, tc.want)
		}
	}

	malformed := c14Parse(t, "<?php @@@ class Broken {", "cycle14_ids_error.php")
	if errNode := c14FirstNodeOfKind(malformed.Tree.RootNode(), "ERROR"); errNode == nil {
		t.Error("malformed fixture missing ERROR node")
	} else if kindIDError == 0 || errNode.KindId() != kindIDError {
		t.Errorf("ERROR KindId() = %d, cached kindIDError = %d", errNode.KindId(), kindIDError)
	}

	// Field ID cache round-trips on real nodes and treats absent fields as nil.
	method := c14FindNamedScope(t, doc, "method_declaration", "targetMethod")
	if got := c14NodeText(doc, childByFieldID(method, fieldIDName)); got != "targetMethod" {
		t.Fatalf("childByFieldID(name) = %q, want targetMethod", got)
	}
	for _, field := range []struct {
		name string
		id   uint16
	}{
		{"parameters", fieldIDParameters},
		{"body", fieldIDBody},
		{"return_type", fieldIDReturnType},
	} {
		if field.id == 0 {
			t.Errorf("cached fieldID %s is zero", field.name)
		}
		if childByFieldID(method, field.id) == nil {
			t.Errorf("childByFieldID(%s) = nil, want node", field.name)
		}
	}
	if got := childByFieldID(method, 0); got != nil {
		t.Fatalf("childByFieldID(0) = %v, want nil", got)
	}
	if got := childByFieldID(method, fieldIDConsequence); got != nil {
		t.Fatalf("childByFieldID(consequence) = %v, want nil", got)
	}
	if childByFieldID(method, fieldIDFunction) != nil {
		t.Errorf("method unexpectedly has function field")
	}
}

func TestCycle14ScopeKindPredicatesDirect(t *testing.T) {
	doc := c14Parse(t, `<?php
class C {
    public function m() {}
}
interface I {}
function f() {}
$closure = function () {};
$arrow = fn() => 1;
$anon = new class {};
`, "cycle14_scope_predicates.php")
	root := doc.Tree.RootNode()
	cases := []struct {
		kind    string
		scope   bool
		named   bool
		closure bool
		like    bool
	}{
		{"function_definition", true, true, false, false},
		{"method_declaration", true, true, false, false},
		{"anonymous_function", true, false, true, false},
		{"arrow_function", true, false, true, false},
		{"class_declaration", false, false, false, true},
		{"anonymous_class", false, false, false, true},
		{"interface_declaration", false, false, false, true},
		{"compound_statement", false, false, false, false},
	}
	for _, tc := range cases {
		n := c14FirstNodeOfKind(root, tc.kind)
		if n == nil {
			t.Fatalf("fixture missing %q", tc.kind)
		}
		id := n.KindId()
		if got := isScopeKindID(id); got != tc.scope {
			t.Errorf("isScopeKindID(%q) = %v, want %v", tc.kind, got, tc.scope)
		}
		if got := isNamedScopeKindID(id); got != tc.named {
			t.Errorf("isNamedScopeKindID(%q) = %v, want %v", tc.kind, got, tc.named)
		}
		if got := isClosureKindID(id); got != tc.closure {
			t.Errorf("isClosureKindID(%q) = %v, want %v", tc.kind, got, tc.closure)
		}
		if got := isClassLikeNodeKindID(id); got != tc.like {
			t.Errorf("isClassLikeNodeKindID(%q) = %v, want %v", tc.kind, got, tc.like)
		}
	}
	for _, id := range []uint16{0, 1, ^uint16(0)} {
		if isScopeKindID(id) || isNamedScopeKindID(id) || isClosureKindID(id) || isClassLikeNodeKindID(id) {
			t.Errorf("kind predicate matched sentinel kind ID %d", id)
		}
	}
}

func TestCycle14ScopeClassificationCleanFixture(t *testing.T) {
	const src = `<?php
namespace App;

class NamedBase {
    public function baseTouch(): void {}
}

trait TraitOne {
    public $traitProp;
    public function traitTouch(): void {}
}

interface IfaceOne {
    public function ifaceTouch(IfaceParam $p): void;
}

enum EnumOne: string {
    case A = 'a';
    public function enumTouch(): void {}
}

class NamedClass extends NamedBase {
    public $prop;
    public function touch(): void {}
    public static function staticTouch(): void {}

    public function directHost(): void {
        $this->directCtx();
        self::directSelfCtx();
        $closure = function () {
            $this->closureCtx();
            self::closureSelfCtx();
        };
        $staticClosure = static function () {
            $this->staticClosureCtx();
            self::staticClosureSelfCtx();
        };
        $arrow = fn() => $this->arrowCtx();
        $arrowSelf = fn() => self::arrowSelfCtx();
        $anon = new class {
            public function anonMethod(): void {
                $this->anonCtx();
                self::anonSelfCtx();
            }
        };
        $anonArg = new class($this->anonArgCtx()) {
            public function anonMethod2(): void {
                $this->anonCtx2();
            }
        };
        function nestedInMethod(): void {
            $this->nestedCtx();
            self::nestedSelfCtx();
        }
    }

    public static function staticHost(): void {
        $this->staticDirectCtx();
        self::staticSelfCtx();
        $closure = function () {
            $this->staticHostClosureCtx();
            self::staticHostClosureSelfCtx();
        };
        $arrow = fn() => $this->staticHostArrowCtx();
        $this->staticHostAfterClosure();
    }
}

trait TraitHost {
    public function traitHost(): void {
        $this->traitCtx();
        self::traitSelfCtx();
    }
}

enum EnumHost: string {
    case A = 'a';
    public function enumHost(): void {
        $this->enumCtx();
        self::enumSelfCtx();
    }
}

$topAnon = new class {
    public function topAnonMethod(): void {
        $this->topAnonCtx();
        self::topAnonSelfCtx();
    }
};

function topLevelHost(): void {
    $this->topCtx();
    self::topSelfCtx();
}
`
	doc := c14Parse(t, src, "cycle14_scope_clean.php")
	if doc.Tree.RootNode().HasError() {
		t.Fatalf("clean scope fixture unexpectedly has parse errors")
	}
	nsInfo := buildNamespaceInfoFromDoc(doc)

	markerLookup := func() *fakeLookup {
		methods := map[string]Type{}
		add := func(class, member string) {
			methods[strings.ToLower("App\\"+class+"::"+member)] = namedClassType("void")
		}
		for _, m := range []string{
			"directCtx", "closureCtx", "staticClosureCtx", "arrowCtx", "anonCtx", "anonCtx2",
			"anonArgCtx", "nestedCtx", "staticDirectCtx", "staticHostClosureCtx",
			"staticHostArrowCtx", "staticHostAfterClosure", "traitCtx", "enumCtx",
			"topAnonCtx", "topCtx",
		} {
			add("NamedClass", m)
		}
		for _, m := range []string{"directSelfCtx", "closureSelfCtx", "staticClosureSelfCtx", "arrowSelfCtx", "staticSelfCtx", "staticHostClosureSelfCtx"} {
			add("NamedClass", m)
		}
		add("TraitHost", "traitSelfCtx")
		add("TraitHost", "traitCtx")
		add("EnumHost", "enumSelfCtx")
		add("EnumHost", "enumCtx")
		return &fakeLookup{methods: methods}
	}

	type expectation struct {
		marker      string
		scopeNode   string
		scopeKind   string
		ctxClass    string
		ctxStatic   bool
		ctxRecover  bool
		binding     thisBinding
		thisClass   string
		classScope  string
		scopeTarget *treesitter.Node
	}
	scopeFor := func(marker string) (*treesitter.Node, *treesitter.Node) {
		call := c14FindMemberCall(doc, marker)
		if call == nil {
			call = c14FindScopedCall(doc, marker)
		}
		if call == nil {
			t.Fatalf("marker call %q not found", marker)
		}
		scope := c14NearestScope(call)
		if scope == nil {
			t.Fatalf("nearest scope for %q not found", marker)
		}
		return call, scope
	}
	expectations := []expectation{
		{marker: "directCtx", ctxClass: "App\\NamedClass", binding: thisFromClass, thisClass: "App\\NamedClass", classScope: "App\\NamedClass"},
		{marker: "closureCtx", ctxClass: "App\\NamedClass", binding: thisInherited, thisClass: "App\\NamedClass", classScope: "App\\NamedClass"},
		{marker: "staticClosureCtx", ctxClass: "App\\NamedClass", ctxStatic: true, binding: thisUnbound, thisClass: "", classScope: "App\\NamedClass"},
		{marker: "arrowCtx", ctxClass: "App\\NamedClass", binding: thisInherited, thisClass: "App\\NamedClass", classScope: "App\\NamedClass"},
		{marker: "anonCtx", ctxClass: "", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "anonCtx2", ctxClass: "", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "anonArgCtx", ctxClass: "App\\NamedClass", binding: thisFromClass, thisClass: "App\\NamedClass", classScope: "App\\NamedClass"},
		{marker: "nestedCtx", ctxClass: "App\\NamedClass", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "staticDirectCtx", ctxClass: "App\\NamedClass", ctxStatic: true, binding: thisUnbound, thisClass: "", classScope: "App\\NamedClass"},
		{marker: "staticHostClosureCtx", ctxClass: "App\\NamedClass", binding: thisInherited, thisClass: "", classScope: "App\\NamedClass"},
		{marker: "staticHostArrowCtx", ctxClass: "App\\NamedClass", binding: thisInherited, thisClass: "", classScope: "App\\NamedClass"},
		{marker: "staticHostAfterClosure", ctxClass: "App\\NamedClass", ctxStatic: true, binding: thisUnbound, thisClass: "", classScope: "App\\NamedClass"},
		{marker: "traitCtx", ctxClass: "App\\TraitHost", binding: thisFromClass, thisClass: "App\\TraitHost", classScope: "App\\TraitHost"},
		{marker: "enumCtx", ctxClass: "App\\EnumHost", binding: thisFromClass, thisClass: "App\\EnumHost", classScope: "App\\EnumHost"},
		{marker: "topAnonCtx", ctxClass: "", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "topCtx", ctxClass: "", binding: thisUnbound, thisClass: "", classScope: ""},
	}
	for _, exp := range expectations {
		call, scope := scopeFor(exp.marker)
		ctx := classifyFunctionScope(scope, doc, nsInfo)
		if ctx.class != exp.ctxClass || ctx.static != exp.ctxStatic || ctx.recovered != exp.ctxRecover {
			t.Errorf("%s: classifyFunctionScope = %+v, want class=%q static=%v recovered=%v", exp.marker, ctx, exp.ctxClass, exp.ctxStatic, exp.ctxRecover)
		}
		if got := enclosingNamedClass(scope, doc, nsInfo); got != exp.ctxClass {
			t.Errorf("%s: enclosingNamedClass = %q, want %q", exp.marker, got, exp.ctxClass)
		}
		if got := scopeThisBinding(scope, ctx); got != exp.binding {
			t.Errorf("%s: scopeThisBinding = %v, want %v", exp.marker, got, exp.binding)
		}
		if got := thisClassAtNode(call, doc, nsInfo); got != exp.thisClass {
			t.Errorf("%s: thisClassAtNode = %q, want %q", exp.marker, got, exp.thisClass)
		}
		if got := classScopeAtNode(call, doc, nsInfo); got != exp.classScope {
			t.Errorf("%s: classScopeAtNode = %q, want %q", exp.marker, got, exp.classScope)
		}
		// Marker usage should resolve iff a class scope / $this binding exists.
		resolved, symbols := c14ResolveDoc(t, src, markerLookup())
		resolvedNames, bareNames := c14ClassifyUsages(resolved)
		if exp.thisClass != "" {
			want := exp.thisClass + "::" + exp.marker
			if !containsString(resolvedNames, want) {
				t.Errorf("%s: resolved usage missing %q; resolved=%v bare=%v", exp.marker, want, resolvedNames, bareNames)
			}
		} else if !containsString(bareNames, exp.marker) {
			t.Errorf("%s: expected bare usage %q; resolved=%v bare=%v", exp.marker, exp.marker, resolvedNames, bareNames)
		}
		_ = symbols
	}

	// Interface abstract method still exposes class scope and `$this` binding.
	ifaceMethod := c14FindNamedScope(t, doc, "method_declaration", "ifaceTouch")
	ifaceParam := c14FirstNodeOfKind(ifaceMethod, "simple_parameter")
	ifaceCtx := classifyFunctionScope(ifaceMethod, doc, nsInfo)
	if ifaceCtx.class != "App\\IfaceOne" || ifaceCtx.static || ifaceCtx.recovered {
		t.Errorf("interface method ctx = %+v, want class App\\IfaceOne non-static", ifaceCtx)
	}
	if got := scopeThisBinding(ifaceMethod, ifaceCtx); got != thisFromClass {
		t.Errorf("interface method binding = %v, want thisFromClass", got)
	}
	if got := thisClassAtNode(ifaceParam, doc, nsInfo); got != "App\\IfaceOne" {
		t.Errorf("interface param thisClassAtNode = %q, want App\\IfaceOne", got)
	}
	if got := classScopeAtNode(ifaceParam, doc, nsInfo); got != "App\\IfaceOne" {
		t.Errorf("interface param classScopeAtNode = %q, want App\\IfaceOne", got)
	}

	// Self markers follow class scope exactly: closures/arrows/static scopes
	// keep it, genuine nested functions and anonymous-class bodies cut it.
	resolved, _ := c14ResolveDoc(t, src, markerLookup())
	resolvedNames, bareNames := c14ClassifyUsages(resolved)
	for _, want := range []string{
		"App\\NamedClass::directSelfCtx",
		"App\\NamedClass::closureSelfCtx",
		"App\\NamedClass::staticClosureSelfCtx",
		"App\\NamedClass::arrowSelfCtx",
		"App\\NamedClass::staticSelfCtx",
		"App\\NamedClass::staticHostClosureSelfCtx",
		"App\\TraitHost::traitSelfCtx",
		"App\\EnumHost::enumSelfCtx",
	} {
		if !containsString(resolvedNames, want) {
			t.Errorf("missing resolved self usage %q; resolved=%v bare=%v", want, resolvedNames, bareNames)
		}
	}
	for _, wantBare := range []string{"nestedSelfCtx", "anonSelfCtx", "topAnonSelfCtx", "topSelfCtx"} {
		if !containsString(bareNames, wantBare) {
			t.Errorf("missing bare self usage %q; resolved=%v bare=%v", wantBare, resolvedNames, bareNames)
		}
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestCycle14ScopeClassificationRecoveredFixture(t *testing.T) {
	const src = `<?php
namespace App;

class RecoveredHost {
    public function touch(): void {}
    private function host($flag) {
        if ($flag) {
            private function recoveredNonStatic(): void {
                $this->recoveredCtx();
                self::recoveredSelfCtx();
                $closure = function () {
                    $this->recoveredClosureCtx();
                    self::recoveredClosureSelfCtx();
                };
                function genuineInRecovered(): void {
                    $this->inRecoveredNestedCtx();
                    self::inRecoveredNestedSelfCtx();
                }
            }
            private static function recoveredStatic(): void {
                $this->recoveredStaticCtx();
                self::recoveredStaticSelfCtx();
            }
            private weird
            function mixedModifierNested(): void {
                $this->mixedCtx();
                self::mixedSelfCtx();
            }
        }
    }
}
`
	doc := c14Parse(t, src, "cycle14_scope_recovered.php")
	nsInfo := buildNamespaceInfoFromDoc(doc)

	assertModifierError := func(scope *treesitter.Node, want string) {
		t.Helper()
		prev := scope.PrevNamedSibling()
		if prev == nil || prev.KindId() != kindIDError {
			t.Fatalf("scope %q previous sibling = %v, want ERROR", c14DeclarationName(doc, scope), prev)
		}
		if got := strings.TrimSpace(c14NodeText(doc, prev)); got != want {
			t.Fatalf("scope %q modifier ERROR = %q, want %q", c14DeclarationName(doc, scope), got, want)
		}
	}

	recoveredNonStatic := c14FindNamedScope(t, doc, "function_definition", "recoveredNonStatic")
	recoveredStatic := c14FindNamedScope(t, doc, "function_definition", "recoveredStatic")
	genuineInRecovered := c14FindNamedScope(t, doc, "function_definition", "genuineInRecovered")
	mixedModifier := c14FindNamedScope(t, doc, "function_definition", "mixedModifierNested")
	assertModifierError(recoveredNonStatic, "private")
	assertModifierError(recoveredStatic, "private static")
	assertModifierError(mixedModifier, "private weird")

	if rec, stat := recoveredClassMethodModifiers(recoveredNonStatic); !rec || stat {
		t.Errorf("recoveredClassMethodModifiers(recoveredNonStatic) = (%v,%v), want (true,false)", rec, stat)
	}
	if rec, stat := recoveredClassMethodModifiers(recoveredStatic); !rec || !stat {
		t.Errorf("recoveredClassMethodModifiers(recoveredStatic) = (%v,%v), want (true,true)", rec, stat)
	}
	if rec, stat := recoveredClassMethodModifiers(genuineInRecovered); rec || stat {
		t.Errorf("recoveredClassMethodModifiers(genuineInRecovered) = (%v,%v), want (false,false)", rec, stat)
	}
	if rec, stat := recoveredClassMethodModifiers(mixedModifier); rec || stat {
		t.Errorf("recoveredClassMethodModifiers(mixedModifier) = (%v,%v), want (false,false)", rec, stat)
	}

	lookup := &fakeLookup{methods: map[string]Type{
		"app\\recoveredhost::recoveredctx":             namedClassType("void"),
		"app\\recoveredhost::recoveredclosurectx":      namedClassType("void"),
		"app\\recoveredhost::recoveredclosureselfctx":  namedClassType("void"),
		"app\\recoveredhost::recoveredselfctx":         namedClassType("void"),
		"app\\recoveredhost::recoveredstaticselfctx":   namedClassType("void"),
		"app\\recoveredhost::recoveredstaticctx":       namedClassType("void"),
		"app\\recoveredhost::mixedctx":                 namedClassType("void"),
		"app\\recoveredhost::mixedselfctx":             namedClassType("void"),
		"app\\recoveredhost::inrecoverednestedctx":     namedClassType("void"),
		"app\\recoveredhost::inrecoverednestedselfctx": namedClassType("void"),
	}}

	type expectation struct {
		marker     string
		ctxClass   string
		ctxStatic  bool
		ctxRecover bool
		binding    thisBinding
		thisClass  string
		classScope string
	}
	scopeFor := func(marker string) (*treesitter.Node, *treesitter.Node) {
		call := c14FindMemberCall(doc, marker)
		if call == nil {
			call = c14FindScopedCall(doc, marker)
		}
		if call == nil {
			t.Fatalf("marker call %q not found", marker)
		}
		return call, c14NearestScope(call)
	}
	expectations := []expectation{
		{marker: "recoveredCtx", ctxClass: "App\\RecoveredHost", ctxRecover: true, binding: thisFromClass, thisClass: "App\\RecoveredHost", classScope: "App\\RecoveredHost"},
		{marker: "recoveredClosureCtx", ctxClass: "App\\RecoveredHost", binding: thisInherited, thisClass: "App\\RecoveredHost", classScope: "App\\RecoveredHost"},
		{marker: "recoveredSelfCtx", ctxClass: "App\\RecoveredHost", ctxRecover: true, binding: thisFromClass, thisClass: "App\\RecoveredHost", classScope: "App\\RecoveredHost"},
		{marker: "recoveredClosureSelfCtx", ctxClass: "App\\RecoveredHost", binding: thisInherited, thisClass: "App\\RecoveredHost", classScope: "App\\RecoveredHost"},
		{marker: "inRecoveredNestedCtx", ctxClass: "App\\RecoveredHost", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "inRecoveredNestedSelfCtx", ctxClass: "App\\RecoveredHost", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "recoveredStaticCtx", ctxClass: "App\\RecoveredHost", ctxStatic: true, ctxRecover: true, binding: thisUnbound, thisClass: "", classScope: "App\\RecoveredHost"},
		{marker: "recoveredStaticSelfCtx", ctxClass: "App\\RecoveredHost", ctxStatic: true, ctxRecover: true, binding: thisUnbound, thisClass: "", classScope: "App\\RecoveredHost"},
		{marker: "mixedCtx", ctxClass: "App\\RecoveredHost", binding: thisUnbound, thisClass: "", classScope: ""},
		{marker: "mixedSelfCtx", ctxClass: "App\\RecoveredHost", binding: thisUnbound, thisClass: "", classScope: ""},
	}
	for _, exp := range expectations {
		call, scope := scopeFor(exp.marker)
		if scope == nil {
			t.Fatalf("%s: nearest scope not found", exp.marker)
		}
		ctx := classifyFunctionScope(scope, doc, nsInfo)
		if ctx.class != exp.ctxClass || ctx.static != exp.ctxStatic || ctx.recovered != exp.ctxRecover {
			t.Errorf("%s: classifyFunctionScope = %+v, want class=%q static=%v recovered=%v", exp.marker, ctx, exp.ctxClass, exp.ctxStatic, exp.ctxRecover)
		}
		if got := enclosingNamedClass(scope, doc, nsInfo); got != exp.ctxClass {
			t.Errorf("%s: enclosingNamedClass = %q, want %q", exp.marker, got, exp.ctxClass)
		}
		if got := scopeThisBinding(scope, ctx); got != exp.binding {
			t.Errorf("%s: scopeThisBinding = %v, want %v", exp.marker, got, exp.binding)
		}
		if got := thisClassAtNode(call, doc, nsInfo); got != exp.thisClass {
			t.Errorf("%s: thisClassAtNode = %q, want %q", exp.marker, got, exp.thisClass)
		}
		if got := classScopeAtNode(call, doc, nsInfo); got != exp.classScope {
			t.Errorf("%s: classScopeAtNode = %q, want %q", exp.marker, got, exp.classScope)
		}
	}

	resolved, _ := c14ResolveDoc(t, src, lookup)
	resolvedNames, bareNames := c14ClassifyUsages(resolved)
	wantResolved := []string{
		"App\\RecoveredHost::recoveredCtx",
		"App\\RecoveredHost::recoveredSelfCtx",
		"App\\RecoveredHost::recoveredClosureCtx",
		"App\\RecoveredHost::recoveredClosureSelfCtx",
		"App\\RecoveredHost::recoveredStaticSelfCtx",
	}
	if !reflect.DeepEqual(resolvedNames, wantResolved) {
		t.Errorf("resolved usages = %v, want %v (bare=%v)", resolvedNames, wantResolved, bareNames)
	}
	for _, bare := range []string{
		"inRecoveredNestedCtx",
		"inRecoveredNestedSelfCtx",
		"recoveredStaticCtx",
		"mixedCtx",
		"mixedSelfCtx",
	} {
		if !containsString(bareNames, bare) {
			t.Errorf("expected bare usage %q; bare=%v", bare, bareNames)
		}
	}
}

func TestCycle14ExprTypeMatrixAndRepeatedEvaluation(t *testing.T) {
	alphaType := namedClassType("App\\Alpha")
	betaType := namedClassType("App\\Beta")
	callableAlpha := Type{Union: []Conjunct{{Members: []NamedType{{Name: "callable", Builtin: true, Args: []Type{alphaType}}}}}}
	arrayAlpha := Type{Union: []Conjunct{{Members: []NamedType{{Name: "array", Builtin: true, Args: []Type{alphaType}}}}}}

	baseLookup := func() *fakeLookup {
		return &fakeLookup{
			methods: map[string]Type{
				"app\\alpha::method": betaType,
				"app\\alpha::make":   betaType,
				"app\\base::make":    namedClassType("App\\Gamma"),
			},
			props: map[string]Type{
				"app\\alpha::prop": betaType,
			},
			funcs: map[string]Type{
				"app\\foo": betaType,
			},
			parents: map[string]string{
				"app\\alpha": "App\\Base",
			},
		}
	}

	type testCase struct {
		name   string
		expr   string
		class  string
		env    ScopeTypes
		lookup bool
		want   string
	}
	cases := []testCase{
		{name: "variable", expr: `$x`, env: ScopeTypes{"$x": alphaType}, want: "App\\Alpha"},
		{name: "parenthesized variable", expr: `($x)`, env: ScopeTypes{"$x": alphaType}, want: "App\\Alpha"},
		{name: "missing variable", expr: `$missing`, want: ""},
		{name: "new named class", expr: `new Alpha()`, want: "App\\Alpha"},
		{name: "new named class nil lookup", expr: `new Alpha()`, lookup: false, want: "App\\Alpha"},
		{name: "new self", expr: `new self()`, class: "App\\Alpha", want: "App\\Alpha"},
		{name: "new static", expr: `new static()`, class: "App\\Alpha", want: "App\\Alpha"},
		{name: "new parent", expr: `new parent()`, class: "App\\Alpha", want: "App\\Base"},
		{name: "new class string variable", expr: `new $cls()`, env: ScopeTypes{"$cls": classStringType("App\\Alpha")}, want: "App\\Alpha"},
		{name: "new anonymous class", expr: `new class {}`, want: ""},
		{name: "member call", expr: `$obj->method()`, env: ScopeTypes{"$obj": alphaType}, want: "App\\Beta"},
		{name: "nullsafe member call", expr: `$obj?->method()`, env: ScopeTypes{"$obj": alphaType}, want: "App\\Beta"},
		{name: "missing member call", expr: `$obj->missing()`, env: ScopeTypes{"$obj": alphaType}, want: ""},
		{name: "member access", expr: `$obj->prop`, env: ScopeTypes{"$obj": alphaType}, want: "App\\Beta"},
		{name: "nullsafe member access", expr: `$obj?->prop`, env: ScopeTypes{"$obj": alphaType}, want: "App\\Beta"},
		{name: "scoped call named", expr: `Alpha::make()`, want: "App\\Beta"},
		{name: "scoped call self", expr: `self::make()`, class: "App\\Alpha", want: "App\\Beta"},
		{name: "scoped call static", expr: `static::make()`, class: "App\\Alpha", want: "App\\Beta"},
		{name: "scoped call parent", expr: `parent::make()`, class: "App\\Alpha", want: "App\\Gamma"},
		{name: "scoped call class string", expr: `$cls::make()`, env: ScopeTypes{"$cls": classStringType("App\\Alpha")}, want: "App\\Beta"},
		{name: "scoped property local", expr: `Alpha::$stack`, want: "App\\Beta"},
		{name: "scoped property class string", expr: `$cls::$stack`, env: ScopeTypes{"$cls": classStringType("App\\Alpha")}, want: "App\\Beta"},
		{name: "subscript array", expr: `$arr[0]`, env: ScopeTypes{"$arr": arrayAlpha}, want: "App\\Alpha"},
		{name: "subscript missing receiver", expr: `$arr[0]`, want: ""},
		{name: "clone", expr: `clone $x`, env: ScopeTypes{"$x": alphaType}, want: "App\\Alpha"},
		{name: "conditional", expr: `$c ? new Alpha() : new Beta()`, want: "App\\Alpha|App\\Beta"},
		{name: "match", expr: `match ($v) { 1 => new Alpha(), default => new Beta() }`, want: "App\\Alpha|App\\Beta"},
		{name: "assignment expression", expr: `($x = new Alpha())`, want: "App\\Alpha"},
		{name: "function call", expr: `foo()`, want: "App\\Beta"},
		{name: "function call nil lookup", expr: `foo()`, lookup: false, want: ""},
		{name: "callable variable call", expr: `$fn()`, env: ScopeTypes{"$fn": callableAlpha}, want: "App\\Alpha"},
		{name: "arrow literal", expr: `fn() => new Alpha()`, want: "callable<App\\Alpha>"},
		{name: "closure literal", expr: `function () { return new Alpha(); }`, want: "callable<App\\Alpha>"},
		{name: "empty closure literal", expr: `function () {}`, want: "callable"},
		{name: "class constant class-string", expr: `Alpha::class`, want: "class-string<App\\Alpha>"},
		{name: "variable class constant class-string", expr: `$cls::class`, env: ScopeTypes{"$cls": classStringType("App\\Alpha")}, want: "class-string<App\\Alpha>"},
		{name: "chain call", expr: `(new Alpha())->method()`, want: "App\\Beta"},
		{name: "binary expression", expr: `$x + 1`, env: ScopeTypes{"$x": alphaType}, want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "<?php\nnamespace App;\nfunction probe() {\n    $result = " + tc.expr + ";\n}\n"
			doc := c14ParseManual(t, src, "cycle14_expr_matrix.php")
			defer doc.Tree.Close()
			var assignment *treesitter.Node
			var assignments []*treesitter.Node
			c14FindNodesOfKind(doc.Tree.RootNode(), "assignment_expression", &assignments)
			for _, a := range assignments {
				left := childByFieldID(a, fieldIDLeft)
				if left != nil && c14NodeText(doc, left) == "$result" {
					assignment = a
					break
				}
			}
			if assignment == nil {
				t.Fatalf("assignment node not found in %q", src)
			}
			right := childByFieldID(assignment, fieldIDRight)
			if right == nil {
				t.Fatalf("assignment right node missing in %q", src)
			}
			var lookup TypeLookup = baseLookup()
			if tc.name == "function call nil lookup" || tc.name == "new named class nil lookup" {
				lookup = nil
			}
			r := c14NewResolver(doc, lookup)
			r.class = tc.class
			r.properties["App\\Alpha::stack"] = namedClassType("App\\Beta")
			for k, v := range tc.env {
				r.env[k] = v
			}
			got := r.exprType(right)
			if got.String() != tc.want {
				t.Fatalf("exprType(%q) = %q, want %q", tc.expr, got.String(), tc.want)
			}
			// Re-evaluating the same node with unchanged state must return the
			// same value (memoized result equivalence).
			if again := r.exprType(right); !reflect.DeepEqual(got, again) || again.String() != tc.want {
				t.Fatalf("exprType(%q) second evaluation = %#v, want %#v", tc.expr, again, got)
			}
		})
	}
}

func TestCycle14ExprTypeMemoInvalidationThroughWalkers(t *testing.T) {
	t.Run("assignment changes variable used in its own right side", func(t *testing.T) {
		doc := c14Parse(t, "<?php\nnamespace App;\n$c = $c->m();\n", "cycle14_memo_assign.php")
		lookup := &fakeLookup{methods: map[string]Type{
			"app\\a::m": namedClassType("App\\B"),
			"app\\b::m": namedClassType("App\\D"),
		}}
		r := c14NewResolver(doc, lookup)
		r.env["$c"] = namedClassType("App\\A")
		assignments := []*treesitter.Node{}
		c14FindNodesOfKind(doc.Tree.RootNode(), "assignment_expression", &assignments)
		if len(assignments) != 1 {
			t.Fatalf("assignments = %d, want 1", len(assignments))
		}
		right := childByFieldID(assignments[0], fieldIDRight)
		if right == nil {
			t.Fatal("assignment right missing")
		}
		if before := r.exprType(right); before.String() != "App\\B" {
			t.Fatalf("exprType before walk = %q, want App\\B", before.String())
		}
		r.walk(assignments[0])
		if got := r.env["$c"].String(); got != "App\\B" {
			t.Fatalf("env after assignment = %q, want App\\B", got)
		}
		if after := r.exprType(right); after.String() != "App\\D" {
			t.Fatalf("exprType after assignment env change = %q, want App\\D", after.String())
		}
		if repeat := r.exprType(right); repeat.String() != "App\\D" {
			t.Fatalf("exprType repeat = %q, want App\\D", repeat.String())
		}
	})

	assertMergeRecomputes := func(t *testing.T, src, markerMember string, wantFirst, wantAfter string) {
		t.Helper()
		doc := c14Parse(t, "<?php\nnamespace App;\n"+src+"\n", "cycle14_memo_merge.php")
		lookup := &fakeLookup{methods: map[string]Type{
			"app\\a::m": namedClassType("App\\C"),
			"app\\b::m": namedClassType("App\\D"),
		}}
		r := c14NewResolver(doc, lookup)
		r.env["$x"] = namedClassType("App\\A")
		var target *treesitter.Node
		var calls []*treesitter.Node
		c14FindNodesOfKind(doc.Tree.RootNode(), "member_call_expression", &calls)
		for _, call := range calls {
			name := childByFieldID(call, fieldIDName)
			if name != nil && c14NodeText(doc, name) == markerMember {
				target = call
				break
			}
		}
		if target == nil {
			t.Fatalf("marker member call %q not found in %q", markerMember, src)
		}
		if before := r.exprType(target); before.String() != wantFirst {
			t.Fatalf("exprType(%q) before walk = %q, want %q", src, before.String(), wantFirst)
		}
		var stmt *treesitter.Node
		root := doc.Tree.RootNode()
		for i := uint(0); i < root.NamedChildCount(); i++ {
			ch := root.NamedChild(i)
			if ch == nil || ch.Kind() == "php_tag" {
				continue
			}
			if ch.StartByte() <= target.StartByte() && ch.EndByte() >= target.EndByte() {
				// Prefer the outermost statement node containing the marker.
				if ch.Kind() != "expression_statement" || stmt == nil {
					stmt = ch
				}
			}
		}
		if stmt == nil {
			t.Fatalf("statement containing marker not found in %q", src)
		}
		// Walk the exact statement node that owns the marker.
		for i := uint(0); i < root.NamedChildCount(); i++ {
			ch := root.NamedChild(i)
			if ch != nil && ch.StartByte() <= target.StartByte() && ch.EndByte() >= target.EndByte() {
				if ch.Kind() == "if_statement" || ch.Kind() == "while_statement" || ch.Kind() == "switch_statement" || ch.Kind() == "try_statement" || ch.Kind() == "foreach_statement" || ch.Kind() == "for_statement" || ch.Kind() == "do_statement" {
					stmt = ch
					break
				}
			}
		}
		r.walk(stmt)
		if after := r.exprType(target); after.String() != wantAfter {
			t.Fatalf("exprType(%q) after walk = %q, want %q", src, after.String(), wantAfter)
		}
		if repeat := r.exprType(target); repeat.String() != wantAfter {
			t.Fatalf("exprType(%q) repeat = %q, want %q", src, repeat.String(), wantAfter)
		}
	}

	t.Run("if branch merge", func(t *testing.T) {
		assertMergeRecomputes(t, "if ($x->m()) { $x = new B(); }", "m", "App\\C", "App\\C|App\\D")
	})
	t.Run("while loop merge", func(t *testing.T) {
		assertMergeRecomputes(t, "while ($x->m()) { $x = new B(); }", "m", "App\\C", "App\\C|App\\D")
	})
	t.Run("for loop merge", func(t *testing.T) {
		assertMergeRecomputes(t, "for ($i = 0; $x->m(); $x = new B()) { }", "m", "App\\C", "App\\C|App\\D")
	})
	t.Run("foreach collection merge", func(t *testing.T) {
		assertMergeRecomputes(t, "foreach ($x->m() as $v) { $x = new B(); }", "m", "App\\C", "App\\C|App\\D")
	})
	t.Run("switch merge", func(t *testing.T) {
		assertMergeRecomputes(t, "switch ($x->m()) { case 1: $x = new B(); break; }", "m", "App\\C", "App\\C|App\\D")
	})
	t.Run("try catch merge", func(t *testing.T) {
		assertMergeRecomputes(t, "try { $x = new B(); } catch (Err $e) { $x->m(); }", "m", "App\\C", "App\\C|App\\D")
	})

	t.Run("closure environment restore", func(t *testing.T) {
		src := `<?php
namespace App;
$x = new A();
$f = function () {
    $x = new B();
    $y = $x->m();
};
`
		doc := c14Parse(t, src, "cycle14_memo_closure.php")
		lookup := &fakeLookup{methods: map[string]Type{
			"app\\a::m": namedClassType("App\\C"),
			"app\\b::m": namedClassType("App\\D"),
		}}
		r := c14NewResolver(doc, lookup)
		r.env["$x"] = namedClassType("App\\A")
		closure := c14FirstNodeOfKind(doc.Tree.RootNode(), "anonymous_function")
		if closure == nil {
			t.Fatal("closure not found")
		}
		marker := c14FindMemberCall(doc, "m")
		if marker == nil {
			t.Fatal("closure marker call not found")
		}
		r.walk(closure)
		if got := r.env["$x"].String(); got != "App\\A" {
			t.Fatalf("outer env $x after closure walk = %q, want App\\A", got)
		}
		if _, leaked := r.env["$y"]; leaked {
			t.Fatalf("closure local $y leaked into outer env: %#v", r.env)
		}
		// The marker was evaluated with B inside the closure; after restoring
		// the outer environment the same node must reflect A.
		if got := r.exprType(marker); got.String() != "App\\C" {
			t.Fatalf("closure marker after env restore = %q, want App\\C", got.String())
		}
	})

	t.Run("anonymous class scope restore", func(t *testing.T) {
		src := `<?php
namespace App;
$anon = new class {
    public function inner(): void {
        $y = self::m();
    }
};
`
		doc := c14Parse(t, src, "cycle14_memo_anon_class.php")
		lookup := &fakeLookup{methods: map[string]Type{
			"app\\outer::m": namedClassType("App\\Result"),
		}}
		r := c14NewResolver(doc, lookup)
		r.class = "App\\Outer"
		anon := c14FirstNodeOfKind(doc.Tree.RootNode(), "anonymous_class")
		if anon == nil {
			t.Fatal("anonymous class not found")
		}
		scoped := c14FindScopedCall(doc, "m")
		if scoped == nil {
			t.Fatal("scoped self::m call not found")
		}
		r.walk(anon)
		if r.class != "App\\Outer" {
			t.Fatalf("class after anonymous walk = %q, want App\\Outer", r.class)
		}
		// Inside the anonymous body self::m resolves with no class scope; after
		// restoring the outer class context the same node must re-resolve.
		if got := r.exprType(scoped); got.String() != "App\\Result" {
			t.Fatalf("scoped call after class restore = %q, want App\\Result", got.String())
		}
	})
}

const c14EnvPreamble = `<?php
namespace App;

class A {
    public function uniqueA(): void {}
    public function getB(): B {}
    public function m(): R1 {}
    public static function fromClassString(): void {}
}

class B {
    public function uniqueB(): void {}
    public function m(): R2 {}
}

class C {
    public function uniqueC(): void {}
}

class R1 { public function uniqueR1(): void {} }
class R2 { public function uniqueR2(): void {} }

class CustomError {
    public function uniqueCustom(): void {}
}
class OtherError {
    public function uniqueOther(): void {}
}

class Holder {
    /** @return array<int, A> */
    public function items() {}
}

/** @template T */
class Generic {
    /** @param T $value */
    public function __construct($value) {}
    /** @return T */
    public function get() {}
}
`

func TestCycle14ResolverEnvironmentMatrix(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		resolved []string
		bare     []string
	}{
		{
			name: "if else branch starts from entry env",
			body: `function f(bool $c) {
    $x = new A();
    if ($c) {
        $x = new B();
    } else {
        $x->uniqueB();
    }
    $x->uniqueA();
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB"},
			bare:     []string{"uniqueB"},
		},
		{
			name: "elseif branches and conditions see entry env",
			body: `function f(bool $c, bool $d) {
    $x = new A();
    if ($c) {
        $x = new B();
    } elseif ($d) {
        $x->uniqueB();
    } elseif ($x->uniqueB()) {
        $x->uniqueA();
    }
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB"},
			bare:     []string{"uniqueB", "uniqueB"},
		},
		{
			name: "do while evaluates body before condition",
			body: `function f() {
    $x = new A();
    do {
        $x = new B();
    } while ($x->uniqueB());
    $x->uniqueA();
}`,
			resolved: []string{"App\\B::uniqueB", "App\\A::uniqueA"},
		},
		{
			name: "while condition sees entry env and body sees entry assignment",
			body: `function f() {
    $x = new A();
    while ($x->uniqueB()) {
        $x->uniqueA();
        $x = new B();
    }
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB"},
			bare:     []string{"uniqueB"},
		},
		{
			name: "for init cond body update order",
			body: `function f() {
    $x = new A();
    for ($i = 0; $x->uniqueA(); $x->uniqueB()) {
        $x = new B();
    }
    $x->uniqueA();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB", "App\\A::uniqueA"},
		},
		{
			name: "for alternative syntax walks every body statement",
			body: `function f() {
    $x = new A();
    $y = new A();
    for ($i = 0; $i < 1; $i++):
        $x = new B();
        $x->uniqueB();
        $y = new B();
        $y->uniqueB();
    endfor;
}`,
			resolved: []string{"App\\B::uniqueB", "App\\B::uniqueB"},
		},
		{
			name: "foreach key value element inference",
			body: `function f(Holder $holder) {
    foreach ($holder->items() as $key => $item) {
        $item->uniqueA();
    }
}`,
			resolved: []string{"App\\Holder::items", "App\\A::uniqueA"},
		},
		{
			name: "foreach body and post loop merge",
			body: `function f($items) {
    $x = new A();
    foreach ($items as $v) {
        $x->uniqueA();
        $x = new B();
    }
    $x->uniqueA();
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\A::uniqueA", "App\\B::uniqueB"},
		},
		{
			name: "switch cases start from entry env",
			body: `function f($v) {
    $x = new A();
    switch ($x->uniqueB()) {
        case 1:
            $x = new B();
            break;
        case 2:
            $x->uniqueB();
            break;
        default:
            $x->uniqueA();
    }
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB"},
			bare:     []string{"uniqueB", "uniqueB"},
		},
		{
			name: "match arms start from entry env",
			body: `function f($v) {
    $x = new A();
    $m = match ($v) {
        1 => ($x = new B())->uniqueB(),
        default => $x->uniqueB(),
    };
}`,
			resolved: []string{"App\\B::uniqueB"},
			bare:     []string{"uniqueB"},
		},
		{
			name: "try catch finally blocks start from entry env",
			body: `function f() {
    $x = new A();
    try {
        $x->uniqueA();
        $x = new B();
    } catch (\Exception $e) {
        $x->uniqueB();
    } finally {
        $x->uniqueB();
    }
    $x->uniqueA();
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\A::uniqueA", "App\\B::uniqueB"},
			bare:     []string{"uniqueB", "uniqueB"},
		},
		{
			name: "catch variable clears previous binding",
			body: `function f(CustomError $e) {
    try {
        $e->uniqueCustom();
    } catch (OtherError $e) {
        $e->uniqueOther();
    }
    $e->uniqueCustom();
}`,
			resolved: []string{"App\\CustomError::uniqueCustom", "App\\CustomError::uniqueCustom"},
			bare:     []string{"uniqueOther"},
		},
		{
			name: "closure use captures outer value and isolates body",
			body: `function f() {
    $x = new A();
    $cl = function () use ($x) {
        $x->uniqueA();
        $x = new B();
        $x->uniqueB();
    };
    $x = new C();
    $x->uniqueC();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB", "App\\C::uniqueC"},
		},
		{
			name: "closure without use cannot see outer local",
			body: `function f() {
    $x = new A();
    $cl = function () {
        $x->uniqueA();
    };
}`,
			bare: []string{"uniqueA"},
		},
		{
			name: "arrow captures outer and parameter shadows",
			body: `function f() {
    $x = new A();
    $arrow = fn() => $x->uniqueA();
    $shadow = fn($x) => $x->uniqueA();
    $typed = fn(A $x) => $x->uniqueA();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\A::uniqueA"},
			bare:     []string{"uniqueA"},
		},
		{
			name: "augmented assignment unions old and new types",
			body: `function f() {
    $x = new A();
    $y = new B();
    $x .= $y;
    $x->uniqueA();
    $x->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB"},
		},
		{
			name: "nested assignment and reassignment kills",
			body: `function f() {
    $a = $b = new A();
    $a->uniqueA();
    $b->uniqueA();
    $b = new C();
    $b->uniqueA();
    $b->uniqueC();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\A::uniqueA", "App\\C::uniqueC"},
			bare:     []string{"uniqueA"},
		},
		{
			name: "conditional and match result unions",
			body: `function f(bool $c, $v) {
    $x = $c ? new A() : new B();
    $x->uniqueA();
    $x->uniqueB();
    $m = match ($v) { 1 => new A(), default => new B() };
    $m->uniqueA();
    $m->uniqueB();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\B::uniqueB", "App\\A::uniqueA", "App\\B::uniqueB"},
		},
		{
			name: "class constant class-string receiver",
			body: `function f() {
    $c = A::class;
    $c::fromClassString();
}`,
			resolved: []string{"App\\A::fromClassString"},
		},
		{
			name: "clone and parenthesized receiver",
			body: `function f() {
    $x = new A();
    $y = clone $x;
    (new A())->uniqueA();
    $y->uniqueA();
}`,
			resolved: []string{"App\\A::uniqueA", "App\\A::uniqueA"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, _ := c14ResolveDoc(t, c14EnvPreamble+"\n"+tc.body+"\n", nil)
			resolvedNames, bareNames := c14ClassifyUsages(resolved)
			if !reflect.DeepEqual(resolvedNames, tc.resolved) {
				t.Errorf("resolved usages = %v, want %v (bare=%v)", resolvedNames, tc.resolved, bareNames)
			}
			if !reflect.DeepEqual(bareNames, tc.bare) {
				t.Errorf("bare usages = %v, want %v (resolved=%v)", bareNames, tc.bare, resolvedNames)
			}
		})
	}

	t.Run("repeated evaluation after sibling assignment during walk", func(t *testing.T) {
		src := c14EnvPreamble + `
function f() {
    $c = new A();
    $g = new Generic($c->m(), $c = new C());
    $g->get()->uniqueC();
    $second = new Generic($c->m(), $c = new A());
    $second->get()->uniqueA();
}
`
		resolved, _ := c14ResolveDoc(t, src, nil)
		resolvedNames, bareNames := c14ClassifyUsages(resolved)
		// The first argument c->m() is resolved while walking with the entry
		// env ($c = new A()), so it yields App\A::m. The sibling assignment
		// ($c = new C()) updates the walk env for later statements, so the
		// second new Generic(...) sees $c = C: C has no m(), which stays bare
		// and must not become a false App\C::m binding. Class-template T is not
		// inferred from constructor arguments here, so get() returns an
		// unresolved type and neither uniqueC() nor uniqueA() binds
		// (no false bindings/ranges on repeated receiver evaluation).
		wantResolved := []string{"App\\A::m", "App\\Generic::get", "App\\Generic::get"}
		if !reflect.DeepEqual(resolvedNames, wantResolved) {
			t.Errorf("resolved usages = %v, want %v (bare=%v)", resolvedNames, wantResolved, bareNames)
		}
		wantBare := []string{"uniqueC", "m", "uniqueA"}
		if !reflect.DeepEqual(bareNames, wantBare) {
			t.Errorf("bare usages = %v, want %v (resolved=%v)", bareNames, wantBare, resolvedNames)
		}
		for _, forbidden := range []string{"App\\C::m", "App\\C::uniqueC", "App\\A::uniqueA"} {
			if containsString(resolvedNames, forbidden) {
				t.Errorf("unexpected resolved usage %q; resolved=%v bare=%v", forbidden, resolvedNames, bareNames)
			}
		}
	})
}

const c14ExtractionFixture = `<?php
namespace App\Sub;

use Vendor\Base;
use Vendor\Contracts\{Iface as IAlias, Other};
use function Vendor\helper;

/** @template T of Base */
#[MarkerAttr]
final class Box extends Base implements IAlias {
    use SomeTrait {
        SomeTrait::run insteadof OtherTrait;
    }

    /** @var array<int, T> */
    public array $items;

    /** @var array<int, T> */
    public array $items2;

    /**
     * @template C
     * @param T $value
     * @param C $other
     */
    public function __construct(private $value, /** @var T */ private $promoted) {}

    /** @return T|null */
    public function get(string $key) {
        $x = new Box($this->value);
        $x->get("k");
        IAlias::CONST_X;
        self::internal();
        return helper($key);
    }

    public static function internal(): void {}
}

/** @template U */
function wrap(U $input) {
    $local = fn(U $v) => helper($v);
    return $input;
}

/** @template V */
class Holder {
    /** @var V */
    public $prop;
}

/** @template T of Base */
class Child extends GenericParent {
    /** @param class-string<T> $cls */
    public function make(string $cls): void {}
}

/** @template T */
class Alpha {
    /** @var T */
    public $held;

    /** @return self */
    public function cloneMe() {}

    /** @return T */
    public function templateReturn() {}
}

class Beta {
    /** @return self */
    public function cloneMe() {}

    /** @return T */
    public function templateReturn() {}
}

enum Suit: string {
    case Hearts = 'H';
    public function color(): string { return 'red'; }
}

$anon = new class extends Base {
    public function anonMethod(): void {}
};
`

// c14FindSymbols returns every symbol matching kind and name in extraction order.
func c14FindSymbols(symbols []Symbol, kind SymbolKind, name string) []Symbol {
	var out []Symbol
	for _, s := range symbols {
		if s.Kind == kind && s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func c14TemplateDigest(params TemplateParams) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		parts = append(parts, p.Name+"="+p.Bound.String())
	}
	return strings.Join(parts, ",")
}

func c14DeclarationShortName(name string) string {
	if idx := strings.LastIndex(name, "::"); idx >= 0 {
		return name[idx+2:]
	}
	if idx := strings.LastIndex(name, "\\"); idx >= 0 {
		return name[idx+1:]
	}
	return name
}

func TestCycle14ExtractionMetadataRangesAndNamespaceIsolation(t *testing.T) {
	doc := c14Parse(t, c14ExtractionFixture, "cycle14_extraction.php")
	contentCopy := append([]byte(nil), doc.Content...)
	symbols := c14Extract(t, doc)

	if !reflect.DeepEqual(doc.Content, contentCopy) {
		t.Fatalf("extraction mutated document content")
	}
	if !doc.HasPass2SensitiveUsage() {
		t.Fatalf("fixture has member calls and function calls but HasPass2SensitiveUsage() = false")
	}

	// Every symbol range must be in bounds, point offsets must agree with the
	// byte offsets, and declaration ranges must slice the declared name.
	for _, s := range symbols {
		if s.FilePath != "cycle14_extraction.php" {
			t.Errorf("symbol %s %q FilePath = %q", s.Kind, s.Name, s.FilePath)
		}
		if s.Range.EndByte < s.Range.StartByte || int(s.Range.EndByte) > len(doc.Content) {
			t.Errorf("symbol %s %q range %d:%d out of bounds (len=%d)", s.Kind, s.Name, s.Range.StartByte, s.Range.EndByte, len(doc.Content))
			continue
		}
		if s.Range.StartPoint.Row < 0 || s.Range.StartPoint.Column < 0 || s.Range.EndPoint.Row < 0 || s.Range.EndPoint.Column < 0 {
			t.Errorf("symbol %s %q negative point %+v:%+v", s.Kind, s.Name, s.Range.StartPoint, s.Range.EndPoint)
		}
		if row, col := pointAtByteOffset(doc.Content, int(s.Range.StartByte)); row != s.Range.StartPoint.Row || col != s.Range.StartPoint.Column {
			t.Errorf("symbol %s %q start point %+v != pointAtByteOffset %d:%d", s.Kind, s.Name, s.Range.StartPoint, row, col)
		}
		if row, col := pointAtByteOffset(doc.Content, int(s.Range.EndByte)); row != s.Range.EndPoint.Row || col != s.Range.EndPoint.Column {
			t.Errorf("symbol %s %q end point %+v != pointAtByteOffset %d:%d", s.Kind, s.Name, s.Range.EndPoint, row, col)
		}
		text := string(doc.Content[s.Range.StartByte:s.Range.EndByte])
		switch s.Kind {
		case SymbolKindClass, SymbolKindMethod, SymbolKindFunction, SymbolKindProperty, SymbolKindEnum:
			if want := c14DeclarationShortName(s.Name); text != want {
				t.Errorf("declaration %s %q range text = %q, want %q", s.Kind, s.Name, text, want)
			}
		}
	}

	box := c14FindSymbols(symbols, SymbolKindClass, "App\\Sub\\Box")
	if len(box) != 1 {
		t.Fatalf("class Box symbols = %d, want 1", len(box))
	}
	if got := box[0].ParentName; got != "Vendor\\Base" {
		t.Errorf("Box parent = %q, want Vendor\\Base", got)
	}
	if want := []string{"Vendor\\Contracts\\Iface"}; !reflect.DeepEqual(box[0].Interfaces, want) {
		t.Errorf("Box interfaces = %v, want %v", box[0].Interfaces, want)
	}
	if got := c14TemplateDigest(box[0].TemplateParams); got != "T=Base" {
		t.Errorf("Box template params = %q, want T=Base", got)
	}
	if got := string(doc.Content[box[0].Range.StartByte:box[0].Range.EndByte]); got != "Box" {
		t.Errorf("Box range text = %q, want Box", got)
	}

	// Identical PHPDoc comments (`@var array<int, T>`) on two properties must
	// both resolve through the enclosing class template map.
	for _, name := range []string{"App\\Sub\\Box::$items", "App\\Sub\\Box::$items2"} {
		prop := c14FindSymbols(symbols, SymbolKindProperty, name)
		if len(prop) != 1 {
			t.Fatalf("property %q symbols = %d, want 1", name, len(prop))
		}
		if got := prop[0].DeclaredType.String(); got != "array<int,T>" {
			t.Errorf("%s declared type = %q, want array<int,T>", name, got)
		}
		if prop[0].ParentName != "App\\Sub\\Box" {
			t.Errorf("%s parent = %q, want App\\Sub\\Box", name, prop[0].ParentName)
		}
	}

	ctor := c14FindSymbols(symbols, SymbolKindMethod, "App\\Sub\\Box::__construct")
	if len(ctor) != 1 {
		t.Fatalf("constructor symbols = %d, want 1", len(ctor))
	}
	if got := ctor[0].ReturnType.String(); got != "App\\Sub\\Box" {
		t.Errorf("constructor return type = %q, want App\\Sub\\Box", got)
	}
	if got := ctor[0].ParamTypes; got != "$value=T;$promoted=" {
		t.Errorf("constructor param types = %q, want $value=T;$promoted=", got)
	}
	if got := c14TemplateDigest(ctor[0].TemplateParams); got != "C=" {
		t.Errorf("constructor template params = %q, want C=", got)
	}
	for _, name := range []string{"App\\Sub\\Box::$value", "App\\Sub\\Box::$promoted"} {
		prop := c14FindSymbols(symbols, SymbolKindProperty, name)
		if len(prop) != 1 {
			t.Fatalf("promoted property %q symbols = %d, want 1", name, len(prop))
		}
		if got := prop[0].DeclaredType.String(); got != "T" {
			t.Errorf("%s declared type = %q, want T", name, got)
		}
	}

	get := c14FindSymbols(symbols, SymbolKindMethod, "App\\Sub\\Box::get")
	if len(get) != 1 {
		t.Fatalf("get symbols = %d, want 1", len(get))
	}
	if got := get[0].ReturnType.String(); got != "T" {
		t.Errorf("get return type = %q, want T", got)
	}
	if got := get[0].ParamTypes; got != "$key=string" {
		t.Errorf("get param types = %q, want $key=string", got)
	}

	// Identical `@return self` / `@return T` comments in different scopes must
	// render per-scope values (comment metadata cache keyed by declaration).
	for _, tc := range []struct {
		class, method, wantReturn string
	}{
		{"App\\Sub\\Alpha", "App\\Sub\\Alpha::cloneMe", "App\\Sub\\Alpha"},
		{"App\\Sub\\Beta", "App\\Sub\\Beta::cloneMe", "App\\Sub\\Beta"},
		{"App\\Sub\\Alpha", "App\\Sub\\Alpha::templateReturn", "T"},
		{"App\\Sub\\Beta", "App\\Sub\\Beta::templateReturn", "App\\Sub\\T"},
	} {
		got := c14FindSymbols(symbols, SymbolKindMethod, tc.method)
		if len(got) != 1 {
			t.Fatalf("method %q symbols = %d, want 1", tc.method, len(got))
		}
		if got[0].ReturnType.String() != tc.wantReturn {
			t.Errorf("%s (%s) return type = %q, want %q", tc.method, tc.class, got[0].ReturnType.String(), tc.wantReturn)
		}
		if got[0].ParentName != tc.class {
			t.Errorf("%s parent = %q, want %q", tc.method, got[0].ParentName, tc.class)
		}
	}

	wrap := c14FindSymbols(symbols, SymbolKindFunction, "App\\Sub\\wrap")
	if len(wrap) != 1 {
		t.Fatalf("wrap symbols = %d, want 1", len(wrap))
	}
	if got := wrap[0].ParamTypes; got != "$input=App\\Sub\\U" {
		t.Errorf("wrap param types = %q, want $input=App\\Sub\\U", got)
	}
	if got := c14TemplateDigest(wrap[0].TemplateParams); got != "U=" {
		t.Errorf("wrap template params = %q, want U=", got)
	}
	if wrap[0].ParentName != "" {
		t.Errorf("wrap parent = %q, want empty", wrap[0].ParentName)
	}

	holderProp := c14FindSymbols(symbols, SymbolKindProperty, "App\\Sub\\Holder::$prop")
	if len(holderProp) != 1 || holderProp[0].DeclaredType.String() != "V" {
		t.Errorf("Holder::$prop = %+v, want declared type V", holderProp)
	}

	child := c14FindSymbols(symbols, SymbolKindClass, "App\\Sub\\Child")
	if len(child) != 1 {
		t.Fatalf("Child symbols = %d, want 1", len(child))
	}
	if child[0].ParentName != "App\\Sub\\GenericParent" {
		t.Errorf("Child parent = %q, want App\\Sub\\GenericParent", child[0].ParentName)
	}
	if got := c14TemplateDigest(child[0].TemplateParams); got != "T=Base" {
		t.Errorf("Child template params = %q, want T=Base", got)
	}
	makeMethod := c14FindSymbols(symbols, SymbolKindMethod, "App\\Sub\\Child::make")
	if len(makeMethod) != 1 {
		t.Fatalf("make symbols = %d, want 1", len(makeMethod))
	}
	if got := makeMethod[0].ParamTypes; got != "$cls=class-string<T>" {
		t.Errorf("make param types = %q, want $cls=class-string<T>", got)
	}

	enumSuit := c14FindSymbols(symbols, SymbolKindEnum, "App\\Sub\\Suit")
	if len(enumSuit) != 1 {
		t.Fatalf("enum Suit symbols = %d, want 1", len(enumSuit))
	}
	enumColor := c14FindSymbols(symbols, SymbolKindMethod, "App\\Sub\\Suit::color")
	if len(enumColor) != 1 || enumColor[0].ReturnType.String() != "string" {
		t.Errorf("Suit::color = %+v, want return type string", enumColor)
	}

	// Trait use and adaptation aliases.
	traitUses := c14FindSymbols(symbols, SymbolKindTraitUse, "App\\Sub\\Box")
	if len(traitUses) != 1 || traitUses[0].ParentName != "App\\Sub\\SomeTrait" {
		t.Errorf("trait use symbols = %+v, want one App\\Sub\\Box parent App\\Sub\\SomeTrait", traitUses)
	}
	traitAliases := c14FindSymbols(symbols, SymbolKindTraitAlias, "App\\Sub\\Box")
	var aliasParents []string
	for _, a := range traitAliases {
		aliasParents = append(aliasParents, a.ParentName)
	}
	sort.Strings(aliasParents)
	if want := []string{"App\\Sub\\OtherTrait", "App\\Sub\\SomeTrait"}; !reflect.DeepEqual(aliasParents, want) {
		t.Errorf("trait alias parents = %v, want %v", aliasParents, want)
	}

	// Usage parent/pass2-sensitive rows: resolution-relevant usages must carry
	// exact ranges whose text matches the source token.
	for _, tc := range []struct {
		name     string
		wantText string
	}{
		{"App\\Sub\\Box", "Box"},
		{"App\\Sub\\Box::internal", "internal"},
		{"Vendor\\Contracts\\Iface::CONST_X", "CONST_X"},
		{"Vendor\\helper", "helper"},
		{"get", "get"},
	} {
		usages := c14FindSymbols(symbols, SymbolKindUsage, tc.name)
		if len(usages) == 0 {
			t.Errorf("missing usage %q", tc.name)
			continue
		}
		found := false
		for _, u := range usages {
			if got := string(doc.Content[u.Range.StartByte:u.Range.EndByte]); got == tc.wantText {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("usage %q range text never equals %q", tc.name, tc.wantText)
		}
	}

	t.Run("usage parent pass2 flag direct", func(t *testing.T) {
		if usageParentNeedsPass2(nil) {
			t.Error("usageParentNeedsPass2(nil) = true, want false")
		}
		const src = `<?php
namespace App;
#[Attr]
class C {
    public function m() {
        fncall();
        $o->mcall();
        $p = $o->prop;
        C::scall();
        $q = C::$sprop;
        $r = C::KONST;
        $n = new C();
        $s = $o instanceof C;
        try { } catch (C $e) { }
    }
}
`
		doc := c14Parse(t, src, "cycle14_pass2_direct.php")
		check := func(kind string, child func(*treesitter.Node) *treesitter.Node, want bool) {
			t.Helper()
			n := c14FirstNodeOfKind(doc.Tree.RootNode(), kind)
			if n == nil {
				t.Fatalf("node kind %q not found", kind)
			}
			var target *treesitter.Node
			if child != nil {
				target = child(n)
			} else {
				target = n
			}
			if target == nil {
				t.Fatalf("node kind %q child not found", kind)
			}
			// usageParentNeedsPass2 takes the syntax parent of the usage name;
			// a nil child selector means the construct node itself is the parent.
			parent := target
			if child != nil {
				parent = target.Parent()
			}
			if got := usageParentNeedsPass2(parent); got != want {
				t.Errorf("usageParentNeedsPass2(parent of %s usage) = %v, want %v", kind, got, want)
			}
		}
		check("function_call_expression", func(n *treesitter.Node) *treesitter.Node { return childByFieldID(n, fieldIDFunction) }, true)
		check("member_call_expression", func(n *treesitter.Node) *treesitter.Node { return childByFieldID(n, fieldIDName) }, true)
		check("member_access_expression", func(n *treesitter.Node) *treesitter.Node { return childByFieldID(n, fieldIDName) }, true)
		check("scoped_call_expression", func(n *treesitter.Node) *treesitter.Node { return childByFieldID(n, fieldIDName) }, true)
		check("scoped_property_access_expression", func(n *treesitter.Node) *treesitter.Node { return childByFieldID(n, fieldIDName) }, true)
		check("class_constant_access_expression", nil, false)
		check("object_creation_expression", nil, false)
		check("attribute", nil, false)
		check("named_type", nil, false)
		check("binary_expression", nil, false)
	})

	t.Run("pass2 flag per construct", func(t *testing.T) {
		cases := []struct {
			name string
			src  string
			want bool
		}{
			{"new_only", "<?php namespace A; class C {} $x = new C();", false},
			{"typehint_only", "<?php namespace A; function f(C $c): void {}", false},
			{"func_call", "<?php namespace A; f();", true},
			{"member_access", "<?php namespace A; $x = $y->prop;", true},
			{"member_call", "<?php namespace A; $y->m();", true},
			{"scoped_call", "<?php namespace A; C::m();", true},
			{"scoped_prop", "<?php namespace A; C::$p;", true},
			{"const_access", "<?php namespace A; C::K;", false},
			{"instanceof", "<?php namespace A; $x instanceof C;", false},
			{"catch_type", "<?php namespace A; try {} catch (C $e) {}", false},
			{"attr", "<?php namespace A; #[Attr] class C {}", false},
			{"return_type", "<?php namespace A; function f(): C {}", false},
		}
		for _, tc := range cases {
			doc := c14Parse(t, tc.src, "cycle14_pass2_"+tc.name+".php")
			if _, err := ExtractSymbols(doc); err != nil {
				t.Fatalf("ExtractSymbols(%s): %v", tc.name, err)
			}
			if got := doc.HasPass2SensitiveUsage(); got != tc.want {
				t.Errorf("HasPass2SensitiveUsage(%s) = %v, want %v", tc.name, got, tc.want)
			}
			// Repeat extraction must not flip or accumulate the flag.
			if _, err := ExtractSymbols(doc); err != nil {
				t.Fatalf("repeat ExtractSymbols(%s): %v", tc.name, err)
			}
			if got := doc.HasPass2SensitiveUsage(); got != tc.want {
				t.Errorf("repeat HasPass2SensitiveUsage(%s) = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("repeat extraction and namespace isolation", func(t *testing.T) {
		const srcA = `<?php
namespace Alpha;
use Beta\Gamma as G;
use function Beta\fnG;
class One {
    public function f(G $g): void {
        $x = new G();
        G::staticCall();
        fnG();
        $y = $g->prop;
    }
}
`
		const srcB = `<?php
namespace Brava;
class One {
    public function f(Other $g): void {
        $x = new Other();
        $y = $g->prop;
    }
}
`
		baselineA := c14SymbolDigest(c14Extract(t, c14Parse(t, srcA, "cycle14_ns_a.php")))
		baselineB := c14SymbolDigest(c14Extract(t, c14Parse(t, srcB, "cycle14_ns_b.php")))
		if len(baselineA) == 0 || len(baselineB) == 0 {
			t.Fatalf("empty baselines: A=%d B=%d", len(baselineA), len(baselineB))
		}

		// Alternate extraction order on fresh documents; per-document results
		// must not leak namespace or alias state across documents.
		for round := 0; round < 2; round++ {
			docA := c14Parse(t, srcA, "cycle14_ns_a.php")
			docB := c14Parse(t, srcB, "cycle14_ns_b.php")
			if CachedNamespaceInfo(docA) != nil || CachedNamespaceInfo(docB) != nil {
				t.Fatalf("round %d: fresh document has cached namespace info before extraction", round)
			}
			firstA := c14Extract(t, docA)
			firstB := c14Extract(t, docB)
			if got := c14SymbolDigest(firstA); !reflect.DeepEqual(got, baselineA) {
				t.Errorf("round %d docA digest diverged after interleaved extraction", round)
			}
			if got := c14SymbolDigest(firstB); !reflect.DeepEqual(got, baselineB) {
				t.Errorf("round %d docB digest diverged after interleaved extraction", round)
			}
			if got := c14Extract(t, docA); !reflect.DeepEqual(c14SymbolDigest(got), baselineA) {
				t.Errorf("round %d docA repeat extraction diverged", round)
			}
			if got := c14Extract(t, docB); !reflect.DeepEqual(c14SymbolDigest(got), baselineB) {
				t.Errorf("round %d docB repeat extraction diverged", round)
			}
			infoA := CachedNamespaceInfo(docA)
			infoB := CachedNamespaceInfo(docB)
			if infoA == nil || infoB == nil {
				t.Fatalf("round %d: namespace info not cached after extraction", round)
			}
			if infoA == infoB {
				t.Errorf("round %d: distinct documents share one namespace info pointer", round)
			}
			if infoA != CachedNamespaceInfo(docA) {
				t.Errorf("round %d: CachedNamespaceInfo(docA) pointer changed", round)
			}
			if infoA.Namespace != "Alpha" || infoB.Namespace != "Brava" {
				t.Errorf("round %d: namespaces = %q,%q want Alpha,Brava", round, infoA.Namespace, infoB.Namespace)
			}
			if alias, ok := infoA.ClassAliases["G"]; !ok || alias != "Beta\\Gamma" {
				t.Errorf("round %d: docA alias G = %q,%v want Beta\\Gamma", round, alias, ok)
			}
			if _, ok := infoB.ClassAliases["G"]; ok {
				t.Errorf("round %d: docB leaked alias G from docA", round)
			}
			// Alias-aware extraction names must not bleed across documents.
			var namesA, namesB []string
			for _, s := range firstA {
				if s.Kind == SymbolKindUsage {
					namesA = append(namesA, s.Name)
				}
			}
			for _, s := range firstB {
				if s.Kind == SymbolKindUsage {
					namesB = append(namesB, s.Name)
				}
			}
			if !containsString(namesA, "Beta\\Gamma") || containsString(namesB, "Beta\\Gamma") {
				t.Errorf("round %d: alias resolution leaked across docs: A=%v B=%v", round, namesA, namesB)
			}
			if !containsString(namesB, "Brava\\Other") {
				t.Errorf("round %d: docB usages = %v, want Brava\\Other", round, namesB)
			}
			// Repeat resolution on already-extracted docs remains stable.
			resolvedA, _ := c14ResolveDoc(t, srcA, nil)
			if got := c14SymbolDigest(resolvedA); len(got) != len(resolvedA) {
				t.Errorf("round %d: resolved digest length mismatch", round)
			}
		}
	})

	t.Run("parallel extraction is deterministic", func(t *testing.T) {
		baseline := c14SymbolDigest(symbols)
		const workers = 8
		var wg sync.WaitGroup
		var mu sync.Mutex
		var problems []string
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(seed int) {
				defer wg.Done()
				for i := 0; i < 2; i++ {
					src := c14ExtractionFixture
					path := "cycle14_extraction.php"
					if (seed+i)%2 == 1 {
						src = `<?php
namespace Parallel\Other;
/** @template P */
class Other {
    /** @var P */
    public $p;
    /** @return P|null */
    public function get() {}
}
`
						path = "cycle14_parallel_other.php"
					}
					doc, err := Parse(context.Background(), []byte(src), path)
					if err != nil {
						mu.Lock()
						problems = append(problems, fmt.Sprintf("parse seed=%d: %v", seed, err))
						mu.Unlock()
						continue
					}
					syms, err := ExtractSymbols(doc)
					if err != nil {
						mu.Lock()
						problems = append(problems, fmt.Sprintf("extract seed=%d: %v", seed, err))
						mu.Unlock()
						doc.Tree.Close()
						continue
					}
					if path == "cycle14_extraction.php" {
						if got := c14SymbolDigest(syms); !reflect.DeepEqual(got, baseline) {
							mu.Lock()
							problems = append(problems, fmt.Sprintf("seed=%d digest mismatch", seed))
							mu.Unlock()
						}
					}
					doc.Tree.Close()
				}
			}(w)
		}
		wg.Wait()
		for _, p := range problems {
			t.Error(p)
		}
	})
}

func TestCycle14FusedVsSequentialCollectionParity(t *testing.T) {
	const cleanFixture = `<?php
namespace App\Walk;

use Vendor\DepOne;
use Vendor\Group\{DepTwo as D2, DepThree};
use function Vendor\depHelper;

/** @template TVal of DepOne */
class Subject extends DepOne implements D2 {
    /** @var array<int, TVal> */
    public array $held;

    /**
     * @template CtorT
     * @param TVal $seed
     * @param CtorT $second
     */
    public function __construct(private $seed, /** @var DepThree */ private $second, $default = defaultCall()) {}

    /** @return TVal|null */
    public function run($flag, $items, $value) {
        $x = new Subject($this->seed, /** @var DepThree $tmp */ otherCall());
        if (ifCond($x)) /** @var DepOne $d */ {
            branchBody();
            $x = new D2();
        } elseif (elseIfCond()) {
            elseifBody();
        } else {
            elseBody();
        }
        for (forInit(); forCond(); forUpdate()) {
            forBody();
        }
        while (whileCond()) /** @var D2 $w */ {
            whileBody();
            break;
        }
        do {
            doBody();
        } while (doCond());
        foreach (foreachColl() as $k => $v) {
            foreachBody($v);
        }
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
        try {
            tryBody();
        } /** doc */ catch (DepOne|D2 $e) {
            catchBody();
        } /** doc */ finally {
            finallyBody();
        }
        $closure = function () use ($value) {
            closureBody($value);
            return depHelper($value);
        };
        $arrow = fn($v) => arrowBody($v);
        $anon = new class extends DepOne {
            /** @return DepOne */
            public function anonMethod() { return anonCall(); }
        };
        return tailCall();
    }
}

function defaultCall() {}
function otherCall() {}
function ifCond($a) {}
function elseIfCond() {}
function branchBody() {}
function elseifBody() {}
function elseBody() {}
function forInit() {}
function forCond() {}
function forUpdate() {}
function forBody() {}
function whileCond() {}
function whileBody() {}
function doBody() {}
function doCond() {}
function foreachColl() {}
function foreachBody($v) {}
function switchCond() {}
function caseCond() {}
function caseBody() {}
function defaultBody() {}
function matchCond() {}
function armCond() {}
function armBody() {}
function matchDefaultBody() {}
function tryBody() {}
function catchBody() {}
function finallyBody() {}
function closureBody($v) {}
function arrowBody($v) {}
function anonCall() {}
function tailCall() {}
`

	const malformedFixture = `<?php
namespace App\Broken;

use Vendor\Dep;

class Host {
    public function ok(): void {
        validCall();
        $x = new Dep();
        $x->m();
    }
    private
    function recoveredMethod(): void {
        recoveredCall();
        new Dep();
        self::maybe();
    }
    public function broken($a, {
        brokenCall();
        $y = $a->prop;
    }
}

function top($v) {
    if (
        ifCall();
    ) {
        okCall();
    } else {
        elseCall();
    }
    switch ($v) {
        case 1:
            switchCall();
    }
}
`

	cleanFuncs := []string{
		"defaultCall", "otherCall", "ifCond", "elseIfCond", "branchBody",
		"elseifBody", "elseBody", "forInit", "forCond", "forUpdate", "forBody",
		"whileCond", "whileBody", "doBody", "doCond", "foreachColl", "foreachBody",
		"switchCond", "caseCond", "caseBody", "defaultBody", "matchCond",
		"armCond", "armBody", "matchDefaultBody", "tryBody", "catchBody",
		"finallyBody", "closureBody", "arrowBody", "anonCall", "tailCall",
		"depHelper", "validCall", "recoveredCall", "brokenCall", "ifCall",
		"okCall", "elseCall", "switchCall",
	}
	lookupFor := func() *cycle14Lookup {
		l := &cycle14Lookup{fakeLookup: &fakeLookup{
			methods: map[string]Type{
				"app\\walk\\depone::m": namedClassType("App\\Walk\\Subject"),
				"app\\broken\\dep::m":  namedClassType("App\\Broken\\Host"),
			},
			funcs: map[string]Type{},
		}}
		for _, fn := range cleanFuncs {
			l.fakeLookup.funcs[strings.ToLower("App\\Walk\\"+fn)] = namedClassType("App\\Walk\\Result")
			l.fakeLookup.funcs[strings.ToLower("App\\Broken\\"+fn)] = namedClassType("App\\Broken\\Result")
			l.fakeLookup.funcs[strings.ToLower("Vendor\\depHelper")] = namedClassType("App\\Walk\\Result")
		}
		return l
	}

	fixtures := []struct {
		name         string
		src          string
		wantResolved []string
		wantDeps     []string
	}{
		{
			name: "custom_walkers_and_pruned_comments",
			src:  cleanFixture,
			wantResolved: []string{
				"App\\Walk\\defaultCall", // default parameter (skipped subtree)
				"App\\Walk\\otherCall",   // constructor argument
				"App\\Walk\\ifCond", "App\\Walk\\branchBody",
				"App\\Walk\\elseIfCond", "App\\Walk\\elseifBody", "App\\Walk\\elseBody",
				"App\\Walk\\forInit", "App\\Walk\\forCond", "App\\Walk\\forUpdate", "App\\Walk\\forBody",
				"App\\Walk\\whileCond", "App\\Walk\\whileBody",
				"App\\Walk\\doBody", "App\\Walk\\doCond",
				"App\\Walk\\foreachColl", "App\\Walk\\foreachBody",
				"App\\Walk\\switchCond", "App\\Walk\\caseCond", "App\\Walk\\caseBody", "App\\Walk\\defaultBody",
				"App\\Walk\\matchCond", "App\\Walk\\armCond", "App\\Walk\\armBody", "App\\Walk\\matchDefaultBody",
				"App\\Walk\\tryBody", "App\\Walk\\catchBody", "App\\Walk\\finallyBody",
				"App\\Walk\\closureBody", "App\\Walk\\arrowBody",
				"App\\Walk\\anonCall", "App\\Walk\\tailCall",
				"Vendor\\Group\\DepTwo", // new D2()
				"Vendor\\depHelper",
			},
			wantDeps: []string{
				"App\\Walk\\Subject",
				"App\\Walk\\defaultCall",
				"App\\Walk\\tailCall",
				"Vendor\\DepOne",
				"Vendor\\Group\\DepTwo",
				"Vendor\\Group\\DepThree",
				"Vendor\\depHelper",
			},
		},
		{
			name: "malformed_recovered_tree",
			src:  malformedFixture,
			wantResolved: []string{
				"App\\Broken\\validCall",
				"App\\Broken\\recoveredCall",
				"App\\Broken\\Host::maybe",
				"App\\Broken\\brokenCall",
				"App\\Broken\\ifCall",
				"App\\Broken\\okCall",
				"App\\Broken\\elseCall",
				"App\\Broken\\switchCall",
			},
			wantDeps: []string{
				"App\\Broken\\Host",
				"App\\Broken\\validCall",
				"App\\Broken\\recoveredCall",
				"App\\Broken\\brokenCall",
				"App\\Broken\\ifCall",
				"App\\Broken\\switchCall",
				"Vendor\\Dep",
			},
		},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			fusedDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			seqDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			fusedSyms := c14Extract(t, fusedDoc)
			seqSyms := c14Extract(t, seqDoc)
			if !reflect.DeepEqual(c14SymbolDigest(fusedSyms), c14SymbolDigest(seqSyms)) {
				t.Fatalf("extraction is not deterministic across parses")
			}
			if fusedDoc.HasPass2SensitiveUsage() != seqDoc.HasPass2SensitiveUsage() {
				t.Fatalf("pass2 usage flag differs across parses")
			}

			fusedInput := c14CloneSymbols(fusedSyms)
			fusedSnapshot := c14CloneSymbols(fusedSyms)
			seqInput := c14CloneSymbols(seqSyms)
			seqSnapshot := c14CloneSymbols(seqSyms)

			lookupFused := lookupFor()
			lookupSeq := lookupFor()
			fused := ResolveUsageTypesAndFunctionCallUsages(fusedDoc, fusedInput, lookupFused, CachedNamespaceInfo(fusedDoc))
			sequential := ResolveUsageTypesWithNamespaceInfo(seqDoc, seqInput, lookupSeq, CachedNamespaceInfo(seqDoc))
			sequential = ResolveFunctionCallUsages(seqDoc, sequential, lookupSeq, CachedNamespaceInfo(seqDoc))

			if !reflect.DeepEqual(fused, sequential) {
				t.Fatalf("fused resolver result differs from sequential result:\nfused=%v\nseq=%v", c14SymbolDigest(fused), c14SymbolDigest(sequential))
			}
			if !reflect.DeepEqual(fusedInput, fusedSnapshot) {
				t.Errorf("fused resolution mutated its input symbols")
			}
			if !reflect.DeepEqual(seqInput, seqSnapshot) {
				t.Errorf("sequential resolution mutated its input symbols")
			}
			if !reflect.DeepEqual(lookupFused.existsCalls, lookupSeq.existsCalls) {
				t.Errorf("function-call candidate proof order differs:\nfused=%v\nseq=%v", lookupFused.existsCalls, lookupSeq.existsCalls)
			}
			if !reflect.DeepEqual(lookupFused.returnCalls, lookupSeq.returnCalls) {
				t.Errorf("legacy function-call fallback calls differ:\nfused=%v\nseq=%v", lookupFused.returnCalls, lookupSeq.returnCalls)
			}

			var resolvedNames []string
			for _, sym := range fused {
				if sym.Kind == SymbolKindUsage {
					resolvedNames = append(resolvedNames, sym.Name)
				}
			}
			for _, want := range fx.wantResolved {
				if !containsString(resolvedNames, want) {
					t.Errorf("resolved usages missing %q; got=%v", want, resolvedNames)
				}
			}

			// Legacy lookup (no FunctionDeclarationLookup) must follow the same
			// FunctionReturnType fallback path in both fused and sequential form.
			legacyFusedDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			legacySeqDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			legacyFused := ResolveUsageTypesAndFunctionCallUsages(legacyFusedDoc, c14CloneSymbols(c14Extract(t, legacyFusedDoc)), lookupLegacyFor(lookupFor()), nil)
			legacySeq := ResolveUsageTypesWithNamespaceInfo(legacySeqDoc, c14CloneSymbols(c14Extract(t, legacySeqDoc)), lookupLegacyFor(lookupFor()), nil)
			legacySeq = ResolveFunctionCallUsages(legacySeqDoc, legacySeq, lookupLegacyFor(lookupFor()), nil)
			if !reflect.DeepEqual(legacyFused, legacySeq) {
				t.Errorf("legacy fused result differs from legacy sequential result:\nfused=%v\nseq=%v", c14SymbolDigest(legacyFused), c14SymbolDigest(legacySeq))
			}

			// Dependency collection: integrated Pass 1 walk (fused) vs the
			// standalone AST collector must agree exactly.
			standaloneDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			integratedDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			standaloneSyms := c14Extract(t, standaloneDoc)
			integratedSyms := c14Extract(t, integratedDoc)
			standaloneSnapshot := c14CloneSymbols(standaloneSyms)
			integratedSnapshot := c14CloneSymbols(integratedSyms)

			standaloneDeps := CollectTypeDependencies(standaloneDoc, standaloneSyms)
			integratedOut, integratedDeps := ResolveLocalUsageTypesWithDeps(integratedDoc, integratedSyms)
			if !reflect.DeepEqual(standaloneDeps, integratedDeps) {
				t.Errorf("standalone deps = %v, integrated deps = %v", standaloneDeps, integratedDeps)
			}
			if !sort.StringsAreSorted(standaloneDeps) {
				t.Errorf("deps not sorted: %v", standaloneDeps)
			}
			seen := map[string]bool{}
			for _, dep := range standaloneDeps {
				if seen[dep] {
					t.Errorf("duplicate dependency %q in %v", dep, standaloneDeps)
				}
				seen[dep] = true
			}
			if len(standaloneDeps) == 0 {
				t.Errorf("expected non-empty dependency set for fixture")
			}
			for _, want := range fx.wantDeps {
				if !containsString(standaloneDeps, want) {
					t.Errorf("dependencies missing %q; got=%v", want, standaloneDeps)
				}
			}
			if !reflect.DeepEqual(standaloneSyms, standaloneSnapshot) {
				t.Errorf("CollectTypeDependencies mutated its input symbols")
			}
			if !reflect.DeepEqual(integratedSyms, integratedSnapshot) {
				t.Errorf("ResolveLocalUsageTypesWithDeps mutated its input symbols")
			}
			// Integrated pass repeatability and integration of resolved symbols.
			repeatDoc := c14Parse(t, fx.src, "cycle14_fused_"+fx.name+".php")
			_, repeatDeps := ResolveLocalUsageTypesWithDeps(repeatDoc, c14Extract(t, repeatDoc))
			if !reflect.DeepEqual(standaloneDeps, repeatDeps) {
				t.Errorf("integrated deps not repeatable: %v vs %v", standaloneDeps, repeatDeps)
			}
			if len(integratedOut) == 0 {
				t.Errorf("ResolveLocalUsageTypesWithDeps returned no symbols")
			}
			// Standalone dependency scan repeated on the same document is stable.
			if again := CollectTypeDependencies(standaloneDoc, standaloneSyms); !reflect.DeepEqual(standaloneDeps, again) {
				t.Errorf("repeat CollectTypeDependencies diverged: %v vs %v", standaloneDeps, again)
			}
		})
	}
}

// cycle14Lookup records both declaration-proof and legacy proof calls.
type cycle14Lookup struct {
	*fakeLookup
	existsCalls []string
	returnCalls []string
}

var _ TypeLookup = (*cycle14Lookup)(nil)
var _ FunctionDeclarationLookup = (*cycle14Lookup)(nil)
var _ ResolutionLookup = (*cycle14Lookup)(nil)

func (l *cycle14Lookup) FunctionExists(function string) bool {
	l.existsCalls = append(l.existsCalls, function)
	if l.fakeLookup == nil {
		return false
	}
	_, ok := l.fakeLookup.funcs[strings.ToLower(function)]
	return ok
}

func (l *cycle14Lookup) FunctionReturnType(function string) (Type, bool) {
	l.returnCalls = append(l.returnCalls, function)
	if l.fakeLookup == nil {
		return Type{}, false
	}
	return l.fakeLookup.FunctionReturnType(function)
}

// cycle14LegacyLookup deliberately lacks FunctionDeclarationLookup.
type cycle14LegacyLookup struct {
	*fakeLookup
	returnCalls []string
}

var _ TypeLookup = (*cycle14LegacyLookup)(nil)
var _ ResolutionLookup = (*cycle14LegacyLookup)(nil)

func (l *cycle14LegacyLookup) FunctionReturnType(function string) (Type, bool) {
	l.returnCalls = append(l.returnCalls, function)
	if l.fakeLookup == nil {
		return Type{}, false
	}
	return l.fakeLookup.FunctionReturnType(function)
}

func lookupLegacyFor(base *cycle14Lookup) *cycle14LegacyLookup {
	return &cycle14LegacyLookup{fakeLookup: base.fakeLookup}
}

func TestCycle14PerDocumentCachesBoundedAndConcurrent(t *testing.T) {
	const srcA = `<?php
namespace Cache\A;
use Cache\Shared\Helper as H;
class A {
    /** @var array<int, A> */
    public array $items;
    /** @return A */
    public function next() { return new A(); }
    public function useHelper() { return H::run(); }
}
`
	const srcB = `<?php
namespace Cache\B;
class B {
    /** @var array<int, B> */
    public array $items;
    /** @return B */
    public function next() { return new B(); }
    public function consume($x) { return $x->next(); }
}
`
	lookup := &cycle14Lookup{fakeLookup: &fakeLookup{
		methods: map[string]Type{
			"cache\\a\\a::next":          namedClassType("Cache\\A\\A"),
			"cache\\shared\\helper::run": namedClassType("Cache\\A\\A"),
		},
	}}

	baselineDigest := func(src, path string) []string {
		doc := c14Parse(t, src, path)
		return c14SymbolDigest(c14Extract(t, doc))
	}
	wantA := baselineDigest(srcA, "cycle14_cache_a.php")
	wantB := baselineDigest(srcB, "cycle14_cache_b.php")

	t.Run("per-document namespace cache identity", func(t *testing.T) {
		docA := c14Parse(t, srcA, "cycle14_cache_a.php")
		docB := c14Parse(t, srcB, "cycle14_cache_b.php")
		if CachedNamespaceInfo(docA) != nil || CachedNamespaceInfo(docB) != nil {
			t.Fatal("fresh documents must not have cached namespace info")
		}
		c14Extract(t, docA)
		infoA := CachedNamespaceInfo(docA)
		if infoA == nil {
			t.Fatal("docA namespace info not cached after extraction")
		}
		if CachedNamespaceInfo(docA) != infoA {
			t.Error("CachedNamespaceInfo(docA) is not stable")
		}
		if CachedNamespaceInfo(docB) != nil {
			t.Error("extracting docA populated docB namespace cache")
		}
		c14Extract(t, docB)
		infoB := CachedNamespaceInfo(docB)
		if infoB == nil || infoB == infoA {
			t.Fatalf("docB namespace info = %p, docA = %p; want distinct non-nil", infoB, infoA)
		}
		if infoA.Namespace != "Cache\\A" || infoB.Namespace != "Cache\\B" {
			t.Errorf("namespaces = %q,%q", infoA.Namespace, infoB.Namespace)
		}
		if infoB.ClassAliases["H"] != "" {
			t.Errorf("docB inherited alias H = %q from docA", infoB.ClassAliases["H"])
		}
	})

	t.Run("resolver caches are local and interleaved", func(t *testing.T) {
		docA := c14Parse(t, "<?php\nnamespace App;\n$r = $x->m();\n", "cycle14_cache_res_a.php")
		docB := c14Parse(t, "<?php\nnamespace App;\n$r = $x->m();\n", "cycle14_cache_res_b.php")
		var callA, callB *treesitter.Node
		var callsA, callsB []*treesitter.Node
		c14FindNodesOfKind(docA.Tree.RootNode(), "member_call_expression", &callsA)
		c14FindNodesOfKind(docB.Tree.RootNode(), "member_call_expression", &callsB)
		if len(callsA) != 1 || len(callsB) != 1 {
			t.Fatalf("member calls A=%d B=%d, want 1 each", len(callsA), len(callsB))
		}
		callA, callB = callsA[0], callsB[0]
		lookup := &fakeLookup{methods: map[string]Type{
			"app\\a::m": namedClassType("App\\OutA"),
			"app\\b::m": namedClassType("App\\OutB"),
		}}
		rA := c14NewResolver(docA, lookup)
		rA.env["$x"] = namedClassType("App\\A")
		rB := c14NewResolver(docB, lookup)
		rB.env["$x"] = namedClassType("App\\B")
		for i := 0; i < 5; i++ {
			if got := rA.exprType(callA).String(); got != "App\\OutA" {
				t.Fatalf("iteration %d: resolver A = %q, want App\\OutA", i, got)
			}
			if got := rB.exprType(callB).String(); got != "App\\OutB" {
				t.Fatalf("iteration %d: resolver B = %q, want App\\OutB", i, got)
			}
		}
		// Mutating one resolver's environment must not affect the other
		// resolver's cached results for identical syntax.
		rA.env["$x"] = namedClassType("App\\B")
		if got := rA.exprType(callA).String(); got != "App\\OutB" {
			t.Errorf("resolver A after env change = %q, want App\\OutB", got)
		}
		if got := rB.exprType(callB).String(); got != "App\\OutB" {
			t.Errorf("resolver B after resolver A env change = %q, want App\\OutB", got)
		}
	})

	t.Run("no cross-document retention across many documents", func(t *testing.T) {
		docs := make([]*Document, 6)
		for i := range docs {
			src := srcA
			path := "cycle14_cache_a.php"
			if i%2 == 1 {
				src = srcB
				path = "cycle14_cache_b.php"
			}
			docs[i] = c14Parse(t, src, path)
		}
		for i, doc := range docs {
			want := wantA
			if i%2 == 1 {
				want = wantB
			}
			syms := c14Extract(t, doc)
			if got := c14SymbolDigest(syms); !reflect.DeepEqual(got, want) {
				t.Errorf("doc %d extraction digest diverged", i)
			}
			_ = ResolveUsageTypes(doc, c14CloneSymbols(syms), lookup)
			_ = ResolveUsageTypesAndFunctionCallUsages(doc, c14CloneSymbols(syms), lookup, nil)
			_, _ = ResolveLocalUsageTypesWithDeps(doc, c14CloneSymbols(syms))
			_ = CollectTypeDependencies(doc, c14CloneSymbols(syms))
		}
		// Re-extracting and re-resolving the first document after processing the
		// rest must yield the original baseline (no accumulated shared state).
		freshA := c14Parse(t, srcA, "cycle14_cache_a.php")
		wantResolvedA := ResolveUsageTypes(freshA, c14CloneSymbols(c14Extract(t, freshA)), lookup)
		first := c14Extract(t, docs[0])
		if got := c14SymbolDigest(first); !reflect.DeepEqual(got, wantA) {
			t.Errorf("re-extraction digest changed after processing other documents")
		}
		if got := ResolveUsageTypes(docs[0], c14CloneSymbols(first), lookup); !reflect.DeepEqual(c14SymbolDigest(got), c14SymbolDigest(wantResolvedA)) {
			t.Errorf("resolution of doc0 changed after processing other documents")
		}
	})

	t.Run("concurrent parse extract resolve deps", func(t *testing.T) {
		const workers = 8
		const iterations = 2
		var wg sync.WaitGroup
		var mu sync.Mutex
		var problems []string
		record := func(msg string) {
			mu.Lock()
			problems = append(problems, msg)
			mu.Unlock()
		}
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(seed int) {
				defer wg.Done()
				for i := 0; i < iterations; i++ {
					src, path, want := srcA, "cycle14_cache_a.php", wantA
					if (seed+i)%2 == 1 {
						src, path, want = srcB, "cycle14_cache_b.php", wantB
					}
					doc, err := Parse(context.Background(), []byte(src), path)
					if err != nil {
						record(fmt.Sprintf("seed=%d parse: %v", seed, err))
						continue
					}
					syms, err := ExtractSymbols(doc)
					if err != nil {
						record(fmt.Sprintf("seed=%d extract: %v", seed, err))
						doc.Tree.Close()
						continue
					}
					if got := c14SymbolDigest(syms); !reflect.DeepEqual(got, want) {
						record(fmt.Sprintf("seed=%d digest mismatch", seed))
					}
					localLookup := &cycle14Lookup{fakeLookup: &fakeLookup{
						methods: map[string]Type{
							"cache\\a\\a::next":          namedClassType("Cache\\A\\A"),
							"cache\\shared\\helper::run": namedClassType("Cache\\A\\A"),
						},
					}}
					fused := ResolveUsageTypesAndFunctionCallUsages(doc, c14CloneSymbols(syms), localLookup, CachedNamespaceInfo(doc))
					if len(fused) == 0 {
						record(fmt.Sprintf("seed=%d fused resolution empty", seed))
					}
					deps := CollectTypeDependencies(doc, c14CloneSymbols(syms))
					_, integratedDeps := ResolveLocalUsageTypesWithDeps(doc, c14CloneSymbols(syms))
					if !reflect.DeepEqual(deps, integratedDeps) {
						record(fmt.Sprintf("seed=%d deps mismatch: %v vs %v", seed, deps, integratedDeps))
					}
					if !sort.StringsAreSorted(deps) {
						record(fmt.Sprintf("seed=%d deps unsorted: %v", seed, deps))
					}
					// A resolver created and discarded per iteration must never
					// observe another goroutine's document.
					r := c14NewResolver(doc, localLookup)
					r.env["$x"] = namedClassType("Cache\\A\\A")
					wantNew := "Cache\\A\\A"
					if path == "cycle14_cache_b.php" {
						wantNew = "Cache\\B\\B"
					}
					if got := r.exprType(c14FirstNodeOfKind(doc.Tree.RootNode(), "object_creation_expression")).String(); got != wantNew {
						record(fmt.Sprintf("seed=%d resolver new-type = %q, want %q", seed, got, wantNew))
					}
					doc.Tree.Close()
				}
			}(w)
		}
		wg.Wait()
		for _, p := range problems {
			t.Error(p)
		}
	})
}
