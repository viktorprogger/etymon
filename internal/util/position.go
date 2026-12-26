package util

import (
	"bytes"
	"unicode/utf8"
)

// LSP position encoding
//
// The LSP default is UTF-16 code units per line, while the index and every
// internal offset are byte based. Conversion happens only at the protocol
// boundary: incoming positions are decoded here, outgoing ranges are encoded
// here.

// LineBytes returns the content of a 0-based line without its newline.
// It returns nil for an out-of-range line.
func LineBytes(content []byte, line int) []byte {
	if line < 0 {
		return nil
	}
	start := 0
	for l := 0; l < line; l++ {
		next := bytes.IndexByte(content[start:], '\n')
		if next < 0 {
			return nil
		}
		start += next + 1
	}
	end := start
	for end < len(content) && content[end] != '\n' {
		end++
	}
	return content[start:end]
}

// UTF16ColumnToByte converts an LSP character offset (UTF-16 code units) on
// one line to a byte column. A position inside a surrogate pair clamps to the
// start of its rune; a position past the line clamps to the line length.
func UTF16ColumnToByte(line []byte, character int) int {
	if character <= 0 {
		return 0
	}
	units := 0
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRune(line[i:])
		width := 1
		if r >= 0x10000 {
			width = 2
		}
		if units+width > character {
			return i
		}
		units += width
		i += size
	}
	return len(line)
}

// ByteColumnToUTF16 converts a byte column on one line to UTF-16 code units.
// A column inside a rune clamps to the start of that rune.
func ByteColumnToUTF16(line []byte, col int) int {
	if col <= 0 {
		return 0
	}
	if col > len(line) {
		col = len(line)
	}
	units := 0
	for i := 0; i < col; {
		r, size := utf8.DecodeRune(line[i:])
		if i+size > col {
			break
		}
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		i += size
	}
	return units
}

// LSPToBytePosition converts an LSP position (0-based line, UTF-16 character)
// to a byte position (0-based line, byte column).
func LSPToBytePosition(content []byte, line, character int) (int, int) {
	return line, UTF16ColumnToByte(LineBytes(content, line), character)
}

// BytePositionToLSP converts a byte position (0-based line, byte column) to an
// LSP position (0-based line, UTF-16 character).
func BytePositionToLSP(content []byte, line, col int) (int, int) {
	return line, ByteColumnToUTF16(LineBytes(content, line), col)
}

// LSPToOffset converts an LSP position to a byte offset, or -1 when the line
// does not exist.
func LSPToOffset(content []byte, line, character int) int {
	if LineBytes(content, line) == nil {
		return -1
	}
	byteLine, byteCol := LSPToBytePosition(content, line, character)
	return PointToOffset(content, byteLine, byteCol)
}

// OffsetToLSP converts a byte offset to an LSP position.
func OffsetToLSP(content []byte, offset int) (int, int) {
	line, col := OffsetToPoint(content, offset)
	return BytePositionToLSP(content, line, col)
}
