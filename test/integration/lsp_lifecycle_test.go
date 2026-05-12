//go:build integration

package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/server"
	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestLSPLifecycle_DefinitionAndReferences(t *testing.T) {
	ts := server.NewTestServer(t)
	idx := ts.InitIndexer()
	if err := idx.Start(); err != nil {
		t.Fatalf("failed to start indexer: %v", err)
	}
	defer idx.Stop()

	root := ts.TmpDir()
	defPath := filepath.Join(root, "A.php")
	refPath := filepath.Join(root, "use.php")

	defContent := []byte("<?php\nnamespace App;\nclass A {}\n")
	refContent := []byte("<?php\nnamespace App;\nfunction f(): void { $x = new A(); }\n")

	if err := os.WriteFile(defPath, defContent, 0o644); err != nil {
		t.Fatalf("write def: %v", err)
	}
	if err := os.WriteFile(refPath, refContent, 0o644); err != nil {
		t.Fatalf("write ref: %v", err)
	}

	if err := idx.ReindexFile(defPath); err != nil {
		t.Fatalf("reindex def: %v", err)
	}
	if err := idx.ReindexFile(refPath); err != nil {
		t.Fatalf("reindex ref: %v", err)
	}
	if err := idx.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	ctx := &glsp.Context{}

	// Definition at the class usage position.
	uri := protocol.DocumentUri(util.PathToURI(refPath))
	off := bytes.Index(refContent, []byte("new A"))
	if off < 0 {
		t.Fatalf("failed to locate class usage")
	}
	// position should be on the 'A'
	line, col := util.OffsetToPoint(refContent, off+4)
	pos := protocol.Position{Line: uint32(line), Character: uint32(col)}
	locAny, err := ts.HandleDefinition(ctx, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("definition error: %v", err)
	}
	loc, ok := locAny.(protocol.Location)
	if !ok {
		t.Fatalf("expected Location, got %T", locAny)
	}
	if string(loc.URI) != util.PathToURI(defPath) {
		t.Fatalf("unexpected definition URI: got %s want %s", loc.URI, util.PathToURI(defPath))
	}

	// References for same usage symbol.
	refs, err := ts.HandleReferences(ctx, &protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: true},
	})
	if err != nil {
		t.Fatalf("references error: %v", err)
	}
	if len(refs) == 0 {
		t.Fatalf("expected references")
	}
}
