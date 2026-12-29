package analysis

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestExtractSymbolsTreeSitter_ClassAndMethod(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

use Illuminate\Database\Eloquent\Model;
use App\Contracts\HasName;

class User extends Model implements HasName {
    public string $name;

    public function getName(): string {
        return $this->name;
    }
}

$u = new User();
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	var (
		foundClass     bool
		foundMethod    bool
		foundProperty  bool
		userParent     string
		userInterfaces []string
	)

	for _, s := range symbols {
		t.Logf("symbol: %s (%s) parent=%s interfaces=%v", s.Name, s.Kind, s.ParentName, s.Interfaces)
		switch s.Kind {
		case SymbolKindClass:
			if s.Name == "App\\Models\\User" {
				foundClass = true
				userParent = s.ParentName
				userInterfaces = s.Interfaces
			}
		case SymbolKindMethod:
			if s.Name == "App\\Models\\User::getName" {
				foundMethod = true
			}
		case SymbolKindProperty:
			if s.Name == "App\\Models\\User::$name" {
				foundProperty = true
			}
		}
	}

	if !foundClass {
		t.Fatalf("expected class symbol for App\\Models\\User")
	}
	if !foundMethod {
		t.Fatalf("expected method symbol for App\\Models\\User::getName")
	}
	if !foundProperty {
		t.Fatalf("expected property symbol for App\\Models\\User::$name")
	}

	if userParent != "Illuminate\\Database\\Eloquent\\Model" {
		t.Fatalf("unexpected parent: %q", userParent)
	}
	if len(userInterfaces) != 1 || userInterfaces[0] != "App\\Contracts\\HasName" {
		t.Fatalf("unexpected interfaces: %#v", userInterfaces)
	}
}

func TestExtractSymbolsTreeSitter_Function(t *testing.T) {
	src := []byte(`<?php
namespace App\Support;

function helper(): void {
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	found := false
	for _, s := range symbols {
		if s.Kind == SymbolKindFunction && s.Name == "App\\Support\\helper" {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("expected function symbol for App\\Support\\helper")
	}
}

func TestExtractNamespaceAndAliases_TreeSitter(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

use Illuminate\Database\Eloquent\Model;
use App\Contracts\HasName as NameContract;
use App\Foo\{Bar, Baz as Qux};
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	info := ExtractNamespaceAndAliases(src)
	if info == nil {
		t.Fatalf("expected namespace info")
	}
	if info.Namespace != "App\\Models" {
		t.Fatalf("unexpected namespace: %q", info.Namespace)
	}

	if got := info.Aliases["Model"]; got != "Illuminate\\Database\\Eloquent\\Model" {
		t.Fatalf("unexpected alias Model -> %q", got)
	}
	if got := info.Aliases["NameContract"]; got != "App\\Contracts\\HasName" {
		t.Fatalf("unexpected alias NameContract -> %q", got)
	}
	if got := info.Aliases["Bar"]; got != "App\\Foo\\Bar" {
		t.Fatalf("unexpected alias Bar -> %q", got)
	}
	if got := info.Aliases["Qux"]; got != "App\\Foo\\Baz" {
		t.Fatalf("unexpected alias Qux -> %q", got)
	}
}

func TestExtractSymbolsTreeSitter_InstanceofUsage(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

final class Controller {
    public function run(mixed $x): void {
        if ($x instanceof Language) {
        }
    }
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	found := false
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && s.Name == "App\\Models\\Language" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected usage symbol for instanceof Language")
	}
}

func TestExtractSymbolsTreeSitter_ExtendsImplementsAndTraitUse_ShortNames(t *testing.T) {
	src := []byte(`<?php
namespace App\Models;

trait TT {}
interface I1 {}
class Base {}

final class C extends Base implements I1 {
    use TT;
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	t.Logf("AST: %s", doc.Tree.RootNode().ToSexp())

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	need := map[string]bool{
		"App\\Models\\Base": false,
		"App\\Models\\I1":   false,
		"App\\Models\\TT":   false,
	}
	for _, s := range symbols {
		if s.Kind != SymbolKindUsage {
			continue
		}
		if _, ok := need[s.Name]; ok {
			need[s.Name] = true
		}
	}

	for name, ok := range need {
		if !ok {
			t.Fatalf("expected usage symbol for %s", name)
		}
	}
}

func TestExtractSymbols_MethodCallUsages(t *testing.T) {
	src := []byte(`<?php
namespace App\Services;

class Worker {
    public function run(): void {
        $this->process();
        $this?->nullsafeProcess();
        self::helper();
        static::helper();
        parent::legacy();
        $unknown->process();
        $unknown?->nullsafeProcess();
        $this->getHelper()->chained();
        $var::dynMethod();
    }
}

class Caller {
    public function go(): void {
        Worker::helper();
    }
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract error: %v", err)
	}

	usages := map[string]int{}
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			usages[s.Name]++
		}
	}
	t.Logf("usages: %v", usages)

	// $this->process() → App\Services\Worker::process
	if usages["App\\Services\\Worker::process"] != 1 {
		t.Errorf("$this->process(): want 1 usage of App\\Services\\Worker::process, got %d", usages["App\\Services\\Worker::process"])
	}
	// $this?->nullsafeProcess() → App\Services\Worker::nullsafeProcess
	if usages["App\\Services\\Worker::nullsafeProcess"] != 1 {
		t.Errorf("$this?->nullsafeProcess(): want 1 usage of App\\Services\\Worker::nullsafeProcess, got %d", usages["App\\Services\\Worker::nullsafeProcess"])
	}
	// self::helper() and static::helper() → 2 usages of App\Services\Worker::helper
	// Worker::helper() from Caller adds a 3rd
	if usages["App\\Services\\Worker::helper"] != 3 {
		t.Errorf("self::, static::, Worker:: each add one: want 3 usages of App\\Services\\Worker::helper, got %d", usages["App\\Services\\Worker::helper"])
	}
	// parent::legacy() — parent class unknown at index time, stored as bare name
	if usages["legacy"] != 1 {
		t.Errorf("parent::legacy(): want bare usage 'legacy' (count 1), got %d", usages["legacy"])
	}
	// $unknown->process() — unknown object type, bare name
	if usages["process"] != 1 {
		t.Errorf("$unknown->process(): want bare usage 'process' (count 1), got %d; $this->process() must not contribute", usages["process"])
	}
	// $unknown?->nullsafeProcess() — unknown object type, bare name
	if usages["nullsafeProcess"] != 1 {
		t.Errorf("$unknown?->nullsafeProcess(): want bare usage 'nullsafeProcess' (count 1), got %d; $this?-> must not contribute", usages["nullsafeProcess"])
	}
	// $this->getHelper()->chained() — object of chained call is not $this, bare name
	if usages["chained"] != 1 {
		t.Errorf("chained call: want bare usage 'chained' (count 1), got %d", usages["chained"])
	}
	// $var::dynMethod() — variable scope, cannot resolve class, bare name
	if usages["dynMethod"] != 1 {
		t.Errorf("$var::dynMethod(): want bare usage 'dynMethod' (count 1), got %d", usages["dynMethod"])
	}
}

func TestExtractSymbols_InterfaceUsageFalsePositives(t *testing.T) {
	// Regression test: FindReferences for an interface must not return false positives
	// for unrelated use statements, class constant accesses, or property declarations
	// that happen to appear in the same file as real usages.
	src := []byte(`<?php

namespace RealForce\CRM\Modules\Property\Application;

use RealForce\CRM\Modules\Property\Infrastructure\Persistence\PropertyRepository;
use RealForce\CRM\Modules\Publication\Application\PublicationReadServiceInterface;

class PropertyActorFactory {}
class PropertyAccessSelectionPolicy {}

class SomeService implements PropertyQueryServiceInterface {
    public array $config = [
        PropertyAccessSelectionPolicy::class => PropertyAccessSelectionPolicy::class,
    ];

    private readonly PropertyActorFactory $actorFactory;

    public function __construct(
        private readonly PropertyActorFactory $actorFactory,
        PropertyRepository $repo,
        PublicationReadServiceInterface $pubService,
    ) {}
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract error: %v", err)
	}

	for _, s := range symbols {
		t.Logf("symbol: kind=%-12s name=%s range=%d:%d-%d:%d",
			s.Kind, s.Name,
			s.Range.StartPoint.Row, s.Range.StartPoint.Column,
			s.Range.EndPoint.Row, s.Range.EndPoint.Column,
		)
	}

	// The interface usage from "implements PropertyQueryServiceInterface" should be present.
	// It's a short name resolved to the enclosing namespace.
	interfaceFQN := `RealForce\CRM\Modules\Property\Application\PropertyQueryServiceInterface`
	var interfaceUsages []Symbol
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage && s.Name == interfaceFQN {
			interfaceUsages = append(interfaceUsages, s)
		}
	}
	if len(interfaceUsages) == 0 {
		t.Errorf("expected at least one usage of %s, got 0", interfaceFQN)
	}

	// False positives: usages of these symbols must NOT be stored as PropertyQueryServiceInterface
	falsePositiveNames := []string{
		`RealForce\CRM\Modules\Property\Infrastructure\Persistence\PropertyRepository`,
		`RealForce\CRM\Modules\Publication\Application\PublicationReadServiceInterface`,
		`RealForce\CRM\Modules\Property\Application\PropertyActorFactory`,
		`RealForce\CRM\Modules\Property\Application\PropertyAccessSelectionPolicy`,
	}
	for _, fp := range falsePositiveNames {
		for _, s := range symbols {
			if s.Kind == SymbolKindUsage && s.Name == interfaceFQN {
				// Check that no usage of the interface is at the same position as
				// usages of other symbols
				for _, other := range symbols {
					if other.Kind == SymbolKindUsage && other.Name == fp {
						if s.Range.StartPoint.Row == other.Range.StartPoint.Row &&
							s.Range.StartPoint.Column == other.Range.StartPoint.Column {
							t.Errorf("false positive: usage of %s stored at same position as usage of %s (line %d, col %d)",
								interfaceFQN, fp,
								s.Range.StartPoint.Row, s.Range.StartPoint.Column)
						}
					}
				}
			}
		}
	}
}

func TestExtractFirstClassLikeName(t *testing.T) {
	src := []byte(`<?php
namespace A;

trait T {}

class C {}
`)

	name := ExtractFirstClassLikeName(src)
	if name != "T" {
		t.Fatalf("unexpected first class-like name: %q", name)
	}
}

func TestExtractNamespaceNameByteRange(t *testing.T) {
	src := []byte("<?php\n\nnamespace App\\Models;\n\nclass X {}\n")

	start, end, ok := ExtractNamespaceNameByteRange(src)
	if !ok {
		t.Fatalf("expected range")
	}
	if start < 0 || end <= start || end > len(src) {
		t.Fatalf("invalid range: %d..%d", start, end)
	}
	if got := string(src[start:end]); got != "App\\Models" {
		t.Fatalf("unexpected namespace text: %q", got)
	}
}

func TestExtractSymbolsTreeSitter_TraitAdaptations(t *testing.T) {
	src := []byte(`<?php
namespace App;

trait A { public function foo() {} public function baz() {} }
trait B { public function foo() {} }
trait C { public function foo() {} }

class C {
    use A, B, C {
        A::foo insteadof B, C;
        B::foo as bar;
        A::baz as private;
        B::foo as public baz2;
        A::foo as private alias3;
    }
}
`)

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	type row struct {
		trait    string
		method   string
		alias    string
		vis      string
		excluded bool
	}
	got := make(map[row]bool)
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitAlias {
			continue
		}
		if s.Name != "App\\C" {
			t.Fatalf("alias row has wrong class: %q", s.Name)
		}
		got[row{s.ParentName, s.MethodName, s.AliasName, s.Visibility, s.Excluded}] = true
	}

	want := []row{
		{"App\\A", "foo", "", "", false},
		{"App\\B", "foo", "", "", true},
		{"App\\C", "foo", "", "", true},
		{"App\\B", "foo", "bar", "", false},
		{"App\\A", "baz", "", "private", false},
		{"App\\B", "foo", "baz2", "public", false},
		{"App\\A", "foo", "alias3", "private", false},
	}
	for _, r := range want {
		if !got[r] {
			t.Errorf("missing alias row %+v; got %v", r, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("unexpected extra alias rows: got %d, want %d (%v)", len(got), len(want), got)
	}
}

func TestExtractSymbolsTreeSitter_MalformedTraitAdaptationDoesNotPanic(t *testing.T) {
	src := []byte(`<?php
class C {
    use A {
        A::foo as;
    }
}
`)
	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	if _, err := ExtractSymbolsTreeSitter(doc); err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
}

type extractedTraitAdaptation struct {
	trait      string
	method     string
	alias      string
	visibility string
	excluded   bool
}

func extractTraitAdaptationsForTest(t *testing.T, src string) []extractedTraitAdaptation {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "test.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	var rows []extractedTraitAdaptation
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitAlias {
			continue
		}
		rows = append(rows, extractedTraitAdaptation{
			trait:      s.ParentName,
			method:     s.MethodName,
			alias:      s.AliasName,
			visibility: s.Visibility,
			excluded:   s.Excluded,
		})
	}
	return rows
}

func assertExtractedTraitAdaptations(t *testing.T, got, want []extractedTraitAdaptation) {
	t.Helper()
	counts := make(map[extractedTraitAdaptation]int, len(got))
	for _, row := range got {
		counts[row]++
	}
	for _, row := range want {
		if counts[row] == 0 {
			t.Errorf("missing trait adaptation row %+v; got %+v", row, got)
		}
		counts[row]--
	}
	if len(got) != len(want) {
		t.Errorf("got %d trait adaptation rows, want %d: got %+v, want %+v", len(got), len(want), got, want)
	}
}

func TestExtractSymbolsTreeSitter_UnqualifiedTraitAliasKeepsEmptyParent(t *testing.T) {
	cases := []struct {
		name   string
		clause string
		want   extractedTraitAdaptation
	}{
		{
			name:   "rename",
			clause: "foo as bar;",
			want:   extractedTraitAdaptation{method: "foo", alias: "bar"},
		},
		{
			name:   "visibility",
			clause: "foo as private;",
			want:   extractedTraitAdaptation{method: "foo", visibility: "private"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "<?php\nnamespace App;\n\ntrait A { public function foo() {} }\n\nclass C {\n    use A {\n        " + tc.clause + "\n    }\n}\n"
			got := extractTraitAdaptationsForTest(t, src)
			assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{tc.want})
		})
	}
}

func TestExtractSymbolsTreeSitter_MalformedTraitInsteadofDoesNotEmitTrailingNamespace(t *testing.T) {
	src := `<?php
namespace App;

class C {
    use A {
        A::foo insteadof ;
    }
}
`
	rows := extractTraitAdaptationsForTest(t, src)
	for _, row := range rows {
		if strings.HasSuffix(row.trait, "\\") {
			t.Errorf("malformed insteadof emitted bogus trait parent %q in row %+v", row.trait, row)
		}
	}
}

func TestExtractSymbolsTreeSitter_InsteadofMultiTraitList(t *testing.T) {
	src := `<?php
namespace App;

trait A { public function foo() {} }
trait B { public function foo() {} }
trait D { public function foo() {} }
trait E { public function foo() {} }

class C {
    use A, B, D, E {
        A::foo insteadof B, D, E;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo"},
		{trait: "App\\B", method: "foo", excluded: true},
		{trait: "App\\D", method: "foo", excluded: true},
		{trait: "App\\E", method: "foo", excluded: true},
	})
}

func TestExtractSymbolsTreeSitter_TraitInsteadofCommaListWithoutSpaces(t *testing.T) {
	src := `<?php
namespace App;

trait A { public function foo() {} }
trait B { public function foo() {} }
trait D { public function foo() {} }

class C {
    use A, B {
        A::foo insteadof B,D;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "App\\A", method: "foo"},
		{trait: "App\\B", method: "foo", excluded: true},
		{trait: "App\\D", method: "foo", excluded: true},
	})
}

// TestExtractSymbolsTreeSitter_TraitInsteadofQualifiedNamesStayWhole pins that
// trait adaptation qualified names stay whole tokens while resolving against the
// enclosing namespace: a leading-backslash name stays global, and a relative
// qualified name is prefixed with the enclosing namespace.
func TestExtractSymbolsTreeSitter_TraitInsteadofQualifiedNamesStayWhole(t *testing.T) {
	src := `<?php
namespace App;

class C {
    use A, B {
        \Vendor\A::foo insteadof Sub\B;
    }
}
`
	got := extractTraitAdaptationsForTest(t, src)
	assertExtractedTraitAdaptations(t, got, []extractedTraitAdaptation{
		{trait: "\\Vendor\\A", method: "foo"},
		{trait: "App\\Sub\\B", method: "foo", excluded: true},
	})
}

// TestExtractSymbolsTreeSitter_NilDocumentReturnsError covers the nil-document
// guard in ExtractSymbolsTreeSitter. It deliberately does not exercise Parse's
// error path: Parse has no reachable error for malformed input because
// tree-sitter recovers and always returns a tree.
func TestExtractSymbolsTreeSitter_NilDocumentReturnsError(t *testing.T) {
	doc := &Document{Path: "nil.php", Content: []byte("<?php")}
	if _, err := ExtractSymbolsTreeSitter(doc); err == nil {
		t.Fatalf("expected an error for a document without a tree")
	}
}

func TestExtractSymbolsTreeSitter_PartiallyInvalidDocumentKeepsValidDeclarations(t *testing.T) {
	src := []byte(`<?php
namespace App;

class Good {
    public function keep(): void {}
}

class Broken {
    public function oops( {
}

function after(): void {}
`)
	doc, err := Parse(context.Background(), src, "partial.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	found := make(map[string]bool)
	for _, s := range symbols {
		found[string(s.Kind)+" "+s.Name] = true
	}
	for _, want := range []string{
		"class App\\Good",
		"method App\\Good::keep",
	} {
		if !found[want] {
			t.Errorf("missing declaration %q after malformed sibling; got %v", want, found)
		}
	}

	// CHARACTERIZATION: tree-sitter recovers from the malformed `Broken` class
	// body by treating the following top-level function as a member of that
	// class, so it is reported as App\Broken::after rather than App\after.
	// TODO: revisit this surprising recovery; it should probably be a top-level
	// function once the malformed class is handled more precisely.
	if !found["method App\\Broken::after"] {
		t.Errorf("missing characterized declaration %q; got %v", "method App\\Broken::after", found)
	}
}

func TestExtractSymbols_ClassConstantAndAnonymousClass(t *testing.T) {
	src := []byte(`<?php
namespace App;

use Vendor\DefaultQueue;

class Outer {
    public function make() {
        $anon = new class {
            public function innerOnly(): void {}
            private int $hiddenProp = 1;
            public function run(): void {
                $this->innerOnly();
            }
        };
        return $anon;
    }
}

function f(): string {
    echo DefaultQueue::NAME;
    return Outer::class;
}
`)
	doc, err := Parse(context.Background(), src, "constants.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	usages := make(map[string]int)
	for _, s := range symbols {
		if s.Kind == SymbolKindUsage {
			usages[s.Name]++
		}
		if s.Kind == SymbolKindMethod || s.Kind == SymbolKindProperty {
			if strings.HasPrefix(s.Name, "::") || strings.Contains(s.Name, "Outer::innerOnly") || strings.Contains(s.Name, "Outer::$hiddenProp") {
				t.Errorf("anonymous class member attributed to outer class: %+v", s)
			}
		}
	}
	if usages["Vendor\\DefaultQueue::NAME"] != 1 {
		t.Errorf("class constant owner wrong: usages = %v", usages)
	}
	for name := range usages {
		if strings.Contains(name, "\\NAME::NAME") || strings.Contains(strings.ToLower(name), "class::class") || strings.Contains(name, "::class") {
			t.Errorf("constant/::class produced bogus usage %q", name)
		}
	}
	if usages["App\\Outer"] == 0 {
		t.Errorf("Outer::class must still reference Outer: %v", usages)
	}
	if usages["innerOnly"] == 0 {
		t.Errorf("$this->innerOnly() inside anonymous class must stay bare: %v", usages)
	}
	for name := range usages {
		if strings.Contains(name, "Outer::innerOnly") {
			t.Errorf("anonymous class $this call attributed to outer class: %q", name)
		}
	}
}

func TestExtractSymbols_PromotedProperty(t *testing.T) {
	src := []byte(`<?php
namespace App;

class P {
    public function __construct(
        private int $count,
        /** @var Foo */
        private $foo,
    ) {}
}
`)
	doc, err := Parse(context.Background(), src, "promoted.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	want := map[string]string{
		"App\\P::$count": "int",
		"App\\P::$foo":   "App\\Foo",
	}
	got := map[string]string{}
	for _, s := range symbols {
		if s.Kind == SymbolKindProperty && s.ParentName == "App\\P" {
			got[s.Name] = s.DeclaredType.String()
		}
	}
	for name, typ := range want {
		if got[name] != typ {
			t.Errorf("promoted property %s = %q, want %q (all=%v)", name, got[name], typ, got)
		}
	}
}

// TestExtractTraitInTraitAndInterfaceExtendsEdges pins that interfaces extending
// another interface record the parent interface list, that trait-in-trait uses
// emit one edge per syntactic use (no flattened/extra edges) and that a trait
// property declaration is attributed to its trait.
func TestExtractTraitInTraitAndInterfaceExtendsEdges(t *testing.T) {
	src := []byte(`<?php
namespace App;
interface I1 {}
interface I2 extends I1 {}
trait T3 { public int $value = 0; }
trait T2 { use T3; }
trait T1 { use T2; }
class C implements I2 { use T1; }
`)

	doc, err := Parse(context.Background(), src, "trait_in_trait.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree is nil")
	}
	defer doc.Tree.Close()

	symbols, err := ExtractSymbolsTreeSitter(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	// 1. interface-extends: App\I2 records App\I1 as its only parent interface.
	var (
		foundI2  bool
		i2Parent []string
	)
	for _, s := range symbols {
		if s.Kind != SymbolKindInterface || s.Name != "App\\I2" {
			continue
		}
		if foundI2 {
			t.Fatalf("duplicate interface symbol for App\\I2")
		}
		foundI2 = true
		i2Parent = s.Interfaces
	}
	if !foundI2 {
		t.Fatalf("expected interface symbol for App\\I2")
	}
	if want := []string{"App\\I1"}; !reflect.DeepEqual(i2Parent, want) {
		t.Fatalf("App\\I2 interfaces = %#v, want %#v", i2Parent, want)
	}

	// 2. trait-use edges: exactly one edge per syntactic `use`, in preorder.
	type traitUseEdge struct {
		Class string
		Trait string
	}
	got := make([]traitUseEdge, 0, 3)
	for _, s := range symbols {
		if s.Kind != SymbolKindTraitUse {
			continue
		}
		got = append(got, traitUseEdge{Class: s.Name, Trait: s.ParentName})
	}
	wantEdges := []traitUseEdge{
		{Class: "App\\T2", Trait: "App\\T3"},
		{Class: "App\\T1", Trait: "App\\T2"},
		{Class: "App\\C", Trait: "App\\T1"},
	}
	if !reflect.DeepEqual(got, wantEdges) {
		t.Fatalf("trait use edges = %#v, want %#v", got, wantEdges)
	}

	// 3. trait property declaration is attributed to its trait.
	var foundProperty bool
	for _, s := range symbols {
		if s.Kind != SymbolKindProperty || s.Name != "App\\T3::$value" {
			continue
		}
		if s.ParentName != "App\\T3" {
			t.Fatalf("property App\\T3::$value parent = %q, want %q", s.ParentName, "App\\T3")
		}
		foundProperty = true
	}
	if !foundProperty {
		t.Fatalf("expected property symbol for App\\T3::$value")
	}
}
