package server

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
