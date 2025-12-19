package lsp

import (
	"testing"
)

func TestBuildCodeLens_NilIndexer(t *testing.T) {
	_, err := BuildCodeLens(nil, "/tmp/test.php", []byte("<?php ?>"))
	if err == nil {
		t.Fatalf("expected error when indexer is nil")
	}
}
