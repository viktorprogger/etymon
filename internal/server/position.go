package server

import (
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// positionConverter translates between LSP positions (UTF-16 columns, 0-based
// lines) and the byte-based positions used by the index and the analysis
// package. File content is cached for the duration of one request.
type positionConverter struct {
	server   *Server
	contents map[string][]byte
	missing  map[string]bool
}

func newPositionConverter(s *Server) *positionConverter {
	return &positionConverter{
		server:   s,
		contents: make(map[string][]byte),
		missing:  make(map[string]bool),
	}
}

// content returns the file content, or nil when it cannot be read.
func (c *positionConverter) content(path string) []byte {
	if content, ok := c.contents[path]; ok {
		return content
	}
	if c.missing[path] {
		return nil
	}
	content, err := c.server.getFileContent(path)
	if err != nil {
		c.missing[path] = true
		return nil
	}
	c.contents[path] = content
	return content
}

// toBytePosition decodes a client position into a byte position.
func (c *positionConverter) toBytePosition(path string, pos protocol.Position) (int, int) {
	content := c.content(path)
	if content == nil {
		return int(pos.Line), int(pos.Character)
	}
	return util.LSPToBytePosition(content, int(pos.Line), int(pos.Character))
}

// toLSP encodes a byte position as a client position.
func (c *positionConverter) toLSP(path string, line, col int) protocol.Position {
	content := c.content(path)
	if content == nil {
		return protocol.Position{Line: uint32(line), Character: uint32(col)} //nolint:gosec // positions are non-negative
	}
	lspLine, lspChar := util.BytePositionToLSP(content, line, col)
	return protocol.Position{Line: uint32(lspLine), Character: uint32(lspChar)} //nolint:gosec // positions are non-negative
}

// rangeToLSP re-encodes a byte-based range in path.
func (c *positionConverter) rangeToLSP(path string, r protocol.Range) protocol.Range {
	sl, sc := int(r.Start.Line), int(r.Start.Character)
	el, ec := int(r.End.Line), int(r.End.Character)
	content := c.content(path)
	if content == nil {
		return r
	}
	sl, sc = util.BytePositionToLSP(content, sl, sc)
	el, ec = util.BytePositionToLSP(content, el, ec)
	return protocol.Range{
		Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // positions are non-negative
		End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // positions are non-negative
	}
}

// storedRange encodes a stored range: 1-based line, 0-based byte columns.
func (c *positionConverter) storedRange(path string, line, col, endLine, endCol int) protocol.Range {
	return protocol.Range{
		Start: c.toLSP(path, line-1, col),
		End:   c.toLSP(path, endLine-1, endCol),
	}
}

// offsetRange encodes a byte offset range in path.
func (c *positionConverter) offsetRange(path string, start, end int) protocol.Range {
	content := c.content(path)
	if content == nil {
		return protocol.Range{}
	}
	sl, sc := util.OffsetToLSP(content, start)
	el, ec := util.OffsetToLSP(content, end)
	return protocol.Range{
		Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // positions are non-negative
		End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // positions are non-negative
	}
}
