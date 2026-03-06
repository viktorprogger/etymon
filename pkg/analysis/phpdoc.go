package analysis

import (
	"bytes"
	"strings"
)

type PhpDocEdit struct {
	Start int
	End   int
	Text  string
}

func FindPhpDocEditsForSymbol(content []byte, oldFullName string, newFullName string) []PhpDocEdit {
	oldFullName = strings.TrimPrefix(strings.TrimSpace(oldFullName), "\\")
	newFullName = strings.TrimPrefix(strings.TrimSpace(newFullName), "\\")
	if len(content) == 0 || oldFullName == "" || newFullName == "" {
		return nil
	}

	info := ExtractNamespaceAndAliases(content)
	fileNS := ""
	aliases := map[string]string{}
	if info != nil {
		fileNS = strings.Trim(strings.TrimSpace(info.Namespace), "\\")
		for k, v := range info.Aliases {
			aliases[k] = strings.TrimPrefix(strings.TrimSpace(v), "\\")
		}
	}

	shortSymbolName := func(fullName string) string {
		if i := strings.LastIndex(fullName, "\\"); i >= 0 {
			return fullName[i+1:]
		}
		return fullName
	}
	namespaceOf := func(fullName string) string {
		if i := strings.LastIndex(fullName, "\\"); i >= 0 {
			return fullName[:i]
		}
		return ""
	}

	oldShort := shortSymbolName(oldFullName)
	newShort := shortSymbolName(newFullName)
	oldNS := namespaceOf(oldFullName)

	resolvableShort := func(tok string) bool {
		if tok != oldShort {
			return false
		}
		if strings.TrimSpace(fileNS) == strings.TrimSpace(oldNS) {
			return true
		}
		if resolved, ok := aliases[tok]; ok {
			if resolved == oldFullName {
				return true
			}
		}
		return false
	}

	return findPhpDocEdits(content, func(typeText string) (string, bool) {
		// Replace fully-qualified token
		trimTok := strings.TrimPrefix(typeText, "\\")
		if strings.Contains(trimTok, "\\") {
			if trimTok == oldFullName {
				repl := newFullName
				if strings.HasPrefix(typeText, "\\") {
					repl = "\\" + repl
				}
				return repl, true
			}
			return "", false
		}
		// Replace short token if resolvable
		if typeText == oldShort && resolvableShort(typeText) {
			if oldShort == newShort {
				return "", false
			}
			return newShort, true
		}
		return "", false
	})
}

func FindPhpDocEditsForNamespaceBase(content []byte, oldBase string, newBase string) []PhpDocEdit {
	oldBase = strings.TrimPrefix(strings.TrimSpace(oldBase), "\\")
	newBase = strings.TrimPrefix(strings.TrimSpace(newBase), "\\")
	if len(content) == 0 || oldBase == "" || newBase == "" {
		return nil
	}

	return findPhpDocEdits(content, func(typeText string) (string, bool) {
		if !strings.HasPrefix(typeText, "\\") {
			return "", false
		}
		trimTok := strings.TrimPrefix(typeText, "\\")
		if trimTok == oldBase {
			repl := "\\" + newBase
			return repl, true
		}
		if strings.HasPrefix(trimTok, oldBase+"\\") {
			repl := "\\" + newBase + strings.TrimPrefix(trimTok, oldBase)
			return repl, true
		}
		return "", false
	})
}

func FindPhpDocEditsForFullyQualifiedSymbolReplacement(content []byte, oldFullName string, replacement string) []PhpDocEdit {
	oldFullName = strings.TrimPrefix(strings.TrimSpace(oldFullName), "\\")
	replacement = strings.TrimSpace(replacement)
	if len(content) == 0 || oldFullName == "" || replacement == "" {
		return nil
	}

	return findPhpDocEdits(content, func(typeText string) (string, bool) {
		trimTok := strings.TrimPrefix(typeText, "\\")
		if !strings.Contains(trimTok, "\\") {
			return "", false
		}
		if trimTok != oldFullName {
			return "", false
		}
		return replacement, true
	})
}

func PhpDocHasResolvableShortTypeReference(content []byte, fullName string) bool {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return false
	}

	info := ExtractNamespaceAndAliases(content)
	fileNS := ""
	aliases := map[string]string{}
	if info != nil {
		fileNS = strings.Trim(strings.TrimSpace(info.Namespace), "\\")
		for k, v := range info.Aliases {
			aliases[k] = strings.TrimPrefix(strings.TrimSpace(v), "\\")
		}
	}

	shortSymbolName := func(name string) string {
		if i := strings.LastIndex(name, "\\"); i >= 0 {
			return name[i+1:]
		}
		return name
	}
	namespaceOf := func(name string) string {
		if i := strings.LastIndex(name, "\\"); i >= 0 {
			return name[:i]
		}
		return ""
	}

	short := shortSymbolName(fullName)
	oldNS := namespaceOf(fullName)
	resolvableShort := func(tok string) bool {
		if tok != short {
			return false
		}
		if strings.TrimSpace(fileNS) == strings.TrimSpace(oldNS) {
			return true
		}
		if resolved, ok := aliases[tok]; ok {
			return resolved == fullName
		}
		return false
	}

	edits := findPhpDocEdits(content, func(typeText string) (string, bool) {
		if typeText == short && resolvableShort(typeText) {
			return typeText, true
		}
		return "", false
	})
	return len(edits) > 0
}

func PhpDocHasTypeReference(content []byte, fullName string) bool {
	fullName = strings.TrimPrefix(strings.TrimSpace(fullName), "\\")
	if len(content) == 0 || fullName == "" {
		return false
	}

	// Fully-qualified refs are always resolvable.
	fqnEdits := findPhpDocEdits(content, func(typeText string) (string, bool) {
		if !strings.HasPrefix(typeText, "\\") {
			return "", false
		}
		trimTok := strings.TrimPrefix(typeText, "\\")
		if trimTok == fullName {
			return typeText, true
		}
		return "", false
	})
	if len(fqnEdits) > 0 {
		return true
	}

	return PhpDocHasResolvableShortTypeReference(content, fullName)
}

func findPhpDocEdits(content []byte, replaceToken func(string) (string, bool)) []PhpDocEdit {
	out := make([]PhpDocEdit, 0, 8)
	b := content
	idx := 0
	for {
		start := bytes.Index(b[idx:], []byte("/**"))
		if start < 0 {
			break
		}
		start += idx
		end := bytes.Index(b[start+3:], []byte("*/"))
		if end < 0 {
			break
		}
		end = start + 3 + end + 2

		block := b[start:end]
		blockEdits := findPhpDocTypeEditsInBlock(block, replaceToken)
		for _, e := range blockEdits {
			out = append(out, PhpDocEdit{Start: start + e.Start, End: start + e.End, Text: e.Text})
		}
		idx = end
	}
	return out
}

type localEdit struct {
	Start int
	End   int
	Text  string
}

func findPhpDocTypeEditsInBlock(block []byte, replaceToken func(string) (string, bool)) []localEdit {
	if len(block) == 0 {
		return nil
	}
	if len(block) < 5 {
		return nil
	}
	// Scan only inside the docblock markers so that single-line blocks like
	// `/** @return Foo */` are handled.
	innerStart := 3
	for innerStart < len(block) && block[innerStart] == '*' {
		innerStart++
	}
	innerEnd := len(block) - 2
	if innerEnd < innerStart {
		return nil
	}
	inner := block[innerStart:innerEnd]
	baseOffset := innerStart

	supportedTag := func(tag string) bool {
		switch tag {
		case "@param", "@var", "@return", "@throws", "@property", "@property-read", "@property-write",
			"@extends", "@implements", "@template", "@template-extends", "@template-implements",
			"@phpstan-extends", "@phpstan-implements", "@phpstan-template",
			"@psalm-template", "@psalm-extends", "@psalm-implements":
			return true
		default:
			return false
		}
	}

	scanTypePart := func(typePart []byte, baseOffset int) []localEdit {
		isIdentChar := func(c byte) bool {
			if c >= 'a' && c <= 'z' {
				return true
			}
			if c >= 'A' && c <= 'Z' {
				return true
			}
			if c >= '0' && c <= '9' {
				return true
			}
			if c == '_' || c == '\\' {
				return true
			}
			return false
		}

		var edits []localEdit
		for i := 0; i < len(typePart); i++ {
			c := typePart[i]
			if c != '\\' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && c != '_' {
				continue
			}
			j := i
			for j < len(typePart) && isIdentChar(typePart[j]) {
				j++
			}
			if j <= i {
				continue
			}
			tok := string(typePart[i:j])
			if repl, ok := replaceToken(tok); ok {
				edits = append(edits, localEdit{Start: baseOffset + i, End: baseOffset + j, Text: repl})
			}
			i = j - 1
		}
		return edits
	}

	scanInlineDocTags := func(line []byte, baseOffset int) []localEdit {
		// Detect inline tags like {@see Foo}.
		// We intentionally keep parsing simple: extract the payload between tag and `}` and scan it for identifiers.
		supportedInline := func(tag string) bool {
			switch tag {
			case "see", "uses", "link":
				return true
			default:
				return false
			}
		}

		out := make([]localEdit, 0, 2)
		for i := 0; i+2 < len(line); i++ {
			if line[i] != '{' || line[i+1] != '@' {
				continue
			}
			j := i + 2
			for j < len(line) {
				c := line[j]
				if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '}' {
					break
				}
				j++
			}
			if j <= i+2 {
				continue
			}
			tag := string(line[i+2 : j])
			if !supportedInline(tag) {
				continue
			}
			k := j
			for k < len(line) && (line[k] == ' ' || line[k] == '\t' || line[k] == '\r') {
				k++
			}
			end := bytes.IndexByte(line[k:], '}')
			if end < 0 {
				continue
			}
			end = k + end
			payload := bytes.TrimSpace(line[k:end])
			if len(payload) == 0 {
				continue
			}
			out = append(out, scanTypePart(payload, baseOffset+k)...)
			i = end
		}
		return out
	}

	out := make([]localEdit, 0, 8)
	lineStart := 0
	for lineStart < len(inner) {
		lineEnd := bytes.IndexByte(inner[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(inner)
		} else {
			lineEnd = lineStart + lineEnd
		}
		line := inner[lineStart:lineEnd]

		// Strip leading whitespace and optional '*'
		trimLeft := bytes.TrimLeft(line, " \t\r")
		if len(trimLeft) > 0 && trimLeft[0] == '*' {
			trimLeft = bytes.TrimLeft(trimLeft[1:], " \t")
		}

		if len(trimLeft) > 0 && trimLeft[0] == '@' {
			// tag name ends at whitespace
			sp := bytes.IndexAny(trimLeft, " \t\r")
			if sp < 0 {
				sp = len(trimLeft)
			}
			tag := string(trimLeft[:sp])
			if supportedTag(tag) {
				rest := bytes.TrimLeft(trimLeft[sp:], " \t")
				// For @param, stop before variable name if present
				typePart := rest
				if tag == "@param" {
					if dollar := bytes.IndexByte(rest, '$'); dollar >= 0 {
						typePart = bytes.TrimRight(rest[:dollar], " \t")
					}
				}
				baseOff := baseOffset + lineStart + (len(line) - len(trimLeft))
				// baseOff points to beginning of trimLeft inside line
				baseOff += sp
				// baseOff now points at whitespace after tag in trimLeft
				// Advance to where typePart begins (after trimming left spaces)
				ws := len(trimLeft[sp:]) - len(rest)
				baseOff += ws
				out = append(out, scanTypePart(typePart, baseOff)...)
			}
		}

		// Inline tags like {@see Foo} or {@uses Foo}
		baseOffTrim := baseOffset + lineStart + (len(line) - len(trimLeft))
		out = append(out, scanInlineDocTags(trimLeft, baseOffTrim)...)

		if lineEnd == len(inner) {
			break
		}
		lineStart = lineEnd + 1
	}

	return out
}
