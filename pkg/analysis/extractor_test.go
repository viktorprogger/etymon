package analysis

import (
	"context"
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
