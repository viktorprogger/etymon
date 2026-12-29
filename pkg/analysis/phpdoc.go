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
	for _, blockSpan := range phpDocBlocks(content) {
		start, end := blockSpan.Start, blockSpan.End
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
	for _, blockSpan := range phpDocBlocks(content) {
		innerStart := blockSpan.Start + 3
		innerEnd := blockSpan.End - 2
		if innerEnd > innerStart {
			spans := scanPhpDocTagSpans(content[innerStart:innerEnd], innerStart)
			for _, span := range spans {
				if !isSupportedPhpDocTypeTag(span.Name) {
					continue
				}
				value := string(content[span.ValueStart:span.ValueEnd])
				result, ok := phpDocParseTagValue(span.Name, value, false)
				if !ok || !result.HasType || result.TypeEnd <= result.TypeStart {
					continue
				}
				ranges = append(ranges, PhpDocTypeRange{
					Start: span.ValueStart + result.TypeStart,
					End:   span.ValueStart + result.TypeEnd,
				})
			}
		}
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
		bound *phpDocTypeNode
	}
	var entries []entry
	declared := make(map[string]bool)

	data, spans := scanCommentPhpDocTags(comment)
	for _, span := range spans {
		if !isTemplateTagName(span.Name) {
			continue
		}
		value := string(data[span.ValueStart:span.ValueEnd])
		result, ok := phpDocParseTagValue(span.Name, value, false)
		if !ok {
			continue
		}
		var bound *phpDocTypeNode
		if result.HasType {
			bound = result.Type
		}
		for _, name := range result.TemplateNames {
			entries = append(entries, entry{name: name, bound: bound})
			declared[name] = true
		}
	}

	byName := make(map[string]int)
	out := make(TemplateParams, 0, len(entries))
	for _, e := range entries {
		param := TemplateParam{Name: e.name}
		if e.bound != nil {
			bound, _ := phpDocResolveTypeNode(e.bound, nil, "", declared)
			param.Bound = bound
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
		result, ok := phpDocParseTagValue(span.Name, value, false)
		if !ok || !result.HasType {
			continue
		}
		typ, _ := phpDocResolveTypeNode(result.Type, ns, selfClass, declared)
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
	for _, blockSpan := range phpDocBlocks(content) {
		start, end := blockSpan.Start, blockSpan.End
		block := content[start:end]
		info := phpDocNamespaceContextAt(contexts, start)
		replaceToken := newPhpDocFunctionTokenReplacer(info, oldFullName, newFullName, exists)
		for _, e := range findPhpDocFunctionRefEditsInBlock(block, replaceToken) {
			out = append(out, PhpDocEdit{Start: start + e.Start, End: start + e.End, Text: e.Text})
		}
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

// IsOffsetInsidePhpDoc reports whether the given byte offset is inside a real
// PHPDoc comment block in PHP source, using the same lexical classification as
// all other byte-content PHPDoc consumers.
func IsOffsetInsidePhpDoc(content []byte, offset int) bool {
	if offset < 0 || offset >= len(content) {
		return false
	}
	for _, block := range phpDocBlocks(content) {
		if offset >= block.Start && offset < block.End {
			return true
		}
	}
	return false
}

func findPhpDocEdits(content []byte, replaceToken func(string) (string, bool)) []PhpDocEdit {
	out := make([]PhpDocEdit, 0, 8)
	for _, blockSpan := range phpDocBlocks(content) {
		start, end := blockSpan.Start, blockSpan.End
		block := content[start:end]
		blockEdits := findPhpDocTypeEditsInBlock(block, replaceToken)
		for _, e := range blockEdits {
			out = append(out, PhpDocEdit{Start: start + e.Start, End: start + e.End, Text: e.Text})
		}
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

	out := make([]localEdit, 0, 8)
	spans := scanPhpDocTagSpans(inner, innerStart)
	for _, span := range spans {
		if !isSupportedPhpDocTypeTag(span.Name) {
			continue
		}
		value := string(block[span.ValueStart:span.ValueEnd])
		result, ok := phpDocParseTagValue(span.Name, value, true)
		if !ok || !result.HasType {
			continue
		}
		for _, tok := range result.Names {
			if tok.Start < result.TypeStart || tok.End > result.TypeEnd {
				continue
			}
			if repl, ok := replaceToken(value[tok.Start:tok.End]); ok {
				out = append(out, localEdit{
					Start: span.ValueStart + tok.Start,
					End:   span.ValueStart + tok.End,
					Text:  repl,
				})
			}
		}
	}

	// Inline tags like {@see Foo} or {@uses Foo} follow the inline-reference
	// path rather than the typed-tag grammar.
	out = append(out, findPhpDocInlineSymbolEdits(inner, innerStart, replaceToken)...)
	return out
}

// findPhpDocInlineSymbolEdits projects class-name tokens from inline
// {@see}/{@uses}/{@link} payloads. It is the inline-reference path, not a
// PHPDoc type-expression scanner.
func findPhpDocInlineSymbolEdits(inner []byte, innerStart int, replaceToken func(string) (string, bool)) []localEdit {
	out := make([]localEdit, 0, 2)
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
		out = append(out, scanPhpDocInlineSymbolTags(trimLeft, baseOffTrim, replaceToken)...)

		if lineEnd == len(inner) {
			break
		}
		lineStart = lineEnd + 1
	}
	return out
}

func scanPhpDocInlineSymbolTags(line []byte, baseOffset int, replaceToken func(string) (string, bool)) []localEdit {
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
		out = append(out, scanPhpDocInlineReferencePart(payload, baseOffset+k, replaceToken)...)
		i = end
	}
	return out
}

func scanPhpDocInlineReferencePart(part []byte, baseOffset int, replaceToken func(string) (string, bool)) []localEdit {
	var edits []localEdit
	for i := 0; i < len(part); i++ {
		c := part[i]
		if c == '\'' || c == '"' {
			j := i + 1
			for j < len(part) {
				if part[j] == '\\' {
					j += 2
					continue
				}
				if part[j] == c {
					j++
					break
				}
				j++
			}
			if j > len(part) {
				j = len(part)
			}
			i = j - 1
			continue
		}
		if c == '$' {
			j := i + 1
			for j < len(part) && isPhpDocIdentContinue(part[j]) {
				j++
			}
			i = j - 1
			continue
		}
		if c != '\\' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && c != '_' {
			continue
		}
		j := i
		for j < len(part) && (isPhpDocIdentContinue(part[j]) || part[j] == '\\') {
			j++
		}
		if j <= i {
			continue
		}
		if j+1 < len(part) && part[j] == '(' && part[j+1] == ')' {
			i = j - 1
			continue
		}
		tok := string(part[i:j])
		if repl, ok := replaceToken(tok); ok {
			edits = append(edits, localEdit{Start: baseOffset + i, End: baseOffset + j, Text: repl})
		}
		i = j - 1
	}
	return edits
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

// phpDocBlockSpan is a half-open byte range [Start, End) covering one real
// PHPDoc comment, including its `/**` opener and `*/` closer.
type phpDocBlockSpan struct {
	Start int
	End   int
}

// phpDocBlocks returns the real PHPDoc comment spans in content using one
// lexical pass over PHP source. A PHPDoc block is a `/** ... */` comment that
// appears in PHP mode; identical byte sequences inside strings, heredocs,
// nowdocs, line comments, ordinary block comments, or inline HTML are not
// PHPDoc blocks. Bare docblock snippets without an opening PHP tag remain
// supported when the snippet starts with a docblock.
func phpDocBlocks(content []byte) []phpDocBlockSpan {
	if len(content) == 0 {
		return nil
	}
	spans, sawOpen := scanPhpDocBlocks(content, false)
	if sawOpen || len(spans) > 0 {
		return spans
	}
	if !looksLikeBarePhpDocSnippet(content) {
		return nil
	}
	spans, _ = scanPhpDocBlocks(content, true)
	return spans
}

// scanPhpDocBlocks lexically walks content, starting either in inline-HTML
// mode (normal PHP files) or in PHP mode (bare PHPDoc snippets), and collects
// real PHPDoc comment spans. It tracks PHP/HTML transitions through `<?php`,
// `<?=`, `<?`, and `?>`, and skips quoted strings, heredocs/nowdocs, line
// comments, attributes, and ordinary block comments so they can never expose
// fake PHPDoc-looking text. Unterminated literals/comments consume the rest of
// the input (skipping rather than emitting uncertain facts).
func scanPhpDocBlocks(content []byte, startInPHP bool) ([]phpDocBlockSpan, bool) {
	var spans []phpDocBlockSpan
	inPHP := startInPHP
	sawOpen := startInPHP
	for i := 0; i < len(content); {
		if !inPHP {
			if content[i] == '<' {
				if tagEnd, ok := phpOpenTagEnd(content, i, len(content)); ok {
					inPHP = true
					sawOpen = true
					i = tagEnd
					continue
				}
			}
			i++
			continue
		}
		c := content[i]
		switch {
		case c == '?' && i+1 < len(content) && content[i+1] == '>':
			inPHP = false
			i += 2
		case c == '\'' || c == '"' || c == '`':
			i = skipPHPQuotedString(content, i, len(content))
		case c == '/' && i+1 < len(content) && content[i+1] == '/':
			i = skipPHPLineComment(content, i, len(content))
		case c == '#' && i+1 < len(content) && content[i+1] == '[':
			i = skipPHP8Attribute(content, i, len(content))
		case c == '#':
			i = skipPHPLineComment(content, i, len(content))
		case c == '/' && i+1 < len(content) && content[i+1] == '*':
			if i+2 < len(content) && content[i+2] == '*' {
				end := findDocBlockEnd(content, i)
				if end < 0 {
					return spans, sawOpen
				}
				spans = append(spans, phpDocBlockSpan{Start: i, End: end})
				i = end
				continue
			}
			i = skipPHPBlockComment(content, i, len(content))
		case c == '<' && i+2 < len(content) && content[i+1] == '<' && content[i+2] == '<':
			i = skipPHPHeredoc(content, i)
		default:
			i++
		}
	}
	return spans, sawOpen
}

func looksLikeBarePhpDocSnippet(content []byte) bool {
	i := 0
	if len(content) >= 3 && content[0] == 0xEF && content[1] == 0xBB && content[2] == 0xBF {
		i = 3
	}
	for i < len(content) && isPHPSpaceByte(content[i]) {
		i++
	}
	return i+2 < len(content) && content[i] == '/' && content[i+1] == '*' && content[i+2] == '*'
}

func nextDocBlock(content []byte, from int) (int, int, bool) {
	if from < 0 {
		from = 0
	}
	for _, span := range phpDocBlocks(content) {
		if span.Start >= from {
			return span.Start, span.End, true
		}
	}
	return 0, 0, false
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

type phpDocNameToken struct {
	Start int
	End   int
}

type phpDocTypeNodeKind uint8

const (
	phpDocNodeName phpDocTypeNodeKind = iota
	phpDocNodeUnion
	phpDocNodeIntersection
	phpDocNodeNullable
	phpDocNodePostfixArray
	phpDocNodeGroup
	phpDocNodeGeneric
	phpDocNodeQuoted
	phpDocNodeShape
)

// phpDocTypeNode is the canonical syntax representation of a PHPDoc type
// expression. It is produced once by phpDocTypeParser and consumed by type
// resolution (typeinfo.go) and by name-token projection (phpdoc.go). Node
// offsets are relative to the parsed tag value string.
type phpDocTypeNode struct {
	Kind              phpDocTypeNodeKind
	Name              string
	NameStart         int
	NameEnd           int
	Start             int
	End               int
	BaseEnd           int
	Closed            bool
	QuoteCut          int
	CallableSignature bool
	Children          []*phpDocTypeNode
	Args              []*phpDocTypeNode
}

type phpDocTypeParseOptions struct {
	allowFormalMarkers bool
	allowOuterFormal   bool
}

type phpDocTypeParseResult struct {
	Root     *phpDocTypeNode
	Valid    bool
	Start    int
	End      int
	MetaEnd  int
	ParseEnd int
	Names    []phpDocNameToken
}

type phpDocTypeParser struct {
	src        string
	pos        int
	invalid    bool
	names      []phpDocNameToken
	metaEnd    int
	parenDepth int
}

func isPhpDocTypeNameChar(c byte) bool {
	if isPhpDocIdentContinue(c) {
		return true
	}
	return c == '\\' || c == '-' || c == '$'
}

func phpDocExactThisToken(s string, pos int) bool {
	if pos < 0 || pos >= len(s) || !strings.HasPrefix(s[pos:], "$this") {
		return false
	}
	after := pos + len("$this")
	return after >= len(s) || !isPhpDocTypeNameChar(s[after])
}

// phpDocQuotedStringEnd returns the offset just past the closing quote of the
// quoted string starting at start, or -1 if the quote is unterminated.
func phpDocQuotedStringEnd(s string, start int) int {
	if start < 0 || start >= len(s) {
		return -1
	}
	quote := s[start]
	if quote != '\'' && quote != '"' {
		return -1
	}
	for i := start + 1; i < len(s); {
		switch s[i] {
		case '\\':
			i += 2
			continue
		case quote:
			return i + 1
		}
		i++
	}
	return -1
}

// phpDocSkipBalanced returns the offset just past the delimiter matching the
// one at start. Nested same-kind delimiters and quoted strings (with escapes)
// are skipped. ok is false for an unterminated group or quote.
func phpDocSkipBalanced(s string, start int, open, close byte) (int, bool) {
	if start < 0 || start >= len(s) || s[start] != open {
		return start, false
	}
	depth := 0
	for i := start; i < len(s); {
		c := s[i]
		if c == '\'' || c == '"' {
			end := phpDocQuotedStringEnd(s, i)
			if end < 0 {
				return start, false
			}
			i = end
			continue
		}
		if c == open {
			depth++
		} else if c == close {
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
		i++
	}
	return start, false
}

func (p *phpDocTypeParser) skipSpaces() {
	p.pos = phpDocSkipSpaces(p.src, p.pos)
}

func (p *phpDocTypeParser) parseVariableAt(pos int) (name string, end int, ok bool) {
	if pos < 0 || pos >= len(p.src) || p.src[pos] != '$' {
		return "", pos, false
	}
	end = pos + 1
	if end >= len(p.src) || !isPhpDocIdentStart(p.src[end]) {
		return "", pos, false
	}
	for end < len(p.src) && isPhpDocIdentContinue(p.src[end]) {
		end++
	}
	return p.src[pos:end], end, true
}

func (p *phpDocTypeParser) parseMarkersAndVariable() (name string, end int, ok bool) {
	i := p.pos
	for {
		i = phpDocSkipSpaces(p.src, i)
		if i < len(p.src) && p.src[i] == '&' {
			i++
			continue
		}
		if strings.HasPrefix(p.src[i:], "...") {
			i += 3
			continue
		}
		break
	}
	i = phpDocSkipSpaces(p.src, i)
	if i >= len(p.src) || p.src[i] != '$' {
		return "", p.pos, false
	}
	return p.parseVariableAt(i)
}

func phpDocParseTypeExpression(src string, start int, opts phpDocTypeParseOptions) phpDocTypeParseResult {
	p := &phpDocTypeParser{src: src, pos: start}
	p.skipSpaces()
	typeStart := p.pos
	root := p.parseUnion(opts)
	parseEnd := p.pos
	if root == nil {
		return phpDocTypeParseResult{
			Valid:    false,
			Start:    typeStart,
			End:      typeStart,
			MetaEnd:  typeStart,
			ParseEnd: parseEnd,
		}
	}
	end := root.End
	metaEnd := end
	if p.metaEnd > metaEnd {
		metaEnd = p.metaEnd
	}
	if metaEnd > len(src) {
		metaEnd = len(src)
	}
	valid := !p.invalid && end > typeStart
	names := make([]phpDocNameToken, 0, len(p.names))
	for _, tok := range p.names {
		if tok.Start >= typeStart && tok.End <= end {
			names = append(names, tok)
		}
	}
	return phpDocTypeParseResult{
		Root:     root,
		Valid:    valid,
		Start:    typeStart,
		End:      end,
		MetaEnd:  metaEnd,
		ParseEnd: parseEnd,
		Names:    names,
	}
}

func (p *phpDocTypeParser) parseUnion(opts phpDocTypeParseOptions) *phpDocTypeNode {
	if p.pos >= len(p.src) {
		return nil
	}
	first := p.parseIntersection(opts)
	if first == nil {
		return nil
	}
	children := []*phpDocTypeNode{first}
	for {
		save := p.pos
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == '|' {
			p.pos++
			p.skipSpaces()
			rhs := p.parseIntersection(opts)
			if rhs == nil {
				p.invalid = true
				break
			}
			children = append(children, rhs)
			continue
		}
		p.pos = save
		break
	}
	if len(children) == 1 {
		return first
	}
	return &phpDocTypeNode{
		Kind:     phpDocNodeUnion,
		Start:    children[0].Start,
		End:      children[len(children)-1].End,
		QuoteCut: -1,
		Children: children,
	}
}

func (p *phpDocTypeParser) ampersandStartsFormalMarker(ampPos int) bool {
	next := phpDocSkipSpaces(p.src, ampPos+1)
	if next >= len(p.src) {
		return true
	}
	if p.src[next] == '&' {
		return true
	}
	if strings.HasPrefix(p.src[next:], "...") {
		return true
	}
	if p.src[next] == '$' && !phpDocExactThisToken(p.src, next) {
		return true
	}
	return false
}

func (p *phpDocTypeParser) parseIntersection(opts phpDocTypeParseOptions) *phpDocTypeNode {
	first := p.parsePostfix(opts)
	if first == nil {
		return nil
	}
	members := []*phpDocTypeNode{first}
	for {
		save := p.pos
		p.skipSpaces()
		if p.pos >= len(p.src) || p.src[p.pos] != '&' {
			p.pos = save
			break
		}
		if opts.allowFormalMarkers && p.ampersandStartsFormalMarker(p.pos) {
			p.pos = save
			break
		}
		p.pos++
		p.skipSpaces()
		rhs := p.parsePostfix(opts)
		if rhs == nil {
			p.invalid = true
			break
		}
		members = append(members, rhs)
	}
	if len(members) == 1 {
		return first
	}
	return &phpDocTypeNode{
		Kind:     phpDocNodeIntersection,
		Start:    members[0].Start,
		End:      members[len(members)-1].End,
		QuoteCut: -1,
		Children: members,
	}
}

func (p *phpDocTypeParser) parsePostfix(opts phpDocTypeParseOptions) *phpDocTypeNode {
	t := p.parsePrimary(opts)
	if t == nil {
		return nil
	}
	for {
		save := p.pos
		p.skipSpaces()
		if strings.HasPrefix(p.src[p.pos:], "[]") {
			p.pos += 2
			t = &phpDocTypeNode{
				Kind:     phpDocNodePostfixArray,
				Start:    t.Start,
				End:      p.pos,
				QuoteCut: -1,
				Children: []*phpDocTypeNode{t},
			}
			continue
		}
		p.pos = save
		break
	}
	return t
}

func (p *phpDocTypeParser) parsePrimary(opts phpDocTypeParseOptions) *phpDocTypeNode {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return nil
	}
	start := p.pos
	switch p.src[p.pos] {
	case '?':
		p.pos++
		inner := p.parsePrimary(phpDocTypeParseOptions{})
		if inner == nil {
			p.invalid = true
			return &phpDocTypeNode{Kind: phpDocNodeNullable, Start: start, End: p.pos, QuoteCut: -1}
		}
		return &phpDocTypeNode{
			Kind:     phpDocNodeNullable,
			Start:    start,
			End:      inner.End,
			QuoteCut: -1,
			Children: []*phpDocTypeNode{inner},
		}
	case '(':
		p.pos++
		p.parenDepth++
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ')' {
			p.parenDepth--
			p.invalid = true
			p.pos++
			return &phpDocTypeNode{Kind: phpDocNodeGroup, Start: start, End: p.pos, QuoteCut: -1}
		}
		inner := p.parseUnion(phpDocTypeParseOptions{})
		p.parenDepth--
		if inner == nil {
			p.invalid = true
			if end, ok := phpDocSkipBalanced(p.src, start, '(', ')'); ok {
				p.pos = end
			} else {
				p.pos = len(p.src)
			}
			return &phpDocTypeNode{Kind: phpDocNodeGroup, Start: start, End: p.pos, QuoteCut: -1}
		}
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ')' {
			p.pos++
		} else {
			p.invalid = true
			p.pos = len(p.src)
		}
		return &phpDocTypeNode{
			Kind:     phpDocNodeGroup,
			Start:    start,
			End:      p.pos,
			QuoteCut: -1,
			Children: []*phpDocTypeNode{inner},
		}
	case '\'', '"':
		end := phpDocQuotedStringEnd(p.src, p.pos)
		if end < 0 {
			p.invalid = true
			p.pos = len(p.src)
			return &phpDocTypeNode{Kind: phpDocNodeQuoted, Start: start, End: p.pos, QuoteCut: -1}
		}
		p.pos = end
		return &phpDocTypeNode{Kind: phpDocNodeQuoted, Start: start, End: end, QuoteCut: -1}
	default:
		return p.parseNamed(opts)
	}
}

func phpDocDirectQuoteStart(n *phpDocTypeNode) int {
	if n == nil {
		return -1
	}
	switch n.Kind {
	case phpDocNodeQuoted:
		return n.Start
	case phpDocNodeUnion, phpDocNodeIntersection:
		best := -1
		for _, ch := range n.Children {
			q := phpDocDirectQuoteStart(ch)
			if q >= 0 && (best < 0 || q < best) {
				best = q
			}
		}
		return best
	case phpDocNodeNullable, phpDocNodePostfixArray, phpDocNodeGroup:
		if len(n.Children) == 1 {
			return phpDocDirectQuoteStart(n.Children[0])
		}
		return -1
	case phpDocNodeName, phpDocNodeGeneric, phpDocNodeShape:
		return -1
	}
	return -1
}

func (p *phpDocTypeParser) hasGenericClosingAhead(pos int) bool {
	depth := 0
	for i := pos; i < len(p.src); {
		c := p.src[i]
		switch c {
		case '\'', '"':
			end := phpDocQuotedStringEnd(p.src, i)
			if end < 0 {
				return false
			}
			i = end
		case '(', '[', '{':
			closing := byte(')')
			if c == '[' {
				closing = ']'
			} else if c == '{' {
				closing = '}'
			}
			end, ok := phpDocSkipBalanced(p.src, i, c, closing)
			if !ok {
				return false
			}
			i = end
		case '<':
			depth++
			i++
		case '>':
			if depth == 0 {
				return true
			}
			depth--
			i++
		default:
			i++
		}
	}
	return false
}

func phpDocRemainderInvalid(s string) bool {
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case '\'', '"':
			end := phpDocQuotedStringEnd(s, i)
			if end < 0 {
				return true
			}
			i = end
		case '$':
			if phpDocExactThisToken(s, i) {
				i += len("$this")
				continue
			}
			return true
		case '(', '[', '{', '<':
			closing := byte(')')
			switch c {
			case '[':
				closing = ']'
			case '{':
				closing = '}'
			case '<':
				closing = '>'
			}
			end, ok := phpDocSkipBalanced(s, i, c, closing)
			if !ok {
				return true
			}
			i = end
		default:
			i++
		}
	}
	return false
}

func (p *phpDocTypeParser) parseGenericSuffix(base *phpDocTypeNode, opts phpDocTypeParseOptions) *phpDocTypeNode {
	p.pos++ // consume '<'
	var args []*phpDocTypeNode
	closed := false
	lastWasArg := false
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			break
		}
		if p.src[p.pos] == '>' {
			p.pos++
			closed = true
			break
		}
		if p.src[p.pos] == ',' {
			if !lastWasArg {
				p.invalid = true
			}
			p.pos++
			lastWasArg = false
			continue
		}
		argStart := p.pos
		arg := p.parseUnion(phpDocTypeParseOptions{})
		if arg == nil || p.pos <= argStart {
			p.invalid = true
			if p.pos < len(p.src) {
				p.pos++
			}
			if p.pos >= len(p.src) {
				break
			}
			continue
		}
		args = append(args, arg)
		lastWasArg = true
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
			lastWasArg = false
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == '>' {
			p.pos++
			closed = true
			break
		}
		if p.pos >= len(p.src) {
			break
		}
		if !p.hasGenericClosingAhead(p.pos) {
			if phpDocRemainderInvalid(p.src[p.pos:]) {
				p.invalid = true
			}
			p.pos = len(p.src)
			break
		}
		p.invalid = true
		p.pos = len(p.src)
		break
	}
	quoteCut := -1
	for _, arg := range args {
		if q := phpDocDirectQuoteStart(arg); q >= 0 && (quoteCut < 0 || q < quoteCut) {
			quoteCut = q
		}
	}
	node := &phpDocTypeNode{
		Kind:      phpDocNodeGeneric,
		Name:      base.Name,
		NameStart: base.NameStart,
		NameEnd:   base.NameEnd,
		Start:     base.Start,
		BaseEnd:   base.NameEnd,
		Closed:    closed,
		QuoteCut:  quoteCut,
		Args:      args,
	}
	if closed {
		node.End = p.pos
	} else {
		node.End = base.NameEnd
		if p.pos > p.metaEnd {
			p.metaEnd = p.pos
		}
		if p.metaEnd < p.pos {
			p.metaEnd = p.pos
		}
	}
	return node
}

// isLegacyArrayShapeSuffix reports whether the identifier is the legacy
// array-shape base name followed by its parenthesized shape body.
func isLegacyArrayShapeSuffix(base *phpDocTypeNode, pos int, src string) bool {
	if base == nil || base.Kind != phpDocNodeName || !strings.EqualFold(base.Name, "array") {
		return false
	}
	return pos < len(src) && src[pos] == '('
}

// parseLegacyShapeSuffix parses the legacy `array('key' => Type, ...)`
// type-expression form through the canonical parser. Quoted keys and quoted
// values are opaque; only value type names are collected, and the accepted
// span covers the whole shape through its closing parenthes.
func (p *phpDocTypeParser) parseLegacyShapeSuffix(base *phpDocTypeNode) *phpDocTypeNode {
	shape := &phpDocTypeNode{Kind: phpDocNodeShape, Start: base.Start, End: p.pos, QuoteCut: -1}
	p.pos++ // consume '('
	p.parenDepth++
	closed := false
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			p.invalid = true
			break
		}
		if p.src[p.pos] == ')' {
			p.pos++
			closed = true
			break
		}
		if !p.parseLegacyShapeKey() {
			p.invalid = true
			break
		}
		p.skipSpaces()
		if !strings.HasPrefix(p.src[p.pos:], "=>") {
			p.invalid = true
			break
		}
		p.pos += 2
		p.skipSpaces()
		if p.pos >= len(p.src) || p.src[p.pos] == ')' || p.src[p.pos] == ',' {
			p.invalid = true
			break
		}
		valueStart := p.pos
		v := p.parseUnion(phpDocTypeParseOptions{})
		if v == nil || p.pos <= valueStart {
			p.invalid = true
			break
		}
		p.skipSpaces()
		if p.pos >= len(p.src) {
			p.invalid = true
			break
		}
		switch p.src[p.pos] {
		case ')':
			p.pos++
			closed = true
		case ',':
			p.pos++
			p.skipSpaces()
			if p.pos < len(p.src) && p.src[p.pos] == ')' {
				p.pos++
				closed = true
			} else if p.pos < len(p.src) && p.src[p.pos] == ',' {
				p.invalid = true
			}
		default:
			p.invalid = true
		}
		if closed || p.invalid {
			break
		}
	}
	p.parenDepth--
	if closed && p.parenDepth == 0 && p.pos < len(p.src) && p.src[p.pos] == ')' {
		p.invalid = true
	}
	shape.End = p.pos
	return shape
}

func (p *phpDocTypeParser) parseLegacyShapeKey() bool {
	if p.pos >= len(p.src) {
		return false
	}
	if p.src[p.pos] == '\'' || p.src[p.pos] == '"' {
		end := phpDocQuotedStringEnd(p.src, p.pos)
		if end < 0 {
			p.pos = len(p.src)
			return false
		}
		p.pos = end
		return true
	}
	start := p.pos
	first := p.src[p.pos]
	if !isPhpDocIdentStart(first) && (first < '0' || first > '9') {
		return false
	}
	p.pos++
	for p.pos < len(p.src) && (isPhpDocIdentContinue(p.src[p.pos]) || p.src[p.pos] == '-') {
		p.pos++
	}
	return p.pos > start
}

func (p *phpDocTypeParser) parseShapeSuffix(base *phpDocTypeNode) *phpDocTypeNode {
	shape := &phpDocTypeNode{Kind: phpDocNodeShape, Start: base.Start, End: p.pos, QuoteCut: -1}
	p.pos++ // consume '{'
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			p.invalid = true
			shape.End = p.pos
			return shape
		}
		if p.src[p.pos] == '}' {
			p.pos++
			shape.End = p.pos
			return shape
		}
		if p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		p.parseShapeEntry()
		if p.invalid {
			p.pos = len(p.src)
			shape.End = p.pos
			return shape
		}
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == '}' {
			p.pos++
			shape.End = p.pos
			return shape
		}
		p.invalid = true
		p.pos = len(p.src)
		shape.End = p.pos
		return shape
	}
}

func (p *phpDocTypeParser) parseShapeEntry() {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		p.invalid = true
		return
	}
	if p.src[p.pos] == '\'' || p.src[p.pos] == '"' {
		end := phpDocQuotedStringEnd(p.src, p.pos)
		if end < 0 {
			p.invalid = true
			p.pos = len(p.src)
			return
		}
		j := phpDocSkipSpaces(p.src, end)
		if j < len(p.src) && p.src[j] == '?' {
			j = phpDocSkipSpaces(p.src, j+1)
		}
		if j < len(p.src) && p.src[j] == ':' && !(j+1 < len(p.src) && p.src[j+1] == ':') {
			p.pos = j + 1
			p.parseShapeValue()
			return
		}
		p.pos = end
		return
	}
	keyEnd := p.pos
	for keyEnd < len(p.src) && (isPhpDocIdentContinue(p.src[keyEnd]) || p.src[keyEnd] == '-') {
		keyEnd++
	}
	if keyEnd > p.pos {
		j := phpDocSkipSpaces(p.src, keyEnd)
		if j < len(p.src) && p.src[j] == '?' {
			j = phpDocSkipSpaces(p.src, j+1)
		}
		if j < len(p.src) && p.src[j] == ':' && !(j+1 < len(p.src) && p.src[j+1] == ':') {
			p.pos = j + 1
			p.parseShapeValue()
			return
		}
	}
	p.parseShapeValue()
}

func (p *phpDocTypeParser) parseShapeValue() {
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] == '}' || p.src[p.pos] == ',' {
		p.invalid = true
		return
	}
	v := p.parseUnion(phpDocTypeParseOptions{})
	if v == nil {
		p.invalid = true
		if p.pos < len(p.src) && p.src[p.pos] != '}' && p.src[p.pos] != ',' {
			p.pos++
		}
		return
	}
	save := p.pos
	p.skipSpaces()
	if p.pos < len(p.src) && p.src[p.pos] != '}' && p.src[p.pos] != ',' {
		p.invalid = true
		p.pos = save
		return
	}
	p.pos = save
}

func (p *phpDocTypeParser) parseCallableParamDefault() bool {
	save := p.pos
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] != '=' {
		p.pos = save
		return true
	}
	p.pos++
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] == ')' || p.src[p.pos] == ',' {
		p.invalid = true
		return false
	}
	depth := 0
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch c {
		case '\'', '"':
			end := phpDocQuotedStringEnd(p.src, p.pos)
			if end < 0 {
				p.invalid = true
				p.pos = len(p.src)
				return false
			}
			p.pos = end
		case '(', '[', '{':
			depth++
			p.pos++
		case ')', ']', '}':
			if depth == 0 && c == ')' {
				return true
			}
			if depth > 0 {
				depth--
			}
			p.pos++
		case ',':
			if depth == 0 {
				return true
			}
			p.pos++
		case '$':
			if !phpDocExactThisToken(p.src, p.pos) {
				p.invalid = true
				return false
			}
			p.pos += len("$this")
		default:
			p.pos++
		}
	}
	return true
}

func (p *phpDocTypeParser) parseCallableParam() bool {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return false
	}
	if p.src[p.pos] == '&' || strings.HasPrefix(p.src[p.pos:], "...") ||
		(p.src[p.pos] == '$' && !phpDocExactThisToken(p.src, p.pos)) {
		name, end, ok := p.parseMarkersAndVariable()
		if !ok || name == "$this" {
			p.invalid = true
			return false
		}
		p.pos = end
		return p.parseCallableParamDefault()
	}
	typeStart := p.pos
	pt := p.parseUnion(phpDocTypeParseOptions{allowFormalMarkers: true, allowOuterFormal: true})
	if pt == nil || p.pos <= typeStart {
		p.invalid = true
		return false
	}
	save := p.pos
	p.skipSpaces()
	hasMarker := false
	hasByRef := false
	for {
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == '&' {
			hasMarker = true
			hasByRef = true
			p.pos++
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], "...") {
			hasMarker = true
			p.pos += 3
			continue
		}
		break
	}
	p.skipSpaces()
	hasFormal := false
	if p.pos < len(p.src) && p.src[p.pos] == '$' {
		name, end, ok := p.parseVariableAt(p.pos)
		if !ok || name == "$this" {
			p.invalid = true
			return false
		}
		p.pos = end
		hasFormal = true
	} else {
		if hasByRef {
			p.invalid = true
			return false
		}
		if !hasMarker {
			p.pos = save
		}
	}
	if !hasFormal {
		if pt.Kind == phpDocNodeName && pt.Name == "$this" {
			p.invalid = true
			return false
		}
	}
	return p.parseCallableParamDefault()
}

func (p *phpDocTypeParser) colonFollowedByFormal(pos int) bool {
	i := phpDocSkipSpaces(p.src, pos)
	for {
		i = phpDocSkipSpaces(p.src, i)
		if i < len(p.src) && p.src[i] == '&' {
			i++
			continue
		}
		if strings.HasPrefix(p.src[i:], "...") {
			i += 3
			continue
		}
		break
	}
	i = phpDocSkipSpaces(p.src, i)
	if i >= len(p.src) || p.src[i] != '$' || phpDocExactThisToken(p.src, i) {
		return false
	}
	_, _, ok := p.parseVariableAt(i)
	return ok
}

func (p *phpDocTypeParser) parseCallableSignature(opts phpDocTypeParseOptions) (int, bool) {
	p.pos++ // consume '('
	p.parenDepth++
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			p.parenDepth--
			p.invalid = true
			return p.pos, false
		}
		if p.src[p.pos] == ')' {
			p.pos++
			break
		}
		if !p.parseCallableParam() {
			p.parenDepth--
			p.invalid = true
			return p.pos, false
		}
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == ')' {
			p.pos++
			break
		}
		p.parenDepth--
		p.invalid = true
		return p.pos, false
	}
	p.parenDepth--
	afterParen := p.pos
	save := p.pos
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] != ':' {
		p.pos = save
		return afterParen, true
	}
	colon := p.pos
	retLook := phpDocSkipSpaces(p.src, colon+1)
	if opts.allowOuterFormal && p.colonFollowedByFormal(retLook) {
		p.pos = colon + 1
		return afterParen, true
	}
	if retLook >= len(p.src) {
		p.pos = colon + 1
		return afterParen, true
	}
	p.pos = retLook
	ret := p.parseUnion(opts)
	if ret == nil {
		p.invalid = true
		return afterParen, false
	}
	if p.pos < ret.End {
		p.pos = ret.End
	}
	return ret.End, true
}

func (p *phpDocTypeParser) parseNamed(opts phpDocTypeParseOptions) *phpDocTypeNode {
	p.skipSpaces()
	start := p.pos
	for p.pos < len(p.src) && isPhpDocTypeNameChar(p.src[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		p.invalid = true
		if p.pos < len(p.src) {
			p.pos++
		}
		return nil
	}
	raw := p.src[start:p.pos]
	nameEnd := p.pos
	invalidName := strings.Contains(raw, "$") && raw != "$this"
	if !invalidName && strings.Contains(raw, "\\") {
		trimmed := strings.TrimPrefix(raw, "\\")
		if trimmed == "" || strings.HasSuffix(trimmed, "\\") || strings.Contains(raw, "\\\\") {
			invalidName = true
		}
	}
	if invalidName {
		p.invalid = true
		return &phpDocTypeNode{
			Kind:      phpDocNodeName,
			Name:      raw,
			NameStart: start,
			NameEnd:   nameEnd,
			Start:     start,
			End:       nameEnd,
			QuoteCut:  -1,
		}
	}
	if raw != "$this" {
		p.names = append(p.names, phpDocNameToken{Start: start, End: nameEnd})
	}
	node := &phpDocTypeNode{
		Kind:      phpDocNodeName,
		Name:      raw,
		NameStart: start,
		NameEnd:   nameEnd,
		Start:     start,
		End:       nameEnd,
		QuoteCut:  -1,
	}
	node.End = p.parseClassConstantSuffix(node.End)
	saveAfterName := p.pos
	p.skipSpaces()
	if p.pos < len(p.src) && p.src[p.pos] == '<' {
		node = p.parseGenericSuffix(node, opts)
	} else {
		p.pos = saveAfterName
	}
	if p.pos < len(p.src) && p.src[p.pos] == '{' {
		node = p.parseShapeSuffix(node)
	}
	if isLegacyArrayShapeSuffix(node, p.pos, p.src) {
		node = p.parseLegacyShapeSuffix(node)
	}
	if node.Kind == phpDocNodeName {
		lower := strings.ToLower(node.Name)
		if lower == "callable" || lower == "closure" || strings.HasSuffix(lower, "\\closure") {
			save := p.pos
			p.skipSpaces()
			if p.pos < len(p.src) && p.src[p.pos] == '(' {
				end, ok := p.parseCallableSignature(opts)
				if !ok {
					p.invalid = true
				}
				if end > node.End {
					node.End = end
				}
				node.CallableSignature = true
			} else {
				p.pos = save
			}
		}
	}
	return node
}

func phpDocVariadicDotsAt(s string, pos int) bool {
	if !strings.HasPrefix(s[pos:], "...") {
		return false
	}
	return pos+3 >= len(s) || s[pos+3] != '.'
}

func (p *phpDocTypeParser) parseClassConstantSuffix(pos int) int {
	if pos+1 >= len(p.src) || p.src[pos] != ':' || p.src[pos+1] != ':' {
		return pos
	}
	nameStart := pos + 2
	if nameStart >= len(p.src) {
		p.invalid = true
		return pos
	}
	end := 0
	if p.src[nameStart] == '*' {
		end = nameStart + 1
	} else if isPhpDocIdentStart(p.src[nameStart]) {
		end = nameStart + 1
		for end < len(p.src) && isPhpDocIdentContinue(p.src[end]) {
			end++
		}
	} else {
		p.invalid = true
		return pos
	}
	boundary := phpDocTypeBoundaryAt(p.src, end) || phpDocVariadicDotsAt(p.src, end)
	if !boundary {
		p.invalid = true
		return pos
	}
	if p.src[nameStart] == '*' {
		if next := phpDocSkipSpaces(p.src, end); next < len(p.src) && p.src[next] == '*' {
			p.invalid = true
			return pos
		}
	}
	p.pos = end
	return end
}

type phpDocTagResult struct {
	HasType       bool
	TypeStart     int
	TypeEnd       int
	MetaEnd       int
	Type          *phpDocTypeNode
	Names         []phpDocNameToken
	Formal        string
	TemplateNames []string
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

// phpDocTypeBoundaryAt reports whether the tail at pos legally terminates a
// parsed type expression. End of input, whitespace, structural delimiters,
// closing brackets, and union/intersection operators are boundaries; a single
// ':' starts a trailing description and is also a boundary. An unparsed "::"
// class-constant chain is not a valid boundary.
func phpDocTypeBoundaryAt(s string, pos int) bool {
	if pos >= len(s) {
		return true
	}
	switch s[pos] {
	case ' ', '\t', '\r', '\n', '>', '}', ',', ')', ']', '|', '&', '[':
		return true
	case ':':
		return pos+1 >= len(s) || s[pos+1] != ':'
	}
	return false
}

func phpDocTypeTailStartsInvalidOperator(s string, pos int) bool {
	i := phpDocSkipSpaces(s, pos)
	if i >= len(s) {
		return false
	}
	switch s[i] {
	case ',', '|', '&':
		return true
	case ':':
		return !phpDocTypeBoundaryAt(s, i)
	}
	return false
}

func phpDocTailStartsExtraFormal(s string, pos int) bool {
	i := phpDocSkipSpaces(s, pos)
	for {
		i = phpDocSkipSpaces(s, i)
		if i < len(s) && s[i] == '&' {
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "...") {
			i += 3
			continue
		}
		break
	}
	i = phpDocSkipSpaces(s, i)
	if i >= len(s) || s[i] != '$' {
		return false
	}
	j := i + 1
	if j >= len(s) || !isPhpDocIdentStart(s[j]) {
		return false
	}
	for j < len(s) && isPhpDocIdentContinue(s[j]) {
		j++
	}
	return true
}

func phpDocTypeNameIsExplicit(raw string, inParen bool) bool {
	if raw == "$this" || raw == "self" || raw == "static" || raw == "parent" {
		return true
	}
	lower := strings.ToLower(raw)
	if _, ok := builtinTypes[lower]; ok {
		return true
	}
	if strings.Contains(raw, "\\") {
		return true
	}
	return inParen && raw != "" && raw[0] >= 'A' && raw[0] <= 'Z'
}

// phpDocTypeNodeIsExplicit reports whether the parsed node is an explicit type
// form rather than a bare implicit class-like word. A generic suffix only makes
// an implicit class-like base explicit when it is syntactically attached; a
// whitespace-separated '<...>' after a bare word is a trailing description.
func phpDocTypeNodeIsExplicit(src string, n *phpDocTypeNode, inParen bool) bool {
	if n == nil {
		return false
	}
	switch n.Kind {
	case phpDocNodeNullable, phpDocNodePostfixArray, phpDocNodeUnion, phpDocNodeIntersection, phpDocNodeShape:
		return true
	case phpDocNodeGeneric:
		if phpDocTypeNameIsExplicit(n.Name, false) {
			return true
		}
		if n.NameEnd >= 0 && n.NameEnd < len(src) {
			if src[n.NameEnd] == '<' || strings.HasPrefix(src[n.NameEnd:], "::") {
				return true
			}
		}
		return false
	case phpDocNodeGroup:
		if len(n.Children) == 1 {
			return phpDocTypeNodeIsExplicit(src, n.Children[0], true)
		}
		return false
	case phpDocNodeName:
		if n.CallableSignature || n.End > n.NameEnd {
			return true
		}
		return phpDocTypeNameIsExplicit(n.Name, inParen)
	}
	return false
}

func phpDocParseFormalSuffixAt(s string, pos int, allowMarkers bool) (formal string, end int, ok bool) {
	i := phpDocSkipSpaces(s, pos)
	markers := 0
	if allowMarkers {
		for {
			i = phpDocSkipSpaces(s, i)
			if i < len(s) && s[i] == '&' {
				markers++
				i++
				continue
			}
			if strings.HasPrefix(s[i:], "...") {
				markers++
				i += 3
				continue
			}
			break
		}
	}
	i = phpDocSkipSpaces(s, i)
	if i >= len(s) || s[i] != '$' {
		if markers > 0 {
			return "", 0, false
		}
		return "", i, true
	}
	name, endTok, matched := phpDocParseVariableToken(s, i)
	if !matched || name == "$this" {
		return "", 0, false
	}
	if tail := phpDocSkipSpaces(s, endTok); tail < len(s) {
		switch s[tail] {
		case ':':
			if !phpDocTypeBoundaryAt(s, tail) {
				return "", 0, false
			}
		case ',':
			if phpDocTailStartsExtraFormal(s, tail+1) {
				return "", 0, false
			}
		}
	}
	if phpDocTailStartsExtraFormal(s, endTok) {
		return "", 0, false
	}
	return name, endTok, true
}

func phpDocParseVariableToken(s string, pos int) (name string, end int, ok bool) {
	if pos < 0 || pos >= len(s) || s[pos] != '$' {
		return "", pos, false
	}
	end = pos + 1
	if end >= len(s) || !isPhpDocIdentStart(s[end]) {
		return "", pos, false
	}
	for end < len(s) && isPhpDocIdentContinue(s[end]) {
		end++
	}
	return s[pos:end], end, true
}

func phpDocParseVariableFirstTagValue(value string) (phpDocTagResult, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) || !phpDocIsVarFirstStart(value, start) {
		return phpDocTagResult{}, false
	}
	p := &phpDocTypeParser{src: value, pos: start}
	name, endTok, ok := p.parseMarkersAndVariable()
	if !ok || name == "$this" {
		return phpDocTagResult{}, false
	}
	typeStart := phpDocSkipSpaces(value, endTok)
	if typeStart >= len(value) {
		return phpDocTagResult{}, false
	}
	res := phpDocParseTypeExpression(value, typeStart, phpDocTypeParseOptions{})
	if !res.Valid || res.Root == nil || res.End <= res.Start {
		return phpDocTagResult{}, false
	}
	tailPos := res.End
	if res.MetaEnd > tailPos {
		tailPos = res.MetaEnd
	}
	if res.ParseEnd > tailPos {
		tailPos = res.ParseEnd
	}
	if phpDocTailStartsExtraFormal(value, tailPos) {
		return phpDocTagResult{}, false
	}
	if phpDocTypeTailStartsInvalidOperator(value, tailPos) {
		return phpDocTagResult{}, false
	}
	explicit := phpDocTypeNodeIsExplicit(value, res.Root, false)
	needsExplicit := value[res.Start] == '(' ||
		phpDocTrailingNonEmpty(value, tailPos) ||
		(res.Root.Kind == phpDocNodeGeneric && !explicit)
	if needsExplicit && !explicit {
		return phpDocTagResult{}, false
	}
	return phpDocTagResult{
		HasType:   true,
		TypeStart: res.Start,
		TypeEnd:   res.End,
		MetaEnd:   res.MetaEnd,
		Type:      res.Root,
		Names:     res.Names,
		Formal:    name,
	}, true
}

func phpDocParseParamTagValue(value string) (phpDocTagResult, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return phpDocTagResult{}, false
	}
	if phpDocIsVarFirstStart(value, start) {
		return phpDocParseVariableFirstTagValue(value)
	}
	opts := phpDocTypeParseOptions{allowFormalMarkers: true, allowOuterFormal: true}
	res := phpDocParseTypeExpression(value, start, opts)
	if !res.Valid || res.Root == nil || res.End <= res.Start {
		return phpDocTagResult{}, false
	}
	formal, _, ok := phpDocParseFormalSuffixAt(value, res.ParseEnd, true)
	if !ok || formal == "" {
		return phpDocTagResult{}, false
	}
	return phpDocTagResult{
		HasType:   true,
		TypeStart: res.Start,
		TypeEnd:   res.End,
		MetaEnd:   res.MetaEnd,
		Type:      res.Root,
		Names:     res.Names,
		Formal:    formal,
	}, true
}

func phpDocParseVarTagValue(value string) (phpDocTagResult, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return phpDocTagResult{}, false
	}
	if phpDocIsVarFirstStart(value, start) {
		return phpDocParseVariableFirstTagValue(value)
	}
	opts := phpDocTypeParseOptions{allowOuterFormal: true}
	res := phpDocParseTypeExpression(value, start, opts)
	if !res.Valid || res.Root == nil || res.End <= res.Start {
		return phpDocTagResult{}, false
	}
	formal, _, ok := phpDocParseFormalSuffixAt(value, res.ParseEnd, false)
	if !ok {
		return phpDocTagResult{}, false
	}
	if formal == "" {
		if phpDocTailStartsExtraFormal(value, res.ParseEnd) {
			return phpDocTagResult{}, false
		}
		if phpDocTypeTailStartsInvalidOperator(value, res.ParseEnd) {
			return phpDocTagResult{}, false
		}
	}
	return phpDocTagResult{
		HasType:   true,
		TypeStart: res.Start,
		TypeEnd:   res.End,
		MetaEnd:   res.MetaEnd,
		Type:      res.Root,
		Names:     res.Names,
		Formal:    formal,
	}, true
}

func phpDocParseTypeOnlyTagValue(value string) (phpDocTagResult, bool) {
	res := phpDocParseTypeExpression(value, 0, phpDocTypeParseOptions{})
	if !res.Valid || res.Root == nil || res.End <= res.Start {
		return phpDocTagResult{}, false
	}
	if phpDocTypeTailStartsInvalidOperator(value, res.ParseEnd) {
		return phpDocTagResult{}, false
	}
	return phpDocTagResult{
		HasType:   true,
		TypeStart: res.Start,
		TypeEnd:   res.End,
		MetaEnd:   res.MetaEnd,
		Type:      res.Root,
		Names:     res.Names,
	}, true
}

func phpDocParseTemplateTagValue(value string, allowBareTemplateType bool) (phpDocTagResult, bool) {
	start := phpDocSkipSpaces(value, 0)
	if start >= len(value) {
		return phpDocTagResult{}, false
	}
	namesEnd := start
	for namesEnd < len(value) && !isPhpDocSpace(value[namesEnd]) {
		namesEnd++
	}
	var names []string
	for _, part := range strings.Split(value[start:namesEnd], ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			names = append(names, part)
		}
	}
	if len(names) == 0 {
		return phpDocTagResult{}, false
	}
	result := phpDocTagResult{TemplateNames: names}
	rest := phpDocSkipSpaces(value, namesEnd)
	hasBoundKeyword := false
	if rest < len(value) {
		kwEnd := rest
		for kwEnd < len(value) && !isPhpDocSpace(value[kwEnd]) {
			kwEnd++
		}
		kw := strings.ToLower(value[rest:kwEnd])
		if kw == "of" || kw == "as" {
			hasBoundKeyword = true
			boundStart := phpDocSkipSpaces(value, kwEnd)
			if boundStart < len(value) {
				res := phpDocParseTypeExpression(value, boundStart, phpDocTypeParseOptions{})
				if res.Valid && res.Root != nil && res.End > res.Start &&
					!phpDocTypeTailStartsInvalidOperator(value, res.ParseEnd) {
					result.HasType = true
					result.TypeStart = res.Start
					result.TypeEnd = res.End
					result.MetaEnd = res.MetaEnd
					result.Type = res.Root
					result.Names = res.Names
				}
			}
		}
	}
	if !hasBoundKeyword && allowBareTemplateType {
		res := phpDocParseTypeExpression(value, start, phpDocTypeParseOptions{})
		if res.Valid && res.Root != nil && res.End > res.Start &&
			!phpDocTypeTailStartsInvalidOperator(value, res.ParseEnd) {
			result.HasType = true
			result.TypeStart = res.Start
			result.TypeEnd = res.End
			result.MetaEnd = res.MetaEnd
			result.Type = res.Root
			result.Names = res.Names
		}
	}
	return result, true
}

// phpDocParseTagValue is the canonical PHPDoc tag-value grammar/validation
// authority. It owns accept/reject, the projection type span, the metadata
// type span, formal parameter shape, template declarations, and the ordered
// name-token positions of actual type references. All consumers project this
// single result: signature metadata resolves its syntax tree, ranges project
// its type span, and edits/usages project its name tokens.
func phpDocParseTagValue(tagName, value string, allowBareTemplateType bool) (phpDocTagResult, bool) {
	switch {
	case isTemplateTagName(tagName):
		return phpDocParseTemplateTagValue(value, allowBareTemplateType)
	case isParamTagName(tagName):
		return phpDocParseParamTagValue(value)
	case isVarTagName(tagName), isPropertyTagName(tagName):
		return phpDocParseVarTagValue(value)
	case isReturnTagName(tagName), isThrowsTagName(tagName), isTemplateArgsTagName(tagName):
		return phpDocParseTypeOnlyTagValue(value)
	default:
		return phpDocTagResult{}, false
	}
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

	for _, blockSpan := range phpDocBlocks(content) {
		scanBlock(content[blockSpan.Start:blockSpan.End], blockSpan.Start)
	}
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].Start != edits[j].Start {
			return edits[i].Start < edits[j].Start
		}
		return edits[i].End < edits[j].End
	})
	return edits
}
