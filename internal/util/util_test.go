package util

import (
	"path/filepath"
	"testing"
)

func TestURIToPath(t *testing.T) {
	tests := []struct {
		name     string
		uri      string
		expected string
		wantErr  bool
	}{
		{
			name:     "valid file URI",
			uri:      "file:///home/user/project/file.php",
			expected: filepath.FromSlash("/home/user/project/file.php"),
			wantErr:  false,
		},
		{
			name:     "file URI with spaces",
			uri:      "file:///home/user/my%20project/file.php",
			expected: filepath.FromSlash("/home/user/my project/file.php"),
			wantErr:  false,
		},
		{
			name:     "empty URI",
			uri:      "",
			expected: "",
			wantErr:  true,
		},
		{
			name:     "non-file URI",
			uri:      "http://example.com/file.php",
			expected: "",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := URIToPath(tt.uri)
			if (err != nil) != tt.wantErr {
				t.Errorf("URIToPath() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.expected {
				t.Errorf("URIToPath() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestPathToURI(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected string
	}{
		{
			name:     "absolute path",
			path:     filepath.FromSlash("/home/user/project/file.php"),
			expected: "file:///home/user/project/file.php",
		},
		{
			name:     "path with spaces",
			path:     filepath.FromSlash("/home/user/my project/file.php"),
			expected: "file:///home/user/my%20project/file.php",
		},
		{
			name:     "empty path",
			path:     "",
			expected: "file://",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PathToURI(tt.path)
			if got != tt.expected {
				t.Errorf("PathToURI() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestOffsetToPoint(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		offset   int
		wantLine int
		wantChar int
	}{
		{
			name:     "start of file",
			content:  "hello\nworld",
			offset:   0,
			wantLine: 0,
			wantChar: 0,
		},
		{
			name:     "second line",
			content:  "hello\nworld",
			offset:   6,
			wantLine: 1,
			wantChar: 0,
		},
		{
			name:     "middle of second line",
			content:  "hello\nworld",
			offset:   8,
			wantLine: 1,
			wantChar: 2,
		},
		{
			name:     "end of file",
			content:  "hello\nworld",
			offset:   11,
			wantLine: 1,
			wantChar: 5,
		},
		{
			name:     "empty content",
			content:  "",
			offset:   0,
			wantLine: 0,
			wantChar: 0,
		},
		{
			name:     "negative offset",
			content:  "hello\nworld",
			offset:   -5,
			wantLine: 0,
			wantChar: 0,
		},
		{
			name:     "offset beyond content",
			content:  "hello",
			offset:   100,
			wantLine: 0,
			wantChar: 5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line, char := OffsetToPoint([]byte(tt.content), tt.offset)
			if line != tt.wantLine {
				t.Errorf("OffsetToPoint() line = %v, want %v", line, tt.wantLine)
			}
			if char != tt.wantChar {
				t.Errorf("OffsetToPoint() char = %v, want %v", char, tt.wantChar)
			}
		})
	}
}

func TestPointToOffset(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		line       int
		char       int
		wantOffset int
	}{
		{
			name:       "start of file",
			content:    "hello\nworld",
			line:       0,
			char:       0,
			wantOffset: 0,
		},
		{
			name:       "start of second line",
			content:    "hello\nworld",
			line:       1,
			char:       0,
			wantOffset: 6,
		},
		{
			name:       "middle of second line",
			content:    "hello\nworld",
			line:       1,
			char:       2,
			wantOffset: 8,
		},
		{
			name:       "end of file",
			content:    "hello\nworld",
			line:       1,
			char:       5,
			wantOffset: 11,
		},
		{
			name:       "empty content",
			content:    "",
			line:       0,
			char:       0,
			wantOffset: 0,
		},
		{
			name:       "position beyond content",
			content:    "hello",
			line:       10,
			char:       10,
			wantOffset: -1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PointToOffset([]byte(tt.content), tt.line, tt.char)
			if got != tt.wantOffset {
				t.Errorf("PointToOffset() = %v, want %v", got, tt.wantOffset)
			}
		})
	}
}
