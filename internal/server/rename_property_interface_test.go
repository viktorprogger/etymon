package server

import (
	"path/filepath"
	"testing"
)

// TestRenamePropertyDoesNotCrossInterfaceSiblings reproduces the destructive
// family rename where two classes implementing the same interface both
// declare a same-named property. Renaming App\A::$value through the family
// path must update A and its callers, but must leave B and B's callers alone.
func TestRenamePropertyDoesNotCrossInterfaceSiblings(t *testing.T) {
	ts := NewTestServer(t)

	iPath := filepath.Join(ts.tmpDir, "I.php")
	aPath := filepath.Join(ts.tmpDir, "A.php")
	bPath := filepath.Join(ts.tmpDir, "B.php")
	callerPath := filepath.Join(ts.tmpDir, "Caller.php")

	iSrc := `<?php
namespace App;
interface I {}
`
	aSrc := `<?php
namespace App;
class A implements I {
    public int $value = 1;
    public function go(): void {
        $this->value++;
    }
}
`
	bSrc := `<?php
namespace App;
class B implements I {
    public int $value = 2;
    public function go(): void {
        $this->value--;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(A $a, B $b): void {
    $a->value = 3;
    echo $b->value;
}
`
	writeFile(t, iPath, iSrc)
	writeFile(t, aPath, aSrc)
	writeFile(t, bPath, bSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, iPath, aPath, bPath, callerPath)

	symbol, err := idx.FindMemberDefinition("App\\A", "$value")
	if err != nil || symbol == nil {
		t.Fatalf("FindMemberDefinition(App\\A, $value) failed: %v, %+v", err, symbol)
	}
	if symbol.Name != "App\\A::$value" {
		t.Fatalf("expected to rename App\\A::$value, got %+v", symbol)
	}

	edit, err := ts.handleMemberRename(familyRenameContext(), idx, symbol, "renamed", newPositionConverter(ts.Server))
	if err != nil {
		t.Fatalf("handleMemberRename failed: %v", err)
	}
	byFile := collectRenameEdits(t, edit)

	if got := len(byFile[bPath]); got != 0 {
		t.Fatalf("family property rename must not submit edits for interface sibling B: %+v", byFile[bPath])
	}
	if got := len(byFile[iPath]); got != 0 {
		t.Fatalf("family property rename must not submit edits for the interface: %+v", byFile[iPath])
	}

	aEdits := byFile[aPath]
	if len(aEdits) != 2 {
		t.Fatalf("expected declaration and method usage edits in A, got %+v", aEdits)
	}
	aCounts := map[string]int{}
	for _, e := range aEdits {
		aCounts[e.NewText]++
	}
	if aCounts["$renamed"] != 1 || aCounts["renamed"] != 1 {
		t.Fatalf("unexpected A replacement texts: %+v", aCounts)
	}

	callerEdits := byFile[callerPath]
	if len(callerEdits) != 1 || callerEdits[0].NewText != "renamed" {
		t.Fatalf("expected only the A call site in Caller renamed, got %+v", callerEdits)
	}

	applyWorkspaceEditOnDisk(t, edit)

	wantA := `<?php
namespace App;
class A implements I {
    public int $renamed = 1;
    public function go(): void {
        $this->renamed++;
    }
}
`
	if got := readTestFile(t, aPath); got != wantA {
		t.Fatalf("unexpected A after rename.\nwant:\n%s\ngot:\n%s", wantA, got)
	}
	if got := readTestFile(t, bPath); got != bSrc {
		t.Fatalf("interface sibling B must remain unchanged after renaming A::$value.\nwant:\n%s\ngot:\n%s", bSrc, got)
	}
	wantCaller := `<?php
namespace App;
function touch(A $a, B $b): void {
    $a->renamed = 3;
    echo $b->value;
}
`
	if got := readTestFile(t, callerPath); got != wantCaller {
		t.Fatalf("unexpected Caller after rename.\nwant:\n%s\ngot:\n%s", wantCaller, got)
	}
	if got := readTestFile(t, iPath); got != iSrc {
		t.Fatalf("interface I must remain unchanged.\nwant:\n%s\ngot:\n%s", iSrc, got)
	}
}
