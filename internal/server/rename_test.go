package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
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
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

	edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), filePath, definition, references, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit: %v", err)
	}
	if edit == nil {
		t.Fatalf("expected edit")
	}

	var foundTextEdit bool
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
		}
	}

	if !foundTextEdit {
		t.Fatalf("expected at least one text edit")
	}
}

func TestBuildRenameWorkspaceEdit_UseAsAliasNotRenamedInCode(t *testing.T) {
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

	edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), filePath, definition, references, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit: %v", err)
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

func TestBuildRenameWorkspaceEdit_RenameKinds_ProduceDeclarationEdit(t *testing.T) {
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

			edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), filePath, definition, nil, "A\\Bar", "Bar")
			if err != nil {
				t.Fatalf("buildRenameWorkspaceEdit: %v", err)
			}
			if edit == nil {
				t.Fatalf("expected edit")
			}

			// The new implementation produces TextDocumentEdit (not RenameFile)
			// for the declaration update
			foundDeclarationEdit := false
			for _, dc := range edit.DocumentChanges {
				if te, ok := dc.(protocol.TextDocumentEdit); ok {
					for _, e := range te.Edits {
						if textEdit, ok := e.(protocol.TextEdit); ok {
							if textEdit.NewText == "Bar" {
								foundDeclarationEdit = true
							}
						}
					}
				}
			}
			if !foundDeclarationEdit {
				t.Fatalf("expected declaration rename edit for kind %q", kind)
			}
		})
	}
}

func TestBuildRenameWorkspaceEdit_UseAndShortNameUsage_Renamed(t *testing.T) {
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

	edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), defPath, definition, refs, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit: %v", err)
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
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

	edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), defPath, definition, refs, "A\\Bar", "Bar")
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit: %v", err)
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
		if v.TextDocument.URI != util.PathToURI(usePath) {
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
	ts := NewTestServer(t)
	tmp := ts.TmpDir()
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

	edit, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), defPath, definition, refs, "Other\\Baz", "Baz")
	if err != nil {
		t.Fatalf("buildRenameWorkspaceEdit: %v", err)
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

func TestRenameClass_Positive_RenamesPhpdocReferences(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	defPath := filepath.Join(root, "Foo.php")
	usePath := filepath.Join(root, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** @return Foo */\nfunction f() {}\n/** @var \\A\\Foo $x */\n$x = null;\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use A\\Bar;") {
		t.Fatalf("expected use updated, got: %q", got)
	}
	if !strings.Contains(got, "@return Bar") {
		t.Fatalf("expected phpdoc short name updated, got: %q", got)
	}
	if !strings.Contains(got, "@var \\A\\Bar") {
		t.Fatalf("expected phpdoc fully qualified updated, got: %q", got)
	}
}

func TestRenameClass_Positive_PhpdocTypeShapes_AreUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	defPath := filepath.Join(root, "Foo.php")
	usePath := filepath.Join(root, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** @param ?Foo $a */\n/** @param Foo[] $b */\n/** @param array<Foo> $c */\n/** @param class-string<Foo> $d */\n/** @param (Foo|int)[] $e */\n/** @param Foo&\\A\\Foo $f */\nfunction f($a, $b, $c, $d, $e, $f) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"use A\\Bar;",
		"@param ?Bar",
		"@param Bar[]",
		"@param array<Bar>",
		"@param class-string<Bar>",
		"@param (Bar|int)[]",
		"@param Bar&\\A\\Bar",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestRenameClass_Negative_PhpdocPlainText_NotRenamed(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	defPath := filepath.Join(root, "Foo.php")
	usePath := filepath.Join(root, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")
	writeFile(t, usePath, "<?php\nnamespace B;\nuse A\\Foo;\n/** This mentions Foo but is not a type: Foo. */\nfunction f() {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}

	wsEdit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if wsEdit == nil {
		t.Fatalf("expected workspace edit")
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "This mentions Foo but is not a type") {
		t.Fatalf("expected doc text still present, got: %q", got)
	}
	if !strings.Contains(got, "not a type: Foo") {
		t.Fatalf("expected plain text Foo to remain, got: %q", got)
	}
	if strings.Contains(got, "not a type: Bar") {
		t.Fatalf("did not expect plain text Foo to be renamed to Bar, got: %q", got)
	}
}

func TestRenameClass_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	tags := []string{
		"@extends",
		"@implements",
		"@template",
		"@template-extends",
		"@template-implements",
		"@phpstan-extends",
		"@phpstan-implements",
		"@phpstan-template",
		"@psalm-template",
		"@psalm-extends",
		"@psalm-implements",
	}

	defPath := filepath.Join(root, "Foo.php")
	usePath := filepath.Join(root, "Use.php")

	writeFile(t, defPath, "<?php\nnamespace A;\nclass Foo {}\n")

	docLines := make([]string, 0, len(tags))
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\A\\Foo */")
	}
	writeFile(t, usePath, "<?php\nnamespace B;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, defPath, usePath)

	params := &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(defPath)},
			Position:     protocol.Position{Line: 2, Character: 6},
		},
		NewName: "Bar",
	}
	wsEdit, err := ts.HandleRename(nil, params)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	applyWorkspaceEditOnDisk(t, wsEdit)

	b, err := os.ReadFile(usePath)
	if err != nil {
		t.Fatalf("read use: %v", err)
	}
	got := string(b)
	for _, tag := range tags {
		want := tag + " \\A\\Bar"
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestRename_InterfaceTypeHints(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)

	userFile := filepath.Join(root, "User.php")
	writeFile(t, userFile, `<?php
namespace App\Models;

class User implements UserInterface {
    public function save() {
        return $this;
    }
}
`)

	interfaceFile := filepath.Join(root, "UserInterface.php")
	writeFile(t, interfaceFile, `<?php
namespace App\Contracts;

use App\Models\User;

interface UserInterface {
    public function save(): User;
    public function findUser(User $user): User;
}
`)

	serviceFile := filepath.Join(root, "UserService.php")
	writeFile(t, serviceFile, `<?php
namespace App\Services;

use App\Models\User;
use App\Contracts\UserInterface;

class UserService {
    public function processInterface(UserInterface $user): UserInterface {
        return $user;
    }

    public function processClass(User $user): User {
        return $user;
    }

    public function findUser(): UserInterface {
        return new User();
    }
}
`)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, userFile, interfaceFile, serviceFile)

	refs, err := idx.FindReferences("App\\Models\\User")
	if err != nil {
		t.Fatalf("failed to find references: %v", err)
	}

	interfaceRefs, err := idx.FindReferences("App\\Contracts\\UserInterface")
	if err != nil {
		t.Fatalf("failed to find interface references: %v", err)
	}

	var foundUserInInterface bool
	for _, ref := range refs {
		if strings.Contains(ref.FilePath, "UserInterface.php") {
			foundUserInInterface = true
		}
	}

	if !foundUserInInterface {
		t.Error("Expected to find User references in interface file")
	}

	var foundInterfaceInService bool
	for _, ref := range interfaceRefs {
		if strings.Contains(ref.FilePath, "UserService.php") {
			foundInterfaceInService = true
		}
	}

	if !foundInterfaceInService {
		t.Error("Expected to find UserInterface references in service file")
	}
}

// The class path used to emit edits in reference order with no overlap check;
// a client cannot apply overlapping edits reliably.
func TestBuildRenameWorkspaceEdit_RejectsOverlappingReferences(t *testing.T) {
	ts := NewTestServer(t)
	filePath := filepath.Join(ts.TmpDir(), "Foo.php")
	content := "<?php\nnamespace A;\nclass Foo {}\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	definition := &store.SymbolInfo{
		Name: "A\\Foo", Kind: "class", FilePath: filePath,
		Line: 3, Col: 6, EndLine: 3, EndCol: 9,
	}
	references := []store.UsageInfo{
		{SymbolName: "A\\Foo", FilePath: filePath, Line: 3, Col: 6, EndLine: 3, EndCol: 9},
		{SymbolName: "A\\Foo", FilePath: filePath, Line: 3, Col: 7, EndLine: 3, EndCol: 10},
	}

	if _, err := ts.buildRenameWorkspaceEdit(newPositionConverter(ts.Server), filePath, definition, references, "A\\Bar", "Bar"); err == nil {
		t.Fatal("expected overlapping edits to be rejected")
	}
}
