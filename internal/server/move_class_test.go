package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

func TestMoveClass_Negative_MultipleNamespaceBlocks_NotSupported(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\nnamespace App\\Other;\nclass Bar {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	params := &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{util.PathToURI(fooPath), float64(2), float64(6), "App2"},
	}
	_, err := ts.executeMoveClass(nil, params)
	if err == nil {
		t.Fatalf("expected error for multiple namespace blocks")
	}
}

func TestMoveClass_Positive_UseAndTypehintSameTime_UseUpdated_TypehintUnchanged(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction f(Foo $a): Foo { return new Foo(); }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\{Foo};\nfunction f(\\App\\Foo $a) { return new Foo(); }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src2", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App2;\nuse App\\Foo;\nclass Bar { public function x(Foo $a): Foo { return new Foo(); } }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nclass Consumer { public function x(Foo $a): Foo { return new Foo(); } }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	languagePath := filepath.Join(root, "src", "Language.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")
	writeFile(t, languagePath, "<?php\nnamespace App;\nenum Language: string { case EN = 'en'; }\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nfinal class Consumer { public function x(mixed $a): bool { return $a instanceof Language; } }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, languagePath, consumerPath)

	_, _ = moveClassAndApply(t, ts, languagePath, float64(1), float64(5), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse App\\Foo as X;\nfunction f(X $a): X { return new X(); }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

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
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	barPath := filepath.Join(root, "src", "Bar.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, barPath, "<?php\nnamespace App;\nuse \\App\\Foo;\nfunction f(Foo $a): Foo { return new Foo(); }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, barPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	bar, _ := os.ReadFile(barPath)
	barStr := string(bar)
	if !strings.Contains(barStr, "App2\\Foo") {
		t.Fatalf("expected updated use with App2\\Foo, got: %q", barStr)
	}
}

func TestMoveClass_Positive_AutoloadDevOnly_AllowsMove(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload-dev":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	newPath, _ := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")
	if !strings.Contains(newPath, string(filepath.Separator)+"src2"+string(filepath.Separator)) {
		t.Fatalf("expected new path to be in src2, got: %q", newPath)
	}
}

func TestMoveClass_Positive_PSR4ArrayDirs_UsesFirstDir(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":["srcA/","srcB/"]}}}`)

	fooPath := filepath.Join(root, "srcA", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	newPath, _ := moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App")
	if filepath.Clean(newPath) != filepath.Clean(fooPath) {
		t.Fatalf("expected same path when moving within same namespace, got: %q", newPath)
	}
}

func TestMoveClass_Positive_MovesFileAndUpdatesNamespace(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	oldPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, oldPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, oldPath)

	newPath, _ := moveClassAndApply(t, ts, oldPath, float64(2), float64(6), "App\\Moved")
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
	ts := newTestServerForRoot(t, root)

	composer := `{"autoload":{"psr-4":{"App\\":"src/"}}}`
	writeFile(t, filepath.Join(root, "composer.json"), composer)

	wrongPath := filepath.Join(root, "other", "Foo.php")
	php := "<?php\nnamespace App;\nclass Foo {}\n"
	writeFile(t, wrongPath, php)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, wrongPath)

	params := &protocol.ExecuteCommandParams{
		Command:   GetMoveClassInfoCommand,
		Arguments: []any{util.PathToURI(wrongPath), float64(2), float64(6)},
	}

	resAny, err := ts.executeGetMoveClassInfo(nil, params)
	if err != nil {
		t.Fatalf("executeGetMoveClassInfo: %v", err)
	}
	if resAny != nil {
		t.Fatalf("expected nil result")
	}
}

func TestMoveClass_Positive_EmptyNamespace_ShouldPromptForInput(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	controllerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, controllerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController
{
    public function index()
    {
        // method implementation
    }
}`)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, controllerPath)

	params := &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{util.PathToURI(controllerPath), float64(4), float64(33), ""},
	}

	result, err := ts.executeMoveClass(nil, params)

	if err == nil {
		t.Fatalf("Expected error for empty namespace, got nil")
	}

	expectedError := "move class requires a target namespace. Please provide a namespace for class PropertyController"
	if err.Error() != expectedError {
		t.Fatalf("Expected error %q, got %q", expectedError, err.Error())
	}

	if result != nil {
		t.Fatalf("Expected nil result for empty namespace, got: %v", result)
	}
}

func TestMoveClass_Positive_EmptyNamespace_CannotMoveWithoutInput(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	controllerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, controllerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController
{
    public function index()
    {
        // method implementation
    }
}`)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, controllerPath)

	params := &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{util.PathToURI(controllerPath), float64(4), float64(33), ""},
	}

	result, err := ts.executeMoveClass(nil, params)

	if err == nil {
		t.Fatalf("Expected error for empty namespace, got nil")
	}

	if result != nil {
		t.Fatalf("Expected nil result for empty namespace error, got: %v", result)
	}
}

func TestMoveClass_CodeAction_ShouldIncludeCurrentNamespace(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"RealForce\\CRM\\":"src/"}}}`)

	controllerPath := filepath.Join(root, "src", "Presentation", "ApiExternal", "v3", "PropertyController.php")
	writeFile(t, controllerPath, `<?php

namespace RealForce\CRM\Presentation\ApiExternal\v3;

class PropertyController
{
    public function index()
    {
        // method implementation
    }
}`)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, controllerPath)

	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{
			URI: util.PathToURI(controllerPath),
		},
		Range: protocol.Range{
			Start: protocol.Position{Line: 4, Character: 33},
			End:   protocol.Position{Line: 4, Character: 33},
		},
		Context: protocol.CodeActionContext{
			Only: []protocol.CodeActionKind{"refactor.move"},
		},
	}

	ctx := &glsp.Context{}
	actionsAny, err := ts.HandleCodeAction(ctx, params)
	if err != nil {
		t.Fatalf("HandleCodeAction failed: %v", err)
	}

	actions, ok := actionsAny.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("Expected []protocol.CodeAction, got: %T", actionsAny)
	}

	if len(actions) == 0 {
		t.Fatalf("Expected at least one code action, got none")
	}

	var moveAction protocol.CodeAction
	found := false
	for _, action := range actions {
		if action.Title == "Move Class" {
			moveAction = action
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("Expected Move Class action, got none")
	}

	resolved, err := ts.HandleResolveCodeAction(ctx, &moveAction)
	if err != nil {
		t.Fatalf("HandleResolveCodeAction failed: %v", err)
	}

	if resolved == nil {
		t.Fatalf("Expected CodeAction, got nil")
	}

	if resolved.Command == nil {
		t.Fatalf("Expected command in resolved action")
	}

	if resolved.Command.Command != "php-etymon.moveClass" {
		t.Fatalf("Expected command 'php-etymon.moveClass', got %q", resolved.Command.Command)
	}
}

func TestMoveClass_CodeAction_ShouldExtractCurrentNamespaceFromSymbol(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo", "Bar", "TestClass.php")
	writeFile(t, fooPath, `<?php

namespace App\Foo\Bar;

class TestClass
{
    public function method()
    {
        // method implementation
    }
}`)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	params := &protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{
			URI: util.PathToURI(fooPath),
		},
		Range: protocol.Range{
			Start: protocol.Position{Line: 4, Character: 6},
			End:   protocol.Position{Line: 4, Character: 6},
		},
		Context: protocol.CodeActionContext{
			Only: []protocol.CodeActionKind{"refactor.move"},
		},
	}

	ctx := &glsp.Context{}
	actionsAny, err := ts.HandleCodeAction(ctx, params)
	if err != nil {
		t.Fatalf("HandleCodeAction failed: %v", err)
	}

	actions, ok := actionsAny.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("Expected []protocol.CodeAction, got: %T", actionsAny)
	}

	var moveAction protocol.CodeAction
	found := false
	for _, action := range actions {
		if action.Title == "Move Class" {
			moveAction = action
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("Expected Move Class action, got none")
	}

	resolved, err := ts.HandleResolveCodeAction(ctx, &moveAction)
	if err != nil {
		t.Fatalf("HandleResolveCodeAction failed: %v", err)
	}

	if resolved == nil {
		t.Fatalf("Expected CodeAction, got nil")
	}

	if resolved.Command == nil {
		t.Fatalf("Expected command in resolved action")
	}
	if resolved.Command.Command != "php-etymon.moveClass" {
		t.Fatalf("Expected command 'php-etymon.moveClass', got %q", resolved.Command.Command)
	}
}

func TestMoveClass_Positive_PhpdocOnlyReference_UpdatesUseAndDoc(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected updated use import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc to keep short name Foo, got: %q", got)
	}
}

func TestMoveClass_Positive_ShortReferenceOnlyUseUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\nfunction f(): string { return Foo::class; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	want := "<?php\nnamespace App;\nuse App2\\Foo;\nfunction f(): string { return Foo::class; }\n"
	if got != want {
		t.Fatalf("unexpected consumer content.\nwant:\n%q\ngot:\n%q", want, got)
	}
}

func TestMoveClass_Positive_PhpdocAdditionalTags_TriggerUseInsertion(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @return Foo */\n"+
		"/** @throws Foo */\n"+
		"/** @property Foo $p */\n"+
		"function f(): void {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for phpdoc-only references, got: %q", got)
	}
	for _, want := range []string{"@return Foo", "@throws Foo", "@property Foo"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q preserved, got: %q", want, got)
		}
	}
}

func TestMoveClass_Positive_PhpdocGenericsAndTemplate_TriggerUseInsertion(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	ifacePath := filepath.Join(root, "src", "FooInterface.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo implements FooInterface {}\n")
	writeFile(t, ifacePath, "<?php\nnamespace App;\ninterface FooInterface {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @param array<int, Foo> $a */\n"+
		"/** @param class-string<Foo> $b */\n"+
		"/** @template T of FooInterface */\n"+
		"/** @param T $c */\n"+
		"function f($a, $b, $c): void {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, ifacePath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for phpdoc generic Foo refs, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocInlineSee_TriggersUseInsertion(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** {@see Foo} */\nfunction f(): void {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for inline see, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocInlineUses_TriggersUseInsertion(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** {@uses Foo} */\nfunction f(): void {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected import added for inline uses, got: %q", got)
	}
}

func TestMoveClass_Positive_MixedCodeAndPhpdocShort_ImportIsNotDuplicated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+
		"/** @param Foo $a */\n"+
		"function f(Foo $a): Foo { return $a; }\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if strings.Count(got, "use App2\\Foo;") != 1 {
		t.Fatalf("expected exactly 1 import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc short name preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_GroupUse_BaseBeforeBraces_IsUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App\\Foo;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo\\{Foo};\nfunction f(Foo $a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\{Foo};") {
		t.Fatalf("expected updated group-use base, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocOnlyReference_DoesNotDuplicateUse(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App2\\Foo;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if strings.Count(got, "use App2\\Foo;") != 1 {
		t.Fatalf("expected no duplicate import, got: %q", got)
	}
}

func TestMoveClass_Positive_ShortNameConflict_AddsAutoAlias(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/","Other\\":"other/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	otherFooPath := filepath.Join(root, "other", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, otherFooPath, "<?php\nnamespace Other;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse Other\\Foo;\n/** @param \\App\\Foo $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, otherFooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo as FooAlias;") {
		t.Fatalf("expected auto-alias import, got: %q", got)
	}
	if !strings.Contains(got, "@param FooAlias") {
		t.Fatalf("expected phpdoc updated to alias type, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocOnlyReference_AddsMissingUse(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** @param Foo $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected new import added for phpdoc reference, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo") {
		t.Fatalf("expected phpdoc to keep short name Foo, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocFullyQualified_Updated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\n/** @var \\App\\Foo $a */\n$a = null;\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "@var \\App2\\Foo") {
		t.Fatalf("expected phpdoc fully-qualified reference updated, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocUnionAndArray_Updated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	otherPath := filepath.Join(root, "src", "Other.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, otherPath, "<?php\nnamespace App;\nclass Other {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\nuse App\\Other;\n/** @param Foo|Other[] $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, otherPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo;") {
		t.Fatalf("expected updated import, got: %q", got)
	}
	if !strings.Contains(got, "@param Foo|Other[]") {
		t.Fatalf("expected union/array doc type preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocReference_PreservesExplicitAlias(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo as X;\n/** @param X $a */\nfunction f($a) {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "use App2\\Foo as X;") {
		t.Fatalf("expected updated aliased import, got: %q", got)
	}
	if !strings.Contains(got, "@param X") {
		t.Fatalf("expected phpdoc alias reference preserved, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocKeepsUseNotRemovedAsUnused(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	writeFile(t, consumerPath, "<?php\nnamespace App;\nuse App\\Foo;\n/** @var Foo $a */\n$a = null;\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, "/** @var Foo") {
		t.Fatalf("expected phpdoc still present, got: %q", got)
	}
	if !strings.Contains(got, "use App\\Foo;") {
		t.Fatalf("expected import preserved on no-op move, got: %q", got)
	}
}

func TestMoveClass_Positive_PhpdocTagVariants_AreUpdated(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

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

	fooPath := filepath.Join(root, "src", "Foo.php")
	consumerPath := filepath.Join(root, "src", "Consumer.php")

	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")
	docLines := make([]string, 0, len(tags))
	for _, tag := range tags {
		docLines = append(docLines, "/** "+tag+" \\App\\Foo */")
	}
	writeFile(t, consumerPath, "<?php\nnamespace App;\n"+strings.Join(docLines, "\n")+"\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, consumerPath)

	_, _ = moveClassAndApply(t, ts, fooPath, float64(2), float64(6), "App2")

	b, err := os.ReadFile(consumerPath)
	if err != nil {
		t.Fatalf("read consumer: %v", err)
	}
	got := string(b)
	for _, tag := range tags {
		want := tag + " \\App2\\Foo"
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in updated file, got: %q", want, got)
		}
	}
}

func TestMoveClass_Negative_DestinationAlreadyExists_ReturnsError(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/","App2\\":"src2/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	// Pre-create the destination file so the move should fail.
	destPath := filepath.Join(root, "src2", "Foo.php")
	writeFile(t, destPath, "<?php\nnamespace App2;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath, destPath)

	params := &protocol.ExecuteCommandParams{
		Command:   MoveClassCommand,
		Arguments: []any{util.PathToURI(fooPath), float64(2), float64(6), "App2"},
	}
	_, err := ts.executeMoveClass(nil, params)
	if err == nil {
		t.Fatalf("expected error when destination file already exists")
	}
	if !strings.Contains(err.Error(), "destination file already exists") {
		t.Fatalf("expected 'destination file already exists' error, got: %v", err)
	}
}
