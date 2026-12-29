package analysis

import (
	"reflect"
	"testing"
)

// r6cAssertUsages compares the exact observable resolver output for a fixture.
func r6cAssertUsages(t *testing.T, resolved, bare, wantResolved, wantBare []string) {
	t.Helper()
	if !reflect.DeepEqual(resolved, wantResolved) {
		t.Fatalf("resolved usages = %v, want %v (bare = %v)", resolved, wantResolved, bare)
	}
	if !reflect.DeepEqual(bare, wantBare) {
		t.Fatalf("bare usages = %v, want %v (resolved = %v)", bare, wantBare, resolved)
	}
}

// WS6c item 1: non-empty-array<T> and non-empty-array<K,T> must yield the
// value type for iteration and indexing, including inside unions.
func TestR6CNonEmptyArrayElementType(t *testing.T) {
	t.Run("single argument element type", func(t *testing.T) {
		src := `<?php
namespace App;

class Item {
    public function work(): void {}
}

class Holder {
    /** @var non-empty-array<Item> */
    public $items;

    public function scan(): void {
        foreach ($this->items as $item) {
            $item->work();
        }
        $first = $this->items[0];
        $first->work();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Holder::$items",
				"App\\Item::work",
				"App\\Holder::$items",
				"App\\Item::work",
			},
			nil,
		)
	})

	t.Run("keyed element type uses value argument", func(t *testing.T) {
		src := `<?php
namespace App;

class Item {
    public function work(): void {}
}

class Holder {
    /** @var non-empty-array<string, Item> */
    public $map;

    public function scan(): void {
        foreach ($this->map as $key => $value) {
            $label = $key;
            $value->work();
        }
        $this->map['k']->work();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Holder::$map",
				"App\\Item::work",
				"App\\Holder::$map",
				"App\\Item::work",
			},
			nil,
		)
	})

	t.Run("union with array keeps element type", func(t *testing.T) {
		src := `<?php
namespace App;

class Item {
    public function work(): void {}
}

class Holder {
    /** @var array<Item>|non-empty-array<Item> */
    public $items;

    public function scan(): void {
        foreach ($this->items as $item) {
            $item->work();
        }
        $first = $this->items[0];
        $first->work();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Holder::$items",
				"App\\Item::work",
				"App\\Holder::$items",
				"App\\Item::work",
			},
			nil,
		)
	})

	t.Run("bare non-empty-array stays unknown", func(t *testing.T) {
		src := `<?php
namespace App;

class Item {
    public function work(): void {}
}

class Holder {
    /** @var non-empty-array */
    public $items;

    public function scan(): void {
        foreach ($this->items as $item) {
            $item->work();
        }
        $first = $this->items[0];
        $first->work();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Holder::$items",
				"App\\Holder::$items",
			},
			[]string{"work", "work"},
		)
	})
}

// WS6c item 2: scoped/static calls bind method and class templates from call
// arguments and substitute the return type, matching member-call behavior.
func TestR6CScopedCallTemplateBinding(t *testing.T) {
	t.Run("class scoped explicit argument overrides bound", func(t *testing.T) {
		src := `<?php
namespace App;

class Base {
    public function baseOnly(): void {}
}

class Child extends Base {
    public function childOnly(): void {}
}

class Factory {
    /**
     * @template T of \App\Base
     * @param T $x
     * @return T
     */
    public static function id(Base $x) {}
}

function run(Child $child): void {
    Factory::id($child)->baseOnly();
    Factory::id($child)->childOnly();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\base::baseonly":  namedClassType("void"),
					"app\\child::baseonly": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\base":  {"App\\Base"},
					"app\\child": {"App\\Child", "App\\Base"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\child::baseonly": {owner: "App\\Base", declared: "baseOnly"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Factory::id",
				"App\\Base::baseOnly",
				"App\\Factory::id",
				"App\\Child::childOnly",
			},
			nil,
		)
	})

	t.Run("class scoped class template binds from argument", func(t *testing.T) {
		src := `<?php
namespace App;

class Base {
    public function baseOnly(): void {}
}

class Child extends Base {
    public function childOnly(): void {}
}

/**
 * @template T of \App\Base
 */
class Factory {
    /**
     * @param T $x
     * @return T
     */
    public static function make(Base $x) {}
}

function run(Child $child): void {
    Factory::make($child)->childOnly();
    Factory::make($child)->baseOnly();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\base::baseonly":  namedClassType("void"),
					"app\\child::baseonly": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\base":  {"App\\Base"},
					"app\\child": {"App\\Child", "App\\Base"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\child::baseonly": {owner: "App\\Base", declared: "baseOnly"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Factory::make",
				"App\\Child::childOnly",
				"App\\Factory::make",
				"App\\Base::baseOnly",
			},
			nil,
		)
	})

	t.Run("class scoped unrelated explicit argument keeps own type", func(t *testing.T) {
		src := `<?php
namespace App;

class Base {
    public function baseOnly(): void {}
}

class Other {
    public function otherOnly(): void {}
}

class Factory {
    /**
     * @template T of \App\Base
     * @param T $x
     * @return T
     */
    public static function id($x) {}
}

function run(Other $other): void {
    Factory::id($other)->otherOnly();
    Factory::id($other)->baseOnly();
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Factory::id",
				"App\\Other::otherOnly",
				"App\\Factory::id",
			},
			[]string{"baseOnly"},
		)
	})

	t.Run("static relative scope binds this argument through inherited method", func(t *testing.T) {
		src := `<?php
namespace App;

class Command {
    /**
     * @template T of \App\Command
     * @param T $command
     * @return T
     */
    public static function addOption($command) {}

    public function inheritedOption(): void {}
}

class RunCommand extends Command {
    public function configure(): void {
        static::addOption($this)->inheritedOption();
    }
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\command::addoption":          ParseCanonicalType("T"),
					"app\\runcommand::addoption":       ParseCanonicalType("T"),
					"app\\command::inheritedoption":    namedClassType("void"),
					"app\\runcommand::inheritedoption": namedClassType("void"),
				},
				templates: map[string]TemplateParams{
					"app\\command::addoption": ParseTemplateParams("T=App\\Command"),
				},
				params: map[string][]CallParam{
					"app\\command::addoption": ParseCallParams("$command=T"),
				},
				ancestors: map[string][]string{
					"app\\command":    {"App\\Command"},
					"app\\runcommand": {"App\\RunCommand", "App\\Command"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\command::addoption":          {owner: "App\\Command", declared: "addOption"},
				"app\\runcommand::addoption":       {owner: "App\\Command", declared: "addOption"},
				"app\\runcommand::inheritedoption": {owner: "App\\Command", declared: "inheritedOption"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Command::addOption",
				"App\\Command::inheritedOption",
			},
			nil,
		)
	})

	t.Run("unbound template falls back to declared bound", func(t *testing.T) {
		src := `<?php
namespace App;

class Base {
    public function baseOnly(): void {}
}

class Factory {
    /**
     * @template T of \App\Base
     * @return T
     */
    public static function fallback() {}
}

function run(): void {
    Factory::fallback()->baseOnly();
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Factory::fallback",
				"App\\Base::baseOnly",
			},
			nil,
		)
	})

	t.Run("unbounded unbound template stays unknown", func(t *testing.T) {
		src := `<?php
namespace App;

class Factory {
    /**
     * @template T
     * @return T
     */
    public static function opaque() {}
}

function run(): void {
    Factory::opaque()->target();
}
`
		lookup := &fakeLookup{
			methods: map[string]Type{
				"t::target": namedClassType("void"),
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\Factory::opaque"},
			[]string{"target"},
		)
	})
}

// WS6c item 3: bounded template fallback applies to property types and
// lookup-backed calls with no template-binding argument.
func TestR6CBoundedTemplateFallback(t *testing.T) {
	t.Run("class template bound seeds property type", func(t *testing.T) {
		src := `<?php
namespace App;

class NodeDefinition {
    public function nodeOnly(): void {}
}

interface ParentNodeDefinitionInterface {
    public function append(): void;
}

/**
 * @template TParent of \App\NodeDefinition&\App\ParentNodeDefinitionInterface
 */
class ParentHost {
    /** @var TParent */
    public $parent;

    public function attach(): void {
        $this->parent->append();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\ParentHost::$parent",
				"App\\ParentNodeDefinitionInterface::append",
			},
			nil,
		)
	})

	t.Run("class template without bound keeps property unknown", func(t *testing.T) {
		src := `<?php
namespace App;

class NodeDefinition {
    public function nodeOnly(): void {}
}

interface ParentNodeDefinitionInterface {
    public function append(): void;
}

/**
 * @template TParent
 */
class ParentHost {
    /** @var TParent */
    public $parent;

    public function attach(): void {
        $this->parent->append();
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\ParentHost::$parent"},
			[]string{"append"},
		)
	})

	t.Run("lookup method bound fallback resolves returned receiver", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Finder $finder): void {
    $finder->file()->path();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\finder::file":     ParseCanonicalType("T"),
					"app\\parentfile::path": namedClassType("void"),
				},
				templates: map[string]TemplateParams{
					"app\\finder::file": ParseTemplateParams("T=App\\ParentFile"),
				},
				ancestors: map[string][]string{
					"app\\finder":     {"App\\Finder"},
					"app\\parentfile": {"App\\ParentFile"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\finder::file":     {owner: "App\\Finder", declared: "file"},
				"app\\parentfile::path": {owner: "App\\ParentFile", declared: "path"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Finder::file",
				"App\\ParentFile::path",
			},
			nil,
		)
	})

	t.Run("lookup method without bound stays conservative", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Finder $finder): void {
    $finder->file()->path();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\finder::file": ParseCanonicalType("T"),
					"t::path":           namedClassType("void"),
				},
				templates: map[string]TemplateParams{
					"app\\finder::file": ParseTemplateParams("T"),
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\finder::file": {owner: "App\\Finder", declared: "file"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\Finder::file"},
			[]string{"path"},
		)
	})
}

// WS6c item 4: union member calls collapse to an ancestor declaration only
// when a candidate owner is an ancestor of every other candidate owner and the
// declared member spellings match case-insensitively.
func TestR6CUnionMethodOwnerResolution(t *testing.T) {
	t.Run("interface ancestor collapses implementation union", func(t *testing.T) {
		src := `<?php
namespace App;

function run(?Formatter $formatter): void {
    if ($formatter === null) {
        $formatter = new PassthroughFormatter();
    }
    $formatter->format();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\formatter::format":            namedClassType("void"),
					"app\\passthroughformatter::format": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\formatter":            {"App\\Formatter"},
					"app\\passthroughformatter": {"App\\PassthroughFormatter", "App\\Formatter"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\formatter::format":            {owner: "App\\Formatter", declared: "format"},
				"app\\passthroughformatter::format": {owner: "App\\PassthroughFormatter", declared: "format"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\Formatter::format"},
			nil,
		)
	})

	t.Run("bounded template plus implementing base resolves interface", func(t *testing.T) {
		src := `<?php
namespace App;

interface SpecObjectInterface {
    public function validate(): void;
}

class SpecBaseObject implements SpecObjectInterface {
    public function validate(): void {}
}

class OpenApi extends SpecBaseObject {}

class Reader {
    /**
     * @template T of \App\SpecObjectInterface
     * @return T|OpenApi
     */
    public function read() {}
}

function run(Reader $reader): void {
    $reader->read()->validate();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\openapi::validate": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\specobjectinterface": {"App\\SpecObjectInterface"},
					"app\\specbaseobject":      {"App\\SpecBaseObject", "App\\SpecObjectInterface"},
					"app\\openapi":             {"App\\OpenApi", "App\\SpecBaseObject", "App\\SpecObjectInterface"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\openapi::validate": {owner: "App\\SpecBaseObject", declared: "validate"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{
				"App\\Reader::read",
				"App\\SpecObjectInterface::validate",
			},
			nil,
		)
	})

	t.Run("inheritance ancestor collapses case-insensitive member spelling", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Base|Child $value): void {
    $value->run();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\base::run":  namedClassType("void"),
					"app\\child::run": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\base":  {"App\\Base"},
					"app\\child": {"App\\Child", "App\\Base"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\base::run":  {owner: "App\\Base", declared: "Run"},
				"app\\child::run": {owner: "App\\Child", declared: "run"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\Base::Run"},
			nil,
		)
	})

	t.Run("trait ancestor collapses override union", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Alpha|Beta $value): void {
    $value->log();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\alpha::log": namedClassType("void"),
					"app\\beta::log":  namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\logs":  {"App\\Logs"},
					"app\\alpha": {"App\\Alpha", "App\\Logs"},
					"app\\beta":  {"App\\Beta", "App\\Alpha", "App\\Logs"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\alpha::log": {owner: "App\\Logs", declared: "log"},
				"app\\beta::log":  {owner: "App\\Beta", declared: "log"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\Logs::log"},
			nil,
		)
	})

	t.Run("three candidate owners collapse to common ancestor", func(t *testing.T) {
		src := `<?php
namespace App;

function run(RootType|MidType|LeafType $value): void {
    $value->step();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\roottype::step": namedClassType("void"),
					"app\\midtype::step":  namedClassType("void"),
					"app\\leaftype::step": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\roottype": {"App\\RootType"},
					"app\\midtype":  {"App\\MidType", "App\\RootType"},
					"app\\leaftype": {"App\\LeafType", "App\\MidType", "App\\RootType"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\roottype::step": {owner: "App\\RootType", declared: "step"},
				"app\\midtype::step":  {owner: "App\\MidType", declared: "step"},
				"app\\leaftype::step": {owner: "App\\LeafType", declared: "step"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\RootType::step"},
			nil,
		)
	})

	t.Run("sibling implementors stay bare", func(t *testing.T) {
		src := `<?php
namespace App;

function run(AlphaHandler|BetaHandler $handler): void {
    $handler->handle();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\handler::handle":      namedClassType("void"),
					"app\\alphahandler::handle": namedClassType("void"),
					"app\\betahandler::handle":  namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\handler":      {"App\\Handler"},
					"app\\alphahandler": {"App\\AlphaHandler", "App\\Handler"},
					"app\\betahandler":  {"App\\BetaHandler", "App\\Handler"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\alphahandler::handle": {owner: "App\\AlphaHandler", declared: "handle"},
				"app\\betahandler::handle":  {owner: "App\\BetaHandler", declared: "handle"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare, nil, []string{"handle"})
	})

	t.Run("builtin scalar union blocks ancestor collapse", func(t *testing.T) {
		src := `<?php
namespace App;

function run(scalar $value): void {
    if ($value) {
        $value = new StringKeyBase();
    } else {
        $value = new StringKeyChild();
    }
    $value->getKey();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\stringkeybase::getkey":  namedClassType("void"),
					"app\\stringkeychild::getkey": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\stringkeybase":  {"App\\StringKeyBase"},
					"app\\stringkeychild": {"App\\StringKeyChild", "App\\StringKeyBase"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\stringkeybase::getkey":  {owner: "App\\StringKeyBase", declared: "getKey"},
				"app\\stringkeychild::getkey": {owner: "App\\StringKeyChild", declared: "getKey"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare, nil, []string{"getKey"})
	})

	t.Run("builtin string union still allows ancestor collapse", func(t *testing.T) {
		src := `<?php
namespace App;

function run(string $value): void {
    if ($value) {
        $value = new StringKeyBase();
    } else {
        $value = new StringKeyChild();
    }
    $value->getKey();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\stringkeybase::getkey":  namedClassType("void"),
					"app\\stringkeychild::getkey": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\stringkeybase":  {"App\\StringKeyBase"},
					"app\\stringkeychild": {"App\\StringKeyChild", "App\\StringKeyBase"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\stringkeybase::getkey":  {owner: "App\\StringKeyBase", declared: "getKey"},
				"app\\stringkeychild::getkey": {owner: "App\\StringKeyChild", declared: "getKey"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare,
			[]string{"App\\StringKeyBase::getKey"},
			nil,
		)
	})

	t.Run("builtin object union blocks ancestor collapse", func(t *testing.T) {
		src := `<?php
namespace App;

function run(object $value): void {
    if ($value) {
        $value = new StringKeyBase();
    } else {
        $value = new StringKeyChild();
    }
    $value->getKey();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\stringkeybase::getkey":  namedClassType("void"),
					"app\\stringkeychild::getkey": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\stringkeybase":  {"App\\StringKeyBase"},
					"app\\stringkeychild": {"App\\StringKeyChild", "App\\StringKeyBase"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\stringkeybase::getkey":  {owner: "App\\StringKeyBase", declared: "getKey"},
				"app\\stringkeychild::getkey": {owner: "App\\StringKeyChild", declared: "getKey"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare, nil, []string{"getKey"})
	})

	t.Run("different declared member spellings stay bare", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Base|Child $value): void {
    $value->execute();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\base::execute":  namedClassType("void"),
					"app\\child::execute": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\base":  {"App\\Base"},
					"app\\child": {"App\\Child", "App\\Base"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\base::execute":  {owner: "App\\Base", declared: "execute"},
				"app\\child::execute": {owner: "App\\Child", declared: "executeAlias"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare, nil, []string{"execute"})
	})

	t.Run("ancestor lookup unavailable stays bare", func(t *testing.T) {
		src := `<?php
namespace App;

interface Contract {
    public function act(): void;
}

class Base implements Contract {
    public function act(): void {}
}

class Derived extends Base {
    public function act(): void {}
}

function run(Base|Derived $value): void {
    $value->act();
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare, nil, []string{"act"})
	})

	t.Run("unrelated ancestor graph stays bare", func(t *testing.T) {
		src := `<?php
namespace App;

function run(Base|Child $value): void {
    $value->ping();
}
`
		lookup := &tplResolutionLookup{
			fakeLookup: &fakeLookup{
				methods: map[string]Type{
					"app\\base::ping":  namedClassType("void"),
					"app\\child::ping": namedClassType("void"),
				},
				ancestors: map[string][]string{
					"app\\base":  {"App\\Base"},
					"app\\child": {"App\\Child"},
				},
			},
			methodOwners: map[string]tplMethodOwner{
				"app\\base::ping":  {owner: "App\\Base", declared: "ping"},
				"app\\child::ping": {owner: "App\\Child", declared: "ping"},
			},
		}
		resolved, bare := tplResolve(t, src, lookup)
		r6cAssertUsages(t, resolved, bare, nil, []string{"ping"})
	})
}

// WS6c item 5: conservative controls that must stay true after the fixes.
func TestR6CConservativeControls(t *testing.T) {
	t.Run("anonymous class this stays bare", func(t *testing.T) {
		src := `<?php
namespace App;

class Outer {
    public function probe(): void {}

    public function build(): void {
        $anon = new class {
            public function inner(): void {
                $this->probe();
            }
        };
    }
}
`
		resolved, bare := tplResolve(t, src, nil)
		r6cAssertUsages(t, resolved, bare, nil, []string{"probe"})
	})
}
