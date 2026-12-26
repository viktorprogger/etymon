package indexer

import (
	"path/filepath"
	"testing"
)

func fr2IndexFunctionFixture(t *testing.T, namespaceDecl, globalDecl, caller string) ([]string, *Indexer, string) {
	t.Helper()
	dir := t.TempDir()
	idx := newCrossFileIndexer(t, dir)
	namespacePath := writePHPFile(t, dir, "namespace_decl.php", namespaceDecl)
	globalPath := writePHPFile(t, dir, "global_decl.php", globalDecl)
	callerPath := writePHPFile(t, dir, "caller.php", caller)
	for _, declPath := range []string{namespacePath, globalPath} {
		if err := idx.ReindexFile(declPath); err != nil {
			t.Fatalf("index declarations: %v", err)
		}
	}
	if err := idx.ReindexFile(callerPath); err != nil {
		t.Fatalf("index caller: %v", err)
	}
	return usageNames(t, idx, callerPath), idx, callerPath
}

func fr2HasName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestFR2IndexerNamespaceRelativeAndFunctionFallback(t *testing.T) {
	tests := []struct {
		name, namespaceDecl, globalDecl, caller, want, functionWant string
		absent                                                      []string
	}{
		{
			name: "namespace-relative named namespace", namespaceDecl: `<?php
namespace App;
class Result { public function hit(): void {} }
function helper(): Result {}`,
			caller: `<?php
namespace App;
function run(): void { namespace\helper()->hit(); }`,
			want: `App\Result::hit`, functionWant: `App\helper`,
		},
		{
			name: "namespace-relative global namespace", namespaceDecl: `<?php
class Result { public function hit(): void {} }
function helper(): Result {}`,
			caller: `<?php
function run(): void { namespace\helper()->hit(); }`,
			want: `Result::hit`, functionWant: `helper`,
		},
		{
			name: "unqualified namespaced declaration wins", namespaceDecl: `<?php
namespace App;
class Result { public function hit(): void {} }
function helper(): Result {}`,
			globalDecl: `<?php
class GlobalResult { public function hit(): void {} }
function helper(): GlobalResult {}`,
			caller: `<?php
namespace App;
function run(): void { helper()->hit(); }`,
			want: `App\Result::hit`, functionWant: `App\helper`, absent: []string{`GlobalResult::hit`},
		},
		{
			name: "unqualified global fallback", globalDecl: `<?php
class GlobalResult { public function hit(): void {} }
function helper(): GlobalResult {}`,
			caller: `<?php
namespace App;
function run(): void { helper()->hit(); }`,
			want: `GlobalResult::hit`, functionWant: `helper`, absent: []string{`App\helper`},
		},
		{
			name: "namespace candidate wins over global", namespaceDecl: `<?php
namespace App;
class NsResult { public function hit(): void {} }
function helper(): NsResult {}`,
			globalDecl: `<?php
class GlobalResult { public function hit(): void {} }
function helper(): GlobalResult {}`,
			caller: `<?php
namespace App;
function run(): void { helper()->hit(); }`,
			want: `App\NsResult::hit`, functionWant: `App\helper`, absent: []string{`GlobalResult::hit`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			names, _, _ := fr2IndexFunctionFixture(t, tt.namespaceDecl, tt.globalDecl, tt.caller)
			if !fr2HasName(names, tt.want) {
				t.Fatalf("usages %v missing selected result %q", names, tt.want)
			}
			if !fr2HasName(names, tt.functionWant) {
				t.Fatalf("usages %v missing selected function FQN %q", names, tt.functionWant)
			}
			for _, absent := range tt.absent {
				if fr2HasName(names, absent) {
					t.Fatalf("usages %v fabricated/unselected %q", names, absent)
				}
			}
		})
	}
}

func TestFR2IndexerUntypedFunctionRemainsAResolvableCandidate(t *testing.T) {
	names, _, _ := fr2IndexFunctionFixture(t,
		`<?php
namespace App;
function helper() {}`,
		"",
		`<?php
namespace App;
function run(): void { namespace\helper(); }
`)
	if !fr2HasName(names, `App\helper`) {
		t.Fatalf("untyped function usage missing from index: %v", names)
	}
}

func TestFR2IndexerNeitherDeclarationLeavesFunctionUnresolved(t *testing.T) {
	names, _, _ := fr2IndexFunctionFixture(t, "", "", `<?php
namespace App;
function run(): void { helper(); }
`)
	if fr2HasName(names, "helper") {
		t.Fatalf("missing function fabricated global usage: %v", names)
	}
	if fr2HasName(names, `App\\helper`) {
		t.Fatalf("missing function fabricated namespaced declaration: %v", names)
	}
}

func TestFR2IndexerDoesNotFabricateMissingOrQualifiedFunctionFallback(t *testing.T) {
	names, idx, callerPath := fr2IndexFunctionFixture(t,
		`<?php
namespace App;
class NsResult { public function hit(): void {} }
function helper(): NsResult {}`,
		`<?php
class GlobalResult { public function hit(): void {} }
function helper(): GlobalResult {}`,
		`<?php
namespace App;
function run(): void {
    Other\helper()->hit();
    \helper()->hit();
    namespace\helper()->hit();
}`)
	if !fr2HasName(names, `App\NsResult::hit`) {
		t.Fatalf("namespace-relative selected names = %v", names)
	}
	if !fr2HasName(names, `GlobalResult::hit`) {
		t.Fatalf("absolute function call did not resolve direct global declaration: %v", names)
	}
	if fr2HasName(names, `Other\helper`) {
		t.Fatalf("qualified call fabricated a fallback declaration: %v", names)
	}
	_ = idx
	_ = filepath.Base(callerPath)
}
