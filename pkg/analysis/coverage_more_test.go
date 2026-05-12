package analysis

import (
	"context"
	"strings"
	"testing"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

func TestCountNamespaceDefinitions(t *testing.T) {
	src := []byte("<?php\nnamespace A;\nclass X {}\n")
	if got := CountNamespaceDefinitions(src); got != 1 {
		t.Fatalf("expected 1, got %d", got)
	}

	src = []byte("<?php\nnamespace A { class X {} }\nnamespace B { class Y {} }\n")
	if got := CountNamespaceDefinitions(src); got != 2 {
		t.Fatalf("expected 2, got %d", got)
	}

	src = []byte("<?php\nclass X {}\n")
	if got := CountNamespaceDefinitions(src); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
}

func TestExtractFirstClassNameByteRange(t *testing.T) {
	src := []byte("<?php\nnamespace A;\nfinal class C {}\n")
	start, end, ok := ExtractFirstClassNameByteRange(src)
	if !ok {
		t.Fatalf("expected ok")
	}
	if got := string(src[start:end]); got != "C" {
		t.Fatalf("unexpected class name: %q", got)
	}

	src = []byte("<?php\n// no class here\n")
	_, _, ok = ExtractFirstClassNameByteRange(src)
	if ok {
		t.Fatalf("expected not ok")
	}
}

func TestIsInsideUseDeclaration_Coverage(t *testing.T) {
	src := []byte("<?php\nnamespace App;\n\nuse Foo\\Bar;\n\nclass X {}\n")
	initKindIDs()

	doc, err := Parse(context.Background(), src, "test.php")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if doc.Tree == nil {
		t.Fatalf("tree nil")
	}
	defer doc.Tree.Close()

	root := doc.Tree.RootNode()
	if root == nil {
		t.Fatalf("root nil")
	}

	findNode := func(kind string, needle string) *treesitter.Node {
		var out *treesitter.Node
		var walk func(n *treesitter.Node)
		walk = func(n *treesitter.Node) {
			if n == nil || out != nil {
				return
			}
			if n.Kind() == kind {
				txt := nodeText(n, src)
				if strings.Contains(txt, needle) {
					out = n
					return
				}
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				walk(n.NamedChild(i))
				if out != nil {
					return
				}
			}
		}
		walk(root)
		return out
	}

	// Find the use declaration and then use its child node (so parent chain includes the use declaration).
	useDecl := findNode("namespace_use_declaration", "Foo\\Bar")
	if useDecl == nil {
		t.Fatalf("failed to locate namespace_use_declaration node")
	}
	child := useDecl.NamedChild(0)
	if child == nil {
		child = useDecl.Child(0)
	}
	if child == nil {
		t.Fatalf("failed to locate child node in namespace_use_declaration")
	}
	if !isInsideUseDeclaration(child) {
		t.Fatalf("expected child node to be inside use declaration")
	}

	className := findNode("name", "X")
	if className == nil {
		t.Fatalf("failed to locate class name node")
	}
	if isInsideUseDeclaration(className) {
		t.Fatalf("expected class name to not be inside use declaration")
	}
}
