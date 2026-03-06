package server

import (
	"fmt"
	"os"
	"path/filepath"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func URIToPath(uri string) (string, error) {
	if len(uri) >= 7 && uri[:7] == "file://" {
		return uri[7:], nil
	}
	return uri, nil
}

func PathToURI(path string) string {
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
	}
	return "file://" + path
}

func GetRootPath(params *protocol.InitializeParams) (string, error) {
	if params.RootURI != nil {
		return URIToPath(*params.RootURI)
	}
	if params.RootPath != nil {
		return *params.RootPath, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get working directory: %w", err)
	}
	return wd, nil
}

func PointToOffset(content []byte, line int, character int) int {
	if line < 0 || character < 0 {
		return -1
	}

	currentLine := 0
	idx := 0
	for idx < len(content) {
		if currentLine == line {
			break
		}
		if content[idx] == '\n' {
			currentLine++
		}
		idx++
	}

	if currentLine != line {
		return -1
	}

	if idx+character > len(content) {
		return -1
	}

	return idx + character
}

func ShortSymbolName(fullName string) string {
	for i := len(fullName) - 1; i >= 0; i-- {
		if fullName[i] == '\\' {
			return fullName[i+1:]
		}
	}
	return fullName
}

func NamespaceOf(fullName string) string {
	for i := len(fullName) - 1; i >= 0; i-- {
		if fullName[i] == '\\' {
			return fullName[:i]
		}
	}
	return ""
}
