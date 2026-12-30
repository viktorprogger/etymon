package analysis

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"

	treesitter "github.com/tree-sitter/go-tree-sitter"
	tsphp "github.com/tree-sitter/tree-sitter-php/bindings/go"
)

var (
	phpLangOnce sync.Once
	phpLang     *treesitter.Language

	parserPool = sync.Pool{
		New: func() any {
			p := treesitter.NewParser()
			runtime.SetFinalizer(p, func(p *treesitter.Parser) {
				p.Close()
			})
			if err := p.SetLanguage(phpLanguage()); err != nil {
				panic(err) // should never fail - PHP language is always valid
			}
			return p
		},
	}
)

func phpLanguage() *treesitter.Language {
	phpLangOnce.Do(func() {
		phpLang = treesitter.NewLanguage(tsphp.LanguagePHP())
	})
	return phpLang
}

type Point struct {
	Row    int
	Column int
}

type Document struct {
	Path    string
	Content []byte
	Tree    *treesitter.Tree

	nsOnce sync.Once
	nsInfo *NamespaceInfo

	// Per-document namespace/import contexts derived once from either the
	// extraction query controls or the fallback full-tree scan. The first
	// populated result is authoritative and shared read-only.
	nsContextsOnce  sync.Once
	nsContextsCache []phpDocNamespaceContext

	// pass2SensitiveUsage records that extraction created a code usage symbol
	// whose row can be rewritten or dropped by Pass 2 cross-file resolution.
	// It is a syntax-only flag and never retains an AST or tree.
	pass2SensitiveUsage bool
}

// HasPass2SensitiveUsage reports whether extraction observed a code usage
// construct whose usage row can be mutated or dropped by Pass 2 cross-file
// resolution. The signal is conservative and derived only from syntax parent
// kinds; it stores no AST or tree state.
func (d *Document) HasPass2SensitiveUsage() bool {
	return d != nil && d.pass2SensitiveUsage
}

func Parse(ctx context.Context, content []byte, path string) (*Document, error) {
	_ = ctx // reserved for future cancellation via ParseWithOptions

	tree, err := parsePHPTree(content)
	if err != nil {
		return nil, err
	}
	tree = recoverTraitAdaptationClassClose(content, tree)

	return &Document{
		Path:    path,
		Content: content,
		Tree:    tree,
	}, nil
}

func parsePHPTree(content []byte) (*treesitter.Tree, error) {
	parser, parserOk := parserPool.Get().(*treesitter.Parser)
	if !parserOk || parser == nil {
		return nil, fmt.Errorf("failed to get parser from pool")
	}
	tree := parser.Parse(content, nil)
	parserPool.Put(parser)
	return tree, nil
}

const maxTraitAdaptationRecoveryPasses = 16

// recoverTraitAdaptationClassClose repairs the two tree-sitter recovery
// artifacts triggered by trait adaptation blocks:
//
//  1. a class-like body is closed at the `}` of a trait adaptation block
//     instead of at the class's own closing brace (multi-target `insteadof`
//     lists trigger this), and
//  2. the whole class-like declaration is swallowed by an ERROR node because
//     the adaptation names carry a leading backslash (`\Vendor\A::foo
//     insteadof \Vendor\B`), so no class-like node exists at all.
//
// It also repairs leading-backslash group use declarations (`use \App\{...}`),
// which the grammar rejects by collapsing the declaration and the rest of the
// file into an ERROR node, narrow PHPStorm reserved-keyword stub declarations
// (`class object`, `function clone`, `interface iterable`), and nowdoc/heredoc
// closers whose closing label is followed by a `.` concatenation
// (`EOD."\n",`, `SQL . ' '`), which the tree-sitter scanner only accepts when
// followed by `;`, `,`, `)` or a newline and otherwise swallows code up to a
// later ordinary closer (even with zero parse errors). Each offending
// construct is sanitized in place while preserving byte length and line
// breaks, so every recovered node keeps its original source offset. This lets
// downstream extraction and type resolution see the recovered members and
// imports while raw scanners still read the original clause text.
func recoverTraitAdaptationClassClose(content []byte, tree *treesitter.Tree) *treesitter.Tree {
	if len(content) == 0 || tree == nil {
		return tree
	}
	root := tree.RootNode()
	if root == nil {
		return tree
	}
	// Trait-adaptation and leading-backslash artifacts always leave parse
	// errors behind, but a flexible heredoc closer can also be swallowed
	// silently by a later ordinary closer, producing a clean tree that lost
	// declarations. Only clean trees with no heredoc opener at all can skip
	// recovery outright.
	if !root.HasError() && !bytes.Contains(content, []byte("<<<")) {
		return tree
	}
	// The working copy is allocated lazily: the first pass scans the original
	// content and the copy is only made once a sanitize attempt is needed.
	var working []byte
	scan := content
	for pass := 0; pass < maxTraitAdaptationRecoveryPasses; pass++ {
		root = tree.RootNode()
		if root == nil {
			return tree
		}
		var ranges [][2]int
		var groupRanges [][2]int
		if root.HasError() {
			ranges = findTraitAdaptationClassCloseRanges(root, content)
			ranges = append(ranges, findHiddenClassTraitAdaptationRanges(root, scan)...)
			groupRanges = findLeadingBackslashGroupUseRanges(tree, scan)
		}
		changed := false
		if len(ranges) > 0 || len(groupRanges) > 0 {
			if working == nil {
				working = append([]byte(nil), content...)
				scan = working
			}
			seen := map[[2]int]bool{}
			for _, r := range ranges {
				if seen[r] {
					continue
				}
				seen[r] = true
				if sanitizeTraitAdaptationBlock(working, r[0], r[1]) {
					changed = true
				}
			}
			seenGroup := map[int]bool{}
			for _, r := range groupRanges {
				if seenGroup[r[0]] {
					continue
				}
				seenGroup[r[0]] = true
				if sanitizeLeadingBackslashGroupUse(working, r[0]) {
					changed = true
				}
			}
		}
		if root.HasError() {
			var reservedChanged bool
			working, scan, reservedChanged = recoverReservedStubDeclarations(working, content, scan, root)
			if reservedChanged {
				changed = true
			}
		}
		if !changed && bytes.Contains(scan, []byte("<<<")) {
			// The tree is in sync with `scan` here, so flexible heredoc
			// closers can be matched against the current tree. This also runs
			// for clean trees because a later ordinary closer can silently
			// swallow code after a valid flexible `.` closer.
			closers := candidateFlexibleHeredocClosers(findFlexibleHeredocClosers(scan), root, scan)
			if len(closers) > 0 {
				if working == nil {
					working = append([]byte(nil), content...)
					scan = working
				}
				if sanitizeFlexibleHeredocClosers(working, tree, closers) {
					changed = true
				}
			}
		}
		if !changed {
			return tree
		}
		next, err := parsePHPTree(working)
		if err != nil || next == nil {
			return tree
		}
		tree.Close()
		tree = next
	}
	return tree
}

// reservedStubCandidate describes one lexically matched, narrow PHPStorm
// reserved-keyword declaration: `class object`, `function clone`, or
// `interface iterable`. Offsets point into the source being scanned and span
// the keyword and the exact reserved name token.
type reservedStubCandidate struct {
	keyword      string
	keywordStart int
	nameStart    int
	nameEnd      int
}

// findReservedStubCandidates lexically walks [start, end) inside PHP blocks and
// collects the exact lowercase reserved-keyword declaration forms. It reuses
// the same block/string/comment/attribute/heredoc skipping conventions as the
// other recovery scanners, so keywords in inline HTML or literal text never
// become candidates, and it consumes whole identifier tokens so prefix
// lookalikes (`objectLike`, `cloneIt`, `iterableLike`) never match.
func findReservedStubCandidates(buf []byte, start, end int) []reservedStubCandidate {
	var out []reservedStubCandidate
	inPHP := false
	for i := start; i < end; {
		c := buf[i]
		if !inPHP {
			if c == '<' {
				if tagEnd, ok := phpOpenTagEnd(buf, i, end); ok {
					inPHP = true
					i = tagEnd
					continue
				}
			}
			i++
			continue
		}
		switch {
		case c == '?' && i+1 < end && buf[i+1] == '>':
			inPHP = false
			i += 2
		case isPHPSpaceByte(c):
			i++
		case c == '\'' || c == '"' || c == '`':
			i = skipPHPQuotedString(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '#' && i+1 < end && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, end)
		case c == '#':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '<' && i+2 < end && buf[i+1] == '<' && buf[i+2] == '<':
			i = skipPHPHeredoc(buf, i)
		case isPHPNameStartByte(c):
			tokStart := i
			for i < end && isPHPNameByte(buf[i]) {
				i++
			}
			keyword := string(buf[tokStart:i])
			var target string
			switch keyword {
			case "class":
				if precededByClassConstantAccess(buf, tokStart) {
					continue // `Foo::class` is a name reference, not a declaration
				}
				target = "object"
			case "function":
				target = "clone"
			case "interface":
				target = "iterable"
			default:
				continue
			}
			if cand, ok := matchReservedStubName(buf, i, end, target); ok {
				cand.keyword = keyword
				cand.keywordStart = tokStart
				out = append(out, cand)
			}
		default:
			i++
		}
	}
	return out
}

// matchReservedStubName matches the exact lowercase reserved name that must
// follow a declaration keyword, allowing only whitespace/comments between the
// keyword and the name. Whitespace normalization is lexical; sanitization
// later replaces only the name token bytes, leaving all gaps and offsets
// untouched.
func matchReservedStubName(buf []byte, pos, end int, name string) (reservedStubCandidate, bool) {
	pos = skipPHPSpaceAndComments(buf, pos, end)
	if pos >= end || !isPHPNameStartByte(buf[pos]) {
		return reservedStubCandidate{}, false
	}
	nameStart := pos
	for pos < end && isPHPNameByte(buf[pos]) {
		pos++
	}
	if string(buf[nameStart:pos]) != name {
		return reservedStubCandidate{}, false
	}
	return reservedStubCandidate{nameStart: nameStart, nameEnd: pos}, true
}

// recoverReservedStubDeclarations attempts narrow recovery for every lexical
// reserved-keyword declaration candidate in `scan`. Each candidate's name bytes
// are replaced with same-length underscores in the shared working copy and
// verified through a trial parse; rejected candidates are restored exactly so
// malformed or non-declaration occurrences keep the original bytes and errors.
func recoverReservedStubDeclarations(working, content, scan []byte, root *treesitter.Node) ([]byte, []byte, bool) {
	if root == nil || !root.HasError() || len(scan) == 0 {
		return working, scan, false
	}
	candidates := findReservedStubCandidates(scan, 0, len(scan))
	if len(candidates) == 0 {
		return working, scan, false
	}
	changed := false
	for _, cand := range candidates {
		if cand.nameStart < 0 || cand.nameEnd > len(scan) || cand.nameStart >= cand.nameEnd {
			continue
		}
		saved := append([]byte(nil), scan[cand.nameStart:cand.nameEnd]...)
		if working == nil {
			working = append([]byte(nil), content...)
			scan = working
		}
		if !sanitizeReservedStubCandidate(working, cand) {
			continue
		}
		if reservedStubCandidateValid(working, cand) {
			changed = true
			continue
		}
		copy(working[cand.nameStart:cand.nameEnd], saved)
	}
	return working, scan, changed
}

// sanitizeReservedStubCandidate replaces only the candidate name token bytes
// with underscores in place, preserving byte length and line breaks.
func sanitizeReservedStubCandidate(buf []byte, cand reservedStubCandidate) bool {
	if cand.nameStart < 0 || cand.nameEnd > len(buf) || cand.nameStart >= cand.nameEnd {
		return false
	}
	changed := false
	for i := cand.nameStart; i < cand.nameEnd; i++ {
		if buf[i] != '_' {
			buf[i] = '_'
			changed = true
		}
	}
	return changed
}

// reservedStubCandidateValid trial-parses content and confirms that it contains
// the intended, error-free declaration node at the candidate's exact keyword
// and name byte ranges. Namespace/global functions additionally require a
// declaration parent (never a class method or nested function). Malformed
// targets (unclosed class body, incomplete parameter list, dangling extends)
// leave ERROR/MISSING nodes inside the declaration and are rejected.
func reservedStubCandidateValid(content []byte, cand reservedStubCandidate) bool {
	tree, err := parsePHPTree(content)
	if err != nil || tree == nil {
		return false
	}
	defer tree.Close()
	return treeHasReservedStubDeclaration(tree.RootNode(), cand)
}

// treeHasReservedStubDeclaration reports whether root contains the expected,
// error-free declaration node for cand.
func treeHasReservedStubDeclaration(root *treesitter.Node, cand reservedStubCandidate) bool {
	if root == nil {
		return false
	}
	wantKind := ""
	switch cand.keyword {
	case "class":
		wantKind = "class_declaration"
	case "interface":
		wantKind = "interface_declaration"
	case "function":
		wantKind = "function_definition"
	default:
		return false
	}
	found := false
	var walk func(n *treesitter.Node, cleanAncestors bool)
	walk = func(n *treesitter.Node, cleanAncestors bool) {
		if n == nil || found {
			return
		}
		if cleanAncestors && n.Kind() == wantKind && reservedStubNodeMatches(n, cand) &&
			!nodeContainsParseError(n) {
			if cand.keyword != "function" || reservedFunctionInDeclarationScope(n) {
				found = true
				return
			}
		}
		nextClean := cleanAncestors && !n.IsError() && !n.IsMissing()
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), nextClean)
		}
	}
	walk(root, true)
	return found
}

// reservedStubCompositionErrorCount reports the parse-error count of content
// after tentatively sanitizing only reserved-stub declaration names that are
// structurally proven valid declarations. It is used only to decide whether a
// lexically valid flexible heredoc closer may be accepted when repairing it
// exposes reserved-keyword declaration errors that the recovery loop will
// repair on the next pass. Invalid or non-declaration candidates are excluded
// from the error-count trial so they cannot artificially lower the count; at
// least one candidate must be proven valid, and the valid-only trial count
// must still not exceed baseline.
func reservedStubCompositionErrorCount(content []byte, baseline int) (int, bool) {
	candidates := findReservedStubCandidates(content, 0, len(content))
	if len(candidates) == 0 {
		return 0, false
	}
	// First trial: sanitize every lexical candidate and use the resulting
	// tree only to prove which candidates become clean declaration nodes.
	trial := append([]byte(nil), content...)
	sanitized := false
	for _, cand := range candidates {
		if sanitizeReservedStubCandidate(trial, cand) {
			sanitized = true
		}
	}
	if !sanitized {
		return 0, false
	}
	tree, err := parsePHPTree(trial)
	if err != nil || tree == nil {
		return 0, false
	}
	root := tree.RootNode()
	if root == nil {
		tree.Close()
		return 0, false
	}
	var proven []reservedStubCandidate
	for _, cand := range candidates {
		if treeHasReservedStubDeclaration(root, cand) {
			proven = append(proven, cand)
		}
	}
	tree.Close()
	if len(proven) == 0 {
		return 0, false
	}
	// Second trial: start from the untouched content and sanitize only the
	// proven-valid candidates, matching what reserved recovery will accept.
	validOnly := append([]byte(nil), content...)
	changed := false
	for _, cand := range proven {
		if sanitizeReservedStubCandidate(validOnly, cand) {
			changed = true
		}
	}
	if !changed {
		return 0, false
	}
	validTree, err := parsePHPTree(validOnly)
	if err != nil || validTree == nil {
		return 0, false
	}
	defer validTree.Close()
	validRoot := validTree.RootNode()
	if validRoot == nil {
		return 0, false
	}
	errors := countParseErrorNodes(validRoot)
	if errors > baseline {
		return 0, false
	}
	return errors, true
}

// reservedStubNodeMatches reports whether n is the declaration node for cand,
// checking the expected keyword/name byte ranges from the original source.
func reservedStubNodeMatches(n *treesitter.Node, cand reservedStubCandidate) bool {
	if n == nil || int(n.StartByte()) > cand.keywordStart || int(n.EndByte()) < cand.nameEnd {
		return false
	}
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if ch := n.NamedChild(i); ch != nil && ch.Kind() == "name" {
				nameNode = ch
				break
			}
		}
	}
	if nameNode == nil {
		return false
	}
	return int(nameNode.StartByte()) == cand.nameStart && int(nameNode.EndByte()) == cand.nameEnd
}

// reservedFunctionInDeclarationScope reports whether a function_definition is a
// namespace/global function: a direct child of the program or of the body of a
// braced namespace_definition. Class methods are method_declaration nodes and
// nested/conditional functions are rejected conservatively.
func reservedFunctionInDeclarationScope(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	parent := n.Parent()
	if parent == nil {
		return false
	}
	switch parent.Kind() {
	case "program":
		return true
	case "compound_statement":
		grand := parent.Parent()
		return grand != nil && grand.Kind() == "namespace_definition"
	default:
		return false
	}
}

// findLeadingBackslashGroupUseRanges returns [slash, slash+1) ranges for
// namespace group-use declarations whose base name carries a leading backslash
// (`use \App\{...}`). tree-sitter rejects the leading backslash there and
// collapses the remaining file into an ERROR node, so the declarations are
// detected lexically and only the redundant backslash is replaced with a space.
func findLeadingBackslashGroupUseRanges(tree *treesitter.Tree, content []byte) [][2]int {
	if len(content) == 0 || tree == nil || tree.RootNode() == nil {
		return nil
	}
	if !tree.RootNode().HasError() {
		return nil
	}
	return scanLeadingBackslashGroupUses(content, 0, len(content))
}

// scanLeadingBackslashGroupUses lexically walks [start, end) and collects the
// leading backslash offset of each valid leading-backslash group use. It only
// scans inside PHP blocks: template files may surround PHP code with inline
// HTML that contains apostrophes, quotes or `//` sequences, which must never
// start a PHP string or comment. Inside PHP blocks it skips strings, comments,
// attributes, heredocs and non-`use` identifiers so keywords inside literal
// text never look like declarations; closure `use` lists and trait uses cannot
// match the required `use [function|const] \Name...\{...};` shape.
//
// start is expected to be a file start (or a PHP open-tag boundary), so the
// scan begins in inline-HTML mode like the PHP lexer does.
func scanLeadingBackslashGroupUses(buf []byte, start, end int) [][2]int {
	var out [][2]int
	inPHP := false
	for i := start; i < end; {
		c := buf[i]
		if !inPHP {
			if c == '<' {
				if tagEnd, ok := phpOpenTagEnd(buf, i, end); ok {
					inPHP = true
					i = tagEnd
					continue
				}
			}
			i++
			continue
		}
		switch {
		case c == '?' && i+1 < end && buf[i+1] == '>':
			inPHP = false
			i += 2
		case isPHPSpaceByte(c):
			i++
		case c == '\'' || c == '"' || c == '`':
			i = skipPHPQuotedString(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '#' && i+1 < end && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, end)
		case c == '#':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '<' && i+2 < end && buf[i+1] == '<' && buf[i+2] == '<':
			i = skipPHPHeredoc(buf, i)
		case isPHPNameStartByte(c):
			tokStart := i
			for i < end && isPHPNameByte(buf[i]) {
				i++
			}
			if !strings.EqualFold(string(buf[tokStart:i]), "use") {
				continue
			}
			if slash, declEnd, closeTag, ok := matchLeadingBackslashGroupUse(buf, i, end); ok {
				out = append(out, [2]int{slash, slash + 1})
				// A `?>` terminator closes the PHP block, so the scanner must
				// return to inline-HTML mode: the HTML that follows may contain
				// apostrophes, `/*` markers or fake `use` text that must never be
				// lexed as PHP. Otherwise the rest of the file (including later
				// `<?php` blocks) is swallowed and their declarations are lost.
				if closeTag {
					inPHP = false
				}
				i = declEnd
			}
		default:
			i++
		}
	}
	return out
}

// phpOpenTagEnd reports whether a PHP open tag starts at pos and returns the
// offset just past it. It recognises `<?php` (case-insensitive), `<?=`, and
// bare short tags `<?`, while leaving XML processing instructions such as
// `<?xml` as inline HTML.
func phpOpenTagEnd(buf []byte, pos, end int) (int, bool) {
	if pos < 0 || pos+1 >= end || buf[pos] != '<' || buf[pos+1] != '?' {
		return 0, false
	}
	if pos+2 < end && buf[pos+2] == '=' {
		return pos + 3, true
	}
	const prefix = "<?php"
	if pos+len(prefix) <= end && strings.EqualFold(string(buf[pos:pos+len(prefix)]), prefix) {
		after := pos + len(prefix)
		if after >= end || !isPHPNameByte(buf[after]) {
			return after, true
		}
		return 0, false
	}
	if pos+2 < end && isPHPNameStartByte(buf[pos+2]) {
		return 0, false
	}
	return pos + 2, true
}

// matchLeadingBackslashGroupUse matches a leading-backslash group use starting
// just after the `use` keyword at pos. It accepts optional comments/whitespace,
// optional `function`/`const`, and a qualified namespace prefix followed by
// `\{...};`. It returns the leading backslash offset, the end offset just past
// the declaration terminator, and whether that terminator was a PHP close tag
// (`?>`) instead of a semicolon.
func matchLeadingBackslashGroupUse(buf []byte, pos, end int) (int, int, bool, bool) {
	pos = skipPHPSpaceAndComments(buf, pos, end)
	if pos < end && isPHPNameStartByte(buf[pos]) {
		tokStart := pos
		for pos < end && isPHPNameByte(buf[pos]) {
			pos++
		}
		kind := string(buf[tokStart:pos])
		if !strings.EqualFold(kind, "function") && !strings.EqualFold(kind, "const") {
			return 0, 0, false, false
		}
		pos = skipPHPSpaceAndComments(buf, pos, end)
	}
	if pos >= end || buf[pos] != '\\' {
		return 0, 0, false, false
	}
	slash := pos
	pos = skipPHPSpaceAndComments(buf, pos+1, end)
	if pos >= end || !isPHPNameStartByte(buf[pos]) {
		return 0, 0, false, false
	}
	for pos < end && isPHPNameByte(buf[pos]) {
		pos++
	}
	for {
		pos = skipPHPSpaceAndComments(buf, pos, end)
		if pos >= end || buf[pos] != '\\' {
			return 0, 0, false, false
		}
		pos = skipPHPSpaceAndComments(buf, pos+1, end)
		if pos < end && buf[pos] == '{' {
			break
		}
		if pos >= end || !isPHPNameStartByte(buf[pos]) {
			return 0, 0, false, false
		}
		for pos < end && isPHPNameByte(buf[pos]) {
			pos++
		}
	}
	declEnd, ok := validateGroupUseBraces(buf, pos, end)
	if !ok {
		return 0, 0, false, false
	}
	closeTag := declEnd >= 2 && buf[declEnd-2] == '?' && buf[declEnd-1] == '>'
	return slash, declEnd, closeTag, true
}

// validateGroupUseBraces checks that the group-use `{` at open has a matching
// `}` and a `;` (or closing PHP tag) terminator. Group use clause lists cannot
// contain nested braces, so a nested one rejects the candidate.
func validateGroupUseBraces(buf []byte, open, end int) (int, bool) {
	if open >= end || buf[open] != '{' {
		return 0, false
	}
	depth := 0
	for i := open; i < end; {
		c := buf[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			i = skipPHPQuotedString(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '#' && i+1 < end && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, end)
		case c == '#':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '<' && i+2 < end && buf[i+1] == '<' && buf[i+2] == '<':
			i = skipPHPHeredoc(buf, i)
		case c == '{':
			depth++
			i++
			if depth > 1 {
				return 0, false
			}
		case c == '}':
			i++
			depth--
			if depth == 0 {
				j := skipPHPSpaceAndComments(buf, i, end)
				switch {
				case j < end && buf[j] == ';':
					return j + 1, true
				case j+1 < end && buf[j] == '?' && buf[j+1] == '>':
					return j + 2, true
				default:
					return 0, false
				}
			}
		case c == ';':
			return 0, false
		default:
			i++
		}
	}
	return 0, false
}

// skipPHPSpaceAndComments advances past PHP whitespace and comments starting
// at pos without leaving the current line's newlines unconsumed.
func skipPHPSpaceAndComments(buf []byte, pos, end int) int {
	for pos < end {
		c := buf[pos]
		switch {
		case isPHPSpaceByte(c):
			pos++
		case c == '/' && pos+1 < end && buf[pos+1] == '/':
			pos = skipPHPLineComment(buf, pos, end)
		case c == '#' && pos+1 < end && buf[pos+1] == '[':
			pos = skipPHP8Attribute(buf, pos, end)
		case c == '#':
			pos = skipPHPLineComment(buf, pos, end)
		case c == '/' && pos+1 < end && buf[pos+1] == '*':
			pos = skipPHPBlockComment(buf, pos, end)
		default:
			return pos
		}
	}
	return pos
}

// sanitizeLeadingBackslashGroupUse replaces the leading backslash at slash
// with a space in place, preserving byte length and line breaks.
func sanitizeLeadingBackslashGroupUse(buf []byte, slash int) bool {
	if slash < 0 || slash >= len(buf) || buf[slash] != '\\' {
		return false
	}
	buf[slash] = ' '
	return true
}

// findTraitAdaptationClassCloseRanges returns [brace, adaptationEnd) ranges for
// trait-use blocks whose closing brace is exactly where a class-like body
// ended, proving the parser closed the class early at the adaptation block.
// A matching class brace later in the source distinguishes this from a class
// whose final `}` was consumed by an unclosed malformed adaptation block.
func findTraitAdaptationClassCloseRanges(root *treesitter.Node, content []byte) [][2]int {
	var out [][2]int
	seen := map[[2]int]bool{}
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "class_declaration", "anonymous_class", "trait_declaration", "enum_declaration", "interface_declaration":
			body := classLikeDeclarationBody(n)
			if body != nil {
				bodyRange := body.Range()
				bodyStart := int(bodyRange.StartByte) //nolint:gosec // tree-sitter node positions are non-negative
				bodyEnd := int(bodyRange.EndByte)     //nolint:gosec // tree-sitter node positions are non-negative
				if bodyEnd > bodyStart && matchingPHPBraceEnd(content, bodyStart) > bodyEnd {
					collectTraitAdaptationCloseRanges(body, bodyEnd, content, seen, &out)
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return out
}

// classLikeDeclarationBody returns the declaration_list body of a class-like
// node, falling back to scanning named children when the parser left the
// body field unset.
func classLikeDeclarationBody(n *treesitter.Node) *treesitter.Node {
	if n == nil {
		return nil
	}
	if body := n.ChildByFieldName("body"); body != nil {
		return body
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if ch := n.NamedChild(i); ch != nil && ch.Kind() == "declaration_list" {
			return ch
		}
	}
	return nil
}

func collectTraitAdaptationCloseRanges(n *treesitter.Node, bodyEnd int, content []byte, seen map[[2]int]bool, out *[][2]int) {
	if n == nil {
		return
	}
	if n.Kind() == "use_declaration" {
		brace := traitAdaptationBraceOffset(*n, content)
		if brace >= 0 {
			end := findTraitAdaptationBlockEnd(content, brace)
			if end == bodyEnd {
				r := [2]int{brace, end}
				if !seen[r] {
					seen[r] = true
					*out = append(*out, r)
				}
			}
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		collectTraitAdaptationCloseRanges(n.NamedChild(i), bodyEnd, content, seen, out)
	}
}

// findHiddenClassTraitAdaptationRanges returns [brace, blockEnd) ranges for
// trait-use adaptation blocks that are either swallowed by an ERROR node or
// left inside a class-like declaration whose use_declaration/use_list contains
// a parse error. A leading backslash in the adaptation names
// (`use \Vendor\A, \Vendor\B { \Vendor\A::foo insteadof \Vendor\B; }`) makes
// tree-sitter fail the adaptation clause: either the whole class-like
// declaration collapses into an ERROR node, or the class-like node survives
// but the ERROR nests the following members inside its use_list. The scan
// below is lexical and skips strings, comments, attributes and heredocs, so
// keywords that only appear inside literal text never look like declarations.
func findHiddenClassTraitAdaptationRanges(root *treesitter.Node, content []byte) [][2]int {
	if root == nil || len(content) == 0 {
		return nil
	}
	var out [][2]int
	seen := map[[2]int]bool{}
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.Kind() == "ERROR" {
			start, end := clampNodeByteRange(n, len(content))
			if start < end {
				for _, r := range scanHiddenTraitAdaptationBlocks(content, start, end) {
					if !seen[r] {
						seen[r] = true
						out = append(out, r)
					}
				}
			}
			// The scan above already covers every nested node of this ERROR.
			return
		}
		if isClassLikeNodeKind(n.Kind()) {
			body := classLikeDeclarationBody(n)
			if body != nil && classLikeBodyIsClosed(body) && traitUseListHasParseError(body) {
				start, end := clampNodeByteRange(n, len(content))
				bodyEnd := int(body.Range().EndByte) //nolint:gosec // tree-sitter node positions are non-negative
				if start < end {
					for _, r := range scanHiddenTraitAdaptationBlocks(content, start, end) {
						// Never treat the class-like node's own closing brace as
						// the end of an adaptation block.
						if r[1] >= bodyEnd || seen[r] {
							continue
						}
						seen[r] = true
						out = append(out, r)
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return out
}

// isClassLikeNodeKind reports whether kind names a class-like declaration
// whose body can hold trait-use adaptation blocks.
func isClassLikeNodeKind(kind string) bool {
	switch kind {
	case "class_declaration", "anonymous_class", "trait_declaration", "enum_declaration", "interface_declaration":
		return true
	}
	return false
}

// clampNodeByteRange returns the node range clamped to content bounds.
func clampNodeByteRange(n *treesitter.Node, contentLen int) (int, int) {
	start := int(n.StartByte()) //nolint:gosec // tree-sitter node positions are non-negative
	end := int(n.EndByte())     //nolint:gosec // tree-sitter node positions are non-negative
	if start < 0 {
		start = 0
	}
	if end > contentLen {
		end = contentLen
	}
	return start, end
}

// nodeContainsParseError reports whether n or one of its descendants is an
// ERROR or MISSING node.
func nodeContainsParseError(n *treesitter.Node) bool {
	if n == nil {
		return false
	}
	if n.IsError() || n.IsMissing() {
		return true
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if nodeContainsParseError(n.Child(i)) {
			return true
		}
	}
	return false
}

// traitUseListHasParseError reports whether a class-like body contains a
// use_declaration or use_list node holding a parse error. This identifies the
// leading-backslash adaptation shape where the enclosing class survives but
// tree-sitter nests the following members inside the use_list ERROR.
func traitUseListHasParseError(body *treesitter.Node) bool {
	if body == nil {
		return false
	}
	found := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		if kind := n.Kind(); kind == "use_declaration" || kind == "use_list" {
			if n.HasError() {
				found = true
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(body)
	return found
}

// classLikeBodyIsClosed reports whether the declaration_list body ends with a
// non-missing `}` token. Class-like nodes missing their closing brace are left
// untouched so a malformed adaptation block can never consume a member or the
// class's own brace.
func classLikeBodyIsClosed(body *treesitter.Node) bool {
	if body == nil {
		return false
	}
	bodyEnd := int(body.Range().EndByte) //nolint:gosec // tree-sitter node positions are non-negative
	for i := uint(0); i < body.ChildCount(); i++ {
		ch := body.Child(i)
		if ch == nil || ch.Kind() != "}" || ch.IsMissing() {
			continue
		}
		if int(ch.Range().EndByte) == bodyEnd { //nolint:gosec // tree-sitter node positions are non-negative
			return true
		}
	}
	return false
}

// scanHiddenTraitAdaptationBlocks lexically walks [start, end) and collects
// the adaptation blocks of class-body trait uses. It tracks brace nesting so a
// `use` is only considered at class-body depth: closure `use (...)` lists live
// inside function bodies and never qualify. Each class-body frame also needs a
// distinct closing brace after the candidate adaptation block, so an unclosed
// adaptation block can never consume the class-like body's own closing brace.
func scanHiddenTraitAdaptationBlocks(buf []byte, start, end int) [][2]int {
	var out [][2]int
	classBodyOpens := map[int]bool{}
	type braceFrame struct {
		classBody bool
		bodyOpen  int // offset of the class-like body `{` when classBody is true
		bodyClose int // cached matching `}` end; 0 means not computed yet
	}
	var stack []braceFrame
	for i := start; i < end; {
		c := buf[i]
		switch {
		case isPHPSpaceByte(c):
			i++
		case c == '\'' || c == '"':
			i = skipPHPQuotedString(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '#' && i+1 < end && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, end)
		case c == '#':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '<' && i+2 < end && buf[i+1] == '<' && buf[i+2] == '<':
			i = skipPHPHeredoc(buf, i)
		case c == '{':
			frame := braceFrame{bodyOpen: -1}
			if classBodyOpens[i] {
				frame = braceFrame{classBody: true, bodyOpen: i}
			}
			delete(classBodyOpens, i)
			stack = append(stack, frame)
			i++
		case c == '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			i++
		case isPHPNameStartByte(c):
			tokStart := i
			for i < end && isPHPNameByte(buf[i]) {
				i++
			}
			switch strings.ToLower(string(buf[tokStart:i])) {
			case "class", "trait", "interface", "enum":
				if precededByClassConstantAccess(buf, tokStart) {
					continue // `Foo::class` is a name reference, not a declaration
				}
				if brace, ok := findClassLikeBodyBrace(buf, i, end); ok {
					classBodyOpens[brace] = true
				}
			case "use":
				if len(stack) == 0 || !stack[len(stack)-1].classBody {
					continue
				}
				brace, ok := findTraitUseAdaptationBrace(buf, i, end)
				if !ok {
					continue
				}
				blockEnd := findTraitAdaptationBlockEnd(buf, brace)
				if blockEnd <= brace+1 || blockEnd > end || buf[blockEnd-1] != '}' {
					// Unclosed or escaping adaptation block: never rewrite the
					// following member or the enclosing class brace.
					continue
				}
				frame := &stack[len(stack)-1]
				if frame.bodyClose == 0 {
					frame.bodyClose = matchingPHPBraceEnd(buf, frame.bodyOpen)
				}
				if frame.bodyClose < 0 || blockEnd >= frame.bodyClose {
					// The candidate closing brace is (or is past) the enclosing
					// class-like body's own closing brace: the adaptation block
					// is unclosed, so leave the malformed tree untouched.
					continue
				}
				out = append(out, [2]int{brace, blockEnd})
				i = blockEnd
			}
		default:
			i++
		}
	}
	return out
}

// findClassLikeBodyBrace looks ahead from pos (just past a class-like keyword)
// for the `{` opening that declaration's body. A run that reaches a statement
// terminator, assignment or closing brace first means the keyword was a plain
// identifier (for example a class constant named `TRAIT`), so it is rejected.
// The scan is bounded by end rather than an arbitrary byte cutoff so long
// headers (comments, attributes, implements lists) still find their body.
func findClassLikeBodyBrace(buf []byte, pos, end int) (int, bool) {
	parenDepth := 0
	for i := pos; i < end; {
		c := buf[i]
		switch {
		case isPHPSpaceByte(c):
			i++
		case c == '\'' || c == '"':
			i = skipPHPQuotedString(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '#' && i+1 < end && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, end)
		case c == '#':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '<' && i+2 < end && buf[i+1] == '<' && buf[i+2] == '<':
			i = skipPHPHeredoc(buf, i)
		case c == '(':
			parenDepth++
			i++
		case c == ')':
			if parenDepth == 0 {
				return 0, false
			}
			parenDepth--
			i++
		case c == '{':
			if parenDepth == 0 {
				return i, true
			}
			i++
		case c == ';' || c == '=' || c == '}':
			if parenDepth == 0 {
				return 0, false
			}
			i++
		default:
			i++
		}
	}
	return 0, false
}

// findTraitUseAdaptationBrace returns the `{` offset of a trait adaptation
// block for the `use` keyword whose name ends at pos. The trait list must be a
// plain comma-separated name list; `use TraitA;` without an adaptation block
// returns false so plain trait uses are never rewritten.
func findTraitUseAdaptationBrace(buf []byte, pos, end int) (int, bool) {
	for i := pos; i < end; {
		c := buf[i]
		switch {
		case isPHPSpaceByte(c):
			i++
		case c == '/' && i+1 < end && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, end)
		case c == '/' && i+1 < end && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, end)
		case c == '{':
			return i, true
		case isPHPNameByte(c) || c == '\\' || c == ',':
			i++
		default:
			return 0, false
		}
	}
	return 0, false
}

// precededByClassConstantAccess reports whether the token starting at pos is
// preceded by `::`, so `Foo::class` is never read as a class declaration.
func precededByClassConstantAccess(buf []byte, pos int) bool {
	i := pos - 1
	for i >= 0 && isPHPSpaceByte(buf[i]) {
		i--
	}
	return i >= 1 && buf[i] == ':' && buf[i-1] == ':'
}

func isPHPSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
}

func isPHPNameStartByte(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isPHPNameByte(c byte) bool {
	return isPHPNameStartByte(c) || (c >= '0' && c <= '9')
}

// skipPHPLineComment advances past the `//` or `#` comment at start,
// stopping before the newline that ends it (LF or bare CR) or before a `?>`
// close tag, which also terminates a PHP line comment.
func skipPHPLineComment(buf []byte, start, end int) int {
	i := start + 1
	for i < end && buf[i] != '\n' && buf[i] != '\r' {
		if buf[i] == '?' && i+1 < end && buf[i+1] == '>' {
			return i
		}
		i++
	}
	return i
}

// skipPHPQuotedString advances past the single- or double-quoted string that
// starts at start, honouring backslash escapes. It returns end when the string
// is unterminated.
func skipPHPQuotedString(buf []byte, start, end int) int {
	quote := buf[start]
	i := start + 1
	for i < end {
		if buf[i] == '\\' && i+1 < end {
			i += 2
			continue
		}
		if buf[i] == quote {
			return i + 1
		}
		i++
	}
	return end
}

// skipPHPBlockComment advances past the `/* ... */` comment at start and
// returns end when the comment is unterminated.
func skipPHPBlockComment(buf []byte, start, end int) int {
	i := start + 2
	for i+1 < end {
		if buf[i] == '*' && buf[i+1] == '/' {
			return i + 2
		}
		i++
	}
	return end
}

// sanitizeTraitAdaptationBlock rewrites [start, end) in place as `;` at start
// followed by whitespace, keeping newlines so every later byte offset and
// source line is unchanged.
func sanitizeTraitAdaptationBlock(buf []byte, start, end int) bool {
	if start < 0 || end > len(buf) || start >= end {
		return false
	}
	changed := false
	for i := start; i < end; i++ {
		want := byte(' ')
		switch {
		case i == start:
			want = ';'
		case buf[i] == '\n' || buf[i] == '\r':
			continue
		}
		if buf[i] != want {
			buf[i] = want
			changed = true
		}
	}
	return changed
}

// matchingPHPBraceEnd returns the byte offset just past the `}` matching the
// `{` at open, skipping strings, comments, attributes and heredocs. It returns
// -1 when no matching brace exists.
func matchingPHPBraceEnd(content []byte, open int) int {
	if open < 0 || open >= len(content) || content[open] != '{' {
		return -1
	}
	depth := 0
	for i := open; i < len(content); {
		switch {
		case content[i] == '\'' || content[i] == '"':
			quote := content[i]
			i++
			for i < len(content) {
				if content[i] == '\\' && i+1 < len(content) {
					i += 2
					continue
				}
				if content[i] == quote {
					i++
					break
				}
				i++
			}
		case content[i] == '/' && i+1 < len(content) && content[i+1] == '/':
			i += 2
			for i < len(content) && content[i] != '\n' {
				i++
			}
		case content[i] == '#' && i+1 < len(content) && content[i+1] == '[':
			i = skipPHP8Attribute(content, i, len(content))
		case content[i] == '#':
			i++
			for i < len(content) && content[i] != '\n' {
				i++
			}
		case content[i] == '/' && i+1 < len(content) && content[i+1] == '*':
			i += 2
			for i+1 < len(content) && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < len(content) {
				i += 2
			} else {
				i = len(content)
			}
		case content[i] == '<' && i+2 < len(content) && content[i+1] == '<' && content[i+2] == '<':
			i = skipPHPHeredoc(content, i)
		case content[i] == '{':
			depth++
			i++
		case content[i] == '}':
			depth--
			i++
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return -1
}

// skipPHPHeredoc advances past a heredoc/nowdoc starting at `<<<`. If the
// marker is not a valid heredoc opener it returns start+1 so scanning resumes.
func skipPHPHeredoc(content []byte, start int) int {
	if start < 0 || start+3 > len(content) {
		return start
	}
	i := start + 3
	for i < len(content) && (content[i] == ' ' || content[i] == '\t') {
		i++
	}
	quote := byte(0)
	if i < len(content) && (content[i] == '\'' || content[i] == '"') {
		quote = content[i]
		i++
	}
	labelStart := i
	for i < len(content) && isPHPHeredocLabelByte(content[i]) {
		i++
	}
	if i == labelStart {
		return start + 1
	}
	label := content[labelStart:i]
	if quote != 0 {
		if i >= len(content) || content[i] != quote {
			return start + 1
		}
		i++
	}
	for i < len(content) && content[i] != '\n' {
		i++
	}
	if i < len(content) {
		i++ // start of body line
	}
	for i < len(content) {
		lineStart := i
		for lineStart < len(content) && (content[lineStart] == ' ' || content[lineStart] == '\t') {
			lineStart++
		}
		if len(content)-lineStart >= len(label) && bytesEqual(content[lineStart:lineStart+len(label)], label) {
			after := lineStart + len(label)
			if after >= len(content) || !isPHPHeredocLabelByte(content[after]) {
				return after
			}
		}
		for i < len(content) && content[i] != '\n' {
			i++
		}
		if i < len(content) {
			i++
		}
	}
	return len(content)
}

// flexibleHeredocCloserDelimiters lists, in preference order, the single-byte
// substitutions the recovery tries at a flexible closer's `.`. `;` closes the
// enclosing statement (assignment/return/expression context) and `,` closes an
// argument or array element; both keep byte length and newlines intact so all
// recovered node offsets and points still describe the original source.
var flexibleHeredocCloserDelimiters = [...]byte{';', ','}

// flexibleHeredocCloser identifies one lexically valid flexible heredoc
// closer: the `.` continuation offset and the exact span of the matching
// closing label. The label span is used to verify that a trial parse actually
// ends that heredoc at the candidate instead of spanning to a later closer.
type flexibleHeredocCloser struct {
	dot        int
	labelStart int
	labelEnd   int
}

// findFlexibleHeredocClosers returns the valid flexible heredoc/nowdoc closers
// whose closing line continues the expression with `.` (`LABEL . x` or
// `LABEL.x`). tree-sitter's scanner generally only ends a heredoc when the
// closing label is followed by `;`, `,`, `)` or a line break, so these valid
// PHP flexible closers are not recognized reliably and can swallow the rest of
// the file (or silently close at a later ordinary closer).
//
// The walk tracks heredoc/nowdoc state, so body text is never mistaken for a
// closer, and a closing label must match the currently open opener label byte
// for byte. Lines such as `SQLite .` (label followed by an identifier byte) or
// `OTHER .` (non-matching label) stay body text, so malformed heredocs produce
// no candidate and remain unrecovered.
func findFlexibleHeredocClosers(buf []byte) []flexibleHeredocCloser {
	var out []flexibleHeredocCloser
	inPHP := false
	for i := 0; i < len(buf); {
		c := buf[i]
		if !inPHP {
			if c == '<' {
				if tagEnd, ok := phpOpenTagEnd(buf, i, len(buf)); ok {
					inPHP = true
					i = tagEnd
					continue
				}
			}
			i++
			continue
		}
		switch {
		case c == '?' && i+1 < len(buf) && buf[i+1] == '>':
			inPHP = false
			i += 2
		case isPHPSpaceByte(c):
			i++
		case c == '\'' || c == '"' || c == '`':
			i = skipPHPQuotedString(buf, i, len(buf))
		case c == '/' && i+1 < len(buf) && buf[i+1] == '/':
			i = skipPHPLineComment(buf, i, len(buf))
		case c == '#' && i+1 < len(buf) && buf[i+1] == '[':
			i = skipPHP8Attribute(buf, i, len(buf))
		case c == '#':
			i = skipPHPLineComment(buf, i, len(buf))
		case c == '/' && i+1 < len(buf) && buf[i+1] == '*':
			i = skipPHPBlockComment(buf, i, len(buf))
		case c == '<' && i+2 < len(buf) && buf[i+1] == '<' && buf[i+2] == '<':
			label, bodyStart, ok := scanPHPHeredocOpening(buf, i)
			if !ok {
				i++
				continue
			}
			dot, labelStart, labelEnd, resume := scanPHPHeredocClose(buf, label, bodyStart)
			if dot >= 0 {
				out = append(out, flexibleHeredocCloser{dot: dot, labelStart: labelStart, labelEnd: labelEnd})
			}
			i = resume
		default:
			i++
		}
	}
	return out
}

// scanPHPHeredocOpening parses the heredoc/nowdoc opener at start (`<<<`) and
// returns its unquoted label plus the offset of the first body byte, mirroring
// the opener rules of skipPHPHeredoc.
func scanPHPHeredocOpening(buf []byte, start int) (label []byte, bodyStart int, ok bool) {
	if start < 0 || start+3 > len(buf) || buf[start] != '<' || buf[start+1] != '<' || buf[start+2] != '<' {
		return nil, 0, false
	}
	i := start + 3
	for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t') {
		i++
	}
	quote := byte(0)
	if i < len(buf) && (buf[i] == '\'' || buf[i] == '"') {
		quote = buf[i]
		i++
	}
	labelStart := i
	for i < len(buf) && isPHPHeredocLabelByte(buf[i]) {
		i++
	}
	if i == labelStart {
		return nil, 0, false
	}
	label = buf[labelStart:i]
	if quote != 0 {
		if i >= len(buf) || buf[i] != quote {
			return nil, 0, false
		}
		i++
	}
	for i < len(buf) && buf[i] != '\n' {
		i++
	}
	if i < len(buf) {
		i++ // first byte of the body line
	}
	return label, i, true
}

// scanPHPHeredocClose searches the heredoc/nowdoc body starting at bodyStart
// for a closing line for label. It returns the offset of the `.` of a flexible
// closer (`LABEL . x` / `LABEL.x`), the closing label's span, and the offset
// where PHP scanning resumes; dot is -1 when the heredoc ends in any other way
// or is unterminated.
//
// PHP ends the string at the first line whose label is not followed by an
// identifier byte, so a label line followed by any other tail (`LABEL 'x'`)
// ends the heredoc without being a recoverable closer: scanning never looks
// past it for a later line, which keeps recovery conservative.
func scanPHPHeredocClose(buf []byte, label []byte, bodyStart int) (dot, labelStart, labelEnd, resume int) {
	for i := bodyStart; i < len(buf); {
		lineEnd := i
		for lineEnd < len(buf) && buf[lineEnd] != '\n' && buf[lineEnd] != '\r' {
			lineEnd++
		}
		next := lineEnd
		if next < len(buf) {
			if buf[next] == '\r' && next+1 < len(buf) && buf[next+1] == '\n' {
				next += 2
			} else {
				next++
			}
		}
		j := i
		for j < lineEnd && (buf[j] == ' ' || buf[j] == '\t') {
			j++
		}
		if lineEnd-j >= len(label) && bytesEqual(buf[j:j+len(label)], label) {
			after := j + len(label)
			if after == lineEnd || !isPHPHeredocLabelByte(buf[after]) {
				k := after
				for k < lineEnd && (buf[k] == ' ' || buf[k] == '\t') {
					k++
				}
				switch {
				case k >= lineEnd:
					return -1, 0, 0, next
				case buf[k] == '.':
					return k, j, after, k + 1
				case buf[k] == ';' || buf[k] == ',' || buf[k] == ')':
					return -1, 0, 0, k + 1
				default:
					// The label closes the heredoc but with a tail that is neither
					// a supported delimiter nor a `.` continuation; leave it alone.
					return -1, 0, 0, after
				}
			}
		}
		i = next
	}
	return -1, 0, 0, len(buf)
}

// candidateFlexibleHeredocClosers keeps candidate closers that the current
// tree actually misparses: either a heredoc/nowdoc node spans across the
// candidate dot (the silent swallow case, which can occur with zero parse
// errors), or the candidate line overlaps a parse error. A heredoc the parser
// already closes at the candidate is never rewritten just because some
// unrelated construct in the file failed to parse.
func candidateFlexibleHeredocClosers(closers []flexibleHeredocCloser, root *treesitter.Node, buf []byte) []flexibleHeredocCloser {
	if len(closers) == 0 || root == nil {
		return nil
	}
	errRanges := collectParseErrorRanges(root, len(buf))
	out := make([]flexibleHeredocCloser, 0, len(closers))
	for _, closer := range closers {
		dot := closer.dot
		if dot < 0 || dot >= len(buf) {
			continue
		}
		if treeHeredocEndsAtLabel(root, closer) {
			// The current tree already ends this heredoc at the candidate.
			continue
		}
		if heredocSpansOffset(root, dot) {
			out = append(out, closer)
			continue
		}
		if flexibleHeredocLineOverlapsErrors(dot, errRanges, buf) {
			out = append(out, closer)
		}
	}
	return out
}

// heredocSpansOffset reports whether a heredoc or nowdoc node strictly
// contains offset, which means the parser has not ended that string at a
// flexible closer located at offset.
func heredocSpansOffset(root *treesitter.Node, offset int) bool {
	found := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil || found {
			return
		}
		switch n.Kind() {
		case "heredoc", "nowdoc":
			if int(n.StartByte()) < offset && offset < int(n.EndByte()) {
				found = true
				return
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	return found
}

// flexibleHeredocLineOverlapsErrors reports whether any parse error range
// overlaps the line carrying the candidate dot.
func flexibleHeredocLineOverlapsErrors(dot int, errRanges [][2]int, buf []byte) bool {
	if len(errRanges) == 0 || dot < 0 || dot >= len(buf) {
		return false
	}
	lineStart := dot
	for lineStart > 0 && buf[lineStart-1] != '\n' && buf[lineStart-1] != '\r' {
		lineStart--
	}
	lineEnd := dot
	for lineEnd < len(buf) && buf[lineEnd] != '\n' && buf[lineEnd] != '\r' {
		lineEnd++
	}
	for _, r := range errRanges {
		if r[0] < lineEnd && lineStart < r[1] {
			return true
		}
	}
	return false
}

// collectParseErrorRanges returns the byte ranges of every ERROR and MISSING
// node in the tree, clamped to contentLen.
func collectParseErrorRanges(n *treesitter.Node, contentLen int) [][2]int {
	var out [][2]int
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		if n.IsError() || n.IsMissing() {
			start, end := clampNodeByteRange(n, contentLen)
			out = append(out, [2]int{start, end})
			return
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(n)
	return out
}

// treeHeredocEndsAtLabel reports whether the trial tree has a heredoc/nowdoc
// that opened before the closer and ends exactly at the candidate closing
// label, with no heredoc/nowdoc spanning across the candidate dot.
func treeHeredocEndsAtLabel(root *treesitter.Node, closer flexibleHeredocCloser) bool {
	if root == nil {
		return false
	}
	endsAtLabel := false
	spansDot := false
	var walk func(n *treesitter.Node)
	walk = func(n *treesitter.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "heredoc", "nowdoc":
			start, end := int(n.StartByte()), int(n.EndByte())
			if end == closer.labelEnd && start < closer.labelStart {
				endsAtLabel = true
			}
			if start < closer.dot && closer.dot < end {
				spansDot = true
			}
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
	return endsAtLabel && !spansDot
}

// sanitizeFlexibleHeredocClosers rewrites each flexible closer's `.` in the
// working copy with a delimiter that keeps the parse no worse than baseline
// and structurally ends the heredoc at the candidate closing label. A trial is
// only accepted when the heredoc no longer spans across the candidate dot, so
// malformed input is never rewritten speculatively. The function reports
// whether anything changed.
func sanitizeFlexibleHeredocClosers(working []byte, tree *treesitter.Tree, closers []flexibleHeredocCloser) bool {
	if len(working) == 0 || tree == nil || len(closers) == 0 {
		return false
	}
	baseline := countParseErrorNodes(tree.RootNode())
	changed := false
	for _, closer := range closers {
		dot := closer.dot
		if dot < 0 || dot >= len(working) || working[dot] != '.' {
			continue
		}
		best := byte(0)
		bestErrors := baseline
		for _, delimiter := range flexibleHeredocCloserDelimiters {
			working[dot] = delimiter
			errors, valid := parseFlexibleHeredocTrial(working, closer)
			if !valid {
				continue
			}
			if errors > baseline {
				// Repairing a valid closer can expose declaration errors that
				// were previously swallowed by the unterminated heredoc; allow
				// that only when reserved-stub recovery can remove them.
				if reduced, ok := reservedStubCompositionErrorCount(working, baseline); ok {
					errors = reduced
				} else {
					continue
				}
			}
			if best == 0 || errors < bestErrors {
				best, bestErrors = delimiter, errors
			}
		}
		if best == 0 {
			working[dot] = '.'
			continue
		}
		working[dot] = best
		baseline = bestErrors
		changed = true
	}
	return changed
}

// parseFlexibleHeredocTrial parses content and reports its ERROR/MISSING node
// count plus whether the candidate heredoc structurally ends at the closer.
func parseFlexibleHeredocTrial(content []byte, closer flexibleHeredocCloser) (int, bool) {
	tree, err := parsePHPTree(content)
	if err != nil || tree == nil {
		return 0, false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root == nil {
		return 0, false
	}
	return countParseErrorNodes(root), treeHeredocEndsAtLabel(root, closer)
}

// countParseErrorNodes counts the ERROR and MISSING nodes in a subtree.
func countParseErrorNodes(n *treesitter.Node) int {
	if n == nil {
		return 0
	}
	count := 0
	if n.IsError() || n.IsMissing() {
		count++
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		count += countParseErrorNodes(n.Child(i))
	}
	return count
}

func isPHPHeredocLabelByte(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
