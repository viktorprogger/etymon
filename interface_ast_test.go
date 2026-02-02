package main

import (
	"context"
	"testing"

	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
)

func TestAnalyzeAST_Interface(t *testing.T) {
	src := []byte(`<?php
namespace App\Contracts;

interface UserInterface {
    public function save(): User;
    public function findUser(User $user): User;
}`)

	doc, err := analysis.Parse(context.Background(), src, "interface.php")
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	defer doc.Tree.Close()
	
	t.Logf("Interface AST: %s", doc.Tree.RootNode().ToSexp())
}
