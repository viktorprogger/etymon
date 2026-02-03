package lsp

import (
	"context"
	"fmt"
	"log"
	"path/filepath"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
	"github.com/viktorprogger/php-lsp-go/pkg/indexer"
)

func BuildCodeLens(idx *indexer.Indexer, docPath string, content []byte) ([]protocol.CodeLens, error) {
	if idx == nil {
		return nil, fmt.Errorf("indexer is nil")
	}

	doc, err := analysis.Parse(context.Background(), content, docPath)
	if err != nil {
		log.Printf("Failed to parse file for code lens: %v", err)
		return nil, nil
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}

	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		log.Printf("Failed to extract symbols for code lens: %v", err)
		return nil, nil
	}

	var lenses []protocol.CodeLens
	for _, sym := range symbols {
		if sym.Kind != analysis.SymbolKindClass &&
			sym.Kind != analysis.SymbolKindInterface &&
			sym.Kind != analysis.SymbolKindFunction &&
			sym.Kind != analysis.SymbolKindMethod &&
			sym.Kind != analysis.SymbolKindProperty {
			continue
		}

		refs, err := idx.FindReferences(sym.Name)
		if err != nil {
			log.Printf("Failed to find references for %s: %v", sym.Name, err)
			continue
		}
		log.Printf("CodeLens for %s: %d references from indexer", sym.Name, len(refs))

		count := len(refs)
		label := fmt.Sprintf("%d usages", count)
		if count == 1 {
			label = "1 usage"
		}

		lensRange := protocol.Range{
			Start: protocol.Position{
				Line:      uint32(sym.Range.StartPoint.Row),
				Character: uint32(sym.Range.StartPoint.Column),
			},
			End: protocol.Position{
				Line:      uint32(sym.Range.EndPoint.Row),
				Character: uint32(sym.Range.EndPoint.Column),
			},
		}

		var locations []protocol.Location
		for _, ref := range refs {
			log.Printf("  ref: %s:%d:%d-%d", ref.FilePath, ref.Line, ref.Col, ref.EndCol)
			locations = append(locations, protocol.Location{
				URI: pathToURI(ref.FilePath),
				Range: protocol.Range{
					Start: protocol.Position{
						Line:      uint32(ref.Line - 1),
						Character: uint32(ref.Col),
					},
					End: protocol.Position{
						Line:      uint32(ref.EndLine - 1),
						Character: uint32(ref.EndCol),
					},
				},
			})
		}

		cmd := protocol.Command{
			Title:   label,
			Command: "php-lsp.showReferences",
			Arguments: []any{
				pathToURI(sym.FilePath),
				protocol.Position{
					Line:      uint32(sym.Range.StartPoint.Row),
					Character: uint32(sym.Range.StartPoint.Column),
				},
				locations,
			},
		}

		lenses = append(lenses, protocol.CodeLens{
			Range:   lensRange,
			Command: &cmd,
		})
	}

	return lenses, nil
}

func pathToURI(path string) string {
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
	}
	return "file://" + path
}
