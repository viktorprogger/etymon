package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// R7: server rename and diagnostics must ignore PHPDoc-looking text inside
// PHP strings/heredocs while continuing to process real PHPDoc blocks.

func TestR7ServerRenameIgnoresPhpDocLookingStrings(t *testing.T) {
	ts := NewTestServer(t)
	classPath := filepath.Join(ts.tmpDir, "Foo.php")
	consumerPath := filepath.Join(ts.tmpDir, "Consumer.php")

	classSrc := `<?php
namespace App;
class Foo {}
`
	consumerSrc := `<?php
namespace App;
$fakeSingle = '/** @param Foo $value */';
$fakeDouble = "/** @return Foo */";
$fakeHeredoc = <<<TXT
/** @return Foo */
TXT;
/**
 * @param Foo $value
 * @return Foo
 */
function consume(Foo $value): Foo {
    return $value;
}
`
	writeFile(t, classPath, classSrc)
	writeFile(t, consumerPath, consumerSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, classPath, consumerPath)

	pos := positionOf(t, classSrc, "class Foo {}", 1)
	pos.Character += uint32(len("class ")) //nolint:gosec // ASCII fixture
	edit, err := ts.HandleRename(nil, &protocol.RenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(classPath)},
			Position:     pos,
		},
		NewName: "Bar",
	})
	if err != nil {
		t.Fatalf("HandleRename failed: %v", err)
	}
	if edit == nil {
		t.Fatal("HandleRename returned nil edit")
	}
	byFile := collectRenameEdits(t, edit)
	if got := len(byFile[consumerPath]); got == 0 {
		t.Fatalf("rename produced no edits for consumer with real PHPDoc block")
	}
	applyWorkspaceEditOnDisk(t, edit)

	wantClass := `<?php
namespace App;
class Bar {}
`
	wantConsumer := `<?php
namespace App;
$fakeSingle = '/** @param Foo $value */';
$fakeDouble = "/** @return Foo */";
$fakeHeredoc = <<<TXT
/** @return Foo */
TXT;
/**
 * @param Bar $value
 * @return Bar
 */
function consume(Bar $value): Bar {
    return $value;
}
`
	if got := readTestFile(t, filepath.Join(ts.tmpDir, "Bar.php")); got != wantClass {
		t.Errorf("renamed class file = %q, want %q", got, wantClass)
	}
	if got := readTestFile(t, consumerPath); got != wantConsumer {
		t.Errorf("consumer after rename =\n%s\nwant:\n%s", got, wantConsumer)
	}
}

func TestR7ServerDiagnosticsIgnorePhpDocLookingStrings(t *testing.T) {
	expr := r7ServerOverBudgetTypeExpr()
	content := "<?php\n" +
		"namespace App;\n" +
		"$fakeSingle = '/** @return " + expr + " */';\n" +
		"$fakeHeredoc = <<<TXT\n" +
		"/** @return " + expr + " */\n" +
		"TXT;\n" +
		"class RealDoc {\n" +
		"    /** @return " + expr + " */\n" +
		"    public function run() {}\n" +
		"}\n"

	diagnostics := typeComplexityDiagnostics([]byte(content))
	if len(diagnostics) != 1 {
		t.Fatalf("typeComplexityDiagnostics = %+v, want exactly one warning for the real PHPDoc block", diagnostics)
	}
	realStart := strings.LastIndex(content, expr)
	if realStart < 0 {
		t.Fatalf("fixture missing real over-budget type expression")
	}
	startLine, startChar := util.OffsetToLSP([]byte(content), realStart)
	endLine, endChar := util.OffsetToLSP([]byte(content), realStart+len(expr))
	d := diagnostics[0]
	if d.Range.Start.Line != uint32(startLine) || d.Range.Start.Character != uint32(startChar) ||
		d.Range.End.Line != uint32(endLine) || d.Range.End.Character != uint32(endChar) {
		t.Errorf("diagnostic range = %d:%d-%d:%d, want %d:%d-%d:%d",
			d.Range.Start.Line, d.Range.Start.Character, d.Range.End.Line, d.Range.End.Character,
			startLine, startChar, endLine, endChar)
	}
	if d.Severity == nil || *d.Severity != protocol.DiagnosticSeverityWarning {
		t.Errorf("diagnostic severity = %v, want Warning", d.Severity)
	}
}

func r7ServerOverBudgetTypeExpr() string {
	const dims = 18
	parts := make([]string, dims)
	for i := range parts {
		parts[i] = fmt.Sprintf("(A%d|B%d)", i, i)
	}
	return strings.Join(parts, "&")
}
