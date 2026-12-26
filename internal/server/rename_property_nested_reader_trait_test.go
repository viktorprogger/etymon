package server

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// nestedReaderTraitPropertyValuePosition locates marker occurrence nth in
// content and moves the cursor onto the trailing `value` identifier token,
// never onto `$` or `->`.
func nestedReaderTraitPropertyValuePosition(t *testing.T, content, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain the target value identifier", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], "value") {
		t.Fatalf("position %+v does not target value identifier in line %q (marker %q)",
			pos, line, marker)
	}
	return pos
}

// nestedReaderTraitPropertyRenameContext counts client dialog requests while
// delegating selection to familyRenameContext.
func nestedReaderTraitPropertyRenameContext(
	t *testing.T,
	invocation string,
	dialogCalls *int,
) *glsp.Context {
	t.Helper()
	base := familyRenameContext()
	return &glsp.Context{Call: func(method string, params any, result any) {
		*dialogCalls = *dialogCalls + 1
		if method != string(protocol.ServerWindowShowMessageRequest) {
			t.Errorf("%s: unexpected client request %q", invocation, method)
		}
		base.Call(method, params, result)
	}}
}

// nestedReaderTraitPropertyEditKey renders one edit as a path-independent,
// exact range entry.
func nestedReaderTraitPropertyEditKey(
	path string,
	start protocol.Position,
	tokenLen int,
	newText string,
) string {
	return fmt.Sprintf("%s:%d:%d-%d:%d=%q",
		filepath.Base(filepath.Clean(path)),
		start.Line, start.Character,
		start.Line, start.Character+uint32(tokenLen), //nolint:gosec // ASCII test fixture positions
		newText)
}

// nestedReaderTraitPropertyNormalize flattens an edit set into sorted,
// path-independent entries so every invocation can be compared exactly.
func nestedReaderTraitPropertyNormalize(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
	fixturePaths []string,
) []string {
	t.Helper()
	known := make(map[string]bool, len(fixturePaths))
	for _, path := range fixturePaths {
		known[filepath.Clean(path)] = true
	}
	byFile := collectRenameEdits(t, edit)
	out := make([]string, 0)
	for path, edits := range byFile {
		cleanPath := filepath.Clean(path)
		if !known[cleanPath] {
			t.Errorf("rename produced edits for unexpected file %s: %+v", path, edits)
			continue
		}
		for _, e := range edits {
			out = append(out, fmt.Sprintf("%s:%d:%d-%d:%d=%q",
				filepath.Base(cleanPath),
				e.Range.Start.Line, e.Range.Start.Character,
				e.Range.End.Line, e.Range.End.Character,
				e.NewText))
		}
	}
	sort.Strings(out)
	return out
}

// nestedReaderTraitPropertyEditCounts reduces an edit set to per-file
// replacement counts keyed by the replacement text.
func nestedReaderTraitPropertyEditCounts(
	t *testing.T,
	edit *protocol.WorkspaceEdit,
) map[string]map[string]int {
	t.Helper()
	counts := make(map[string]map[string]int)
	for path, edits := range collectRenameEdits(t, edit) {
		base := filepath.Base(filepath.Clean(path))
		if counts[base] == nil {
			counts[base] = make(map[string]int)
		}
		for _, e := range edits {
			counts[base][e.NewText]++
		}
	}
	return counts
}

// nestedReaderTraitPropertyEqualCounts reports whether two replacement-count
// maps are identical.
func nestedReaderTraitPropertyEqualCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// nestedReaderTraitPropertyAssertFamily asserts that MemberFamily(typeName,
// "$value") resolves to exactly the given symbol names.
func nestedReaderTraitPropertyAssertFamily(t *testing.T, idx *indexer.Indexer, typeName string, want ...string) {
	t.Helper()
	family, err := idx.MemberFamily(typeName, "$value")
	if err != nil {
		t.Fatalf("MemberFamily(%s, $value) failed: %v", typeName, err)
	}
	names := make([]string, 0, len(family))
	for _, symbol := range family {
		names = append(names, symbol.Name)
	}
	sort.Strings(names)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(names, ",") != strings.Join(wantSorted, ",") {
		t.Errorf("MemberFamily(%s, $value) = %v, want exactly %v", typeName, names, wantSorted)
	}
}

// nestedReaderTraitPropertyUsageSymbol returns the stored usage SymbolName for
// the `value` identifier located by marker/nth inside path.
func nestedReaderTraitPropertyUsageSymbol(
	t *testing.T,
	idx *indexer.Indexer,
	path, content, marker string,
	nth int,
) string {
	t.Helper()
	base := filepath.Base(path)
	usages, err := idx.FindUsagesByFile(path)
	if err != nil {
		t.Fatalf("FindUsagesByFile(%s) failed: %v", base, err)
	}
	pos := nestedReaderTraitPropertyValuePosition(t, content, marker, nth)
	wantLine := int(pos.Line) + 1 // stored lines are 1-based
	wantCol := int(pos.Character)
	for _, usage := range usages {
		if usage.Line == wantLine && usage.Col == wantCol {
			if usage.EndLine != wantLine || usage.EndCol != wantCol+len("value") {
				t.Errorf("%s %s: stored usage range %d:%d-%d:%d does not cover the value token",
					base, marker, usage.Line, usage.Col, usage.EndLine, usage.EndCol)
			}
			if filepath.Clean(usage.FilePath) != filepath.Clean(path) {
				t.Errorf("%s %s: stored usage FilePath = %s, want %s",
					base, marker, usage.FilePath, path)
			}
			return usage.SymbolName
		}
	}
	t.Fatalf("%s: no stored usage at %d:%d for marker %q; all usages: %+v",
		base, wantLine, wantCol, marker, usages)
	return ""
}

// nestedReaderTraitPropertyFixture holds the shared fixture sources and paths.
type nestedReaderTraitPropertyFixture struct {
	pPath, t1Path, t0Path, cPath, otherPath, callerPath string
	pSrc, t1Src, t0Src, cSrc, otherSrc, callerSrc       string
}

func newNestedReaderTraitPropertyFixture(root string) nestedReaderTraitPropertyFixture {
	return nestedReaderTraitPropertyFixture{
		pPath:      filepath.Join(root, "P.php"),
		t1Path:     filepath.Join(root, "T1.php"),
		t0Path:     filepath.Join(root, "T0.php"),
		cPath:      filepath.Join(root, "C.php"),
		otherPath:  filepath.Join(root, "Other.php"),
		callerPath: filepath.Join(root, "Caller.php"),
		pSrc: `<?php
namespace App;
class P {
    public int $value = 0;
    public function readP(): int {
        return $this->value;
    }
}
`,
		t1Src: `<?php
namespace App;
trait T1 {
    public function readT1(): int {
        return $this->value;
    }
}
`,
		t0Src: `<?php
namespace App;
trait T0 {
    use T1;
}
`,
		cSrc: `<?php
namespace App;
class C extends P {
    use T0;
    public function readC(): int {
        return $this->value;
    }
}
`,
		otherSrc: `<?php
namespace App;
class Other {
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`,
		callerSrc: `<?php
namespace App;
function touch(C $c, P $p, Other $o, $u): void {
    echo $c->value;
    echo $p->value;
    echo $o->value;
    echo $u->value;
}
`,
	}
}

func (f nestedReaderTraitPropertyFixture) write(t *testing.T) {
	t.Helper()
	writeFile(t, f.pPath, f.pSrc)
	writeFile(t, f.t1Path, f.t1Src)
	writeFile(t, f.t0Path, f.t0Src)
	writeFile(t, f.cPath, f.cSrc)
	writeFile(t, f.otherPath, f.otherSrc)
	writeFile(t, f.callerPath, f.callerSrc)
}

func (f nestedReaderTraitPropertyFixture) paths() []string {
	return []string{f.pPath, f.t1Path, f.t0Path, f.cPath, f.otherPath, f.callerPath}
}

// TestNestedReaderTraitPropertyFamilyAndStoredSymbols pins the member-family
// and stored-usage resolution for a property declared in a base class whose
// reader-only trait reaches the consuming class through a second trait that
// only composes it: C extends P and uses T0, T0 uses T1, and T1 reads
// `$this->value` without declaring the property. The family for `$value` from
// every level (P, C, T0, T1) must be exactly [App\P::$value], T1/C/P stored
// usages must carry App\P::$value, and the unrelated Other family plus the
// untyped receiver must stay isolated.
func TestNestedReaderTraitPropertyFamilyAndStoredSymbols(t *testing.T) {
	ts := NewTestServer(t)
	f := newNestedReaderTraitPropertyFixture(ts.tmpDir)
	f.write(t)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, f.paths()...)

	const pSymbol = "App\\P::$value"
	const otherSymbol = "App\\Other::$value"

	for _, owner := range []string{"App\\P", "App\\C", "App\\T0", "App\\T1"} {
		nestedReaderTraitPropertyAssertFamily(t, idx, owner, pSymbol)
	}
	nestedReaderTraitPropertyAssertFamily(t, idx, "App\\Other", otherSymbol)

	// Every reader (base class, nested trait, consumer class) and every typed
	// call site must record the same resolved property symbol.
	for _, tc := range []struct {
		label   string
		path    string
		content string
		marker  string
	}{
		{"P read", f.pPath, f.pSrc, "$this->value"},
		{"T1 read", f.t1Path, f.t1Src, "$this->value"},
		{"C read", f.cPath, f.cSrc, "$this->value"},
		{"Caller $c->value", f.callerPath, f.callerSrc, "$c->value"},
		{"Caller $p->value", f.callerPath, f.callerSrc, "$p->value"},
	} {
		got := nestedReaderTraitPropertyUsageSymbol(t, idx, tc.path, tc.content, tc.marker, 1)
		if got != pSymbol {
			t.Errorf("%s: stored usage SymbolName = %q, want %q", tc.label, got, pSymbol)
		}
	}

	// Isolation: the unrelated class keeps its own family symbol, and the
	// untyped receiver resolves to neither property family.
	if got := nestedReaderTraitPropertyUsageSymbol(t, idx, f.otherPath, f.otherSrc, "$this->value", 1); got != otherSymbol {
		t.Errorf("Other read: stored usage SymbolName = %q, want %q", got, otherSymbol)
	}
	if got := nestedReaderTraitPropertyUsageSymbol(t, idx, f.callerPath, f.callerSrc, "$o->value", 1); got != otherSymbol {
		t.Errorf("Caller $o->value: stored usage SymbolName = %q, want %q", got, otherSymbol)
	}
	if got := nestedReaderTraitPropertyUsageSymbol(t, idx, f.callerPath, f.callerSrc, "$u->value", 1); got == pSymbol || got == otherSymbol {
		t.Errorf("Caller $u->value: untyped receiver must stay isolated, got SymbolName %q", got)
	}

	// FindAllReferences for the family must cover exactly the five reader/call
	// usages and never leak into Other.php or the untyped call site.
	refs, err := idx.FindAllReferences(pSymbol)
	if err != nil {
		t.Fatalf("FindAllReferences(%s) failed: %v", pSymbol, err)
	}
	gotRefs := make([]string, 0, len(refs))
	for _, ref := range refs {
		gotRefs = append(gotRefs, fmt.Sprintf("%s:%d:%d", filepath.Base(filepath.Clean(ref.FilePath)), ref.Line, ref.Col))
	}
	wantRefs := make([]string, 0, 5)
	for _, tc := range []struct {
		path    string
		content string
		marker  string
	}{
		{f.pPath, f.pSrc, "$this->value"},
		{f.t1Path, f.t1Src, "$this->value"},
		{f.cPath, f.cSrc, "$this->value"},
		{f.callerPath, f.callerSrc, "$c->value"},
		{f.callerPath, f.callerSrc, "$p->value"},
	} {
		pos := nestedReaderTraitPropertyValuePosition(t, tc.content, tc.marker, 1)
		wantRefs = append(wantRefs, fmt.Sprintf("%s:%d:%d", filepath.Base(tc.path), int(pos.Line)+1, int(pos.Character)))
	}
	sort.Strings(gotRefs)
	sort.Strings(wantRefs)
	if strings.Join(gotRefs, "\n") != strings.Join(wantRefs, "\n") {
		t.Errorf("FindAllReferences(%s) mismatch.\nwant: %v\ngot:  %v", pSymbol, wantRefs, gotRefs)
	}
}

// TestNestedReaderTraitPropertyRenameFromEveryLevel pins rename from the
// reader-only trait through the composing trait to the base class declaration:
// invoking HandleRename at T1's `$this->value` must not prompt any dialog and
// must produce the exact edit set spanning P's declaration, every `$this->value`
// reader in P/T1/C, and the typed Caller sites, while Other and the untyped
// receiver stay untouched. Invocations from the P/C/caller levels must yield the
// identical edit set.
func TestNestedReaderTraitPropertyRenameFromEveryLevel(t *testing.T) {
	ts := NewTestServer(t)
	f := newNestedReaderTraitPropertyFixture(ts.tmpDir)
	f.write(t)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, f.paths()...)

	fixturePaths := f.paths()

	wantEdits := []string{
		nestedReaderTraitPropertyEditKey(f.pPath, positionOf(t, f.pSrc, "$value", 1), len("$value"), "$renamed"),
		nestedReaderTraitPropertyEditKey(f.pPath, nestedReaderTraitPropertyValuePosition(t, f.pSrc, "$this->value", 1), len("value"), "renamed"),
		nestedReaderTraitPropertyEditKey(f.t1Path, nestedReaderTraitPropertyValuePosition(t, f.t1Src, "$this->value", 1), len("value"), "renamed"),
		nestedReaderTraitPropertyEditKey(f.cPath, nestedReaderTraitPropertyValuePosition(t, f.cSrc, "$this->value", 1), len("value"), "renamed"),
		nestedReaderTraitPropertyEditKey(f.callerPath, nestedReaderTraitPropertyValuePosition(t, f.callerSrc, "$c->value", 1), len("value"), "renamed"),
		nestedReaderTraitPropertyEditKey(f.callerPath, nestedReaderTraitPropertyValuePosition(t, f.callerSrc, "$p->value", 1), len("value"), "renamed"),
	}
	sort.Strings(wantEdits)

	wantCounts := map[string]map[string]int{
		"P.php":      {"$renamed": 1, "renamed": 1},
		"T1.php":     {"renamed": 1},
		"C.php":      {"renamed": 1},
		"Caller.php": {"renamed": 2},
	}

	invocations := []struct {
		name    string
		path    string
		content string
		marker  string
	}{
		{"T1 $this->value", f.t1Path, f.t1Src, "$this->value"},
		{"P $this->value", f.pPath, f.pSrc, "$this->value"},
		{"C $this->value", f.cPath, f.cSrc, "$this->value"},
		{"Caller $c->value", f.callerPath, f.callerSrc, "$c->value"},
		{"Caller $p->value", f.callerPath, f.callerSrc, "$p->value"},
	}

	var positiveEdit *protocol.WorkspaceEdit
	for _, inv := range invocations {
		inv := inv
		t.Run(inv.name, func(t *testing.T) {
			dialogCalls := 0
			pos := nestedReaderTraitPropertyValuePosition(t, inv.content, inv.marker, 1)
			edit, err := ts.HandleRename(
				nestedReaderTraitPropertyRenameContext(t, inv.name, &dialogCalls),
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
			if dialogCalls != 0 {
				t.Errorf("%s: single-declaration family must not prompt a dialog, got %d call(s)", inv.name, dialogCalls)
			}
			if edit == nil {
				t.Fatalf("%s: HandleRename returned nil edit; want exact edit set %v", inv.name, wantEdits)
			}
			if positiveEdit == nil {
				positiveEdit = edit
			}

			gotEdits := nestedReaderTraitPropertyNormalize(t, edit, fixturePaths)
			if strings.Join(gotEdits, "\n") != strings.Join(wantEdits, "\n") {
				t.Errorf("%s: exact edit set mismatch.\nwant: %v\ngot:  %v", inv.name, wantEdits, gotEdits)
			}

			counts := nestedReaderTraitPropertyEditCounts(t, edit)
			if len(counts) != len(wantCounts) {
				t.Errorf("%s: unexpected files in edit set: %+v", inv.name, counts)
			}
			for file, want := range wantCounts {
				if got := counts[file]; !nestedReaderTraitPropertyEqualCounts(got, want) {
					t.Errorf("%s: %s replacements = %+v, want %+v (all=%+v)", inv.name, file, got, want, counts)
				}
			}

			// Negatives: T0 declares nothing, Other.php is unrelated, and the
			// `$o`/`$u` call sites must never be renamed.
			byFile := collectRenameEdits(t, edit)
			for _, untouched := range []string{f.t0Path, f.otherPath} {
				if edits := byFile[filepath.Clean(untouched)]; len(edits) != 0 {
					t.Errorf("%s: %s must stay untouched, got %+v", inv.name, filepath.Base(untouched), edits)
				}
			}
			for _, token := range []string{"$o->value", "$u->value"} {
				negPos := nestedReaderTraitPropertyValuePosition(t, f.callerSrc, token, 1)
				for _, e := range byFile[filepath.Clean(f.callerPath)] {
					if e.Range.Start.Line == negPos.Line &&
						e.Range.Start.Character <= negPos.Character &&
						negPos.Character < e.Range.End.Character {
						t.Errorf("%s: negative call site %s must stay untouched, got %+v", inv.name, token, e)
					}
				}
			}
		})
	}
	if positiveEdit == nil {
		t.Fatal("no positive workspace edit was collected")
	}

	// Nothing may have changed on disk before the explicit apply.
	for _, tc := range []struct {
		path string
		src  string
	}{
		{f.pPath, f.pSrc}, {f.t1Path, f.t1Src}, {f.t0Path, f.t0Src},
		{f.cPath, f.cSrc}, {f.otherPath, f.otherSrc}, {f.callerPath, f.callerSrc},
	} {
		if got := readTestFile(t, tc.path); got != tc.src {
			t.Fatalf("%s changed on disk before applyWorkspaceEditOnDisk.\nwant:\n%s\ngot:\n%s",
				filepath.Base(tc.path), tc.src, got)
		}
	}

	applyWorkspaceEditOnDisk(t, positiveEdit)

	wantP := `<?php
namespace App;
class P {
    public int $renamed = 0;
    public function readP(): int {
        return $this->renamed;
    }
}
`
	wantT1 := `<?php
namespace App;
trait T1 {
    public function readT1(): int {
        return $this->renamed;
    }
}
`
	wantC := `<?php
namespace App;
class C extends P {
    use T0;
    public function readC(): int {
        return $this->renamed;
    }
}
`
	wantCaller := `<?php
namespace App;
function touch(C $c, P $p, Other $o, $u): void {
    echo $c->renamed;
    echo $p->renamed;
    echo $o->value;
    echo $u->value;
}
`
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"P.php", f.pPath, wantP},
		{"T1.php", f.t1Path, wantT1},
		{"C.php", f.cPath, wantC},
		{"Caller.php", f.callerPath, wantCaller},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("unexpected %s after nested-reader trait property rename.\nwant:\n%s\ngot:\n%s",
				tc.name, tc.want, got)
		}
	}

	// Negative isolation: T0 gained no declaration and Other.php stays
	// byte-identical.
	if got := readTestFile(t, f.t0Path); got != f.t0Src {
		t.Errorf("T0.php must remain byte-identical.\nwant:\n%s\ngot:\n%s", f.t0Src, got)
	}
	if got := readTestFile(t, f.otherPath); got != f.otherSrc {
		t.Errorf("unrelated Other.php must remain byte-identical.\nwant:\n%s\ngot:\n%s", f.otherSrc, got)
	}
}
