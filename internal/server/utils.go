package server

func PointToOffset(content []byte, line, character int) int {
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
