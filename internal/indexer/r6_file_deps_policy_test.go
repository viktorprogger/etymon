package indexer

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func r6IndexerContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestR6FileDepsPolicyPersistedAndIncrementalParity pins the persisted
// file_deps policy and parity between the initial Pass 1/Pass 2 scan,
// ReindexFile, and ReindexFileContent for the same content.
func TestR6FileDepsPolicyPersistedAndIncrementalParity(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Decl.php", `<?php
namespace App;
class Base {}
interface Iface {}
trait TraitA {}
trait TraitB {}
class RemoteA {
    public function first(): void {}
}
function helper(): void {}
`)

	consumerSrc := `<?php
namespace App;

use Vendor\Thing as Alias;
use function Vendor\fn as f;
use const Vendor\C;

class Consumer extends Base implements Iface {
    use TraitA, TraitB {
        TraitB::foo insteadof TraitA;
        TraitA::foo as bar;
    }

    /** @var Collection<Item> */
    public $items;

    public function native(ParamType $p): RetType {
        $a = new RemoteA();
        $a->first();
        $callback = [new Alias()];
        $callback[0];
        $definitions['factory'];
        $o = $p;
        $o->__construct();
        $o->count();
        $o->is_string();
        $o->get();
        C::member();
        C::$prop;
        Foo::CONST;
        Foo::class;
        E::CASE;
        $b = helper();
        $c = f();
        \Lib\qualified();
        $d = new \PDO();
        $e = new \External\Thing();
        \External\fn();
        $n = count($callback) + PHP_VERSION_ID;
        $s = 'StringClass count';
        $h = <<<TXT
HeredocClass is_string
TXT;
        // CommentClass
        echo __DIR__;
        return $a;
    }
}
`
	consumerPath := writePHPFile(t, dir, "Consumer.php", consumerSrc)

	idx := newCrossFileIndexer(t, dir)

	want := []string{
		"App\\Base",
		"App\\C",
		"App\\Collection",
		"App\\E",
		"App\\Foo",
		"App\\Iface",
		"App\\Item",
		"App\\ParamType",
		"App\\RemoteA",
		"App\\RetType",
		"App\\TraitA",
		"App\\TraitB",
		"App\\count",
		"App\\helper",
		"External\\Thing",
		"External\\fn",
		"Lib\\qualified",
		"PDO",
		"Vendor\\Thing",
		"Vendor\\fn",
		"count",
		"helper",
	}
	sort.Strings(want)

	forbidden := []string{
		"__construct", "first", "is_string", "get",
		"member", "prop", "foo", "bar",
		"items", "callback", "definitions", "factory",
		"PHP_VERSION_ID", "App\\PHP_VERSION_ID",
		"Vendor\\C", "StringClass", "HeredocClass", "CommentClass",
		"__DIR__", "App\\__DIR__",
		"App\\RemoteA::__construct", "App\\C::member", "App\\Foo::CONST", "App\\E::CASE",
	}

	check := func(label string, deps []string) {
		t.Helper()
		if !sort.StringsAreSorted(deps) {
			t.Errorf("%s: FileDependencies not sorted: %v", label, deps)
		}
		if len(deps) != len(want) || !reflect.DeepEqual(deps, want) {
			t.Errorf("%s: FileDependencies = %v, want %v", label, deps, want)
		}
		for _, bad := range forbidden {
			if r6IndexerContains(deps, bad) {
				t.Errorf("%s: FileDependencies unexpectedly contains noise %q: %v", label, bad, deps)
			}
		}
	}

	initial, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies after initial index failed: %v", err)
	}
	check("initial", initial)

	if err := idx.ReindexFile(consumerPath); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	afterReindex, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies after ReindexFile failed: %v", err)
	}
	check("ReindexFile", afterReindex)

	if err := idx.ReindexFileContent(consumerPath, []byte(consumerSrc)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	afterContent, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies after ReindexFileContent failed: %v", err)
	}
	check("ReindexFileContent", afterContent)

	if !reflect.DeepEqual(initial, afterReindex) || !reflect.DeepEqual(initial, afterContent) {
		t.Errorf("initial/reindex/content dependency parity broken: initial=%v reindex=%v content=%v",
			initial, afterReindex, afterContent)
	}
}

func r6IndexerValidQualifiedSegment(segment string) bool {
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

func r6IndexerAssertDependencyShape(t *testing.T, label string, deps []string) {
	t.Helper()
	if !sort.StringsAreSorted(deps) {
		t.Errorf("%s: FileDependencies not sorted: %v", label, deps)
	}
	for _, dep := range deps {
		if dep == "" || strings.TrimSpace(dep) != dep {
			t.Errorf("%s: dependency %q is empty or has surrounding whitespace: %v", label, dep, deps)
			continue
		}
		if strings.Contains(dep, "::") {
			t.Errorf("%s: dependency %q contains a member separator: %v", label, dep, deps)
		}
		name := strings.TrimPrefix(dep, `\`)
		for _, segment := range strings.Split(name, `\`) {
			if !r6IndexerValidQualifiedSegment(segment) {
				t.Errorf("%s: dependency %q has invalid identifier segment %q (deps=%v)", label, dep, segment, deps)
			}
		}
	}
}

func r6IndexerAssertDependencies(t *testing.T, label string, deps, want, forbidden []string) {
	t.Helper()
	r6IndexerAssertDependencyShape(t, label, deps)
	for _, w := range want {
		if !r6IndexerContains(deps, w) {
			t.Errorf("%s: FileDependencies %v missing valid dependency %q", label, deps, w)
		}
	}
	for _, bad := range forbidden {
		if r6IndexerContains(deps, bad) {
			t.Errorf("%s: FileDependencies unexpectedly contains invalid dependency %q: %v", label, bad, deps)
		}
	}
}

func r6IndexerAssertSymbolAndUsages(t *testing.T, idx *Indexer, path string, wantSymbols, wantUsages []string) {
	t.Helper()
	symbols, err := idx.storage.GetSymbolsByFile(path)
	if err != nil {
		t.Fatalf("GetSymbolsByFile failed: %v", err)
	}
	symbolNames := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		symbolNames = append(symbolNames, symbol.Name)
	}
	for _, want := range wantSymbols {
		if !r6IndexerContains(symbolNames, want) {
			t.Errorf("symbols %v missing %q", symbolNames, want)
		}
	}

	classSymbols, err := idx.FindSymbolsByFile(path)
	if err != nil {
		t.Fatalf("FindSymbolsByFile failed: %v", err)
	}
	classSymbolNames := make([]string, 0, len(classSymbols))
	for _, symbol := range classSymbols {
		classSymbolNames = append(classSymbolNames, symbol.Name)
	}
	for _, want := range wantSymbols {
		if strings.Contains(want, "::") {
			continue
		}
		if !r6IndexerContains(classSymbolNames, want) {
			t.Errorf("class/interface symbols %v missing %q", classSymbolNames, want)
		}
	}

	usages, err := idx.FindUsagesByFile(path)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	if len(usages) == 0 {
		t.Errorf("expected valid usages from %s to remain indexed, got none", path)
	}
	usageSymbolNames := make([]string, 0, len(usages))
	for _, usage := range usages {
		usageSymbolNames = append(usageSymbolNames, usage.SymbolName)
	}
	for _, want := range wantUsages {
		if !r6IndexerContains(usageSymbolNames, want) {
			t.Errorf("usages %v missing %q", usageSymbolNames, want)
		}
	}
}

// TestR6IndexerPhpDocPseudoTypesDoNotLeakIntoFileDeps pins that PHPDoc
// pseudo-types and typed-expression fragments never reach persisted file_deps
// through symbol metadata, in either global or namespaced contexts, while
// genuine class/function dependencies, declarations and usages are retained.
func TestR6IndexerPhpDocPseudoTypesDoNotLeakIntoFileDeps(t *testing.T) {
	t.Run("global namespace", func(t *testing.T) {
		dir := t.TempDir()
		src := `<?php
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
    /** @var \OCI-Collection */
    public $collection;
    /** @var \OCI-Lob|false */
    public $lob;
    /** @var ValidDocClass */
    public $validDoc;
    /** @var \Vendor\ValidQualified */
    public $qualified;

    /** @return \OCI-Collection */
    public function ociCollection() {}
    /** @return \OCI-Lob|false */
    public function ociLob() {}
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
`
		path := writePHPFile(t, dir, "PseudoGlobal.php", src)
		idx := newCrossFileIndexer(t, dir)

		want := []string{
			"ValidDocClass",
			"ValidIface",
			"valid_helper",
			"Vendor\\ValidQualified",
		}
		forbidden := []string{
			"0", "positive-int", "non-zero-int", "-1", "never-return",
			"non-falsy-string", "4-byte", "OCI-Collection", "OCI-Lob",
		}
		check := func(label string) {
			t.Helper()
			deps, err := idx.FileDependencies(path)
			if err != nil {
				t.Fatalf("%s: FileDependencies failed: %v", label, err)
			}
			storeDeps, err := idx.storage.FileDependencies(path)
			if err != nil {
				t.Fatalf("%s: storage.FileDependencies failed: %v", label, err)
			}
			if !reflect.DeepEqual(deps, storeDeps) {
				t.Errorf("%s: idx.FileDependencies = %v, storage.FileDependencies = %v", label, deps, storeDeps)
			}
			r6IndexerAssertDependencies(t, label, deps, want, forbidden)
		}

		check("initial")
		if err := idx.ReindexFile(path); err != nil {
			t.Fatalf("ReindexFile failed: %v", err)
		}
		check("ReindexFile")
		if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
			t.Fatalf("ReindexFileContent failed: %v", err)
		}
		check("ReindexFileContent")

		r6IndexerAssertSymbolAndUsages(t, idx, path,
			[]string{"PseudoGlobal", "PseudoGlobal::$count"},
			[]string{"ValidDocClass", "valid_helper", "Vendor\\ValidQualified"},
		)
	})

	t.Run("namespaced resolved pseudo types", func(t *testing.T) {
		dir := t.TempDir()
		src := `<?php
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
    /** @var \OCI-Collection */
    public $collection;
    /** @var \OCI-Lob|false */
    public $lob;
    /** @var ValidDocClass */
    public $validDoc;
    /** @var \Vendor\ValidQualified */
    public $qualified;

    /** @return \OCI-Collection */
    public function ociCollection() {}
    /** @return \OCI-Lob|false */
    public function ociLob() {}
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
`
		path := writePHPFile(t, dir, "PseudoNamespaced.php", src)
		idx := newCrossFileIndexer(t, dir)

		want := []string{
			"Composer\\Pcre\\ValidDocClass",
			"Composer\\Pcre\\ValidIface",
			"Composer\\Pcre\\valid_helper",
			"Composer\\Pcre\\MatchAllResult",
			"Vendor\\ValidQualified",
		}
		forbidden := []string{
			"Composer\\Pcre\\0", "Composer\\Pcre\\positive-int",
			"Composer\\Pcre\\non-zero-int", "Composer\\Pcre\\-1",
			"Composer\\Pcre\\never-return", "Composer\\Pcre\\non-falsy-string",
			"Composer\\Pcre\\4-byte",
			"0", "positive-int", "non-zero-int", "-1", "never-return",
			"non-falsy-string", "4-byte", "OCI-Collection", "OCI-Lob",
		}
		check := func(label string) {
			t.Helper()
			deps, err := idx.FileDependencies(path)
			if err != nil {
				t.Fatalf("%s: FileDependencies failed: %v", label, err)
			}
			storeDeps, err := idx.storage.FileDependencies(path)
			if err != nil {
				t.Fatalf("%s: storage.FileDependencies failed: %v", label, err)
			}
			if !reflect.DeepEqual(deps, storeDeps) {
				t.Errorf("%s: idx.FileDependencies = %v, storage.FileDependencies = %v", label, deps, storeDeps)
			}
			r6IndexerAssertDependencies(t, label, deps, want, forbidden)
		}

		check("initial")
		if err := idx.ReindexFile(path); err != nil {
			t.Fatalf("ReindexFile failed: %v", err)
		}
		check("ReindexFile")
		if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
			t.Fatalf("ReindexFileContent failed: %v", err)
		}
		check("ReindexFileContent")

		r6IndexerAssertSymbolAndUsages(t, idx, path,
			[]string{"Composer\\Pcre\\MatchAllResult", "Composer\\Pcre\\MatchAllResult::$count"},
			[]string{"Composer\\Pcre\\MatchAllResult", "Composer\\Pcre\\valid_helper", "Vendor\\ValidQualified"},
		)
	})
}

// TestR6MemberOnlyFileDepsEmptyForIncrementalParity isolates a consumer whose
// only references are unresolved members and locals: no member/local name may
// be persisted, and every indexing path must agree on the empty dependency set.
func TestR6MemberOnlyFileDepsEmptyForIncrementalParity(t *testing.T) {
	dir := t.TempDir()
	consumerSrc := `<?php
namespace App;
function probe($obj, $localOnly): void {
    $obj->member();
    $obj->count();
    $obj->is_string();
    $obj->__construct();
    $obj->get();
    $localOnly = $obj;
}
`
	consumerPath := writePHPFile(t, dir, "MemberOnly.php", consumerSrc)
	idx := newCrossFileIndexer(t, dir)

	checkEmpty := func(label string) {
		t.Helper()
		deps, err := idx.FileDependencies(consumerPath)
		if err != nil {
			t.Fatalf("%s: FileDependencies failed: %v", label, err)
		}
		if len(deps) != 0 {
			t.Errorf("%s: member/local-only file persisted dependencies %v, want none", label, deps)
		}
	}

	checkEmpty("initial")
	if err := idx.ReindexFile(consumerPath); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	checkEmpty("ReindexFile")
	if err := idx.ReindexFileContent(consumerPath, []byte(consumerSrc)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	checkEmpty("ReindexFileContent")
}

type r6IndexerSymbolMetadata struct {
	returnType     string
	declaredType   string
	templateParams string
	templateArgs   string
	paramTypes     string
}

func r6IndexerSymbolKey(kind, name string) string {
	return kind + "\x00" + name
}

func r6IndexerMetadataFromSource(t *testing.T, src string) map[string]r6IndexerSymbolMetadata {
	t.Helper()
	doc, err := analysis.Parse(context.Background(), []byte(src), "r6_file_deps_policy.php")
	if err != nil {
		t.Fatalf("analysis.Parse failed: %v", err)
	}
	if doc == nil || doc.Tree == nil {
		t.Fatalf("analysis.Parse returned nil document tree")
	}
	defer doc.Tree.Close()
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("analysis.ExtractSymbols failed: %v", err)
	}
	out := make(map[string]r6IndexerSymbolMetadata)
	for _, s := range symbols {
		if s.Kind == analysis.SymbolKindUsage {
			continue
		}
		out[r6IndexerSymbolKey(string(s.Kind), s.Name)] = r6IndexerSymbolMetadata{
			returnType:     s.ReturnType.String(),
			declaredType:   s.DeclaredType.String(),
			templateParams: s.TemplateParams.String(),
			templateArgs:   s.TemplateArgs,
			paramTypes:     s.ParamTypes,
		}
	}
	return out
}

func r6IndexerAssertStoredMetadata(t *testing.T, label string, idx *Indexer, path, src string) {
	t.Helper()
	want := r6IndexerMetadataFromSource(t, src)
	stored, err := idx.storage.GetSymbolsByFile(path)
	if err != nil {
		t.Fatalf("%s: GetSymbolsByFile failed: %v", label, err)
	}
	seen := make(map[string]bool, len(stored))
	for _, sym := range stored {
		key := r6IndexerSymbolKey(sym.Kind, sym.Name)
		if seen[key] {
			t.Errorf("%s: duplicate stored symbol %s/%s", label, sym.Kind, sym.Name)
			continue
		}
		seen[key] = true
		exp, ok := want[key]
		if !ok {
			t.Errorf("%s: stored symbol %s/%s not present in analysis extraction", label, sym.Kind, sym.Name)
			continue
		}
		if sym.ReturnType != exp.returnType {
			t.Errorf("%s: stored %s ReturnType = %q, analysis original %q", label, sym.Name, sym.ReturnType, exp.returnType)
		}
		if sym.DeclaredType != exp.declaredType {
			t.Errorf("%s: stored %s DeclaredType = %q, analysis original %q", label, sym.Name, sym.DeclaredType, exp.declaredType)
		}
		if sym.TemplateParams != exp.templateParams {
			t.Errorf("%s: stored %s TemplateParams = %q, analysis original %q", label, sym.Name, sym.TemplateParams, exp.templateParams)
		}
		if sym.TemplateArgs != exp.templateArgs {
			t.Errorf("%s: stored %s TemplateArgs = %q, analysis original %q", label, sym.Name, sym.TemplateArgs, exp.templateArgs)
		}
		if sym.ParamTypes != exp.paramTypes {
			t.Errorf("%s: stored %s ParamTypes = %q, analysis original %q", label, sym.Name, sym.ParamTypes, exp.paramTypes)
		}
	}
	for key := range want {
		if !seen[key] {
			parts := strings.SplitN(key, "\x00", 2)
			t.Errorf("%s: analysis symbol %s/%s was not persisted", label, parts[0], parts[1])
		}
	}
}

func r6IndexerCheckDeps(t *testing.T, label string, idx *Indexer, path string, want, forbidden []string) []string {
	t.Helper()
	deps, err := idx.FileDependencies(path)
	if err != nil {
		t.Fatalf("%s: FileDependencies failed: %v", label, err)
	}
	storeDeps, err := idx.storage.FileDependencies(path)
	if err != nil {
		t.Fatalf("%s: storage.FileDependencies failed: %v", label, err)
	}
	if !reflect.DeepEqual(deps, storeDeps) {
		t.Errorf("%s: idx.FileDependencies = %v, storage.FileDependencies = %v", label, deps, storeDeps)
	}
	r6IndexerAssertDependencies(t, label, deps, want, forbidden)
	return deps
}

func r6IndexerAssertParity(t *testing.T, initial, afterReindex, afterContent []string) {
	t.Helper()
	if !reflect.DeepEqual(initial, afterReindex) || !reflect.DeepEqual(initial, afterContent) {
		t.Errorf("initial/reindex/content dependency parity broken: initial=%v reindex=%v content=%v",
			initial, afterReindex, afterContent)
	}
}

func TestR6IndexerTemplateParameterNamesNotPersistedInFileDeps(t *testing.T) {
	dir := t.TempDir()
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
	path := writePHPFile(t, dir, "TemplateBox.php", src)
	idx := newCrossFileIndexer(t, dir)

	want := []string{
		"App\\BoundClass",
		"App\\Collection",
		"App\\Iface",
		"App\\ImplArg",
		"App\\MethodBound",
		"App\\ParentArg",
		"App\\ParentGeneric",
		"App\\ValueBound",
	}
	forbidden := []string{
		"T", "TValue", "U",
		"App\\T", "App\\TValue", "App\\U",
	}
	check := func(label string) []string {
		t.Helper()
		deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
		r6IndexerAssertStoredMetadata(t, label, idx, path, src)
		return deps
	}

	initial := check("initial")
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	afterReindex := check("ReindexFile")
	if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	afterContent := check("ReindexFileContent")
	r6IndexerAssertParity(t, initial, afterReindex, afterContent)
}

func TestR6IndexerReservedLanguageConstructsNotPersistedInFileDeps(t *testing.T) {
	dir := t.TempDir()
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
	path := writePHPFile(t, dir, "ReservedCalls.php", src)
	idx := newCrossFileIndexer(t, dir)

	want := []string{
		"App\\count", "count",
		"App\\dirname", "dirname",
		"App\\helper", "helper",
		"App\\is_string", "is_string",
		"App\\rel",
		"App\\sprintf", "sprintf",
		"Lib\\fn",
	}
	reserved := []string{"isset", "empty", "die", "exit", "eval", "match", "if", "elseif", "function"}
	forbidden := make([]string, 0, len(reserved)*6)
	for _, name := range reserved {
		variants := []string{
			name,
			strings.ToUpper(name),
			strings.ToUpper(name[:1]) + name[1:],
		}
		for _, variant := range variants {
			forbidden = append(forbidden, variant, "App\\"+variant)
		}
	}
	check := func(label string) []string {
		t.Helper()
		deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
		for _, dep := range deps {
			leaf := dep
			if i := strings.LastIndex(leaf, `\`); i >= 0 {
				leaf = leaf[i+1:]
			}
			for _, name := range reserved {
				if strings.EqualFold(leaf, name) {
					t.Errorf("%s: reserved language construct %q leaked as dependency %q (deps=%v)", label, name, dep, deps)
				}
			}
		}
		r6IndexerAssertStoredMetadata(t, label, idx, path, src)
		return deps
	}

	initial := check("initial")
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	afterReindex := check("ReindexFile")
	if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	afterContent := check("ReindexFileContent")
	r6IndexerAssertParity(t, initial, afterReindex, afterContent)
}

func TestR6IndexerPhpDocProseIdentifiersNotPersistedInFileDeps(t *testing.T) {
	run := func(t *testing.T, src string, want, forbidden []string) {
		t.Helper()
		dir := t.TempDir()
		path := writePHPFile(t, dir, "PhpDocProse.php", src)
		idx := newCrossFileIndexer(t, dir)

		check := func(label string) []string {
			t.Helper()
			deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
			r6IndexerAssertStoredMetadata(t, label, idx, path, src)
			return deps
		}

		initial := check("initial")
		if err := idx.ReindexFile(path); err != nil {
			t.Fatalf("ReindexFile failed: %v", err)
		}
		afterReindex := check("ReindexFile")
		if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
			t.Fatalf("ReindexFileContent failed: %v", err)
		}
		afterContent := check("ReindexFileContent")
		r6IndexerAssertParity(t, initial, afterReindex, afterContent)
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
			"App\\Collection", "App\\ValidDocClass", "App\\ValidIface",
			"Vendor\\Thing", "Vendor\\Imported",
		}
		forbidden := []string{
			"b", "p", "i", "x", "PDOException", "the",
			"number", "long", "value", "data", "mask",
			"at", "specified", "position", "code", "length",
			"App\\b", "App\\p", "App\\i", "App\\x", "App\\PDOException", "App\\the",
			"App\\number", "App\\long", "App\\value", "App\\data", "App\\mask",
			"App\\at", "App\\specified", "App\\position", "App\\code", "App\\length",
		}
		run(t, src, want, forbidden)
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
			"Vendor\\Thing", "Vendor\\Imported",
		}
		forbidden := []string{
			"b", "p", "i", "x", "PDOException", "the",
			"number", "long", "value", "data", "mask",
			"at", "specified", "position", "code", "length",
		}
		run(t, src, want, forbidden)
	})
}

// TestR6IndexerSanitizedTemplateMetadataPreservesCrossFileResolution pins that
// cached sanitized Pass 1 symbols still resolve a cross-file receiver chain
// through a generic template return in every indexing path. Here Box<T> lives
// in the same file as the caller (so Pass 2 consumes its cached sanitized
// method return `T` directly), while Ext\Value::hit is declared in another
// file and supplied through the index lookup.
func TestR6IndexerSanitizedTemplateMetadataPreservesCrossFileResolution(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Value.php", `<?php
namespace Ext;
class Value {
    public function hit(): void {}
}
`)
	callerSrc := `<?php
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
	callerPath := writePHPFile(t, dir, "Caller.php", callerSrc)
	idx := newCrossFileIndexer(t, dir)

	check := func(label string) []string {
		t.Helper()
		names := usageNames(t, idx, callerPath)
		if !containsName(names, `Ext\Value::hit`) {
			t.Errorf("%s: sanitized template return did not resolve cross-file Ext\\Value::hit; usages = %v", label, names)
		}
		return names
	}

	initial := check("initial")
	if err := idx.ReindexFile(callerPath); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	afterReindex := check("ReindexFile")
	if err := idx.ReindexFileContent(callerPath, []byte(callerSrc)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	afterContent := check("ReindexFileContent")

	if !reflect.DeepEqual(initial, afterReindex) || !reflect.DeepEqual(initial, afterContent) {
		t.Errorf("initial/reindex/content usage parity broken: initial=%v reindex=%v content=%v",
			initial, afterReindex, afterContent)
	}
}

// r6IndexerRunParityFixture indexes one fixture file and asserts its persisted
// file_deps policy and stored metadata across the initial scan, ReindexFile and
// ReindexFileContent.
func r6IndexerRunParityFixture(t *testing.T, filename, src string, want, forbidden []string) []string {
	t.Helper()
	dir := t.TempDir()
	path := writePHPFile(t, dir, filename, src)
	idx := newCrossFileIndexer(t, dir)

	check := func(label string) []string {
		t.Helper()
		deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
		r6IndexerAssertStoredMetadata(t, label, idx, path, src)
		return deps
	}

	initial := check("initial")
	if err := idx.ReindexFile(path); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}
	afterReindex := check("ReindexFile")
	if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
		t.Fatalf("ReindexFileContent failed: %v", err)
	}
	afterContent := check("ReindexFileContent")
	r6IndexerAssertParity(t, initial, afterReindex, afterContent)
	return initial
}

// TestR6IndexerInlineAnnotationTemplateNamesNotPersistedInFileDeps pins that
// template parameters used only through inline `@var`/`@phpstan-var`/
// `@psalm-var` annotations inside a method or function body never reach the
// persisted file_deps row, for class-level, method-level and function-level
// template declarations, while declared bounds and generic arguments persist
// and stored metadata strings stay unchanged.
func TestR6IndexerInlineAnnotationTemplateNamesNotPersistedInFileDeps(t *testing.T) {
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
		r6IndexerRunParityFixture(t, "InlineClassTemplate.php", src,
			[]string{
				"App\\BoundClass", "App\\ValueBound",
				"App\\ParentGeneric", "App\\ParentArg",
				"App\\Iface", "App\\ImplArg",
			},
			[]string{"T", "App\\T", "TValue", "App\\TValue"},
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
		r6IndexerRunParityFixture(t, "InlineMethodTemplate.php", src,
			[]string{"App\\BoundClass", "App\\InputItem", "App\\Item", "App\\PhpstanBound", "App\\PsalmBound"},
			[]string{"R", "App\\R", "RP", "App\\RP", "RS", "App\\RS"},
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
		r6IndexerRunParityFixture(t, "InlineFunctionTemplate.php", src,
			[]string{"App\\ValueBound", "App\\PhpstanBound", "App\\PsalmBound", "App\\InputItem"},
			[]string{"Tk", "App\\Tk", "Tv", "App\\Tv", "Tp", "App\\Tp", "Ts", "App\\Ts"},
		)
	})
}

// TestR6IndexerResolverDependenciesFilteredByExclusions pins that names the
// local resolver consults for receivers typed by a class template parameter or
// by PHPDoc prose never reach the persisted file_deps row, while real class
// targets consulted by the same resolution stay dependency rows.
func TestR6IndexerResolverDependenciesFilteredByExclusions(t *testing.T) {
	t.Run("template return receiver does not persist bare template name", func(t *testing.T) {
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
		r6IndexerRunParityFixture(t, "ResolverTemplateReceiver.php", src,
			[]string{"App\\ValidThing", "App\\Helper", "App\\BoundClass"},
			[]string{"T", "App\\T"},
		)
	})

	t.Run("prose property receiver does not persist prose name", func(t *testing.T) {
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
		r6IndexerRunParityFixture(t, "ResolverProseReceiver.php", src,
			[]string{"App\\ValidThing"},
			[]string{"data", "App\\data"},
		)
	})
}

// TestR6IndexerInlineAndResolverGuardsRetainRealTargets is the negative guard
// for persisted dependencies: real inline annotation references, code class
// references, template bounds, generic arguments and function calls must stay
// in file_deps and stored metadata strings must be unchanged.
func TestR6IndexerInlineAndResolverGuardsRetainRealTargets(t *testing.T) {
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
	r6IndexerRunParityFixture(t, "InlineResolverGuards.php", src,
		[]string{
			"App\\BoundClass",
			"App\\Collection", "App\\ParamArg",
			"App\\MethodBound", "App\\CallArg",
			"App\\RealThing",
			"App\\Helper", "App\\helper", "helper",
		},
		nil,
	)
}

// r6IndexerAssertStoredPropertyDeclaredType pins the persisted DeclaredType
// spelling of one property symbol: sanitization may hide dependency-ineligible
// members from TopLevelClassNames, but the stored metadata string must stay
// byte-identical to the extracted PHPDoc spelling.
func r6IndexerAssertStoredPropertyDeclaredType(t *testing.T, label string, idx *Indexer, path, symbolName, want string) {
	t.Helper()
	symbols, err := idx.storage.GetSymbolsByFile(path)
	if err != nil {
		t.Fatalf("%s: GetSymbolsByFile failed: %v", label, err)
	}
	found := false
	for _, sym := range symbols {
		if sym.Kind != string(analysis.SymbolKindProperty) || sym.Name != symbolName {
			continue
		}
		found = true
		if sym.DeclaredType != want {
			t.Errorf("%s: stored property %s DeclaredType = %q, want %q", label, symbolName, sym.DeclaredType, want)
		}
	}
	if !found {
		t.Errorf("%s: stored symbols missing property %q", label, symbolName)
	}
}

// TestR6IndexerPropertyDocblockTemplateNamesNotPersistedInFileDeps pins that a
// property-scoped `@template` declaration in the property's own docblock keeps
// the template name out of persisted file_deps for the initial scan,
// ReindexFile and ReindexFileContent, while real dependencies persist, stored
// metadata strings stay byte-identical and every indexing path agrees. The
// single-line shape mirrors vendor/mockery Matcher/MatcherAbstract.php
// (`/** @template TExpected @var TExpected */ protected $_expected = null;`).
func TestR6IndexerPropertyDocblockTemplateNamesNotPersistedInFileDeps(t *testing.T) {
	run := func(t *testing.T, filename, src string, wantProps map[string]string, want, forbidden []string) {
		t.Helper()
		dir := t.TempDir()
		path := writePHPFile(t, dir, filename, src)
		idx := newCrossFileIndexer(t, dir)

		check := func(label string) []string {
			t.Helper()
			deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
			r6IndexerAssertStoredMetadata(t, label, idx, path, src)
			for property, declaredType := range wantProps {
				r6IndexerAssertStoredPropertyDeclaredType(t, label, idx, path, property, declaredType)
			}
			return deps
		}

		initial := check("initial")
		if err := idx.ReindexFile(path); err != nil {
			t.Fatalf("ReindexFile failed: %v", err)
		}
		afterReindex := check("ReindexFile")
		if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
			t.Fatalf("ReindexFileContent failed: %v", err)
		}
		afterContent := check("ReindexFileContent")
		r6IndexerAssertParity(t, initial, afterReindex, afterContent)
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
		run(t, "PropertyTemplate.php", src,
			map[string]string{`App\MockeryStyle::$_expected`: "TExpected"},
			[]string{
				"App\\BoundClass",
				"App\\Collection", "App\\ParamArg",
				"App\\DeclaredNative",
				"App\\Iface", "App\\ImplArg",
				"App\\ParentArg", "App\\ParentGeneric",
				"App\\RealTarget",
			},
			[]string{"TExpected", "App\\TExpected", "T", "App\\T"},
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
		run(t, "MatcherAbstract.php", src,
			map[string]string{
				`MatcherAbstract::$_expected`: "TExpected",
				`MatcherAbstract::$phpstan`:   "TPhpstan",
				`MatcherAbstract::$psalm`:     "TPsalm",
				`MatcherAbstract::$generic`:   "Collection<TArg>",
			},
			[]string{
				"BoundClass",
				"PhpstanBound", "PsalmBound",
				"Collection", "ValidThing",
			},
			[]string{
				"TExpected", "App\\TExpected",
				"TPhpstan", "App\\TPhpstan",
				"TPsalm", "App\\TPsalm",
				"TArg", "App\\TArg",
				"T", "App\\T",
			},
		)
	})
}

// TestR6IndexerPromotedPropertyDocblockTemplateNamesNotPersistedInFileDeps pins
// that constructor-docblock and inline promoted-parameter template parameters
// keep their names out of persisted file_deps for the initial scan, ReindexFile
// and ReindexFileContent, while the stored promoted-property declared_type
// strings stay exactly `T`/`Tp` and valid bounds, generic arguments and class
// targets persist.
func TestR6IndexerPromotedPropertyDocblockTemplateNamesNotPersistedInFileDeps(t *testing.T) {
	run := func(t *testing.T, filename, src string, wantProps map[string]string, want, forbidden []string) {
		t.Helper()
		dir := t.TempDir()
		path := writePHPFile(t, dir, filename, src)
		idx := newCrossFileIndexer(t, dir)

		check := func(label string) []string {
			t.Helper()
			deps := r6IndexerCheckDeps(t, label, idx, path, want, forbidden)
			r6IndexerAssertStoredMetadata(t, label, idx, path, src)
			for property, declaredType := range wantProps {
				r6IndexerAssertStoredPropertyDeclaredType(t, label, idx, path, property, declaredType)
			}
			return deps
		}

		initial := check("initial")
		if err := idx.ReindexFile(path); err != nil {
			t.Fatalf("ReindexFile failed: %v", err)
		}
		afterReindex := check("ReindexFile")
		if err := idx.ReindexFileContent(path, []byte(src)); err != nil {
			t.Fatalf("ReindexFileContent failed: %v", err)
		}
		afterContent := check("ReindexFileContent")
		r6IndexerAssertParity(t, initial, afterReindex, afterContent)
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
		run(t, "PromotedCtorTemplate.php", src,
			map[string]string{`App\Promoted::$x`: "T"},
			[]string{
				"App\\Bound",
				"App\\Collection", "App\\Arg",
				"App\\DeclaredNative",
				"App\\RealTarget",
			},
			[]string{"T", "App\\T"},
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
		run(t, "PromotedInlineVarTemplate.php", src,
			map[string]string{`App\InlinePromoted::$x`: "T"},
			[]string{
				"App\\Bound",
				"App\\Collection", "App\\Arg",
				"App\\DeclaredNative",
				"App\\RealTarget", "App\\Helper",
			},
			[]string{"T", "App\\T"},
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
		run(t, "PromotedInlineTemplate.php", src,
			map[string]string{`App\InlineTemplatePromoted::$x`: "Tp"},
			[]string{
				"App\\Collection", "App\\Arg",
				"App\\RealTarget", "App\\Helper",
			},
			[]string{"Tp", "App\\Tp"},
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
		run(t, "PromotedVariants.php", src,
			map[string]string{
				`PromotedVariants::$phpstan`: "TPhpstan",
				`PromotedVariants::$psalm`:   "TPsalm",
				`PromotedVariants::$native`:  "DeclaredNative",
			},
			[]string{
				"PhpstanBound", "PsalmBound",
				"DeclaredNative",
				"Collection", "Arg", "ValidThing", "Helper",
			},
			[]string{
				"TPhpstan", "App\\TPhpstan",
				"TPsalm", "App\\TPsalm",
			},
		)
	})
}
