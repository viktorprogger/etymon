package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// prepareRenamePropertyValuePosition locates marker in content and moves the
// cursor onto the trailing `value` identifier token, never onto `$` or `->`.
func prepareRenamePropertyValuePosition(t *testing.T, content, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain the target value identifier", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start > len(line) || !strings.HasPrefix(line[start:], "value") {
		t.Fatalf("position %+v does not target value identifier in line %q (marker %q)",
			pos, line, marker)
	}
	end := start + len("value")
	if end < len(line) {
		next := line[end]
		if next == '_' ||
			(next >= 'a' && next <= 'z') ||
			(next >= 'A' && next <= 'Z') ||
			(next >= '0' && next <= '9') {
			t.Fatalf("position %+v targets inside longer identifier in line %q (marker %q)",
				pos, line, marker)
		}
	}
	return pos
}

// prepareRenamePropertyRequireRange asserts HandlePrepareRename returns a
// prepare-rename map whose range is exactly the `value` token under the cursor
// in the requested document, with placeholder "value".
func prepareRenamePropertyRequireRange(
	t *testing.T,
	ts *TestServer,
	path string,
	pos protocol.Position,
) {
	t.Helper()
	result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename(%s) failed: %v", filepath.Base(path), err)
	}
	prepared, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("HandlePrepareRename(%s) = %#v, want a prepare-rename map", filepath.Base(path), result)
	}
	rng, ok := prepared["range"].(protocol.Range)
	if !ok {
		t.Fatalf("HandlePrepareRename(%s) range = %#v, want protocol.Range", filepath.Base(path), prepared["range"])
	}
	wantStart := pos
	wantEnd := protocol.Position{
		Line:      pos.Line,
		Character: pos.Character + uint32(len("value")), //nolint:gosec // ASCII test fixture positions
	}
	if rng.Start != wantStart || rng.End != wantEnd {
		t.Fatalf("HandlePrepareRename(%s) range = %d:%d-%d:%d, want current-document token range %d:%d-%d:%d",
			filepath.Base(path),
			rng.Start.Line, rng.Start.Character, rng.End.Line, rng.End.Character,
			wantStart.Line, wantStart.Character, wantEnd.Line, wantEnd.Character)
	}
	if placeholder, _ := prepared["placeholder"].(string); placeholder != "value" {
		t.Fatalf("HandlePrepareRename(%s) placeholder = %#v, want %q",
			filepath.Base(path), prepared["placeholder"], "value")
	}
}

// TestHandlePrepareRenamePropertyUsageReturnsCurrentDocumentToken covers
// prepareRename on property usages across an inheritance/trait chain. Every
// positive usage must answer with the `value` token in the requested document
// (never the resolved declaration in another file), while an untyped receiver
// and an interface-typed receiver without a property declaration must return
// nil.
func TestHandlePrepareRenamePropertyUsageReturnsCurrentDocumentToken(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	tPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	iPath := filepath.Join(root, "I.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function readP(): int {
        return $this->value;
    }
}
`
	tSrc := `<?php
namespace App;
trait T {
    public function readT(): int {
        return $this->value;
    }
}
`
	cSrc := `<?php
namespace App;
class C extends P {
    use T;
    public function readC(): int {
        return $this->value;
    }
}
`
	gSrc := `<?php
namespace App;
class G extends C {
    public int $value = 0;
    public function readG(): int {
        return $this->value;
    }
}
`
	iSrc := `<?php
namespace App;
interface I {}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g, I $i, $u): void {
    echo $c->value;
    echo $g->value;
    echo $i->value;
    echo $u->value;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, iPath, iSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// Declarations and trait users are indexed before callers so typed usages
	// resolve to the property family.
	indexFiles(t, idx, pPath, tPath, cPath, gPath, iPath, callerPath)

	positives := []struct {
		name    string
		path    string
		content string
		marker  string
	}{
		{name: "C $this->value", path: cPath, content: cSrc, marker: "$this->value"},
		{name: "T $this->value", path: tPath, content: tSrc, marker: "$this->value"},
		{name: "G $this->value", path: gPath, content: gSrc, marker: "$this->value"},
		{name: "Caller $c->value", path: callerPath, content: callerSrc, marker: "$c->value"},
		{name: "Caller $g->value", path: callerPath, content: callerSrc, marker: "$g->value"},
	}
	for _, tc := range positives {
		t.Run(tc.name, func(t *testing.T) {
			pos := prepareRenamePropertyValuePosition(t, tc.content, tc.marker, 1)
			prepareRenamePropertyRequireRange(t, ts, tc.path, pos)
		})
	}

	negatives := []struct {
		name    string
		path    string
		content string
		marker  string
	}{
		{name: "untyped receiver", path: callerPath, content: callerSrc, marker: "$u->value"},
		{name: "interface receiver without property", path: callerPath, content: callerSrc, marker: "$i->value"},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			pos := prepareRenamePropertyValuePosition(t, tc.content, tc.marker, 1)
			result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(tc.path)},
					Position:     pos,
				},
			})
			if err != nil {
				t.Fatalf("HandlePrepareRename(%s) failed: %v", tc.name, err)
			}
			if result != nil {
				t.Fatalf("HandlePrepareRename(%s) = %#v, want nil", tc.name, result)
			}
		})
	}
}

// TestHandlePrepareRenamePropertyAmbiguousReaderOnlyTraitReturnsNil covers a
// reader-only trait used by two unrelated classes that each declare $value.
// The `$this->value` usage inside the trait is ambiguous and resolves to no
// property family, so prepareRename must return nil instead of guessing one.
func TestHandlePrepareRenamePropertyAmbiguousReaderOnlyTraitReturnsNil(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	trPath := filepath.Join(root, "TReader.php")
	aPath := filepath.Join(root, "A.php")
	bPath := filepath.Join(root, "B.php")

	trSrc := `<?php
namespace App;
trait TReader {
    public function readTR(): int {
        return $this->value;
    }
}
`
	aSrc := `<?php
namespace App;
class A {
    use TReader;
    public int $value = 0;
    public function readA(): int {
        return $this->value;
    }
}
`
	bSrc := `<?php
namespace App;
class B {
    use TReader;
    public int $value = 0;
    public function readB(): int {
        return $this->value;
    }
}
`

	writeFile(t, trPath, trSrc)
	writeFile(t, aPath, aSrc)
	writeFile(t, bPath, bSrc)

	idx := startServerIndexer(t, ts)
	// The trait is indexed before its unrelated declaring consumers.
	indexFiles(t, idx, trPath, aPath, bPath)

	pos := prepareRenamePropertyValuePosition(t, trSrc, "$this->value", 1)
	result, err := ts.HandlePrepareRename(nil, &protocol.PrepareRenameParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(trPath)},
			Position:     pos,
		},
	})
	if err != nil {
		t.Fatalf("HandlePrepareRename(TReader::$this->value) failed: %v", err)
	}
	if result != nil {
		t.Fatalf("HandlePrepareRename(TReader::$this->value) = %#v, want nil for ambiguous reader-only trait", result)
	}
}
