package lsp

import (
	"context"
	"fmt"
	"strings"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// DefaultShowReferencesCommand is the editor built-in command used by code lenses when the
// client handles showing references itself (e.g. Zed's "editor.action.showReferences").
const DefaultShowReferencesCommand = "editor.action.showReferences"

// BuildCodeLens builds code lenses for the document. Lenses emit the editor show-references
// command (DefaultShowReferencesCommand); clients that cannot execute it directly must convert
// the command arguments in their extension.
func BuildCodeLens(idx *indexer.Indexer, docPath string, content []byte) ([]protocol.CodeLens, error) {
	command := DefaultShowReferencesCommand
	if idx == nil {
		return nil, fmt.Errorf("indexer is nil")
	}

	doc, err := analysis.Parse(context.Background(), content, docPath)
	if err != nil {
		logger.Error("failed to parse file for code lens", "error", err)
		return nil, nil
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}

	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		logger.Error("failed to extract symbols for code lens", "error", err)
		return nil, nil
	}

	lenses := make([]protocol.CodeLens, 0, len(symbols))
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

		lensRange := protocol.Range{
			Start: protocol.Position{
				Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
				Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
			},
			End: protocol.Position{
				Line:      uint32(sym.Range.EndPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
				Character: uint32(sym.Range.EndPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
			},
		}

		// Add implements lens for methods, properties in classes (not interfaces)
		if (sym.Kind == analysis.SymbolKindMethod || sym.Kind == analysis.SymbolKindProperty) && sym.ParentName != "" {
			// Resolve the actual parent type to skip interface members correctly.
			cleanParentName := sym.ParentName
			if strings.Contains(sym.ParentName, "::") {
				parts := strings.Split(sym.ParentName, "::")
				if len(parts) > 0 {
					cleanParentName = parts[0]
				}
			}
			parentSym, err := idx.FindSymbolByName(cleanParentName)
			if err == nil && parentSym != nil && parentSym.Kind != "interface" {
				if implementsLens := buildImplementsLens(idx, sym, lensRange, command); implementsLens != nil {
					lenses = append(lenses, *implementsLens)
				}
			}
		}

		// Add extends lens for all symbols in classes/traits/interfaces
		if extendsLens := buildExtendsLens(idx, sym, lensRange, command); extendsLens != nil {
			lenses = append(lenses, *extendsLens)
		}

		refs, err := idx.FindReferences(sym.Name)
		if err != nil {
			logger.Error("failed to find references", "symbol", sym.Name, "error", err)
			continue
		}

		// For methods, also collect usages from descendant classes.
		// $this->method() in a child class is indexed as ChildClass::method, not ParentClass::method.
		if sym.Kind == analysis.SymbolKindMethod && sym.ParentName != "" {
			methodName := sym.Name
			if i := strings.Index(sym.Name, "::"); i >= 0 {
				methodName = sym.Name[i+2:]
			}
			extraRefs := collectDescendantMethodRefs(idx, sym.ParentName, methodName, nil)
			seen := make(map[[3]any]struct{}, len(refs))
			for _, r := range refs {
				seen[[3]any{r.FilePath, r.Line, r.Col}] = struct{}{}
			}
			for _, r := range extraRefs {
				key := [3]any{r.FilePath, r.Line, r.Col}
				if _, ok := seen[key]; !ok {
					seen[key] = struct{}{}
					refs = append(refs, r)
				}
			}
		}

		count := len(refs)
		label := fmt.Sprintf("%d usages", count)
		if count == 1 {
			label = "1 usage"
		}

		var locations []protocol.Location
		for _, ref := range refs {
			locations = append(locations, protocol.Location{
				URI: util.PathToURI(ref.FilePath),
				Range: protocol.Range{
					Start: protocol.Position{
						Line:      uint32(ref.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(ref.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
					End: protocol.Position{
						Line:      uint32(ref.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(ref.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
				},
			})
		}

		cmd := protocol.Command{
			Title:   label,
			Command: command,
			Arguments: []any{
				util.PathToURI(sym.FilePath),
				protocol.Position{
					Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
					Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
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

func buildImplementsLens(idx *indexer.Indexer, sym analysis.Symbol, lensRange protocol.Range, command string) *protocol.CodeLens {
	// For methods, properties - check if they implement interface members
	if sym.ParentName == "" {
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

	// Find what interfaces this class implements
	interfaces, err := idx.FindInterfacesImplementedByClass(cleanParentName)
	if err != nil {
		return nil
	}

	if len(interfaces) == 0 {
		return nil
	}

	// For each implemented interface, find if there's a method with the same name
	for _, iface := range interfaces {
		// Look for the method in the interface itself
		interfaceMethod, err := idx.FindSymbolByName(iface.Name + "::" + cleanMethodName)
		if err == nil && interfaceMethod != nil {
			// Found interface method - create lens with single reference for direct navigation

			cmd := protocol.Command{
				Title:   "implements",
				Command: command,
				Arguments: []any{
					util.PathToURI(sym.FilePath),
					protocol.Position{
						Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
					[]protocol.Location{
						{
							URI: util.PathToURI(interfaceMethod.FilePath),
							Range: protocol.Range{
								Start: protocol.Position{
									Line:      uint32(interfaceMethod.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
									Character: uint32(interfaceMethod.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
								},
								End: protocol.Position{
									Line:      uint32(interfaceMethod.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
									Character: uint32(interfaceMethod.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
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
		}
	}

	return nil
}

func buildExtendsLens(idx *indexer.Indexer, sym analysis.Symbol, lensRange protocol.Range, command string) *protocol.CodeLens {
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

		// Find parent classes
		parents, err := idx.FindParents(cleanParentName)
		if err != nil {
			logger.Error("buildExtendsLens: FindParents error", "symbol", cleanParentName, "error", err)
			return nil
		}

		if len(parents) == 0 {
			return nil
		}

		// For each parent class, find method with the same name
		var parentMethods []store.SymbolInfo
		for _, parent := range parents {
			parentMethod, err := idx.FindSymbolByName(parent.Name + "::" + cleanMethodName)
			if err == nil && parentMethod != nil {
				parentMethods = append(parentMethods, *parentMethod)
			}
		}

		if len(parentMethods) == 0 {
			return nil
		}

		// Create lens for parent methods
		count := len(parentMethods)
		label := fmt.Sprintf("extends %d", count)
		if count == 1 {
			label = "extends"
		}

		var cmd protocol.Command
		if count == 1 {
			// Direct navigation for single parent method
			method := parentMethods[0]
			cmd = protocol.Command{
				Title:   label,
				Command: command,
				Arguments: []any{
					util.PathToURI(sym.FilePath),
					protocol.Position{
						Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
					[]protocol.Location{
						{
							URI: util.PathToURI(method.FilePath),
							Range: protocol.Range{
								Start: protocol.Position{
									Line:      uint32(method.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
									Character: uint32(method.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
								},
								End: protocol.Position{
									Line:      uint32(method.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
									Character: uint32(method.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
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
					URI: util.PathToURI(method.FilePath),
					Range: protocol.Range{
						Start: protocol.Position{
							Line:      uint32(method.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
							Character: uint32(method.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
						},
						End: protocol.Position{
							Line:      uint32(method.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
							Character: uint32(method.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
						},
					},
				})
			}

			cmd = protocol.Command{
				Title:   label,
				Command: command,
				Arguments: []any{
					util.PathToURI(sym.FilePath),
					protocol.Position{
						Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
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

	parents, err := idx.FindParents(symbolName)
	if err != nil {
		logger.Error("buildExtendsLens: FindParents error", "symbol", symbolName, "error", err)
		return nil
	}

	if len(parents) == 0 {
		return nil
	}

	count := len(parents)
	label := fmt.Sprintf("extends %d", count)
	if count == 1 {
		label = "extends"
	}

	var cmd protocol.Command
	if count == 1 {
		// Direct navigation for single parent class
		parent := parents[0]
		cmd = protocol.Command{
			Title:   label,
			Command: command,
			Arguments: []any{
				util.PathToURI(sym.FilePath),
				protocol.Position{
					Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
					Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
				},
				[]protocol.Location{
					{
						URI: util.PathToURI(parent.FilePath),
						Range: protocol.Range{
							Start: protocol.Position{
								Line:      uint32(parent.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
								Character: uint32(parent.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
							},
							End: protocol.Position{
								Line:      uint32(parent.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
								Character: uint32(parent.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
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
				URI: util.PathToURI(parent.FilePath),
				Range: protocol.Range{
					Start: protocol.Position{
						Line:      uint32(parent.Line - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(parent.Col),      //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
					End: protocol.Position{
						Line:      uint32(parent.EndLine - 1), //nolint:gosec // symbol positions from tree-sitter are non-negative
						Character: uint32(parent.EndCol),      //nolint:gosec // symbol positions from tree-sitter are non-negative
					},
				},
			})
		}

		cmd = protocol.Command{
			Title:   label,
			Command: command,
			Arguments: []any{
				util.PathToURI(sym.FilePath),
				protocol.Position{
					Line:      uint32(sym.Range.StartPoint.Row),    //nolint:gosec // symbol positions from tree-sitter are non-negative
					Character: uint32(sym.Range.StartPoint.Column), //nolint:gosec // symbol positions from tree-sitter are non-negative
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

// collectDescendantMethodRefs recursively finds usages of methodName stored under descendant
// class names (e.g. ChildClass::methodName), to account for $this->method() calls that are
// indexed under the enclosing class rather than the declaring class.
func collectDescendantMethodRefs(idx *indexer.Indexer, className, methodName string, visited map[string]struct{}) []store.UsageInfo {
	if visited == nil {
		visited = make(map[string]struct{})
	}
	if _, ok := visited[className]; ok {
		return nil
	}
	visited[className] = struct{}{}

	children, err := idx.FindChildren(className)
	if err != nil || len(children) == 0 {
		return nil
	}

	var refs []store.UsageInfo
	for _, child := range children {
		childRefs, err := idx.FindReferences(child.Name + "::" + methodName)
		if err == nil {
			refs = append(refs, childRefs...)
		}
		refs = append(refs, collectDescendantMethodRefs(idx, child.Name, methodName, visited)...)
	}
	return refs
}
