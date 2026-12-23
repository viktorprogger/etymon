package analysis

import (
	"context"
	"fmt"
	"runtime"
	"sync"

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
			if err := p.SetLanguage(phpLanguage()); err != nil {
				panic(err) // should never fail - PHP language is always valid
			}
			return p
		},
	}
)

func phpLanguage() *treesitter.Language {
	phpLangOnce.Do(func() {
		phpLang = treesitter.NewLanguage(tsphp.LanguagePHP())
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

	nsOnce sync.Once
	nsInfo *NamespaceInfo
}

func Parse(ctx context.Context, content []byte, path string) (*Document, error) {
	_ = ctx // reserved for future cancellation via ParseWithOptions

	parser, parserOk := parserPool.Get().(*treesitter.Parser)
	if !parserOk || parser == nil {
		return nil, fmt.Errorf("failed to get parser from pool")
	}
	tree := parser.Parse(content, nil)
	parserPool.Put(parser)

	return &Document{
		Path:    path,
		Content: content,
		Tree:    tree,
	}, nil
}
