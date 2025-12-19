package analysis

import (
	"context"
	"runtime"
	"sync"
	"unsafe"

	treesitter "github.com/tree-sitter/go-tree-sitter"
	tsphp "github.com/tree-sitter/tree-sitter-php/bindings/go"
)

var (
	phpLangOnce sync.Once
	phpLang     *treesitter.Language

	parserPool = sync.Pool{
		New: func() any {
			p := treesitter.NewParser()
			runtime.SetFinalizer(p, func(p *treesitter.Parser) {
				p.Close()
			})
			_ = p.SetLanguage(phpLanguage())
			return p
		},
	}
)

func phpLanguage() *treesitter.Language {
	phpLangOnce.Do(func() {
		phpLang = treesitter.NewLanguage(unsafe.Pointer(tsphp.LanguagePHP()))
	})
	return phpLang
}

type Point struct {
	Row    int
	Column int
}

type Document struct {
	Path    string
	Content []byte
	Tree    *treesitter.Tree
}

func Parse(ctx context.Context, content []byte, path string) (*Document, error) {
	_ = ctx // reserved for future cancellation via ParseWithOptions

	parser := parserPool.Get().(*treesitter.Parser)
	tree := parser.Parse(content, nil)
	parserPool.Put(parser)

	return &Document{
		Path:    path,
		Content: content,
		Tree:    tree,
	}, nil
}
