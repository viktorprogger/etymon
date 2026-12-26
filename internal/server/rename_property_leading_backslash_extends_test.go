package server

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// TestLeadingBackslashExtendsPropertyCanonicalizesInheritedFamily pins the
// property member-family contract when a subclass declares its parent with a
// leading-backslash fully qualified clause (`class Child extends \App\Base`).
// Child only reads the inherited property; Base is the sole declaration, so
// the family, resolved usages, definition, references, and rename must all
// canonicalize Child onto App\Base::$value while Other and untyped receivers
// remain isolated.
func TestLeadingBackslashExtendsPropertyCanonicalizesInheritedFamily(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	basePath := filepath.Join(root, "Base.php")
	childPath := filepath.Join(root, "Child.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	baseSrc := `<?php
namespace App;
class Base {
    public int $value = 0;
    public function readB(): int {
        return $this->value;
    }
}
`
	childSrc := `<?php
namespace App;
class Child extends \App\Base {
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
function touch(Base $b, Child $c, Other $o, $u): void {
    echo $b->value;
    echo $c->value;
    echo $o->value;
    echo $u->value;
}
`

	writeFile(t, basePath, baseSrc)
	writeFile(t, childPath, childSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Base indexes before Child so the leading-backslash `extends \App\Base`
	// clause can resolve against an existing declaration; Caller indexes last
	// so every typed receiver resolves.
	indexFiles(t, idx, basePath, childPath, otherPath, callerPath)

	t.Run("member family canonicalizes leading-backslash parent", func(t *testing.T) {
		leadingBackslashExtendsPropertyAssertFamily := func(owner, wantName, wantParent string) {
			t.Helper()
			family, err := idx.MemberFamily(owner, "$value")
			if err != nil {
				t.Fatalf("MemberFamily(%s, $value) failed: %v", owner, err)
			}
			if len(family) != 1 || family[0].Name != wantName || family[0].ParentName != wantParent {
				t.Fatalf("MemberFamily(%s, $value) = %+v, want exactly %s (parent %s)",
					owner, family, wantName, wantParent)
			}
		}
		leadingBackslashExtendsPropertyAssertFamily("App\\Base", "App\\Base::$value", "App\\Base")
		leadingBackslashExtendsPropertyAssertFamily("App\\Child", "App\\Base::$value", "App\\Base")
		leadingBackslashExtendsPropertyAssertFamily("App\\Other", "App\\Other::$value", "App\\Other")
	})

	t.Run("stored usages resolve inherited accesses canonically", func(t *testing.T) {
		leadingBackslashExtendsPropertyAssertUsage := func(label, filePath, src, marker, wantSymbol string) {
			t.Helper()
			pos := referencesPropertyFamilyValuePosition(t, src, marker, 1)
			wantLine := int(pos.Line) + 1
			wantCol := int(pos.Character)

			usages, err := idx.FindUsagesByFile(filePath)
			if err != nil {
				t.Fatalf("%s: FindUsagesByFile(%s) failed: %v", label, filepath.Base(filePath), err)
			}
			found := -1
			for i := range usages {
				usage := usages[i]
				if filepath.Clean(usage.FilePath) == filepath.Clean(filePath) &&
					usage.Line == wantLine && usage.Col == wantCol {
					found = i
					break
				}
			}
			if found < 0 {
				t.Fatalf("%s: missing stored usage at %s %d:%d; usages=%+v",
					label, filepath.Base(filePath), wantLine, wantCol, usages)
			}
			usage := usages[found]
			if usage.SymbolName != wantSymbol ||
				usage.EndLine != wantLine ||
				usage.EndCol != wantCol+len("value") {
				t.Fatalf("%s: stored usage = %+v, want symbol %q at %s %d:%d-%d:%d",
					label, usage, wantSymbol, filepath.Base(filePath),
					wantLine, wantCol, wantLine, wantCol+len("value"))
			}
		}

		leadingBackslashExtendsPropertyAssertUsage(
			"Base readB $this->value", basePath, baseSrc, "$this->value", "App\\Base::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Child readC $this->value", childPath, childSrc, "$this->value", "App\\Base::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Caller $b->value", callerPath, callerSrc, "$b->value;", "App\\Base::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Caller $c->value", callerPath, callerSrc, "$c->value;", "App\\Base::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Other readOther $this->value", otherPath, otherSrc, "$this->value", "App\\Other::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Caller $o->value", callerPath, callerSrc, "$o->value;", "App\\Other::$value")
		leadingBackslashExtendsPropertyAssertUsage(
			"Caller $u->value", callerPath, callerSrc, "$u->value;", "value")
	})

	t.Run("definition resolves all family members to Base declaration", func(t *testing.T) {
		wantBaseDecl := definitionPropertyLocation(t, basePath, baseSrc, "public int $value = 0;", "$value")
		for _, tc := range []struct {
			name   string
			path   string
			src    string
			marker string
		}{
			{name: "Base readB $this->value", path: basePath, src: baseSrc, marker: "$this->value"},
			{name: "Child readC $this->value", path: childPath, src: childSrc, marker: "$this->value"},
			{name: "Caller $b->value", path: callerPath, src: callerSrc, marker: "$b->value;"},
			{name: "Caller $c->value", path: callerPath, src: callerSrc, marker: "$c->value;"},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				got := definitionPropertyCallAt(t, ts, tc.path, tc.src, tc.marker, 1)
				definitionPropertyAssertLocation(t, tc.name, got, wantBaseDecl)
			})
		}

		wantOtherDecl := definitionPropertyLocation(t, otherPath, otherSrc, "public int $value = 0;", "$value")
		gotOther := definitionPropertyCallAt(t, ts, otherPath, otherSrc, "$this->value", 1)
		definitionPropertyAssertLocation(t, "Other readOther $this->value", gotOther, wantOtherDecl)
		if gotUntyped := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$u->value;", 1); gotUntyped != nil {
			t.Fatalf("Caller $u->value definition = %#v, want nil (untyped receiver)", gotUntyped)
		}
	})

	t.Run("references from Base declaration return exact family usages", func(t *testing.T) {
		wantFamily := []protocol.Location{
			referencesPropertyFamilyValueLocation(t, basePath, baseSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, childPath, childSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$b->value;", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$c->value;", 1),
		}
		forbidden := []protocol.Location{
			referencesPropertyFamilyValueLocation(t, basePath, baseSrc, "public int $value", 1),
			referencesPropertyFamilyValueLocation(t, otherPath, otherSrc, "public int $value", 1),
			referencesPropertyFamilyValueLocation(t, otherPath, otherSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$o->value;", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$u->value;", 1),
		}

		declPos := referencesPropertyFamilyValuePosition(t, baseSrc, "public int $value", 1)
		got := referencesPropertyFamilyHandle(t, ts, basePath, declPos)
		if len(got) != len(wantFamily) {
			t.Fatalf("Base declaration references count = %d, want %d; got %+v", len(got), len(wantFamily), got)
		}
		referencesPropertyFamilyAssertExact(t, "Base declaration", got, wantFamily)
		referencesPropertyFamilyAssertExcludes(t, "Base declaration", got, forbidden)
	})

	t.Run("references from Other remain isolated", func(t *testing.T) {
		wantOther := []protocol.Location{
			referencesPropertyFamilyValueLocation(t, otherPath, otherSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$o->value;", 1),
		}
		forbidden := []protocol.Location{
			referencesPropertyFamilyValueLocation(t, basePath, baseSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, childPath, childSrc, "$this->value", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$b->value;", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$c->value;", 1),
			referencesPropertyFamilyValueLocation(t, callerPath, callerSrc, "$u->value;", 1),
		}

		declPos := referencesPropertyFamilyValuePosition(t, otherSrc, "public int $value", 1)
		got := referencesPropertyFamilyHandle(t, ts, otherPath, declPos)
		if len(got) != len(wantOther) {
			t.Fatalf("Other declaration references count = %d, want %d; got %+v", len(got), len(wantOther), got)
		}
		referencesPropertyFamilyAssertExact(t, "Other declaration", got, wantOther)
		referencesPropertyFamilyAssertExcludes(t, "Other declaration", got, forbidden)
	})

	t.Run("rename from every family level yields identical exact edits", func(t *testing.T) {
		fixturePaths := []string{basePath, childPath, otherPath, callerPath}
		wantEdits := []string{
			sharedReaderTraitPropertyEditKey(basePath, positionOf(t, baseSrc, "$value", 1), len("$value"), "$renamed"),
			sharedReaderTraitPropertyEditKey(basePath, sharedReaderTraitPropertyValuePosition(t, baseSrc, "$this->value", 1), len("value"), "renamed"),
			sharedReaderTraitPropertyEditKey(childPath, sharedReaderTraitPropertyValuePosition(t, childSrc, "$this->value", 1), len("value"), "renamed"),
			sharedReaderTraitPropertyEditKey(callerPath, sharedReaderTraitPropertyValuePosition(t, callerSrc, "$b->value;", 1), len("value"), "renamed"),
			sharedReaderTraitPropertyEditKey(callerPath, sharedReaderTraitPropertyValuePosition(t, callerSrc, "$c->value;", 1), len("value"), "renamed"),
		}
		sort.Strings(wantEdits)

		wantCounts := map[string]map[string]int{
			"Base.php":   {"$renamed": 1, "renamed": 1},
			"Child.php":  {"renamed": 1},
			"Caller.php": {"renamed": 2},
		}

		invocations := []struct {
			name    string
			path    string
			content string
			marker  string
			nth     int
		}{
			{name: "Base declaration", path: basePath, content: baseSrc, marker: "public int $value", nth: 1},
			{name: "Base readB $this->value", path: basePath, content: baseSrc, marker: "$this->value", nth: 1},
			{name: "Child readC $this->value", path: childPath, content: childSrc, marker: "$this->value", nth: 1},
			{name: "Caller $b->value", path: callerPath, content: callerSrc, marker: "$b->value;", nth: 1},
			{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value;", nth: 1},
		}

		var leadingBackslashExtendsPropertyEdit *protocol.WorkspaceEdit
		for _, inv := range invocations {
			inv := inv
			t.Run(inv.name, func(t *testing.T) {
				dialogCalls := 0
				pos := sharedReaderTraitPropertyValuePosition(t, inv.content, inv.marker, inv.nth)
				edit, err := ts.HandleRename(
					sharedReaderTraitPropertyRenameContext(t, inv.name, &dialogCalls),
					&protocol.RenameParams{
						TextDocumentPositionParams: protocol.TextDocumentPositionParams{
							TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(inv.path)},
							Position:     pos,
						},
						NewName: "renamed",
					},
				)
				if err != nil {
					t.Fatalf("%s: HandleRename failed: %v", inv.name, err)
				}
				if edit == nil {
					t.Fatalf("%s: HandleRename returned nil edit; want exact edit set %v", inv.name, wantEdits)
				}
				if dialogCalls != 0 {
					t.Errorf("%s: single-declaration family requested %d rename dialog(s), want 0", inv.name, dialogCalls)
				}
				if leadingBackslashExtendsPropertyEdit == nil {
					leadingBackslashExtendsPropertyEdit = edit
				}

				byFile := collectRenameEdits(t, edit)
				for _, mc := range []struct {
					path string
					want int
				}{
					{basePath, 2},
					{childPath, 1},
					{otherPath, 0},
					{callerPath, 2},
				} {
					if got := len(byFile[filepath.Clean(mc.path)]); got != mc.want {
						t.Errorf("%s: edits for %s = %d, want %d: %+v",
							inv.name, filepath.Base(mc.path), got, mc.want, byFile[filepath.Clean(mc.path)])
					}
				}
				for _, token := range []string{"$o->value;", "$u->value;"} {
					negPos := sharedReaderTraitPropertyValuePosition(t, callerSrc, token, 1)
					for _, e := range byFile[filepath.Clean(callerPath)] {
						if e.Range.Start.Line == negPos.Line &&
							e.Range.Start.Character <= negPos.Character &&
							negPos.Character < e.Range.End.Character {
							t.Errorf("%s: negative call site %s must stay untouched, got %+v", inv.name, token, e)
						}
					}
				}

				gotEdits := sharedReaderTraitPropertyNormalize(t, edit, fixturePaths)
				if strings.Join(gotEdits, "\n") != strings.Join(wantEdits, "\n") {
					t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantEdits, gotEdits)
				}

				counts := sharedReaderTraitPropertyEditCounts(t, edit)
				if len(counts) != len(wantCounts) {
					t.Errorf("%s: unexpected files in edit set: %+v", inv.name, counts)
				}
				for file, want := range wantCounts {
					if got := counts[file]; !sharedReaderTraitPropertyEqualCounts(got, want) {
						t.Errorf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
					}
				}
			})
		}
		if leadingBackslashExtendsPropertyEdit == nil {
			t.Fatal("no rename workspace edit was collected")
		}

		for _, tc := range []struct {
			path string
			src  string
		}{
			{basePath, baseSrc},
			{childPath, childSrc},
			{otherPath, otherSrc},
			{callerPath, callerSrc},
		} {
			if got := readTestFile(t, tc.path); got != tc.src {
				t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
					filepath.Base(tc.path), tc.src, got)
			}
		}

		applyWorkspaceEditOnDisk(t, leadingBackslashExtendsPropertyEdit)

		wantBase := `<?php
namespace App;
class Base {
    public int $renamed = 0;
    public function readB(): int {
        return $this->renamed;
    }
}
`
		wantChild := `<?php
namespace App;
class Child extends \App\Base {
    public function readC(): int {
        return $this->renamed;
    }
}
`
		wantCaller := `<?php
namespace App;
function touch(Base $b, Child $c, Other $o, $u): void {
    echo $b->renamed;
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
			{"Base.php", basePath, wantBase},
			{"Child.php", childPath, wantChild},
			{"Caller.php", callerPath, wantCaller},
		} {
			if got := readTestFile(t, tc.path); got != tc.want {
				t.Errorf("unexpected %s after leading-backslash extends property rename.\nwant:\n%s\ngot:\n%s",
					tc.name, tc.want, got)
			}
		}
		if got := readTestFile(t, otherPath); got != otherSrc {
			t.Errorf("unrelated Other.php must remain byte-identical.\nwant:\n%s\ngot:\n%s", otherSrc, got)
		}
	})
}
