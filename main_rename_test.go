package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/etymon/internal/store"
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

func TestBuildRenameWorkspaceEdit_RenameKinds_ProduceRenameFile(t *testing.T) {
	tmp := t.TempDir()
	filePath := filepath.Join(tmp, "Foo.php")

	content := strings.Join([]string{
		"<?php",
		"namespace A;",
		"class Foo {}",
	}, "\n") + "\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	kinds := []string{"class", "interface", "trait", "enum"}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			definition := &store.SymbolInfo{
				Name:     "A\\Foo",
				Kind:     kind,
				FilePath: filePath,
				Line:     3,
				Col:      strings.Index(content, "Foo"),
				EndLine:  3,
				EndCol:   strings.Index(content, "Foo") + len("Foo"),
			}

			edit, err := buildRenameWorkspaceEdit(filePath, definition, nil, "A\\Bar", "Bar")
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if edit == nil {
				t.Fatalf("expected edit")
			}

			foundRenameOp := false
			for _, dc := range edit.DocumentChanges {
				if _, ok := dc.(protocol.RenameFile); ok {
					foundRenameOp = true
					break
				}
			}
			if !foundRenameOp {
				t.Fatalf("expected rename file operation")
			}
		})
	}
}

func TestBuildRenameWorkspaceEdit_UseAndShortNameUsage_Renamed(t *testing.T) {
	tmp := t.TempDir()
	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	defContent := strings.Join([]string{
		"<?php",
		"namespace A;",
		"class Foo {}",
	}, "\n") + "\n"
	if err := os.WriteFile(defPath, []byte(defContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	useLines := []string{
		"<?php",
		"use A\\Foo;",
		"$x = new Foo();",
		"$y = new \\A\\Foo();",
	}
	useContent := strings.Join(useLines, "\n") + "\n"
	if err := os.WriteFile(usePath, []byte(useContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	findCol := func(line string, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return idx
	}

	definition := &store.SymbolInfo{
		Name:     "A\\Foo",
		Kind:     "class",
		FilePath: defPath,
		Line:     3,
		Col:      findCol("class Foo {}", "Foo"),
		EndLine:  3,
		EndCol:   findCol("class Foo {}", "Foo") + len("Foo"),
	}

	refs := []store.UsageInfo{
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       2,
			Col:        findCol(useLines[1], "A\\Foo"),
			EndLine:    2,
			EndCol:     findCol(useLines[1], "A\\Foo") + len("A\\Foo"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       3,
			Col:        findCol(useLines[2], "Foo"),
			EndLine:    3,
			EndCol:     findCol(useLines[2], "Foo") + len("Foo"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       4,
			Col:        findCol(useLines[3], "\\A\\Foo"),
			EndLine:    4,
			EndCol:     findCol(useLines[3], "\\A\\Foo") + len("\\A\\Foo"),
		},
	}

	edit, err := buildRenameWorkspaceEdit(defPath, definition, refs, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	var (
		seenUseFqn bool
		seenShort  bool
		seenAbsFqn bool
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
			switch te.NewText {
			case "A\\Bar":
				seenUseFqn = true
			case "Bar":
				seenShort = true
			case "\\A\\Bar":
				seenAbsFqn = true
			}
		}
	}
	if !seenUseFqn {
		t.Fatalf("expected use statement to be updated")
	}
	if !seenShort {
		t.Fatalf("expected short name usage to be updated")
	}
	if !seenAbsFqn {
		t.Fatalf("expected fully-qualified usage to be updated")
	}
}

func TestBuildRenameWorkspaceEdit_UseWithExplicitAlias_AliasNotRenamed(t *testing.T) {
	tmp := t.TempDir()
	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	defContent := strings.Join([]string{
		"<?php",
		"namespace A;",
		"class Foo {}",
	}, "\n") + "\n"
	if err := os.WriteFile(defPath, []byte(defContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	useLines := []string{
		"<?php",
		"use A\\Foo as X;",
		"$x = new X();",
	}
	useContent := strings.Join(useLines, "\n") + "\n"
	if err := os.WriteFile(usePath, []byte(useContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	findCol := func(line string, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return idx
	}

	definition := &store.SymbolInfo{
		Name:     "A\\Foo",
		Kind:     "class",
		FilePath: defPath,
		Line:     3,
		Col:      findCol("class Foo {}", "Foo"),
		EndLine:  3,
		EndCol:   findCol("class Foo {}", "Foo") + len("Foo"),
	}

	refs := []store.UsageInfo{
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       2,
			Col:        findCol(useLines[1], "A\\Foo"),
			EndLine:    2,
			EndCol:     findCol(useLines[1], "A\\Foo") + len("A\\Foo"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       3,
			Col:        findCol(useLines[2], "X"),
			EndLine:    3,
			EndCol:     findCol(useLines[2], "X") + len("X"),
		},
	}

	edit, err := buildRenameWorkspaceEdit(defPath, definition, refs, "A\\Bar", "Bar")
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
		if string(v.TextDocument.URI) != pathToURI(usePath) {
			continue
		}
		for _, e := range v.Edits {
			te, ok := e.(protocol.TextEdit)
			if !ok {
				continue
			}
			if te.NewText == "A\\Bar" {
				seenUseUpdate = true
			}
			if te.NewText == "Bar" {
				seenXUpdate = true
			}
		}
	}
	if !seenUseUpdate {
		t.Fatalf("expected use statement update")
	}
	if seenXUpdate {
		t.Fatalf("did not expect alias 'X' to be renamed")
	}
}

func TestBuildRenameWorkspaceEdit_FullyQualifiedNewName_Propagates(t *testing.T) {
	tmp := t.TempDir()
	defPath := filepath.Join(tmp, "Foo.php")
	usePath := filepath.Join(tmp, "Use.php")

	defContent := strings.Join([]string{
		"<?php",
		"namespace A;",
		"class Foo {}",
	}, "\n") + "\n"
	if err := os.WriteFile(defPath, []byte(defContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	useLines := []string{
		"<?php",
		"use A\\Foo;",
		"$x = new Foo();",
	}
	useContent := strings.Join(useLines, "\n") + "\n"
	if err := os.WriteFile(usePath, []byte(useContent), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	findCol := func(line string, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return idx
	}

	definition := &store.SymbolInfo{
		Name:     "A\\Foo",
		Kind:     "class",
		FilePath: defPath,
		Line:     3,
		Col:      findCol("class Foo {}", "Foo"),
		EndLine:  3,
		EndCol:   findCol("class Foo {}", "Foo") + len("Foo"),
	}

	refs := []store.UsageInfo{
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       2,
			Col:        findCol(useLines[1], "A\\Foo"),
			EndLine:    2,
			EndCol:     findCol(useLines[1], "A\\Foo") + len("A\\Foo"),
		},
		{
			SymbolName: "A\\Foo",
			FilePath:   usePath,
			Line:       3,
			Col:        findCol(useLines[2], "Foo"),
			EndLine:    3,
			EndCol:     findCol(useLines[2], "Foo") + len("Foo"),
		},
	}

	edit, err := buildRenameWorkspaceEdit(defPath, definition, refs, "Other\\Baz", "Baz")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	var (
		seenUseUpdate bool
		seenShort     bool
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
			if te.NewText == "Other\\Baz" {
				seenUseUpdate = true
			}
			if te.NewText == "Baz" {
				seenShort = true
			}
		}
	}
	if !seenUseUpdate {
		t.Fatalf("expected use statement to be updated to fully qualified new name")
	}
	if !seenShort {
		t.Fatalf("expected short name usage to be updated")
	}
}
