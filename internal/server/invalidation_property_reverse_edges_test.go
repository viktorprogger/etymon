package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestPropertyInvalidationReverseEdgesPJ004DirectPropertyRemoved(t *testing.T) {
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
	cWithPropertySrc := `<?php
namespace App;
class C {
    use T;
    public int $value = 0;
}
`
	cWithoutPropertySrc := `<?php
namespace App;
class C {
    use T;
}
`

	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cWithPropertySrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	propertyInvalidationTokenPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	propertyInvalidationAssertTUsage := func(wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			t.Errorf("T.php usages = %+v, want exactly 1", usages)
			return
		}
		wantPos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("T $this->value usage = %+v, want symbol %q at T.php %d:%d-%d:%d",
				usage, wantSymbol, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	propertyInvalidationRefs := func(symbol string) []store.UsageInfo {
		t.Helper()
		refs, err := idx.FindAllReferences(symbol)
		if err != nil {
			t.Fatalf("FindAllReferences(%s) failed: %v", symbol, err)
		}
		return refs
	}

	propertyInvalidationAssertSingleRef := func(label, symbol, filePath, content, marker, token string, nth int) {
		t.Helper()
		refs := propertyInvalidationRefs(symbol)
		if len(refs) != 1 {
			t.Errorf("%s: FindAllReferences(%s) = %+v, want exactly 1 reference", label, symbol, refs)
			return
		}
		wantPos := propertyInvalidationTokenPos(content, marker, token, nth)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		ref := refs[0]
		if ref.SymbolName != symbol ||
			filepath.Clean(ref.FilePath) != filepath.Clean(filePath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len(token) {
			t.Errorf("%s: reference mismatch: got %+v, want %s %d:%d-%d:%d",
				label, ref, filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len(token))
		}
	}

	propertyInvalidationAssertTUsage("App\\C::$value")
	propertyInvalidationAssertSingleRef("setup", "App\\C::$value", tPath, tSrc, "$this->value", "value", 1)

	// Remove the property declaration from the direct consumer, then invalidate only C.php.
	writeFile(t, cPath, cWithoutPropertySrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationAssertTUsage("value")
	if refs := propertyInvalidationRefs("App\\C::$value"); len(refs) != 0 {
		t.Errorf("FindAllReferences(App\\C::$value) after property removal = %+v, want empty", refs)
	}

	// Rename at the formerly-resolved T usage must not produce stale edits.
	removePos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tPath)},
			Position:     removePos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename at bare T usage after property removal failed: %v", err)
	}
	if edit != nil {
		if byFile := collectRenameEdits(t, edit); len(byFile) != 0 {
			t.Errorf("expected no stale rename edits after App\\C::$value removal, got %+v", byFile)
		}
	}
}

func TestPropertyInvalidationReverseEdgesPJ004InheritedPropertyRemoved(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	pPath := filepath.Join(dir, "P.php")
	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")

	pWithPropertySrc := `<?php
namespace App;
class P {
    public int $value = 0;
}
`
	pWithoutPropertySrc := `<?php
namespace App;
class P {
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

	writeFile(t, pPath, pWithPropertySrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	propertyInvalidationTokenPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	propertyInvalidationAssertTUsage := func(wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			t.Errorf("T.php usages = %+v, want exactly 1", usages)
			return
		}
		wantPos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("T $this->value usage = %+v, want symbol %q at T.php %d:%d-%d:%d",
				usage, wantSymbol, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	propertyInvalidationAssertFamilyEmpty := func(typeName string) {
		t.Helper()
		family, err := idx.MemberFamily(typeName, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", typeName, err)
		}
		if len(family) != 0 {
			t.Errorf("MemberFamily(%s, $value) = %+v, want empty", typeName, family)
		}
	}

	propertyInvalidationAssertTUsage("App\\P::$value")
	refs, err := idx.FindAllReferences("App\\P::$value")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) failed: %v", err)
	}
	if len(refs) != 1 || filepath.Clean(refs[0].FilePath) != filepath.Clean(tPath) {
		t.Errorf("setup: FindAllReferences(App\\P::$value) = %+v, want exactly the T usage", refs)
	}

	// Remove the property from the inherited parent, then invalidate only P.php.
	writeFile(t, pPath, pWithoutPropertySrc)
	ts.invalidator.Schedule(pPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationAssertTUsage("value")
	if refs, err := idx.FindAllReferences("App\\P::$value"); err != nil {
		t.Fatalf("FindAllReferences(App\\P::$value) after removal failed: %v", err)
	} else if len(refs) != 0 {
		t.Errorf("FindAllReferences(App\\P::$value) after removal = %+v, want empty", refs)
	}
	propertyInvalidationAssertFamilyEmpty("App\\P")
	propertyInvalidationAssertFamilyEmpty("App\\C")

	// Rename at the formerly-resolved T usage must not produce stale edits.
	removePos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tPath)},
			Position:     removePos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename at bare T usage after inherited property removal failed: %v", err)
	}
	if edit != nil {
		if byFile := collectRenameEdits(t, edit); len(byFile) != 0 {
			t.Errorf("expected no stale rename edits after App\\P::$value removal, got %+v", byFile)
		}
	}
}

func TestPropertyInvalidationReverseEdgesPJ005TraitUseRemoved(t *testing.T) {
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
	cWithTraitSrc := `<?php
namespace App;
class C {
    use T;
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`
	cWithoutTraitSrc := `<?php
namespace App;
class C {
    public int $value = 0;
    public function readC(): int {
        return $this->value;
    }
}
`

	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cWithTraitSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	propertyInvalidationTokenPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	propertyInvalidationAssertTUsage := func(wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			t.Errorf("T.php usages = %+v, want exactly 1", usages)
			return
		}
		wantPos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("T $this->value usage = %+v, want symbol %q at T.php %d:%d-%d:%d",
				usage, wantSymbol, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	propertyInvalidationAssertSingleRef := func(label, symbol, filePath, content, marker, token string, nth int) {
		t.Helper()
		refs, err := idx.FindAllReferences(symbol)
		if err != nil {
			t.Fatalf("%s: FindAllReferences(%s) failed: %v", label, symbol, err)
		}
		if len(refs) != 1 {
			t.Errorf("%s: FindAllReferences(%s) = %+v, want exactly 1 reference", label, symbol, refs)
			return
		}
		wantPos := propertyInvalidationTokenPos(content, marker, token, nth)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		ref := refs[0]
		if ref.SymbolName != symbol ||
			filepath.Clean(ref.FilePath) != filepath.Clean(filePath) ||
			ref.Line != wantLine ||
			ref.Col != wantCol ||
			ref.EndLine != wantLine ||
			ref.EndCol != wantCol+len(token) {
			t.Errorf("%s: reference mismatch: got %+v, want %s %d:%d-%d:%d",
				label, ref, filepath.Base(filePath), wantLine, wantCol, wantLine, wantCol+len(token))
		}
	}

	propertyInvalidationAssertFamily := func(label, typeName string, want ...string) {
		t.Helper()
		family, err := idx.MemberFamily(typeName, "$value")
		if err != nil {
			t.Fatalf("%s: MemberFamily(%s, $value) failed: %v", label, typeName, err)
		}
		got := make([]string, 0, len(family))
		for _, symbol := range family {
			got = append(got, symbol.Name)
		}
		if len(got) != len(want) {
			t.Errorf("%s: MemberFamily(%s, $value) = %v, want exactly %v", label, typeName, got, want)
			return
		}
		wantSet := make(map[string]bool, len(want))
		for _, name := range want {
			wantSet[name] = true
		}
		for _, name := range got {
			if !wantSet[name] {
				t.Errorf("%s: MemberFamily(%s, $value) = %v, want exactly %v", label, typeName, got, want)
				return
			}
		}
	}

	propertyInvalidationAssertTUsage("App\\C::$value")

	// Remove the trait use while keeping the property declaration, then invalidate only C.php.
	writeFile(t, cPath, cWithoutTraitSrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationAssertTUsage("value")
	propertyInvalidationAssertSingleRef("after trait use removed", "App\\C::$value", cPath, cWithoutTraitSrc, "$this->value", "value", 1)
	propertyInvalidationAssertFamily("after trait use removed", "App\\C", "App\\C::$value")

	// Family rename from C must still edit C's declaration and own usage, leaving T untouched.
	declPos := propertyInvalidationTokenPos(cWithoutTraitSrc, "public int $value", "$value", 1)
	edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(cPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("family rename from C declaration failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("family rename from C declaration returned nil workspace edit")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantCSrc := `<?php
namespace App;
class C {
    public int $renamed = 0;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	if got := readTestFile(t, cPath); got != wantCSrc {
		t.Errorf("unexpected C.php after family rename.\nwant:\n%s\ngot:\n%s", wantCSrc, got)
	}
	if got := readTestFile(t, tPath); got != tSrc {
		t.Errorf("T.php must stay byte-identical after family rename from C.\nwant:\n%s\ngot:\n%s", tSrc, got)
	}
}

func TestPropertyInvalidationReverseEdgesPJ006DeclaredTypeChanged(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	fooPath := filepath.Join(dir, "Foo.php")
	barPath := filepath.Join(dir, "Bar.php")
	otherPath := filepath.Join(dir, "Other.php")
	pPath := filepath.Join(dir, "P.php")
	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")

	fooSrc := `<?php
namespace App;
class Foo {
    public function run(): void {}
}
`
	barSrc := `<?php
namespace App;
class Bar {
    public function run(): void {}
}
`
	otherSrc := `<?php
namespace App;
class Other {
    public function run(): void {}
}
`
	pWithFooSrc := `<?php
namespace App;
class P {
    public Foo $value;
}
`
	pWithBarSrc := `<?php
namespace App;
class P {
    public Bar $value;
}
`
	tSrc := `<?php
namespace App;
trait T {
    public function readT(): void {
        $this->value->run();
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    use T;
}
`

	writeFile(t, fooPath, fooSrc)
	writeFile(t, barPath, barSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, pPath, pWithFooSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	propertyInvalidationTokenPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	propertyInvalidationTUsageAt := func(marker, token, wantSymbol string) {
		t.Helper()
		wantPos := propertyInvalidationTokenPos(tSrc, marker, token, 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		for _, usage := range usages {
			if usage.Line != wantLine || usage.Col != wantCol {
				continue
			}
			if usage.SymbolName != wantSymbol ||
				filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
				usage.EndLine != wantLine ||
				usage.EndCol != wantCol+len(token) {
				t.Errorf("T %s usage = %+v, want symbol %q at T.php %d:%d-%d:%d",
					token, usage, wantSymbol, wantLine, wantCol, wantLine, wantCol+len(token))
			}
			return
		}
		t.Errorf("no T %s usage at %d:%d; usages=%+v", token, wantLine, wantCol, usages)
	}

	propertyInvalidationAssertTRef := func(label, symbol string, want bool) {
		t.Helper()
		refs, err := idx.FindAllReferences(symbol)
		if err != nil {
			t.Fatalf("%s: FindAllReferences(%s) failed: %v", label, symbol, err)
		}
		containsT := false
		for _, ref := range refs {
			if filepath.Clean(ref.FilePath) == filepath.Clean(tPath) {
				containsT = true
			}
		}
		if containsT != want {
			t.Errorf("%s: FindAllReferences(%s) contains T = %v, want %v (refs=%+v)", label, symbol, containsT, want, refs)
		}
	}

	propertyInvalidationTUsageAt("$this->value->run()", "value", "App\\P::$value")
	propertyInvalidationTUsageAt("$this->value->run()", "run", "App\\Foo::run")
	propertyInvalidationAssertTRef("setup", "App\\Foo::run", true)
	propertyInvalidationAssertTRef("setup", "App\\Bar::run", false)
	propertyInvalidationAssertTRef("setup", "App\\Other::run", false)
	propertyInvalidationAssertTRef("setup", "App\\P::$value", true)

	// Change the declared property type from Foo to Bar and invalidate only P.php.
	writeFile(t, pPath, pWithBarSrc)
	ts.invalidator.Schedule(pPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationTUsageAt("$this->value->run()", "value", "App\\P::$value")
	propertyInvalidationTUsageAt("$this->value->run()", "run", "App\\Bar::run")
	propertyInvalidationAssertTRef("after type change", "App\\Foo::run", false)
	propertyInvalidationAssertTRef("after type change", "App\\Bar::run", true)
	propertyInvalidationAssertTRef("after type change", "App\\Other::run", false)
	propertyInvalidationAssertTRef("after type change", "App\\P::$value", true)

	// Rename P must still edit the P declaration and the T property usage while
	// leaving the method name and the unrelated same-named method untouched.
	declPos := propertyInvalidationTokenPos(pWithBarSrc, "public Bar $value", "$value", 1)
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
			Position:     declPos,
		},
		NewName: "renamed",
	})
	if err != nil {
		t.Fatalf("HandleRename from P declaration failed: %v", err)
	}
	if edit == nil {
		t.Fatalf("HandleRename from P declaration returned nil workspace edit")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantPSrc := `<?php
namespace App;
class P {
    public Bar $renamed;
}
`
	wantTSrc := `<?php
namespace App;
trait T {
    public function readT(): void {
        $this->renamed->run();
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
		t.Errorf("C.php must stay byte-identical after rename.\nwant:\n%s\ngot:\n%s", cSrc, got)
	}
	if got := readTestFile(t, fooPath); got != fooSrc {
		t.Errorf("Foo.php must stay byte-identical after rename.\nwant:\n%s\ngot:\n%s", fooSrc, got)
	}
	if got := readTestFile(t, barPath); got != barSrc {
		t.Errorf("Bar.php must stay byte-identical after rename.\nwant:\n%s\ngot:\n%s", barSrc, got)
	}
	if got := readTestFile(t, otherPath); got != otherSrc {
		t.Errorf("Other.php must stay byte-identical after rename.\nwant:\n%s\ngot:\n%s", otherSrc, got)
	}
}

func TestPropertyInvalidationReverseEdgesPJ007InheritanceEdgeToggled(t *testing.T) {
	ts := NewTestServer(t)
	dir := ts.tmpDir

	pPath := filepath.Join(dir, "P.php")
	tPath := filepath.Join(dir, "T.php")
	cPath := filepath.Join(dir, "C.php")

	pSrc := `<?php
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
	cInitialSrc := `<?php
namespace App;
class C {
    use T;
}
`
	cExtendsSrc := `<?php
namespace App;
class C extends P {
    use T;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cInitialSrc)

	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	idx.WaitForReady()
	t.Cleanup(func() { idx.Stop() })

	propertyInvalidationTokenPos := func(content, marker, token string, nth int) protocol.Position {
		t.Helper()
		pos := positionOf(t, content, marker, nth)
		offset := strings.LastIndex(marker, token)
		if offset < 0 {
			t.Fatalf("marker %q does not contain target identifier %q", marker, token)
		}
		pos.Character += uint32(offset) //nolint:gosec // ASCII fixture positions
		lines := strings.Split(content, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v outside content for marker %q", pos, marker)
		}
		line := lines[pos.Line]
		start := int(pos.Character)
		if start > len(line) || !strings.HasPrefix(line[start:], token) {
			t.Fatalf("position %+v does not target %q in line %q (marker %q)", pos, token, line, marker)
		}
		return pos
	}

	propertyInvalidationAssertTUsage := func(wantSymbol string) {
		t.Helper()
		usages, err := idx.FindUsagesByFile(tPath)
		if err != nil {
			t.Fatalf("FindUsagesByFile(T.php) failed: %v", err)
		}
		if len(usages) != 1 {
			t.Errorf("T.php usages = %+v, want exactly 1", usages)
			return
		}
		wantPos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
		wantLine := int(wantPos.Line) + 1
		wantCol := int(wantPos.Character)
		usage := usages[0]
		if usage.SymbolName != wantSymbol ||
			filepath.Clean(usage.FilePath) != filepath.Clean(tPath) ||
			usage.Line != wantLine ||
			usage.Col != wantCol ||
			usage.EndLine != wantLine ||
			usage.EndCol != wantCol+len("value") {
			t.Errorf("T $this->value usage = %+v, want symbol %q at T.php %d:%d-%d:%d",
				usage, wantSymbol, wantLine, wantCol, wantLine, wantCol+len("value"))
		}
	}

	propertyInvalidationAssertTRef := func(label, symbol string, want bool) {
		t.Helper()
		refs, err := idx.FindAllReferences(symbol)
		if err != nil {
			t.Fatalf("%s: FindAllReferences(%s) failed: %v", label, symbol, err)
		}
		containsT := false
		for _, ref := range refs {
			if filepath.Clean(ref.FilePath) == filepath.Clean(tPath) {
				containsT = true
			}
		}
		if containsT != want {
			t.Errorf("%s: FindAllReferences(%s) contains T = %v, want %v (refs=%+v)", label, symbol, containsT, want, refs)
		}
	}

	propertyInvalidationAssertFamily := func(label, typeName string, want ...string) {
		t.Helper()
		family, err := idx.MemberFamily(typeName, "$value")
		if err != nil {
			t.Fatalf("%s: MemberFamily(%s, $value) failed: %v", label, typeName, err)
		}
		got := make([]string, 0, len(family))
		for _, symbol := range family {
			got = append(got, symbol.Name)
		}
		if len(got) != len(want) {
			t.Errorf("%s: MemberFamily(%s, $value) = %v, want exactly %v", label, typeName, got, want)
			return
		}
		wantSet := make(map[string]bool, len(want))
		for _, name := range want {
			wantSet[name] = true
		}
		for _, name := range got {
			if !wantSet[name] {
				t.Errorf("%s: MemberFamily(%s, $value) = %v, want exactly %v", label, typeName, got, want)
				return
			}
		}
	}

	propertyInvalidationEditsFor := func(edit *protocol.WorkspaceEdit, path string) []protocol.TextEdit {
		t.Helper()
		var out []protocol.TextEdit
		for candidate, edits := range collectRenameEdits(t, edit) {
			if filepath.Clean(candidate) == filepath.Clean(path) {
				out = append(out, edits...)
			}
		}
		return out
	}

	propertyInvalidationRenameP := func(label string) *protocol.WorkspaceEdit {
		t.Helper()
		declPos := propertyInvalidationTokenPos(pSrc, "public int $value", "$value", 1)
		edit, err := ts.HandleRename(nil, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(pPath)},
				Position:     declPos,
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename from P declaration failed: %v", label, err)
		}
		if edit == nil {
			t.Fatalf("%s: HandleRename from P declaration returned nil workspace edit", label)
		}
		return edit
	}

	propertyInvalidationAssertTUsage("value")
	propertyInvalidationAssertTRef("setup", "App\\P::$value", false)
	propertyInvalidationAssertFamily("setup", "App\\C")

	// Add the inheritance edge to the trait consumer, then invalidate only C.php.
	writeFile(t, cPath, cExtendsSrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationAssertTUsage("App\\P::$value")
	propertyInvalidationAssertTRef("after extends added", "App\\P::$value", true)
	propertyInvalidationAssertFamily("after extends added", "App\\C", "App\\P::$value")

	propertyInvalidationWithExtendsEdit := propertyInvalidationRenameP("after extends added")
	tEdits := propertyInvalidationEditsFor(propertyInvalidationWithExtendsEdit, tPath)
	wantTUsagePos := propertyInvalidationTokenPos(tSrc, "$this->value", "value", 1)
	wantTEditRange := protocol.Range{
		Start: wantTUsagePos,
		End:   protocol.Position{Line: wantTUsagePos.Line, Character: wantTUsagePos.Character + uint32(len("value"))}, //nolint:gosec // ASCII fixture positions
	}
	if len(tEdits) != 1 {
		t.Errorf("after extends added: rename P edits for T.php = %+v, want exactly 1 property edit", tEdits)
	} else if tEdits[0].Range != wantTEditRange || tEdits[0].NewText != "renamed" {
		t.Errorf("after extends added: T.php edit = %+v, want range %+v newText %q", tEdits[0], wantTEditRange, "renamed")
	}

	// Remove the inheritance edge, then invalidate only C.php.
	writeFile(t, cPath, cInitialSrc)
	ts.invalidator.Schedule(cPath, false)
	ts.reindexQueue.Wait()

	propertyInvalidationAssertTUsage("value")
	propertyInvalidationAssertTRef("after extends removed", "App\\P::$value", false)
	propertyInvalidationAssertFamily("after extends removed", "App\\C")

	propertyInvalidationWithoutExtendsEdit := propertyInvalidationRenameP("after extends removed")
	if tEdits := propertyInvalidationEditsFor(propertyInvalidationWithoutExtendsEdit, tPath); len(tEdits) != 0 {
		t.Errorf("after extends removed: rename P must not edit T.php, got %+v", tEdits)
	}
}
