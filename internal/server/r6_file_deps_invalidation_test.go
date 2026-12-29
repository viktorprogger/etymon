package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/viktorprogger/php-etymon/internal/store"
)

func r6ServerHasFileSymbol(t *testing.T, idx interface {
	FindSymbolsByFile(string) ([]store.SymbolInfo, error)
}, filePath, symbolName string) bool {
	t.Helper()
	symbols, err := idx.FindSymbolsByFile(filePath)
	if err != nil {
		t.Fatalf("FindSymbolsByFile(%s) failed: %v", filepath.Base(filePath), err)
	}
	for _, sym := range symbols {
		if sym.Name == symbolName {
			return true
		}
	}
	return false
}

func r6ServerDepsContain(deps []string, want string) bool {
	for _, dep := range deps {
		if strings.EqualFold(dep, want) {
			return true
		}
	}
	return false
}

func r6ServerPathsContain(paths []string, want string) bool {
	for _, path := range paths {
		if filepath.Clean(path) == filepath.Clean(want) {
			return true
		}
	}
	return false
}

// TestR6MemberOnlyFileDepsDoNotCascade pins that unresolved member/local-only
// references are not persisted as dependencies and therefore a declaration
// whose name merely collides with a member name does not spuriously invalidate
// the consumer file.
func TestR6MemberOnlyFileDepsDoNotCascade(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	declPath := filepath.Join(dir, "Decl.php")
	consumerPath := filepath.Join(dir, "Consumer.php")

	declInitial := `<?php
function member(): int {
    $localOnly = 1;
    return $localOnly;
}
`
	declChanged := `<?php
function member(): string {
    $localOnly = "one";
    return $localOnly;
}
`
	consumerSrc := `<?php
namespace App;
function probe($obj): void {
    $obj->member();
    $obj->__construct();
    $obj->count();
    $obj->is_string();
    $obj->get();
    $localOnly = $obj;
    $obj->member();
}
class ConsumerInitial {}
`
	writeFile(t, declPath, declInitial)
	writeFile(t, consumerPath, consumerSrc)

	idx := startServerIndexer(t, ts)
	if !r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerInitial") {
		t.Fatalf("setup: consumer marker was not indexed")
	}

	deps, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies(consumer) failed: %v", err)
	}
	if len(deps) != 0 {
		t.Errorf("member/local-only consumer persisted dependencies %v, want none", deps)
	}
	for _, forbidden := range []string{
		"member", "__construct", "count", "is_string", "get",
		"obj", "localOnly", "probe", "ConsumerInitial",
	} {
		if r6ServerDepsContain(deps, forbidden) {
			t.Errorf("member/local-only consumer persisted forbidden dependency %q: %v", forbidden, deps)
		}
	}

	updatedConsumer := strings.Replace(consumerSrc, "ConsumerInitial", "ConsumerUpdated", 1)
	writeFile(t, declPath, declChanged)
	// Write the consumer update without scheduling it: only the declaration
	// invalidation cascade could reindex it.
	writeFile(t, consumerPath, updatedConsumer)

	ts.invalidator.Schedule(declPath, false)
	ts.reindexQueue.Wait()

	if r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerUpdated") {
		t.Fatalf("member-only consumer was spuriously reindexed after declaration change; deps=%v",
			r6ServerDeps(idx, consumerPath))
	}
	if !r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerInitial") {
		t.Fatalf("member-only consumer lost its original indexed symbol without a legitimate reindex")
	}
}

func r6ServerDeps(idx interface {
	FileDependencies(string) ([]string, error)
}, path string) []string {
	deps, err := idx.FileDependencies(path)
	if err != nil {
		return []string{"<error: " + err.Error() + ">"}
	}
	return deps
}

// TestR6GenuineAndExternalDependenciesStillInvalidate is the retention control
// for the dependency narrowing: real class/function references and
// stub/external targets stay in file_deps, lookup finds dependents, and a
// declaration signature change still cascades to the consumer.
func TestR6GenuineAndExternalDependenciesStillInvalidate(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	declPath := filepath.Join(dir, "Decl.php")
	helperPath := filepath.Join(dir, "Helper.php")
	consumerPath := filepath.Join(dir, "Consumer.php")

	declInitial := `<?php
namespace App;
class Target {
    public int $value = 0;
    public function run(): int {
        return 1;
    }
}
`
	declChanged := `<?php
namespace App;
class Target {
    public string $value = "";
    public function run(): string {
        return "one";
    }
}
`
	helperInitial := `<?php
namespace App;
function helper(): int {
    return 1;
}
`
	helperChanged := `<?php
namespace App;
function helper(): string {
    return "one";
}
`
	consumerSrc := `<?php
namespace App;
function useIt(Target $t): int {
    $t->value;
    $t->run();
    $call = helper();
    $db = new \PDO();
    $n = count([1, 2]);
    return $t->value + $call + $n;
}
class ConsumerInitial {}
`
	writeFile(t, declPath, declInitial)
	writeFile(t, helperPath, helperInitial)
	writeFile(t, consumerPath, consumerSrc)

	idx := startServerIndexer(t, ts)
	if !r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerInitial") {
		t.Fatalf("setup: consumer marker was not indexed")
	}

	deps, err := idx.FileDependencies(consumerPath)
	if err != nil {
		t.Fatalf("FileDependencies(consumer) failed: %v", err)
	}
	for _, want := range []string{"App\\Target", "App\\helper", "PDO", "count"} {
		if !r6ServerDepsContain(deps, want) {
			t.Fatalf("consumer dependencies = %v, missing genuine dependency %q", deps, want)
		}
	}

	for _, want := range []string{"App\\Target", "App\\helper", "PDO", "count"} {
		dependents, err := idx.FilesDependingOnAny([]string{want})
		if err != nil {
			t.Fatalf("FilesDependingOnAny(%q) failed: %v", want, err)
		}
		if !r6ServerPathsContain(dependents, consumerPath) {
			t.Fatalf("FilesDependingOnAny(%q) = %v, missing consumer %s; deps=%v", want, dependents, consumerPath, deps)
		}
	}

	// Function signature change must cascade to the consumer.
	writeFile(t, helperPath, helperChanged)
	writeFile(t, consumerPath, strings.Replace(consumerSrc, "ConsumerInitial", "ConsumerAfterFunction", 1))
	ts.invalidator.Schedule(helperPath, false)
	ts.reindexQueue.Wait()
	if !r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerAfterFunction") {
		t.Fatalf("function signature change did not cascade to consumer; deps=%v", r6ServerDeps(idx, consumerPath))
	}

	// Class member signature change must cascade to the consumer.
	writeFile(t, declPath, declChanged)
	writeFile(t, consumerPath, strings.Replace(consumerSrc, "ConsumerInitial", "ConsumerAfterClass", 1))
	ts.invalidator.Schedule(declPath, false)
	ts.reindexQueue.Wait()
	if !r6ServerHasFileSymbol(t, idx, consumerPath, "App\\ConsumerAfterClass") {
		t.Fatalf("class member signature change did not cascade to consumer; deps=%v", r6ServerDeps(idx, consumerPath))
	}
}
