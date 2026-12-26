package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestBulkTraitConsumerPropertyInitialPassResolutionAndRename pins PJ-011 for
// the server: when the workspace is indexed through the initial bulk pass
// (files exist before the indexer starts, Pass 2 runs against the immutable
// SnapshotLookup, and neither indexFiles nor ReindexFile is called), a
// property read inside a trait chain must still resolve to the consuming
// class's declaration through the snapshot's transitive trait consumers.
//
// T3 is used by T2, T2 by T1, T1 by C, and C declares $value. Every
// `$this->value` in T3/T2/T1 must land in the App\C::$value family so that
// FindAllReferences sees the whole chain and rename from C's declaration
// rewrites every trait usage, C's own usage, and the typed caller site while
// leaving the unrelated Other family and untyped accesses untouched.
func TestBulkTraitConsumerPropertyInitialPassResolutionAndRename(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	t3Path := filepath.Join(root, "T3.php")
	t2Path := filepath.Join(root, "T2.php")
	t1Path := filepath.Join(root, "T1.php")
	cPath := filepath.Join(root, "C.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	t3Src := `<?php
namespace App;
trait T3 {
    public function readT3(): int {
        return $this->value;
    }
}
`
	t2Src := `<?php
namespace App;
trait T2 {
    use T3;
    public function readT2(): int {
        return $this->value;
    }
}
`
	t1Src := `<?php
namespace App;
trait T1 {
    use T2;
    public function readT1(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C {
    use T1;
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(C $c, Other $o, $u): void {
    echo $c->value;
    echo $o->value;
    echo $u->value;
}
`

	// Fixture is on disk BEFORE the indexer starts so the whole workspace is
	// indexed by the initial bulk pass only.
	writeFile(t, t3Path, t3Src)
	writeFile(t, t2Path, t2Src)
	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	// bulkTraitConsumerValuePosition locates marker and moves the cursor onto
	// the trailing `value` identifier token, never onto `$`, `$this`, or `->`.
	bulkTraitConsumerValuePosition := func(t *testing.T, content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, "value")
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier value", marker)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions
		return pos
	}

	fixture := []struct {
		name    string
		path    string
		content string
	}{
		{"T3", t3Path, t3Src},
		{"T2", t2Path, t2Src},
		{"T1", t1Path, t1Src},
		{"C", cPath, cSrc},
		{"Other", otherPath, otherSrc},
		{"Caller", callerPath, callerSrc},
	}

	// usageRefKey renders the stored usage position (1-based line, byte column
	// of the member token) for the given marker.
	usageRefKey := func(t *testing.T, path, content, marker string, nth int) string {
		t.Helper()
		pos := bulkTraitConsumerValuePosition(t, content, marker, nth)
		return fmt.Sprintf("%s:%d:%d", filepath.Clean(path), pos.Line+1, pos.Character)
	}

	// sortedRefKeys renders a reference key set for failure messages.
	sortedRefKeys := func(keys map[string]bool) []string {
		out := make([]string, 0, len(keys))
		for key := range keys {
			out = append(out, key)
		}
		sort.Strings(out)
		return out
	}

	// propertyUsageAt returns the single `::$value` usage in the file and
	// asserts it is the canonical App\C::$value family member at wantPos.
	propertyUsageAt := func(t *testing.T, label, path, content, marker string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(path)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", label, err)
		}
		wantPos := bulkTraitConsumerValuePosition(t, content, marker, 1)
		wantLine, wantCol := int(wantPos.Line)+1, int(wantPos.Character)
		matched := 0
		for _, usage := range usages {
			if !strings.HasSuffix(usage.SymbolName, "::$value") {
				continue
			}
			matched++
			if usage.SymbolName != "App\\C::$value" {
				t.Errorf("%s: $this->value symbol = %q, want %q after initial bulk snapshot pass",
					label, usage.SymbolName, "App\\C::$value")
			}
			if usage.Line != wantLine || usage.Col != wantCol {
				t.Errorf("%s: usage position = %d:%d, want %d:%d", label, usage.Line, usage.Col, wantLine, wantCol)
			}
		}
		if matched != 1 {
			t.Errorf("%s: expected exactly 1 property usage in file, got %d: %+v", label, matched, usages)
		}
	}

	// 1. Initial bulk snapshot pass must canonicalize every trait-chain read
	// onto the consuming class declaration App\C::$value.
	for _, tr := range []struct {
		name    string
		path    string
		content string
	}{
		{"T3", t3Path, t3Src},
		{"T2", t2Path, t2Src},
		{"T1", t1Path, t1Src},
		{"C", cPath, cSrc},
	} {
		propertyUsageAt(t, tr.name, tr.path, tr.content, "$this->value")
	}

	// 2. The whole trait chain plus the typed caller site share one family.
	for _, owner := range []string{"App\\C", "App\\T1", "App\\T2", "App\\T3"} {
		family, err := idx.MemberFamily(owner, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", owner, err)
		}
		if len(family) != 1 || family[0].Name != "App\\C::$value" {
			t.Fatalf("MemberFamily(%s, $value) = %+v, want exactly [App\\C::$value]", owner, family)
		}
	}

	refs, err := idx.FindAllReferences("App\\C::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\C::$value) failed: %v", err)
	}
	refKeys := make(map[string]bool, len(refs))
	for _, ref := range refs {
		refKeys[fmt.Sprintf("%s:%d:%d", filepath.Clean(ref.FilePath), ref.Line, ref.Col)] = true
		if ref.SymbolName != "App\\C::$value" {
			t.Errorf("FindAllReferences returned foreign symbol %q at %s:%d:%d",
				ref.SymbolName, filepath.Base(ref.FilePath), ref.Line, ref.Col)
		}
	}
	wantPositions := []string{
		usageRefKey(t, t3Path, t3Src, "$this->value", 1),
		usageRefKey(t, t2Path, t2Src, "$this->value", 1),
		usageRefKey(t, t1Path, t1Src, "$this->value", 1),
		usageRefKey(t, cPath, cSrc, "$this->value", 1),
		usageRefKey(t, callerPath, callerSrc, "$c->value", 1),
	}
	for _, key := range wantPositions {
		if !refKeys[key] {
			t.Errorf("FindAllReferences(App\\C::$value) missing position %s; got %v", key, sortedRefKeys(refKeys))
		}
	}
	for _, excluded := range []struct {
		label string
		key   string
	}{
		{"Other $this->value", usageRefKey(t, otherPath, otherSrc, "$this->value", 1)},
		{"Caller $o->value", usageRefKey(t, callerPath, callerSrc, "$o->value", 1)},
	} {
		if refKeys[excluded.key] {
			t.Errorf("FindAllReferences(App\\C::$value) must not include %s (%s)", excluded.label, excluded.key)
		}
	}

	// 3. Rename from C's declaration: single declaration family, so no dialog
	// is ever shown, and the edit set is the declaration plus every chain read
	// plus the typed caller site.
	dialogCalls := 0
	ctx := &glsp.Context{Call: func(method string, params any, result any) {
		dialogCalls++
		if pointer, ok := result.(**protocol.MessageActionItem); ok {
			*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
		}
	}}
	declPos := positionOf(t, cSrc, "$value", 1)
	edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(cPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename at C declaration failed: %v", err)
	}
	if dialogCalls != 0 {
		t.Errorf("HandleRename invoked the dialog %d time(s), want 0 for a single-declaration property family", dialogCalls)
	}
	if edit == nil {
		t.Fatal("HandleRename at C declaration returned nil edit")
	}

	// declarationEditKey covers the whole `$value` declaration token.
	declPosValue := positionOf(t, cSrc, "$value", 1)
	declarationEditKey := fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(cPath),
		declPosValue.Line, declPosValue.Character,
		declPosValue.Line, declPosValue.Character+uint32(len("$value")), //nolint:gosec // ASCII test fixture positions
		"$renamed")
	// memberEditKey covers only the `value` identifier token of an access.
	memberEditKey := func(t *testing.T, path, content, marker string, nth int) string {
		t.Helper()
		pos := bulkTraitConsumerValuePosition(t, content, marker, nth)
		return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
			filepath.Base(path),
			pos.Line, pos.Character,
			pos.Line, pos.Character+uint32(len("value")), //nolint:gosec // ASCII test fixture positions
			"renamed")
	}

	wantEdits := []string{
		declarationEditKey,
		memberEditKey(t, t3Path, t3Src, "$this->value", 1),
		memberEditKey(t, t2Path, t2Src, "$this->value", 1),
		memberEditKey(t, t1Path, t1Src, "$this->value", 1),
		memberEditKey(t, cPath, cSrc, "$this->value", 1),
		memberEditKey(t, callerPath, callerSrc, "$c->value", 1),
	}
	sort.Strings(wantEdits)

	known := make(map[string]bool, len(fixture))
	for _, f := range fixture {
		known[filepath.Clean(f.path)] = true
	}
	byFile := collectRenameEdits(t, edit)
	gotEdits := make([]string, 0, len(wantEdits))
	for path, edits := range byFile {
		if !known[path] {
			t.Errorf("rename produced edits for unexpected file %s: %+v", path, edits)
			continue
		}
		for _, e := range edits {
			gotEdits = append(gotEdits, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
				filepath.Base(path),
				e.Range.Start.Line, e.Range.Start.Character,
				e.Range.End.Line, e.Range.End.Character,
				e.NewText))
		}
	}
	sort.Strings(gotEdits)
	if len(gotEdits) != len(wantEdits) {
		t.Errorf("rename edit count = %d, want %d.\nwant: %v\ngot:  %v", len(gotEdits), len(wantEdits), wantEdits, gotEdits)
	}
	for i := range wantEdits {
		if i >= len(gotEdits) || gotEdits[i] != wantEdits[i] {
			t.Errorf("exact edit set mismatch.\nwant: %v\ngot:  %v", wantEdits, gotEdits)
			break
		}
	}

	// 4. Apply the edit and check disk: the trait chain, C and the typed
	// caller site are rewritten; Other, `$o` and `$u` stay untouched.
	applyWorkspaceEditOnDisk(t, edit)

	wantT3 := `<?php
namespace App;
trait T3 {
    public function readT3(): int {
        return $this->renamed;
    }
}
`
	wantT2 := `<?php
namespace App;
trait T2 {
    use T3;
    public function readT2(): int {
        return $this->renamed;
    }
}
`
	wantT1 := `<?php
namespace App;
trait T1 {
    use T2;
    public function readT1(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C {
    use T1;
    public int $renamed = 0;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(C $c, Other $o, $u): void {
    echo $c->renamed;
    echo $o->value;
    echo $u->value;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"T3.php", t3Path, wantT3},
		{"T2.php", t2Path, wantT2},
		{"T1.php", t1Path, wantT1},
		{"C.php", cPath, wantC},
		{"Caller.php", callerPath, wantCaller},
		{"Other.php", otherPath, otherSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("unexpected %s after rename.\nwant:\n%s\ngot:\n%s", tc.name, tc.want, got)
		}
	}
}
