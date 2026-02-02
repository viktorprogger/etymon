package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/pkg/store"
)

func TestBuildRenamedSymbolNames(t *testing.T) {
	t.Run("short name keeps namespace", func(t *testing.T) {
		full, short, err := buildRenamedSymbolNames("App\\Models\\Foo", "Bar")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if full != "App\\Models\\Bar" {
			t.Fatalf("unexpected full: %q", full)
		}
		if short != "Bar" {
			t.Fatalf("unexpected short: %q", short)
		}
	})

	t.Run("full name overrides namespace", func(t *testing.T) {
		full, short, err := buildRenamedSymbolNames("App\\Models\\Foo", "Other\\Baz")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if full != "Other\\Baz" {
			t.Fatalf("unexpected full: %q", full)
		}
		if short != "Baz" {
			t.Fatalf("unexpected short: %q", short)
		}
	})

	t.Run("empty new name", func(t *testing.T) {
		_, _, err := buildRenamedSymbolNames("Foo", "   ")
		if err == nil {
			t.Fatalf("expected err")
		}
	})
}

func TestBuildRenameWorkspaceEdit_IncludesFileRenameAndQualifiedReplacement(t *testing.T) {
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "Foo.php")

	lines := []string{
		"<?php",
		"namespace A;",
		"class Foo {}",
		"$x = new Foo();",
		"$y = new \\A\\Foo();",
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	findCol := func(line string, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return idx
	}

	declLineIdx := 2
	declCol := findCol(lines[declLineIdx], "Foo")

	usage1LineIdx := 3
	usage1Col := findCol(lines[usage1LineIdx], "Foo")

	usage2LineIdx := 4
	usage2Col := findCol(lines[usage2LineIdx], "\\A\\Foo")

	definition := &store.SymbolInfo{
		Name:     "A\\Foo",
		Kind:     "class",
		FilePath: filePath,
		Line:     declLineIdx + 1,
		Col:      declCol,
		EndLine:  declLineIdx + 1,
		EndCol:   declCol + len("Foo"),
	}

	references := []store.UsageInfo{
		{
			SymbolName: "A\\Foo",
			FilePath:   filePath,
			Line:       usage1LineIdx + 1,
			Col:        usage1Col,
			EndLine:    usage1LineIdx + 1,
			EndCol:     usage1Col + len("Foo"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   filePath,
			Line:       usage2LineIdx + 1,
			Col:        usage2Col,
			EndLine:    usage2LineIdx + 1,
			EndCol:     usage2Col + len("\\A\\Foo"),
		},
	}

	edit, err := buildRenameWorkspaceEdit(filePath, definition, references, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	var (
		foundTextEdit bool
		foundRenameOp bool
	)
	for _, dc := range edit.DocumentChanges {
		switch v := dc.(type) {
		case protocol.TextDocumentEdit:
			for _, e := range v.Edits {
				te, ok := e.(protocol.TextEdit)
				if !ok {
					continue
				}
				if te.NewText == "Bar" || te.NewText == "A\\Bar" || te.NewText == "\\A\\Bar" {
					foundTextEdit = true
				}
			}
		case protocol.RenameFile:
			foundRenameOp = true
			if v.Kind != "rename" {
				t.Fatalf("unexpected rename kind: %q", v.Kind)
			}
			if !strings.HasSuffix(string(v.NewURI), "/Bar.php") {
				t.Fatalf("unexpected new uri: %q", v.NewURI)
			}
		}
	}

	if !foundTextEdit {
		t.Fatalf("expected at least one text edit")
	}
	if !foundRenameOp {
		t.Fatalf("expected rename file operation")
	}
}

func TestBuildRenameWorkspaceEdit_UseAsAliasNotRenamedInCode(t *testing.T) {
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "Foo.php")

	lines := []string{
		"<?php",
		"use A\\Foo as X;",
		"function f(X $a): X { return $a; }",
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	findCol := func(line string, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return idx
	}

	declLineIdx := 1
	declCol := findCol(lines[declLineIdx], "Foo")

	definition := &store.SymbolInfo{
		Name:     "A\\Foo",
		Kind:     "class",
		FilePath: filePath,
		Line:     declLineIdx + 1,
		Col:      declCol,
		EndLine:  declLineIdx + 1,
		EndCol:   declCol + len("Foo"),
	}

	usageLineIdx := 2
	usageCol := findCol(lines[usageLineIdx], "X")
	usage2Col := findCol(lines[usageLineIdx], ": X") + 2

	references := []store.UsageInfo{
		{
			SymbolName: "A\\Foo",
			FilePath:   filePath,
			Line:       usageLineIdx + 1,
			Col:        usageCol,
			EndLine:    usageLineIdx + 1,
			EndCol:     usageCol + len("X"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   filePath,
			Line:       usageLineIdx + 1,
			Col:        usage2Col,
			EndLine:    usageLineIdx + 1,
			EndCol:     usage2Col + len("X"),
		},
	}

	edit, err := buildRenameWorkspaceEdit(filePath, definition, references, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	var (
		seenUseUpdate bool
		seenXUpdate   bool
	)
	for _, dc := range edit.DocumentChanges {
		v, ok := dc.(protocol.TextDocumentEdit)
		if !ok {
			continue
		}
		for _, e := range v.Edits {
			te, ok := e.(protocol.TextEdit)
			if !ok {
				continue
			}
			if te.NewText == "Bar" {
				seenUseUpdate = true
			}
			if te.NewText == "X" || te.NewText == "A\\Bar" || te.NewText == "\\A\\Bar" {
				seenXUpdate = true
			}
		}
	}

	if !seenUseUpdate {
		t.Fatalf("expected use statement update")
	}
	if seenXUpdate {
		t.Fatalf("did not expect alias 'X' to be renamed in code")
	}
}
