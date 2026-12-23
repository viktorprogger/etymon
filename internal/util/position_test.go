package util

import "testing"

func TestUTF16ColumnConversions(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		character int // UTF-16 units
		wantByte  int
	}{
		{"ascii", "hello", 3, 3},
		{"cyrillic one unit per rune", "привет", 3, 6},
		{"emoji is two units", "a😀b", 1, 1},
		{"after emoji", "a😀b", 3, 5},
		{"inside surrogate pair clamps", "a😀b", 2, 1},
		{"past the line clamps", "abc", 99, 3},
		{"zero", "abc", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UTF16ColumnToByte([]byte(tt.line), tt.character); got != tt.wantByte {
				t.Fatalf("UTF16ColumnToByte(%q, %d) = %d, want %d", tt.line, tt.character, got, tt.wantByte)
			}
		})
	}
}

func TestLSPAndBytePositionsRoundTrip(t *testing.T) {
	content := []byte("<?php\n// привет 😀 мир $value = 1;\n")
	// Byte position of "$value" on line 1 (0-based), after the multibyte prefix.
	byteCol := len("// привет 😀 мир ")
	line, character := BytePositionToLSP(content, 1, byteCol)
	if line != 1 {
		t.Fatalf("line = %d, want 1", line)
	}
	if character >= byteCol {
		t.Fatalf("UTF-16 character %d must be smaller than byte column %d", character, byteCol)
	}
	gotLine, gotByte := LSPToBytePosition(content, line, character)
	if gotLine != 1 || gotByte != byteCol {
		t.Fatalf("round trip = %d:%d, want 1:%d", gotLine, gotByte, byteCol)
	}

	offset := LSPToOffset(content, 1, character)
	if got := string(content[offset : offset+len("$value")]); got != "$value" {
		t.Fatalf("offset %d points at %q, want $value", offset, got)
	}
	backLine, backChar := OffsetToLSP(content, offset)
	if backLine != line || backChar != character {
		t.Fatalf("OffsetToLSP = %d:%d, want %d:%d", backLine, backChar, line, character)
	}

	if got := LSPToOffset(content, 99, 0); got != -1 {
		t.Fatalf("LSPToOffset on a missing line = %d, want -1", got)
	}
}
