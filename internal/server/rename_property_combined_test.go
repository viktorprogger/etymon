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

func TestRenamePropertyFamilyCombinedInterfaceInheritanceTraitFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)

	type combinedFixture struct {
		name string
		path string
		src  string
	}

	sources := map[string]string{
		"I1": `<?php
namespace App;
interface I1 {
}
`,
		"I2": `<?php
namespace App;
interface I2 extends I1 {
}
`,
		"D": `<?php
namespace App;
class D implements I1 {
    public int $value = 0;
    public function touch(): void {
        $this->value = 1;
    }
}
`,
		"T3": `<?php
namespace App;
trait T3 {
    public int $value = 0;
    public function t3(): void {
        $this->value = 1;
    }
}
`,
		"T2": `<?php
namespace App;
trait T2 {
    use T3;
    public function t2(): void {
        $this->value = 1;
    }
}
`,
		"T1": `<?php
namespace App;
trait T1 {
    use T2;
    public function t1(): void {
        $this->value = 1;
    }
}
`,
		"P": `<?php
namespace App;
class P implements I2 {
    use T1;
    public function p(): void {
        $this->value = 1;
    }
}
`,
		"C": `<?php
namespace App;
class C extends P {
    public int $value = 0;
    public function c(): void {
        $this->value = 1;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function g(): void {
        $this->value = 1;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(P $p, C $c, G $g, D $d, I1 $i1, I2 $i2, $untyped): void {
    $p->value = 1;
    $c->value = 2;
    $g->value = 3;
    $d->value = 4;
    $i1->value = 5;
    $i2->value = 6;
    $untyped->value = 7;
}
`,
	}

	fixtureOrder := []string{"I1", "I2", "D", "T3", "T2", "T1", "P", "C", "G", "Caller"}
	fixtures := make([]combinedFixture, 0, len(fixtureOrder))
	paths := make(map[string]string, len(fixtureOrder))
	indexPaths := make([]string, 0, len(fixtureOrder))
	for _, name := range fixtureOrder {
		path := filepath.Join(ts.tmpDir, name+".php")
		paths[name] = path
		fixtures = append(fixtures, combinedFixture{name: name, path: path, src: sources[name]})
		writeFile(t, path, sources[name])
		indexPaths = append(indexPaths, path)
	}

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, indexPaths...)

	// assertValueToken verifies that pos points at the property identifier
	// "value" rather than at "$this", a receiver variable, or "$".
	assertValueToken := func(src string, pos protocol.Position) protocol.Position {
		t.Helper()
		lines := strings.Split(src, "\n")
		if int(pos.Line) >= len(lines) {
			t.Fatalf("position %+v is outside source", pos)
		}
		line := lines[pos.Line]
		if int(pos.Character) > len(line) || !strings.HasPrefix(line[pos.Character:], "value") {
			t.Fatalf("position %+v does not target value identifier in line %q", pos, line)
		}
		end := int(pos.Character) + len("value")
		if end < len(line) {
			c := line[end]
			if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
				t.Fatalf("position %+v targets inside a longer identifier in line %q", pos, line)
			}
		}
		return pos
	}
	declCursor := func(src string) protocol.Position {
		t.Helper()
		pos := positionOf(t, src, "$value", 1)
		pos.Character++ // move from '$' onto the 'value' identifier
		return assertValueToken(src, pos)
	}
	memberValueCursor := func(src, expr string) protocol.Position {
		t.Helper()
		pos := positionOf(t, src, expr, 1)
		pos.Character += uint32(len(expr) - len("value")) //nolint:gosec // fixture expressions are ASCII
		return assertValueToken(src, pos)
	}

	// 1. Positive family closure from P/C/G/T1/T2/T3 is exactly T3/C/G.
	wantFamilyNames := []string{"App\\C::$value", "App\\G::$value", "App\\T3::$value"}
	sort.Strings(wantFamilyNames)
	for _, typeName := range []string{"App\\P", "App\\C", "App\\G", "App\\T1", "App\\T2", "App\\T3"} {
		family, err := idx.MemberFamily(typeName, "$value")
		if err != nil {
			t.Fatalf("MemberFamily(%s, $value) failed: %v", typeName, err)
		}
		names := make([]string, 0, len(family))
		for _, symbol := range family {
			names = append(names, symbol.Name)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != strings.Join(wantFamilyNames, ",") {
			t.Fatalf("MemberFamily(%s, $value) = %v, want exactly %v (D must be excluded)", typeName, names, wantFamilyNames)
		}
	}
	dFamily, err := idx.MemberFamily("App\\D", "$value")
	if err != nil {
		t.Fatalf("MemberFamily(App\\D, $value) failed: %v", err)
	}
	if len(dFamily) != 1 || dFamily[0].Name != "App\\D::$value" {
		t.Fatalf("MemberFamily(App\\D, $value) = %+v, want isolated App\\D::$value", dFamily)
	}

	canonical := func(byFile map[string][]protocol.TextEdit) string {
		t.Helper()
		known := make(map[string]bool, len(fixtures))
		for _, fixture := range fixtures {
			known[filepath.Clean(fixture.path)] = true
		}
		for path := range byFile {
			if !known[filepath.Clean(path)] {
				t.Errorf("unexpected edit for file outside fixture: %s", path)
			}
		}
		var parts []string
		for _, fixture := range fixtures {
			edits := byFile[fixture.path]
			if len(edits) == 0 {
				continue
			}
			signatures := make([]string, 0, len(edits))
			for _, edit := range edits {
				signatures = append(signatures, fmt.Sprintf("%d:%d-%d:%d=%s",
					edit.Range.Start.Line, edit.Range.Start.Character,
					edit.Range.End.Line, edit.Range.End.Character,
					edit.NewText))
			}
			sort.Strings(signatures)
			parts = append(parts, fixture.name+"=["+strings.Join(signatures, ",")+"]")
		}
		return strings.Join(parts, "\n")
	}
	sortedSignatures := func(signatures ...string) string {
		sort.Strings(signatures)
		return strings.Join(signatures, ",")
	}
	declSignature := func(src string) string {
		t.Helper()
		start := positionOf(t, src, "$value", 1)
		_ = declCursor(src)
		return fmt.Sprintf("%d:%d-%d:%d=$renamed",
			start.Line, start.Character, start.Line, start.Character+uint32(len("$value"))) //nolint:gosec // fixture length
	}
	usageSignature := func(src, expr string) string {
		t.Helper()
		start := memberValueCursor(src, expr)
		return fmt.Sprintf("%d:%d-%d:%d=renamed",
			start.Line, start.Character, start.Line, start.Character+uint32(len("value"))) //nolint:gosec // fixture length
	}

	wantPositive := strings.Join([]string{
		"T3=[" + sortedSignatures(declSignature(sources["T3"]), usageSignature(sources["T3"], "$this->value")) + "]",
		"T2=[" + usageSignature(sources["T2"], "$this->value") + "]",
		"T1=[" + usageSignature(sources["T1"], "$this->value") + "]",
		"P=[" + usageSignature(sources["P"], "$this->value") + "]",
		"C=[" + sortedSignatures(declSignature(sources["C"]), usageSignature(sources["C"], "$this->value")) + "]",
		"G=[" + sortedSignatures(declSignature(sources["G"]), usageSignature(sources["G"], "$this->value")) + "]",
		"Caller=[" + sortedSignatures(
			usageSignature(sources["Caller"], "$p->value"),
			usageSignature(sources["Caller"], "$c->value"),
			usageSignature(sources["Caller"], "$g->value"),
		) + "]",
	}, "\n")

	// 2. Every positive entry point must resolve to the same family edit set
	// and go through the dialog because the family has three declarations.
	positiveCases := []struct {
		label string
		path  string
		pos   protocol.Position
	}{
		{label: "T3 usage", path: paths["T3"], pos: memberValueCursor(sources["T3"], "$this->value")},
		{label: "T2 usage", path: paths["T2"], pos: memberValueCursor(sources["T2"], "$this->value")},
		{label: "T1 usage", path: paths["T1"], pos: memberValueCursor(sources["T1"], "$this->value")},
		{label: "P usage", path: paths["P"], pos: memberValueCursor(sources["P"], "$this->value")},
		{label: "C usage", path: paths["C"], pos: memberValueCursor(sources["C"], "$this->value")},
		{label: "G usage", path: paths["G"], pos: memberValueCursor(sources["G"], "$this->value")},
		{label: "T3 declaration", path: paths["T3"], pos: declCursor(sources["T3"])},
		{label: "C declaration", path: paths["C"], pos: declCursor(sources["C"])},
		{label: "G declaration", path: paths["G"], pos: declCursor(sources["G"])},
		{label: "Caller p", path: paths["Caller"], pos: memberValueCursor(sources["Caller"], "$p->value")},
		{label: "Caller c", path: paths["Caller"], pos: memberValueCursor(sources["Caller"], "$c->value")},
		{label: "Caller g", path: paths["Caller"], pos: memberValueCursor(sources["Caller"], "$g->value")},
	}
	wantPositiveCounts := map[string]int{
		"I1": 0, "I2": 0, "D": 0,
		"T3": 2, "T2": 1, "T1": 1, "P": 1, "C": 2, "G": 2,
		"Caller": 3,
	}
	var firstPositive string
	var storedPositiveEdit *protocol.WorkspaceEdit
	for _, tc := range positiveCases {
		calls := 0
		ctx := &glsp.Context{Call: func(method string, params any, result any) {
			calls++
			if method != string(protocol.ServerWindowShowMessageRequest) {
				t.Errorf("%s: unexpected client request %q", tc.label, method)
			}
			if pointer, ok := result.(**protocol.MessageActionItem); ok {
				*pointer = &protocol.MessageActionItem{Title: "Rename method and all overrides"}
			}
		}}
		edit, err := ts.HandleRename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tc.path)},
				Position:     tc.pos,
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename failed: %v", tc.label, err)
		}
		if calls != 1 {
			t.Fatalf("%s: dialog Call invoked %d times, want 1 because family len=3", tc.label, calls)
		}
		byFile := collectRenameEdits(t, edit)
		for name, want := range wantPositiveCounts {
			if got := len(byFile[paths[name]]); got != want {
				t.Errorf("%s: edits for %s = %d, want %d: %+v", tc.label, name, got, want, byFile[paths[name]])
			}
		}
		for _, name := range []string{"I1", "I2", "D"} {
			if _, ok := byFile[paths[name]]; ok {
				t.Errorf("%s: must not edit %s: %+v", tc.label, name, byFile[paths[name]])
			}
		}
		replacementCounts := map[string]map[string]int{
			"T3":     {"$renamed": 1, "renamed": 1},
			"T2":     {"renamed": 1},
			"T1":     {"renamed": 1},
			"P":      {"renamed": 1},
			"C":      {"$renamed": 1, "renamed": 1},
			"G":      {"$renamed": 1, "renamed": 1},
			"Caller": {"renamed": 3},
		}
		for name, wantCounts := range replacementCounts {
			gotCounts := make(map[string]int)
			for _, e := range byFile[paths[name]] {
				gotCounts[e.NewText]++
			}
			for text, want := range wantCounts {
				if got := gotCounts[text]; got != want {
					t.Errorf("%s: %s replacement %q count = %d, want %d", tc.label, name, text, got, want)
				}
			}
			for text := range gotCounts {
				if _, ok := wantCounts[text]; !ok {
					t.Errorf("%s: %s unexpected replacement %q", tc.label, name, text)
				}
			}
		}
		for _, expr := range []string{"$d->value", "$i1->value", "$i2->value", "$untyped->value"} {
			negativePos := memberValueCursor(sources["Caller"], expr)
			for _, e := range byFile[paths["Caller"]] {
				if e.Range.Start.Line == negativePos.Line && e.Range.Start.Character == negativePos.Character {
					t.Errorf("%s: negative call site %s was renamed", tc.label, expr)
				}
			}
		}
		got := canonical(byFile)
		if got != wantPositive {
			t.Fatalf("%s: unexpected positive edit set.\nwant:\n%s\ngot:\n%s", tc.label, wantPositive, got)
		}
		if firstPositive == "" {
			firstPositive = got
			storedPositiveEdit = edit
		} else if got != firstPositive {
			t.Fatalf("%s: positive edit set differs from earlier entry points.\nfirst:\n%s\ngot:\n%s", tc.label, firstPositive, got)
		}
	}

	// 3. Isolated D invocation at its declaration and its call site touches
	// only D and the $d->value call site.
	wantDEdits := strings.Join([]string{
		"D=[" + sortedSignatures(declSignature(sources["D"]), usageSignature(sources["D"], "$this->value")) + "]",
		"Caller=[" + usageSignature(sources["Caller"], "$d->value") + "]",
	}, "\n")
	dCases := []struct {
		label string
		path  string
		pos   protocol.Position
	}{
		{label: "D declaration", path: paths["D"], pos: declCursor(sources["D"])},
		{label: "D call site", path: paths["Caller"], pos: memberValueCursor(sources["Caller"], "$d->value")},
	}
	for _, tc := range dCases {
		edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tc.path)},
				Position:     tc.pos,
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename failed: %v", tc.label, err)
		}
		byFile := collectRenameEdits(t, edit)
		for _, fixture := range fixtures {
			want := 0
			switch fixture.name {
			case "D":
				want = 2
			case "Caller":
				want = 1
			}
			if got := len(byFile[fixture.path]); got != want {
				t.Errorf("%s: edits for %s = %d, want %d: %+v", tc.label, fixture.name, got, want, byFile[fixture.path])
			}
		}
		if got := canonical(byFile); got != wantDEdits {
			t.Fatalf("%s: unexpected isolated D edit set.\nwant:\n%s\ngot:\n%s", tc.label, wantDEdits, got)
		}
	}

	// 4. Interface-typed call sites cannot resolve a property and must be a
	// no-op rather than touching any file.
	for _, tc := range []struct {
		label string
		pos   protocol.Position
	}{
		{label: "I1 call site", pos: memberValueCursor(sources["Caller"], "$i1->value")},
		{label: "I2 call site", pos: memberValueCursor(sources["Caller"], "$i2->value")},
	} {
		edit, err := ts.HandleRename(familyRenameContext(), &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(paths["Caller"])},
				Position:     tc.pos,
			},
			NewName: "renamed",
		})
		if err != nil {
			t.Fatalf("%s: HandleRename returned error: %v", tc.label, err)
		}
		if edit != nil && len(edit.DocumentChanges) != 0 {
			t.Fatalf("%s: expected nil or zero-change WorkspaceEdit, got %+v", tc.label, edit)
		}
		if edit != nil {
			if byFile := collectRenameEdits(t, edit); len(byFile) != 0 {
				t.Fatalf("%s: expected no file edits, got %+v", tc.label, byFile)
			}
		}
	}

	// Nothing above may have modified the files before the explicit apply.
	for _, fixture := range fixtures {
		if got := readTestFile(t, fixture.path); got != fixture.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s", fixture.name, fixture.src, got)
		}
	}

	// 5. Apply one positive edit and verify exact resulting text for every file.
	if storedPositiveEdit == nil {
		t.Fatal("no positive workspace edit was collected")
	}
	applyWorkspaceEditOnDisk(t, storedPositiveEdit)

	wantFiles := map[string]string{
		"T3": `<?php
namespace App;
trait T3 {
    public int $renamed = 0;
    public function t3(): void {
        $this->renamed = 1;
    }
}
`,
		"T2": `<?php
namespace App;
trait T2 {
    use T3;
    public function t2(): void {
        $this->renamed = 1;
    }
}
`,
		"T1": `<?php
namespace App;
trait T1 {
    use T2;
    public function t1(): void {
        $this->renamed = 1;
    }
}
`,
		"P": `<?php
namespace App;
class P implements I2 {
    use T1;
    public function p(): void {
        $this->renamed = 1;
    }
}
`,
		"C": `<?php
namespace App;
class C extends P {
    public int $renamed = 0;
    public function c(): void {
        $this->renamed = 1;
    }
}
`,
		"G": `<?php
namespace App;
class G extends C {
    public int $renamed = 0;
    public function g(): void {
        $this->renamed = 1;
    }
}
`,
		"Caller": `<?php
namespace App;
function touch(P $p, C $c, G $g, D $d, I1 $i1, I2 $i2, $untyped): void {
    $p->renamed = 1;
    $c->renamed = 2;
    $g->renamed = 3;
    $d->value = 4;
    $i1->value = 5;
    $i2->value = 6;
    $untyped->value = 7;
}
`,
		"D":  sources["D"],
		"I1": sources["I1"],
		"I2": sources["I2"],
	}
	for _, fixture := range fixtures {
		want, ok := wantFiles[fixture.name]
		if !ok {
			t.Fatalf("missing expected text for %s", fixture.name)
		}
		if got := readTestFile(t, fixture.path); got != want {
			t.Errorf("%s after positive rename mismatch.\nwant:\n%s\ngot:\n%s", fixture.name, want, got)
		}
	}
	for _, untouched := range []string{"$d->value = 4;", "$i1->value = 5;", "$i2->value = 6;", "$untyped->value = 7;"} {
		if !strings.Contains(readTestFile(t, paths["Caller"]), untouched) {
			t.Errorf("Caller must keep negative call site %q unchanged", untouched)
		}
	}
}
