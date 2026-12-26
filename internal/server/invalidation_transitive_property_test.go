package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestTransitivePropertyInvalidationTraitChainAddRemove(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	tPath := filepath.Join(dir, "T.php")
	t1Path := filepath.Join(dir, "T1.php")
	cPath := filepath.Join(dir, "C.php")

	tBaseSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	tWithValueSrc := `<?php
namespace App;
trait T {
    public int $value = 0;
    public function readT(): int {
        return $this->value;
    }
}
`
	tRenamedSrc := `<?php
namespace App;
trait T {
    public int $renamed = 0;
    public function readT(): int {
        return $this->renamed;
    }
}
`
	t1Src := `<?php
namespace App;
trait T1 {
    use T;
    public function readT1(): int {
        return $this->value;
    }
}
`
	t1RenamedSrc := `<?php
namespace App;
trait T1 {
    use T;
    public function readT1(): int {
        return $this->renamed;
    }
}
`
	cSrc := `<?php
namespace App;
class C {
    use T1;
    public function readC(): int {
        return $this->value;
    }
}
`
	cRenamedSrc := `<?php
namespace App;
class C {
    use T1;
    public function readC(): int {
        return $this->renamed;
    }
}
`

	writeFile(t, tPath, tBaseSrc)
	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	transitivePropertyInvalidationTraitChainValuePos := func(content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, "value")
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier value", marker)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], "value") {
			t.Fatalf("position %+v does not target value identifier in line %q (marker %q)", pos, line, marker)
		}
		return pos
	}

	transitivePropertyInvalidationTraitChainAssertUsage := func(filePath, src, marker string, nth int, wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(filePath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(filePath), err)
		}
		wantPos := transitivePropertyInvalidationTraitChainValuePos(src, marker, nth)
		wantLine := int(wantPos.Line) + 1 // stored lines are 1-based
		wantCol := int(wantPos.Character)
		var found *store.UsageInfo
		for i := range usages {
			usage := usages[i]
			if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
				usage.Line == wantLine && usage.Col == wantCol {
				found = &usages[i]
				break
			}
		}
		if found == nil {
			t.Errorf("%s: missing usage at %s:%d:%d, want symbol %q; usages=%+v",
				filepath.Base(filePath), filepath.Base(filePath), wantLine, wantCol, wantSymbol, usages)
			return
		}
		usage := *found
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(filePath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("%s: usage mismatch: got %+v, want symbol %q at %s:%d:%d-%d:%d",
				filepath.Base(filePath), usage, wantSymbol,
				filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	transitivePropertyInvalidationTraitChainAssertRef := func(refs []store.UsageInfo, wantSymbol, filePath, src, marker string, nth int) {
		t.Helper()
		wantPos := transitivePropertyInvalidationTraitChainValuePos(src, marker, nth)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		for _, ref := range refs {
			if filepath.Clean(ref.FilePath) != filepath.Clean(filePath) {
				continue
			}
			if ref.SymbolName != wantSymbol ||
				ref.Line != wantLine ||
				ref.Col != wantCol ||
				ref.EndLine != wantLine ||
				ref.EndCol != wantCol+len("value") {
				t.Errorf("FindAllReferences(%s) %s mismatch: got %+v, want %d:%d-%d:%d",
					wantSymbol, filepath.Base(filePath), ref, wantLine, wantCol, wantLine, wantCol+len("value"))
			}
			return
		}
		t.Errorf("FindAllReferences(%s) missing %s usage at %d:%d; refs=%+v",
			wantSymbol, filepath.Base(filePath), wantLine, wantCol, refs)
	}

	// Setup: no declaration anywhere in the chain, so every read stays bare.
	transitivePropertyInvalidationTraitChainAssertUsage(tPath, tBaseSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitChainAssertUsage(t1Path, t1Src, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitChainAssertUsage(cPath, cSrc, "$this->value", 1, "value")

	// Add the property to the deepest trait T and invalidate only T.php. The
	// cascade must reach both indirect trait consumers T1 and C.
	writeFile(t, tPath, tWithValueSrc)
	ts.invalidator.Schedule(tPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationTraitChainAssertUsage(tPath, tWithValueSrc, "$this->value", 1, "App\\T::$value")
	transitivePropertyInvalidationTraitChainAssertUsage(t1Path, t1Src, "$this->value", 1, "App\\T::$value")
	transitivePropertyInvalidationTraitChainAssertUsage(cPath, cSrc, "$this->value", 1, "App\\T::$value")

	refs, err := idx.FindAllReferences("App\\T::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\T::$value) failed: %v", err)
	}
	if len(refs) != 3 {
		t.Errorf("FindAllReferences(App\\T::$value) must include T, T1, and C usages, got %+v", refs)
	}
	transitivePropertyInvalidationTraitChainAssertRef(refs, "App\\T::$value", tPath, tWithValueSrc, "$this->value", 1)
	transitivePropertyInvalidationTraitChainAssertRef(refs, "App\\T::$value", t1Path, t1Src, "$this->value", 1)
	transitivePropertyInvalidationTraitChainAssertRef(refs, "App\\T::$value", cPath, cSrc, "$this->value", 1)

	// Rename from the single trait declaration must edit the whole chain.
	declPos := positionOf(t, tWithValueSrc, "$value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename from T::$value failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename from T::$value returned nil workspace edit")
	}
	allowedRenameFiles := map[string]bool{
		filepath.Clean(tPath):  true,
		filepath.Clean(t1Path): true,
		filepath.Clean(cPath):  true,
	}
	for path, edits := range collectRenameEdits(t, edit) {
		if !allowedRenameFiles[filepath.Clean(path)] {
			t.Errorf("rename from T::$value produced edits for unexpected file %s: %+v", path, edits)
		}
	}
	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, tPath); got != tRenamedSrc {
		t.Errorf("unexpected T.php after rename.\nwant:\n%s\ngot:\n%s", tRenamedSrc, got)
	}
	if got := readTestFile(t, t1Path); got != t1RenamedSrc {
		t.Errorf("unexpected T1.php after rename.\nwant:\n%s\ngot:\n%s", t1RenamedSrc, got)
	}
	if got := readTestFile(t, cPath); got != cRenamedSrc {
		t.Errorf("unexpected C.php after rename.\nwant:\n%s\ngot:\n%s", cRenamedSrc, got)
	}

	// Restore the canonical post-add baseline before exercising removal.
	writeFile(t, tPath, tWithValueSrc)
	writeFile(t, t1Path, t1Src)
	writeFile(t, cPath, cSrc)

	// Remove the property from T and invalidate only T.php. Every indirect
	// consumer must revert to a bare usage and no canonical trait row may stay.
	writeFile(t, tPath, tBaseSrc)
	ts.invalidator.Schedule(tPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationTraitChainAssertUsage(tPath, tBaseSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitChainAssertUsage(t1Path, t1Src, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitChainAssertUsage(cPath, cSrc, "$this->value", 1, "value")

	refs, err = idx.FindAllReferences("App\\T::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\T::$value) after removal failed: %v", err)
	}
	if len(refs) != 0 {
		t.Errorf("FindAllReferences(App\\T::$value) after removal must be empty, got %+v", refs)
	}
}

func TestTransitivePropertyInvalidationTraitClassBranchAddRemove(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	tPath := filepath.Join(dir, "T.php")
	pPath := filepath.Join(dir, "P.php")
	cPath := filepath.Join(dir, "C.php")

	tBaseSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	tWithValueSrc := `<?php
namespace App;
trait T {
    public int $value = 0;
    public function readT(): int {
        return $this->value;
    }
}
`
	pSrc := `<?php
namespace App;
class P {
    use T;
    public function readP(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    public function readC(): int {
        return $this->value;
    }
}
`

	writeFile(t, tPath, tBaseSrc)
	writeFile(t, pPath, pSrc)
	writeFile(t, cPath, cSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	transitivePropertyInvalidationTraitClassValuePos := func(content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, "value")
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier value", marker)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], "value") {
			t.Fatalf("position %+v does not target value identifier in line %q (marker %q)", pos, line, marker)
		}
		return pos
	}

	transitivePropertyInvalidationTraitClassAssertUsage := func(filePath, src, marker string, nth int, wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(filePath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(filePath), err)
		}
		wantPos := transitivePropertyInvalidationTraitClassValuePos(src, marker, nth)
		wantLine := int(wantPos.Line) + 1 // stored lines are 1-based
		wantCol := int(wantPos.Character)
		var found *store.UsageInfo
		for i := range usages {
			usage := usages[i]
			if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
				usage.Line == wantLine && usage.Col == wantCol {
				found = &usages[i]
				break
			}
		}
		if found == nil {
			t.Errorf("%s: missing usage at %s:%d:%d, want symbol %q; usages=%+v",
				filepath.Base(filePath), filepath.Base(filePath), wantLine, wantCol, wantSymbol, usages)
			return
		}
		usage := *found
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(filePath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("%s: usage mismatch: got %+v, want symbol %q at %s:%d:%d-%d:%d",
				filepath.Base(filePath), usage, wantSymbol,
				filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	// Setup: the trait property is absent, so all three reads stay bare.
	transitivePropertyInvalidationTraitClassAssertUsage(tPath, tBaseSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitClassAssertUsage(pPath, pSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitClassAssertUsage(cPath, cSrc, "$this->value", 1, "value")

	// Add the property to T and invalidate only T.php. The cascade must pass
	// through the directly using class P to the inheriting class C.
	writeFile(t, tPath, tWithValueSrc)
	ts.invalidator.Schedule(tPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationTraitClassAssertUsage(tPath, tWithValueSrc, "$this->value", 1, "App\\T::$value")
	transitivePropertyInvalidationTraitClassAssertUsage(pPath, pSrc, "$this->value", 1, "App\\T::$value")
	transitivePropertyInvalidationTraitClassAssertUsage(cPath, cSrc, "$this->value", 1, "App\\T::$value")

	refs, err := idx.FindAllReferences("App\\T::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\T::$value) failed: %v", err)
	}
	if len(refs) != 3 {
		t.Errorf("FindAllReferences(App\\T::$value) must include T, P, and C usages, got %+v", refs)
	}

	// Remove the property from T and invalidate only T.php; every usage in the
	// chain must revert to bare and the canonical family must disappear.
	writeFile(t, tPath, tBaseSrc)
	ts.invalidator.Schedule(tPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationTraitClassAssertUsage(tPath, tBaseSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitClassAssertUsage(pPath, pSrc, "$this->value", 1, "value")
	transitivePropertyInvalidationTraitClassAssertUsage(cPath, cSrc, "$this->value", 1, "value")

	refs, err = idx.FindAllReferences("App\\T::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\T::$value) after removal failed: %v", err)
	}
	if len(refs) != 0 {
		t.Errorf("FindAllReferences(App\\T::$value) after removal must be empty, got %+v", refs)
	}
}

func TestTransitivePropertyInvalidationPureInheritanceConsumerAdd(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	pPath := filepath.Join(dir, "P.php")
	cPath := filepath.Join(dir, "C.php")
	fPath := filepath.Join(dir, "F.php")

	pBaseSrc := `<?php
namespace App;
class P {
}
`
	pWithValueSrc := `<?php
namespace App;
class P {
    public int $value = 0;
}
`
	pRenamedSrc := `<?php
namespace App;
class P {
    public int $renamed = 0;
}
`
	cSrc := `<?php
namespace App;
class C extends P {
}
`
	fSrc := `<?php
namespace App;
function inspectC(C $c): void {
    echo $c->value;
}
`
	fRenamedSrc := `<?php
namespace App;
function inspectC(C $c): void {
    echo $c->renamed;
}
`

	writeFile(t, pPath, pBaseSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, fPath, fSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	transitivePropertyInvalidationInheritanceValuePos := func(content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, "value")
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier value", marker)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], "value") {
			t.Fatalf("position %+v does not target value identifier in line %q (marker %q)", pos, line, marker)
		}
		return pos
	}

	transitivePropertyInvalidationInheritanceAssertUsage := func(filePath, src, marker string, nth int, wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(filePath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(filePath), err)
		}
		wantPos := transitivePropertyInvalidationInheritanceValuePos(src, marker, nth)
		wantLine := int(wantPos.Line) + 1 // stored lines are 1-based
		wantCol := int(wantPos.Character)
		var found *store.UsageInfo
		for i := range usages {
			usage := usages[i]
			if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
				usage.Line == wantLine && usage.Col == wantCol {
				found = &usages[i]
				break
			}
		}
		if found == nil {
			t.Errorf("%s: missing usage at %s:%d:%d, want symbol %q; usages=%+v",
				filepath.Base(filePath), filepath.Base(filePath), wantLine, wantCol, wantSymbol, usages)
			return
		}
		usage := *found
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(filePath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("%s: usage mismatch: got %+v, want symbol %q at %s:%d:%d-%d:%d",
				filepath.Base(filePath), usage, wantSymbol,
				filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	// Setup: P has no property, so the free-function usage through C stays bare.
	transitivePropertyInvalidationInheritanceAssertUsage(fPath, fSrc, "$c->value", 1, "value")
	refs, err := idx.FindAllReferences("App\\P::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) setup failed: %v", err)
	}
	if len(refs) != 0 {
		t.Errorf("setup: FindAllReferences(App\\P::$value) must be empty, got %+v", refs)
	}

	// Add the property to P and invalidate only P.php. The consumer F is two
	// inheritance hops away (P -> C -> F) and must re-resolve.
	writeFile(t, pPath, pWithValueSrc)
	ts.invalidator.Schedule(pPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationInheritanceAssertUsage(fPath, fSrc, "$c->value", 1, "App\\P::$value")

	refs, err = idx.FindAllReferences("App\\P::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) failed: %v", err)
	}
	if len(refs) != 1 {
		t.Errorf("FindAllReferences(App\\P::$value) must include exactly the F usage, got %+v", refs)
	} else {
		wantPos := transitivePropertyInvalidationInheritanceValuePos(fSrc, "$c->value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		ref := refs[0]
		if ref.SymbolName != "App\\P::$value" ||
			filepath.Clean(ref.FilePath) != filepath.Clean(fPath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len("value") {
			t.Errorf("App\\P::$value reference mismatch: got %+v, want F.php %d:%d-%d:%d",
				ref, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	// Rename from the P declaration must edit F's dependent usage exactly.
	declPos := positionOf(t, pWithValueSrc, "$value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename from P::$value failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename from P::$value returned nil workspace edit")
	}
	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, pPath); got != pRenamedSrc {
		t.Errorf("unexpected P.php after rename.\nwant:\n%s\ngot:\n%s", pRenamedSrc, got)
	}
	if got := readTestFile(t, fPath); got != fRenamedSrc {
		t.Errorf("unexpected F.php after rename.\nwant:\n%s\ngot:\n%s", fRenamedSrc, got)
	}
	if got := readTestFile(t, cPath); got != cSrc {
		t.Errorf("unexpected C.php after rename.\nwant:\n%s\ngot:\n%s", cSrc, got)
	}
}

func TestTransitivePropertyInvalidationPureInheritanceConsumerRemove(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	pPath := filepath.Join(dir, "P.php")
	cPath := filepath.Join(dir, "C.php")
	fPath := filepath.Join(dir, "F.php")
	otherPath := filepath.Join(dir, "Other.php")

	pWithValueSrc := `<?php
namespace App;
class P {
    public int $value = 0;
}
`
	pBaseSrc := `<?php
namespace App;
class P {
}
`
	cSrc := `<?php
namespace App;
class C extends P {
}
`
	fSrc := `<?php
namespace App;
function inspectC(C $c): void {
    echo $c->value;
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
	otherRenamedSrc := `<?php
namespace App;
class Other {
    public int $renamed = 0;
    public function readOther(): int {
        return $this->renamed;
    }
}
`

	writeFile(t, pPath, pWithValueSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, fPath, fSrc)
	writeFile(t, otherPath, otherSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	transitivePropertyInvalidationRemoveValuePos := func(content, marker string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, "value")
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier value", marker)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], "value") {
			t.Fatalf("position %+v does not target value identifier in line %q (marker %q)", pos, line, marker)
		}
		return pos
	}

	transitivePropertyInvalidationRemoveAssertUsage := func(filePath, src, marker string, nth int, wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(filePath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(%s) failed: %v", filepath.Base(filePath), err)
		}
		wantPos := transitivePropertyInvalidationRemoveValuePos(src, marker, nth)
		wantLine := int(wantPos.Line) + 1 // stored lines are 1-based
		wantCol := int(wantPos.Character)
		var found *store.UsageInfo
		for i := range usages {
			usage := usages[i]
			if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
				usage.Line == wantLine && usage.Col == wantCol {
				found = &usages[i]
				break
			}
		}
		if found == nil {
			t.Errorf("%s: missing usage at %s:%d:%d, want symbol %q; usages=%+v",
				filepath.Base(filePath), filepath.Base(filePath), wantLine, wantCol, wantSymbol, usages)
			return
		}
		usage := *found
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(filePath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("%s: usage mismatch: got %+v, want symbol %q at %s:%d:%d-%d:%d",
				filepath.Base(filePath), usage, wantSymbol,
				filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	// Setup: P declares the property, so F through C resolves canonically.
	transitivePropertyInvalidationRemoveAssertUsage(fPath, fSrc, "$c->value", 1, "App\\P::$value")
	transitivePropertyInvalidationRemoveAssertUsage(otherPath, otherSrc, "$this->value", 1, "App\\Other::$value")

	// Remove the property from P and invalidate only P.php. F's usage must
	// revert to bare and the stale canonical P family must be empty.
	writeFile(t, pPath, pBaseSrc)
	ts.invalidator.Schedule(pPath, false)
	ts.reindexQueue.Wait()

	transitivePropertyInvalidationRemoveAssertUsage(fPath, fSrc, "$c->value", 1, "value")
	transitivePropertyInvalidationRemoveAssertUsage(otherPath, otherSrc, "$this->value", 1, "App\\Other::$value")

	refs, err := idx.FindAllReferences("App\\P::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) after removal failed: %v", err)
	}
	if len(refs) != 0 {
		t.Errorf("FindAllReferences(App\\P::$value) after removal must be empty, got %+v", refs)
	}

	// Renaming an unrelated family must not touch F.
	otherDeclPos := positionOf(t, otherSrc, "$value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(otherPath)},
			Position:     otherDeclPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename from Other::$value failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename from Other::$value returned nil workspace edit")
	}
	applyWorkspaceEditOnDisk(t, edit)
	if got := readTestFile(t, otherPath); got != otherRenamedSrc {
		t.Errorf("unexpected Other.php after unrelated rename.\nwant:\n%s\ngot:\n%s", otherRenamedSrc, got)
	}
	if got := readTestFile(t, fPath); got != fSrc {
		t.Errorf("F.php must stay byte-identical after unrelated rename.\nwant:\n%s\ngot:\n%s", fSrc, got)
	}
	if got := readTestFile(t, pPath); got != pBaseSrc {
		t.Errorf("P.php must stay byte-identical after unrelated rename.\nwant:\n%s\ngot:\n%s", pBaseSrc, got)
	}
	if got := readTestFile(t, cPath); got != cSrc {
		t.Errorf("C.php must stay byte-identical after unrelated rename.\nwant:\n%s\ngot:\n%s", cSrc, got)
	}
}
