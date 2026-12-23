package analysis

import (
	"bytes"
	"strings"
)

// phpBuiltinTypes is the set of PHP built-in type names that should not be indexed as class usages.
var phpBuiltinTypes = map[string]bool{
	"int": true, "integer": true, "float": true, "double": true,
	"string": true, "bool": true, "boolean": true, "true": true, "false": true,
	"null": true, "void": true, "never": true, "mixed": true, "object": true,
	"array": true, "iterable": true, "callable": true, "resource": true,
	"self": true, "static": true, "parent": true, "class-string": true,
}

// ExtractPhpDocUsageSymbols extracts class references from PHPDoc comments as usage symbols.
// It covers two cases:
//  1. Fully-qualified names like \A\Foo or A\Foo\Bar — indexed directly.
//  2. Short names imported via "use" statements that are only referenced in PHPDoc,
//     not in code — these are resolved via the file's alias map.
//
// The doc must already be parsed; this function reuses its AST to extract namespace info
// without a second parse pass.
func ExtractPhpDocUsageSymbols(doc *Document) []Symbol {
	if doc == nil || len(doc.Content) == 0 {
		return nil
	}

	content := doc.Content
	info := buildNamespaceInfoFromDoc(doc)
	aliases := map[string]string{}
	if info != nil {
		for k, v := range info.Aliases {
			aliases[k] = strings.TrimPrefix(strings.TrimSpace(v), "\\")
		}
	}

	// Collect type tokens from PHPDoc using the existing scanner.
	// The replaceToken func keeps:
	//   - FQN tokens (contain backslash)
	//   - Short names that are explicitly imported via "use" (in aliases map)
	// Built-in PHP types are excluded.
	edits := findPhpDocEdits(content, func(tok string) (string, bool) {
		trimmed := strings.TrimPrefix(tok, "\\")
		if strings.Contains(trimmed, "\\") {
			// FQN: keep it
			return tok, true
		}
		// Short name: keep only if it's in the alias map (PHPDoc-only use import)
		if _, ok := aliases[trimmed]; ok {
			return tok, true
		}
		return "", false
	})

	if len(edits) == 0 {
		return nil
	}

	byteToLineCol := func(off int) (int, int) {
		before := content[:off]
		line := bytes.Count(before, []byte("\n"))
		col := off
		if lastNL := bytes.LastIndex(before, []byte("\n")); lastNL >= 0 {
			col = off - lastNL - 1
		}
		return line, col
	}

	symbols := make([]Symbol, 0, len(edits))
	for _, e := range edits {
		tok := string(content[e.Start:e.End])
		name := strings.TrimPrefix(tok, "\\")

		// Resolve short names via alias map
		if !strings.Contains(name, "\\") {
			if resolved, ok := aliases[name]; ok {
				name = resolved
			} else {
				continue // not resolvable — skip
			}
		}

		name = strings.TrimPrefix(strings.TrimSpace(name), "\\")
		if name == "" || phpBuiltinTypes[strings.ToLower(name)] {
			continue
		}

		sl, sc := byteToLineCol(e.Start)
		el, ec := byteToLineCol(e.End)
		symbols = append(symbols, Symbol{
			Name: name,
			Kind: SymbolKindUsage,
			Range: Range{
				StartByte:  uint32(e.Start), //nolint:gosec // phpdoc edit positions are non-negative
				EndByte:    uint32(e.End),   //nolint:gosec // phpdoc edit positions are non-negative
				StartPoint: Point{Row: sl, Column: sc},
				EndPoint:   Point{Row: el, Column: ec},
			},
		})
	}
	return symbols
}

type PhpDocEdit struct {
	Start int
	End   int
	Text  string
}

var templateTags = []string{
	"@template", "@template-covariant", "@template-contravariant",
	"@phpstan-template", "@psalm-template",
}

// ExtractTemplateParams parses @template declarations from a docblock.
// Variance modifiers are accepted and ignored; bounds written with "of" or
// "as" are kept in the declared order.
func ExtractTemplateParams(comment string) TemplateParams {
	type entry struct {
		name  string
		bound string
	}
	var entries []entry
	declared := make(map[string]bool)

	for _, line := range strings.Split(comment, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "/**")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		for _, tag := range templateTags {
			if !strings.HasPrefix(line, tag) {
				continue
			}
			rest := line[len(tag):]
			if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				continue
			}
			rest = strings.TrimSpace(rest)
			if rest == "" {
				break
			}
			namesPart := rest
			bound := ""
			if idx := strings.Index(rest, " of "); idx >= 0 {
				namesPart = strings.TrimSpace(rest[:idx])
				bound = strings.TrimSpace(rest[idx+len(" of "):])
			} else if idx := strings.Index(rest, " as "); idx >= 0 {
				namesPart = strings.TrimSpace(rest[:idx])
				bound = strings.TrimSpace(rest[idx+len(" as "):])
			} else if idx := strings.IndexAny(rest, " \t"); idx >= 0 {
				namesPart = strings.TrimSpace(rest[:idx])
			}
			for _, name := range strings.Split(namesPart, ",") {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				entries = append(entries, entry{name: name, bound: bound})
				declared[name] = true
			}
			break
		}
	}

	byName := make(map[string]int)
	out := make(TemplateParams, 0, len(entries))
	for _, e := range entries {
		param := TemplateParam{Name: e.name}
		if e.bound != "" {
			param.Bound = ParseTypeExprWithTemplates(e.bound, nil, "", declared)
		}
		if idx, ok := byName[e.name]; ok {
			out[idx] = param
			continue
		}
		byName[e.name] = len(out)
		out = append(out, param)
	}
	return out
}

var templateArgsTags = []string{
	"@extends", "@implements",
	"@template-extends", "@template-implements",
	"@phpstan-extends", "@phpstan-implements",
	"@psalm-extends", "@psalm-implements",
}

// ExtractTemplateArgs parses @extends/@implements declarations into the
// canonical ";"-separated form stored per class-like symbol. Declared template
// names are preserved while the rest of each type resolves against ns.
func ExtractTemplateArgs(comment string, ns *NamespaceInfo, selfClass string) string {
	if strings.TrimSpace(comment) == "" {
		return ""
	}
	params := ExtractTemplateParams(comment)
	declared := make(map[string]bool, len(params))
	for _, param := range params {
		declared[param.Name] = true
	}

	var parts []string
	for _, line := range strings.Split(comment, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "/**")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		for _, tag := range templateArgsTags {
			if !strings.HasPrefix(line, tag) {
				continue
			}
			rest := line[len(tag):]
			if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
				continue
			}
			rest = strings.TrimSpace(rest)
			if rest == "" {
				break
			}
			typ := ParseTypeExprWithTemplates(rest, ns, selfClass, declared)
			if !typ.IsUnknown() {
				parts = append(parts, typ.String())
			}
			break
		}
	}
	return strings.Join(parts, ";")
}

func FindPhpDocEditsForSymbol(content []byte, oldFullName, newFullName string) []PhpDocEdit {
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

// FindPhpDocEditsForMember finds member references in PHPDoc: Class::old,
// \Class::old, Class::old(), and $this->old. Only the member token is edited.
func FindPhpDocEditsForMember(content []byte, oldClass, oldName, newName string) []PhpDocEdit {
	oldClass = strings.TrimPrefix(strings.TrimSpace(oldClass), "\\")
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if len(content) == 0 || oldClass == "" || oldName == "" || newName == "" {
		return nil
	}
	shortClass := oldClass
	if i := strings.LastIndex(oldClass, "\\"); i >= 0 {
		shortClass = oldClass[i+1:]
	}

	classPrefixes := []string{oldClass, "\\" + oldClass}
	if shortClass != oldClass {
		classPrefixes = append(classPrefixes, shortClass, "\\"+shortClass)
	}

	isIdent := func(c byte) bool {
		return c == '_' || c == '\\' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c >= 0x80
	}

	type localRange struct{ start, end int }
	var ranges []localRange
	seen := map[localRange]bool{}
	addRange := func(start, end int) {
		r := localRange{start, end}
		if seen[r] {
			return
		}
		seen[r] = true
		ranges = append(ranges, r)
	}

	scanBlock := func(block []byte, blockStart int) {
		findPattern := func(pattern string, memberOffset int) {
			for idx := 0; ; {
				found := bytes.Index(block[idx:], []byte(pattern))
				if found < 0 {
					return
				}
				found += idx
				beforeOK := found == 0 || !isIdent(block[found-1])
				after := found + len(pattern)
				afterOK := after >= len(block) || !isIdent(block[after])
				// For a short class prefix, a preceding backslash means this is
				// part of a longer qualified name.
				if strings.HasPrefix(pattern, shortClass+"::") || strings.HasPrefix(pattern, "$this->") {
					beforeOK = found == 0 || (!isIdent(block[found-1]) && block[found-1] != '\\')
				}
				if beforeOK && afterOK {
					start := blockStart + found + memberOffset
					addRange(start, start+len(oldName))
				}
				idx = found + 1
			}
		}

		for _, prefix := range classPrefixes {
			findPattern(prefix+"::"+oldName, len(prefix)+2)
		}
		findPattern("$this->"+oldName, len("$this->"))
	}

	idx := 0
	for {
		start := bytes.Index(content[idx:], []byte("/**"))
		if start < 0 {
			break
		}
		start += idx
		end := bytes.Index(content[start+3:], []byte("*/"))
		if end < 0 {
			break
		}
		end = start + 3 + end + 2
		scanBlock(content[start:end], start)
		idx = end
	}

	out := make([]PhpDocEdit, 0, len(ranges))
	for _, r := range ranges {
		out = append(out, PhpDocEdit{Start: r.start, End: r.end, Text: newName})
	}
	return out
}

func FindPhpDocEditsForNamespaceBase(content []byte, oldBase, newBase string) []PhpDocEdit {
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

func FindPhpDocEditsForFullyQualifiedSymbolReplacement(content []byte, oldFullName, replacement string) []PhpDocEdit {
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

// IsOffsetInsidePhpDoc reports whether the given byte offset is inside a PHPDoc block (/** ... */).
func IsOffsetInsidePhpDoc(content []byte, offset int) bool {
	if offset < 0 || offset >= len(content) {
		return false
	}
	start := bytes.LastIndex(content[:offset], []byte("/**"))
	if start < 0 {
		return false
	}
	between := content[start:offset]
	if bytes.Contains(between, []byte("*/")) {
		return false
	}
	return bytes.Contains(content[offset:], []byte("*/"))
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
