package server

import (
	"sync"

	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

const typeComplexityDiagnosticMessage = "PHPDoc type is too complex: expansion exceeded the type complexity budget; this expression falls back conservatively to unknown."

// openDocumentDiagnostics tracks one open LSP document for diagnostics lifecycle
// handling. It records the URI, its workspace path (when convertible), and the
// current document version so republished diagnostics can carry the matching
// version.
type openDocumentDiagnostics struct {
	uri        protocol.DocumentUri
	path       string
	version    protocol.UInteger
	hasVersion bool
}

// documentDiagnostics tracks currently open documents under its own mutex so
// diagnostics state never races with document lifecycle events. Locking is
// limited to map access; analysis and LSP notifications always run without the
// lock held.
type documentDiagnostics struct {
	mu   sync.Mutex
	open map[protocol.DocumentUri]openDocumentDiagnostics
}

func newDocumentDiagnostics() *documentDiagnostics {
	return &documentDiagnostics{
		open: make(map[protocol.DocumentUri]openDocumentDiagnostics),
	}
}

func (s *Server) diagnosticsTracker() *documentDiagnostics {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.diagnostics == nil {
		s.diagnostics = newDocumentDiagnostics()
	}
	return s.diagnostics
}

func diagnosticVersion(version protocol.Integer) *protocol.UInteger {
	if version < 0 {
		return nil
	}
	converted := protocol.UInteger(version) //nolint:gosec // LSP document versions are non-negative
	return &converted
}

func openDocumentVersionPointer(info openDocumentDiagnostics) *protocol.UInteger {
	if !info.hasVersion {
		return nil
	}
	version := info.version
	return &version
}

func (d *documentDiagnostics) set(uri protocol.DocumentUri, path string, version protocol.Integer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open == nil {
		d.open = make(map[protocol.DocumentUri]openDocumentDiagnostics)
	}
	info := openDocumentDiagnostics{uri: uri, path: path}
	if version >= 0 {
		info.version = protocol.UInteger(version) //nolint:gosec // LSP document versions are non-negative
		info.hasVersion = true
	}
	d.open[uri] = info
}

func (d *documentDiagnostics) update(uri protocol.DocumentUri, path string, version protocol.Integer) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, ok := d.open[uri]
	if !ok {
		return false
	}
	if path != "" {
		info.path = path
	}
	if version >= 0 {
		info.version = protocol.UInteger(version) //nolint:gosec // LSP document versions are non-negative
		info.hasVersion = true
	}
	d.open[uri] = info
	return true
}

func (d *documentDiagnostics) get(uri protocol.DocumentUri) (openDocumentDiagnostics, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, ok := d.open[uri]
	return info, ok
}

func (d *documentDiagnostics) remove(uri protocol.DocumentUri) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.open, uri)
}

// documentsUnderRemovedRoots returns open documents whose path lives under one
// of removedRoots and is not covered by any remaining workspace root. Tracking
// is intentionally preserved: a still-open document can keep receiving
// diagnostics updates (or be closed) after its root was removed.
func (d *documentDiagnostics) documentsUnderRemovedRoots(removedRoots, remainingRoots []string) []openDocumentDiagnostics {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(removedRoots) == 0 || len(d.open) == 0 {
		return nil
	}
	var affected []openDocumentDiagnostics
	for _, info := range d.open {
		if info.path == "" || !pathWithinAnyRoot(info.path, removedRoots) {
			continue
		}
		if pathWithinAnyRoot(info.path, remainingRoots) {
			continue
		}
		affected = append(affected, info)
	}
	return affected
}

// pathWithinAnyRoot reports whether path is contained by any non-empty root,
// using the boundary-safe containment test so sibling prefixes do not match.
func pathWithinAnyRoot(path string, roots []string) bool {
	for _, root := range roots {
		if root != "" && fileWithinRoot(root, path) {
			return true
		}
	}
	return false
}

// handleDidOpenDiagnostics records the newly opened document and publishes its
// current type-complexity diagnostics.
func (s *Server) handleDidOpenDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri, path string, version protocol.Integer, content []byte) {
	if tracker := s.diagnosticsTracker(); tracker != nil {
		tracker.set(uri, path, version)
	}
	s.publishDocumentTypeDiagnostics(ctx, uri, diagnosticVersion(version), content)
}

// handleDidChangeDiagnostics updates the version of an open document and
// republishes its diagnostics. Changes for documents that are not tracked as
// open do not publish diagnostics.
func (s *Server) handleDidChangeDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri, path string, version protocol.Integer, content []byte) {
	tracker := s.diagnosticsTracker()
	if tracker == nil || !tracker.update(uri, path, version) {
		return
	}
	s.publishDocumentTypeDiagnostics(ctx, uri, diagnosticVersion(version), content)
}

func (s *Server) handleDidSaveDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri, path string, content []byte) {
	tracker := s.diagnosticsTracker()
	if tracker == nil || !tracker.update(uri, path, -1) {
		return
	}
	info, ok := tracker.get(uri)
	if !ok {
		return
	}
	s.publishDocumentDiagnostics(ctx, uri, openDocumentVersionPointer(info), typeComplexityDiagnostics(content))
}

// handleDidCloseDiagnostics drops open-document tracking and clears diagnostics
// for the closed document.
func (s *Server) handleDidCloseDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri) {
	if tracker := s.diagnosticsTracker(); tracker != nil {
		tracker.remove(uri)
	}
	s.publishDocumentDiagnostics(ctx, uri, nil, nil)
}

// clearDocumentDiagnosticsForRemovedRoots clears diagnostics once for open
// documents that belonged to a removed workspace root and are not covered by a
// remaining root. Open-document tracking is preserved so later didChange and
// didClose events still manage those documents.
func (s *Server) clearDocumentDiagnosticsForRemovedRoots(ctx *glsp.Context, removedRoots, remainingRoots []string) {
	tracker := s.diagnosticsTracker()
	if tracker == nil {
		return
	}
	for _, info := range tracker.documentsUnderRemovedRoots(removedRoots, remainingRoots) {
		s.publishDocumentDiagnostics(ctx, info.uri, openDocumentVersionPointer(info), nil)
	}
}

func (s *Server) publishDocumentTypeDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri, version *protocol.UInteger, content []byte) {
	s.publishDocumentDiagnostics(ctx, uri, version, typeComplexityDiagnostics(content))
}

func (s *Server) publishDocumentDiagnostics(ctx *glsp.Context, uri protocol.DocumentUri, version *protocol.UInteger, diagnostics []protocol.Diagnostic) {
	notifyCtx := s.diagnosticsNotifyContext(ctx)
	if notifyCtx == nil || notifyCtx.Notify == nil {
		return
	}
	if diagnostics == nil {
		diagnostics = []protocol.Diagnostic{}
	}
	notifyCtx.Notify(protocol.ServerTextDocumentPublishDiagnostics, protocol.PublishDiagnosticsParams{
		URI:         uri,
		Version:     version,
		Diagnostics: diagnostics,
	})
}

func (s *Server) diagnosticsNotifyContext(ctx *glsp.Context) *glsp.Context {
	if ctx != nil && ctx.Notify != nil {
		return ctx
	}
	if s == nil {
		return nil
	}
	stored := s.GetContext()
	if stored != nil && stored.Notify != nil {
		return stored
	}
	return nil
}

// typeComplexityDiagnostics reports Warning diagnostics over the exact PHPDoc
// type-expression spans whose bounded analysis overflowed the expansion budget.
// Normal, unsupported, and malformed types that do not exceed the budget do not
// produce diagnostics.
func typeComplexityDiagnostics(content []byte) []protocol.Diagnostic {
	if len(content) == 0 {
		return nil
	}
	ranges := analysis.FindPhpDocTypeRanges(content)
	if len(ranges) == 0 {
		return nil
	}

	// Resolve each PHPDoc span in the namespace and alias context of its own
	// enclosing namespace block so aliases never leak across blocks.
	contexts := analysis.ExtractNamespaceContexts(content)

	diagnostics := make([]protocol.Diagnostic, 0, len(ranges))
	for _, span := range ranges {
		if span.Start < 0 || span.Start >= span.End || span.End > len(content) {
			continue
		}
		typeText := string(content[span.Start:span.End])
		ns := analysis.NamespaceContextInfoAt(contexts, span.Start)
		if _, overflowed := analysis.ParseTypeExprStatus(typeText, ns, ""); !overflowed {
			continue
		}
		startLine, startChar := util.OffsetToLSP(content, span.Start)
		endLine, endChar := util.OffsetToLSP(content, span.End)
		severity := protocol.DiagnosticSeverityWarning
		diagnostics = append(diagnostics, protocol.Diagnostic{
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(startLine), //nolint:gosec // converted positions are non-negative
					Character: uint32(startChar), //nolint:gosec // converted positions are non-negative
				},
				End: protocol.Position{
					Line:      uint32(endLine), //nolint:gosec // converted positions are non-negative
					Character: uint32(endChar), //nolint:gosec // converted positions are non-negative
				},
			},
			Severity: &severity,
			Source:   StringPtr("php-etymon"),
			Message:  typeComplexityDiagnosticMessage,
		})
	}
	return diagnostics
}
