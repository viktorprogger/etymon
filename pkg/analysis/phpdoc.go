package analysis

import (
	"bytes"
	"fmt"
	"sort"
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
	seen := make(map[string]int)
	addSymbol := func(start, end int, name string, candidates []string) {
		name = strings.TrimPrefix(strings.TrimSpace(name), "\\")
		if name == "" || phpBuiltinTypes[strings.ToLower(name)] {
			return
		}
		key := fmt.Sprintf("%d:%d:%s", start, end, name)
		if _, ok := seen[key]; ok {
			return
		}
		sl, sc := byteToLineCol(start)
		el, ec := byteToLineCol(end)
		symbol := Symbol{
			Name: name,
			Kind: SymbolKindUsage,
			Range: Range{
				StartByte:  uint32(start), //nolint:gosec // phpdoc edit positions are non-negative
				EndByte:    uint32(end),   //nolint:gosec // phpdoc edit positions are non-negative
				StartPoint: Point{Row: sl, Column: sc},
				EndPoint:   Point{Row: el, Column: ec},
			},
		}
		if len(candidates) > 0 {
			symbol.FunctionCandidates = append([]string(nil), candidates...)
		}
		seen[key] = len(symbols)
		symbols = append(symbols, symbol)
	}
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
		addSymbol(e.Start, e.End, name, nil)
	}

	// Function references in @see/@uses/@link are indexed as usages too so
	// block-only PHPDoc files participate in reference lookup and rename.
	contexts := phpDocNamespaceContextsFromDoc(doc)
	idx := 0
	for {
		start, end, ok := nextDocBlock(content, idx)
		if !ok {
			break
		}
		block := content[start:end]
		blockInfo := phpDocNamespaceContextAt(contexts, start)
		blockEdits := findPhpDocFunctionRefEditsInBlock(block, func(tok string, _ bool) (string, bool) {
			return tok, true
		})
		for _, e := range blockEdits {
			absStart, absEnd := start+e.Start, start+e.End
			tok := string(content[absStart:absEnd])
			followedByCall := absEnd+1 < len(content) && content[absEnd] == '(' && content[absEnd+1] == ')'
			candidates := phpDocFunctionUsageCandidates(tok, followedByCall, blockInfo)
			if len(candidates) == 0 {
				continue
			}
			addSymbol(absStart, absEnd, candidates[0], candidates)
		}
		idx = end
	}
	if len(symbols) == 0 {
		return nil
	}
	return symbols
}

func phpDocFunctionUsageCandidates(tok string, followedByCall bool, info *NamespaceInfo) []string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return nil
	}
	if !strings.Contains(tok, "\\") && !followedByCall && !hasPhpDocFunctionAlias(info, tok) {
		return nil
	}
	return FunctionCallCandidates(info, tok)
}

// ResolvePhpDocFunctionUsageSymbols drops or selects PHPDoc function-link
// candidates using indexed declaration existence, matching FR-2's
// namespace-first/global-second function policy.
func ResolvePhpDocFunctionUsageSymbols(symbols []Symbol, lookup TypeLookup) []Symbol {
	if lookup == nil {
		return symbols
	}
	declarationLookup, hasDeclarationLookup := lookup.(FunctionDeclarationLookup)
	out := make([]Symbol, 0, len(symbols))
	for _, symbol := range symbols {
		if len(symbol.FunctionCandidates) == 0 {
			out = append(out, symbol)
			continue
		}
		chosen := ""
		for _, candidate := range symbol.FunctionCandidates {
			if hasDeclarationLookup {
				if declarationLookup.FunctionExists(candidate) {
					chosen = candidate
					break
				}
				continue
			}
			if _, ok := lookup.FunctionReturnType(candidate); ok {
				chosen = candidate
				break
			}
		}
		if chosen == "" {
			continue
		}
		symbol.Name = chosen
		symbol.FunctionCandidates = nil
		out = append(out, symbol)
	}
	return out
}

func hasPhpDocFunctionAlias(info *NamespaceInfo, tok string) bool {
	if info == nil {
		return false
	}
	for alias := range info.FunctionAliases {
		if strings.EqualFold(alias, tok) {
			return true
		}
	}
	return false
}

type PhpDocEdit struct {
	Start int
	End   int
	Text  string
}

// PhpDocTypeRange is a half-open byte range [Start, End) in file content
// covering one PHPDoc type expression (for example the type of @return, @var,
// @param, @property, a @template bound, or an @extends/@implements argument).
// The range excludes tag names, member/variable names, and descriptions.
type PhpDocTypeRange struct {
	Start int
	End   int
}

// FindPhpDocTypeRanges returns the type-expression spans parsed from PHPDoc
// tags in content as byte offsets into content. Returned ranges exclude tag
// names, member/variable names, and descriptions, and are sorted and
// non-overlapping.
func FindPhpDocTypeRanges(content []byte) []PhpDocTypeRange {
	if len(content) == 0 {
		return nil
	}
	var ranges []PhpDocTypeRange
	idx := 0
	for {
		start, end, ok := nextDocBlock(content, idx)
		if !ok {
			break
		}
		innerStart := start + 3
		innerEnd := end - 2
		if innerEnd > innerStart {
			spans := scanPhpDocTagSpans(content[innerStart:innerEnd], innerStart)
			for _, span := range spans {
				typeStart, typeEnd, ok := phpDocTagTypeSpan(content, span)
				if !ok || typeEnd <= typeStart {
					continue
				}
				ranges = append(ranges, PhpDocTypeRange{Start: typeStart, End: typeEnd})
			}
		}
		idx = end
	}
	if len(ranges) == 0 {
		return nil
	}
	sortPhpDocTypeRanges(ranges)
	return ranges
}

// FindPhpDocEditsForMemberKind finds member references in PHPDoc (such as
// Class::$prop, Class::method, $this->prop, or $this->method()) and returns
// edits replacing only the member token with newName. The isProperty flag
// selects the member kind: when true only property references and property
// PHPDoc are eligible (for example it may edit Class::$prop but not
// Class::method() or method docs); when false only method references and
// method PHPDoc are eligible. oldClass may be fully qualified or short.
func FindPhpDocEditsForMemberKind(content []byte, oldClass, oldName, newName string, isProperty bool) []PhpDocEdit {
	mode := memberSelectMethod
	if isProperty {
		mode = memberSelectProperty
	}
	return findPhpDocMemberEdits(content, oldClass, oldName, newName, mode)
}

var templateTags = []string{
	"@template", "@template-covariant", "@template-contravariant",
	"@phpstan-template", "@psalm-template",
}

// ExtractTemplateParams parses @template declarations from a docblock.
// Variance modifiers are accepted and ignored; bounds written with "of" or
// "as" are kept in the declared order. Descriptions following the template
// name or bound are ignored.
func ExtractTemplateParams(comment string) TemplateParams {
	type entry struct {
		name  string
		bound string
	}
	var entries []entry
	declared := make(map[string]bool)

	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isTemplateTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		namesPart, bound := splitPhpDocTemplateValue(value)
		if namesPart == "" {
			continue
		}
		for _, name := range strings.Split(namesPart, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			entries = append(entries, entry{name: name, bound: bound})
			declared[name] = true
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

// splitPhpDocTemplateValue splits the value of a @template tag into its
// (possibly comma-separated) template name list and its optional bound.
func splitPhpDocTemplateValue(value string) (string, string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", ""
	}
	sp := strings.IndexAny(value, " \t\r")
	if sp < 0 {
		return value, ""
	}
	namesPart := value[:sp]
	rest := strings.TrimSpace(value[sp:])
	if rest == "" {
		return namesPart, ""
	}
	kwEnd := strings.IndexAny(rest, " \t\r")
	if kwEnd < 0 {
		return namesPart, ""
	}
	kw := strings.ToLower(rest[:kwEnd])
	if kw != "of" && kw != "as" {
		return namesPart, ""
	}
	boundStart := phpDocSkipSpaces(rest, kwEnd)
	if boundStart >= len(rest) {
		return namesPart, ""
	}
	s, e, ok := phpDocFirstTypeSpanFrom(rest, boundStart)
	if !ok || e <= s {
		return namesPart, ""
	}
	return namesPart, rest[s:e]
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
	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isTemplateArgsTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		if s, e, ok := phpDocFirstTypeSpan(value); ok {
			value = value[s:e]
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		typ := ParseTypeExprWithTemplates(value, ns, selfClass, declared)
		if !typ.IsUnknown() {
			parts = append(parts, typ.String())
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

	return findPhpDocEdits(content, newPhpDocSymbolTokenReplacer(fileNS, aliases, oldFullName, newFullName))
}

// FindPhpDocEditsForFunction finds function references in PHPDoc without
// touching class type annotations. Only reference tags (block @see/@uses/@link
// and their inline {@see}/{@uses}/{@link} forms) are scanned; type tags such
// as @param, @return, @var, @property*, @throws, @extends, @implements, and
// @template bounds are deliberately excluded so renaming a function never
// rewrites a same-named class type.
func FindPhpDocEditsForFunction(content []byte, oldFullName, newFullName string) []PhpDocEdit {
	return FindPhpDocEditsForFunctionWithLookup(content, oldFullName, newFullName, nil)
}

// FindPhpDocEditsForFunctionWithLookup is FindPhpDocEditsForFunction with an
// optional declaration-existence predicate for namespace-first/global-second
// function-link candidates.
func FindPhpDocEditsForFunctionWithLookup(content []byte, oldFullName, newFullName string, exists func(string) bool) []PhpDocEdit {
	oldFullName = strings.TrimPrefix(strings.TrimSpace(oldFullName), "\\")
	newFullName = strings.TrimPrefix(strings.TrimSpace(newFullName), "\\")
	if len(content) == 0 || oldFullName == "" || newFullName == "" {
		return nil
	}

	contexts := phpDocNamespaceContextsFromContent(content)
	out := make([]PhpDocEdit, 0, 8)
	idx := 0
	for {
		start, end, ok := nextDocBlock(content, idx)
		if !ok {
			break
		}
		block := content[start:end]
		info := phpDocNamespaceContextAt(contexts, start)
		replaceToken := newPhpDocFunctionTokenReplacer(info, oldFullName, newFullName, exists)
		for _, e := range findPhpDocFunctionRefEditsInBlock(block, replaceToken) {
			out = append(out, PhpDocEdit{Start: start + e.Start, End: start + e.End, Text: e.Text})
		}
		idx = end
	}
	return out
}

func newPhpDocFunctionTokenReplacer(info *NamespaceInfo, oldFullName, newFullName string, exists func(string) bool) func(string, bool) (string, bool) {
	newShort := newFullName
	if i := strings.LastIndex(newFullName, "\\"); i >= 0 {
		newShort = newFullName[i+1:]
	}
	return func(tok string, followedByCall bool) (string, bool) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return "", false
		}
		if !strings.Contains(tok, "\\") {
			if !followedByCall {
				return "", false
			}
			if info != nil {
				for alias := range info.explicitFunctionAliases {
					if strings.EqualFold(alias, tok) {
						return "", false
					}
				}
			}
		}
		candidates := FunctionCallCandidates(info, tok)
		matched := false
		if exists != nil {
			for _, candidate := range candidates {
				if !exists(candidate) {
					continue
				}
				matched = strings.EqualFold(candidate, oldFullName)
				break
			}
		} else if len(candidates) > 0 && strings.EqualFold(candidates[0], oldFullName) {
			matched = true
		}
		if !matched {
			return "", false
		}
		if strings.Contains(tok, "\\") {
			prefix := tok[:strings.LastIndex(tok, "\\")+1]
			replacement := prefix + newShort
			if replacement == tok {
				return "", false
			}
			return replacement, true
		}
		if tok == newShort {
			return "", false
		}
		return newShort, true
	}
}

func newPhpDocSymbolTokenReplacer(fileNS string, aliases map[string]string, oldFullName, newFullName string) func(string) (string, bool) {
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

	return func(typeText string) (string, bool) {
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
	}
}

// FindPhpDocEditsForMember finds member references in PHPDoc: Class::old,
// \Class::old, Class::old(), Class::$old, and $this->old. Only the member
// token is edited.
func FindPhpDocEditsForMember(content []byte, oldClass, oldName, newName string) []PhpDocEdit {
	return findPhpDocMemberEdits(content, oldClass, oldName, newName, memberSelectAny)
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
	idx := 0
	for {
		start, end, ok := nextDocBlock(content, idx)
		if !ok {
			break
		}
		block := content[start:end]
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
	if len(block) < 5 {
		return nil
	}
	innerStart := 3
	innerEnd := len(block) - 2
	if innerEnd <= innerStart {
		return nil
	}
	inner := block[innerStart:innerEnd]

	scanTypePart := func(typePart []byte, baseOffset int, skipFunctionLinks bool) []localEdit {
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
			if skipFunctionLinks && j+1 < len(typePart) && typePart[j] == '(' && typePart[j+1] == ')' {
				i = j - 1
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
			out = append(out, scanTypePart(payload, baseOffset+k, true)...)
			i = end
		}
		return out
	}

	out := make([]localEdit, 0, 8)
	spans := scanPhpDocTagSpans(inner, innerStart)
	for _, span := range spans {
		if !isSupportedPhpDocTypeTag(span.Name) {
			continue
		}
		typeStart, typeEnd, ok := phpDocEditTagTypeSpan(block, span)
		if !ok || typeEnd <= typeStart {
			continue
		}
		out = append(out, scanTypePart(block[typeStart:typeEnd], typeStart, false)...)
	}

	// Inline tags like {@see Foo} or {@uses Foo}.
	lineStart := 0
	for lineStart < len(inner) {
		lineEnd := bytes.IndexByte(inner[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(inner)
		} else {
			lineEnd = lineStart + lineEnd
		}
		line := inner[lineStart:lineEnd]

		trimLeft := bytes.TrimLeft(line, " \t\r")
		if len(trimLeft) > 0 && trimLeft[0] == '*' {
			trimLeft = bytes.TrimLeft(trimLeft[1:], " \t")
		}
		baseOffTrim := innerStart + lineStart + (len(line) - len(trimLeft))
		out = append(out, scanInlineDocTags(trimLeft, baseOffTrim)...)

		if lineEnd == len(inner) {
			break
		}
		lineStart = lineEnd + 1
	}

	return out
}

var phpDocFunctionLinkTags = map[string]bool{
	"@see": true, "@uses": true, "@link": true,
}

var phpDocInlineFunctionLinkTags = map[string]bool{
	"see": true, "uses": true, "link": true,
}

// findPhpDocFunctionRefEditsInBlock scans only function-reference positions in
// a PHPDoc block: block @see/@uses/@link reference tokens and inline
// {@see}/{@uses}/{@link} payloads. Class type annotations are never scanned so
// a function rename cannot rewrite a same-named class type.
func findPhpDocFunctionRefEditsInBlock(block []byte, replaceToken func(string, bool) (string, bool)) []localEdit {
	if len(block) < 5 {
		return nil
	}
	innerStart := 3
	innerEnd := len(block) - 2
	if innerEnd <= innerStart {
		return nil
	}
	inner := block[innerStart:innerEnd]

	out := make([]localEdit, 0, 4)
	spans := scanPhpDocTagSpans(inner, innerStart)
	for _, span := range spans {
		if !phpDocFunctionLinkTags[strings.ToLower(span.Name)] {
			continue
		}
		part, base := phpDocFirstReferenceToken(block[span.ValueStart:span.ValueEnd], span.ValueStart)
		out = append(out, scanPhpDocFunctionRefToken(part, base, replaceToken)...)
	}

	lineStart := 0
	for lineStart < len(inner) {
		lineEnd := bytes.IndexByte(inner[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(inner)
		} else {
			lineEnd = lineStart + lineEnd
		}
		line := inner[lineStart:lineEnd]

		trimLeft := bytes.TrimLeft(line, " \t\r")
		if len(trimLeft) > 0 && trimLeft[0] == '*' {
			trimLeft = bytes.TrimLeft(trimLeft[1:], " \t")
		}
		baseOffTrim := innerStart + lineStart + (len(line) - len(trimLeft))
		out = append(out, scanPhpDocInlineFunctionRefs(trimLeft, baseOffTrim, replaceToken)...)

		if lineEnd == len(inner) {
			break
		}
		lineStart = lineEnd + 1
	}
	return out
}

func scanPhpDocInlineFunctionRefs(line []byte, baseOffset int, replaceToken func(string, bool) (string, bool)) []localEdit {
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
		if !phpDocInlineFunctionLinkTags[strings.ToLower(tag)] {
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
		raw := line[k:end]
		lead := len(raw) - len(bytes.TrimLeft(raw, " \t\r"))
		part, base := phpDocFirstReferenceToken(bytes.TrimSpace(raw), baseOffset+k+lead)
		out = append(out, scanPhpDocFunctionRefToken(part, base, replaceToken)...)
		i = end
	}
	return out
}

func phpDocFirstReferenceToken(part []byte, base int) ([]byte, int) {
	for len(part) > 0 && isPhpDocSpace(part[0]) {
		part = part[1:]
		base++
	}
	end := 0
	for end < len(part) && !isPhpDocSpace(part[end]) && part[end] != '\n' {
		end++
	}
	return part[:end], base
}

func scanPhpDocFunctionRefToken(part []byte, baseOffset int, replaceToken func(string, bool) (string, bool)) []localEdit {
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
	for i := 0; i < len(part); i++ {
		c := part[i]
		if c != '\\' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && c != '_' {
			continue
		}
		j := i
		for j < len(part) && isIdentChar(part[j]) {
			j++
		}
		if j <= i {
			continue
		}
		tok := string(part[i:j])
		// A token that is part of a class member reference (`Foo::bar`,
		// `Foo::$bar`, `$obj->foo`) is a class/member link, not a function link.
		skip := false
		if i > 0 && part[i-1] == '$' {
			skip = true
		}
		if j+1 < len(part) && part[j] == ':' && part[j+1] == ':' {
			skip = true
		}
		if i >= 2 && ((part[i-2] == ':' && part[i-1] == ':') || (part[i-2] == '-' && part[i-1] == '>')) {
			skip = true
		}
		if !skip {
			followedByCall := j+1 < len(part) && part[j] == '(' && part[j+1] == ')'
			if repl, ok := replaceToken(tok, followedByCall); ok {
				edits = append(edits, localEdit{Start: baseOffset + i, End: baseOffset + j, Text: repl})
			}
		}
		i = j - 1
	}
	return edits
}

// ---- PHPDoc tag scanning and type-span helpers ----

func findDocBlockEnd(content []byte, start int) int {
	if start < 0 || start+2 > len(content) {
		return -1
	}
	// Search from the third byte so an empty "/**/" block closes at its own
	// delimiter instead of scanning past it into following code.
	rel := bytes.Index(content[start+2:], []byte("*/"))
	if rel < 0 {
		return -1
	}
	return start + 2 + rel + 2
}

func nextDocBlock(content []byte, from int) (int, int, bool) {
	if from < 0 || from >= len(content) {
		return 0, 0, false
	}
	rel := bytes.Index(content[from:], []byte("/**"))
	if rel < 0 {
		return 0, 0, false
	}
	start := from + rel
	end := findDocBlockEnd(content, start)
	if end < 0 {
		return 0, 0, false
	}
	return start, end, true
}

func sortPhpDocTypeRanges(ranges []PhpDocTypeRange) {
	sort.SliceStable(ranges, func(i, j int) bool {
		if ranges[i].Start != ranges[j].Start {
			return ranges[i].Start < ranges[j].Start
		}
		return ranges[i].End < ranges[j].End
	})
}

func isPhpDocSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r'
}

func isPhpDocTagStartChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

type phpDocTagSpan struct {
	Name       string
	NameStart  int
	ValueStart int
	ValueEnd   int
}

// scanPhpDocTagSpans scans docblock tags inside inner (the docblock body) at
// base offset. Tags on the same line are split into separate spans.
func scanPhpDocTagSpans(inner []byte, base int) []phpDocTagSpan {
	var out []phpDocTagSpan
	lineStart := 0
	for lineStart <= len(inner) {
		relEnd := bytes.IndexByte(inner[lineStart:], '\n')
		lineEnd := len(inner)
		if relEnd >= 0 {
			lineEnd = lineStart + relEnd
		}
		line := inner[lineStart:lineEnd]
		pos := 0
		for pos < len(line) && isPhpDocSpace(line[pos]) {
			pos++
		}
		if pos < len(line) && line[pos] == '*' {
			pos++
			for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
				pos++
			}
		}
		lineBase := base + lineStart + pos
		seg := line[pos:]
		starts := make([]int, 0, 2)
		for i := 0; i < len(seg); i++ {
			if seg[i] != '@' {
				continue
			}
			if i > 0 && !isPhpDocSpace(seg[i-1]) {
				continue
			}
			if i+1 >= len(seg) || !isPhpDocTagStartChar(seg[i+1]) {
				continue
			}
			starts = append(starts, i)
		}
		for si, s := range starts {
			end := len(seg)
			if si+1 < len(starts) {
				end = starts[si+1]
			}
			segEnd := end
			for segEnd > s && isPhpDocSpace(seg[segEnd-1]) {
				segEnd--
			}
			nameEnd := s
			for nameEnd < segEnd && !isPhpDocSpace(seg[nameEnd]) {
				nameEnd++
			}
			if nameEnd <= s {
				continue
			}
			vStart := nameEnd
			for vStart < segEnd && isPhpDocSpace(seg[vStart]) {
				vStart++
			}
			vEnd := segEnd
			for vEnd > vStart && isPhpDocSpace(seg[vEnd-1]) {
				vEnd--
			}
			out = append(out, phpDocTagSpan{
				Name:       string(seg[s:nameEnd]),
				NameStart:  lineBase + s,
				ValueStart: lineBase + vStart,
				ValueEnd:   lineBase + vEnd,
			})
		}
		if lineEnd == len(inner) {
			break
		}
		lineStart = lineEnd + 1
	}
	return out
}

func scanCommentPhpDocTags(comment string) ([]byte, []phpDocTagSpan) {
	b := []byte(comment)
	open := bytes.Index(b, []byte("/**"))
	if open >= 0 {
		end := findDocBlockEnd(b, open)
		if end < 0 {
			end = len(b)
		}
		innerStart := open + 3
		innerEnd := end - 2
		if innerEnd < innerStart {
			return b, nil
		}
		return b, scanPhpDocTagSpans(b[innerStart:innerEnd], innerStart)
	}
	return b, scanPhpDocTagSpans(b, 0)
}

func isTemplateTagName(name string) bool {
	switch name {
	case "@template", "@template-covariant", "@template-contravariant",
		"@phpstan-template", "@psalm-template",
		"@psalm-template-covariant", "@psalm-template-contravariant",
		"@phpstan-template-covariant", "@phpstan-template-contravariant":
		return true
	}
	return false
}

func isTemplateArgsTagName(name string) bool {
	switch name {
	case "@extends", "@implements",
		"@template-extends", "@template-implements",
		"@phpstan-extends", "@phpstan-implements",
		"@psalm-extends", "@psalm-implements":
		return true
	}
	return false
}

func isParamTagName(name string) bool {
	switch name {
	case "@param", "@psalm-param", "@phpstan-param":
		return true
	}
	return false
}

func isVarTagName(name string) bool {
	switch name {
	case "@var", "@psalm-var", "@phpstan-var":
		return true
	}
	return false
}

func isReturnTagName(name string) bool {
	switch name {
	case "@return", "@psalm-return", "@phpstan-return":
		return true
	}
	return false
}

func isPropertyTagName(name string) bool {
	switch name {
	case "@property", "@property-read", "@property-write",
		"@psalm-property", "@psalm-property-read", "@psalm-property-write",
		"@phpstan-property", "@phpstan-property-read", "@phpstan-property-write":
		return true
	}
	return false
}

func isThrowsTagName(name string) bool {
	switch name {
	case "@throws", "@psalm-throws", "@phpstan-throws":
		return true
	}
	return false
}

func isSupportedPhpDocTypeTag(name string) bool {
	return isTemplateTagName(name) || isTemplateArgsTagName(name) ||
		isParamTagName(name) || isVarTagName(name) || isReturnTagName(name) ||
		isPropertyTagName(name) || isThrowsTagName(name)
}

func phpDocSkipSpaces(s string, pos int) int {
	for pos < len(s) && isPhpDocSpace(s[pos]) {
		pos++
	}
	return pos
}

func isPhpDocIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c >= 0x80
}

func isPhpDocIdentContinue(c byte) bool {
	return isPhpDocIdentStart(c) || (c >= '0' && c <= '9')
}

func phpDocMatchVariableToken(s string, pos int) (string, int, bool) {
	i := pos
	for i < len(s) {
		if s[i] == '&' {
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "...") {
			i += 3
			continue
		}
		break
	}
	if i >= len(s) || s[i] != '$' {
		return "", 0, false
	}
	start := i
	i++
	if i >= len(s) || !isPhpDocIdentStart(s[i]) {
		return "", 0, false
	}
	for i < len(s) && isPhpDocIdentContinue(s[i]) {
		i++
	}
	return s[start:i], i, true
}

func phpDocIsVarFirstStart(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	switch s[pos] {
	case '$', '&', '.':
		return true
	}
	return false
}

func phpDocTrailingNonEmpty(s string, pos int) bool {
	return phpDocSkipSpaces(s, pos) < len(s)
}

func phpDocTypeSuffixContinuation(s string, consumed int) bool {
	pos := phpDocSkipSpaces(s, consumed)
	if pos >= len(s) {
		return false
	}
	switch s[pos] {
	case '(', '[', '{', ':':
		return true
	}
	return false
}

type phpDocTypeLenScanner struct {
	src string
	pos int
}

func (p *phpDocTypeLenScanner) peek() byte {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *phpDocTypeLenScanner) skipSpace() {
	p.pos = phpDocSkipSpaces(p.src, p.pos)
}

func (p *phpDocTypeLenScanner) skipBalanced(open, close byte) bool {
	if p.pos >= len(p.src) || p.src[p.pos] != open {
		return false
	}
	start := p.pos
	depth := 0
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		p.pos++
		if c == open {
			depth++
		} else if c == close {
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	p.pos = start
	return false
}

func (p *phpDocTypeLenScanner) parseType() bool {
	if !p.parseIntersection() {
		return false
	}
	for {
		save := p.pos
		p.skipSpace()
		if p.peek() != '|' {
			p.pos = save
			return true
		}
		p.pos++
		p.skipSpace()
		if !p.parseIntersection() {
			p.pos = save
			return true
		}
	}
}

func (p *phpDocTypeLenScanner) parseIntersection() bool {
	if !p.parsePostfix() {
		return false
	}
	for {
		save := p.pos
		p.skipSpace()
		if p.peek() != '&' {
			p.pos = save
			return true
		}
		// "&$ref" / "&...$args" are by-ref parameter markers, not
		// intersection types.
		next := phpDocSkipSpaces(p.src, p.pos+1)
		if next >= len(p.src) || p.src[next] == '$' || p.src[next] == '.' || p.src[next] == '&' {
			p.pos = save
			return true
		}
		p.pos++
		p.skipSpace()
		if !p.parsePostfix() {
			p.pos = save
			return true
		}
	}
}

func (p *phpDocTypeLenScanner) parsePostfix() bool {
	if !p.parsePrimary() {
		return false
	}
	for {
		save := p.pos
		p.skipSpace()
		if strings.HasPrefix(p.src[p.pos:], "[]") {
			p.pos += 2
			continue
		}
		p.pos = save
		return true
	}
}

func (p *phpDocTypeLenScanner) parsePrimary() bool {
	p.skipSpace()
	if p.pos >= len(p.src) {
		return false
	}
	switch p.peek() {
	case '?':
		p.pos++
		p.skipSpace()
		return p.parsePrimary()
	case '(':
		p.pos++
		if !p.parseType() {
			return false
		}
		p.skipSpace()
		if p.peek() == ')' {
			p.pos++
		}
		return true
	}
	return p.parseNamed()
}

func (p *phpDocTypeLenScanner) parseNamed() bool {
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.src) && isPhpDocTypeNameChar(p.src[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return false
	}
	raw := p.src[start:p.pos]
	if p.peek() == '<' || (isPhpDocSpace(p.peek()) && p.hasBalancedAfterSpace('<')) {
		if p.peek() != '<' {
			p.skipSpace()
		}
		if !p.skipBalanced('<', '>') {
			p.pos = start + len(raw)
		}
	}
	if p.peek() == '{' {
		save := p.pos
		if !p.skipBalanced('{', '}') {
			p.pos = save
		}
	}
	lower := strings.ToLower(raw)
	if lower == "callable" || strings.HasSuffix(lower, "\\closure") {
		saveCall := p.pos
		p.skipSpace()
		if p.peek() == '(' {
			if p.skipBalanced('(', ')') {
				afterParen := p.pos
				p.skipSpace()
				if p.peek() == ':' {
					p.pos++
					p.skipSpace()
					if !p.parseType() {
						p.pos = afterParen
					}
				} else {
					p.pos = afterParen
				}
			} else {
				p.pos = saveCall
			}
		} else {
			p.pos = saveCall
		}
	}
	return true
}

func (p *phpDocTypeLenScanner) hasBalancedAfterSpace(c byte) bool {
	save := p.pos
	p.skipSpace()
	ok := p.peek() == c
	p.pos = save
	return ok
}

func isPhpDocTypeNameChar(c byte) bool {
	if isPhpDocIdentContinue(c) {
		return true
	}
	return c == '\\' || c == '-' || c == '$'
}

func phpDocFirstTypeSpanFrom(value string, start int) (int, int, bool) {
	start = phpDocSkipSpaces(value, start)
	if start >= len(value) {
		return 0, 0, false
	}
	p := &phpDocTypeLenScanner{src: value, pos: start}
	if !p.parseType() {
		return 0, 0, false
	}
	end := p.pos
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

func phpDocFirstTypeSpan(value string) (int, int, bool) {
	return phpDocFirstTypeSpanFrom(value, 0)
}

func phpDocTemplateBoundSpan(value string) (int, int, bool) {
	pos := phpDocSkipSpaces(value, 0)
	namesEnd := pos
	for namesEnd < len(value) && !isPhpDocSpace(value[namesEnd]) {
		namesEnd++
	}
	if namesEnd == pos {
		return 0, 0, false
	}
	pos = phpDocSkipSpaces(value, namesEnd)
	if pos >= len(value) {
		return 0, 0, false
	}
	kwEnd := pos
	for kwEnd < len(value) && !isPhpDocSpace(value[kwEnd]) {
		kwEnd++
	}
	kw := strings.ToLower(value[pos:kwEnd])
	if kw != "of" && kw != "as" {
		return 0, 0, false
	}
	boundStart := phpDocSkipSpaces(value, kwEnd)
	if boundStart >= len(value) {
		return 0, 0, false
	}
	return phpDocFirstTypeSpanFrom(value, boundStart)
}

func phpDocParamTypeSpan(value string) (int, int, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return 0, 0, false
	}
	if phpDocIsVarFirstStart(value, start) {
		if _, endTok, ok := phpDocMatchVariableToken(value, start); ok {
			pos := phpDocSkipSpaces(value, endTok)
			if pos >= len(value) {
				return 0, 0, false
			}
			s, e, ok := phpDocFirstTypeSpanFrom(value, pos)
			if !ok {
				return 0, 0, false
			}
			if phpDocTrailingNonEmpty(value, e) {
				return 0, 0, false
			}
			return s, e, true
		}
	}
	return phpDocFirstTypeSpanFrom(value, start)
}

func phpDocVarTypeSpan(value string) (int, int, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return 0, 0, false
	}
	if phpDocIsVarFirstStart(value, start) {
		if _, endTok, ok := phpDocMatchVariableToken(value, start); ok {
			pos := phpDocSkipSpaces(value, endTok)
			if pos >= len(value) {
				return 0, 0, false
			}
			return phpDocFirstTypeSpanFrom(value, pos)
		}
	}
	return phpDocFirstTypeSpanFrom(value, start)
}

func phpDocTypeSpanForTag(tagName, value string) (int, int, bool) {
	return phpDocTypeSpanForTagMode(tagName, value, false)
}

// phpDocTypeSpanForTagMode resolves the type span of a tag value. When
// allowBareTemplateType is true (edit scanning), a @template tag without an
// "of"/"as" bound may still use a type token as its whole value. Strict callers
// such as FindPhpDocTypeRanges keep bare template names out of type ranges.
func phpDocTypeSpanForTagMode(tagName, value string, allowBareTemplateType bool) (int, int, bool) {
	switch {
	case isTemplateTagName(tagName):
		if start, end, ok := phpDocTemplateBoundSpan(value); ok {
			return start, end, true
		}
		if allowBareTemplateType {
			return phpDocFirstTypeSpan(value)
		}
		return 0, 0, false
	case isParamTagName(tagName):
		return phpDocParamTypeSpan(value)
	case isVarTagName(tagName):
		return phpDocVarTypeSpan(value)
	case isReturnTagName(tagName), isPropertyTagName(tagName),
		isThrowsTagName(tagName), isTemplateArgsTagName(tagName):
		return phpDocFirstTypeSpan(value)
	}
	return 0, 0, false
}

func phpDocTagTypeSpan(data []byte, tag phpDocTagSpan) (int, int, bool) {
	return phpDocTagTypeSpanWithOptions(data, tag, false)
}

func phpDocEditTagTypeSpan(data []byte, tag phpDocTagSpan) (int, int, bool) {
	return phpDocTagTypeSpanWithOptions(data, tag, true)
}

func phpDocTagTypeSpanWithOptions(data []byte, tag phpDocTagSpan, allowBareTemplateType bool) (int, int, bool) {
	if tag.ValueEnd <= tag.ValueStart || tag.ValueStart < 0 || tag.ValueEnd > len(data) {
		return 0, 0, false
	}
	value := string(data[tag.ValueStart:tag.ValueEnd])
	start, end, ok := phpDocTypeSpanForTagMode(tag.Name, value, allowBareTemplateType)
	if !ok {
		return 0, 0, false
	}
	return tag.ValueStart + start, tag.ValueStart + end, true
}

// ---- kind-aware member PHPDoc edits ----

type memberSelectMode int

const (
	memberSelectAny memberSelectMode = iota
	memberSelectProperty
	memberSelectMethod
)

func findPhpDocMemberEdits(content []byte, oldClass, oldName, newName string, mode memberSelectMode) []PhpDocEdit {
	oldClass = strings.TrimPrefix(strings.TrimSpace(oldClass), "\\")
	oldName = strings.TrimPrefix(strings.TrimSpace(oldName), "$")
	newName = strings.TrimPrefix(strings.TrimSpace(newName), "$")
	if len(content) == 0 || oldClass == "" || oldName == "" || newName == "" {
		return nil
	}
	acceptedClasses := make(map[string]bool)
	addClass := func(name string) {
		if name == "" {
			return
		}
		acceptedClasses[name] = true
		acceptedClasses["\\"+name] = true
	}
	addClass(oldClass)
	if i := strings.LastIndex(oldClass, "\\"); i >= 0 {
		addClass(oldClass[i+1:])
	}

	isClassChar := func(c byte) bool {
		return isPhpDocIdentContinue(c) || c == '\\'
	}
	isMemberChar := func(c byte) bool {
		return isPhpDocIdentContinue(c)
	}

	type spanKey struct{ start, end int }
	seen := make(map[spanKey]bool)
	var edits []PhpDocEdit
	addEdit := func(start, end int) {
		key := spanKey{start: start, end: end}
		if seen[key] {
			return
		}
		seen[key] = true
		edits = append(edits, PhpDocEdit{Start: start, End: end, Text: newName})
	}

	scanBlock := func(block []byte, blockStart int) {
		// Class::member references.
		for i := 0; i+1 < len(block); i++ {
			if block[i] != ':' || block[i+1] != ':' {
				continue
			}
			classStart := i
			for classStart > 0 && isClassChar(block[classStart-1]) {
				classStart--
			}
			classTok := string(block[classStart:i])
			if !acceptedClasses[classTok] {
				continue
			}
			j := i + 2
			if j >= len(block) {
				continue
			}
			if block[j] == '$' {
				nameStart := j + 1
				if nameStart >= len(block) || !isPhpDocIdentStart(block[nameStart]) {
					i = j
					continue
				}
				nameEnd := nameStart
				for nameEnd < len(block) && isMemberChar(block[nameEnd]) {
					nameEnd++
				}
				boundaryOK := nameEnd >= len(block) || (block[nameEnd] != '\\' && block[nameEnd] != '$')
				if boundaryOK && string(block[nameStart:nameEnd]) == oldName && (mode == memberSelectAny || mode == memberSelectProperty) {
					addEdit(blockStart+nameStart, blockStart+nameEnd)
				}
				i = nameEnd - 1
				continue
			}
			if !isPhpDocIdentStart(block[j]) {
				continue
			}
			nameStart := j
			nameEnd := nameStart
			for nameEnd < len(block) && isMemberChar(block[nameEnd]) {
				nameEnd++
			}
			boundaryOK := nameEnd >= len(block) || (block[nameEnd] != '\\' && block[nameEnd] != '$')
			if boundaryOK && string(block[nameStart:nameEnd]) == oldName && (mode == memberSelectAny || mode == memberSelectMethod) {
				addEdit(blockStart+nameStart, blockStart+nameEnd)
			}
			i = nameEnd - 1
		}

		// $this->member references.
		for idx := 0; ; {
			found := bytes.Index(block[idx:], []byte("$this->"))
			if found < 0 {
				break
			}
			found += idx
			if found > 0 {
				prev := block[found-1]
				if isClassChar(prev) || prev == '$' {
					idx = found + 1
					continue
				}
			}
			pos := found + len("$this->")
			if pos >= len(block) || !isPhpDocIdentStart(block[pos]) {
				idx = found + 1
				continue
			}
			nameEnd := pos
			for nameEnd < len(block) && isMemberChar(block[nameEnd]) {
				nameEnd++
			}
			boundaryOK := nameEnd >= len(block) || (block[nameEnd] != '\\' && block[nameEnd] != '$')
			if boundaryOK && string(block[pos:nameEnd]) == oldName {
				k := nameEnd
				for k < len(block) && (block[k] == ' ' || block[k] == '\t') {
					k++
				}
				isCall := k < len(block) && block[k] == '('
				allowed := mode == memberSelectAny ||
					(mode == memberSelectProperty && !isCall) ||
					(mode == memberSelectMethod && isCall)
				if allowed {
					addEdit(blockStart+pos, blockStart+nameEnd)
				}
			}
			idx = nameEnd
		}
	}

	idx := 0
	for {
		start, end, ok := nextDocBlock(content, idx)
		if !ok {
			break
		}
		scanBlock(content[start:end], start)
		idx = end
	}
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].Start != edits[j].Start {
			return edits[i].Start < edits[j].Start
		}
		return edits[i].End < edits[j].End
	})
	return edits
}
