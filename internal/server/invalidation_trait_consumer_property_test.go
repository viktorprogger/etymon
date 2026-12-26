package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestTraitConsumerInvalidationDirectPropertyAdded(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")
	otherPath := filepath.Join(dir, "Other.php")

	tSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	cInitialSrc := `<?php
namespace App;
class C {
    use T;
}
`
	cWithValueSrc := `<?php
namespace App;
class C {
    use T;
    public int $value = 0;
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

	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cInitialSrc)
	writeFile(t, otherPath, otherSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	traitConsumerInvalidationDirectValuePos := func(content, marker string, nth int) protocol.Position {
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

	traitConsumerInvalidationDirectTUsage := func(symbolName string) (store.UsageInfo, bool) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			return store.UsageInfo{}, false
		}
		wantPos := traitConsumerInvalidationDirectValuePos(tSrc, "$this->value", 1)
		wantLine := int(wantPos.Line) + 1 // stored lines are 1-based
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != symbolName ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			return usage, false
		}
		return usage, true
	}

	// Setup: T has no consumer declaration, so $this->value stays bare and the
	// unrelated Other::$value family must not capture it.
	if usage, ok := traitConsumerInvalidationDirectTUsage("value"); !ok {
		t.Fatalf("setup: expected T $this->value to stay bare \"value\", got %+v", usage)
	}
	otherRefs, err := idx.FindAllReferences("App\\Other::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(Other::$value) failed: %v", err)
	}
	for _, ref := range otherRefs {
		if filepath.Clean(ref.FilePath) == filepath.Clean(tPath) {
			t.Fatalf("setup: unrelated App\\Other::$value family must not include T usage: %+v", otherRefs)
		}
	}

	// Add the property to the consuming class, then invalidate only C.php.
	writeFile(t, cPath, cWithValueSrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	if usage, ok := traitConsumerInvalidationDirectTUsage("App\\C::$value"); !ok {
		t.Errorf("T $this->value must re-resolve to App\\C::$value after consumer property added, got %+v", usage)
	}

	refs, err := idx.FindAllReferences("App\\C::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\C::$value) failed: %v", err)
	}
	if len(refs) != 1 {
		t.Errorf("FindAllReferences(App\\C::$value) must include exactly the T usage, got %+v", refs)
	} else {
		wantPos := traitConsumerInvalidationDirectValuePos(tSrc, "$this->value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		ref := refs[0]
		if ref.SymbolName != "App\\C::$value" ||
			filepath.Clean(ref.FilePath) != filepath.Clean(tPath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len("value") {
			t.Errorf("App\\C::$value reference mismatch: got %+v, want T.php %d:%d-%d:%d", ref, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}
	otherRefs, err = idx.FindAllReferences("App\\Other::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(Other::$value) after C change failed: %v", err)
	}
	for _, ref := range otherRefs {
		if filepath.Clean(ref.FilePath) == filepath.Clean(tPath) {
			t.Errorf("unrelated App\\Other::$value family must not include T usage after C property added: %+v", otherRefs)
		}
	}

	// Rename from the C declaration must include T's usage.
	declPos := positionOf(t, cWithValueSrc, "$value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(cPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename from C::$value failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename from C::$value returned nil workspace edit")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantCSrc := `<?php
namespace App;
class C {
    use T;
    public int $renamed = 0;
}
`
	wantTSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->renamed;
    }
}
`
	if got := readTestFile(t, cPath); got != wantCSrc {
		t.Errorf("unexpected C.php after rename.\nwant:\n%s\ngot:\n%s", wantCSrc, got)
	}
	if got := readTestFile(t, tPath); got != wantTSrc {
		t.Errorf("unexpected T.php after rename.\nwant:\n%s\ngot:\n%s", wantTSrc, got)
	}
	if got := readTestFile(t, otherPath); got != otherSrc {
		t.Errorf("unrelated Other.php must stay byte-identical after rename.\nwant:\n%s\ngot:\n%s", otherSrc, got)
	}
}

func TestTraitConsumerInvalidationInheritedPropertyAdded(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	pPath := filepath.Join(dir, "P.php")
	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")

	pInitialSrc := `<?php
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
	tSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    use T;
}
`

	writeFile(t, pPath, pInitialSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	traitConsumerInvalidationInheritedValuePos := func(content, marker string, nth int) protocol.Position {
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

	traitConsumerInvalidationInheritedTUsage := func(symbolName string) (store.UsageInfo, bool) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			return store.UsageInfo{}, false
		}
		wantPos := traitConsumerInvalidationInheritedValuePos(tSrc, "$this->value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != symbolName ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			return usage, false
		}
		return usage, true
	}

	if usage, ok := traitConsumerInvalidationInheritedTUsage("value"); !ok {
		t.Fatalf("setup: expected T $this->value to stay bare \"value\", got %+v", usage)
	}

	// Add the property to the base class, then invalidate only P.php.
	writeFile(t, pPath, pWithValueSrc)
	ts.invalidator.Schedule(pPath, false)
	ts.reindexQueue.Wait()

	if usage, ok := traitConsumerInvalidationInheritedTUsage("App\\P::$value"); !ok {
		t.Errorf("T $this->value must re-resolve to App\\P::$value after inherited property added, got %+v", usage)
	}

	refs, err := idx.FindAllReferences("App\\P::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) failed: %v", err)
	}
	wantPos := traitConsumerInvalidationInheritedValuePos(tSrc, "$this->value", 1)
	wantLine := int(wantPos.Line) + 1
	wantCol := int(wantPos.Character)
	if len(refs) != 1 {
		t.Errorf("FindAllReferences(App\\P::$value) must include exactly the T usage, got %+v", refs)
	} else {
		ref := refs[0]
		if ref.SymbolName != "App\\P::$value" ||
			filepath.Clean(ref.FilePath) != filepath.Clean(tPath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len("value") {
			t.Errorf("App\\P::$value reference mismatch: got %+v, want T.php %d:%d-%d:%d", ref, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	// Rename from the P declaration must include T's usage.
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

	wantPSrc := `<?php
namespace App;
class P {
    public int $renamed = 0;
}
`
	wantTSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->renamed;
    }
}
`
	if got := readTestFile(t, pPath); got != wantPSrc {
		t.Errorf("unexpected P.php after rename.\nwant:\n%s\ngot:\n%s", wantPSrc, got)
	}
	if got := readTestFile(t, tPath); got != wantTSrc {
		t.Errorf("unexpected T.php after rename.\nwant:\n%s\ngot:\n%s", wantTSrc, got)
	}
	if got := readTestFile(t, cPath); got != cSrc {
		t.Errorf("unexpected C.php after rename.\nwant:\n%s\ngot:\n%s", cSrc, got)
	}
}

func TestTraitConsumerInvalidationTraitUseAdded(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")

	tSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	cInitialSrc := `<?php
namespace App;
class C {
    public int $value = 0;
}
`
	cWithTraitUseSrc := `<?php
namespace App;
class C {
    use T;
    public int $value = 0;
}
`

	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cInitialSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	traitConsumerInvalidationTraitUseValuePos := func(content, marker string, nth int) protocol.Position {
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

	traitConsumerInvalidationTraitUseTUsage := func(symbolName string) (store.UsageInfo, bool) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			return store.UsageInfo{}, false
		}
		wantPos := traitConsumerInvalidationTraitUseValuePos(tSrc, "$this->value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != symbolName ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			return usage, false
		}
		return usage, true
	}

	if usage, ok := traitConsumerInvalidationTraitUseTUsage("value"); !ok {
		t.Fatalf("setup: expected T $this->value to stay bare \"value\", got %+v", usage)
	}

	// Link C to T, then invalidate only C.php.
	writeFile(t, cPath, cWithTraitUseSrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	if usage, ok := traitConsumerInvalidationTraitUseTUsage("App\\C::$value"); !ok {
		t.Errorf("T $this->value must re-resolve to App\\C::$value after trait use added, got %+v", usage)
	}

	refs, err := idx.FindAllReferences("App\\C::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\C::$value) failed: %v", err)
	}
	wantPos := traitConsumerInvalidationTraitUseValuePos(tSrc, "$this->value", 1)
	wantLine := int(wantPos.Line) + 1
	wantCol := int(wantPos.Character)
	if len(refs) != 1 {
		t.Errorf("FindAllReferences(App\\C::$value) must include exactly the T usage, got %+v", refs)
	} else {
		ref := refs[0]
		if ref.SymbolName != "App\\C::$value" ||
			filepath.Clean(ref.FilePath) != filepath.Clean(tPath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len("value") {
			t.Errorf("App\\C::$value reference mismatch: got %+v, want T.php %d:%d-%d:%d", ref, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}
}
