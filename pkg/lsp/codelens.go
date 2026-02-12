package lsp

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
	"github.com/viktorprogger/php-lsp-go/pkg/indexer"
	"github.com/viktorprogger/php-lsp-go/pkg/store"
)

const codeLensCacheTTL = 10 * time.Minute

type codeLensCacheEntry struct {
	lenses []protocol.CodeLens
	timer  *time.Timer
}

var (
	codeLensCacheMu sync.Mutex
	codeLensCache   = map[string]*codeLensCacheEntry{}
)

func ClearCodeLensCache() {
	codeLensCacheMu.Lock()
	defer codeLensCacheMu.Unlock()

	for k, entry := range codeLensCache {
		if entry != nil && entry.timer != nil {
			entry.timer.Stop()
		}
		delete(codeLensCache, k)
	}
	log.Printf("CodeLens cache cleared")
}

func InvalidateDependentCodeLensCache(idx *indexer.Indexer, docPath string) {
	InvalidateCodeLensCache(docPath)

	if idx == nil {
		return
	}

	symbols, err := idx.FindSymbolsByFile(docPath)
	if err != nil {
		log.Printf("Failed to find symbols for cache invalidation in %s: %v", docPath, err)
		return
	}

	seen := make(map[string]struct{})
	for _, sym := range symbols {
		var dependents []store.SymbolInfo

		// For interfaces - find all implementations
		if sym.Kind == "interface" {
			impls, err := idx.FindImplementations(sym.Name)
			if err == nil {
				dependents = append(dependents, impls...)
			}
		}

		// For classes/traits/interfaces - find direct children
		children, err := idx.FindChildren(sym.Name)
		if err == nil {
			dependents = append(dependents, children...)
		}

		// For classes/traits - find all classes that extend this symbol
		if sym.Kind == "class" || sym.Kind == "trait" || sym.Kind == "interface" {
			// Find all references to this symbol as a parent
			refs, err := idx.FindReferences(sym.Name)
			if err == nil {
				for _, ref := range refs {
					// Check if the reference is from a class that extends/implements this symbol
					refSymbols, err := idx.FindSymbolsByFile(ref.FilePath)
					if err == nil {
						for _, refSym := range refSymbols {
							// If this symbol's parent matches our symbol, invalidate its file
							if refSym.ParentName == sym.Name {
								dependents = append(dependents, store.SymbolInfo{
									Name:     refSym.Name,
									FilePath: ref.FilePath,
									Line:     ref.Line,
									Col:      ref.Col,
									EndLine:  ref.EndLine,
									EndCol:   ref.EndCol,
								})
							}
						}
					}
				}
			}
		}

		for _, dep := range dependents {
			if dep.FilePath == docPath {
				continue
			}
			if _, ok := seen[dep.FilePath]; ok {
				continue
			}
			seen[dep.FilePath] = struct{}{}
			InvalidateCodeLensCache(dep.FilePath)
		}
	}
}

func InvalidateCodeLensCache(docPath string) {
	codeLensCacheMu.Lock()
	defer codeLensCacheMu.Unlock()

	if entry, ok := codeLensCache[docPath]; ok {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(codeLensCache, docPath)
	}
	log.Printf("CodeLens cache invalidated for %s", docPath)
}

func BuildCodeLens(idx *indexer.Indexer, docPath string, content []byte) ([]protocol.CodeLens, error) {
	codeLensCacheMu.Lock()
	if entry, ok := codeLensCache[docPath]; ok {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		entry.timer = time.AfterFunc(codeLensCacheTTL, func() {
			codeLensCacheMu.Lock()
			defer codeLensCacheMu.Unlock()
			if cur, ok := codeLensCache[docPath]; ok && cur == entry {
				delete(codeLensCache, docPath)
				log.Printf("CodeLens cache evicted for %s (no access for %v)", docPath, codeLensCacheTTL)
			}
		})
		lenses := entry.lenses
		codeLensCacheMu.Unlock()
		log.Printf("CodeLens cache hit for %s", docPath)
		return lenses, nil
	}
	codeLensCacheMu.Unlock()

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
		// Skip symbols that don't need code lens
		if sym.Kind != analysis.SymbolKindClass &&
			sym.Kind != analysis.SymbolKindInterface &&
			sym.Kind != analysis.SymbolKindTrait &&
			sym.Kind != analysis.SymbolKindFunction &&
			sym.Kind != analysis.SymbolKindMethod &&
			sym.Kind != analysis.SymbolKindProperty {
			continue
		}

		log.Printf("BuildCodeLens: processing symbol %s (kind: %s, parent: %s)", sym.Name, sym.Kind, sym.ParentName)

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

		// Add implements lens for methods, properties in classes (not interfaces)
		if (sym.Kind == analysis.SymbolKindMethod || sym.Kind == analysis.SymbolKindProperty) && sym.ParentName != "" {
			// Skip if the parent is an interface (interfaces don't implement anything)
			if !strings.Contains(sym.ParentName, "Interface") {
				if implementsLens := buildImplementsLens(idx, sym, lensRange); implementsLens != nil {
					lenses = append(lenses, *implementsLens)
				}
			}
		}

		// Add extends lens for all symbols in classes/traits/interfaces
		if extendsLens := buildExtendsLens(idx, sym, lensRange); extendsLens != nil {
			lenses = append(lenses, *extendsLens)
		}

		// Original usage lens
		refs, err := idx.FindReferences(sym.Name)
		if err != nil {
			log.Printf("Failed to find references for %s: %v", sym.Name, err)
			continue
		}

		// For methods, also search by short name (without class) to find dynamic calls like $obj->method()
		var additionalRefs []store.UsageInfo
		if sym.Kind == analysis.SymbolKindMethod && strings.Contains(sym.Name, "::") {
			shortMethodName := strings.Split(sym.Name, "::")[1]
			additionalRefs, err = idx.FindReferences(shortMethodName)
			if err != nil {
				log.Printf("Failed to find references for short method name %s: %v", shortMethodName, err)
			} else {
				// Filter out self-references (the method definition itself)
				filteredRefs := []store.UsageInfo{}
				for _, ref := range additionalRefs {
					// Skip if this reference is the method definition itself
					if ref.FilePath == sym.FilePath && ref.Line == int(sym.Range.StartPoint.Row)+1 {
						continue
					}
					filteredRefs = append(filteredRefs, ref)
				}
				additionalRefs = filteredRefs
				log.Printf("CodeLens for %s: %d additional references for short name %s", sym.Name, len(additionalRefs), shortMethodName)
			}
		}

		// Combine all references
		refs = append(refs, additionalRefs...)
		log.Printf("CodeLens for %s: %d total references from indexer", sym.Name, len(refs))

		count := len(refs)
		label := fmt.Sprintf("%d usages", count)
		if count == 1 {
			label = "1 usage"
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

	codeLensCacheMu.Lock()
	if old, ok := codeLensCache[docPath]; ok {
		if old.timer != nil {
			old.timer.Stop()
		}
		delete(codeLensCache, docPath)
	}
	entry := &codeLensCacheEntry{lenses: lenses}
	entry.timer = time.AfterFunc(codeLensCacheTTL, func() {
		codeLensCacheMu.Lock()
		defer codeLensCacheMu.Unlock()
		if cur, ok := codeLensCache[docPath]; ok && cur == entry {
			delete(codeLensCache, docPath)
			log.Printf("CodeLens cache evicted for %s (no access for %v)", docPath, codeLensCacheTTL)
		}
	})
	codeLensCache[docPath] = entry
	codeLensCacheMu.Unlock()
	log.Printf("CodeLens cached for %s", docPath)

	return lenses, nil
}

func buildImplementsLens(idx *indexer.Indexer, sym analysis.Symbol, lensRange protocol.Range) *protocol.CodeLens {
	// For methods, properties - check if they implement interface members
	if sym.ParentName == "" {
		log.Printf("buildImplementsLens: skipping %s, no ParentName", sym.Name)
		return nil // Only for members of classes
	}

	// Extract clean parent name (remove duplication like "Class.Class::method")
	cleanParentName := sym.ParentName
	if strings.Contains(sym.ParentName, "::") {
		// This looks like "Class.Class::method" - extract just "Class"
		parts := strings.Split(sym.ParentName, "::")
		if len(parts) > 0 {
			cleanParentName = parts[0]
		}
	}

	// Extract clean method name (remove class prefix like "Class::method")
	cleanMethodName := sym.Name
	if strings.Contains(sym.Name, "::") {
		// This looks like "Class::method" - extract just "method"
		parts := strings.Split(sym.Name, "::")
		if len(parts) > 1 {
			cleanMethodName = parts[1]
		}
	}

	log.Printf("buildImplementsLens: checking %s.%s for interface implementation (clean parent: %s, clean method: %s)", cleanParentName, cleanMethodName, cleanParentName, cleanMethodName)

	// Find what interfaces this class implements
	interfaces, err := idx.FindInterfacesImplementedByClass(cleanParentName)
	if err != nil {
		log.Printf("buildImplementsLens: FindInterfacesImplementedByClass error for %s: %v", cleanParentName, err)
		return nil
	}

	log.Printf("buildImplementsLens: found %d interfaces implemented by %s", len(interfaces), cleanParentName)
	if len(interfaces) == 0 {
		return nil
	}

	// For each implemented interface, find if there's a method with the same name
	for _, iface := range interfaces {
		// Look for the method in the interface itself
		interfaceMethod, err := idx.FindSymbolByName(iface.Name + "::" + cleanMethodName)
		if err == nil && interfaceMethod != nil {
			// Found interface method - create lens with single reference for direct navigation
			log.Printf("buildImplementsLens: found interface method %s::%s", iface.Name, cleanMethodName)

			cmd := protocol.Command{
				Title:   "implements",
				Command: "php-lsp.showReferences",
				Arguments: []any{
					pathToURI(sym.FilePath),
					protocol.Position{
						Line:      uint32(sym.Range.StartPoint.Row),
						Character: uint32(sym.Range.StartPoint.Column),
					},
					[]protocol.Location{
						{
							URI: pathToURI(interfaceMethod.FilePath),
							Range: protocol.Range{
								Start: protocol.Position{
									Line:      uint32(interfaceMethod.Line - 1),
									Character: uint32(interfaceMethod.Col),
								},
								End: protocol.Position{
									Line:      uint32(interfaceMethod.EndLine - 1),
									Character: uint32(interfaceMethod.EndCol),
								},
							},
						},
					},
				},
			}

			return &protocol.CodeLens{
				Range:   lensRange,
				Command: &cmd,
			}
		} else {
			log.Printf("buildImplementsLens: no interface method found for %s::%s (err: %v)", iface.Name, cleanMethodName, err)
		}
	}

	return nil
}

func buildExtendsLens(idx *indexer.Indexer, sym analysis.Symbol, lensRange protocol.Range) *protocol.CodeLens {
	// For methods/properties - check if they override parent methods
	if sym.Kind == analysis.SymbolKindMethod || sym.Kind == analysis.SymbolKindProperty {
		if sym.ParentName == "" {
			return nil // Only for members of classes
		}

		// Extract clean parent name (remove duplication like "Class.Class::method")
		cleanParentName := sym.ParentName
		if strings.Contains(sym.ParentName, "::") {
			parts := strings.Split(sym.ParentName, "::")
			if len(parts) > 0 {
				cleanParentName = parts[0]
			}
		}

		// Extract clean method name (remove class prefix like "Class::method")
		cleanMethodName := sym.Name
		if strings.Contains(sym.Name, "::") {
			parts := strings.Split(sym.Name, "::")
			if len(parts) > 1 {
				cleanMethodName = parts[1]
			}
		}

		log.Printf("buildExtendsLens: checking %s.%s for parent method (parent: %s, method: %s)", cleanParentName, cleanMethodName, cleanParentName, cleanMethodName)

		// Find parent classes
		parents, err := idx.FindParents(cleanParentName)
		if err != nil {
			log.Printf("buildExtendsLens: FindParents error for %s: %v", cleanParentName, err)
			return nil
		}

		log.Printf("buildExtendsLens: found %d parents for %s", len(parents), cleanParentName)
		if len(parents) == 0 {
			return nil
		}

		// For each parent class, find method with the same name
		var parentMethods []store.SymbolInfo
		for _, parent := range parents {
			parentMethod, err := idx.FindSymbolByName(parent.Name + "::" + cleanMethodName)
			if err == nil && parentMethod != nil {
				parentMethods = append(parentMethods, *parentMethod)
				log.Printf("buildExtendsLens: found parent method %s::%s", parent.Name, cleanMethodName)
			}
		}

		if len(parentMethods) == 0 {
			return nil
		}

		// Create lens for parent methods
		count := len(parentMethods)
		label := fmt.Sprintf("extends%d", count)
		if count == 1 {
			label = "extends"
		}

		var cmd protocol.Command
		if count == 1 {
			// Direct navigation for single parent method
			method := parentMethods[0]
			cmd = protocol.Command{
				Title:   label,
				Command: "php-lsp.showReferences",
				Arguments: []any{
					pathToURI(sym.FilePath),
					protocol.Position{
						Line:      uint32(sym.Range.StartPoint.Row),
						Character: uint32(sym.Range.StartPoint.Column),
					},
					[]protocol.Location{
						{
							URI: pathToURI(method.FilePath),
							Range: protocol.Range{
								Start: protocol.Position{
									Line:      uint32(method.Line - 1),
									Character: uint32(method.Col),
								},
								End: protocol.Position{
									Line:      uint32(method.EndLine - 1),
									Character: uint32(method.EndCol),
								},
							},
						},
					},
				},
			}
		} else {
			// Show references for multiple parent methods
			var locations []protocol.Location
			for _, method := range parentMethods {
				locations = append(locations, protocol.Location{
					URI: pathToURI(method.FilePath),
					Range: protocol.Range{
						Start: protocol.Position{
							Line:      uint32(method.Line - 1),
							Character: uint32(method.Col),
						},
						End: protocol.Position{
							Line:      uint32(method.EndLine - 1),
							Character: uint32(method.EndCol),
						},
					},
				})
			}

			cmd = protocol.Command{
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
		}

		return &protocol.CodeLens{
			Range:   lensRange,
			Command: &cmd,
		}
	}

	// For classes/interfaces themselves - show parent classes
	var symbolName string
	if sym.ParentName != "" {
		// For class members, use the parent class name to find inheritance
		symbolName = sym.ParentName
		// Extract clean parent name (remove duplication like "Class.Class::method")
		if strings.Contains(sym.ParentName, "::") {
			parts := strings.Split(sym.ParentName, "::")
			if len(parts) > 0 {
				symbolName = parts[0]
			}
		}
	} else {
		// For classes/interfaces themselves, use their own name
		symbolName = sym.Name
	}

	log.Printf("buildExtendsLens: checking %s for parents", symbolName)

	parents, err := idx.FindParents(symbolName)
	if err != nil {
		log.Printf("buildExtendsLens: FindParents error for %s: %v", symbolName, err)
		return nil
	}

	log.Printf("buildExtendsLens: found %d parents for %s", len(parents), symbolName)
	if len(parents) == 0 {
		return nil
	}

	count := len(parents)
	label := fmt.Sprintf("extends%d", count)
	if count == 1 {
		label = "extends"
	}

	var cmd protocol.Command
	if count == 1 {
		// Direct navigation for single parent class
		parent := parents[0]
		cmd = protocol.Command{
			Title:   label,
			Command: "php-lsp.showReferences",
			Arguments: []any{
				pathToURI(sym.FilePath),
				protocol.Position{
					Line:      uint32(sym.Range.StartPoint.Row),
					Character: uint32(sym.Range.StartPoint.Column),
				},
				[]protocol.Location{
					{
						URI: pathToURI(parent.FilePath),
						Range: protocol.Range{
							Start: protocol.Position{
								Line:      uint32(parent.Line - 1),
								Character: uint32(parent.Col),
							},
							End: protocol.Position{
								Line:      uint32(parent.EndLine - 1),
								Character: uint32(parent.EndCol),
							},
						},
					},
				},
			},
		}
	} else {
		// Show references for multiple parent classes
		var locations []protocol.Location
		for _, parent := range parents {
			locations = append(locations, protocol.Location{
				URI: pathToURI(parent.FilePath),
				Range: protocol.Range{
					Start: protocol.Position{
						Line:      uint32(parent.Line - 1),
						Character: uint32(parent.Col),
					},
					End: protocol.Position{
						Line:      uint32(parent.EndLine - 1),
						Character: uint32(parent.EndCol),
					},
				},
			})
		}

		cmd = protocol.Command{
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
	}

	return &protocol.CodeLens{
		Range:   lensRange,
		Command: &cmd,
	}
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
