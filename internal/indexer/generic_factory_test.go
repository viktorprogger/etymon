package indexer

import (
	"strings"
	"testing"
)

// End-to-end: a generic factory declared on an interface, called on the
// implementing class with a class-string argument, and the result chained.
// Mirrors yiisoft/hydrator-validator's ValidatingHydrator::create() used as
// $this->hydrator->create(ListContactsRequestData::class, $query).
func TestGenericFactoryReturnTypeResolvesChain(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Hydrator.php", `<?php
namespace App;
interface HydratorInterface {
    /**
     * @psalm-template T of object
     * @psalm-param class-string<T> $class
     * @psalm-return T
     */
    public function create(string $class, array $data = []): object;
}
final class ValidatingHydrator implements HydratorInterface {
    public function create(string $class, array $data = []): object {}
}
`)
	writePHPFile(t, dir, "Payload.php", `<?php
namespace App;
class Result {
    public function getErrorMessages(): array {}
}
trait ValidatedInputTrait {
    public function getValidationResult(): Result {}
}
class Payload {
    use ValidatedInputTrait;
}
`)
	src := `<?php
namespace App;
class C {
    public function __construct(private ValidatingHydrator $hydrator) {}
    public function m(): void {
        $payload = $this->hydrator->create(Payload::class, []);
        $payload->getValidationResult()->getErrorMessages();
    }
}
`
	caller := writePHPFile(t, dir, "C.php", src)

	idx := newCrossFileIndexer(t, dir)
	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}

	lines := strings.Split(src, "\n")
	for _, want := range []string{"getValidationResult", "getErrorMessages"} {
		found := false
		for i, line := range lines {
			c := strings.Index(line, want)
			if c < 0 {
				continue
			}
			found = true
			sym, err := idx.GetSymbolAtPosition(caller, i, c)
			if err != nil {
				t.Fatalf("%s at line %d did not resolve: %v (usages: %v)", want, i+1, err, mustUsages(t, idx, caller))
			}
			if !strings.Contains(sym.Name, "::"+want) {
				t.Fatalf("%s at line %d resolved to %q", want, i+1, sym.Name)
			}
		}
		if !found {
			t.Fatalf("%s not found in source", want)
		}
	}
}

func mustUsages(t *testing.T, idx *Indexer, file string) []string {
	t.Helper()
	usages, err := idx.FindUsagesByFile(file)
	if err != nil {
		t.Fatalf("FindUsagesByFile failed: %v", err)
	}
	names := make([]string, 0, len(usages))
	for _, u := range usages {
		names = append(names, u.SymbolName)
	}
	return names
}

// A concrete override keeps its own return type: the ancestor's generic
// signature must not replace it.
func TestGenericAncestorSignatureDoesNotOverrideConcreteReturn(t *testing.T) {
	dir := t.TempDir()

	writePHPFile(t, dir, "Base.php", `<?php
namespace App;
interface Base {
    /**
     * @template T of object
     * @param T $x
     * @return T
     */
    public function foo($x);
}
class StringChild implements Base {
    public function foo($x): string {}
}
class ResultChild implements Base {
    public function foo($x): Result {}
}
class Payload { public function bar(): void {} }
class Result { public function bar(): void {} }
`)
	src := `<?php
namespace App;
function m(StringChild $s, ResultChild $r, Payload $p): void {
    $a = $s->foo($p);
    $a->bar();
    $b = $r->foo($p);
    $b->bar();
}
`
	caller := writePHPFile(t, dir, "caller.php", src)

	idx := newCrossFileIndexer(t, dir)
	if err := idx.ReindexFile(caller); err != nil {
		t.Fatalf("ReindexFile failed: %v", err)
	}

	countBar := 0
	for _, name := range mustUsages(t, idx, caller) {
		switch name {
		case "App\\Result::bar":
			countBar++
		case "App\\Payload::bar":
			t.Fatalf("concrete string override was replaced by the ancestor template: %v", mustUsages(t, idx, caller))
		}
	}
	if countBar != 1 {
		t.Fatalf("App\\Result::bar resolved %d times, want 1; usages = %v", countBar, mustUsages(t, idx, caller))
	}
}
