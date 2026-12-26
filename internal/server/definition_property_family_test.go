package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// definitionPropertyCursorOnValue returns the LSP position of the trailing
// `value` identifier in marker, verifying the cursor is on the identifier token
// (not on `$` or `->`) and that the fixture is ASCII.
func definitionPropertyCursorOnValue(t *testing.T, content, marker string, nth int) protocol.Position {
	t.Helper()
	pos := positionOf(t, content, marker, nth)
	offset := strings.LastIndex(marker, "value")
	if offset < 0 {
		t.Fatalf("marker %q does not contain value identifier", marker)
	}
	pos.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", pos, marker)
	}
	line := lines[pos.Line]
	start := int(pos.Character)
	if start+len("value") > len(line) || line[start:start+len("value")] != "value" {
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

// definitionPropertyTokenRange returns the exact range of token inside the
// first occurrence of marker in content.
func definitionPropertyTokenRange(t *testing.T, content, marker, token string) protocol.Range {
	t.Helper()
	pos := positionOf(t, content, marker, 1)
	offset := strings.Index(marker, token)
	if offset < 0 {
		t.Fatalf("marker %q does not contain token %q", marker, token)
	}
	start := pos
	start.Character += uint32(offset) //nolint:gosec // ASCII test fixture positions

	lines := strings.Split(content, "\n")
	if int(start.Line) >= len(lines) {
		t.Fatalf("position %+v outside content for marker %q", start, marker)
	}
	line := lines[start.Line]
	column := int(start.Character)
	if column+len(token) > len(line) || line[column:column+len(token)] != token {
		t.Fatalf("marker %q position %+v does not point at token %q in line %q",
			marker, start, token, line)
	}
	return protocol.Range{
		Start: start,
		End: protocol.Position{
			Line:      start.Line,
			Character: start.Character + uint32(len(token)), //nolint:gosec // ASCII test fixture positions
		},
	}
}

func definitionPropertyLocation(t *testing.T, path, source, marker, token string) protocol.Location {
	t.Helper()
	return protocol.Location{
		URI:   util.PathToURI(path),
		Range: definitionPropertyTokenRange(t, source, marker, token),
	}
}

func definitionPropertyCallAt(
	t *testing.T,
	ts *TestServer,
	path, content, marker string,
	nth int,
) any {
	t.Helper()
	res, err := ts.HandleDefinition(nil, &protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: util.PathToURI(path)},
			Position:     definitionPropertyCursorOnValue(t, content, marker, nth),
		},
	})
	if err != nil {
		t.Fatalf("HandleDefinition(%s, %q) error: %v", filepath.Base(path), marker, err)
	}
	return res
}

func definitionPropertyAssertLocation(t *testing.T, label string, got any, want protocol.Location) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: HandleDefinition = nil, want %s %d:%d-%d:%d",
			label, want.URI,
			want.Range.Start.Line, want.Range.Start.Character,
			want.Range.End.Line, want.Range.End.Character)
	}
	loc, ok := got.(protocol.Location)
	if !ok {
		t.Fatalf("%s: HandleDefinition = %#v, want protocol.Location", label, got)
	}
	if loc.URI != want.URI || loc.Range != want.Range {
		t.Fatalf("%s: location = %s %d:%d-%d:%d, want %s %d:%d-%d:%d",
			label,
			loc.URI, loc.Range.Start.Line, loc.Range.Start.Character,
			loc.Range.End.Line, loc.Range.End.Character,
			want.URI, want.Range.Start.Line, want.Range.Start.Character,
			want.Range.End.Line, want.Range.End.Character)
	}
}

// TestHandleDefinitionPropertyFamilyResolvesExactDeclaration pins go-to-
// definition across a property inheritance/trait family. C extends P and uses
// the reader-only trait T; G extends C and compatibly redeclares $value; Other
// is an unrelated family. Definition from the reader-trait usage and from C
// itself resolves through C's ancestor chain to P's declaration, while G's own
// declaration answers for G, the typed call sites follow the same owners, the
// `value()` method call selects P's method declaration (not its property), and
// an untyped receiver stays unresolved.
func TestHandleDefinitionPropertyFamilyResolvesExactDeclaration(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	pPath := filepath.Join(root, "P.php")
	tPath := filepath.Join(root, "T.php")
	cPath := filepath.Join(root, "C.php")
	gPath := filepath.Join(root, "G.php")
	otherPath := filepath.Join(root, "Other.php")
	callerPath := filepath.Join(root, "Caller.php")

	pSrc := `<?php
namespace App;
class P {
    public int $value = 0;
    public function value(): void {}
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
	otherSrc := `<?php
namespace App;
class Other {
    public int $value = 0;
    public function readOther(): int {
        return $this->value;
    }
}
`
	callerSrc := `<?php
namespace App;
function touch(P $p, C $c, G $g, Other $o, $u): void {
    echo $p->value;
    echo $c->value;
    echo $g->value;
    echo $o->value;
    $p->value();
    echo $u->value;
}
`

	writeFile(t, pPath, pSrc)
	writeFile(t, tPath, tSrc)
	writeFile(t, cPath, cSrc)
	writeFile(t, gPath, gSrc)
	writeFile(t, otherPath, otherSrc)
	writeFile(t, callerPath, callerSrc)

	idx := startServerIndexer(t, ts)
	// P before C/G, C before G, then reader trait T and Caller, so every
	// relationship each Pass 2 lookup needs is already indexed.
	indexFiles(t, idx, pPath, cPath, gPath, otherPath, tPath, callerPath)

	wantPProperty := definitionPropertyLocation(t, pPath, pSrc, "public int $value = 0;", "$value")
	wantPMethod := definitionPropertyLocation(t, pPath, pSrc, "public function value(): void {}", "value")
	wantGProperty := definitionPropertyLocation(t, gPath, gSrc, "public int $value = 0;", "$value")

	t.Run("reader trait T $this->value", func(t *testing.T) {
		got := definitionPropertyCallAt(t, ts, tPath, tSrc, "$this->value", 1)
		definitionPropertyAssertLocation(t, "T $this->value", got, wantPProperty)
	})

	t.Run("class C $this->value", func(t *testing.T) {
		got := definitionPropertyCallAt(t, ts, cPath, cSrc, "$this->value", 1)
		definitionPropertyAssertLocation(t, "C $this->value", got, wantPProperty)
	})

	t.Run("class G $this->value", func(t *testing.T) {
		got := definitionPropertyCallAt(t, ts, gPath, gSrc, "$this->value", 1)
		definitionPropertyAssertLocation(t, "G $this->value", got, wantGProperty)
	})

	t.Run("caller typed P/C/G properties", func(t *testing.T) {
		gotP := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$p->value;", 1)
		definitionPropertyAssertLocation(t, "Caller $p->value", gotP, wantPProperty)

		gotC := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$c->value;", 1)
		definitionPropertyAssertLocation(t, "Caller $c->value", gotC, wantPProperty)

		gotG := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$g->value;", 1)
		definitionPropertyAssertLocation(t, "Caller $g->value", gotG, wantGProperty)
	})

	t.Run("caller method call selects P method declaration", func(t *testing.T) {
		got := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$p->value()", 1)
		definitionPropertyAssertLocation(t, "Caller $p->value()", got, wantPMethod)
	})

	t.Run("caller untyped receiver stays unresolved", func(t *testing.T) {
		got := definitionPropertyCallAt(t, ts, callerPath, callerSrc, "$u->value", 1)
		if got != nil {
			t.Fatalf("Caller $u->value: HandleDefinition = %#v, want nil", got)
		}
	})
}

// TestHandleDefinitionPropertyFamilyAmbiguousReaderTraitReturnsNil pins the
// negative contract for a reader-only trait consumed by unrelated classes that
// each declare the property: the trait usage has no single owner family, so
// go-to-definition must stay unresolved instead of picking one of them.
func TestHandleDefinitionPropertyFamilyAmbiguousReaderTraitReturnsNil(t *testing.T) {
	ts := NewTestServer(t)
	root := ts.tmpDir

	tReaderPath := filepath.Join(root, "TReader.php")
	aPath := filepath.Join(root, "A.php")
	bPath := filepath.Join(root, "B.php")

	tReaderSrc := `<?php
namespace App;
trait TReader {
    public function readReader(): int {
        return $this->value;
    }
}
`
	aSrc := `<?php
namespace App;
class A {
    use TReader;
    public int $value = 0;
}
`
	bSrc := `<?php
namespace App;
class B {
    use TReader;
    public int $value = 0;
}
`

	writeFile(t, tReaderPath, tReaderSrc)
	writeFile(t, aPath, aSrc)
	writeFile(t, bPath, bSrc)

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, aPath, bPath, tReaderPath)

	got := definitionPropertyCallAt(t, ts, tReaderPath, tReaderSrc, "$this->value", 1)
	if got != nil {
		t.Fatalf("TReader $this->value: HandleDefinition = %#v, want nil (ambiguous unrelated owners)", got)
	}
}
