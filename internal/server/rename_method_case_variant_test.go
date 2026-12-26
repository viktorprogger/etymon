package server

import (
	"os"
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/util"
)

// methodCaseVariantFixture holds the shared fixture for method case-variant
// references and rename coverage. Dual declares a property `$Save` and a
// method `save`, plus a self-call. Caller contains exact-case and case-variant
// method calls plus a property write spelled like the variant method call
// without parentheses.
type methodCaseVariantFixture struct {
	ts         *TestServer
	idx        *indexer.Indexer
	dualPath   string
	callerPath string
	dualSrc    string
	callerSrc  string
}

func methodCaseVariantSetup(t *testing.T) *methodCaseVariantFixture {
	t.Helper()

	ts := NewTestServer(t)
	root := ts.tmpDir
	dualPath := filepath.Join(root, "Dual.php")
	callerPath := filepath.Join(root, "Caller.php")

	dualSrc := `<?php
namespace App;
class Dual {
    public string $Save = "";
    public function save(): void {
        $this->save();
    }
}
`
	callerSrc := `<?php
namespace App;
function caller(Dual $d): void {
    $d->save();
    $d->Save();
    $d->Save = "x";
}
`

	writeFile(t, dualPath, dualSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Index Dual before Caller so both method calls resolve to Dual::save while
	// the `$d->Save` property write resolves as the distinct property `$Save`.
	indexFiles(t, idx, dualPath, callerPath)

	return &methodCaseVariantFixture{
		ts:         ts,
		idx:        idx,
		dualPath:   dualPath,
		callerPath: callerPath,
		dualSrc:    dualSrc,
		callerSrc:  callerSrc,
	}
}

func methodCaseVariantAssertExcluded(
	t *testing.T,
	label string,
	got, forbidden []protocol.Location,
) {
	t.Helper()

	gotSet := traitMultiExclusionLocationSet(got)
	for _, loc := range forbidden {
		if gotSet[loc] {
			t.Errorf("%s: forbidden property location %v leaked into references %v",
				label, loc, got)
		}
	}
}

// TestRenameMethodCaseVariantReferences pins that method references match the
// case-variant call `$d->Save()` as `App\Dual::save`, including the self call,
// while the same-spelled property declaration `$Save` and property write
// `$d->Save = "x"` stay excluded based on their distinct ranges/kind.
func TestRenameMethodCaseVariantReferences(t *testing.T) {
	f := methodCaseVariantSetup(t)

	wantRefs := []protocol.Location{
		traitMultiExclusionLocation(t, f.dualPath, f.dualSrc, "$this->save();", "save", 1),
		traitMultiExclusionLocation(t, f.callerPath, f.callerSrc, "$d->save();", "save", 1),
		traitMultiExclusionLocation(t, f.callerPath, f.callerSrc, "$d->Save();", "Save", 1),
	}

	forbidden := []protocol.Location{
		traitMultiExclusionLocation(t, f.dualPath, f.dualSrc, `public string $Save = "";`, "$Save", 1),
		traitMultiExclusionLocation(t, f.callerPath, f.callerSrc, `$d->Save = "x";`, "Save", 1),
	}

	refs, err := f.idx.FindAllReferences("App\\Dual::save")
	if err != nil {
		t.Fatalf("FindAllReferences(App\\Dual::save) failed: %v", err)
	}
	gotFindAll := traitMultiExclusionRefLocations(refs)
	traitMultiExclusionAssertLocationsExact(t, "FindAllReferences(App\\Dual::save)", gotFindAll, wantRefs)
	methodCaseVariantAssertExcluded(t, "FindAllReferences(App\\Dual::save)", gotFindAll, forbidden)

	declPos := traitMultiExclusionTokenPosition(t, f.dualSrc, "public function save", "save", 1)
	gotHandle := traitMultiExclusionHandleReferences(t, f.ts, f.dualPath, declPos)
	traitMultiExclusionAssertLocationsExact(t, "HandleReferences at App\\Dual::save declaration", gotHandle, wantRefs)
	methodCaseVariantAssertExcluded(t, "HandleReferences at App\\Dual::save declaration", gotHandle, forbidden)
}

// TestRenameMethodCaseVariantRename pins that renaming App\Dual::save edits the
// method declaration, the self call, the exact-case call, and the case-variant
// call site (replacing its casing with the requested name), with no edit
// touching the `$Save` property declaration or `$d->Save = "x"` write.
func TestRenameMethodCaseVariantRename(t *testing.T) {
	f := methodCaseVariantSetup(t)

	declPos := traitMultiExclusionTokenPosition(t, f.dualSrc, "public function save", "save", 1)
	edit, err := f.ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(f.dualPath)},
			Position:     declPos,
		},
		NewName: "persist",
	})
	if err != nil {
		t.Fatalf("HandleRename at App\\Dual::save declaration failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename at App\\Dual::save declaration returned nil edit")
	}

	wantEdits := []string{
		traitMultiExclusionEditKey(t, f.dualPath, f.dualSrc, "public function save", "save", 1, "persist"),
		traitMultiExclusionEditKey(t, f.dualPath, f.dualSrc, "$this->save();", "save", 1, "persist"),
		traitMultiExclusionEditKey(t, f.callerPath, f.callerSrc, "$d->save();", "save", 1, "persist"),
		traitMultiExclusionEditKey(t, f.callerPath, f.callerSrc, "$d->Save();", "Save", 1, "persist"),
	}
	known := map[string]bool{
		filepath.Clean(f.dualPath):   true,
		filepath.Clean(f.callerPath): true,
	}
	traitMultiExclusionAssertEdits(t, "HandleRename at App\\Dual::save declaration", edit, wantEdits, known)

	traitMultiExclusionAssertTokenUntouched(
		t, "property declaration $Save", edit,
		f.dualPath, f.dualSrc, `public string $Save = "";`, "$Save", 1)
	traitMultiExclusionAssertTokenUntouched(
		t, "property write name Save", edit,
		f.callerPath, f.callerSrc, `$d->Save = "x";`, "Save", 1)
	traitMultiExclusionAssertTokenUntouched(
		t, "property write assignment", edit,
		f.callerPath, f.callerSrc, `$d->Save = "x";`, `= "x"`, 1)

	applyWorkspaceEditOnDisk(t, edit)

	wantDual := `<?php
namespace App;
class Dual {
    public string $Save = "";
    public function persist(): void {
        $this->persist();
    }
}
`
	wantCaller := `<?php
namespace App;
function caller(Dual $d): void {
    $d->persist();
    $d->persist();
    $d->Save = "x";
}
`
	gotDual, err := os.ReadFile(f.dualPath)
	if err != nil {
		t.Fatalf("read rewritten %s: %v", filepath.Base(f.dualPath), err)
	}
	if string(gotDual) != wantDual {
		t.Errorf("rewritten %s =\n%s\nwant:\n%s", filepath.Base(f.dualPath), gotDual, wantDual)
	}
	gotCaller, err := os.ReadFile(f.callerPath)
	if err != nil {
		t.Fatalf("read rewritten %s: %v", filepath.Base(f.callerPath), err)
	}
	if string(gotCaller) != wantCaller {
		t.Errorf("rewritten %s =\n%s\nwant:\n%s", filepath.Base(f.callerPath), gotCaller, wantCaller)
	}
}
