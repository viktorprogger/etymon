package analysis

import (
	"sort"

	treesitter "github.com/tree-sitter/go-tree-sitter"
)

// collectedFunctionCall is one raw function-call name span captured during the
// resolver walk. Candidate proof is deferred until the walk finishes so spans
// can be placed in standalone preorder even though custom resolver walkers
// visit some regions in a different order.
type collectedFunctionCall struct {
	callStart, callEnd uint32
	start, end         uint32
	raw                string
	name               string
}

// functionCallCollector collects function-call name spans during one resolver
// walk and proves their candidates afterwards. It is created per Pass 2 call
// and never retained by the document.
type functionCallCollector struct {
	doc                  *Document
	lookup               TypeLookup
	declarationLookup    FunctionDeclarationLookup
	hasDeclarationLookup bool
	spans                []collectedFunctionCall
}

func newFunctionCallCollector(doc *Document, lookup TypeLookup) *functionCallCollector {
	collector := &functionCallCollector{
		doc:    doc,
		lookup: lookup,
	}
	collector.declarationLookup, collector.hasDeclarationLookup = lookup.(FunctionDeclarationLookup)
	return collector
}

// recordNode records a function-call name span when the visited node is a
// function_call_expression whose function field is a name, qualified name or
// relative name. The resolver passes its already-fetched numeric kind ID.
func (c *functionCallCollector) recordNode(n *treesitter.Node, kindID uint16) {
	if n == nil || kindID != kindIDFunctionCallExpression {
		return
	}
	fn := childByFieldID(n, fieldIDFunction)
	if fn == nil {
		return
	}
	fnKindID := fn.KindId()
	if fnKindID != kindIDName && fnKindID != kindIDQualifiedName && fnKindID != kindIDRelativeName {
		return
	}
	c.spans = append(c.spans, collectedFunctionCall{
		callStart: uint32(n.StartByte()),  //nolint:gosec // tree-sitter positions are non-negative
		callEnd:   uint32(n.EndByte()),    //nolint:gosec // tree-sitter positions are non-negative
		start:     uint32(fn.StartByte()), //nolint:gosec // tree-sitter positions are non-negative
		end:       uint32(fn.EndByte()),   //nolint:gosec // tree-sitter positions are non-negative
		raw:       nodeText(fn, c.doc.Content),
	})
}

// walkSubtree scans a subtree the resolver's custom walkers do not visit.
func (c *functionCallCollector) walkSubtree(n *treesitter.Node) {
	if n == nil {
		return
	}
	kindID := n.KindId()
	c.recordNode(n, kindID)
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		c.walkSubtree(n.NamedChild(i))
	}
}

// resolveSpans restores standalone preorder and proves each span's first
// candidate using the same lookup capability contract as
// ResolveFunctionCallUsages.
func (c *functionCallCollector) resolveSpans() {
	if len(c.spans) > 1 {
		sort.SliceStable(c.spans, func(i, j int) bool {
			a, b := &c.spans[i], &c.spans[j]
			if a.callStart != b.callStart {
				return a.callStart < b.callStart
			}
			if a.callEnd != b.callEnd {
				return a.callEnd > b.callEnd
			}
			if a.start != b.start {
				return a.start < b.start
			}
			if a.end != b.end {
				return a.end > b.end
			}
			return false
		})
	}
	contexts := phpDocNamespaceContextsFromDoc(c.doc)
	for i := range c.spans {
		span := &c.spans[i]
		callInfo := phpDocNamespaceContextAt(contexts, int(span.start))
		for _, candidate := range FunctionCallCandidates(callInfo, span.raw) {
			proven := false
			if c.hasDeclarationLookup {
				proven = c.declarationLookup.FunctionExists(candidate)
			} else {
				// Legacy lookups lack declaration-only capability; retain the
				// historical return-type fallback.
				_, proven = c.lookup.FunctionReturnType(candidate)
			}
			if proven {
				span.name = candidate
				break
			}
		}
	}
}

// apply rewrites or drops usage symbols covered by the collected spans,
// matching the sequential ResolveFunctionCallUsages loop exactly.
func (c *functionCallCollector) apply(symbols []Symbol) []Symbol {
	out := make([]Symbol, 0, len(symbols))
	for _, symbol := range symbols {
		if symbol.Kind == SymbolKindUsage {
			for _, span := range c.spans {
				if symbol.Range.StartByte >= span.start && symbol.Range.EndByte <= span.end {
					if span.name == "" {
						goto dropUsage
					}
					symbol.Name = span.name
					break
				}
			}
		}
		out = append(out, symbol)
		continue
	dropUsage:
	}
	return out
}
