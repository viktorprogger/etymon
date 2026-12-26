package analysis

import (
	"bytes"
	"testing"
)

func TestParserLeadingBackslashOpenTagEnd(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		pos      int
		wantEnd  int
		wantOkay bool
	}{
		{
			name:     "php open tag",
			src:      "<?php",
			pos:      0,
			wantEnd:  5,
			wantOkay: true,
		},
		{
			name:     "uppercase php open tag",
			src:      "<?PHP",
			pos:      0,
			wantEnd:  5,
			wantOkay: true,
		},
		{
			name:     "mixed case php open tag",
			src:      "<?Php",
			pos:      0,
			wantEnd:  5,
			wantOkay: true,
		},
		{
			name:     "php open tag followed by whitespace",
			src:      "<?php\nuse A;",
			pos:      0,
			wantEnd:  5,
			wantOkay: true,
		},
		{
			name:     "php open tag after html",
			src:      "<html><?php",
			pos:      6,
			wantEnd:  11,
			wantOkay: true,
		},
		{
			name:     "echo open tag",
			src:      "<?= $x ?>",
			pos:      0,
			wantEnd:  3,
			wantOkay: true,
		},
		{
			name:     "bare short open tag",
			src:      "<?",
			pos:      0,
			wantEnd:  2,
			wantOkay: true,
		},
		{
			name:     "bare short open tag followed by newline",
			src:      "<?\nuse A;",
			pos:      0,
			wantEnd:  2,
			wantOkay: true,
		},
		{
			name:     "xml processing instruction is not php",
			src:      "<?xml version=\"1.0\"?>",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "xml prefix followed by whitespace is not php",
			src:      "<?xml?>",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "php prefix inside longer identifier is not php",
			src:      "<?phpfoo",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "truncated php prefix is not php",
			src:      "<?ph",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "no open tag",
			src:      "use \\A\\{B};",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "angle bracket only",
			src:      "<",
			pos:      0,
			wantEnd:  0,
			wantOkay: false,
		},
		{
			name:     "position past end",
			src:      "<?php",
			pos:      6,
			wantEnd:  0,
			wantOkay: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			gotEnd, gotOkay := phpOpenTagEnd(src, tc.pos, len(src))
			if gotOkay != tc.wantOkay || gotEnd != tc.wantEnd {
				t.Fatalf("phpOpenTagEnd(%q, %d, %d) = (%d, %t), want (%d, %t)",
					tc.src, tc.pos, len(src), gotEnd, gotOkay, tc.wantEnd, tc.wantOkay)
			}
		})
	}
}

func TestParserLeadingBackslashGroupUseScannerCases(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		wantRanges [][2]int
	}{
		{
			name: "comment before close tag and html fake use ignored",
			src:  "<?php\nuse \\A\\{B} /* c */ ?>\n<p>use \\C\\{D};</p>",
			wantRanges: [][2]int{
				{10, 11},
			},
		},
		{
			name: "short tag php block",
			src:  "<?\nuse \\App\\{Bar};\n?>",
			wantRanges: [][2]int{
				{7, 8},
			},
		},
		{
			name: "xml processing instruction stays html and later php block is recovered",
			src:  "<?xml version=\"1.0\"?>\n<p>use \\Fake\\{Nope};</p>\n<?php use \\App\\{Real};",
			wantRanges: [][2]int{
				{57, 58},
			},
		},
		{
			name: "multiple blocks with comments and echo tag",
			src:  "<?php\nuse \\A\\{B} /* c */ ?>\n<p>use \\Fake\\{X};</p>\n<?=\nuse \\C\\{D} /* d */ ?>\n",
			wantRanges: [][2]int{
				{10, 11},
				{58, 59},
			},
		},
		{
			name:       "no php open tag yields no ranges",
			src:        "plain text use \\A\\{B};",
			wantRanges: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			original := append([]byte(nil), src...)

			ranges := scanLeadingBackslashGroupUses(src, 0, len(src))
			if len(ranges) != len(tc.wantRanges) {
				t.Fatalf("expected %d range(s) %v, got %d: %v",
					len(tc.wantRanges), tc.wantRanges, len(ranges), ranges)
			}
			for i, want := range tc.wantRanges {
				if ranges[i] != want {
					t.Fatalf("range %d: expected %v, got %v", i, want, ranges[i])
				}
				if got := string(src[ranges[i][0]:ranges[i][1]]); got != "\\" {
					t.Fatalf("range %d: expected leading backslash, got %q", i, got)
				}
			}
			if !bytes.Equal(src, original) {
				t.Fatalf("scanLeadingBackslashGroupUses mutated input:\n got %q\nwant %q", src, original)
			}
		})
	}
}
