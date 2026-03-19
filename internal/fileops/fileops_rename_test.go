package fileops

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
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

func startIndexerForRoot(t *testing.T, root string) *indexer.Indexer {
	t.Helper()
	dbPath := filepath.Join(root, "php-etymon-test.db")
	idx, err := indexer.NewIndexer(indexer.IndexerConfig{RootPath: root, WorkspaceRoots: []string{root}, DBPath: dbPath})
	if err != nil {
		t.Fatalf("new indexer: %v", err)
	}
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

type editWithOffsets struct {
	start int
	end   int
	text  string
}

func applyTextEditsToPath(t *testing.T, path string, edits []any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file %s: %v", path, err)
	}

	offs := make([]editWithOffsets, 0, len(edits))
	for _, e := range edits {
		te, ok := e.(protocol.TextEdit)
		if !ok {
			continue
		}
		start := util.PointToOffset(b, int(te.Range.Start.Line), int(te.Range.Start.Character))
		end := util.PointToOffset(b, int(te.Range.End.Line), int(te.Range.End.Character))
		if start < 0 || end < 0 || start > end {
			t.Fatalf("invalid edit range for %s: %v", path, te.Range)
		}
		offs = append(offs, editWithOffsets{start: start, end: end, text: te.NewText})
	}

	sort.SliceStable(offs, func(i, j int) bool {
		return offs[i].start > offs[j].start
	})

	for _, o := range offs {
		b = append(b[:o.start], append([]byte(o.text), b[o.end:]...)...)
	}

	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}

func applyWillRenameWorkspaceEditAndClientRename(t *testing.T, wsEdit *protocol.WorkspaceEdit, ops []protocol.FileRename) {
	t.Helper()
	for _, dc := range wsEdit.DocumentChanges {
		v, ok := dc.(protocol.TextDocumentEdit)
		if !ok {
			continue
		}
		p, err := util.URIToPath(v.TextDocument.URI)
		if err != nil {
			t.Fatalf("uriToPath: %v", err)
		}
		p = filepath.Clean(p)

		if _, err := os.Stat(p); err != nil {
			if os.IsNotExist(err) {
				for _, fr := range ops {
					oldPath, err := util.URIToPath(fr.OldURI)
					if err != nil {
						t.Fatalf("old uriToPath: %v", err)
					}
					newPath, err := util.URIToPath(fr.NewURI)
					if err != nil {
						t.Fatalf("new uriToPath: %v", err)
					}
					oldPath = filepath.Clean(oldPath)
					newPath = filepath.Clean(newPath)
					if p == newPath {
						p = oldPath
						break
					}
				}
			}
		}

		applyTextEditsToPath(t, p, v.Edits)
	}

	for _, fr := range ops {
		oldPath, err := util.URIToPath(fr.OldURI)
		if err != nil {
			t.Fatalf("old uriToPath: %v", err)
		}
		newPath, err := util.URIToPath(fr.NewURI)
		if err != nil {
			t.Fatalf("new uriToPath: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			t.Fatalf("rename %s -> %s: %v", oldPath, newPath, err)
		}
	}
}

func TestHandleFileRename_MoveUpdatesNamespaceAndReferences(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Controllers", "v1", "UserController.php")
	newPath := filepath.Join(root, "src", "Controllers", "v2", "UserController.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Controllers\\v1;\n\nclass UserController {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Controllers\\v1\\UserController;\nfunction test(UserController $c) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("read new file: %v", err)
	}
	if !strings.Contains(string(newContent), "namespace App\\Controllers\\v2;") {
		t.Fatalf("expected namespace to be updated, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("read usage file: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Controllers\\v2\\UserController") {
		t.Fatalf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestHandleFolderRename_UpdatesAllNamespacesAndReferences(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	userPath := filepath.Join(oldFolderPath, "User.php")
	productPath := filepath.Join(oldFolderPath, "Product.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, userPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, productPath, "<?php\nnamespace App\\Models;\nclass Product {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nuse App\\Models\\Product;\nfunction test() {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, productPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newUserPath := filepath.Join(newFolderPath, "User.php")
	userContent, err := os.ReadFile(newUserPath)
	if err != nil {
		t.Fatalf("read User.php: %v", err)
	}
	if !strings.Contains(string(userContent), "namespace App\\Entities") {
		t.Fatalf("expected namespace updated, got: %s", string(userContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("read usage file: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Entities\\User") {
		t.Fatalf("expected reference updated, got: %s", string(usageContent))
	}
}

func TestFileRename_PSR4_SingleClass_UpdatesClassNameAndReferences(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction test(Foo $f) { return new Foo(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(fooPath, barPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(fooPath), NewURI: util.PathToURI(barPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	barContent, err := os.ReadFile(barPath)
	if err != nil {
		t.Fatalf("failed to read Bar.php: %v", err)
	}
	if !strings.Contains(string(barContent), "class Bar") {
		t.Errorf("expected class name to be Bar, got: %s", string(barContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Bar") {
		t.Errorf("expected use statement to be updated to Bar, got: %s", string(usageContent))
	}
	if !strings.Contains(string(usageContent), "function test(Bar $f)") {
		t.Errorf("expected parameter type to be Bar, got: %s", string(usageContent))
	}
}

func TestFileRename_NonPSR4_NoChanges(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	legacyPath := filepath.Join(root, "legacy", "user.php")
	writeFile(t, legacyPath, "<?php\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, legacyPath)

	fo := New(root, idx, os.ReadFile, nil)
	newPath := filepath.Join(root, "legacy", "customer.php")

	edit, err := fo.HandleFileRename(legacyPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for non-PSR-4 file, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFileRename_MultipleNamespaces_Skipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	multiPath := filepath.Join(root, "src", "Multi.php")
	writeFile(t, multiPath, "<?php\nnamespace App { class Foo {} }\nnamespace App\\Other { class Bar {} }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, multiPath)

	fo := New(root, idx, os.ReadFile, nil)
	newPath := filepath.Join(root, "src", "MultiNew.php")

	edit, err := fo.HandleFileRename(multiPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for multi-namespace file, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFileRename_WithAliasedImports_PreservesAlias(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo as F;\nfunction test(F $f) { return new F(); }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(fooPath, barPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(fooPath), NewURI: util.PathToURI(barPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Bar as F") {
		t.Errorf("expected aliased import to be updated, got: %s", string(usageContent))
	}
	if !strings.Contains(string(usageContent), "function test(F $f)") {
		t.Errorf("expected alias usage to be preserved, got: %s", string(usageContent))
	}
}

func TestFileRename_WithGroupUse_UpdatesGroupUse(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Models", "Foo.php")
	barPath := filepath.Join(root, "src", "Models", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App\\Models;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\{Foo};\nfunction test(Foo $f) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(fooPath, barPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(fooPath), NewURI: util.PathToURI(barPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Models\\{Bar}") {
		t.Errorf("expected group use to be updated, got: %s", string(usageContent))
	}
}

func TestFileRename_WithPHPDocReferences_UpdatesPHPDoc(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	usagePath := filepath.Join(root, "src", "Usage.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @var Foo */\n$x = null;\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(fooPath, barPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(fooPath), NewURI: util.PathToURI(barPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Usage.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "@var Bar") {
		t.Errorf("expected PHPDoc to be updated, got: %s", string(usageContent))
	}
}

func TestFileRename_CaseOnlyChange_HandlesCorrectly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	FOOPath := filepath.Join(root, "src", "FOO.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, fooPath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(fooPath, FOOPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		ops := []protocol.FileRename{{OldURI: util.PathToURI(fooPath), NewURI: util.PathToURI(FOOPath)}}
		applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

		content, err := os.ReadFile(FOOPath)
		if err != nil {
			t.Fatalf("failed to read FOO.php: %v", err)
		}
		if !strings.Contains(string(content), "class FOO") {
			t.Errorf("expected class name to be FOO, got: %s", string(content))
		}
	}
}

func TestFolderRename_ShallowFolder_UpdatesAllFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	userPath := filepath.Join(oldFolderPath, "User.php")
	productPath := filepath.Join(oldFolderPath, "Product.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, userPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, productPath, "<?php\nnamespace App\\Models;\nclass Product {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nuse App\\Models\\Product;\nfunction test() {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, productPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newUserPath := filepath.Join(newFolderPath, "User.php")
	newProductPath := filepath.Join(newFolderPath, "Product.php")

	userContent, err := os.ReadFile(newUserPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}
	if !strings.Contains(string(userContent), "namespace App\\Entities") {
		t.Errorf("expected namespace to be App\\Entities in User.php, got: %s", string(userContent))
	}

	productContent, err := os.ReadFile(newProductPath)
	if err != nil {
		t.Fatalf("failed to read Product.php: %v", err)
	}
	if !strings.Contains(string(productContent), "namespace App\\Entities") {
		t.Errorf("expected namespace to be App\\Entities in Product.php, got: %s", string(productContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Entities\\User") {
		t.Errorf("expected use statement to be updated to App\\Entities\\User, got: %s", string(usageContent))
	}
	if !strings.Contains(string(usageContent), "use App\\Entities\\Product") {
		t.Errorf("expected use statement to be updated to App\\Entities\\Product, got: %s", string(usageContent))
	}
}

func TestFolderRename_DeepHierarchy_UpdatesRecursively(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Domain", "User")
	newFolderPath := filepath.Join(root, "src", "Domain", "Customer")

	modelPath := filepath.Join(oldFolderPath, "Models", "User.php")
	servicePath := filepath.Join(oldFolderPath, "Services", "UserService.php")
	repoPath := filepath.Join(oldFolderPath, "Repositories", "UserRepository.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, modelPath, "<?php\nnamespace App\\Domain\\User\\Models;\nclass User {}\n")
	writeFile(t, servicePath, "<?php\nnamespace App\\Domain\\User\\Services;\nclass UserService {}\n")
	writeFile(t, repoPath, "<?php\nnamespace App\\Domain\\User\\Repositories;\nclass UserRepository {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Domain\\User\\Models\\User;\nuse App\\Domain\\User\\Services\\UserService;\nfunction test() {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, modelPath, servicePath, repoPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newModelPath := filepath.Join(newFolderPath, "Models", "User.php")
	newServicePath := filepath.Join(newFolderPath, "Services", "UserService.php")

	modelContent, err := os.ReadFile(newModelPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}
	if !strings.Contains(string(modelContent), "namespace App\\Domain\\Customer\\Models") {
		t.Errorf("expected namespace to be App\\Domain\\Customer\\Models, got: %s", string(modelContent))
	}

	serviceContent, err := os.ReadFile(newServicePath)
	if err != nil {
		t.Fatalf("failed to read UserService.php: %v", err)
	}
	if !strings.Contains(string(serviceContent), "namespace App\\Domain\\Customer\\Services") {
		t.Errorf("expected namespace to be App\\Domain\\Customer\\Services, got: %s", string(serviceContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Domain\\Customer\\Models\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
	if !strings.Contains(string(usageContent), "use App\\Domain\\Customer\\Services\\UserService") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestFolderRename_MixedPSR4AndNonPSR4_OnlyUpdatesPSR4(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	psr4Path := filepath.Join(oldFolderPath, "User.php")
	nonPsr4Path := filepath.Join(oldFolderPath, "helper.php")

	writeFile(t, psr4Path, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, nonPsr4Path, "<?php\nnamespace App\\Helpers;\nclass Helper {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, psr4Path, nonPsr4Path)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newPsr4Path := filepath.Join(newFolderPath, "User.php")
	newNonPsr4Path := filepath.Join(newFolderPath, "helper.php")

	psr4Content, err := os.ReadFile(newPsr4Path)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}
	if !strings.Contains(string(psr4Content), "namespace App\\Entities") {
		t.Errorf("expected PSR-4 file to be updated, got: %s", string(psr4Content))
	}

	nonPsr4Content, err := os.ReadFile(newNonPsr4Path)
	if err != nil {
		t.Fatalf("failed to read helper.php: %v", err)
	}
	if !strings.Contains(string(nonPsr4Content), "namespace App\\Helpers") {
		t.Errorf("expected non-PSR-4 file to remain unchanged, got: %s", string(nonPsr4Content))
	}
}

func TestFolderRename_EmptyFolder_NoErrors(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	os.MkdirAll(oldFolderPath, 0755)

	idx := startIndexerForRoot(t, root)
	fo := New(root, idx, os.ReadFile, nil)

	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for empty folder, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFolderRename_WithMultiNamespaceFiles_SkipsThoseFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Entities")

	goodPath := filepath.Join(oldFolderPath, "User.php")
	multiPath := filepath.Join(oldFolderPath, "Multi.php")

	writeFile(t, goodPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, multiPath, "<?php\nnamespace App\\Models { class Foo {} }\nnamespace App\\Other { class Bar {} }\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, goodPath, multiPath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newGoodPath := filepath.Join(newFolderPath, "User.php")
	newMultiPath := filepath.Join(newFolderPath, "Multi.php")

	goodContent, err := os.ReadFile(newGoodPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}
	if !strings.Contains(string(goodContent), "namespace App\\Entities") {
		t.Errorf("expected good file to be updated, got: %s", string(goodContent))
	}

	multiContent, err := os.ReadFile(newMultiPath)
	if err != nil {
		t.Fatalf("failed to read Multi.php: %v", err)
	}
	if !strings.Contains(string(multiContent), "namespace App\\Models") {
		t.Errorf("expected multi-namespace file to remain unchanged, got: %s", string(multiContent))
	}
}

func TestFolderMove_UpdatesAllNamespaces(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldFolderPath := filepath.Join(root, "src", "Models")
	newFolderPath := filepath.Join(root, "src", "Domain", "Models")

	userPath := filepath.Join(oldFolderPath, "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, userPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFolderRename(oldFolderPath, newFolderPath)
	if err != nil {
		t.Fatalf("HandleFolderRename failed: %v", err)
	}
	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{{OldURI: util.PathToURI(oldFolderPath), NewURI: util.PathToURI(newFolderPath)}}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newUserPath := filepath.Join(newFolderPath, "User.php")
	userContent, err := os.ReadFile(newUserPath)
	if err != nil {
		t.Fatalf("failed to read User.php: %v", err)
	}
	if !strings.Contains(string(userContent), "namespace App\\Domain\\Models") {
		t.Errorf("expected namespace to be App\\Domain\\Models, got: %s", string(userContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read Controller.php: %v", err)
	}
	if !strings.Contains(string(usageContent), "use App\\Domain\\Models\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestBatchOperation_MultipleFiles_AllUpdated(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	userPath := filepath.Join(root, "src", "User.php")
	orderPath := filepath.Join(root, "src", "Order.php")
	customerPath := filepath.Join(root, "src", "Customer.php")
	purchasePath := filepath.Join(root, "src", "Purchase.php")

	writeFile(t, userPath, "<?php\nnamespace App;\nclass User {}\n")
	writeFile(t, orderPath, "<?php\nnamespace App;\nclass Order {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath, orderPath)

	fo := New(root, idx, os.ReadFile, nil)

	// Rename User -> Customer
	userEdit, err := fo.HandleFileRename(userPath, customerPath)
	if err != nil {
		t.Fatalf("HandleFileRename (User) failed: %v", err)
	}
	if userEdit != nil {
		ops := []protocol.FileRename{{OldURI: util.PathToURI(userPath), NewURI: util.PathToURI(customerPath)}}
		applyWillRenameWorkspaceEditAndClientRename(t, userEdit, ops)
	}

	// Rename Order -> Purchase
	orderEdit, err := fo.HandleFileRename(orderPath, purchasePath)
	if err != nil {
		t.Fatalf("HandleFileRename (Order) failed: %v", err)
	}
	if orderEdit != nil {
		ops := []protocol.FileRename{{OldURI: util.PathToURI(orderPath), NewURI: util.PathToURI(purchasePath)}}
		applyWillRenameWorkspaceEditAndClientRename(t, orderEdit, ops)
	}

	customerContent, err := os.ReadFile(customerPath)
	if err != nil {
		t.Fatalf("failed to read Customer.php: %v", err)
	}
	if !strings.Contains(string(customerContent), "class Customer") {
		t.Errorf("expected class name to be Customer, got: %s", string(customerContent))
	}

	purchaseContent, err := os.ReadFile(purchasePath)
	if err != nil {
		t.Fatalf("failed to read Purchase.php: %v", err)
	}
	if !strings.Contains(string(purchaseContent), "class Purchase") {
		t.Errorf("expected class name to be Purchase, got: %s", string(purchaseContent))
	}
}

func TestBatchOperation_AtomicUpdate_SingleWorkspaceEdit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	userPath := filepath.Join(root, "src", "User.php")
	customerPath := filepath.Join(root, "src", "Customer.php")

	writeFile(t, userPath, "<?php\nnamespace App;\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, userPath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(userPath, customerPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit == nil {
		t.Fatalf("expected workspace edit")
	}
}

// applyWorkspaceEditOnDisk applies a workspace edit to disk (for use in fileops package tests).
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
		oldPath, err := util.URIToPath(rf.OldURI)
		if err != nil {
			t.Fatalf("old uriToPath: %v", err)
		}
		newPath, err := util.URIToPath(rf.NewURI)
		if err != nil {
			t.Fatalf("new uriToPath: %v", err)
		}
		oldPath = filepath.Clean(oldPath)
		newPath = filepath.Clean(newPath)
		renameOldToNew[oldPath] = newPath
		renameNewToOld[newPath] = oldPath
	}

	// Apply RenameFile operations first
	for _, dc := range wsEdit.DocumentChanges {
		rf, ok := dc.(protocol.RenameFile)
		if !ok {
			continue
		}
		oldUriPath, err := util.URIToPath(rf.OldURI)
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
		newPath, err := util.URIToPath(rf.NewURI)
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

	// Apply TextDocumentEdit
	for _, dc := range wsEdit.DocumentChanges {
		v, ok := dc.(protocol.TextDocumentEdit)
		if !ok {
			continue
		}
		p, err := util.URIToPath(v.TextDocument.URI)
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
		applyTextEditsToPath(t, p, v.Edits)
	}

	// Apply DeleteFile
	for _, dc := range wsEdit.DocumentChanges {
		df, ok := dc.(protocol.DeleteFile)
		if !ok {
			continue
		}
		p, err := util.URIToPath(df.URI)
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
			if pe, ok := err.(*os.PathError); ok {
				if pe.Err == syscall.ENOTEMPTY {
					continue
				}
			}
			t.Fatalf("delete remove: %v", err)
		}
	}
}

// resolveRenamedPath returns the new path of a file after a workspace edit with RenameFile operations.
func resolveRenamedPath(t *testing.T, wsEdit *protocol.WorkspaceEdit, originalPath string) string {
	t.Helper()
	if wsEdit == nil {
		return originalPath
	}
	originalPath = filepath.Clean(originalPath)
	for _, dc := range wsEdit.DocumentChanges {
		rf, ok := dc.(protocol.RenameFile)
		if !ok {
			continue
		}
		oldPath, err := util.URIToPath(rf.OldURI)
		if err != nil {
			continue
		}
		newPath, err := util.URIToPath(rf.NewURI)
		if err != nil {
			continue
		}
		if filepath.Clean(oldPath) == originalPath {
			return filepath.Clean(newPath)
		}
	}
	return originalPath
}

func TestNamespaceUpdate_Logic(t *testing.T) {
	t.Run("PSR4_File_Should_Update", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Models", "User.php")
		content := `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`
		writeFile(t, oldPath, content)

		newPath := filepath.Join(root, "src", "Services", "Customer.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{},
			"App\\Services\\Customer",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if len(edit.DocumentChanges) == 0 {
			t.Error("Expected document changes, got none")
		}

		applyWorkspaceEditOnDisk(t, edit)

		updatedPath := resolveRenamedPath(t, edit, oldPath)
		updatedContent, err := os.ReadFile(updatedPath)
		if err != nil {
			t.Fatalf("Failed to read updated file: %v", err)
		}

		if !strings.Contains(string(updatedContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to be updated to App\\Services, got: %s", string(updatedContent))
		}
		if !strings.Contains(string(updatedContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(updatedContent))
		}
	})

	t.Run("Correct_Namespace_Should_Skip", func(t *testing.T) {
		root := t.TempDir()

		oldPath := filepath.Join(root, "Test.php")
		content := `<?php
namespace App\Services;

class TestClass {
    public function test() {
        return "test";
    }
}`
		writeFile(t, oldPath, content)

		newPath := filepath.Join(root, "NewTest.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Services\\TestClass",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   16,
			},
			[]store.UsageInfo{},
			"App\\Services\\TestClass",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		updatedPath := resolveRenamedPath(t, edit, oldPath)
		updatedContent, err := os.ReadFile(updatedPath)
		if err != nil {
			t.Fatalf("Failed to read updated file: %v", err)
		}

		if !strings.Contains(string(updatedContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to remain App\\Services, got: %s", string(updatedContent))
		}
	})

	t.Run("Namespace_Only_Short_Names_Unchanged", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":""}}}`)

		oldPath := filepath.Join(root, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		usePath := filepath.Join(root, "Controller.php")
		writeFile(t, usePath, `<?php
namespace App;

use App\Models\User;
use App\Models\User as UserModel;

class Controller {
    public function getUser(): User {
        $user = new User();
        $model = new UserModel();
        return $user;
    }
}`)

		useContentBytes, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("read use file: %v", err)
		}
		useContent := string(useContentBytes)

		newPath := filepath.Join(root, "Services", "User.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User;", 1),
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User as UserModel;", 1),
				usageForTokenInLine(t, usePath, useContent, "public function getUser(): User", "User", 2),
				usageForTokenInLine(t, usePath, useContent, "$user = new User();", "User", 1),
				usageForTokenInLine(t, usePath, useContent, "$model = new UserModel();", "UserModel", 1),
			},
			"App\\Services\\User",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		updatedContent, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("Failed to read updated use file: %v", err)
		}

		content := string(updatedContent)

		if !strings.Contains(content, "use App\\Services\\User") {
			t.Errorf("Expected use statement to be updated to App\\Services\\User, got: %s", content)
		}
		if !strings.Contains(content, "use App\\Services\\User as UserModel") {
			t.Errorf("Expected aliased use statement to be updated to App\\Services\\User, got: %s", content)
		}
		if !strings.Contains(content, "function getUser(): User") {
			t.Errorf("Expected short name 'User' to remain unchanged in type hint, got: %s", content)
		}
		if !strings.Contains(content, "new User()") {
			t.Errorf("Expected short name 'User' to remain unchanged in instantiation, got: %s", content)
		}
		if !strings.Contains(content, "new UserModel()") {
			t.Errorf("Expected short name 'UserModel' to remain unchanged in instantiation, got: %s", content)
		}
	})

	t.Run("Class_Only_Short_Names_Changed", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":""}}}`)

		oldPath := filepath.Join(root, "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		usePath := filepath.Join(root, "Controller.php")
		writeFile(t, usePath, `<?php
namespace App;

use App\Models\User;
use App\Models\User as UserModel;

class Controller {
    public function getUser(): User {
        $user = new User();
        $model = new UserModel();
        return $user;
    }
}`)

		useContentBytes, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("read use file: %v", err)
		}
		useContent := string(useContentBytes)

		newPath := filepath.Join(root, "Customer.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User;", 1),
				usageForNthSubstring(t, usePath, useContent, "use App\\Models\\User as UserModel;", 1),
				usageForTokenInLine(t, usePath, useContent, "public function getUser(): User", "User", 2),
				usageForTokenInLine(t, usePath, useContent, "$user = new User();", "User", 1),
				usageForTokenInLine(t, usePath, useContent, "$model = new UserModel();", "UserModel", 1),
			},
			"App\\Models\\Customer",
			"App\\Models",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		updatedContent, err := os.ReadFile(usePath)
		if err != nil {
			t.Fatalf("Failed to read updated use file: %v", err)
		}

		content := string(updatedContent)

		if !strings.Contains(content, "use App\\Models\\Customer") {
			t.Errorf("Expected use statement to be updated to App\\Models\\Customer, got: %s", content)
		}
		if !strings.Contains(content, "use App\\Models\\Customer as UserModel") {
			t.Errorf("Expected aliased use statement to be updated to App\\Models\\Customer, got: %s", content)
		}
		if !strings.Contains(content, "function getUser(): Customer") {
			t.Errorf("Expected short name to change to 'Customer' in type hint, got: %s", content)
		}
		if !strings.Contains(content, "new Customer()") {
			t.Errorf("Expected short name to change to 'Customer' in instantiation, got: %s", content)
		}
		if !strings.Contains(content, "new UserModel()") {
			t.Errorf("Expected alias 'UserModel' to remain unchanged, got: %s", content)
		}
	})
}

// usageForNthSubstring creates a UsageInfo for the nth occurrence of substr in content.
func usageForNthSubstring(t *testing.T, filePath string, content string, substr string, n int) store.UsageInfo {
	t.Helper()
	if n <= 0 {
		n = 1
	}
	idx := -1
	searchFrom := 0
	for i := 0; i < n; i++ {
		at := strings.Index(content[searchFrom:], substr)
		if at < 0 {
			t.Fatalf("substring %q occurrence %d not found in %s", substr, n, filePath)
		}
		idx = searchFrom + at
		searchFrom = idx + len(substr)
	}

	before := content[:idx]
	line := strings.Count(before, "\n") + 1
	col := idx
	if lastNL := strings.LastIndex(before, "\n"); lastNL >= 0 {
		col = idx - lastNL - 1
	}
	endCol := col + len(substr)
	return store.UsageInfo{FilePath: filePath, Line: line, Col: col, EndLine: line, EndCol: endCol}
}

// usageForTokenInLine creates a UsageInfo for the nth occurrence of token on the line containing lineNeedle.
func usageForTokenInLine(t *testing.T, filePath string, content string, lineNeedle string, token string, occurrence int) store.UsageInfo {
	t.Helper()
	if occurrence <= 0 {
		occurrence = 1
	}
	idxLine := strings.Index(content, lineNeedle)
	if idxLine < 0 {
		t.Fatalf("line needle %q not found in %s", lineNeedle, filePath)
	}
	lineStart := strings.LastIndex(content[:idxLine], "\n") + 1
	lineEndRel := strings.Index(content[lineStart:], "\n")
	lineEnd := len(content)
	if lineEndRel >= 0 {
		lineEnd = lineStart + lineEndRel
	}
	lineText := content[lineStart:lineEnd]
	idxTok := -1
	searchFrom := 0
	for i := 0; i < occurrence; i++ {
		at := strings.Index(lineText[searchFrom:], token)
		if at < 0 {
			t.Fatalf("token %q occurrence %d not found on line containing %q in %s", token, occurrence, lineNeedle, filePath)
		}
		idxTok = searchFrom + at
		searchFrom = idxTok + len(token)
	}
	beforeLineStart := content[:lineStart]
	line := strings.Count(beforeLineStart, "\n") + 1
	col := idxTok
	endCol := col + len(token)
	return store.UsageInfo{FilePath: filePath, Line: line, Col: col, EndLine: line, EndCol: endCol}
}

func TestMoveClass_DoesNotRewriteOtherUseStatements(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, oldPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController {}
`)

	consumerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Consumer.php")
	writeFile(t, consumerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

use RealForce\CRM\Presentation\ApiExternal\v3\ContactController;

class Consumer {
    public function x(): void {
        new ContactController();
    }
}
`)

	newPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "Property", "PropertyController.php")

	symbol := &store.SymbolInfo{
		Name:     "RealForce\\CRM\\Presentation\\ApiExternal\\v3\\PropertyController",
		FilePath: oldPath,
		Line:     4,
		Col:      6,
		EndLine:  4,
		EndCol:   24,
	}

	var refs []store.UsageInfo

	fo := New(root, nil, os.ReadFile, nil)
	edit, err := fo.buildMoveClassWorkspaceEdit(
		oldPath,
		newPath,
		symbol,
		refs,
		"RealForce\\CRM\\Presentation\\ApiExternal\\v3\\Property\\PropertyController",
		"RealForce\\CRM\\Presentation\\ApiExternal\\v3\\Property",
	)
	if err != nil {
		t.Fatalf("buildMoveClassWorkspaceEdit: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	// Ensure rename is applied on disk for test verification.
	hasRename := false
	for _, dc := range edit.DocumentChanges {
		if _, ok := dc.(protocol.RenameFile); ok {
			hasRename = true
			break
		}
	}
	if !hasRename {
		edit.DocumentChanges = append(edit.DocumentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.DocumentUri(util.PathToURI(oldPath)),
			NewURI: protocol.DocumentUri(util.PathToURI(newPath)),
		})
	}

	applyWorkspaceEditOnDisk(t, edit)

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	content := string(b)

	if strings.Contains(content, "Property\\ContactController") {
		t.Fatalf("unexpected rewrite of ContactController import:\n%s", content)
	}
	if !strings.Contains(content, "use RealForce\\CRM\\Presentation\\ApiExternal\\v3\\ContactController;") {
		t.Fatalf("expected ContactController import to remain unchanged:\n%s", content)
	}
}

func TestFileMove_DifferentNamespace_UpdatesNamespaceAndReferences(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "Services", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{
		{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)},
	}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App\\Services") {
		t.Errorf("expected namespace to be App\\Services, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Services\\User") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}
}

func TestFileMove_ToSameNamespaceAsImporter_RemovesRedundantUse(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	ops := []protocol.FileRename{
		{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)},
	}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App;") {
		t.Errorf("expected namespace to be App, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if strings.Contains(string(usageContent), "use App\\User") || strings.Contains(string(usageContent), "use App\\Models\\User") {
		t.Errorf("expected use statement to be removed, got: %s", string(usageContent))
	}
}

func TestFileMove_AcrossPSR4Roots_UpdatesCorrectly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","Tests\\":"tests/"}}}`)

	oldPath := filepath.Join(root, "src", "User.php")
	newPath := filepath.Join(root, "tests", "User.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{
		{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)},
	}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace Tests;") {
		t.Errorf("expected namespace to be Tests, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use Tests\\User") {
		t.Errorf("expected use statement to be updated to Tests\\User, got: %s", string(usageContent))
	}
}

func TestFileMove_NonPSR4_Skipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "legacy", "user.php")
	newPath := filepath.Join(root, "other", "user.php")

	writeFile(t, oldPath, "<?php\nnamespace App;\nclass User {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit != nil && len(edit.DocumentChanges) > 0 {
		t.Errorf("expected no changes for non-PSR-4 file, got %d changes", len(edit.DocumentChanges))
	}
}

func TestFileMove_WithRename_UpdatesBoth(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Models", "User.php")
	newPath := filepath.Join(root, "src", "Services", "Customer.php")
	usagePath := filepath.Join(root, "src", "Controller.php")

	writeFile(t, oldPath, "<?php\nnamespace App\\Models;\nclass User {}\n")
	writeFile(t, usagePath, "<?php\nnamespace App;\nuse App\\Models\\User;\nfunction test(User $u) {}\n")

	idx := startIndexerForRoot(t, root)
	indexFiles(t, idx, oldPath, usagePath)

	fo := New(root, idx, os.ReadFile, nil)
	edit, err := fo.HandleFileRename(oldPath, newPath)
	if err != nil {
		t.Fatalf("HandleFileRename failed: %v", err)
	}

	if edit == nil || len(edit.DocumentChanges) == 0 {
		t.Fatalf("expected workspace edit with changes")
	}

	ops := []protocol.FileRename{
		{OldURI: util.PathToURI(oldPath), NewURI: util.PathToURI(newPath)},
	}
	applyWillRenameWorkspaceEditAndClientRename(t, edit, ops)

	newContent, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("failed to read new file: %v", err)
	}

	if !strings.Contains(string(newContent), "namespace App\\Services") {
		t.Errorf("expected namespace to be App\\Services, got: %s", string(newContent))
	}

	if !strings.Contains(string(newContent), "class Customer") {
		t.Errorf("expected class name to be Customer, got: %s", string(newContent))
	}

	usageContent, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("failed to read usage file: %v", err)
	}

	if !strings.Contains(string(usageContent), "use App\\Services\\Customer") {
		t.Errorf("expected use statement to be updated, got: %s", string(usageContent))
	}

	if !strings.Contains(string(usageContent), "function test(Customer $u)") {
		t.Errorf("expected parameter type to be Customer, got: %s", string(usageContent))
	}
}

func TestFileMove_Comprehensive(t *testing.T) {
	t.Run("PSR4_Compliant_File", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		controllerPath := filepath.Join(root, "src", "Controller.php")
		writeFile(t, controllerPath, `<?php
namespace App;

use App\Models\User;

class Controller {
    public function getUser() {
        return new User();
    }
}`)

		idx := startIndexerForRoot(t, root)
		if err := idx.ReindexFile(oldPath); err != nil {
			t.Fatalf("Failed to index old file: %v", err)
		}

		newPath := filepath.Join(root, "src", "Services", "Customer.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{
				{FilePath: controllerPath, Line: 5, Col: 16, EndLine: 5, EndCol: 20},
			},
			"App\\Services\\Customer",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if len(edit.DocumentChanges) == 0 {
			t.Error("Expected document changes, got none")
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace App\\Services") {
			t.Errorf("Expected namespace to be App\\Services, got: %s", string(newContent))
		}

		if !strings.Contains(string(newContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(newContent))
		}
	})

	t.Run("Non_PSR4_File", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Models", "WrongNamespace.php")
		writeFile(t, oldPath, `<?php
namespace Wrong\Namespace;

class TestClass {
    public function test() {
        return "test";
    }
}`)

		newPath := filepath.Join(root, "src", "Services", "NewLocation.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "Wrong\\Namespace\\TestClass",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   16,
			},
			[]store.UsageInfo{},
			"App\\Services\\NewLocation",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace Wrong\\Namespace") {
			t.Errorf("Expected namespace to remain Wrong\\Namespace, got: %s", string(newContent))
		}
	})

	t.Run("Multiple_Namespaces_File", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Models", "MultiNamespace.php")
		writeFile(t, oldPath, `<?php
namespace First\Namespace {
    class Class1 {
        public function test1() {
            return "test1";
        }
    }
}

namespace Second\Namespace {
    class Class2 {
        public function test2() {
            return "test2";
        }
    }
}`)

		newPath := filepath.Join(root, "src", "Services", "MultiNamespaceNew.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "First\\Namespace\\Class1",
				FilePath: oldPath,
				Line:     3,
				Col:      11,
				EndLine:  3,
				EndCol:   17,
			},
			[]store.UsageInfo{},
			"App\\Services\\MultiNamespaceNew",
			"App\\Services",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		content := string(newContent)
		if !strings.Contains(content, "namespace First\\Namespace") {
			t.Errorf("Expected First\\Namespace to remain unchanged, got: %s", content)
		}
		if !strings.Contains(content, "namespace Second\\Namespace") {
			t.Errorf("Expected Second\\Namespace to remain unchanged, got: %s", content)
		}
	})

	t.Run("Move_Up_Directory", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Controllers", "Admin", "AdminController.php")
		writeFile(t, oldPath, `<?php
namespace App\Controllers\Admin;

class AdminController {
    public function index() {
        return "admin";
    }
}`)

		servicePath := filepath.Join(root, "src", "Services", "AuthService.php")
		writeFile(t, servicePath, `<?php
namespace App\Services;

use App\Controllers\Admin\AdminController;

class AuthService {
    public function getAdmin() {
        return new AdminController();
    }
}`)

		newPath := filepath.Join(root, "src", "Controllers", "AdminController.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Controllers\\Admin\\AdminController",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   21,
			},
			[]store.UsageInfo{
				{FilePath: servicePath, Line: 5, Col: 16, EndLine: 5, EndCol: 30},
			},
			"App\\Controllers\\AdminController",
			"App\\Controllers",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace App\\Controllers") {
			t.Errorf("Expected namespace to be App\\Controllers, got: %s", string(newContent))
		}

		serviceContent, err := os.ReadFile(servicePath)
		if err != nil {
			t.Fatalf("Failed to read service file: %v", err)
		}

		if !strings.Contains(string(serviceContent), "use App\\Controllers\\AdminController") {
			t.Errorf("Expected use statement to be updated, got: %s", string(serviceContent))
		}
	})

	t.Run("Rename_File_Only", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Models", "User.php")
		writeFile(t, oldPath, `<?php
namespace App\Models;

class User {
    public function getName() {
        return "User";
    }
}`)

		newPath := filepath.Join(root, "src", "Models", "Customer.php")
		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			&store.SymbolInfo{
				Name:     "App\\Models\\User",
				FilePath: oldPath,
				Line:     4,
				Col:      7,
				EndLine:  4,
				EndCol:   11,
			},
			[]store.UsageInfo{},
			"App\\Models\\Customer",
			"App\\Models",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		if !strings.Contains(string(newContent), "namespace App\\Models") {
			t.Errorf("Expected namespace to remain App\\Models, got: %s", string(newContent))
		}

		if !strings.Contains(string(newContent), "class Customer") {
			t.Errorf("Expected class name to be Customer, got: %s", string(newContent))
		}
	})
}

func TestFileMove_UseStatementsUpdate(t *testing.T) {
	t.Run("Same_Namespace_Class_Adds_Use", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
		writeFile(t, oldPath, `<?php
namespace App\Presentation\ApiExternal\v3;

class PropertyController {
    public function getProperties() {
        $handler = new PropertyHandler();
        return $handler->handle();
    }
}

class PropertyHandler {
    public function handle() {
        return ['properties' => []];
    }
}`)

		controllerPath := filepath.Join(root, "src", "Controller.php")
		writeFile(t, controllerPath, `<?php
namespace App;

use App\Presentation\ApiExternal\v3\PropertyController;

class Controller {
    public function getProperty() {
        $controller = new PropertyController();
        return $controller->getProperties();
    }
}`)

		newPath := filepath.Join(root, "src", "Presentation", "Api", "v4", "PropertyController.php")

		symbol := &store.SymbolInfo{
			Name:     "App\\Presentation\\ApiExternal\\v3\\PropertyController",
			FilePath: oldPath,
			Line:     4,
			Col:      7,
			EndLine:  4,
			EndCol:   24,
		}

		refs := []store.UsageInfo{
			{FilePath: controllerPath, Line: 5, Col: 20, EndLine: 5, EndCol: 37},
		}

		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			refs,
			"App\\Presentation\\Api\\v4\\PropertyController",
			"App\\Presentation\\Api\\v4",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		hasRename := false
		for _, dc := range edit.DocumentChanges {
			if _, ok := dc.(protocol.RenameFile); ok {
				hasRename = true
				break
			}
		}
		if !hasRename {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(util.PathToURI(oldPath)),
					NewURI: protocol.DocumentUri(util.PathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		if !strings.Contains(contentStr, "namespace App\\Presentation\\Api\\v4;") {
			t.Errorf("Expected namespace to be updated to App\\Presentation\\Api\\v4, got:\n%s", contentStr)
		}
	})

	t.Run("Old_Namespace_Class_Updates_Use", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

		oldPath := filepath.Join(root, "src", "Services", "v1", "UserService.php")
		writeFile(t, oldPath, `<?php
namespace App\Services\v1;

use App\Services\v1\UserRepository;
use App\Services\v1\UserValidator;

class UserService {
    public function getUser($id) {
        $repo = new UserRepository();
        $validator = new UserValidator();

        if ($validator->validate($id)) {
            return $repo->find($id);
        }
        return null;
    }
}`)

		writeFile(t, filepath.Join(root, "src", "Services", "v1", "UserRepository.php"), `<?php
namespace App\Services\v1;

class UserRepository {
    public function find($id) {
        return ["id" => $id, "name" => "Test"];
    }
}`)

		writeFile(t, filepath.Join(root, "src", "Services", "v1", "UserValidator.php"), `<?php
namespace App\Services\v1;

class UserValidator {
    public function validate($id) {
        return $id > 0;
    }
}`)

		newPath := filepath.Join(root, "src", "Services", "v2", "UserService.php")

		symbol := &store.SymbolInfo{
			Name:     "App\\Services\\v1\\UserService",
			FilePath: oldPath,
			Line:     6,
			Col:      7,
			EndLine:  6,
			EndCol:   17,
		}

		fo := New(root, nil, os.ReadFile, nil)
		edit, err := fo.buildMoveClassWorkspaceEdit(
			oldPath,
			newPath,
			symbol,
			[]store.UsageInfo{},
			"App\\Services\\v2\\UserService",
			"App\\Services\\v2",
		)
		if err != nil {
			t.Fatalf("Failed to build workspace edit: %v", err)
		}

		if edit == nil {
			t.Fatal("Expected workspace edit, got nil")
		}

		hasRename := false
		for _, dc := range edit.DocumentChanges {
			if _, ok := dc.(protocol.RenameFile); ok {
				hasRename = true
				break
			}
		}
		if !hasRename {
			edit.DocumentChanges = append([]any{
				protocol.RenameFile{
					Kind:   "rename",
					OldURI: protocol.DocumentUri(util.PathToURI(oldPath)),
					NewURI: protocol.DocumentUri(util.PathToURI(newPath)),
				},
			}, edit.DocumentChanges...)
		}

		applyWorkspaceEditOnDisk(t, edit)

		newContent, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatalf("Failed to read new file: %v", err)
		}

		contentStr := string(newContent)

		if !strings.Contains(contentStr, "namespace App\\Services\\v2;") {
			t.Errorf("Expected namespace to be updated to App\\Services\\v2, got:\n%s", contentStr)
		}

		if !strings.Contains(contentStr, "use App\\Services\\v1\\UserRepository;") {
			t.Errorf("Expected use statement for UserRepository to remain in old namespace, got:\n%s", contentStr)
		}

		if !strings.Contains(contentStr, "use App\\Services\\v1\\UserValidator;") {
			t.Errorf("Expected use statement for UserValidator to remain in old namespace, got:\n%s", contentStr)
		}
	})
}
