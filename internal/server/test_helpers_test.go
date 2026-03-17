package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-etymon/internal/config"
	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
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

func newTestServerForRoot(t *testing.T, root string) *TestServer {
	t.Helper()
	logger.Init()
	dbPath := filepath.Join(root, "test.db")
	cfg, err := config.New(root, map[string]any{"dbPath": dbPath})
	if err != nil {
		t.Fatalf("failed to create config: %v", err)
	}
	srv := New(cfg)
	srv.SetContext(nil)
	return &TestServer{Server: srv, t: t, tmpDir: root}
}

func startServerIndexer(t *testing.T, ts *TestServer) *indexer.Indexer {
	t.Helper()
	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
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

	// Apply file renames first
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

	// Then apply text edits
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

	// Then apply deletes (e.g., empty directories)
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

func applyWillRenameWorkspaceEditAndClientRename(t *testing.T, wsEdit *protocol.WorkspaceEdit, params *protocol.RenameFilesParams) {
	t.Helper()

	type rename struct {
		old string
		new string
	}
	var renameOldToNew []rename
	if params != nil {
		for _, fr := range params.Files {
			oldPath, err := util.URIToPath(fr.OldURI)
			if err != nil {
				t.Fatalf("old uriToPath: %v", err)
			}
			newPath, err := util.URIToPath(fr.NewURI)
			if err != nil {
				t.Fatalf("new uriToPath: %v", err)
			}
			renameOldToNew = append(renameOldToNew, rename{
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
			p, err := util.URIToPath(v.TextDocument.URI)
			if err != nil {
				t.Fatalf("uriToPath: %v", err)
			}
			p = filepath.Clean(p)
			if _, err := os.Stat(p); err != nil {
				if os.IsNotExist(err) {
					for _, m := range renameOldToNew {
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
		if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			t.Fatalf("rename: %v", err)
		}
	}
}

func applyTextEditsToFile(t *testing.T, filePath string, edits []protocol.TextEdit) {
	t.Helper()

	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read file %s: %v", filePath, err)
	}

	type editOff struct {
		start int
		end   int
		text  string
	}

	offs := make([]editOff, 0, len(edits))
	for _, e := range edits {
		start := util.PointToOffset(content, int(e.Range.Start.Line), int(e.Range.Start.Character))
		end := util.PointToOffset(content, int(e.Range.End.Line), int(e.Range.End.Character))
		if start < 0 || end < 0 || start > end {
			t.Fatalf("invalid edit range for %s: %+v", filePath, e.Range)
		}
		offs = append(offs, editOff{start: start, end: end, text: e.NewText})
	}

	// Sort in reverse order so we can apply from end to beginning
	for i := 0; i < len(offs)-1; i++ {
		for j := i + 1; j < len(offs); j++ {
			if offs[j].start > offs[i].start {
				offs[i], offs[j] = offs[j], offs[i]
			}
		}
	}

	for _, o := range offs {
		content = append(content[:o.start], append([]byte(o.text), content[o.end:]...)...)
	}

	if err := os.WriteFile(filePath, content, 0o644); err != nil {
		t.Fatalf("write file %s: %v", filePath, err)
	}
}

func renameNamespaceAndApply(t *testing.T, ts *TestServer, filePath string, line, ch float64, newNS string) *protocol.WorkspaceEdit {
	t.Helper()
	params := &protocol.ExecuteCommandParams{
		Command:   RenameNamespaceCommand,
		Arguments: []any{"file://" + filePath, line, ch, newNS},
	}
	resAny, err := ts.executeRenameNamespace(nil, params)
	if err != nil {
		t.Fatalf("executeRenameNamespace: %v", err)
	}
	res, _ := resAny.(map[string]any)
	if res == nil {
		t.Fatalf("expected result")
	}
	wsEdit, _ := res["workspaceEdit"].(*protocol.WorkspaceEdit)
	if wsEdit == nil {
		t.Fatalf("expected workspaceEdit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)
	return wsEdit
}

func moveClassAndApply(t *testing.T, ts *TestServer, filePath string, line, ch float64, newNS string) (string, *protocol.WorkspaceEdit) {
	t.Helper()
	params := &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{"file://" + filePath, line, ch, newNS},
	}
	resAny, err := ts.executeMoveClass(nil, params)
	if err != nil {
		t.Fatalf("executeMoveClass: %v", err)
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
