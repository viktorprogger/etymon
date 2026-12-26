package server

import (
	"path/filepath"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func fr1FunctionRename(t *testing.T, ts *TestServer, path, src, newName string) map[string][]protocol.TextEdit {
	t.Helper()
	pos := positionOf(t, src, "function helper", 1)
	pos.Character += uint32(len("function ")) //nolint:gosec // ASCII fixture
	e := ws10Followup3Rename(t, ts, path, pos, newName)
	return collectRenameEdits(t, e)
}

func fr1AssertFunctionEdit(t *testing.T, edits []protocol.TextEdit, start protocol.Position, text string) {
	t.Helper()
	for _, edit := range edits {
		if edit.Range.Start == start && edit.NewText == text {
			return
		}
	}
	t.Fatalf("missing edit at %+v -> %q; got %+v", start, text, edits)
}

func TestFR1RelativeQualifiedFunctionRenameAndReferences(t *testing.T) {
	ts := NewTestServer(t)
	targetPath := filepath.Join(ts.tmpDir, "OtherApp.php")
	callerPath := filepath.Join(ts.tmpDir, "RelativeCaller.php")
	targetSrc := `<?php
namespace Other\App;
function helper(): void {}
`
	callerSrc := `<?php
namespace Other;
function run(): void { App\helper(); }
`
	writeFile(t, targetPath, targetSrc)
	writeFile(t, callerPath, callerSrc)
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, targetPath, callerPath)

	refs, err := idx.FindReferences(`Other\App\helper`)
	if err != nil {
		t.Fatalf("FindReferences: %v", err)
	}
	if len(refs) != 1 || refs[0].FilePath != callerPath {
		t.Fatalf("relative-qualified references = %+v, want one caller reference", refs)
	}

	byFile := fr1FunctionRename(t, ts, targetPath, targetSrc, "renamed")
	fr1AssertFunctionEdit(t, byFile[targetPath], positionOf(t, targetSrc, "helper", 1), "renamed")
	// The relative `App\helper` spelling must remain relative after rename.
	fr1AssertFunctionEdit(t, byFile[callerPath], positionOf(t, callerSrc, "App\\helper", 1), `App\renamed`)
}

func TestFR1AliasAndLeadingBackslashFunctionRenamePreserveStyle(t *testing.T) {
	ts := NewTestServer(t)
	aliasTarget := filepath.Join(ts.tmpDir, "VendorApp.php")
	aliasCaller := filepath.Join(ts.tmpDir, "AliasCaller.php")
	globalTarget := filepath.Join(ts.tmpDir, "App.php")
	globalCaller := filepath.Join(ts.tmpDir, "GlobalCaller.php")
	aliasTargetSrc := `<?php
namespace Vendor\App;
function helper(): void {}
`
	aliasCallerSrc := `<?php
namespace Other;
use Vendor\App as App;
function run(): void { App\helper(); }
`
	globalTargetSrc := `<?php
namespace App;
function helper(): void {}
`
	globalCallerSrc := `<?php
namespace Other;
function run(): void { \App\helper(); }
`
	for path, src := range map[string]string{
		aliasTarget: aliasTargetSrc, aliasCaller: aliasCallerSrc,
		globalTarget: globalTargetSrc, globalCaller: globalCallerSrc,
	} {
		writeFile(t, path, src)
	}
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, aliasTarget, aliasCaller, globalTarget, globalCaller)

	refs, err := idx.FindReferences(`Vendor\App\helper`)
	if err != nil {
		t.Fatalf("FindReferences alias: %v", err)
	}
	if len(refs) != 1 || refs[0].FilePath != aliasCaller {
		t.Fatalf("aliased references = %+v, want one alias caller reference", refs)
	}
	refs, err = idx.FindReferences(`App\helper`)
	if err != nil {
		t.Fatalf("FindReferences global: %v", err)
	}
	if len(refs) != 1 || refs[0].FilePath != globalCaller {
		t.Fatalf("leading-backslash references = %+v, want one global caller reference", refs)
	}

	aliasEdits := fr1FunctionRename(t, ts, aliasTarget, aliasTargetSrc, "renamed")
	fr1AssertFunctionEdit(t, aliasEdits[aliasCaller], positionOf(t, aliasCallerSrc, "App\\helper", 1), `App\renamed`)
	globalEdits := fr1FunctionRename(t, ts, globalTarget, globalTargetSrc, "renamed")
	fr1AssertFunctionEdit(t, globalEdits[globalCaller], positionOf(t, globalCallerSrc, `\App\helper`, 1), `\App\renamed`)
}

func TestFR1FunctionRenameDoesNotCrossSameTokenClass(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "Class.php")
	functionPath := filepath.Join(ts.tmpDir, "Function.php")
	callerPath := filepath.Join(ts.tmpDir, "KindCaller.php")
	classSrc := `<?php
namespace App;
class helper {}
`
	functionSrc := `<?php
namespace App;
function helper(): void {}
`
	callerSrc := `<?php
namespace Other;
function run(): void { \App\helper(); new \App\helper(); }
`
	writeFile(t, classPath, classSrc)
	writeFile(t, functionPath, functionSrc)
	writeFile(t, callerPath, callerSrc)
	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, functionPath, callerPath)

	byFile := fr1FunctionRename(t, ts, functionPath, functionSrc, "renamed")
	if got := byFile[classPath]; len(got) != 0 {
		t.Fatalf("function rename crossed into same-token class: %+v", got)
	}
	if got := byFile[callerPath]; len(got) != 1 || got[0].NewText != `\App\renamed` {
		t.Fatalf("function rename edits for caller = %+v, want only function call", got)
	}
}
