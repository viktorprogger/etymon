package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func fr2FindEdit(t *testing.T, edits map[string][]protocol.TextEdit, path string, src string, token string, want string) {
	t.Helper()
	start := positionOf(t, src, token, 1)
	for _, edit := range edits[path] {
		if edit.Range.Start == start && edit.NewText == want {
			return
		}
	}
	t.Fatalf("missing %s edit at %+v -> %q; got %+v", path, start, want, edits[path])
}

func TestFR2FunctionRenameUsesSelectedNamespaceOrGlobalFQN(t *testing.T) {
	tests := []struct {
		name, targetSrc, callerSrc, targetFQN, callToken, replacement string
	}{
		{
			name: "namespace-relative namespace function",
			targetSrc: `<?php
namespace App;
function helper(): void {}
`,
			callerSrc: `<?php
namespace App;
function run(): void { namespace\helper(); }
`,
			targetFQN: `App\helper`, callToken: `namespace\helper`, replacement: `namespace\renamed`,
		},
		{
			name: "unqualified fallback to global function",
			targetSrc: `<?php
function helper(): void {}
`,
			callerSrc: `<?php
namespace App;
function run(): void { helper(); }
`,
			targetFQN: `helper`, callToken: `helper`, replacement: `renamed`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := NewTestServer(t)
			targetPath := filepath.Join(ts.tmpDir, "Target.php")
			callerPath := filepath.Join(ts.tmpDir, "Caller.php")
			writeFile(t, targetPath, tt.targetSrc)
			writeFile(t, callerPath, tt.callerSrc)
			idx := startServerIndexer(t, ts)
			indexFiles(t, idx, targetPath, callerPath)

			refs, err := idx.FindReferences(tt.targetFQN)
			if err != nil {
				t.Fatalf("FindReferences(%q): %v", tt.targetFQN, err)
			}
			if len(refs) != 1 || refs[0].FilePath != callerPath {
				t.Fatalf("references for %q = %+v, want exactly caller", tt.targetFQN, refs)
			}

			edits := fr1FunctionRename(t, ts, targetPath, tt.targetSrc, "renamed")
			fr2FindEdit(t, edits, callerPath, tt.callerSrc, tt.callToken, tt.replacement)
		})
	}
}

func TestFR2FunctionRenameIgnoresClassAndConstImports(t *testing.T) {
	ts := NewTestServer(t)
	targetPath := filepath.Join(ts.tmpDir, "Target.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")
	targetSrc := `<?php
namespace Lib;
function helper(): void {}
`
	callerSrc := `<?php
namespace App;
use Lib\Thing as helper;
use const Lib\VALUE as value;
function run(): void { helper(); value(); }
`
	writeFile(t, targetPath, targetSrc)
	writeFile(t, callerPath, callerSrc)
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, targetPath, callerPath)

	refs, err := idx.FindReferences(`Lib\helper`)
	if err != nil {
		t.Fatalf("FindReferences: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("class import entered function references: %+v", refs)
	}
	edits := fr1FunctionRename(t, ts, targetPath, targetSrc, "renamed")
	if got := edits[callerPath]; len(got) != 0 {
		t.Fatalf("class/const imports produced function rename edits: %+v", got)
	}
}
