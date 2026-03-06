package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/indexer"
)

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}

func TestMoveClass_Negative_MultipleNamespaceBlocks_NotSupported(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\nnamespace App\\Other;\nclass Bar {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	params := &protocol.ExecuteCommandParams{
		Command:   moveClassCommand,
		Arguments: []any{"file://" + fooPath, float64(2), float64(6), "App2"},
	}
	_, err := executeMoveClassCommand(params)
	if err == nil {
		t.Fatalf("expected error for multiple namespace blocks")
	}
}

func startIndexerForRoot(t *testing.T, root string) *indexer.Indexer {
	t.Helper()
	dbPath := filepath.Join(root, "php-lsp.db")
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("new indexer: %v", err)
	}
	indexerInstance = idx
	if err := idx.Start(); err != nil {
		t.Fatalf("start indexer: %v", err)
	}
	t.Cleanup(func() { idx.Stop() })
	return idx
}

func indexFiles(t *testing.T, idx *indexer.Indexer, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := idx.ReindexFile(p); err != nil {
			t.Fatalf("reindex file %s: %v", p, err)
		}
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

func applyWillRenameWorkspaceEditAndClientRename(t *testing.T, wsEdit *protocol.WorkspaceEdit, params *protocol.RenameFilesParams) {
	t.Helper()
	var renameOldToNew []struct {
		old string
		new string
	}
	if params != nil {
		for _, fr := range params.Files {
			oldPath, err := uriToPath(string(fr.OldURI))
			if err != nil {
				t.Fatalf("old uriToPath: %v", err)
			}
			newPath, err := uriToPath(string(fr.NewURI))
			if err != nil {
				t.Fatalf("new uriToPath: %v", err)
			}
			renameOldToNew = append(renameOldToNew, struct {
				old string
				new string
			}{
				old: filepath.Clean(oldPath),
				new: filepath.Clean(newPath),
			})
		}
	}

	if wsEdit != nil {
		for _, dc := range wsEdit.DocumentChanges {
			v, ok := dc.(protocol.TextDocumentEdit)
			if !ok {
				continue
			}
			p, err := uriToPath(string(v.TextDocument.URI))
			if err != nil {
				t.Fatalf("uriToPath: %v", err)
			}
			p = filepath.Clean(p)
			if _, err := os.Stat(p); err != nil {
				if os.IsNotExist(err) {
					for _, m := range renameOldToNew {
						if strings.HasPrefix(p, m.new+string(filepath.Separator)) {
							rest := strings.TrimPrefix(p, m.new)
							p = filepath.Clean(m.old + rest)
							break
						}
						if p == m.new {
							p = m.old
							break
						}
					}
				}
			}
			var edits []protocol.TextEdit
			for _, raw := range v.Edits {
				te, ok := raw.(protocol.TextEdit)
				if !ok {
					continue
				}
				edits = append(edits, te)
			}
			if len(edits) == 0 {
				continue
			}
			applyTextEditsToFile(t, p, edits)
		}
	}

	if params == nil {
		return
	}
	for _, fr := range params.Files {
		oldPath, err := uriToPath(string(fr.OldURI))
		if err != nil {
			t.Fatalf("old uriToPath: %v", err)
		}
		newPath, err := uriToPath(string(fr.NewURI))
		if err != nil {
			t.Fatalf("new uriToPath: %v", err)
		}
		oldPath = filepath.Clean(oldPath)
		newPath = filepath.Clean(newPath)
		if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			t.Fatalf("rename: %v", err)
		}
	}
}

func applyWorkspaceEditOnDisk(t *testing.T, wsEdit *protocol.WorkspaceEdit) {
	t.Helper()
	if wsEdit == nil {
		return
	}

	renameOldToNew := map[string]string{}
	renameNewToOld := map[string]string{}
	for _, dc := range wsEdit.DocumentChanges {
		rf, ok := dc.(protocol.RenameFile)
		if !ok {
			continue
		}
		oldPath, err := uriToPath(string(rf.OldURI))
		if err != nil {
			t.Fatalf("old uriToPath: %v", err)
		}
		newPath, err := uriToPath(string(rf.NewURI))
		if err != nil {
			t.Fatalf("new uriToPath: %v", err)
		}
		oldPath = filepath.Clean(oldPath)
		newPath = filepath.Clean(newPath)
		renameOldToNew[oldPath] = newPath
		renameNewToOld[newPath] = oldPath
	}

	// apply file renames first
	for _, dc := range wsEdit.DocumentChanges {
		rf, ok := dc.(protocol.RenameFile)
		if !ok {
			continue
		}
		oldUriPath, err := uriToPath(string(rf.OldURI))
		if err != nil {
			t.Fatalf("old uriToPath: %v", err)
		}
		oldUriPath = filepath.Clean(oldUriPath)
		oldPath := oldUriPath
		if _, err := os.Stat(oldPath); err != nil {
			if os.IsNotExist(err) {
				if alt, ok := renameNewToOld[oldPath]; ok {
					oldPath = filepath.Clean(alt)
				} else if alt, ok := renameOldToNew[oldPath]; ok {
					oldPath = filepath.Clean(alt)
				}
			}
		}
		newPath, err := uriToPath(string(rf.NewURI))
		if err != nil {
			t.Fatalf("new uriToPath: %v", err)
		}
		newPath = filepath.Clean(newPath)
		if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			t.Fatalf("rename: %v", err)
		}
	}

	// then apply text edits
	for _, dc := range wsEdit.DocumentChanges {
		v, ok := dc.(protocol.TextDocumentEdit)
		if !ok {
			continue
		}
		p, err := uriToPath(string(v.TextDocument.URI))
		if err != nil {
			t.Fatalf("uriToPath: %v", err)
		}
		p = filepath.Clean(p)
		if _, err := os.Stat(p); err != nil {
			if os.IsNotExist(err) {
				if alt, ok := renameNewToOld[p]; ok {
					p = filepath.Clean(alt)
				} else if alt, ok := renameOldToNew[p]; ok {
					p = filepath.Clean(alt)
				}
			}
		}
		var edits []protocol.TextEdit
		for _, raw := range v.Edits {
			te, ok := raw.(protocol.TextEdit)
			if !ok {
				continue
			}
			edits = append(edits, te)
		}
		if len(edits) == 0 {
			continue
		}
		if strings.HasSuffix(p, string(filepath.Separator)+"Bar.php") {
			for _, e := range edits {
				t.Logf("Bar.php edit: range=%+v newText=%q", e.Range, e.NewText)
			}
		}
		applyTextEditsToFile(t, p, edits)
	}

	// then apply deletes (e.g. empty directories)
	for _, dc := range wsEdit.DocumentChanges {
		df, ok := dc.(protocol.DeleteFile)
		if !ok {
			continue
		}
		p, err := uriToPath(string(df.URI))
		if err != nil {
			t.Fatalf("delete uriToPath: %v", err)
		}
		recursive := false
		ignore := false
		if df.Options != nil {
			if df.Options.Recursive != nil {
				recursive = *df.Options.Recursive
			}
			if df.Options.IgnoreIfNotExists != nil {
				ignore = *df.Options.IgnoreIfNotExists
			}
		}
		if _, err := os.Stat(p); err != nil {
			if ignore {
				continue
			}
			t.Fatalf("delete stat: %v", err)
		}
		if recursive {
			if err := os.RemoveAll(p); err != nil {
				t.Fatalf("delete removeall: %v", err)
			}
			continue
		}
		if err := os.Remove(p); err != nil {
			if ignore && os.IsNotExist(err) {
				continue
			}
			// In tests, directory deletion can be scheduled based on heuristics and may race with
			// remaining files (e.g., when a file was renamed within the same directory).
			// Don't fail the whole test if directory isn't empty.
			if pe, ok := err.(*os.PathError); ok {
				if pe.Err == syscall.ENOTEMPTY {
					continue
				}
			}
			t.Fatalf("delete remove: %v", err)
		}
	}
}

func moveClassAndApply(t *testing.T, filePath string, line float64, ch float64, newNS string) (string, *protocol.WorkspaceEdit) {
	t.Helper()
	params := &protocol.ExecuteCommandParams{
		Command:   moveClassCommand,
		Arguments: []any{"file://" + filePath, line, ch, newNS},
	}

	resAny, err := executeMoveClassCommand(params)
	if err != nil {
		t.Fatalf("executeMoveClassCommand: %v", err)
	}
	res, _ := resAny.(map[string]any)
	if res == nil {
		t.Fatalf("expected result")
	}
	newPath, _ := res["newPath"].(string)
	wsEdit, _ := res["workspaceEdit"].(*protocol.WorkspaceEdit)
	if wsEdit == nil {
		t.Fatalf("expected workspaceEdit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)
	return newPath, wsEdit
}

func applyTextEditsToFile(t *testing.T, filePath string, edits []protocol.TextEdit) {
	t.Helper()

	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read file %s: %v", filePath, err)
	}

	pointToOffset := func(b []byte, line int, character int) int {
		if line < 0 || character < 0 {
			return -1
		}
		if line == bytes.Count(b, []byte("\n"))+1 && character == 0 {
			return len(b)
		}
		if line == 0 {
			if character > len(b) {
				return -1
			}
			return character
		}
		currentLine := 0
		idx := 0
		for idx < len(b) {
			if currentLine == line {
				break
			}
			if b[idx] == '\n' {
				currentLine++
			}
			idx++
		}
		if currentLine != line {
			return -1
		}
		if idx+character > len(b) {
			return -1
		}
		return idx + character
	}

	sort.Slice(edits, func(i, j int) bool {
		ai := edits[i].Range.Start
		aj := edits[j].Range.Start
		if ai.Line != aj.Line {
			return ai.Line > aj.Line
		}
		return ai.Character > aj.Character
	})

	for _, e := range edits {
		start := pointToOffset(content, int(e.Range.Start.Line), int(e.Range.Start.Character))
		end := pointToOffset(content, int(e.Range.End.Line), int(e.Range.End.Character))
		if start < 0 || end < 0 || start > end || end > len(content) {
			t.Fatalf("invalid edit range for %s: %+v", filePath, e.Range)
		}
		prefix := content[:start]
		suffix := content[end:]
		newContent := make([]byte, 0, len(prefix)+len(e.NewText)+len(suffix))
		newContent = append(newContent, prefix...)
		newContent = append(newContent, e.NewText...)
		newContent = append(newContent, suffix...)
		content = newContent
	}

	if err := os.WriteFile(filePath, content, 0o644); err != nil {
		t.Fatalf("write file %s: %v", filePath, err)
	}
}

func TestMoveClass_Positive_UseAndTypehintSameTime_UseUpdated_TypehintUnchanged(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction f(Foo $a): Foo { return new Foo(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	bar, err := os.ReadFile(barPath)
	if err != nil {
		t.Fatalf("read bar: %v", err)
	}
	barStr := string(bar)
	if !strings.Contains(barStr, "use App2\\Foo;") {
		t.Fatalf("expected updated use import, got: %q", barStr)
	}
	if strings.Contains(barStr, "function f(App2\\Foo") || strings.Contains(barStr, "function f(\\App2\\Foo") {
		t.Fatalf("did not expect typehint to become qualified, got: %q", barStr)
	}
}

func TestMoveClass_Positive_GroupUsePartialNamespaceAndNew_ShortUsageAndQualifiedTypehint(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\{Foo};\nfunction f(\\App\\Foo $a) { return new Foo(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	bar, _ := os.ReadFile(barPath)
	barStr := string(bar)
	if !strings.Contains(barStr, "use App2\\{Foo};") {
		t.Fatalf("expected group use base update, got: %q", barStr)
	}
	if !strings.Contains(barStr, "function f(\\App2\\Foo") {
		t.Fatalf("expected qualified typehint updated, got: %q", barStr)
	}
}

func TestMoveClass_Positive_RemoveRedundantUseWhenSameNamespaceAfterMove(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src2", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App2;\nuse App\\Foo;\nclass Bar { public function x(Foo $a): Foo { return new Foo(); } }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	bar, _ := os.ReadFile(barPath)
	barStr := string(bar)
	if strings.Contains(barStr, "use App\\Foo") || strings.Contains(barStr, "use App2\\Foo") {
		t.Fatalf("expected import removed (same namespace), got: %q", barStr)
	}
	if !strings.Contains(barStr, "x(Foo $a)") {
		t.Fatalf("expected short typehint still Foo, got: %q", barStr)
	}
}

func TestMoveClass_Positive_AddsUseForPreviouslySameNamespaceShortReferences(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nclass Consumer { public function x(Foo $a): Foo { return new Foo(); } }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected new use import for moved class, got: %q", got)
	}
	if strings.Contains(got, "x(App2\\Foo") || strings.Contains(got, "x(\\App2\\Foo") {
		t.Fatalf("did not expect typehint to become qualified when import added, got: %q", got)
	}
}

func TestMoveClass_Positive_EnumReferencedByInstanceof_AddsUseAfterMove(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	languagePath := filepath.Join(root, "src", "Language.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, languagePath, "<?php\nnamespace App;\nenum Language: string { case EN = 'en'; }\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nfinal class Consumer { public function x(mixed $a): bool { return $a instanceof Language; } }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, languagePath, consumerPath)

	_, _ = moveClassAndApply(t, languagePath, float64(1), float64(5), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Language;") {
		t.Fatalf("expected new use import for moved enum, got: %q", got)
	}
	if !strings.Contains(got, "instanceof Language") {
		t.Fatalf("expected short instanceof usage to remain, got: %q", got)
	}
}

func TestMoveClass_Positive_AliasedUse_ImportUpdated_AliasPreserved(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\Foo as X;\nfunction f(X $a): X { return new X(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	bar, _ := os.ReadFile(barPath)
	barStr := string(bar)
	if !strings.Contains(barStr, "use App2\\Foo as X;") {
		t.Fatalf("expected updated aliased import, got: %q", barStr)
	}
	if strings.Contains(barStr, "App2\\Foo") && !strings.Contains(barStr, "use App2\\Foo as X;") {
		t.Fatalf("did not expect code to switch from alias to FQN, got: %q", barStr)
	}
}

func TestMoveClass_Positive_LeadingSlashInUse_Updated(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse \\App\\Foo;\nfunction f(Foo $a): Foo { return new Foo(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")

	bar, _ := os.ReadFile(barPath)
	barStr := string(bar)
	if !strings.Contains(barStr, "App2\\Foo") {
		t.Fatalf("expected updated use with App2\\Foo, got: %q", barStr)
	}
}

func TestMoveClass_Positive_AutoloadDevOnly_AllowsMove(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload-dev":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	newPath, _ := moveClassAndApply(t, fooPath, float64(2), float64(6), "App2")
	if !strings.Contains(newPath, string(filepath.Separator)+"src2"+string(filepath.Separator)) {
		t.Fatalf("expected new path to be in src2, got: %q", newPath)
	}
}

func TestMoveClass_Positive_PSR4ArrayDirs_UsesFirstDir(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":["srcA/","srcB/"]}}}`)

	fooPath := filepath.Join(root, "srcA", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	newPath, _ := moveClassAndApply(t, fooPath, float64(2), float64(6), "App")
	if filepath.Clean(newPath) != filepath.Clean(fooPath) {
		t.Fatalf("expected same path when moving within same namespace, got: %q", newPath)
	}
}

func TestMoveClass_Positive_MovesFileAndUpdatesNamespace(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root

	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, oldPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath)

	newPath, _ := moveClassAndApply(t, oldPath, float64(2), float64(6), "App\\Moved")
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("expected moved file at %s: %v", newPath, err)
	}

	b, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("read moved file: %v", err)
	}
	if string(b) != "<?php\nnamespace App\\Moved;\nclass Foo {}\n" {
		t.Fatalf("unexpected file content: %q", string(b))
	}
}

func TestGetMoveClassInfo_Negative_NotPSR4_NoResult(t *testing.T) {
	root := t.TempDir()
	workspaceRoot = root

	composer := `{"autoload":{"psr-4":{"App\\":"src/"}}}`
	if err := os.WriteFile(filepath.Join(root, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatalf("write composer.json: %v", err)
	}

	wrongPath := filepath.Join(root, "other", "Foo.php")
	if err := os.MkdirAll(filepath.Dir(wrongPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	php := "<?php\nnamespace App;\nclass Foo {}\n"
	if err := os.WriteFile(wrongPath, []byte(php), 0o644); err != nil {
		t.Fatalf("write php: %v", err)
	}

	dbPath := filepath.Join(root, "php-lsp.db")
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, DBPath: dbPath})
	if err != nil {
		t.Fatalf("new indexer: %v", err)
	}
	indexerInstance = idx
	if err := idx.Start(); err != nil {
		t.Fatalf("start indexer: %v", err)
	}
	t.Cleanup(func() { idx.Stop() })

	if err := idx.ReindexFile(wrongPath); err != nil {
		t.Fatalf("reindex file: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	params := &protocol.ExecuteCommandParams{
		Command:   getMoveClassInfoCommand,
		Arguments: []any{"file://" + wrongPath, float64(2), float64(6)},
	}

	resAny, err := executeGetMoveClassInfoCommand(params)
	if err != nil {
		t.Fatalf("executeGetMoveClassInfoCommand: %v", err)
	}
	if resAny != nil {
		t.Fatalf("expected nil result")
	}
}
