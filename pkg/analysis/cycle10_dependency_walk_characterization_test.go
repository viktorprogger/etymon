package analysis

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const cycle10Headers2Source = `<?php
namespace App;

use Vendor\Attr as AttrAlias;
use Vendor\ParamClass as P;

#[AttrAlias(new AttrArgClass(), label: AttrConstClass::LABEL)]
class HeaderHolder {
    #[MethodAttr(new MethodArg())]
    /**
     * @param DocParam $docParam
     * @return DocReturn
     */
    public function method(
        /** @var ParamDoc $p */
        #[ParamAttr(ParamAttrArg::VALUE)]
        P|OtherParam|null $p = new DefaultParam(DefaultArg::make(), helperDefault()),
        // HeaderCommentClass is mentioned here
        int $n = Bar::baz(),
        $u = ClosureDefault()
    ): ReturnType|OtherReturn {
        $closure = function (ClosureParam $x = new ClosureDefault2(), $y = ClosureFn()) use ($p): ClosureReturn {
            return helperInBody();
        };
        $arrow = fn(ArrowParam $a = new ArrowDefault(), $b = ArrowFn()): ArrowReturn => ArrowBody::make();
        return $closure($p);
    }
}

#[FuncAttr(FuncAttrArg::X)]
/**
 * @param FuncDocParam $p
 * @return FuncDocReturn
 */
function topLevel(
    /** @var TopParamDoc $p */
    #[TopParamAttr] TopParam|?NullableTopParam $p = new TopDefault(TopArg::make(), topFn()),
    // TopCommentClass
    int $n = TopConst::VALUE
): TopReturn|NullableTopReturn {
    return new TopBody();
}

interface HeaderInterface {
    #[IfaceMethodAttr] public function abstractMethod(
        #[IfaceParamAttr] IfaceParam|NullableIfaceParam $p = IfaceDefault::X
    ): IfaceReturn;
}

trait HeaderTrait {
    #[TraitMethodAttr] abstract public function traitAbstract(TraitParam $p = TraitDefault::X): TraitReturn;
}

class Promoted {
    public function __construct(
        /** @template TPromoted @var TPromoted */
        #[ParamAttr] public P|OtherPromoted $prop = new PropDefault(),
        // comment PromotedCommentClass
        protected readonly ?Q $q = Q::make(),
    ) {}
}
`

var cycle10Headers2Deps = []string{"App\\ArrowBody", "App\\ArrowDefault", "App\\ArrowFn", "App\\ArrowParam", "App\\ArrowReturn", "App\\AttrArgClass", "App\\AttrConstClass", "App\\Bar", "App\\ClosureDefault", "App\\ClosureDefault2", "App\\ClosureFn", "App\\ClosureParam", "App\\ClosureReturn", "App\\DefaultArg", "App\\DefaultParam", "App\\DocParam", "App\\DocReturn", "App\\FuncAttr", "App\\FuncAttrArg", "App\\FuncDocParam", "App\\FuncDocReturn", "App\\IfaceDefault", "App\\IfaceMethodAttr", "App\\IfaceParam", "App\\IfaceParamAttr", "App\\IfaceReturn", "App\\MethodArg", "App\\MethodAttr", "App\\NullableIfaceParam", "App\\NullableTopParam", "App\\NullableTopReturn", "App\\OtherParam", "App\\OtherPromoted", "App\\OtherReturn", "App\\ParamAttr", "App\\ParamAttrArg", "App\\ParamDoc", "App\\Promoted", "App\\PropDefault", "App\\Q", "App\\ReturnType", "App\\TopArg", "App\\TopBody", "App\\TopConst", "App\\TopDefault", "App\\TopParam", "App\\TopParamAttr", "App\\TopParamDoc", "App\\TopReturn", "App\\TraitDefault", "App\\TraitMethodAttr", "App\\TraitParam", "App\\TraitReturn", "App\\helperDefault", "App\\helperInBody", "App\\topFn", "ArrowFn", "ClosureDefault", "ClosureFn", "Vendor\\Attr", "Vendor\\ParamClass", "helperDefault", "helperInBody", "topFn"}

const cycle10Headers2ParseError = false

const cycle10UsesFinalSource = `<?php
namespace App;

use Vendor\Thing;
use /** @param UseCommentClass $x */
    Vendor\Commented as CommentAlias;
use Vendor\{
    /** @var GroupDocClass $g */
    GroupA,
    // GroupLineClass
    function groupFn as gf,
    const GROUP_C as GC,
    GroupB as GB
};

/** @param GroupA|Thing $x */
function consume($x) {
    return new \Vendor\Outside();
}
`

var cycle10UsesFinalDeps = []string{"Vendor\\GroupA", "Vendor\\Outside", "Vendor\\Thing"}

const cycle10UsesFinalParseError = false

const cycle10AccessFinalSource = `<?php
namespace App;

class Local {
    public $prop;
    public const C = OtherConst::X;
    public static function sm(ArgClass $a): void {}
    public function m(ArgClass $a): void {
        Foo::CONST;
        Foo::class;
        Foo::$prop;
        Foo::staticCall(ArgClass::make(), function (ClosureArg $v) { return InnerArg::go(); });
        $this->m(new MemberArg());
        $this->prop;
        $this?->m(OtherArg::x());
        $this?->prop;
        $this->{$this->m(AnotherArg::y())}(new DynamicCallArg());
        $this->$prop;
        Foo::{$name}();
        $x instanceof ConditionArg;
        $x instanceof $dynamicClass;
        ($x instanceof ParenArg) ? new CondA() : new CondB();
        Foo::BAR(new ConstArg());
        $obj->{$prefix . OtherName::x()}(NestedArg::y());
        $obj->method(...args(SpreadArg::make()));
        \GlobalCls::run(GlobalArg::make());
        self::localCall(LocalArg::make());
        static::dynamic(StaticArg::make());
        parent::parentCall(ParentArg::make());
        helperTop(helperArg());
        $fn = helperVar();
        $cb();
        call_user_func(new CallableArg());
        $obj->{new HiddenMemberClass()};
        $obj->{new HiddenMemberClass()}(new VisibleMemberArg());
        $obj->{HiddenMemberExpr::make()};
        $obj->{HiddenMemberExpr::make()}()->run(new VisibleChainArg());
        Foo::${new HiddenConstName()};
        Foo::{new HiddenCallName()}();
        Foo::{new HiddenCallName()}(new VisibleScopedArg());
        Foo::{$obj->{new HiddenDeepClass()}}(new VisibleDeepArg());
        function () { return new HiddenInClosureName(); };
    }
}
`

var cycle10AccessFinalDeps = []string{"App\\AnotherArg", "App\\ArgClass", "App\\CallableArg", "App\\ClosureArg", "App\\CondA", "App\\CondB", "App\\ConditionArg", "App\\ConstArg", "App\\DynamicCallArg", "App\\Foo", "App\\GlobalArg", "App\\HiddenInClosureName", "App\\HiddenMemberExpr", "App\\InnerArg", "App\\Local", "App\\LocalArg", "App\\MemberArg", "App\\NestedArg", "App\\OtherArg", "App\\OtherConst", "App\\OtherName", "App\\ParenArg", "App\\ParentArg", "App\\SpreadArg", "App\\StaticArg", "App\\VisibleChainArg", "App\\VisibleDeepArg", "App\\VisibleMemberArg", "App\\VisibleScopedArg", "App\\args", "App\\call_user_func", "App\\helperArg", "App\\helperTop", "App\\helperVar", "GlobalCls", "args", "call_user_func", "helperArg", "helperTop", "helperVar"}

const cycle10AccessFinalParseError = false

const cycle10ControlFinalSource = `<?php
namespace App;

/** @template TControl of \App\ControlBound */
#[ClassAttr(ClassAttrArg::X)]
class Flow {
    /** @var TControl */
    public $templateProp;

    public function run($x, $obj): void {
        if (IfCond::check()) /** @var IfCommentClass $c */ {
            new IfBody();
        } elseif (ElseIfCond::check()) {
            // ElseIfLineClass ignored
            new ElseIfBody();
        } else /** @var ElseCommentClass $e */ {
            new ElseBody();
        }

        switch (SwitchCond::make()) /** @var SwitchCommentClass $s */ {
            /** @var CaseCommentClass $c */
            case CaseVal::A:
                new CaseA();
                break;
            default:
                new CaseDefault();
        }

        $m = match (MatchCond::make()) /** @var MatchCommentClass $m */ {
            /** @var ArmCommentClass $a */
            MatchArm::V => new MatchArmBody(),
            default => new MatchDefaultBody(),
        };

        try {
            new TryBody();
        } /** @var TryExtraCommentClass $t */ catch (CatchA|CatchB $e) /** @var CatchCommentClass $c */ {
            new CatchBody();
        } /** @var FinallyExtraCommentClass $f */ finally {
            new FinallyBody();
        }

        while (WhileCond::make()) /** @var WhileCommentClass $w */ {
            new WhileBody();
        }
        do {
            new DoBody();
        } while (DoCond::check()); /** @var DoTrailingCommentClass $d */

        for (/** @var ForInitCommentClass $i */ $i = ForInit::make(); /** @var ForCondCommentClass $c */ ForCond::check(); /** @var ForUpdateCommentClass $u */ $i = ForUpdate::make()) {
            new ForBody();
        }

        foreach (/** @var ForeachIterCommentClass $it */ ForeachIter::make() as ForeachKey::K => $value) {
            new ForeachBody($value);
        }

        $assigned = /** @var AssignCommentClass $a */ new AssignValue(AssignArg::make());
        $assigned = new AssignRight();
        $augmented += /** @var AugCommentClass $g */ AugValue::make();

        $inst = $x instanceof InstClass;
        $inst2 = $x instanceof \GlobalInstClass;
        $inst3 = $x instanceof Namespace\RelativeInst;
        $inst4 = $x instanceof self;
        $inst5 = $x instanceof $obj;
        $inst6 = $x instanceof (ParenInst);
        $constExpr = ConstExprClass::VALUE + 1;

        $anon = new #[AnonAttr(AnonAttrArg::X)] class(AnonCtorArg::make()) extends AnonBase implements AnonIface {
            use AnonTrait;
            public function inside(): AnonReturn { return new AnonBody(); }
        };
    }
}

#[EnumAttr]
enum Status: string implements EnumIface {
    /** @var EnumCaseCommentClass $x */
    case Active = EnumCaseVal::ACTIVE;
    use EnumTrait;
    const E = EnumConst::X;
}

#[IfaceAttr]
interface SubIface extends ParentIface, OtherIface {
    public function method(IfaceParam $p): IfaceReturn;
}

trait HelperTrait {
    use NestedTrait {
        NestedTrait::m insteadof OtherTrait;
        OtherTrait::m as aliased;
    }
    public function traitMethod(TraitParam $p): TraitReturn { return new TraitBody(); }
}
`

var cycle10ControlFinalDeps = []string{"App\\AnonAttr", "App\\AnonAttrArg", "App\\AnonBase", "App\\AnonBody", "App\\AnonCtorArg", "App\\AnonIface", "App\\AnonReturn", "App\\AnonTrait", "App\\ArmCommentClass", "App\\AssignArg", "App\\AssignCommentClass", "App\\AssignRight", "App\\AssignValue", "App\\AugCommentClass", "App\\AugValue", "App\\CaseA", "App\\CaseCommentClass", "App\\CaseDefault", "App\\CaseVal", "App\\CatchA", "App\\CatchB", "App\\CatchBody", "App\\CatchCommentClass", "App\\ClassAttr", "App\\ClassAttrArg", "App\\ConstExprClass", "App\\ControlBound", "App\\DoBody", "App\\DoCond", "App\\DoTrailingCommentClass", "App\\ElseBody", "App\\ElseCommentClass", "App\\ElseIfBody", "App\\ElseIfCond", "App\\EnumAttr", "App\\EnumCaseCommentClass", "App\\EnumCaseVal", "App\\EnumConst", "App\\EnumIface", "App\\EnumTrait", "App\\FinallyBody", "App\\FinallyExtraCommentClass", "App\\ForBody", "App\\ForCond", "App\\ForCondCommentClass", "App\\ForInit", "App\\ForInitCommentClass", "App\\ForUpdate", "App\\ForUpdateCommentClass", "App\\ForeachBody", "App\\ForeachIter", "App\\ForeachIterCommentClass", "App\\ForeachKey", "App\\IfBody", "App\\IfCommentClass", "App\\IfCond", "App\\IfaceAttr", "App\\IfaceParam", "App\\IfaceReturn", "App\\InstClass", "App\\MatchArm", "App\\MatchArmBody", "App\\MatchCommentClass", "App\\MatchCond", "App\\MatchDefaultBody", "App\\NestedTrait", "App\\OtherIface", "App\\OtherTrait", "App\\ParentIface", "App\\RelativeInst", "App\\SwitchCommentClass", "App\\SwitchCond", "App\\TraitBody", "App\\TraitParam", "App\\TraitReturn", "App\\TryBody", "App\\TryExtraCommentClass", "App\\WhileBody", "App\\WhileCommentClass", "App\\WhileCond", "GlobalInstClass"}

const cycle10ControlFinalParseError = false

const cycle10Prose1Source = `<?php
namespace App;
class ProseHolder {
    /** @var data */
    public $dataProp;
    /** @var value at specified position */
    public $valueProp;
    /** @return number|false */
    public function numberRet() {}
    /** @return array <b>PDOException</b> */
    public function html() {}
    /** @var long */
    public $longProp;
    /** @return value */
    public function valueRet() {}
    /** @param long $x */
    public function longParam($x) {}
}
`

var cycle10Prose1Deps = []string{}

const cycle10Prose1ParseError = false

const cycle10Prose2AllSource = `<?php
namespace App;
class value {}
class ProseAllowed {
    /** @var value */
    public $declaredLower;
    /** @var data */
    public $proseData;
    /** @param data|\App\data $p */
    public function overrideParam($p): void {}
    /** @var \App\data */
    public $qualifiedData;
    /** @var proseword */
    public $stillProse;
}
`

var cycle10Prose2AllDeps = []string{"App\\data", "App\\value"}

const cycle10Prose2AllParseError = false

const cycle10Templates3Source = `<?php
namespace App;
/**
 * @template TClass of \App\ClassBound
 */
class Templates {
    /** @var TClass */
    public $classTemplate;
    /** @template TProp @var TProp */
    public $scopedProp;
    /** @var TProp */
    public $outsideProp;
    /** @var TClass|Collection<\App\ItemArg> */
    public $combo;
    /**
     * @template TParam of \App\MethodBound
     * @param TParam $p
     * @return TParam
     */
    public function methodTemplate($p) {
        /** @var TParam $v */
        $v = $p;
        $v->touch();
        /** @var TClass $c */
        $c = $p;
        $c->touch();
        $closure = function () use ($p) {
            /** @var TParam $inner */
            $inner = $p;
            $inner->send();
        };
        return $v;
    }
    /**
     * @template TCtor of \App\CtorBound
     * @param TCtor $x
     */
    public function __construct(
        /** @var TCtor */
        protected $promoted,
        /** @template TOwn @var TOwn */
        protected $promotedOwn,
        /** @var TCtor */
        public $normalParam = null,
        protected DeclaredNative $native
    ) {}
}
/**
 * @template TFunction of \App\FunctionBound
 * @param TFunction $input
 * @return TFunction
 */
function templateFunction($input) {
    /** @var TFunction $local */
    $local = $input;
    $local->send();
    return local_helper();
}
$anon = new class {
    /**
     * @template TAnon of \App\AnonBound
     * @return TAnon
     */
    public function anonMethod() {
        /** @var TAnon $inner */
        $inner = null;
        $inner->go();
    }
};
`

var cycle10Templates3Deps = []string{"App\\AnonBound", "App\\ClassBound", "App\\Collection", "App\\CtorBound", "App\\DeclaredNative", "App\\FunctionBound", "App\\ItemArg", "App\\MethodBound", "App\\TProp", "App\\Templates", "App\\local_helper", "local_helper"}

const cycle10Templates3ParseError = false

const cycle10Malformed1Source = `<?php
namespace App\Malformed;
use Vendor\Thing as T;
class Broken extends BaseClass {
    /** @var BrokenPropDoc $p */
    public function run(ParamA|ParamB $a = new DefaultA(
        // BrokenCommentClass
    ): ReturnA {
        $x = new ReceiverA();
        $x->call(new ArgA());
        $y = Foo::CONST
        $z = Bar::baz(ArgB::make());
        if (CondA) {
            helperA();
        // missing closing brace
}
`

var cycle10Malformed1Deps = []string{"App\\Malformed\\ArgA", "App\\Malformed\\ArgB", "App\\Malformed\\Bar", "App\\Malformed\\BaseClass", "App\\Malformed\\BrokenPropDoc", "App\\Malformed\\DefaultA", "App\\Malformed\\Foo", "App\\Malformed\\ParamA", "App\\Malformed\\ParamB", "App\\Malformed\\ReceiverA", "App\\Malformed\\ReturnA", "App\\Malformed\\helperA", "helperA"}

const cycle10Malformed1ParseError = true

const cycle10Malformed2Source = `<?php
namespace App\Malformed;
function extra() {
    @@@ FooClass::bar(new ExtraArg());
    /** @var ExtraDocClass $x */
    $y = ;
    new AfterError(A::B);
    $obj->{new MalformedMemberName()}(new MalformedMemberArg());
    Foo::${new MalformedConstName()};
    /** @var MalformedTailDoc */
}
class Recovered {
    use \Vendor\TraitA, \Vendor\TraitB {
        \Vendor\TraitB::m insteadof \Vendor\TraitA;
    }
    /** @var AfterDoc */
    public function after(): AfterRet { return new AfterClass(); }
}
`

var cycle10Malformed2Deps = []string{"App\\Malformed\\A", "App\\Malformed\\AfterClass", "App\\Malformed\\AfterDoc", "App\\Malformed\\AfterError", "App\\Malformed\\AfterRet", "App\\Malformed\\ExtraArg", "App\\Malformed\\ExtraDocClass", "App\\Malformed\\Foo", "App\\Malformed\\FooClass", "App\\Malformed\\MalformedMemberArg", "App\\Malformed\\MalformedTailDoc", "Vendor\\TraitA", "Vendor\\TraitB"}

const cycle10Malformed2ParseError = true

const cycle10OrderASource = `<?php
namespace App;

class OrderFixture {
    /** @var SharedDoc */
    public $prop;
    public function first(SharedParam $p): SharedReturn {
        $a = new SharedNew(SharedArg::make());
        shared_helper();
        SharedScoped::call();
        return $a;
    }
}

function shared_helper() {}

/** @var SharedDoc */
function second(SharedParam $p): SharedReturn {
    return new SharedNew();
}
`

var cycle10OrderADeps = []string{"App\\SharedArg", "App\\SharedDoc", "App\\SharedNew", "App\\SharedParam", "App\\SharedReturn", "App\\SharedScoped", "App\\shared_helper", "shared_helper"}

const cycle10OrderAParseError = false

const cycle10OrderBSource = `<?php
namespace App;

/** @var SharedDoc */
function second(SharedParam $p): SharedReturn {
    return new SharedNew();
}

function shared_helper() {}

class OrderFixture {
    public function first(SharedParam $p): SharedReturn {
        SharedScoped::call();
        $a = new SharedNew(SharedArg::make());
        shared_helper();
        return $a;
    }
    /** @var SharedDoc */
    public $prop;
}
`

var cycle10OrderBDeps = []string{"App\\SharedArg", "App\\SharedDoc", "App\\SharedNew", "App\\SharedParam", "App\\SharedReturn", "App\\SharedScoped", "App\\shared_helper", "shared_helper"}

const cycle10OrderBParseError = false

type cycle10Fixture struct {
	name    string
	src     string
	want    []string
	wantErr bool
}

func cycle10Fixtures() []cycle10Fixture {
	return []cycle10Fixture{
		{name: "headers2", src: cycle10Headers2Source, want: cycle10Headers2Deps, wantErr: cycle10Headers2ParseError},
		{name: "uses_final", src: cycle10UsesFinalSource, want: cycle10UsesFinalDeps, wantErr: cycle10UsesFinalParseError},
		{name: "access_final", src: cycle10AccessFinalSource, want: cycle10AccessFinalDeps, wantErr: cycle10AccessFinalParseError},
		{name: "control_final", src: cycle10ControlFinalSource, want: cycle10ControlFinalDeps, wantErr: cycle10ControlFinalParseError},
		{name: "prose1", src: cycle10Prose1Source, want: cycle10Prose1Deps, wantErr: cycle10Prose1ParseError},
		{name: "prose2all", src: cycle10Prose2AllSource, want: cycle10Prose2AllDeps, wantErr: cycle10Prose2AllParseError},
		{name: "templates3", src: cycle10Templates3Source, want: cycle10Templates3Deps, wantErr: cycle10Templates3ParseError},
		{name: "malformed1", src: cycle10Malformed1Source, want: cycle10Malformed1Deps, wantErr: cycle10Malformed1ParseError},
		{name: "malformed2", src: cycle10Malformed2Source, want: cycle10Malformed2Deps, wantErr: cycle10Malformed2ParseError},
		{name: "order_a", src: cycle10OrderASource, want: cycle10OrderADeps, wantErr: cycle10OrderAParseError},
		{name: "order_b", src: cycle10OrderBSource, want: cycle10OrderBDeps, wantErr: cycle10OrderBParseError},
	}
}

type cycle10SymbolSnapshot struct {
	name    string
	kind    SymbolKind
	parent  string
	rng     Range
	retStr  string
	declStr string
	retAll  []string
	declAll []string
	retTop  []string
	declTop []string
}

func cycle10SnapSymbols(symbols []Symbol) []cycle10SymbolSnapshot {
	out := make([]cycle10SymbolSnapshot, len(symbols))
	for i, s := range symbols {
		out[i] = cycle10SymbolSnapshot{
			name:    s.Name,
			kind:    s.Kind,
			parent:  s.ParentName,
			rng:     s.Range,
			retStr:  s.ReturnType.String(),
			declStr: s.DeclaredType.String(),
			retAll:  s.ReturnType.AllClassNames(),
			declAll: s.DeclaredType.AllClassNames(),
			retTop:  s.ReturnType.TopLevelClassNames(),
			declTop: s.DeclaredType.TopLevelClassNames(),
		}
	}
	return out
}

func cycle10AssertSymbolsUnmutated(t *testing.T, symbols []Symbol, want []cycle10SymbolSnapshot, when string) {
	t.Helper()
	got := cycle10SnapSymbols(symbols)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("input symbols mutated %s\n got: %#v\nwant: %#v", when, got, want)
	}
}

func cycle10AssertClassNames(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func cycle10AssertNameSubset(t *testing.T, label string, raw, resolved []string) {
	t.Helper()
	if len(resolved) == 0 {
		return
	}
	rawSet := make(map[string]struct{}, len(raw))
	for _, name := range raw {
		rawSet[name] = struct{}{}
	}
	for _, name := range resolved {
		if _, ok := rawSet[name]; !ok {
			t.Fatalf("%s: resolved class name %q not present in unsanitized names %v", label, name, raw)
		}
	}
}

func cycle10AssertResolvedInvariants(t *testing.T, label string, raw, resolved []Symbol) {
	t.Helper()
	if len(resolved) != len(raw) {
		t.Fatalf("%s: ResolveLocalUsageTypesWithDeps returned %d symbols, ResolveLocalUsageTypes returned %d", label, len(resolved), len(raw))
	}
	for i := range raw {
		r, x := raw[i], resolved[i]
		if r.Name != x.Name || r.Kind != x.Kind || r.ParentName != x.ParentName || r.Range != x.Range {
			t.Fatalf("%s: symbol %d identity changed: raw=%+v resolved=%+v", label, i, r, x)
		}
		if r.ReturnType.String() != x.ReturnType.String() || r.DeclaredType.String() != x.DeclaredType.String() {
			t.Fatalf("%s: symbol %q type spelling changed: raw=(%q,%q) resolved=(%q,%q)",
				label, r.Name, r.ReturnType.String(), r.DeclaredType.String(), x.ReturnType.String(), x.DeclaredType.String())
		}
		cycle10AssertNameSubset(t, label+" "+r.Name+" return top-level", r.ReturnType.TopLevelClassNames(), x.ReturnType.TopLevelClassNames())
		cycle10AssertNameSubset(t, label+" "+r.Name+" return all", r.ReturnType.AllClassNames(), x.ReturnType.AllClassNames())
		cycle10AssertNameSubset(t, label+" "+r.Name+" declared top-level", r.DeclaredType.TopLevelClassNames(), x.DeclaredType.TopLevelClassNames())
		cycle10AssertNameSubset(t, label+" "+r.Name+" declared all", r.DeclaredType.AllClassNames(), x.DeclaredType.AllClassNames())
	}
}

func cycle10CheckSource(t *testing.T, label, parsePath, src string, wantErr bool, wantDeps []string) (raw, resolved []Symbol, deps []string) {
	t.Helper()
	doc, err := Parse(context.Background(), []byte(src), parsePath)
	if err != nil {
		t.Fatalf("%s: parse error: %v", label, err)
	}
	defer doc.Tree.Close()
	if got := doc.Tree.RootNode().HasError(); got != wantErr {
		t.Fatalf("%s: HasError() = %v, want %v", label, got, wantErr)
	}
	symbols, err := ExtractSymbols(doc)
	if err != nil {
		t.Fatalf("%s: extract symbols error: %v", label, err)
	}
	if symbols == nil && len(wantDeps) > 0 {
		t.Fatalf("%s: ExtractSymbols returned nil symbols", label)
	}
	before := cycle10SnapSymbols(symbols)

	raw = ResolveLocalUsageTypes(doc, symbols)
	cycle10AssertSymbolsUnmutated(t, symbols, before, label+" after ResolveLocalUsageTypes")

	var withDeps []string
	resolved, withDeps = ResolveLocalUsageTypesWithDeps(doc, symbols)
	cycle10AssertSymbolsUnmutated(t, symbols, before, label+" after ResolveLocalUsageTypesWithDeps")

	collected := CollectTypeDependencies(doc, symbols)
	cycle10AssertSymbolsUnmutated(t, symbols, before, label+" after CollectTypeDependencies")

	if !sort.StringsAreSorted(collected) {
		t.Fatalf("%s: CollectTypeDependencies not sorted: %v", label, collected)
	}
	if !sort.StringsAreSorted(withDeps) {
		t.Fatalf("%s: ResolveLocalUsageTypesWithDeps deps not sorted: %v", label, withDeps)
	}
	seen := make(map[string]struct{}, len(collected))
	for _, dep := range collected {
		if _, dup := seen[dep]; dup {
			t.Fatalf("%s: duplicate dependency %q in %v", label, dep, collected)
		}
		seen[dep] = struct{}{}
	}
	if !reflect.DeepEqual(collected, wantDeps) {
		t.Fatalf("%s: CollectTypeDependencies = %v, want %v", label, collected, wantDeps)
	}
	if !reflect.DeepEqual(withDeps, collected) {
		t.Fatalf("%s: ResolveLocalUsageTypesWithDeps deps = %v, CollectTypeDependencies = %v", label, withDeps, collected)
	}
	if !reflect.DeepEqual(withDeps, wantDeps) {
		t.Fatalf("%s: ResolveLocalUsageTypesWithDeps deps = %v, want %v", label, withDeps, wantDeps)
	}
	cycle10AssertResolvedInvariants(t, label, raw, resolved)
	return raw, resolved, withDeps
}

func cycle10RunFixture(t *testing.T, f cycle10Fixture) (raw, resolved []Symbol, deps []string) {
	t.Helper()
	return cycle10CheckSource(t, f.name, "cycle10_"+f.name+".php", f.src, f.wantErr, f.want)
}

func cycle10FindSymbol(t *testing.T, symbols []Symbol, name string) Symbol {
	t.Helper()
	for _, s := range symbols {
		if s.Name == name {
			return s
		}
	}
	var names []string
	for _, s := range symbols {
		names = append(names, s.Name)
	}
	t.Fatalf("symbol %q not found in %v", name, names)
	return Symbol{}
}

func cycle10AssertContainsDeps(t *testing.T, label string, deps []string, want ...string) {
	t.Helper()
	set := make(map[string]struct{}, len(deps))
	for _, d := range deps {
		set[d] = struct{}{}
	}
	for _, w := range want {
		if _, ok := set[w]; !ok {
			t.Errorf("%s: deps missing %q (deps=%v)", label, w, deps)
		}
	}
}

func cycle10AssertAbsentDeps(t *testing.T, label string, deps []string, absent ...string) {
	t.Helper()
	set := make(map[string]struct{}, len(deps))
	for _, d := range deps {
		set[d] = struct{}{}
	}
	for _, a := range absent {
		if _, ok := set[a]; ok {
			t.Errorf("%s: deps unexpectedly contains %q (deps=%v)", label, a, deps)
		}
	}
}

func TestCycle10DependencyWalkFixtures(t *testing.T) {
	for _, f := range cycle10Fixtures() {
		t.Run(f.name, func(t *testing.T) {
			raw, resolved, deps := cycle10RunFixture(t, f)
			cycle10AssertFixtureSpecific(t, f.name, raw, resolved, deps)
		})
	}
}

func cycle10AssertFixtureSpecific(t *testing.T, name string, raw, resolved []Symbol, deps []string) {
	t.Helper()
	switch name {
	case "headers2":
		cycle10AssertHeaders2(t, deps)
	case "uses_final":
		cycle10AssertUsesFinal(t, raw, resolved, deps)
	case "access_final":
		cycle10AssertAccessFinal(t, deps)
	case "control_final":
		cycle10AssertControlFinal(t, raw, resolved, deps)
	case "prose1":
		cycle10AssertProse1(t, raw, resolved)
	case "prose2all":
		cycle10AssertProse2All(t, raw, resolved)
	case "templates3":
		cycle10AssertTemplates3(t, raw, resolved)
	}
}

func cycle10AssertHeaders2(t *testing.T, deps []string) {
	t.Helper()
	cycle10AssertContainsDeps(t, "headers2", deps,
		"App\\DocParam", "App\\DocReturn", "App\\ParamDoc", "App\\ParamAttr", "App\\ParamAttrArg",
		"App\\ClosureParam", "App\\ClosureDefault2", "App\\ClosureFn", "App\\ClosureReturn", "App\\helperInBody",
		"App\\ArrowParam", "App\\ArrowDefault", "App\\ArrowFn", "App\\ArrowReturn", "App\\ArrowBody",
		"App\\FuncAttr", "App\\FuncDocParam", "App\\FuncDocReturn", "App\\TopParamDoc", "App\\TopParamAttr",
		"App\\TopDefault", "App\\TopArg", "App\\topFn", "App\\TopConst", "App\\TopReturn", "App\\TopBody",
		"App\\IfaceMethodAttr", "App\\IfaceParam", "App\\IfaceDefault", "App\\IfaceReturn",
		"App\\TraitMethodAttr", "App\\TraitParam", "App\\TraitDefault", "App\\TraitReturn",
		"App\\PropDefault", "App\\OtherPromoted", "Vendor\\Attr", "Vendor\\ParamClass",
		"App\\helperDefault", "App\\ClosureDefault", "ArrowFn", "ClosureFn", "helperDefault", "topFn",
	)
}

func cycle10AssertUsesFinal(t *testing.T, raw, resolved []Symbol, deps []string) {
	t.Helper()
	cycle10AssertContainsDeps(t, "uses_final", deps, "Vendor\\GroupA", "Vendor\\Outside", "Vendor\\Thing")
	forbidden := []string{"GroupDocClass", "UseCommentClass", "GroupLineClass"}
	for _, dep := range deps {
		for _, f := range forbidden {
			if strings.Contains(dep, f) {
				t.Errorf("uses_final: dependency %q unexpectedly contains %q", dep, f)
			}
		}
	}
	for _, s := range append(append([]Symbol{}, raw...), resolved...) {
		text := s.Name + " " + s.ParentName + " " + s.ReturnType.String() + " " + s.DeclaredType.String()
		for _, f := range forbidden {
			if strings.Contains(text, f) {
				t.Errorf("uses_final: symbol %q metadata/name unexpectedly contains %q", s.Name, f)
			}
		}
	}
}

func cycle10AssertAccessFinal(t *testing.T, deps []string) {
	t.Helper()
	cycle10AssertContainsDeps(t, "access_final", deps,
		"App\\HiddenMemberExpr", "App\\HiddenInClosureName",
		"App\\VisibleChainArg", "App\\VisibleMemberArg", "App\\VisibleDeepArg", "App\\VisibleScopedArg",
	)
	cycle10AssertAbsentDeps(t, "access_final", deps,
		"App\\HiddenMemberClass", "App\\HiddenConstName", "App\\HiddenCallName", "App\\HiddenDeepClass",
	)
}

func cycle10AssertControlFinal(t *testing.T, raw, resolved []Symbol, deps []string) {
	t.Helper()
	cycle10AssertContainsDeps(t, "control_final", deps,
		"App\\ControlBound",
		"App\\IfCommentClass", "App\\ElseCommentClass", "App\\SwitchCommentClass", "App\\CaseCommentClass",
		"App\\MatchCommentClass", "App\\ArmCommentClass", "App\\TryExtraCommentClass", "App\\CatchCommentClass",
		"App\\FinallyExtraCommentClass", "App\\WhileCommentClass", "App\\DoTrailingCommentClass",
		"App\\ForInitCommentClass", "App\\ForCondCommentClass", "App\\ForUpdateCommentClass", "App\\ForeachIterCommentClass",
		"App\\AssignCommentClass", "App\\AugCommentClass", "App\\EnumCaseCommentClass",
		"App\\ClassAttr", "App\\AnonAttr", "App\\AnonBase", "App\\AnonTrait", "App\\NestedTrait", "App\\OtherTrait",
	)
	cycle10AssertAbsentDeps(t, "control_final", deps,
		"App\\ParenInst", "App\\TControl", "App\\ElseIfLineClass",
	)

	rawProp := cycle10FindSymbol(t, raw, "App\\Flow::$templateProp")
	resProp := cycle10FindSymbol(t, resolved, "App\\Flow::$templateProp")
	cycle10AssertClassNames(t, "control_final $templateProp raw declared top-level", rawProp.DeclaredType.TopLevelClassNames(), []string{"TControl"})
	cycle10AssertClassNames(t, "control_final $templateProp raw declared all", rawProp.DeclaredType.AllClassNames(), []string{"TControl"})
	cycle10AssertClassNames(t, "control_final $templateProp resolved declared top-level", resProp.DeclaredType.TopLevelClassNames(), nil)
	cycle10AssertClassNames(t, "control_final $templateProp resolved declared all", resProp.DeclaredType.AllClassNames(), nil)
	if rawProp.DeclaredType.String() != "TControl" || resProp.DeclaredType.String() != "TControl" {
		t.Fatalf("control_final $templateProp declared spelling changed: raw=%q resolved=%q", rawProp.DeclaredType.String(), resProp.DeclaredType.String())
	}
}

func cycle10AssertProse1(t *testing.T, raw, resolved []Symbol) {
	t.Helper()
	cases := []struct {
		symbol                string
		rawRet, rawDecl       []string
		retString, declString string
	}{
		{"App\\ProseHolder::$dataProp", nil, []string{"App\\data"}, "", "App\\data"},
		{"App\\ProseHolder::$valueProp", nil, []string{"App\\value"}, "", "App\\value"},
		{"App\\ProseHolder::numberRet", []string{"App\\number"}, nil, "App\\number|false", ""},
		{"App\\ProseHolder::html", []string{"App\\b"}, nil, "array<App\\b>", ""},
		{"App\\ProseHolder::$longProp", nil, []string{"App\\long"}, "", "App\\long"},
		{"App\\ProseHolder::valueRet", []string{"App\\value"}, nil, "App\\value", ""},
	}
	for _, tc := range cases {
		r := cycle10FindSymbol(t, raw, tc.symbol)
		x := cycle10FindSymbol(t, resolved, tc.symbol)
		cycle10AssertClassNames(t, tc.symbol+" raw return all", r.ReturnType.AllClassNames(), tc.rawRet)
		cycle10AssertClassNames(t, tc.symbol+" raw declared all", r.DeclaredType.AllClassNames(), tc.rawDecl)
		cycle10AssertClassNames(t, tc.symbol+" resolved return all", x.ReturnType.AllClassNames(), nil)
		cycle10AssertClassNames(t, tc.symbol+" resolved declared all", x.DeclaredType.AllClassNames(), nil)
		cycle10AssertClassNames(t, tc.symbol+" resolved return top-level", x.ReturnType.TopLevelClassNames(), nil)
		cycle10AssertClassNames(t, tc.symbol+" resolved declared top-level", x.DeclaredType.TopLevelClassNames(), nil)
		if r.ReturnType.String() != tc.retString || x.ReturnType.String() != tc.retString {
			t.Fatalf("%s return spelling: raw=%q resolved=%q want=%q", tc.symbol, r.ReturnType.String(), x.ReturnType.String(), tc.retString)
		}
		if r.DeclaredType.String() != tc.declString || x.DeclaredType.String() != tc.declString {
			t.Fatalf("%s declared spelling: raw=%q resolved=%q want=%q", tc.symbol, r.DeclaredType.String(), x.DeclaredType.String(), tc.declString)
		}
	}
	for i := range raw {
		r, x := raw[i], resolved[i]
		if len(r.ReturnType.AllClassNames()) > 0 || len(r.DeclaredType.AllClassNames()) > 0 {
			if len(x.ReturnType.AllClassNames()) != 0 || len(x.DeclaredType.AllClassNames()) != 0 {
				t.Fatalf("prose1: symbol %q kept class extraction after sanitization (raw all=%v/%v resolved all=%v/%v)",
					r.Name, r.ReturnType.AllClassNames(), r.DeclaredType.AllClassNames(),
					x.ReturnType.AllClassNames(), x.DeclaredType.AllClassNames())
			}
		}
	}
}

func cycle10AssertProse2All(t *testing.T, raw, resolved []Symbol) {
	t.Helper()
	var lost []string
	for i := range raw {
		if !reflect.DeepEqual(raw[i].ReturnType.AllClassNames(), resolved[i].ReturnType.AllClassNames()) ||
			!reflect.DeepEqual(raw[i].DeclaredType.AllClassNames(), resolved[i].DeclaredType.AllClassNames()) {
			lost = append(lost, raw[i].Name)
		}
	}
	if !reflect.DeepEqual(lost, []string{"App\\ProseAllowed::$stillProse"}) {
		t.Fatalf("prose2all: symbols losing class extraction = %v, want only App\\ProseAllowed::$stillProse", lost)
	}

	rawStill := cycle10FindSymbol(t, raw, "App\\ProseAllowed::$stillProse")
	resStill := cycle10FindSymbol(t, resolved, "App\\ProseAllowed::$stillProse")
	cycle10AssertClassNames(t, "prose2all $stillProse raw declared top-level", rawStill.DeclaredType.TopLevelClassNames(), []string{"App\\proseword"})
	cycle10AssertClassNames(t, "prose2all $stillProse raw declared all", rawStill.DeclaredType.AllClassNames(), []string{"App\\proseword"})
	cycle10AssertClassNames(t, "prose2all $stillProse resolved declared top-level", resStill.DeclaredType.TopLevelClassNames(), nil)
	cycle10AssertClassNames(t, "prose2all $stillProse resolved declared all", resStill.DeclaredType.AllClassNames(), nil)
	if rawStill.DeclaredType.String() != "App\\proseword" || resStill.DeclaredType.String() != "App\\proseword" {
		t.Fatalf("prose2all $stillProse declared spelling: raw=%q resolved=%q", rawStill.DeclaredType.String(), resStill.DeclaredType.String())
	}

	for _, name := range []string{"App\\ProseAllowed::$qualifiedData", "App\\ProseAllowed::$declaredLower"} {
		want := "App\\data"
		if strings.HasSuffix(name, "declaredLower") {
			want = "App\\value"
		}
		r := cycle10FindSymbol(t, raw, name)
		x := cycle10FindSymbol(t, resolved, name)
		cycle10AssertClassNames(t, name+" raw declared top-level", r.DeclaredType.TopLevelClassNames(), []string{want})
		cycle10AssertClassNames(t, name+" resolved declared top-level", x.DeclaredType.TopLevelClassNames(), []string{want})
		cycle10AssertClassNames(t, name+" raw declared all", r.DeclaredType.AllClassNames(), []string{want})
		cycle10AssertClassNames(t, name+" resolved declared all", x.DeclaredType.AllClassNames(), []string{want})
		if r.DeclaredType.String() != want || x.DeclaredType.String() != want {
			t.Fatalf("%s declared spelling: raw=%q resolved=%q want=%q", name, r.DeclaredType.String(), x.DeclaredType.String(), want)
		}
	}
}

func cycle10AssertTemplates3(t *testing.T, raw, resolved []Symbol) {
	t.Helper()
	rawScoped := cycle10FindSymbol(t, raw, "App\\Templates::$scopedProp")
	resScoped := cycle10FindSymbol(t, resolved, "App\\Templates::$scopedProp")
	cycle10AssertClassNames(t, "templates3 $scopedProp raw declared top-level", rawScoped.DeclaredType.TopLevelClassNames(), []string{"TProp"})
	cycle10AssertClassNames(t, "templates3 $scopedProp raw declared all", rawScoped.DeclaredType.AllClassNames(), []string{"TProp"})
	cycle10AssertClassNames(t, "templates3 $scopedProp resolved declared top-level", resScoped.DeclaredType.TopLevelClassNames(), nil)
	cycle10AssertClassNames(t, "templates3 $scopedProp resolved declared all", resScoped.DeclaredType.AllClassNames(), nil)
	if rawScoped.DeclaredType.String() != "TProp" || resScoped.DeclaredType.String() != "TProp" {
		t.Fatalf("templates3 $scopedProp declared spelling: raw=%q resolved=%q", rawScoped.DeclaredType.String(), resScoped.DeclaredType.String())
	}

	rawOutside := cycle10FindSymbol(t, raw, "App\\Templates::$outsideProp")
	resOutside := cycle10FindSymbol(t, resolved, "App\\Templates::$outsideProp")
	cycle10AssertClassNames(t, "templates3 $outsideProp raw declared top-level", rawOutside.DeclaredType.TopLevelClassNames(), []string{"App\\TProp"})
	cycle10AssertClassNames(t, "templates3 $outsideProp resolved declared top-level", resOutside.DeclaredType.TopLevelClassNames(), []string{"App\\TProp"})
	cycle10AssertClassNames(t, "templates3 $outsideProp raw declared all", rawOutside.DeclaredType.AllClassNames(), []string{"App\\TProp"})
	cycle10AssertClassNames(t, "templates3 $outsideProp resolved declared all", resOutside.DeclaredType.AllClassNames(), []string{"App\\TProp"})
	if rawOutside.DeclaredType.String() != "App\\TProp" || resOutside.DeclaredType.String() != "App\\TProp" {
		t.Fatalf("templates3 $outsideProp declared spelling: raw=%q resolved=%q", rawOutside.DeclaredType.String(), resOutside.DeclaredType.String())
	}

	rawClassTemplate := cycle10FindSymbol(t, raw, "App\\Templates::$classTemplate")
	resClassTemplate := cycle10FindSymbol(t, resolved, "App\\Templates::$classTemplate")
	cycle10AssertClassNames(t, "templates3 $classTemplate raw declared top-level", rawClassTemplate.DeclaredType.TopLevelClassNames(), []string{"TClass"})
	cycle10AssertClassNames(t, "templates3 $classTemplate resolved declared top-level", resClassTemplate.DeclaredType.TopLevelClassNames(), nil)
	if rawClassTemplate.DeclaredType.String() != "TClass" || resClassTemplate.DeclaredType.String() != "TClass" {
		t.Fatalf("templates3 $classTemplate declared spelling: raw=%q resolved=%q", rawClassTemplate.DeclaredType.String(), resClassTemplate.DeclaredType.String())
	}

	rawCombo := cycle10FindSymbol(t, raw, "App\\Templates::$combo")
	resCombo := cycle10FindSymbol(t, resolved, "App\\Templates::$combo")
	cycle10AssertClassNames(t, "templates3 $combo raw declared all", rawCombo.DeclaredType.AllClassNames(), []string{"App\\Collection", "App\\ItemArg", "TClass"})
	cycle10AssertClassNames(t, "templates3 $combo resolved declared all", resCombo.DeclaredType.AllClassNames(), []string{"App\\Collection", "App\\ItemArg"})
	if rawCombo.DeclaredType.String() != "TClass|App\\Collection<App\\ItemArg>" || resCombo.DeclaredType.String() != "TClass|App\\Collection<App\\ItemArg>" {
		t.Fatalf("templates3 $combo declared spelling: raw=%q resolved=%q", rawCombo.DeclaredType.String(), resCombo.DeclaredType.String())
	}
}

func TestCycle10DependencyWalkOrderIndependence(t *testing.T) {
	_, _, depsA := cycle10RunFixture(t, cycle10Fixture{name: "order_a", src: cycle10OrderASource, want: cycle10OrderADeps, wantErr: cycle10OrderAParseError})
	_, _, depsB := cycle10RunFixture(t, cycle10Fixture{name: "order_b", src: cycle10OrderBSource, want: cycle10OrderBDeps, wantErr: cycle10OrderBParseError})
	if !reflect.DeepEqual(depsA, depsB) {
		t.Fatalf("order_a deps=%v, order_b deps=%v; want identical dependency maps", depsA, depsB)
	}
	if !reflect.DeepEqual(depsA, cycle10OrderADeps) {
		t.Fatalf("order_a deps=%v, want %v", depsA, cycle10OrderADeps)
	}
}

func TestCycle10DependencyWalkRepoFixtures(t *testing.T) {
	cases := []struct {
		path string
		want []string
	}{
		{
			path: "../../test/SampleClass.php",
			want: []string{"App\\Contracts\\CacheableInterface", "App\\Models\\User", "Illuminate\\Database\\Eloquent\\Model"},
		},
		{
			path: "../../test/SimpleUser.php",
			want: []string{"App\\Models\\User", "Illuminate\\Database\\Eloquent\\Model"},
		},
		{
			path: "../../test/test_temp.php",
			want: []string{"App\\Models\\User", "Illuminate\\Database\\Eloquent\\Model"},
		},
		{
			path: "../../test_namespace.php",
			want: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(filepath.Base(tc.path), func(t *testing.T) {
			content, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatalf("read %s: %v", tc.path, err)
			}
			cycle10CheckSource(t, filepath.Base(tc.path), tc.path, string(content), false, tc.want)
		})
	}
}
