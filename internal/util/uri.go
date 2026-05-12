// Package util provides utility functions for the PHP LSP server.
//
// It includes helpers for:
//   - URI to file path conversion (cross-platform)
//   - File path to URI conversion
//   - Offset to line/column conversion
//   - Line/column to offset conversion
//
// These utilities handle platform-specific path separators and URI schemes
// to ensure consistent behavior across Windows, macOS, and Linux.
package util

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/errors"
)

func URIToPath(uri protocol.DocumentUri) (string, error) {
	uriStr := uri
	if !strings.HasPrefix(uriStr, "file://") {
		return "", errors.Wrap("URIToPath", fmt.Errorf("%w: %s", errors.ErrInvalidURI, uriStr))
	}

	parsed, err := url.Parse(uriStr)
	if err != nil {
		return "", errors.Wrap("URIToPath", fmt.Errorf("%w: %v", errors.ErrInvalidURI, err))
	}

	path := parsed.Path
	if runtime.GOOS == "windows" && isWindowsPath(path) {
		path = strings.TrimPrefix(path, "/")
		path = filepath.FromSlash(path)
	}

	return path, nil
}

// isWindowsPath reports whether path (as extracted from a file URI) looks like
// a Windows absolute path: /C:/... where C is a drive letter.
func isWindowsPath(path string) bool {
	return len(path) > 2 && path[0] == '/' && path[2] == ':'
}

func PathToURI(path string) protocol.DocumentUri {
	if runtime.GOOS == "windows" && len(path) > 1 && path[1] == ':' {
		path = "/" + filepath.ToSlash(path)
	}
	return "file://" + path
}

func PointToOffset(content []byte, line, col int) int {
	if len(content) == 0 {
		return 0
	}

	currentLine := 0
	currentCol := 0

	for i := 0; i < len(content); i++ {
		if currentLine == line && currentCol == col {
			return i
		}
		if content[i] == '\n' {
			currentLine++
			currentCol = 0
		} else {
			currentCol++
		}
	}

	if currentLine == line && currentCol == col {
		return len(content)
	}

	return -1
}

func OffsetToPoint(content []byte, offset int) (line, col int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}

	before := content[:offset]
	line = strings.Count(string(before), "\n")
	col = offset

	if lastNL := strings.LastIndex(string(before), "\n"); lastNL >= 0 {
		col = offset - lastNL - 1
	}

	return line, col
}
