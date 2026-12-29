package analysis

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// R6 dependency policy: file_deps may contain only names that can match
// declaration lookup (including retained stub/external targets). This file is
// the black-box contract matrix for that policy.

func r6BothDependencies(t *testing.T, src string) []string {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "r6_file_deps_policy.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parse returned nil document tree")
	}
	t.Cleanup(func() { doc.Tree.Close() })

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}

	_, withDeps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	collected := CollectTypeDependencies(doc, symbols)
	if !reflect.DeepEqual(withDeps, collected) {
		t.Fatalf("ResolveLocalUsageTypesWithDeps and CollectTypeDependencies disagree\n  WithDeps: %v\n  Collect:  %v", withDeps, collected)
	}
	r6AssertDependencyShape(t, collected)
	return collected
}

func r6AssertDependencyShape(t *testing.T, deps []string) {
	t.Helper()
	if !sort.StringsAreSorted(deps) {
		t.Errorf("dependencies are not sorted: %v", deps)
	}
	seen := make(map[string]struct{}, len(deps))
	for _, dep := range deps {
		if _, dup := seen[dep]; dup {
			t.Errorf("duplicate dependency %q in %v", dep, deps)
		}
		seen[dep] = struct{}{}

		if strings.TrimSpace(dep) != dep || dep == "" {
			t.Errorf("dependency %q is empty or has surrounding whitespace (deps=%v)", dep, deps)
			continue
		}
		if strings.Contains(dep, "::") {
			t.Errorf("dependency %q contains a member separator (deps=%v)", dep, deps)
		}
		for _, bad := range []string{"$", ":", "(", ")", "[", "]", "{", "}", " ", "\t", "\n", "\r", ";", ","} {
			if strings.Contains(dep, bad) {
				t.Errorf("dependency %q contains non-identifier fragment %q (deps=%v)", dep, bad, deps)
			}
		}
		name := dep
		if strings.HasPrefix(name, `\`) {
			name = name[1:]
			if name == "" || strings.HasPrefix(name, `\`) {
				t.Errorf("dependency %q has invalid leading backslash shape (deps=%v)", dep, deps)
				continue
			}
		}
		for _, segment := range strings.Split(name, `\`) {
			if !r6ValidQualifiedSegment(segment) {
				t.Errorf("dependency %q has invalid identifier segment %q (deps=%v)", dep, segment, deps)
			}
		}
	}
}

func r6ValidQualifiedSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if c >= 0x80 {
			continue
		}
		switch {
		case c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
			continue
		case i > 0 && c >= '0' && c <= '9':
			continue
		default:
			return false
		}
	}
	return true
}

func r6DependencySet(deps []string) map[string]struct{} {
	set := make(map[string]struct{}, len(deps))
	for _, dep := range deps {
		set[strings.TrimPrefix(dep, `\`)] = struct{}{}
	}
	return set
}

func r6AssertDependenciesContain(t *testing.T, deps []string, wants ...string) {
	t.Helper()
	set := r6DependencySet(deps)
	for _, want := range wants {
		if _, ok := set[want]; !ok {
			t.Errorf("dependencies %v missing %q", deps, want)
		}
	}
}

func r6AssertDependenciesAbsent(t *testing.T, deps []string, forbidden ...string) {
	t.Helper()
	raw := make(map[string]struct{}, len(deps))
	set := r6DependencySet(deps)
	for _, dep := range deps {
		raw[dep] = struct{}{}
	}
	for _, bad := range forbidden {
		if _, ok := raw[bad]; ok {
			t.Errorf("dependencies %v unexpectedly contain %q", deps, bad)
			continue
		}
		if _, ok := set[strings.TrimPrefix(bad, `\`)]; ok {
			t.Errorf("dependencies %v unexpectedly contain normalized %q", deps, bad)
		}
	}
}

func TestR6DependencyPositives(t *testing.T) {
	t.Run("receiver class from new and call", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
function run() {
    $a = new RemoteA();
    $a->first();
    $b = helper();
    $b->second();
}
`)
		r6AssertDependenciesContain(t, deps, `App\RemoteA`, `App\helper`, `helper`)
		r6AssertDependenciesAbsent(t, deps, "first", "second", "$a", "$b", "RemoteA")
	})

	t.Run("native and phpdoc signature property and param types", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
class Service {
    /** @var Collection<Item> */
    public $items;
    public DeclaredNative $decl;
    /** @return DocCollection<DocItem> */
    public function docs() {}
    /**
     * @param ParamDoc<ParamDocArg> $p
     * @return RetDoc<RetDocArg>
     */
    public function take($p) {
        return $p;
    }
    public function native(ParamNative $p): RetNative {
        return $p;
    }
}
`)
		r6AssertDependenciesContain(t, deps,
			`App\Collection`, `App\Item`,
			`App\DocCollection`, `App\DocItem`,
			`App\DeclaredNative`,
			`App\ParamDoc`, `App\ParamDocArg`,
			`App\RetDoc`, `App\RetDocArg`,
			`App\ParamNative`, `App\RetNative`,
		)
		r6AssertDependenciesAbsent(t, deps, "items", "decl", "docs", "take", "native", "p", "Service")
	})

	t.Run("parent interface trait and adaptation edges", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
class Child extends Base implements Iface {
    use TraitA, TraitB {
        TraitB::foo insteadof TraitA;
        TraitA::foo as bar;
    }
}
`)
		r6AssertDependenciesContain(t, deps, `App\Base`, `App\Iface`, `App\TraitA`, `App\TraitB`)
		r6AssertDependenciesAbsent(t, deps,
			"foo", "bar", "Child",
			`App\TraitA::foo`, `App\TraitB::foo`,
		)
	})

	t.Run("template bound and template args classes", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
/**
 * @template T of \App\BoundClass
 * @extends ParentGeneric<\App\ParentArg>
 * @implements Iface<\App\ImplArg>
 */
class Child extends ParentGeneric implements Iface {}
`)
		r6AssertDependenciesContain(t, deps,
			`App\BoundClass`,
			`App\ParentGeneric`, `App\ParentArg`,
			`App\Iface`, `App\ImplArg`,
		)
		r6AssertDependenciesAbsent(t, deps, "T", "Child")
	})
}

func TestR6FunctionCallCandidatesAndAliases(t *testing.T) {
	t.Run("namespace fallback qualified namespace relative and global builtins", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
function caller() {
    helper();
    count($x);
    is_string($x);
    namespace\rel();
    Vendor\localQualified();
    \Lib\qualified();
}
`)
		r6AssertDependenciesContain(t, deps,
			`App\helper`, `helper`,
			`App\count`, `count`,
			`App\is_string`, `is_string`,
			`App\rel`,
			`App\Vendor\localQualified`,
			`Lib\qualified`,
		)
		r6AssertDependenciesAbsent(t, deps, "localQualified", "qualified")
	})

	t.Run("class and function import aliases resolve to targets", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
use Vendor\Thing as Alias;
use function Vendor\fn as f;
function run() {
    $a = new Alias();
    f();
}
`)
		r6AssertDependenciesContain(t, deps, `Vendor\Thing`, `Vendor\fn`)
		r6AssertDependenciesAbsent(t, deps, "Alias", "f", `App\Alias`, `App\fn`)
	})

	t.Run("stub and external targets retained", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
function run() {
    new \PDO();
    new \Exception();
    new \External\Thing();
    \External\fn();
}
`)
		r6AssertDependenciesContain(t, deps,
			`PDO`, `Exception`, `External\Thing`, `External\fn`,
		)
	})

	t.Run("leading backslash normalization is consistent", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
function run() {
    $a = new \Vendor\Thing();
    \Vendor\helper();
    \Vendor\C::staticCall();
}
`)
		r6AssertDependenciesContain(t, deps, `Vendor\Thing`, `Vendor\helper`, `Vendor\C`)
		r6AssertDependenciesAbsent(t, deps, `Vendor\C::staticCall`, "staticCall")
	})
}

func TestR6ClassMemberReferencesFoldToOwnerClass(t *testing.T) {
	deps := r6BothDependencies(t, `<?php
namespace App;
function run() {
    Foo::CONST;
    Foo::class;
    E::CASE;
    C::member();
    C::$prop;
}
`)
	r6AssertDependenciesContain(t, deps, `App\Foo`, `App\E`, `App\C`)
	r6AssertDependenciesAbsent(t, deps,
		`App\Foo::CONST`, `App\E::CASE`, `App\C::member`, `App\C::$prop`,
		"CONST", "CASE", "member", "prop", "class",
	)
}

func TestR6MemberNamesAndLocalsExcluded(t *testing.T) {
	deps := r6BothDependencies(t, `<?php
namespace App;
class Declarations {
    public string $name = "value";
    public function get() {}
}
function run($o, $callback, $data) {
    $o->__construct();
    $o->count();
    $o->is_string();
    $o->get();
    $o->name;
    $callback[0];
    $definitions['factory'];
    $local = $o;
    return $local;
}
`)
	r6AssertDependenciesAbsent(t, deps,
		"__construct", "count", "is_string", "get", "name", "value",
		"callback", "definitions", "factory", "data", "local",
		"$o", "$callback", "$data", "$local",
	)
}

func TestR6ActualGlobalFunctionCallsRetainedWhileMemberNamesExcluded(t *testing.T) {
	memberOnly := r6BothDependencies(t, `<?php
namespace App;
function memberOnly($o) {
    $o->count();
    $o->is_string();
    $o->__construct();
}
`)
	r6AssertDependenciesAbsent(t, memberOnly, "count", "is_string", "__construct")

	functionCalls := r6BothDependencies(t, `<?php
namespace App;
function calls() {
    count($values);
    is_string($value);
}
`)
	r6AssertDependenciesContain(t, functionCalls,
		`App\count`, "count",
		`App\is_string`, "is_string",
	)
}

func TestR6ConstantsMagicConstantsProseAndNonCodeExcluded(t *testing.T) {
	t.Run("constants use-const magic constants and prose", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
use const Vendor\C;
/**
 * @param Foo $x prose mentions ProseBar and ProseBaz::qux
 */
function docs($callback, $data) {
    $callback[0];
    $definitions['factory'];
    $x = PHP_VERSION_ID + 1;
    $y = __DIR__ . __FILE__;
    $z = __LINE__ + 1;
    echo Vendor\C;
    $s = 'StringClass StringMember count';
    $h = <<<TXT
HeredocClass is_string
TXT;
    // CommentClass mention
    /* BlockClass mention */
    return $x + $y + $z + strlen($s) + strlen($h);
}
`)
		r6AssertDependenciesContain(t, deps, `App\Foo`)
		r6AssertDependenciesAbsent(t, deps,
			`Vendor\C`, "PHP_VERSION_ID", "App\\PHP_VERSION_ID",
			"__DIR__", "__FILE__", "__LINE__", "App\\__DIR__", "App\\__FILE__", "App\\__LINE__",
			"ProseBar", "ProseBaz", "StringClass", "StringMember",
			"HeredocClass", "CommentClass", "BlockClass",
			"callback", "definitions", "factory", "data",
		)
	})

	t.Run("magic constants and reserved keywords", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace App;
function run($x) {
    $a = __DIR__ . __FILE__;
    $b = __LINE__ + 1;
    $c = $x instanceof Foo;
    $d = $x instanceof self;
    $e = true;
    $f = false;
    $g = null;
    return [$a, $b, $c, $d, $e, $f, $g];
}
`)
		r6AssertDependenciesContain(t, deps, `App\Foo`)
		r6AssertDependenciesAbsent(t, deps,
			"__DIR__", "__FILE__", "__LINE__", "App\\__DIR__", "App\\__FILE__", "App\\__LINE__",
			"self", "static", "parent", "instanceof", "true", "false", "null",
			"App\\self", "App\\static", "App\\parent",
		)
	})

	t.Run("malformed lexical tokens and expression fragments", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace Other;
function helper(): void {}
function run($data, $i) {
    namespace ; \ helper();
    $y = str_repeat($data{($i + 1);
}
`)
		for _, dep := range deps {
			if strings.Contains(dep, ";") || strings.Contains(dep, "namespace;") {
				t.Errorf("malformed lexical token leaked into dependencies: %q (deps=%v)", dep, deps)
			}
			for _, fragment := range []string{"$data", "$i", "$callback", "callback", "definitions", "factory", "str_repeat($data", "($i + 1)", "+ 1)"} {
				if strings.Contains(dep, fragment) {
					t.Errorf("expression fragment %q leaked into dependency %q (deps=%v)", fragment, dep, deps)
				}
			}
		}
	})
}

func TestR6PhpDocPseudoTypesAndTypedExpressionsDoNotBecomeDependencies(t *testing.T) {
	t.Run("global namespace", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
class ValidDocClass {}
interface ValidIface {}
function valid_helper(): void {}

class PseudoGlobal {
    /** @var 0|positive-int */
    public $count;
    /** @var positive-int|null */
    public $positiveCount;
    /** @var non-zero-int|null */
    public $nonZero;
    /** @var -1|positive-int */
    public $minusOne;
    /** @var never-return */
    public $never;
    /** @var false|non-falsy-string */
    public $falsy;
    /** @var 4-byte */
    public $size;
    /** @var ValidDocClass */
    public $validDoc;
    /** @var \Vendor\ValidQualified */
    public $qualified;

    /** @return \OCI-Collection */
    public function collection() {}
    /** @return \OCI-Lob|false */
    public function lob() {}
    /**
     * @param ValidDocClass $p
     * @return ValidIface
     */
    public function valid($p) {}
}

function run() {
    $a = new ValidDocClass();
    valid_helper();
    return $a;
}
`)
		r6AssertDependenciesContain(t, deps,
			`ValidDocClass`, `ValidIface`, `valid_helper`, `Vendor\ValidQualified`,
		)
		r6AssertDependenciesAbsent(t, deps,
			`0`, `positive-int`, `non-zero-int`, `-1`, `never-return`,
			`non-falsy-string`, `4-byte`, `OCI-Collection`, `OCI-Lob`, `false`, `null`,
		)
	})

	t.Run("namespaced resolved pseudo types", func(t *testing.T) {
		deps := r6BothDependencies(t, `<?php
namespace Composer\Pcre;

class ValidDocClass {}
interface ValidIface {}
function valid_helper(): void {}

class MatchAllResult {
    /** @var 0|positive-int */
    public $count;
    /** @var positive-int|null */
    public $positiveCount;
    /** @var non-zero-int|null */
    public $nonZero;
    /** @var -1|positive-int */
    public $minusOne;
    /** @var never-return */
    public $never;
    /** @var false|non-falsy-string */
    public $falsy;
    /** @var 4-byte */
    public $size;
    /** @var ValidDocClass */
    public $validDoc;
    /** @var \Vendor\ValidQualified */
    public $qualified;

    /** @return \OCI-Collection */
    public function collection() {}
    /** @return \OCI-Lob|false */
    public function lob() {}
    /**
     * @param ValidDocClass $p
     * @return ValidIface
     */
    public function valid($p) {}
}

function run() {
    $a = new MatchAllResult();
    valid_helper();
    return $a;
}
`)
		r6AssertDependenciesContain(t, deps,
			`Composer\Pcre\ValidDocClass`,
			`Composer\Pcre\ValidIface`,
			`Composer\Pcre\valid_helper`,
			`Composer\Pcre\MatchAllResult`,
			`Vendor\ValidQualified`,
		)
		r6AssertDependenciesAbsent(t, deps,
			`Composer\Pcre\0`, `Composer\Pcre\positive-int`,
			`Composer\Pcre\non-zero-int`, `Composer\Pcre\-1`,
			`Composer\Pcre\never-return`, `Composer\Pcre\non-falsy-string`,
			`Composer\Pcre\4-byte`,
			`0`, `positive-int`, `non-zero-int`, `-1`, `never-return`,
			`non-falsy-string`, `4-byte`, `OCI-Collection`, `OCI-Lob`, `false`, `null`,
		)
	})
}

func TestR6ResolveWithDepsAndCollectAgreeOnFallbackCandidates(t *testing.T) {
	src := `<?php
namespace Other;
function run(): void {
    helper();
}
`
	doc, err := Parse(context.Background(), []byte(src), "r6_parity.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parse returned nil document tree")
	}
	t.Cleanup(func() { doc.Tree.Close() })

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	_, withDeps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	collected := CollectTypeDependencies(doc, symbols)
	if !reflect.DeepEqual(withDeps, collected) {
		t.Fatalf("ResolveLocalUsageTypesWithDeps = %v, CollectTypeDependencies = %v; want identical effective dependencies", withDeps, collected)
	}
	r6AssertDependenciesContain(t, withDeps, `Other\helper`, "helper")
}

type r6SymbolMetadata struct {
	returnType     string
	declaredType   string
	templateParams string
	templateArgs   string
	paramTypes     string
}

func r6MetadataSnapshot(symbols []Symbol) []r6SymbolMetadata {
	out := make([]r6SymbolMetadata, len(symbols))
	for i, s := range symbols {
		out[i] = r6SymbolMetadata{
			returnType:     s.ReturnType.String(),
			declaredType:   s.DeclaredType.String(),
			templateParams: s.TemplateParams.String(),
			templateArgs:   s.TemplateArgs,
			paramTypes:     s.ParamTypes,
		}
	}
	return out
}

func r6AssertMetadataSnapshotUnchanged(t *testing.T, originals []r6SymbolMetadata, resolved []Symbol) {
	t.Helper()
	if len(resolved) != len(originals) {
		t.Fatalf("resolved symbol count %d != original %d", len(resolved), len(originals))
	}
	for i, s := range resolved {
		want := originals[i]
		if got := s.ReturnType.String(); got != want.returnType {
			t.Errorf("symbol %s ReturnType.String() = %q, original %q", s.Name, got, want.returnType)
		}
		if got := s.DeclaredType.String(); got != want.declaredType {
			t.Errorf("symbol %s DeclaredType.String() = %q, original %q", s.Name, got, want.declaredType)
		}
		if got := s.TemplateParams.String(); got != want.templateParams {
			t.Errorf("symbol %s TemplateParams.String() = %q, original %q", s.Name, got, want.templateParams)
		}
		if s.TemplateArgs != want.templateArgs {
			t.Errorf("symbol %s TemplateArgs = %q, original %q", s.Name, s.TemplateArgs, want.templateArgs)
		}
		if s.ParamTypes != want.paramTypes {
			t.Errorf("symbol %s ParamTypes = %q, original %q", s.Name, s.ParamTypes, want.paramTypes)
		}
	}
}

func r6AssertTopLevelClassNamesExclude(t *testing.T, symbols []Symbol, forbidden ...string) {
	t.Helper()
	blocked := make(map[string]struct{}, len(forbidden)*2)
	for _, name := range forbidden {
		blocked[strings.TrimPrefix(name, `\`)] = struct{}{}
		blocked[name] = struct{}{}
	}
	for _, s := range symbols {
		checks := []struct {
			label string
			typ   Type
		}{
			{"ReturnType", s.ReturnType},
			{"DeclaredType", s.DeclaredType},
		}
		for _, check := range checks {
			for _, got := range check.typ.TopLevelClassNames() {
				if _, bad := blocked[got]; bad {
					t.Errorf("symbol %s %s TopLevelClassNames() unexpectedly exposes %q: %v", s.Name, check.label, got, check.typ.TopLevelClassNames())
					continue
				}
				if _, bad := blocked[strings.TrimPrefix(got, `\`)]; bad {
					t.Errorf("symbol %s %s TopLevelClassNames() unexpectedly exposes %q: %v", s.Name, check.label, got, check.typ.TopLevelClassNames())
				}
			}
		}
	}
}

func r6ResolveFixture(t *testing.T, src string) ([]r6SymbolMetadata, []Symbol, []string) {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), "r6_file_deps_policy.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parse returned nil document tree")
	}
	t.Cleanup(func() { doc.Tree.Close() })

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	originals := r6MetadataSnapshot(symbols)

	resolved, deps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	r6AssertDependencyShape(t, deps)
	collected := CollectTypeDependencies(doc, symbols)
	if !reflect.DeepEqual(deps, collected) {
		t.Fatalf("ResolveLocalUsageTypesWithDeps and CollectTypeDependencies disagree\n  WithDeps: %v\n  Collect:  %v", deps, collected)
	}
	return originals, resolved, deps
}

func TestR6TemplateParameterNamesExcludedFromDepsAndSanitizedMetadata(t *testing.T) {
	src := `<?php
namespace App;

/**
 * @template T of \App\BoundClass
 * @template TValue of \App\ValueBound
 * @extends ParentGeneric<\App\ParentArg>
 * @implements Iface<\App\ImplArg>
 */
class Box extends ParentGeneric implements Iface {
    /** @var TValue */
    public $value;

    /** @return T */
    public function get() {}

    /** @return Collection<T> */
    public function coll() {}

    /** @return T|\App\BoundClass */
    public function bounded() {}

    /**
     * @template U of \App\MethodBound
     * @param U $item
     * @return U
     */
    public function map($item) {}
}
`
	originals, resolved, deps := r6ResolveFixture(t, src)
	r6AssertDependenciesContain(t, deps,
		`App\BoundClass`, `App\ValueBound`,
		`App\ParentGeneric`, `App\ParentArg`,
		`App\Iface`, `App\ImplArg`,
		`App\MethodBound`, `App\Collection`,
	)
	r6AssertDependenciesAbsent(t, deps,
		"T", "TValue", "U",
		`App\T`, `App\TValue`, `App\U`,
	)
	r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
	r6AssertTopLevelClassNamesExclude(t, resolved,
		"T", "TValue", "U",
		`App\T`, `App\TValue`, `App\U`,
	)
}

func TestR6ReservedLanguageConstructsAreNotFunctionCallDependencies(t *testing.T) {
	src := `<?php
namespace App;

function run($x, $y) {
    isset($x);
    ISSET($x);
    empty($x);
    Empty($x);
    die($x);
    exit($x);
    eval($x);
    match ($x) {
        1 => helper(),
        default => 0,
    };
    match($x);
    count($x);
    sprintf('%s', $y);
    is_string($x);
    dirname($x);
    namespace\rel();
    \Lib\fn();
    helper();
    $a = if($x);
    $b = elseif($x);
    $c = function($x);
}
`
	_, _, deps := r6ResolveFixture(t, src)
	r6AssertDependenciesContain(t, deps,
		`App\count`, `count`,
		`App\sprintf`, `sprintf`,
		`App\is_string`, `is_string`,
		`App\dirname`, `dirname`,
		`App\rel`, `App\helper`, `helper`,
		`Lib\fn`,
	)

	reserved := []string{"isset", "empty", "die", "exit", "eval", "match", "if", "elseif", "function"}
	forbidden := make([]string, 0, len(reserved)*6)
	for _, name := range reserved {
		variants := []string{
			name,
			strings.ToUpper(name),
			strings.ToUpper(name[:1]) + name[1:],
		}
		for _, variant := range variants {
			forbidden = append(forbidden, variant, `App\`+variant)
		}
	}
	r6AssertDependenciesAbsent(t, deps, forbidden...)
	for _, dep := range deps {
		leaf := dep
		if idx := strings.LastIndex(leaf, `\`); idx >= 0 {
			leaf = leaf[idx+1:]
		}
		for _, name := range reserved {
			if strings.EqualFold(leaf, name) {
				t.Errorf("reserved language construct %q leaked as dependency %q (deps=%v)", name, dep, deps)
			}
		}
	}
}

func TestR6PhpDocProseAndPseudoTypeIdentifiersExcluded(t *testing.T) {
	r6AssertProseFixture := func(t *testing.T, src string, want, forbidden []string) {
		t.Helper()
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, want...)
		r6AssertDependenciesAbsent(t, deps, forbidden...)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, forbidden...)
	}

	t.Run("namespaced", func(t *testing.T) {
		src := `<?php
namespace App;

use Vendor\Imported as Alias;

class ValidDocClass {}
interface ValidIface {}

class Prose {
    /** @return array <b>PDOException</b> */
    public function htmlB() {}

    /** @return string|false <p>the value</p> */
    public function htmlP() {}

    /** @return <i>x</i> */
    public function htmlI() {}

    /** @return number|false */
    public function numberType() {}

    /** @return long */
    public function longType() {}

    /** @param long $x */
    public function longParam($x) {}

    /** @return value at specified position */
    public function valueAt() {}

    /** @return value */
    public function valueOnly() {}

    /** @var data code */
    public $dataCode;

    /** @var data length */
    public $dataLength;

    /** @var mask data */
    public $maskData;

    /** @return Collection<ValidDocClass> */
    public function collection() {}

    /** @var \Vendor\Thing|ValidIface */
    public $qualified;

    /** @return Alias */
    public function imported() {}
}
`
		want := []string{
			`App\Collection`, `App\ValidDocClass`, `App\ValidIface`,
			`Vendor\Thing`, `Vendor\Imported`,
		}
		forbidden := []string{
			"b", "p", "i", "x", "PDOException", "the",
			"number", "long", "value", "data", "mask",
			"at", "specified", "position", "code", "length",
			`App\b`, `App\p`, `App\i`, `App\x`, `App\PDOException`, `App\the`,
			`App\number`, `App\long`, `App\value`, `App\data`, `App\mask`,
			`App\at`, `App\specified`, `App\position`, `App\code`, `App\length`,
		}
		r6AssertProseFixture(t, src, want, forbidden)
	})

	t.Run("global", func(t *testing.T) {
		src := `<?php
use Vendor\Imported as Alias;

class ValidDocClass {}
interface ValidIface {}

class Prose {
    /** @return array <b>PDOException</b> */
    public function htmlB() {}

    /** @return string|false <p>the value</p> */
    public function htmlP() {}

    /** @return <i>x</i> */
    public function htmlI() {}

    /** @return number|false */
    public function numberType() {}

    /** @return long */
    public function longType() {}

    /** @param long $x */
    public function longParam($x) {}

    /** @return value at specified position */
    public function valueAt() {}

    /** @return value */
    public function valueOnly() {}

    /** @var data code */
    public $dataCode;

    /** @var data length */
    public $dataLength;

    /** @var mask data */
    public $maskData;

    /** @return Collection<ValidDocClass> */
    public function collection() {}

    /** @var \Vendor\Thing|ValidIface */
    public $qualified;

    /** @return Alias */
    public function imported() {}
}
`
		want := []string{
			"Collection", "ValidDocClass", "ValidIface",
			`Vendor\Thing`, `Vendor\Imported`,
		}
		forbidden := []string{
			"b", "p", "i", "x", "PDOException", "the",
			"number", "long", "value", "data", "mask",
			"at", "specified", "position", "code", "length",
		}
		r6AssertProseFixture(t, src, want, forbidden)
	})
}

// TestR6SanitizedTemplateMetadataStillResolvesCrossFileGenericReturn pins that
// the dependency-ineligible Builtin marking applied to sanitized symbol
// metadata must not change Pass 2 template substitution. The sanitized copy
// keeps the template spelling (`T`) and hides it from TopLevelClassNames, yet
// a receiver chain through a generic return still has to substitute the
// template argument exactly like the unsanitized symbols.
func TestR6SanitizedTemplateMetadataStillResolvesCrossFileGenericReturn(t *testing.T) {
	src := `<?php
namespace App;

/** @template T */
class Box {
    /** @var T */
    public $value;

    /** @return T */
    public function get() { return $this->value; }

    /** @param T $value */
    public function __construct($value) { $this->value = $value; }
}

class Caller {
    public function run(): void {
        $box = new Box(new \Ext\Value());
        $box->get()->hit();
    }
}
`
	doc, err := Parse(context.Background(), []byte(src), "r6_template_pass2.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("parse returned nil document tree")
	}
	t.Cleanup(func() { doc.Tree.Close() })

	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("extract symbols error: %v", err)
	}
	originals := r6MetadataSnapshot(symbols)

	sanitized, deps := ResolveLocalUsageTypesWithDeps(doc, symbols)
	r6AssertDependencyShape(t, deps)
	r6AssertDependenciesAbsent(t, deps, "T", `App\T`)
	r6AssertMetadataSnapshotUnchanged(t, originals, sanitized)
	r6AssertTopLevelClassNamesExclude(t, sanitized, "T", `App\T`)

	foundTemplateReturn := false
	for _, sym := range sanitized {
		if sym.Kind == SymbolKindMethod && strings.HasSuffix(sym.Name, "::get") {
			if got := sym.ReturnType.String(); got != "T" {
				t.Fatalf("sanitized get() ReturnType.String() = %q, want %q", got, "T")
			}
			if names := sym.ReturnType.TopLevelClassNames(); len(names) != 0 {
				t.Fatalf("sanitized get() ReturnType.TopLevelClassNames() = %v, want none for template metadata", names)
			}
			foundTemplateReturn = true
		}
	}
	if !foundTemplateReturn {
		t.Fatalf("fixture did not produce a sanitized get() method with template return metadata")
	}

	lookup := &fakeLookup{
		methods: map[string]Type{
			"ext\\value::hit": namedClassType("void"),
		},
	}

	rawResolved := ResolveUsageTypesWithNamespaceInfo(doc, symbols, lookup, nil)
	sanitizedResolved := ResolveUsageTypesWithNamespaceInfo(doc, sanitized, lookup, nil)

	rawHit := exp10HitUsages(rawResolved)
	if len(rawHit) != 1 || rawHit[0] != `Ext\Value::hit` {
		t.Fatalf("unsanitized resolution hit usages = %v, want [Ext\\Value::hit]", rawHit)
	}
	sanitizedHit := exp10HitUsages(sanitizedResolved)
	if !reflect.DeepEqual(sanitizedHit, rawHit) {
		t.Fatalf("sanitized resolution diverged from unsanitized: sanitized hit usages = %v, raw hit usages = %v\n  raw usages:       %v\n  sanitized usages: %v",
			sanitizedHit, rawHit, usageNames(rawResolved), usageNames(sanitizedResolved))
	}

	// Guard builtin semantics: a real builtin name must never become a
	// template reference just because a binding map contains its spelling.
	builtinInt := Type{Union: []Conjunct{{Members: []NamedType{{Name: "int", Builtin: true}}}}}
	if got := builtinInt.Substitute(TemplateBindings{"int": namedClassType(`App\Replaced`)}).String(); got != "int" {
		t.Fatalf("builtin int substituted as template reference: got %q, want %q", got, "int")
	}
}

// TestR6InlineAnnotationTemplateNamesExcludedFromDeps pins that template
// parameters referenced only through inline `@var`/`@phpstan-var`/`@psalm-var`
// annotations inside a method or function body never become dependencies. The
// template may be declared on the enclosing class, the enclosing method, or
// the enclosing free function; in every case the resolved template name must be
// absent while declared bounds and generic arguments remain dependencies.
func TestR6InlineAnnotationTemplateNamesExcludedFromDeps(t *testing.T) {
	check := func(t *testing.T, src string, want, forbidden []string) {
		t.Helper()
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, want...)
		r6AssertDependenciesAbsent(t, deps, forbidden...)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, forbidden...)
	}

	t.Run("class-level template in inline method body annotations", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T of \App\BoundClass
 * @template TValue of \App\ValueBound
 * @extends ParentGeneric<\App\ParentArg>
 * @implements Iface<\App\ImplArg>
 */
class Box extends ParentGeneric implements Iface {
    public function assign($raw): void {
        /** @var T $v */
        $v = $raw;
        $v->touch();
        /** @phpstan-var TValue $w */
        $w = $raw;
        $w->poke();
        /** @psalm-var self<T> $s */
        $s = $raw;
        $s->touch();
        /** @var array<T> $list */
        $list = [];
        $list->each();
    }
}
`
		check(t, src,
			[]string{
				`App\BoundClass`, `App\ValueBound`,
				`App\ParentGeneric`, `App\ParentArg`,
				`App\Iface`, `App\ImplArg`,
			},
			[]string{"T", `App\T`, "TValue", `App\TValue`},
		)
	})

	t.Run("method-level template in inline method body annotations", func(t *testing.T) {
		src := `<?php
namespace App;

class Pipeline {
    /**
     * @template R of \App\BoundClass
     * @param \App\InputItem $first
     */
    public function process($first): void {
        /** @var self<R> $self */
        $self = $this;
        $self->send();
        /** @var array<R> $rows */
        $rows = [];
        $rows->each();
        /** @phpstan-var R $single */
        $single = $first;
        $single->send();
        /** @psalm-var R $second */
        $second = $first;
        $second->send();
    }

    /**
     * @phpstan-template RP of \App\PhpstanBound
     * @psalm-template RS of \App\PsalmBound
     * @param \App\Item $items
     */
    public function variants($items): void {
        /** @var RP $p */
        $p = $items;
        $p->send();
        /** @var RS $s */
        $s = $items;
        $s->send();
    }
}
`
		check(t, src,
			[]string{`App\BoundClass`, `App\InputItem`, `App\Item`, `App\PhpstanBound`, `App\PsalmBound`},
			[]string{"R", `App\R`, "RP", `App\RP`, "RS", `App\RS`},
		)
	})

	t.Run("function-level template in inline function body annotations", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template Tk
 * @template Tv of \App\ValueBound
 * @phpstan-template Tp of \App\PhpstanBound
 * @psalm-template Ts of \App\PsalmBound
 * @param \App\InputItem $input
 */
function pair($input) {
    /** @var array<Tk, Tv> $map */
    $map = [];
    $map->each();
    /** @var Tp $p */
    $p = $input;
    $p->send();
    /** @var Ts $s */
    $s = $input;
    $s->send();
    /** @phpstan-var Tk $k */
    $k = $input;
    $k->send();
    /** @psalm-var Tv $v */
    $v = $input;
    $v->send();
}
`
		check(t, src,
			[]string{`App\ValueBound`, `App\PhpstanBound`, `App\PsalmBound`, `App\InputItem`},
			[]string{"Tk", `App\Tk`, "Tv", `App\Tv`, "Tp", `App\Tp`, "Ts", `App\Ts`},
		)
	})
}

// TestR6ResolverDependencyNamesFilteredByExclusions pins that the names the
// local resolver consults while inferring receivers are only dependencies when
// a declaration lookup could actually resolve them. A receiver typed with a
// class template parameter, or with a name that only reached metadata through
// PHPDoc prose, must not leak into dependencies while real class targets do
// stay.
func TestR6ResolverDependencyNamesFilteredByExclusions(t *testing.T) {
	t.Run("template return receiver does not leak bare template name", func(t *testing.T) {
		src := `<?php
namespace App;

class Helper {
    public function work(): void {}
}

class ValidThing {
    public function foo(): void {}
}

/** @template T of \App\BoundClass */
class Registry {
    /** @var \App\ValidThing */
    public $thing;

    /** @return T */
    public static function get() {}

    public function useIt(): void {
        $x = static::get();
        $x->foo();
        $h = new Helper();
        $h->work();
    }
}
`
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, `App\ValidThing`, `App\Helper`, `App\BoundClass`)
		r6AssertDependenciesAbsent(t, deps, "T", `App\T`)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, "T", `App\T`)
	})

	t.Run("prose property receiver does not leak prose name", func(t *testing.T) {
		src := `<?php
namespace App;

class ValidThing {
    public function foo(): void {}
}

class Holder {
    /** @var data */
    public $p;

    /** @var ValidThing */
    public $valid;

    public function useIt(): void {
        $x = $this->p;
        $x->foo();
        $y = $this->valid;
        $y->foo();
    }
}
`
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, `App\ValidThing`)
		r6AssertDependenciesAbsent(t, deps, "data", `App\data`)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, "data", `App\data`)
	})
}

// TestR6InlineAndResolverDependencyGuardsRetainRealTargets is the negative
// guard for the inline/template/resolver filtering: real class references from
// inline annotations, code, template bounds, generic arguments and function
// calls must stay dependencies, and symbol metadata strings must be unchanged
// by resolution and sanitization.
func TestR6InlineAndResolverDependencyGuardsRetainRealTargets(t *testing.T) {
	src := `<?php
namespace App;

class Helper {
    public function work(): void {}
}

/** @template T of \App\BoundClass */
class Guard {
    /** @var Collection<\App\ParamArg> */
    public $items;

    /**
     * @template R of \App\MethodBound
     * @param \App\CallArg $call
     */
    public function run($call): void {
        /** @var RealThing $real */
        $real = $call;
        $real->touch();
        /** @var array<R> $rows */
        $rows = [];
        $rows->each();
        $made = new Helper();
        $made->work();
        helper();
    }
}
`
	originals, resolved, deps := r6ResolveFixture(t, src)
	r6AssertDependenciesContain(t, deps,
		`App\BoundClass`,
		`App\Collection`, `App\ParamArg`,
		`App\MethodBound`, `App\CallArg`,
		`App\RealThing`,
		`App\Helper`, `App\helper`, "helper",
	)
	r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
	r6AssertTopLevelClassNamesExclude(t, resolved, "T", `App\T`, "R", `App\R`)
}

// TestR6PropertyDocblockTemplateNamesExcludedFromDepsAndSanitizedMetadata pins
// that a property-scoped `@template` declaration in the property's own docblock
// scopes that property's `@var` metadata exactly like class, method and
// function template declarations scope theirs. The fixture mirrors the vendor
// Mockery shape (`/** @template TExpected @var TExpected */ protected
// $_expected = null;`), where the extractor keeps DeclaredType = TExpected on
// the property symbol. The resolved template name must never enter
// dependencies, sanitized metadata must hide it from TopLevelClassNames, and
// the stored DeclaredType spelling must stay byte-for-byte identical while real
// class references from the same fixture remain dependencies.
func TestR6PropertyDocblockTemplateNamesExcludedFromDepsAndSanitizedMetadata(t *testing.T) {
	check := func(t *testing.T, src string, wantProps map[string]string, want, forbidden []string) {
		t.Helper()
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, want...)
		r6AssertDependenciesAbsent(t, deps, forbidden...)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, forbidden...)

		for propSymbol, wantDeclared := range wantProps {
			found := false
			for i, sym := range resolved {
				if sym.Kind != SymbolKindProperty || sym.Name != propSymbol {
					continue
				}
				found = true
				if got := originals[i].declaredType; got != wantDeclared {
					t.Errorf("fixture property %s original DeclaredType = %q, want %q", propSymbol, got, wantDeclared)
				}
				if got := sym.DeclaredType.String(); got != wantDeclared {
					t.Errorf("sanitized property %s DeclaredType.String() = %q, want %q (sanitizer must not change stored spelling)", propSymbol, got, wantDeclared)
				}
			}
			if !found {
				t.Errorf("fixture did not extract property symbol %q", propSymbol)
			}
		}
	}

	t.Run("namespaced single-line property docblock", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template T of \App\BoundClass
 * @extends ParentGeneric<\App\ParentArg>
 * @implements Iface<\App\ImplArg>
 */
class MockeryStyle extends ParentGeneric implements Iface {
    /** @template TExpected @var TExpected */
    protected $_expected = null;

    /** @var Collection<\App\ParamArg> */
    public $valid;

    /** @var T */
    public $classTemplate;

    public DeclaredNative $decl;

    public function useIt(): void {
        $x = $this->_expected;
        $x->hit();
        $y = new RealTarget();
        $y->work();
    }
}
`
		check(t, src,
			map[string]string{`App\MockeryStyle::$_expected`: "TExpected"},
			[]string{
				`App\BoundClass`,
				`App\ParentGeneric`, `App\ParentArg`,
				`App\Iface`, `App\ImplArg`,
				`App\Collection`, `App\ParamArg`,
				`App\DeclaredNative`,
				`App\RealTarget`,
			},
			[]string{"TExpected", `App\TExpected`, "T", `App\T`},
		)
	})

	t.Run("global property docblock template variants", func(t *testing.T) {
		src := `<?php

/**
 * @template T of \BoundClass
 */
class MatcherAbstract {
    /** @template TExpected @var TExpected */
    protected $_expected = null;

    /**
     * @phpstan-template TPhpstan of \PhpstanBound
     * @var TPhpstan
     */
    protected $phpstan;

    /**
     * @psalm-template TPsalm of \PsalmBound
     * @var TPsalm
     */
    protected $psalm;

    /**
     * @template TArg
     * @var Collection<TArg>
     */
    protected $generic;

    /** @var T */
    protected $classTemplate;

    /** @var ValidThing */
    protected $valid;
}
`
		check(t, src,
			map[string]string{
				`MatcherAbstract::$_expected`: "TExpected",
				`MatcherAbstract::$phpstan`:   "TPhpstan",
				`MatcherAbstract::$psalm`:     "TPsalm",
				`MatcherAbstract::$generic`:   "Collection<TArg>",
			},
			[]string{
				`BoundClass`,
				`PhpstanBound`, `PsalmBound`,
				`Collection`, `ValidThing`,
			},
			[]string{
				"TExpected", `App\TExpected`,
				"TPhpstan", `App\TPhpstan`,
				"TPsalm", `App\TPsalm`,
				"TArg", `App\TArg`,
				"T", `App\T`,
			},
		)
	})
}

// TestR6PromotedConstructorPropertyTemplateNamesExcludedFromDepsAndSanitizedMetadata
// pins that template parameters declared on a constructor docblock or on an
// inline promoted-parameter docblock scope the promoted property symbol. The
// stored DeclaredType spelling must stay exactly `T`/`Tp`, template names must
// never enter dependencies or remain visible to TopLevelClassNames, and real
// bounds, generic arguments and class targets must stay dependencies.
func TestR6PromotedConstructorPropertyTemplateNamesExcludedFromDepsAndSanitizedMetadata(t *testing.T) {
	check := func(t *testing.T, src string, wantProps map[string]string, want, forbidden []string) {
		t.Helper()
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps, want...)
		r6AssertDependenciesAbsent(t, deps, forbidden...)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, forbidden...)

		for propSymbol, wantDeclared := range wantProps {
			found := false
			for i, sym := range resolved {
				if sym.Kind != SymbolKindProperty || sym.Name != propSymbol {
					continue
				}
				found = true
				if got := originals[i].declaredType; got != wantDeclared {
					t.Errorf("fixture property %s original DeclaredType = %q, want %q", propSymbol, got, wantDeclared)
				}
				if got := sym.DeclaredType.String(); got != wantDeclared {
					t.Errorf("sanitized property %s DeclaredType.String() = %q, want %q (sanitizer must not change stored spelling)", propSymbol, got, wantDeclared)
				}
			}
			if !found {
				t.Errorf("fixture did not extract property symbol %q", propSymbol)
			}
		}
	}

	t.Run("namespaced constructor docblock template scopes promoted property", func(t *testing.T) {
		src := `<?php
namespace App;

class Promoted {
    /**
     * @template T of \App\Bound
     * @param T $x
     */
    public function __construct(protected $x) {}

    /** @var Collection<\App\Arg> */
    public $valid;

    public DeclaredNative $decl;

    public function useIt(): void {
        $x = $this->valid;
        $x->hit();
        $y = new RealTarget();
        $y->work();
    }
}
`
		check(t, src,
			map[string]string{`App\Promoted::$x`: "T"},
			[]string{
				`App\Bound`,
				`App\Collection`, `App\Arg`,
				`App\DeclaredNative`,
				`App\RealTarget`,
			},
			[]string{"T", `App\T`},
		)
	})

	t.Run("namespaced inline var promoted parameter inherits constructor template", func(t *testing.T) {
		src := `<?php
namespace App;

class InlinePromoted {
    /**
     * @template T of \App\Bound
     * @param T $x
     */
    public function __construct(
        /** @var T */
        protected $x,
        protected DeclaredNative $native
    ) {}

    /** @var Collection<\App\Arg> */
    public $valid;

    /** @var \App\RealTarget */
    public $target;

    public function useIt(): void {
        $helper = new Helper();
        $helper->work();
    }
}
`
		check(t, src,
			map[string]string{`App\InlinePromoted::$x`: "T"},
			[]string{
				`App\Bound`,
				`App\Collection`, `App\Arg`,
				`App\DeclaredNative`,
				`App\RealTarget`, `App\Helper`,
			},
			[]string{"T", `App\T`},
		)
	})

	t.Run("namespaced inline promoted template docblock scopes promoted property", func(t *testing.T) {
		src := `<?php
namespace App;

class InlineTemplatePromoted {
    public function __construct(
        /** @template Tp @var Tp */
        protected $x,
        /** @var Collection<\App\Arg> */
        protected $valid
    ) {}

    /** @var \App\RealTarget */
    public $target;

    public function useIt(): void {
        $helper = new Helper();
        $helper->work();
    }
}
`
		check(t, src,
			map[string]string{`App\InlineTemplatePromoted::$x`: "Tp"},
			[]string{
				`App\Collection`, `App\Arg`,
				`App\RealTarget`, `App\Helper`,
			},
			[]string{"Tp", `App\Tp`},
		)
	})

	t.Run("global promoted template variants retain native and real targets", func(t *testing.T) {
		src := `<?php

class PromotedVariants {
    public function __construct(
        /**
         * @phpstan-template TPhpstan of \PhpstanBound
         * @var TPhpstan
         */
        protected $phpstan,
        /**
         * @psalm-template TPsalm of \PsalmBound
         * @var TPsalm
         */
        protected $psalm,
        protected DeclaredNative $native
    ) {}

    /** @var Collection<\Arg> */
    public $valid;

    /** @var ValidThing */
    public $thing;

    public function useIt(): void {
        $helper = new Helper();
        $helper->work();
    }
}
`
		check(t, src,
			map[string]string{
				`PromotedVariants::$phpstan`: "TPhpstan",
				`PromotedVariants::$psalm`:   "TPsalm",
				`PromotedVariants::$native`:  "DeclaredNative",
			},
			[]string{
				`PhpstanBound`, `PsalmBound`,
				`DeclaredNative`,
				`Collection`, `Arg`, `ValidThing`, `Helper`,
			},
			[]string{
				"TPhpstan", `App\TPhpstan`,
				"TPsalm", `App\TPsalm`,
			},
		)
	})
}

// TestR6ClosureAndNestedFunctionTemplateScopeRules pins the documented scope
// rules for inline annotations: closures are transparent, so an annotation
// inside a closure still sees the enclosing method template, while a nested
// named function is an independent named scope that does not inherit the outer
// method template (its `@var TM` resolves to `App\TM` and stays a dependency)
// though class-level templates remain visible.
func TestR6ClosureAndNestedFunctionTemplateScopeRules(t *testing.T) {
	t.Run("closure inherits enclosing method template", func(t *testing.T) {
		src := `<?php
namespace App;

class ClosureScope {
    /** @var \App\RealTarget */
    public $target;

    /**
     * @template TM of \App\MethodBound
     * @param \App\CallArg $input
     */
    public function run($input): void {
        $closure = function () use ($input) {
            /** @var TM $inner */
            $inner = $input;
            $inner->touch();
            /** @var \App\ClosureTarget $real */
            $real = $input;
            $real->work();
        };
        $closure();
    }
}
`
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps,
			`App\MethodBound`, `App\CallArg`, `App\RealTarget`, `App\ClosureTarget`,
		)
		r6AssertDependenciesAbsent(t, deps, "TM", `App\TM`)
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, "TM", `App\TM`)
	})

	t.Run("nested named function isolates method template but sees class template", func(t *testing.T) {
		src := `<?php
namespace App;

/**
 * @template TC of \App\ClassBound
 */
class NestedFunctionScope {
    /** @var \App\RealTarget */
    public $target;

    /**
     * @template TM of \App\MethodBound
     * @param \App\CallArg $input
     */
    public function run($input): void {
        function nestedInMethod($arg) {
            /** @var TM $methodTemplate */
            $methodTemplate = $arg;
            $methodTemplate->touch();
            /** @var TC $classTemplate */
            $classTemplate = $arg;
            $classTemplate->touch();
            /** @var NestedRealTarget $real */
            $real = $arg;
            $real->work();
        }
        nestedInMethod($input);
    }
}
`
		originals, resolved, deps := r6ResolveFixture(t, src)
		r6AssertDependenciesContain(t, deps,
			`App\ClassBound`, `App\MethodBound`, `App\CallArg`, `App\RealTarget`,
			`App\TM`, `App\NestedRealTarget`,
		)
		r6AssertDependenciesAbsent(t, deps, "TC", `App\TC`, "TM")
		r6AssertMetadataSnapshotUnchanged(t, originals, resolved)
		r6AssertTopLevelClassNamesExclude(t, resolved, "TC", `App\TC`, "TM", `App\TM`)
	})
}
