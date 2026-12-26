// Package fileops handles file and folder operations for PHP files.
//
// It provides functionality for:
//   - File and folder rename operations
package fileops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	protocol "github.com/tliron/glsp/protocol_3_16"
	treesitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// PerformanceMetrics contains timing and memory usage information for operations
type PerformanceMetrics struct {
	Operation    string                 `json:"operation"`
	StartTime    time.Time              `json:"startTime"`
	EndTime      time.Time              `json:"endTime"`
	Duration     time.Duration          `json:"duration"`
	MemoryBefore runtime.MemStats       `json:"memoryBefore"`
	MemoryAfter  runtime.MemStats       `json:"memoryAfter"`
	MemoryUsed   uint64                 `json:"memoryUsed"`
	Additional   map[string]interface{} `json:"additional,omitempty"`
}

func perfMetricsEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_PROFILE")))
	return v == "1" || v == "true" || v == "yes"
}

// NewPerformanceMetrics creates a new metrics collector for an operation.
// Memory stats are only collected when PHP_LSP_PROFILE=true to avoid stop-the-world pauses.
func NewPerformanceMetrics(operation string) *PerformanceMetrics {
	pm := &PerformanceMetrics{
		Operation:  operation,
		StartTime:  time.Now(),
		Additional: make(map[string]interface{}),
	}
	if perfMetricsEnabled() {
		runtime.ReadMemStats(&pm.MemoryBefore)
	}
	return pm
}

// Finish marks the operation as completed and calculates final metrics
func (pm *PerformanceMetrics) Finish() {
	pm.EndTime = time.Now()
	pm.Duration = pm.EndTime.Sub(pm.StartTime)

	if perfMetricsEnabled() {
		var memAfter runtime.MemStats
		runtime.ReadMemStats(&memAfter)
		pm.MemoryAfter = memAfter
		if memAfter.Alloc > pm.MemoryBefore.Alloc {
			pm.MemoryUsed = memAfter.Alloc - pm.MemoryBefore.Alloc
		}
	}
}

// AddAdditionalMetric adds an operation-specific metric
func (pm *PerformanceMetrics) AddAdditionalMetric(key string, value interface{}) {
	pm.Additional[key] = value
}

// PSR4Cache is a thread-safe, mtime-invalidated cache for PSR-4 mappings parsed
// from composer.json. Create one instance per workspace and share it across all
// FileOperations instances so the file is read at most once per change.
type PSR4Cache struct {
	mu       sync.RWMutex
	mappings psr4Mappings
	mtime    int64 // UnixNano of composer.json when mappings were loaded; 0 = not loaded
}

// NewPSR4Cache creates an empty cache.
func NewPSR4Cache() *PSR4Cache {
	return &PSR4Cache{}
}

// get returns the cached mappings if composer.json has not changed since the
// last load. composerPath must be the absolute path to composer.json.
func (c *PSR4Cache) get(composerPath string) (psr4Mappings, bool) {
	info, err := os.Stat(composerPath)
	if err != nil {
		return nil, false
	}
	currentMtime := info.ModTime().UnixNano()

	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.mtime != 0 && c.mtime == currentMtime {
		return c.mappings, true
	}
	return nil, false
}

// set stores mappings together with the current mtime of composer.json.
func (c *PSR4Cache) set(composerPath string, mappings psr4Mappings) {
	info, err := os.Stat(composerPath)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mtime = info.ModTime().UnixNano()
	c.mappings = mappings
}

// FileOperations handles PHP file and folder operations.
type FileOperations struct {
	workspaceRoot  string
	indexer        *indexer.Indexer
	getFileContent func(string) ([]byte, error)
	psr4Cache      *PSR4Cache
}

// New creates a new FileOperations instance.
// cache may be nil, in which case composer.json is parsed on every call.
func New(workspaceRoot string, idx *indexer.Indexer, getFileContent func(string) ([]byte, error), cache *PSR4Cache) *FileOperations {
	return &FileOperations{
		workspaceRoot:  workspaceRoot,
		indexer:        idx,
		getFileContent: getFileContent,
		psr4Cache:      cache,
	}
}

// cleanPath returns a cleaned, consistent path for comparison purposes.
// It applies filepath.Clean to normalize separators, remove double slashes,
// resolve dots, and strip trailing separators.
func cleanPath(p string) string {
	return filepath.Clean(p)
}

// findUseInsertionPoint returns the byte offset at which a new `use` statement
// should be inserted in a PHP source file. It returns the end offset of the
// last existing `use` statement, or the end of the `namespace` declaration if
// there are no use statements, or 0 if neither is present.
func findUseInsertionPoint(content []byte) int {
	lines := bytes.SplitAfter(content, []byte("\n"))
	off := 0
	pos := 0
	afterNamespace := 0
	for _, ln := range lines {
		trim := bytes.TrimLeft(ln, " \t\r")
		if bytes.HasPrefix(trim, []byte("namespace ")) {
			afterNamespace = pos + len(ln)
		}
		pos += len(ln)
	}
	if afterNamespace > 0 {
		off = afterNamespace
	}
	pos = 0
	lastUseEnd := 0
	for _, ln := range lines {
		trim := bytes.TrimLeft(ln, " \t\r")
		if bytes.HasPrefix(trim, []byte("use ")) {
			lastUseEnd = pos + len(ln)
		}
		pos += len(ln)
	}
	if lastUseEnd > off {
		off = lastUseEnd
	}
	return off
}

// HandleFileRename handles renaming or moving a PHP file.
func (fo *FileOperations) HandleFileRename(oldPath, newPath string) (*protocol.WorkspaceEdit, error) {
	logger.Info("file rename requested", "old", oldPath, "new", newPath)

	if fo.indexer == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	if fo.workspaceRoot == "" {
		return nil, fmt.Errorf("workspace root is not set")
	}

	oldContent, err := fo.getContent(oldPath)
	if err != nil {
		return nil, err
	}

	if analysis.CountNamespaceDefinitions(oldContent) != 1 {
		return &protocol.WorkspaceEdit{}, nil
	}

	nsInfo := analysis.ExtractNamespaceAndAliases(oldContent)
	oldNS := ""
	if nsInfo != nil {
		oldNS = strings.Trim(nsInfo.Namespace, "\\")
	}
	className := strings.TrimSpace(analysis.ExtractFirstClassLikeName(oldContent))
	if className == "" {
		return &protocol.WorkspaceEdit{}, nil
	}

	oldFullName := joinName(oldNS, className)

	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		return nil, err
	}
	if len(mappings) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	if !fo.isPSR4Compliant(oldPath, oldFullName, mappings) {
		return &protocol.WorkspaceEdit{}, nil
	}

	newNS, ok := fo.namespaceFromPath(newPath, mappings)
	if !ok {
		return &protocol.WorkspaceEdit{}, nil
	}
	newBaseName := strings.TrimSuffix(filepath.Base(newPath), filepath.Ext(newPath))
	if newBaseName == "" {
		return &protocol.WorkspaceEdit{}, nil
	}
	newClassName := newBaseName
	newFullName := joinName(newNS, newClassName)

	refs, err := fo.indexer.FindReferences(oldFullName)
	if err != nil {
		refs = nil
	}

	byURI := map[string][]protocol.TextEdit{}
	addEdit := func(path string, r protocol.Range, newText string) {
		uri := util.PathToURI(path)
		byURI[uri] = append(byURI[uri], protocol.TextEdit{Range: r, NewText: newText})
	}

	if oldNS != strings.Trim(newNS, "\\") {
		start, end, found := analysis.ExtractNamespaceNameByteRange(oldContent)
		if found {
			sl, sc := util.OffsetToLSP(oldContent, start)
			el, ec := util.OffsetToLSP(oldContent, end)
			addEdit(oldPath, protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}, newNS) //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
		}
	}

	if className != newClassName {
		start, end, found := analysis.ExtractFirstClassNameByteRange(oldContent)
		if found {
			sl, sc := util.OffsetToLSP(oldContent, start)
			el, ec := util.OffsetToLSP(oldContent, end)
			addEdit(oldPath, protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}, newClassName) //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
		}
	}

	aliasByFile := map[string]map[string]string{}
	getAliasMap := func(path string) map[string]string {
		if m, ok := aliasByFile[path]; ok {
			return m
		}
		m := map[string]string{}
		content, err := fo.getContent(path)
		if err == nil {
			ns := analysis.ExtractNamespaceAndAliases(content)
			if ns != nil {
				for alias, full := range ns.Aliases {
					m[alias] = full
				}
			}
		}
		aliasByFile[path] = m
		return m
	}

	// Track which files have their use statements replaced (to detect redundant uses after update).
	// Maps file path -> set of new full names whose use statements may become redundant.
	fileNewUsesByPath := map[string][]string{}

	for _, ref := range refs {
		path := ref.FilePath
		content, err := fo.getContent(path)
		if err != nil {
			continue
		}
		aliasMap := getAliasMap(path)

		startLine := ref.Line - 1
		endLine := ref.EndLine - 1
		if startLine < 0 || endLine < startLine {
			continue
		}
		start := util.PointToOffset(content, startLine, ref.Col)
		end := util.PointToOffset(content, endLine, ref.EndCol)
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}

		oldText := string(content[start:end])
		replacement := newClassName
		if strings.Contains(oldText, "\\") {
			replacement = newFullName
			if strings.HasPrefix(oldText, "\\") {
				replacement = "\\" + replacement
			}
			// Track that this file will now have a use/reference to newFullName
			fileNewUsesByPath[path] = append(fileNewUsesByPath[path], newFullName)
		} else {
			if resolved, ok := aliasMap[oldText]; ok && resolved != "" {
				if strings.TrimPrefix(resolved, "\\") == strings.TrimPrefix(oldFullName, "\\") {
					if oldText != shortSymbolName(oldFullName) {
						continue
					}
				}
			}
		}

		addEdit(path, storedRangeToLSP(content, ref.Line, ref.Col, ref.EndLine, ref.EndCol), replacement)
	}

	for _, ref := range refs {
		path := ref.FilePath
		content, err := fo.getContent(path)
		if err != nil {
			continue
		}
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, oldFullName)
		for _, loc := range groupLocs {
			startOff := loc[0]
			endOff := loc[1]
			sl, sc := util.OffsetToLSP(content, startOff)
			el, ec := util.OffsetToLSP(content, endOff)
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}} //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			addEdit(path, r, newClassName)
		}
	}

	for _, ref := range refs {
		path := ref.FilePath
		content, err := fo.getContent(path)
		if err != nil {
			continue
		}
		phpdocEdits := analysis.FindPhpDocEditsForSymbol(content, oldFullName, newFullName)
		for _, edit := range phpdocEdits {
			sl, sc := util.OffsetToLSP(content, edit.Start)
			el, ec := util.OffsetToLSP(content, edit.End)
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}} //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			addEdit(path, r, edit.Text)
		}
	}

	// Remove use statements that become redundant after a cross-namespace move:
	// if a file's namespace matches the new namespace of the moved class,
	// any use statement for oldFullName or newFullName in that file is redundant.
	// Only applies when the namespace actually changed (not same-namespace renames).
	cleanNewNS := strings.Trim(newNS, "\\")
	if cleanNewNS != "" && oldNS != cleanNewNS {
		processedPaths := map[string]bool{}
		for _, ref := range refs {
			path := ref.FilePath
			if processedPaths[path] {
				continue
			}
			processedPaths[path] = true

			content, err := fo.getContent(path)
			if err != nil {
				continue
			}
			fileNSInfo := analysis.ExtractNamespaceAndAliases(content)
			if fileNSInfo == nil {
				continue
			}
			fileNS := strings.Trim(fileNSInfo.Namespace, "\\")
			if fileNS != cleanNewNS {
				continue
			}
			// This file is in the same namespace as the moved class — remove redundant use statements.
			for _, candidate := range []string{oldFullName, newFullName} {
				locs := analysis.FindSimpleUseDeclarationByteRanges(content, candidate)
				for _, loc := range locs {
					sl, sc := util.OffsetToLSP(content, loc[0])
					el, ec := util.OffsetToLSP(content, loc[1])
					r := protocol.Range{
						Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
						End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
					}
					addEdit(path, r, "")
				}
			}
		}
	}

	if len(byURI) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	docChanges := make([]protocol.TextDocumentEdit, 0, len(byURI))
	for uriStr, edits := range byURI {
		sort.SliceStable(edits, func(i, j int) bool {
			if edits[i].Range.Start.Line != edits[j].Range.Start.Line {
				return edits[i].Range.Start.Line < edits[j].Range.Start.Line
			}
			return edits[i].Range.Start.Character < edits[j].Range.Start.Character
		})
		docChanges = append(docChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriStr}},
			Edits:        toAnySlice(edits),
		})
	}
	return &protocol.WorkspaceEdit{DocumentChanges: toAnySlice(docChanges)}, nil
}

// HandleFolderRename handles renaming or moving a folder containing PHP files.
func (fo *FileOperations) HandleFolderRename(oldPath, newPath string) (*protocol.WorkspaceEdit, error) {
	logger.Info("folder rename requested", "old", oldPath, "new", newPath)

	if fo.indexer == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}
	if fo.workspaceRoot == "" {
		return nil, fmt.Errorf("workspace root is not set")
	}

	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		return nil, err
	}
	if len(mappings) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	phpFiles, err := fo.collectPHPFiles(oldPath)
	if err != nil {
		return nil, err
	}
	if len(phpFiles) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	byURI := map[string][]protocol.TextEdit{}
	addEdit := func(path string, r protocol.Range, newText string) {
		uri := util.PathToURI(path)
		byURI[uri] = append(byURI[uri], protocol.TextEdit{Range: r, NewText: newText})
	}

	for _, oldFile := range phpFiles {
		rel, err := filepath.Rel(oldPath, oldFile)
		if err != nil {
			continue
		}
		newFile := filepath.Join(newPath, rel)

		oldContent, err := fo.getContent(oldFile)
		if err != nil {
			continue
		}
		if analysis.CountNamespaceDefinitions(oldContent) != 1 {
			continue
		}
		nsInfo := analysis.ExtractNamespaceAndAliases(oldContent)
		oldNS := ""
		if nsInfo != nil {
			oldNS = strings.Trim(nsInfo.Namespace, "\\")
		}
		className := strings.TrimSpace(analysis.ExtractFirstClassLikeName(oldContent))
		if className == "" {
			continue
		}
		oldFullName := joinName(oldNS, className)
		if !fo.isPSR4Compliant(oldFile, oldFullName, mappings) {
			continue
		}

		newNS, ok := fo.namespaceFromPath(newFile, mappings)
		if !ok {
			continue
		}
		newFullName := joinName(newNS, className)
		if strings.Trim(oldNS, "\\") != strings.Trim(newNS, "\\") {
			start, end, found := analysis.ExtractNamespaceNameByteRange(oldContent)
			if found {
				sl, sc := util.OffsetToLSP(oldContent, start)
				el, ec := util.OffsetToLSP(oldContent, end)
				addEdit(oldFile, protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}}, newNS) //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			}
		}

		refs, err := fo.indexer.FindReferences(oldFullName)
		if err != nil {
			refs = nil
		}
		for _, ref := range refs {
			path := ref.FilePath
			content, err := fo.getContent(path)
			if err != nil {
				continue
			}
			startLine := ref.Line - 1
			endLine := ref.EndLine - 1
			if startLine < 0 || endLine < startLine {
				continue
			}
			start := util.PointToOffset(content, startLine, ref.Col)
			end := util.PointToOffset(content, endLine, ref.EndCol)
			if start < 0 || end < 0 || start > end || end > len(content) {
				continue
			}
			oldText := string(content[start:end])
			replacement := className
			if strings.Contains(oldText, "\\") {
				replacement = newFullName
				if strings.HasPrefix(oldText, "\\") {
					replacement = "\\" + replacement
				}
			}
			addEdit(path, storedRangeToLSP(content, ref.Line, ref.Col, ref.EndLine, ref.EndCol), replacement)
		}
	}

	if len(byURI) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}

	docChanges := make([]protocol.TextDocumentEdit, 0, len(byURI))
	for uriStr, edits := range byURI {
		sort.SliceStable(edits, func(i, j int) bool {
			if edits[i].Range.Start.Line != edits[j].Range.Start.Line {
				return edits[i].Range.Start.Line < edits[j].Range.Start.Line
			}
			return edits[i].Range.Start.Character < edits[j].Range.Start.Character
		})
		docChanges = append(docChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriStr}},
			Edits:        toAnySlice(edits),
		})
	}
	return &protocol.WorkspaceEdit{DocumentChanges: toAnySlice(docChanges)}, nil
}

// storedRangeToLSP converts a stored range (1-based line, byte columns) to an
// LSP range using content for UTF-16 columns.
func storedRangeToLSP(content []byte, line, col, endLine, endCol int) protocol.Range {
	sl, sc := util.BytePositionToLSP(content, line-1, col)
	el, ec := util.BytePositionToLSP(content, endLine-1, endCol)
	return protocol.Range{
		Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // positions are non-negative
		End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // positions are non-negative
	}
}

// GetMoveClassInfo returns metadata about a class at the given position, for use in the Move Class code action.
func (fo *FileOperations) GetMoveClassInfo(uri string, line, char int) (any, error) {
	if fo.indexer == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, err
	}

	symbol, err := fo.indexer.GetSymbolAtPosition(filePath, line, char)
	if err != nil || symbol == nil {
		logger.Debug("GetMoveClassInfo: no symbol at position", "file", filePath, "line", line, "char", char)
		return nil, nil
	}

	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		logger.Debug("GetMoveClassInfo: symbol is not a class-like type", "kind", symbol.Kind)
		return nil, nil
	}

	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		logger.Debug("GetMoveClassInfo: failed to parse PSR-4 mappings", "err", err)
		return nil, nil
	}
	expected, ok := fo.psr4ExpectedPath(mappings, symbol.Name)
	if !ok {
		logger.Debug("GetMoveClassInfo: symbol not under a PSR-4 root", "symbol", symbol.Name)
		return nil, nil
	}
	if filepath.Clean(symbol.FilePath) != expected {
		logger.Debug("GetMoveClassInfo: file path does not match PSR-4 expected path", "actual", symbol.FilePath, "expected", expected)
		return nil, nil
	}

	return map[string]any{
		"fullName":         symbol.Name,
		"currentNamespace": namespaceOf(symbol.Name),
		"filePath":         symbol.FilePath,
	}, nil
}

// MoveClass moves a class to a new namespace.
func (fo *FileOperations) MoveClass(uri string, line, char int, newNS string) (any, error) {
	if fo.indexer == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, err
	}

	// Phase 1: Validate input — ensure the cursor is on a moveable class-like symbol
	// in a PSR-4-compliant single-namespace file.
	content, err := fo.getContent(filePath)
	if err == nil && analysis.CountNamespaceDefinitions(content) > 1 {
		return nil, fmt.Errorf("move class not supported for files with multiple namespace blocks")
	}

	symbol, err := fo.indexer.GetSymbolAtPosition(filePath, line, char)
	if err != nil || symbol == nil {
		logger.Debug("MoveClass: no symbol at position", "file", filePath, "line", line, "char", char)
		return nil, nil
	}

	if symbol.Kind != string(analysis.SymbolKindClass) &&
		symbol.Kind != string(analysis.SymbolKindInterface) &&
		symbol.Kind != string(analysis.SymbolKindTrait) &&
		symbol.Kind != string(analysis.SymbolKindEnum) {
		logger.Debug("MoveClass: symbol is not a class-like type", "kind", symbol.Kind)
		return nil, nil
	}

	// Phase 2: PSR-4 safety gate — both source and destination must be under a PSR-4 root.
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		logger.Debug("MoveClass: failed to parse PSR-4 mappings", "err", err)
		return nil, nil
	}

	expected, ok := fo.psr4ExpectedPath(mappings, symbol.Name)
	if !ok {
		logger.Debug("MoveClass: symbol not under a PSR-4 root", "symbol", symbol.Name)
		return nil, nil
	}
	if filepath.Clean(symbol.FilePath) != expected {
		logger.Debug("MoveClass: file path does not match PSR-4 expected path", "actual", symbol.FilePath, "expected", expected)
		return nil, nil
	}

	short := shortSymbolName(symbol.Name)
	cleanNS := strings.Trim(strings.TrimSpace(newNS), "\\")
	if cleanNS == "" {
		return nil, fmt.Errorf("move class requires a target namespace. Please provide a namespace for class %s", short)
	}

	newFullName := cleanNS + "\\" + short
	newPath, ok := fo.psr4ExpectedPath(mappings, newFullName)
	if !ok {
		logger.Debug("MoveClass: new name not under a PSR-4 root", "newFullName", newFullName)
		return nil, nil
	}

	if cleanPath(newPath) != cleanPath(filePath) {
		if _, statErr := os.Stat(newPath); statErr == nil {
			return nil, fmt.Errorf("destination file already exists: %s", newPath)
		}
	}

	pm := NewPerformanceMetrics("MoveClass")

	// Phase 3: Collect all references to the symbol across the workspace.
	refs, err := fo.indexer.FindReferences(symbol.Name)
	if err != nil {
		logger.Debug("MoveClass: failed to find references", "symbol", symbol.Name, "err", err)
		return nil, nil
	}

	// Phase 4: Build the workspace edit (text edits + file rename operations).
	edit, err := fo.buildMoveClassWorkspaceEdit(symbol.FilePath, newPath, symbol, refs, newFullName, cleanNS)
	if err != nil {
		return nil, err
	}

	pm.Finish()

	return map[string]any{
		"newPath":       newPath,
		"workspaceEdit": edit,
		"metrics": map[string]any{
			"durationMs":      pm.Duration.Milliseconds(),
			"memoryUsedBytes": pm.MemoryUsed,
			"refCount":        len(refs),
			"editCount":       len(edit.DocumentChanges),
		},
	}, nil
}

// RenameNamespace renames a namespace and updates all affected files.
func (fo *FileOperations) RenameNamespace(uri string, line, char int, newNSRaw string) (any, error) {
	if fo.indexer == nil {
		return nil, fmt.Errorf("indexer not initialized")
	}

	filePath, err := util.URIToPath(uri)
	if err != nil {
		return nil, err
	}

	// Phase 1: Validate input — read the source file and determine the namespace to rename.
	b, err := fo.getContent(filePath)
	if err != nil {
		// Fall back to disk
		b, err = os.ReadFile(filePath)
		if err != nil {
			logger.Debug("RenameNamespace: failed to read file", "file", filePath, "err", err)
			return nil, nil
		}
	}

	info := analysis.ExtractNamespaceAndAliases(b)
	if info == nil {
		logger.Debug("RenameNamespace: no namespace info in file", "file", filePath)
		return nil, nil
	}
	oldNS := strings.Trim(strings.TrimSpace(info.Namespace), "\\")
	newNS := strings.Trim(strings.TrimSpace(newNSRaw), "\\")

	if oldNS == "" || newNS == "" || oldNS == newNS {
		logger.Debug("RenameNamespace: no-op (empty or identical namespaces)", "old", oldNS, "new", newNS)
		return nil, nil
	}

	pm := NewPerformanceMetrics("RenameNamespace")

	// Phase 2: Compute the rename base — the minimal namespace segment that changed.
	oldParts := strings.Split(oldNS, "\\")
	newParts := strings.Split(newNS, "\\")

	diffIdx := -1
	minLen := len(oldParts)
	if len(newParts) < minLen {
		minLen = len(newParts)
	}
	for i := 0; i < minLen; i++ {
		if oldParts[i] != newParts[i] {
			diffIdx = i
			break
		}
	}
	if diffIdx == -1 {
		diffIdx = minLen
	}

	var oldBase, newBase string
	if len(oldParts) == len(newParts) {
		oldBaseLen := diffIdx + 1
		if oldBaseLen > len(oldParts) {
			oldBaseLen = len(oldParts)
		}
		newBaseLen := diffIdx + 1
		if newBaseLen > len(newParts) {
			newBaseLen = len(newParts)
		}
		oldBase = strings.Join(oldParts[:oldBaseLen], "\\")
		newBase = strings.Join(newParts[:newBaseLen], "\\")
	} else {
		oldBase = oldNS
		newBase = newNS
	}

	if oldBase == "" || newBase == "" {
		logger.Debug("RenameNamespace: could not determine rename base segments", "oldNS", oldNS, "newNS", newNS)
		return nil, nil
	}

	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		logger.Debug("RenameNamespace: failed to parse PSR-4 mappings", "err", err)
		return nil, nil
	}

	type filePlan struct {
		Path      string
		OldNS     string
		NewNS     string
		ClassName string
		OldFull   string
		NewFull   string
		OldExp    string
		NewExp    string
		MoveFile  bool
	}

	// Phase 3: Walk the workspace to collect all PHP files and build per-file plans
	// (old/new namespace, expected file paths, and whether the file needs to move).
	plans := map[string]*filePlan{}
	allPHP := []string{}
	multiNamespaceFiles := []string{}
	byPath := map[string][]protocol.TextEdit{}

	// fileCache memoizes file reads so each file is read at most once per operation.
	fileCache := map[string][]byte{}
	readFileCached := func(path string) ([]byte, error) {
		if b, ok := fileCache[path]; ok {
			return b, nil
		}
		b, ferr := fo.getContent(path)
		if ferr != nil {
			b, ferr = os.ReadFile(path)
			if ferr != nil {
				return nil, ferr
			}
		}
		fileCache[path] = b
		return b, nil
	}

	shouldSkipDir := func(name string) bool {
		return name == "vendor" || name == ".git" || name == ".idea" || name == ".vscode" || name == "node_modules"
	}

	walkErr := filepath.WalkDir(fo.workspaceRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".php") {
			return nil
		}
		fileB, ferr := readFileCached(path)
		if ferr != nil {
			return nil
		}
		if analysis.CountNamespaceDefinitions(fileB) > 1 {
			multiNamespaceFiles = append(multiNamespaceFiles, path)
			return nil
		}
		allPHP = append(allPHP, path)
		nsInfo2 := analysis.ExtractNamespaceAndAliases(fileB)
		if nsInfo2 == nil {
			return nil
		}
		ns := strings.Trim(strings.TrimSpace(nsInfo2.Namespace), "\\")
		if ns == "" {
			return nil
		}
		if ns != oldBase && !strings.HasPrefix(ns, oldBase+"\\") {
			return nil
		}
		relTail := strings.TrimPrefix(ns, oldBase)
		relTail = strings.TrimPrefix(relTail, "\\")
		newNsForFile := newBase
		if relTail != "" {
			newNsForFile = newNsForFile + "\\" + relTail
		}

		className := analysis.ExtractFirstClassLikeName(fileB)
		if className == "" {
			className = strings.TrimSuffix(filepath.Base(path), ".php")
		}
		oldFull := ns + "\\" + className
		newFull := newNsForFile + "\\" + className
		oldExpected, okOld := fo.psr4ExpectedPath(mappings, oldFull)
		newExpected, okNew := fo.psr4ExpectedPath(mappings, newFull)
		move := okOld && okNew && filepath.Clean(oldExpected) == filepath.Clean(path)

		plans[path] = &filePlan{
			Path:      path,
			OldNS:     ns,
			NewNS:     newNsForFile,
			ClassName: className,
			OldFull:   oldFull,
			NewFull:   newFull,
			OldExp:    oldExpected,
			NewExp:    newExpected,
			MoveFile:  move,
		}
		return nil
	})
	if walkErr != nil {
		logger.Debug("walkDir error in RenameNamespace", "error", walkErr)
	}

	addEdit := func(path string, r protocol.Range, newText string) {
		byPath[filepath.Clean(path)] = append(byPath[filepath.Clean(path)], protocol.TextEdit{Range: r, NewText: newText})
	}

	offsetToLSP := func(fileB []byte, off int) (int, int) {
		return util.OffsetToLSP(fileB, off)
	}

	addDeleteLineEdit := func(path string, startOffset int, endOffset int) {
		if startOffset < 0 || endOffset < startOffset {
			return
		}
		fileB, ferr := readFileCached(path)
		if ferr != nil {
			return
		}
		sl, sc := offsetToLSP(fileB, startOffset)
		el, ec := offsetToLSP(fileB, endOffset)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
		}
		addEdit(path, r, "")
	}

	addInsertOffsetEdit := func(path string, off int, newText string) {
		fileB, ferr := readFileCached(path)
		if ferr != nil {
			return
		}
		sl, sc := offsetToLSP(fileB, off)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			End:   protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
		}
		addEdit(path, r, newText)
	}

	// Phase 4: Generate text edits — update namespace declarations, use statements,
	// group-use clauses, and PHPDoc references across all affected PHP files.
	for _, p := range allPHP {
		fileB, ferr := readFileCached(p)
		if ferr != nil {
			continue
		}

		locs := analysis.FindNamespaceBaseReplacements(fileB, oldBase)
		for _, loc := range locs {
			sl, sc := offsetToLSP(fileB, loc[0])
			el, ec := offsetToLSP(fileB, loc[1])
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}} //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			addEdit(p, r, newBase)
		}

		relLocs, newRel := analysis.FindGroupUseClauseRelativeBaseRanges(fileB, oldBase, newBase)
		if len(relLocs) > 0 && newRel != "" {
			for _, loc := range relLocs {
				sl, sc := offsetToLSP(fileB, loc[0])
				el, ec := offsetToLSP(fileB, loc[1])
				r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}} //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
				addEdit(p, r, newRel)
			}
		}

		phpDocEdits := analysis.FindPhpDocEditsForNamespaceBase(fileB, oldBase, newBase)
		for _, e := range phpDocEdits {
			sl, sc := offsetToLSP(fileB, e.Start)
			el, ec := offsetToLSP(fileB, e.End)
			r := protocol.Range{Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, End: protocol.Position{Line: uint32(el), Character: uint32(ec)}} //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			addEdit(p, r, e.Text)
		}
	}

	// Handle multi-namespace files: add use imports for symbols that stay in old namespace
	if fo.indexer != nil && len(multiNamespaceFiles) > 0 {
		untouchedSymbols := map[string]struct{}{}
		for _, mf := range multiNamespaceFiles {
			mfB, ferr := readFileCached(mf)
			if ferr != nil {
				continue
			}
			mfNSInfo := analysis.ExtractNamespaceAndAliases(mfB)
			if mfNSInfo == nil {
				continue
			}
			mfNS := strings.Trim(strings.TrimSpace(mfNSInfo.Namespace), "\\")
			if mfNS == "" || (mfNS != oldBase && !strings.HasPrefix(mfNS, oldBase+"\\")) {
				continue
			}
			symbols, serr := fo.indexer.FindSymbolsByFile(mf)
			if serr != nil {
				continue
			}
			for _, s := range symbols {
				if s.Kind != string(analysis.SymbolKindClass) &&
					s.Kind != string(analysis.SymbolKindInterface) &&
					s.Kind != string(analysis.SymbolKindTrait) &&
					s.Kind != string(analysis.SymbolKindEnum) {
					continue
				}
				full := strings.Trim(strings.TrimSpace(s.Name), "\\")
				if full == "" {
					continue
				}
				sNS := strings.Trim(strings.TrimSpace(namespaceOf(full)), "\\")
				if sNS == "" || (sNS != oldBase && !strings.HasPrefix(sNS, oldBase+"\\")) {
					continue
				}
				untouchedSymbols[full] = struct{}{}
			}
		}

		neededImportsByFile := map[string]map[string]struct{}{}
		for full := range untouchedSymbols {
			refs2, rerr := fo.indexer.FindReferences(full)
			if rerr != nil {
				continue
			}
			depNS := strings.Trim(strings.TrimSpace(namespaceOf(full)), "\\")
			if depNS == "" {
				continue
			}
			for _, ref := range refs2 {
				pl, ok := plans[ref.FilePath]
				if !ok || !pl.MoveFile {
					continue
				}
				fileNS := strings.Trim(strings.TrimSpace(pl.NewNS), "\\")
				if fileNS == "" || fileNS == depNS {
					continue
				}
				m, ok2 := neededImportsByFile[pl.Path]
				if !ok2 {
					m = map[string]struct{}{}
					neededImportsByFile[pl.Path] = m
				}
				m[full] = struct{}{}
			}
		}

		for path, deps := range neededImportsByFile {
			fileB, ferr := readFileCached(path)
			if ferr != nil {
				continue
			}

			off := findUseInsertionPoint(fileB)

			toInsert := make([]string, 0, len(deps))
			for full := range deps {
				if len(analysis.FindUseClauseNameRanges(fileB, full)) > 0 {
					continue
				}
				toInsert = append(toInsert, full)
			}
			sort.Strings(toInsert)
			for _, full := range toInsert {
				addInsertOffsetEdit(path, off, "use "+full+";\n")
				off += len("use " + full + ";\n")
			}
		}
	}

	// Remove redundant simple use statements
	for p, pl := range plans {
		fileB, ferr := readFileCached(p)
		if ferr != nil {
			continue
		}
		fileNSInfo := analysis.ExtractNamespaceAndAliases(fileB)
		if fileNSInfo == nil {
			continue
		}
		fileNS := strings.Trim(strings.TrimSpace(pl.NewNS), "\\")
		if fileNS == "" {
			continue
		}
		for _, full := range fileNSInfo.Aliases {
			cleanFull := strings.Trim(strings.TrimSpace(full), "\\")
			if cleanFull == "" {
				continue
			}
			if strings.Trim(strings.TrimSpace(namespaceOf(cleanFull)), "\\") != fileNS {
				continue
			}
			locs := analysis.FindSimpleUseDeclarationByteRanges(fileB, cleanFull)
			for _, loc := range locs {
				addDeleteLineEdit(p, loc[0], loc[1])
			}
		}
	}

	documentChanges := make([]any, 0, len(plans))

	oldDirs := make(map[string]bool)

	// Build PSR-4 root directories set
	psr4Roots := make(map[string]bool)
	for _, dirs := range mappings {
		for _, dir := range dirs {
			psr4Roots[filepath.Clean(dir)] = true
		}
	}

	// Phase 5: Generate file rename operations — group individual file moves into
	// directory renames where all files in a directory are being moved together.
	movedFiles := map[string]string{}
	for _, pl := range plans {
		if !pl.MoveFile {
			continue
		}
		if filepath.Clean(pl.OldExp) == filepath.Clean(pl.NewExp) {
			continue
		}
		movedFiles[filepath.Clean(pl.OldExp)] = filepath.Clean(pl.NewExp)
	}

	dirRenameMap := map[string]string{}
	coveredByDirRename := map[string]bool{}
	dirRenames := make([]protocol.RenameFile, 0)

	if len(movedFiles) > 0 {
		isUnder := func(path string, dir string) bool {
			dir = filepath.Clean(dir)
			path = filepath.Clean(path)
			if dir == "." || dir == "" {
				return false
			}
			if path == dir {
				return true
			}
			return strings.HasPrefix(path, dir+string(filepath.Separator))
		}

		isDirRenameSafe := func(oldDir string, newDir string) bool {
			oldDir = filepath.Clean(oldDir)
			newDir = filepath.Clean(newDir)
			if oldDir == "" || oldDir == "." || oldDir == fo.workspaceRoot {
				return false
			}
			if oldDir == newDir {
				return false
			}
			if psr4Roots[oldDir] || psr4Roots[newDir] {
				return false
			}
			if st, sterr := os.Stat(newDir); sterr == nil && st.IsDir() {
				return false
			}
			var bad bool
			walkErr := filepath.WalkDir(oldDir, func(p string, d os.DirEntry, werr error) error {
				if werr != nil {
					bad = true
					return werr
				}
				// Use Lstat to detect symlinks and avoid infinite loops on cyclic symlinks.
				linfo, lstatErr := os.Lstat(p)
				if lstatErr != nil {
					bad = true
					return lstatErr
				}
				if linfo.Mode()&os.ModeSymlink != 0 {
					bad = true
					return fmt.Errorf("symlink detected: %s", p)
				}
				if d.IsDir() {
					return nil
				}
				cp := filepath.Clean(p)
				if _, ok := movedFiles[cp]; !ok {
					bad = true
					return fmt.Errorf("extra file")
				}
				return nil
			})
			if walkErr != nil && !bad {
				_ = walkErr // WalkDir stopped early due to "extra file"
			}
			return !bad
		}

		candidates := map[string]string{}
		for oldFile, newFile := range movedFiles {
			oldDir := filepath.Dir(oldFile)
			if oldDir == "" || oldDir == "." {
				continue
			}
			current := oldDir
			for current != "" && current != "." && current != fo.workspaceRoot {
				if psr4Roots[filepath.Clean(current)] {
					break
				}
				rel := strings.TrimPrefix(oldFile, filepath.Clean(current)+string(filepath.Separator))
				if rel == oldFile {
					break
				}
				candNewDir := strings.TrimSuffix(newFile, rel)
				candNewDir = filepath.Clean(candNewDir)
				if prev, ok := candidates[filepath.Clean(current)]; ok {
					if prev != candNewDir {
						candidates[filepath.Clean(current)] = ""
					}
				} else {
					candidates[filepath.Clean(current)] = candNewDir
				}
				current = filepath.Dir(current)
			}
		}

		candDirs := make([]string, 0, len(candidates))
		for dir := range candidates {
			candDirs = append(candDirs, dir)
		}
		sort.Slice(candDirs, func(i, j int) bool {
			return strings.Count(candDirs[i], string(filepath.Separator)) < strings.Count(candDirs[j], string(filepath.Separator))
		})

		chosenOldDirs := make([]string, 0)
		for _, oldDir := range candDirs {
			newDir := candidates[oldDir]
			if newDir == "" {
				continue
			}
			ok := true
			for oldFile, newFile := range movedFiles {
				if !isUnder(oldFile, oldDir) {
					continue
				}
				rel := strings.TrimPrefix(oldFile, filepath.Clean(oldDir)+string(filepath.Separator))
				if filepath.Clean(filepath.Join(newDir, rel)) != filepath.Clean(newFile) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			for _, ch := range chosenOldDirs {
				if isUnder(oldDir, ch) || isUnder(ch, oldDir) {
					ok = false
					break
				}
			}
			if !ok || !isDirRenameSafe(oldDir, newDir) {
				continue
			}

			dirRenames = append(dirRenames, protocol.RenameFile{
				Kind:   "rename",
				OldURI: util.PathToURI(oldDir),
				NewURI: util.PathToURI(newDir),
			})
			dirRenameMap[filepath.Clean(oldDir)] = filepath.Clean(newDir)
			chosenOldDirs = append(chosenOldDirs, oldDir)

			for oldFile := range movedFiles {
				if isUnder(oldFile, oldDir) {
					coveredByDirRename[oldFile] = true
				}
			}
		}
	}

	for _, dr := range dirRenames {
		documentChanges = append(documentChanges, dr)
		oldDir, derr := util.URIToPath(dr.OldURI)
		if derr == nil && oldDir != "" && oldDir != "." && oldDir != fo.workspaceRoot {
			oldDirs[oldDir] = true
		}
	}

	fileRenames := make([]protocol.RenameFile, 0)
	for _, pl := range plans {
		if !pl.MoveFile || filepath.Clean(pl.OldExp) == filepath.Clean(pl.NewExp) || coveredByDirRename[filepath.Clean(pl.OldExp)] {
			continue
		}
		fileRenames = append(fileRenames, protocol.RenameFile{
			Kind:   "rename",
			OldURI: util.PathToURI(pl.OldExp),
			NewURI: util.PathToURI(pl.NewExp),
		})
		oldDir := filepath.Dir(pl.OldExp)
		if oldDir != "" && oldDir != "." && oldDir != fo.workspaceRoot {
			oldDirs[oldDir] = true
		}
	}
	for _, rf := range fileRenames {
		documentChanges = append(documentChanges, rf)
	}

	mapPathAfterRenames := func(p string) string {
		p = filepath.Clean(p)
		if newP, ok := movedFiles[p]; ok && !coveredByDirRename[p] {
			return filepath.Clean(newP)
		}
		bestOld := ""
		bestNew := ""
		for oldDir, newDir := range dirRenameMap {
			oldDir = filepath.Clean(oldDir)
			prefix := oldDir + string(filepath.Separator)
			if strings.HasPrefix(p, prefix) {
				if len(oldDir) > len(bestOld) {
					bestOld = oldDir
					bestNew = newDir
				}
			}
		}
		if bestOld != "" {
			rel := strings.TrimPrefix(p, bestOld+string(filepath.Separator))
			return filepath.Clean(filepath.Join(bestNew, rel))
		}
		return p
	}

	for p, edits := range byPath {
		finalPath := mapPathAfterRenames(p)
		uriStr := util.PathToURI(finalPath)
		sort.Slice(edits, func(i, j int) bool {
			if edits[i].Range.Start.Line != edits[j].Range.Start.Line {
				return edits[i].Range.Start.Line < edits[j].Range.Start.Line
			}
			return edits[i].Range.Start.Character < edits[j].Range.Start.Character
		})
		editsAny := toAnySlice(edits)
		documentChanges = append(documentChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriStr},
				Version:                nil,
			},
			Edits: editsAny,
		})
	}

	// Phase 6: Clean up empty directories — walk up from each renamed directory,
	// deleting directories that are now empty (respecting PSR-4 root boundaries).
	dirsToCheck := make([]string, 0, len(oldDirs))
	for dir := range oldDirs {
		dirsToCheck = append(dirsToCheck, dir)
	}
	sort.Slice(dirsToCheck, func(i, j int) bool {
		return strings.Count(dirsToCheck[i], string(filepath.Separator)) > strings.Count(dirsToCheck[j], string(filepath.Separator))
	})

	dirRenameOldDirs := make(map[string]bool, len(dirRenames))
	for _, dr := range dirRenames {
		p, derr := util.URIToPath(dr.OldURI)
		if derr == nil {
			dirRenameOldDirs[filepath.Clean(p)] = true
		}
	}

	movedOldFiles := make(map[string]bool, len(movedFiles))
	for oldP := range movedFiles {
		movedOldFiles[filepath.Clean(oldP)] = true
	}

	dirEmptyMemo := map[string]bool{}
	dirEmptySeen := map[string]bool{}
	var dirBecomesEmpty func(dir string) bool
	dirBecomesEmpty = func(dir string) bool {
		dir = filepath.Clean(dir)
		if v, ok := dirEmptyMemo[dir]; ok {
			return v
		}
		if dirEmptySeen[dir] {
			return false
		}
		dirEmptySeen[dir] = true

		entries, derr := os.ReadDir(dir)
		if derr != nil {
			dirEmptyMemo[dir] = false
			return false
		}
		for _, entry := range entries {
			entryPath := filepath.Clean(filepath.Join(dir, entry.Name()))
			if entry.IsDir() {
				if dirRenameOldDirs[entryPath] || dirBecomesEmpty(entryPath) {
					continue
				}
				dirEmptyMemo[dir] = false
				return false
			}
			if movedOldFiles[entryPath] {
				continue
			}
			dirEmptyMemo[dir] = false
			return false
		}
		dirEmptyMemo[dir] = true
		return true
	}

	checkedDirs := make(map[string]bool)
	for _, dir := range dirsToCheck {
		currentDir := dir
		for currentDir != "" && currentDir != "." && currentDir != fo.workspaceRoot {
			if checkedDirs[currentDir] {
				break
			}
			checkedDirs[currentDir] = true
			if psr4Roots[filepath.Clean(currentDir)] {
				break
			}
			if dirBecomesEmpty(currentDir) {
				documentChanges = append(documentChanges, protocol.DeleteFile{
					Kind: "delete",
					URI:  util.PathToURI(currentDir),
					Options: &protocol.DeleteFileOptions{
						Recursive:         boolPtr(false),
						IgnoreIfNotExists: boolPtr(true),
					},
				})
			} else {
				break
			}
			currentDir = filepath.Dir(currentDir)
		}
	}

	if len(documentChanges) == 0 {
		logger.Debug("RenameNamespace: no document changes produced", "oldBase", oldBase, "newBase", newBase)
		return nil, nil
	}

	pm.Finish()

	return map[string]any{
		"oldBase":       oldBase,
		"newBase":       newBase,
		"workspaceEdit": &protocol.WorkspaceEdit{DocumentChanges: documentChanges},
		"metrics": map[string]any{
			"durationMs":      pm.Duration.Milliseconds(),
			"memoryUsedBytes": pm.MemoryUsed,
			"fileCount":       len(plans),
			"editCount":       len(documentChanges),
		},
	}, nil
}

// buildMoveClassWorkspaceEdit builds the workspace edit for moving a class to a new namespace.
func (fo *FileOperations) buildMoveClassWorkspaceEdit(
	oldDefinitionFile string,
	newDefinitionFile string,
	definitionSymbol *store.SymbolInfo,
	references []store.UsageInfo,
	newFullName string,
	newNamespace string,
) (*protocol.WorkspaceEdit, error) {
	metrics := NewPerformanceMetrics("buildMoveClassWorkspaceEdit")
	defer func() {
		metrics.Finish()
		logger.Debug("build move class workspace edit metrics", "metrics", map[string]interface{}{
			"operation":         metrics.Operation,
			"durationMs":        metrics.Duration.Milliseconds(),
			"memoryUsedBytes":   metrics.MemoryUsed,
			"referenceCount":    len(references),
			"oldDefinitionFile": oldDefinitionFile,
			"newDefinitionFile": newDefinitionFile,
		})
	}()

	fileContents := map[string][]byte{}
	oldFullName := ""
	if definitionSymbol != nil {
		oldFullName = definitionSymbol.Name
	}
	readContent := func(path string) ([]byte, error) {
		if bv, ok := fileContents[path]; ok {
			return bv, nil
		}
		bv, err := fo.getContent(path)
		if err != nil {
			bv, err = os.ReadFile(path)
			if err != nil {
				return nil, err
			}
		}
		fileContents[path] = bv
		return bv, nil
	}

	byFile := map[string][]protocol.TextEdit{}
	addEdit := func(path string, r protocol.Range, newText string) {
		uri := util.PathToURI(path)
		byFile[uri] = append(byFile[uri], protocol.TextEdit{Range: r, NewText: newText})
	}

	addReplaceOffsetEdit := func(path string, startOffset int, endOffset int, newText string) {
		if startOffset < 0 || endOffset < startOffset {
			return
		}
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		sl, sc := util.OffsetToLSP(content, startOffset)
		el, ec := util.OffsetToLSP(content, endOffset)
		r := protocol.Range{
			Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
			End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
		}
		addEdit(path, r, newText)
	}

	defContent, err := readContent(oldDefinitionFile)
	if err == nil {
		shouldUpdateNamespace := false
		if oldFullName != "" && analysis.CountNamespaceDefinitions(defContent) == 1 {
			mappings, merr := fo.parsePSR4Mappings()
			if merr == nil {
				if fo.isPSR4Compliant(oldDefinitionFile, oldFullName, mappings) {
					shouldUpdateNamespace = true
				}
			}
		}

		if shouldUpdateNamespace {
			start, end, ok := analysis.ExtractNamespaceNameByteRange(defContent)
			if ok {
				sl, sc := util.OffsetToLSP(defContent, start)
				el, ec := util.OffsetToLSP(defContent, end)
				r := protocol.Range{
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
				}
				addEdit(oldDefinitionFile, r, newNamespace)
			}
		}
	}

	aliasByFile := map[string]map[string]string{}
	namespaceByFile := map[string]string{}
	getAliasMap := func(path string) map[string]string {
		if m, ok := aliasByFile[path]; ok {
			return m
		}
		m := map[string]string{}
		content, cerr := readContent(path)
		if cerr == nil {
			ns := analysis.ExtractNamespaceAndAliases(content)
			if ns != nil {
				for alias, full := range ns.Aliases {
					m[alias] = full
				}
			}
		}
		aliasByFile[path] = m
		return m
	}
	getNamespace := func(path string) string {
		if ns, ok := namespaceByFile[path]; ok {
			return ns
		}
		ns := ""
		content, cerr := readContent(path)
		if cerr == nil {
			info2 := analysis.ExtractNamespaceAndAliases(content)
			if info2 != nil {
				ns = strings.TrimSpace(info2.Namespace)
			}
		}
		namespaceByFile[path] = ns
		return ns
	}

	oldFullName = definitionSymbol.Name
	oldShortName := shortSymbolName(oldFullName)
	newShortName := shortSymbolName(newFullName)
	if oldShortName != "" && newShortName != "" && oldShortName != newShortName {
		if dc, derr := readContent(oldDefinitionFile); derr == nil {
			start, end, ok := analysis.ExtractFirstClassNameByteRange(dc)
			if ok {
				sl, sc := util.OffsetToLSP(dc, start)
				el, ec := util.OffsetToLSP(dc, end)
				r := protocol.Range{
					Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
					End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
				}
				addEdit(oldDefinitionFile, r, newShortName)
			}
		}
	}

	noOpMove := strings.TrimSpace(namespaceOf(oldFullName)) == strings.TrimSpace(newNamespace)
	oldNamespace := strings.TrimSpace(namespaceOf(oldFullName))

	type shortUsage struct {
		full   string
		alias  string
		ranges [][2]int
	}
	oldShortToFullFromMovedFile := map[string]shortUsage{}
	collectOldNamespaceShortUsagesFromMovedFile := func() {
		if noOpMove || strings.TrimSpace(oldNamespace) == "" || strings.TrimSpace(newNamespace) == "" ||
			strings.TrimSpace(oldNamespace) == strings.TrimSpace(newNamespace) {
			return
		}
		content, cerr := readContent(oldDefinitionFile)
		if cerr != nil {
			return
		}
		if analysis.CountNamespaceDefinitions(content) > 1 {
			return
		}
		doc, perr := analysis.Parse(context.Background(), content, oldDefinitionFile)
		if perr != nil || doc == nil || doc.Tree == nil {
			return
		}
		defer doc.Tree.Close()
		syms, serr := analysis.ExtractSymbolsTreeSitter(doc)
		if serr != nil {
			return
		}
		defined := map[string]struct{}{}
		for _, s := range syms {
			kind := s.Kind
			if kind == analysis.SymbolKindClass || kind == analysis.SymbolKindInterface || kind == analysis.SymbolKindTrait || kind == analysis.SymbolKindEnum {
				fullDef := strings.TrimPrefix(strings.TrimSpace(s.Name), "\\")
				if fullDef != "" {
					defined[fullDef] = struct{}{}
				}
			}
		}
		for _, s := range syms {
			if s.Kind != analysis.SymbolKindUsage {
				continue
			}
			full := strings.TrimPrefix(strings.TrimSpace(s.Name), "\\")
			if full == "" {
				continue
			}
			if _, ok := defined[full]; ok {
				continue
			}
			if strings.TrimSpace(namespaceOf(full)) != strings.TrimSpace(oldNamespace) {
				continue
			}
			short := shortSymbolName(full)
			if short == "" || strings.Contains(full, "::") || strings.Contains(short, "::") || full == oldFullName {
				continue
			}
			rng := [2]int{int(s.Range.StartByte), int(s.Range.EndByte)}
			entry := oldShortToFullFromMovedFile[short]
			if entry.full == "" {
				entry.full = full
				entry.alias = short
			}
			if entry.full != full {
				continue
			}
			entry.ranges = append(entry.ranges, rng)
			oldShortToFullFromMovedFile[short] = entry
		}
	}
	collectOldNamespaceShortUsagesFromMovedFile()

	ensureGroupUseEdits := func(path string) {
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		oldNS := namespaceOf(oldFullName)
		newNS := namespaceOf(newFullName)
		ranges := analysis.FindGroupUseBaseRanges(content, oldNS, oldFullName)
		for _, rg := range ranges {
			addReplaceOffsetEdit(path, rg[0], rg[1], newNS)
		}
	}
	ensureGroupUseEdits(oldDefinitionFile)

	ensureUseForMovedFileOldNamespaceShortDeps := func() {
		if noOpMove || strings.TrimSpace(oldNamespace) == "" || strings.TrimSpace(newNamespace) == "" ||
			strings.TrimSpace(oldNamespace) == strings.TrimSpace(newNamespace) || len(oldShortToFullFromMovedFile) == 0 {
			return
		}
		content, cerr := readContent(oldDefinitionFile)
		if cerr != nil {
			return
		}
		hasIdentTokenLocal := func(bv []byte, tok string) bool {
			if tok == "" {
				return false
			}
			t := []byte(tok)
			isIdent := func(c byte) bool {
				return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '\\'
			}
			for i := 0; i+len(t) <= len(bv); i++ {
				if !bytes.Equal(bv[i:i+len(t)], t) {
					continue
				}
				if i > 0 && isIdent(bv[i-1]) {
					continue
				}
				j := i + len(t)
				if j < len(bv) && isIdent(bv[j]) {
					continue
				}
				return true
			}
			return false
		}
		aliasMap := getAliasMap(oldDefinitionFile)
		for short, info2 := range oldShortToFullFromMovedFile {
			full := info2.full
			if len(analysis.FindUseClauseNameRanges(content, full)) > 0 || !hasIdentTokenLocal(content, short) {
				continue
			}
			aliasToUse := short
			if resolved, ok := aliasMap[short]; ok && strings.TrimSpace(resolved) != "" && strings.TrimSpace(resolved) != strings.TrimSpace(full) {
				base := short + "Alias"
				alias := base
				const maxAliasAttempts = 100
				for i := 2; i <= maxAliasAttempts; i++ {
					if _, exists := aliasMap[alias]; !exists {
						break
					}
					alias = fmt.Sprintf("%s%d", base, i)
				}
				if _, exists := aliasMap[alias]; exists {
					logger.Debug("buildMoveClassWorkspaceEdit: could not find unique alias after max attempts", "base", base)
					continue
				}
				aliasToUse = alias
			}
			off := findUseInsertionPoint(content)
			insertText := "use " + full
			if aliasToUse != short {
				insertText += " as " + aliasToUse
			}
			insertText += ";\n"
			addReplaceOffsetEdit(oldDefinitionFile, off, off, insertText)
			aliasMap[aliasToUse] = full
			info2.alias = aliasToUse
			if aliasToUse != short {
				for _, rg := range info2.ranges {
					addReplaceOffsetEdit(oldDefinitionFile, rg[0], rg[1], aliasToUse)
				}
			}
			oldShortToFullFromMovedFile[short] = info2
		}
	}
	ensureUseForMovedFileOldNamespaceShortDeps()

	updateSimpleUse := func(path string) {
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		// In a file that will live in the target namespace after the move,
		// removeRedundantUseInTargetNamespace deletes simple (unaliased) uses
		// of the moved class. Skip the name update for those clauses so the
		// workspace edit never contains a replacement nested inside a deletion.
		removesOldSimpleUse := false
		if !noOpMove && strings.TrimSpace(newNamespace) != "" {
			fileNS := strings.TrimSpace(getNamespace(path))
			if filepath.Clean(path) == filepath.Clean(oldDefinitionFile) {
				fileNS = strings.TrimSpace(newNamespace)
			}
			removesOldSimpleUse = fileNS == strings.TrimSpace(newNamespace)
		}
		var removedOldUseDecls [][2]int
		if removesOldSimpleUse && definitionSymbol != nil {
			removedOldUseDecls = analysis.FindSimpleUseDeclarationByteRanges(content, definitionSymbol.Name)
		}
		isRemoved := func(loc [2]int) bool {
			for _, decl := range removedOldUseDecls {
				if loc[0] >= decl[0] && loc[1] <= decl[1] {
					return true
				}
			}
			return false
		}
		locs := analysis.FindUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range locs {
			if isRemoved(loc) {
				continue
			}
			addReplaceOffsetEdit(path, loc[0], loc[1], newFullName)
		}
		groupLocs := analysis.FindGroupUseClauseNameRanges(content, definitionSymbol.Name)
		for _, loc := range groupLocs {
			if oldShortName == newShortName {
				continue
			}
			addReplaceOffsetEdit(path, loc[0], loc[1], newShortName)
		}
	}
	updateFullyQualified := func(path string) {
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		locs := analysis.FindFullyQualifiedNameRanges(content, definitionSymbol.Name)
		for _, loc := range locs {
			addReplaceOffsetEdit(path, loc[0], loc[1], newFullName)
		}
	}
	removeRedundantUseInTargetNamespace := func(path string) {
		if noOpMove || strings.TrimSpace(newNamespace) == "" {
			return
		}
		fileNS := strings.TrimSpace(getNamespace(path))
		if filepath.Clean(path) == filepath.Clean(oldDefinitionFile) {
			fileNS = strings.TrimSpace(newNamespace)
		}
		if fileNS != strings.TrimSpace(newNamespace) {
			return
		}
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		candidates := []string{}
		if oldFullName != "" {
			candidates = append(candidates, oldFullName)
		}
		if newFullName != "" && newFullName != oldFullName {
			candidates = append(candidates, newFullName)
		}
		trimStart := func(start int) int {
			if start <= 0 {
				return 0
			}
			i := start - 1
			for i >= 0 && (content[i] == ' ' || content[i] == '\t') {
				i--
			}
			if i >= 0 && (content[i] == '\n' || content[i] == '\r') {
				newStart := i
				if content[i] == '\n' && i > 0 && content[i-1] == '\r' {
					newStart = i - 1
				}
				return newStart
			}
			return start
		}
		shouldTrim := filepath.Clean(path) == filepath.Clean(oldDefinitionFile)
		for _, full := range candidates {
			locs := analysis.FindSimpleUseDeclarationByteRanges(content, full)
			for _, loc := range locs {
				start := loc[0]
				if shouldTrim {
					start = trimStart(loc[0])
				}
				addReplaceOffsetEdit(path, start, loc[1], "")
			}
		}
		sameNamespaceUseLocs := analysis.FindUseStatementsByNamespace(content, fileNS)
		for _, loc := range sameNamespaceUseLocs {
			start := loc[0]
			if shouldTrim {
				start = trimStart(loc[0])
			}
			addReplaceOffsetEdit(path, start, loc[1], "")
		}
	}

	addUseStatementsForSameFileClasses := func(path string) {
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		movedFileContent, merr := readContent(oldDefinitionFile)
		if merr != nil {
			return
		}
		doc, perr := analysis.Parse(context.Background(), movedFileContent, "")
		if perr != nil || doc == nil || doc.Tree == nil {
			return
		}
		defer doc.Tree.Close()

		root := doc.Tree.RootNode()
		if root == nil {
			return
		}

		var classesInMovedFile []string
		var walk func(n *treesitter.Node)
		walk = func(n *treesitter.Node) {
			if n == nil {
				return
			}
			if n.Kind() == "class_declaration" || n.Kind() == "interface_declaration" || n.Kind() == "trait_declaration" {
				for i := uint(0); i < n.ChildCount(); i++ {
					child := n.Child(i)
					if child.Kind() == "name" {
						r := child.Range()
						className := string(movedFileContent[r.StartByte:r.EndByte])
						if className != shortSymbolName(definitionSymbol.Name) {
							classesInMovedFile = append(classesInMovedFile, className)
						}
						break
					}
				}
			}
			for i := uint(0); i < n.ChildCount(); i++ {
				walk(n.Child(i))
			}
		}
		walk(root)

		for _, className := range classesInMovedFile {
			aliasMap := getAliasMap(path)
			if resolved, ok := aliasMap[className]; ok && resolved != "" {
				continue
			}
			if bytes.Contains(content, []byte("new "+className)) || bytes.Contains(content, []byte(className+"::")) {
				fullClassName := newNamespace + "\\" + className
				insertText := "use " + fullClassName + ";\n"
				off := findUseInsertionPoint(content)
				addReplaceOffsetEdit(path, off, off, insertText)
			}
		}
	}

	affected := map[string]struct{}{}
	affected[oldDefinitionFile] = struct{}{}
	for _, ref := range references {
		affected[ref.FilePath] = struct{}{}
	}

	aliasedPhpDocByFile := map[string]string{}
	phpDocInsertedUseByFile := map[string]bool{}

	// Expand affected files via phpdoc scanning
	walkErr2 := filepath.WalkDir(fo.workspaceRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == ".git" || name == ".idea" || name == ".vscode" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".php") {
			return nil
		}
		bv, berr := os.ReadFile(path)
		if berr != nil {
			return nil
		}
		if analysis.PhpDocHasTypeReference(bv, oldFullName) {
			affected[path] = struct{}{}
		}
		return nil
	})
	if walkErr2 != nil {
		logger.Debug("walkDir error in buildMoveClassWorkspaceEdit", "error", walkErr2)
	}

	ensureUseForPhpDocShort := func(path string) {
		if noOpMove || strings.TrimSpace(newNamespace) == "" {
			return
		}
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		info2 := analysis.ExtractNamespaceAndAliases(content)
		if info2 == nil {
			return
		}
		fileNS := strings.Trim(strings.TrimSpace(info2.Namespace), "\\")
		if strings.TrimSpace(fileNS) == strings.TrimSpace(newNamespace) {
			return
		}
		if len(analysis.FindUseClauseNameRanges(content, newFullName)) > 0 {
			return
		}
		aliasMap := getAliasMap(path)
		// An unaliased import of the moved symbol is rewritten to newFullName by
		// updateSimpleUse and keeps binding the same short name. Do not add a
		// second use statement for the new full name in that case.
		if oldFullName != "" && oldFullName != newFullName && oldShortName == newShortName {
			if resolved, ok := aliasMap[oldShortName]; ok &&
				strings.TrimPrefix(strings.TrimSpace(resolved), "\\") == strings.TrimPrefix(oldFullName, "\\") {
				return
			}
		}
		if resolved, ok := aliasMap[newShortName]; ok && resolved != "" && resolved != oldFullName {
			if !analysis.PhpDocHasTypeReference(content, oldFullName) {
				return
			}
			base := newShortName + "Alias"
			alias := base
			if _, ok2 := aliasMap[alias]; ok2 {
				const maxAliasAttempts = 100
				found := false
				for i := 2; i <= maxAliasAttempts; i++ {
					cand := fmt.Sprintf("%s%d", base, i)
					if _, exists := aliasMap[cand]; !exists {
						alias = cand
						found = true
						break
					}
				}
				if !found {
					logger.Debug("RenameNamespace: could not find unique alias after max attempts", "base", base)
					return
				}
			}
			insertText := "use " + newFullName + " as " + alias + ";\n"
			off := findUseInsertionPoint(content)
			addReplaceOffsetEdit(path, off, off, insertText)
			aliasedPhpDocByFile[path] = alias
			phpDocAliasEdits := analysis.FindPhpDocEditsForFullyQualifiedSymbolReplacement(content, oldFullName, alias)
			for _, e := range phpDocAliasEdits {
				addReplaceOffsetEdit(path, e.Start, e.End, e.Text)
			}
			return
		}
		if !analysis.PhpDocHasResolvableShortTypeReference(content, oldFullName) {
			return
		}
		off := findUseInsertionPoint(content)
		insertText := "use " + newFullName + ";\n"
		addReplaceOffsetEdit(path, off, off, insertText)
		phpDocInsertedUseByFile[path] = true
	}

	ensureUseForShortRefsAfterMove := func(path string) {
		if noOpMove || phpDocInsertedUseByFile[path] || strings.TrimSpace(newNamespace) == "" {
			return
		}
		content, cerr := readContent(path)
		if cerr != nil {
			return
		}
		fileNS := strings.Trim(strings.TrimSpace(getNamespace(path)), "\\")
		if strings.TrimSpace(fileNS) == "" || strings.TrimSpace(oldNamespace) == "" ||
			strings.TrimSpace(fileNS) != strings.TrimSpace(oldNamespace) ||
			strings.TrimSpace(fileNS) == strings.TrimSpace(newNamespace) {
			return
		}
		if len(analysis.FindUseClauseNameRanges(content, newFullName)) > 0 {
			return
		}
		aliasMap := getAliasMap(path)
		if resolved, ok := aliasMap[newShortName]; ok && resolved != "" && resolved != oldFullName {
			return
		}
		off := findUseInsertionPoint(content)
		addReplaceOffsetEdit(path, off, off, "use "+newFullName+";\n")
	}

	for path := range affected {
		updateSimpleUse(path)
		updateFullyQualified(path)
		removeRedundantUseInTargetNamespace(path)
		addUseStatementsForSameFileClasses(path)
		ensureGroupUseEdits(path)
		ensureUseForPhpDocShort(path)
	}

	hasIdentToken := func(bv []byte, tok string) bool {
		if tok == "" {
			return false
		}
		t := []byte(tok)
		isIdent := func(c byte) bool {
			return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '\\'
		}
		for i := 0; i+len(t) <= len(bv); i++ {
			if !bytes.Equal(bv[i:i+len(t)], t) {
				continue
			}
			if i > 0 && isIdent(bv[i-1]) {
				continue
			}
			j := i + len(t)
			if j < len(bv) && isIdent(bv[j]) {
				continue
			}
			return true
		}
		return false
	}

	needsShortRefUse := map[string]bool{}
	for _, ref := range references {
		path := ref.FilePath
		content, cerr := readContent(path)
		if cerr != nil {
			continue
		}
		inTargetNamespace := strings.TrimSpace(newNamespace) != "" && strings.TrimSpace(getNamespace(path)) == strings.TrimSpace(newNamespace)
		aliasMap := getAliasMap(path)
		fileNS := strings.TrimSpace(getNamespace(path))

		startLine := ref.Line - 1
		endLine := ref.EndLine - 1
		if startLine < 0 || endLine < startLine {
			continue
		}
		start := util.PointToOffset(content, startLine, ref.Col)
		end := util.PointToOffset(content, endLine, ref.EndCol)
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}

		oldText := string(content[start:end])
		lineStart := bytes.LastIndex(content[:start], []byte("\n")) + 1
		lineEnd := bytes.Index(content[start:], []byte("\n"))
		if lineEnd < 0 {
			lineEnd = len(content)
		} else {
			lineEnd = start + lineEnd
		}
		trimLine := bytes.TrimLeft(content[lineStart:lineEnd], " \t\r")
		if bytes.HasPrefix(trimLine, []byte("use ")) {
			continue
		}
		if analysis.IsOffsetInsideUseDeclaration(content, start) {
			continue
		}
		// Skip PHPDoc refs that were already handled by ensureUseForPhpDocShort (alias path).
		if _, hasAlias := aliasedPhpDocByFile[path]; hasAlias {
			if analysis.IsOffsetInsidePhpDoc(content, start) {
				continue
			}
		}
		if inTargetNamespace {
			continue
		}

		if !noOpMove && strings.TrimSpace(fileNS) == strings.TrimSpace(oldNamespace) {
			if resolved, ok := aliasMap[oldShortName]; !ok || strings.TrimSpace(resolved) == "" {
				if oldText != oldShortName && hasIdentToken(content, oldShortName) {
					needsShortRefUse[path] = true
				}
			}
		}
		if !noOpMove && strings.TrimSpace(fileNS) != "" && strings.TrimSpace(oldNamespace) != "" {
			if strings.TrimSpace(fileNS) == strings.TrimSpace(oldNamespace) {
				if oldText == oldShortName {
					if resolved, ok := aliasMap[oldShortName]; !ok || strings.TrimSpace(resolved) == "" {
						needsShortRefUse[path] = true
					}
				}
			}
		}

		replacement := newShortName
		editRange := storedRangeToLSP(content, ref.Line, ref.Col, ref.EndLine, ref.EndCol)
		if strings.Contains(oldText, "\\") {
			replacement = newFullName
			if strings.HasPrefix(oldText, "\\") {
				// Keep the leading separator in place and replace only the
				// canonical name span, matching FindFullyQualifiedNameRanges so
				// both detection paths produce identical edits.
				if start+1 <= end {
					sl, sc := util.OffsetToLSP(content, start+1)
					el, ec := util.OffsetToLSP(content, end)
					editRange = protocol.Range{
						Start: protocol.Position{Line: uint32(sl), Character: uint32(sc)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
						End:   protocol.Position{Line: uint32(el), Character: uint32(ec)}, //nolint:gosec // protocol.Position requires uint32; tree-sitter values are non-negative
					}
				}
			}
		} else {
			if oldShortName == newShortName {
				continue
			}
			if resolved, ok := aliasMap[oldText]; ok && resolved != "" {
				if resolved == oldFullName {
					if oldText != shortSymbolName(oldFullName) {
						continue
					}
				}
			}
		}

		addEdit(path, editRange, replacement)
	}

	for path, need := range needsShortRefUse {
		if need {
			ensureUseForShortRefsAfterMove(path)
		}
	}

	// PHPDoc edits for affected files
	for path := range affected {
		if _, ok := aliasedPhpDocByFile[path]; ok {
			continue
		}
		content, cerr := readContent(path)
		if cerr != nil {
			continue
		}
		edits := analysis.FindPhpDocEditsForSymbol(content, oldFullName, newFullName)
		for _, e := range edits {
			start := e.Start
			text := e.Text
			// Preserve a leading namespace separator instead of replacing it,
			// matching updateFullyQualified/reference edits so equivalent
			// replacements collapse during deduplication.
			if start >= 0 && start < len(content) && content[start] == '\\' && strings.HasPrefix(text, "\\") {
				start++
				text = strings.TrimPrefix(text, "\\")
			}
			addReplaceOffsetEdit(path, start, e.End, text)
		}
	}

	documentChanges := make([]any, 0, len(byFile)+1)
	uris := make([]string, 0, len(byFile))
	for uriStr := range byFile {
		uris = append(uris, uriStr)
	}
	sort.Strings(uris)
	type editKey struct {
		startLine, startChar uint32
		endLine, endChar     uint32
		newText              string
	}
	posLess := func(a, b protocol.Position) bool {
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Character < b.Character
	}
	rangeContains := func(outer, inner protocol.Range) bool {
		return !posLess(inner.Start, outer.Start) && !posLess(outer.End, inner.End)
	}
	rangeOverlaps := func(a, b protocol.Range) bool {
		return posLess(a.Start, b.End) && posLess(b.Start, a.End)
	}
	for _, uriStr := range uris {
		rawEdits := byFile[uriStr]
		// Deduplicate identical edits first: several move-class paths
		// (indexed references, fully-qualified scans, PHPDoc scans, group-use
		// helpers) can legitimately discover the same replacement.
		deduped := make([]protocol.TextEdit, 0, len(rawEdits))
		seen := make(map[editKey]struct{}, len(rawEdits))
		for _, e := range rawEdits {
			key := editKey{
				startLine: e.Range.Start.Line,
				startChar: e.Range.Start.Character,
				endLine:   e.Range.End.Line,
				endChar:   e.Range.End.Character,
				newText:   e.NewText,
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			deduped = append(deduped, e)
		}
		sort.SliceStable(deduped, func(i, j int) bool {
			if deduped[i].Range.Start.Line != deduped[j].Range.Start.Line {
				return deduped[i].Range.Start.Line < deduped[j].Range.Start.Line
			}
			if deduped[i].Range.Start.Character != deduped[j].Range.Start.Character {
				return deduped[i].Range.Start.Character < deduped[j].Range.Start.Character
			}
			if deduped[i].Range.End.Line != deduped[j].Range.End.Line {
				return deduped[i].Range.End.Line < deduped[j].Range.End.Line
			}
			return deduped[i].Range.End.Character < deduped[j].Range.End.Character
		})
		// Merge containment when both edits produce the same replacement text
		// (for example a deletion emitted once for the declaration line and
		// once for the declaration node). The wider replacement supersedes the
		// narrower one.
		merged := make([]protocol.TextEdit, 0, len(deduped))
		for _, e := range deduped {
			if n := len(merged); n > 0 {
				prev := merged[n-1]
				if prev.NewText == e.NewText && rangeContains(prev.Range, e.Range) {
					continue
				}
				if prev.NewText == e.NewText && rangeContains(e.Range, prev.Range) {
					merged[n-1] = e
					continue
				}
			}
			merged = append(merged, e)
		}
		for i := 1; i < len(merged); i++ {
			if rangeOverlaps(merged[i-1].Range, merged[i].Range) {
				return nil, fmt.Errorf("overlapping move-class edits in %s: %+v and %+v", uriStr, merged[i-1], merged[i])
			}
		}
		documentChanges = append(documentChanges, protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriStr},
			},
			Edits: toAnySlice(merged),
		})
	}

	if filepath.Clean(oldDefinitionFile) != filepath.Clean(newDefinitionFile) {
		documentChanges = append(documentChanges, protocol.RenameFile{
			Kind:   "rename",
			OldURI: util.PathToURI(oldDefinitionFile),
			NewURI: util.PathToURI(newDefinitionFile),
		})

		mappings, merr := fo.parsePSR4Mappings()
		if merr == nil {
			psr4Roots := make(map[string]bool)
			for _, dirs := range mappings {
				for _, dir := range dirs {
					psr4Roots[filepath.Clean(dir)] = true
				}
			}

			movedFileName := filepath.Base(oldDefinitionFile)
			curDir := filepath.Dir(oldDefinitionFile)
			for curDir != "" && curDir != "." && curDir != fo.workspaceRoot {
				if psr4Roots[filepath.Clean(curDir)] {
					break
				}
				entries, derr := os.ReadDir(curDir)
				if derr != nil {
					break
				}
				isEmptyAfterMove := true
				for _, e := range entries {
					if e.Name() == movedFileName {
						continue
					}
					isEmptyAfterMove = false
					break
				}
				if !isEmptyAfterMove {
					break
				}
				documentChanges = append(documentChanges, protocol.DeleteFile{
					Kind: "delete",
					URI:  util.PathToURI(curDir),
					Options: &protocol.DeleteFileOptions{
						Recursive:         boolPtr(false),
						IgnoreIfNotExists: boolPtr(true),
					},
				})
				curDir = filepath.Dir(curDir)
			}
		}
	}

	if len(documentChanges) == 0 {
		return &protocol.WorkspaceEdit{}, nil
	}
	return &protocol.WorkspaceEdit{DocumentChanges: documentChanges}, nil
}

func (fo *FileOperations) getContent(path string) ([]byte, error) {
	if fo.getFileContent == nil {
		return nil, fmt.Errorf("getFileContent not configured")
	}
	return fo.getFileContent(path)
}

type psr4Mappings map[string][]string

func (fo *FileOperations) parsePSR4Mappings() (psr4Mappings, error) {
	composerPath := filepath.Join(fo.workspaceRoot, "composer.json")
	if fo.psr4Cache != nil {
		if mappings, ok := fo.psr4Cache.get(composerPath); ok {
			return mappings, nil
		}
	}
	mappings := fo.loadPSR4Mappings()
	if fo.psr4Cache != nil {
		fo.psr4Cache.set(composerPath, mappings)
	}
	return mappings, nil
}

func (fo *FileOperations) loadPSR4Mappings() psr4Mappings {
	composerPath := filepath.Join(fo.workspaceRoot, "composer.json")
	b, err := fo.getContent(composerPath)
	if err != nil {
		// Try reading from disk
		b, err = os.ReadFile(composerPath)
		if err != nil {
			logger.Debug("parsePSR4Mappings: composer.json not found", "path", composerPath, "err", err)
			return nil
		}
	}

	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		logger.Debug("parsePSR4Mappings: failed to parse composer.json", "path", composerPath, "err", err)
		return nil
	}

	out := psr4Mappings{}

	// Read autoload.psr-4 first (takes priority)
	var autoload map[string]any
	if a, ok := doc["autoload"].(map[string]any); ok {
		autoload = a
	}
	var psr4 map[string]any
	if p, ok := autoload["psr-4"].(map[string]any); ok {
		psr4 = p
	}
	for k, v := range psr4 {
		prefix := strings.Trim(k, "\\")
		if prefix == "" {
			continue
		}
		switch vv := v.(type) {
		case string:
			p := strings.TrimSpace(vv)
			if p != "" {
				out[prefix] = append(out[prefix], filepath.Clean(filepath.Join(fo.workspaceRoot, p)))
			}
		case []any:
			for _, item := range vv {
				s, ok := item.(string)
				if !ok {
					continue
				}
				s = strings.TrimSpace(s)
				if s != "" {
					out[prefix] = append(out[prefix], filepath.Clean(filepath.Join(fo.workspaceRoot, s)))
				}
			}
		}
	}

	// Read autoload-dev.psr-4 (only add if prefix not already defined)
	var autoloadDev map[string]any
	if a, ok := doc["autoload-dev"].(map[string]any); ok {
		autoloadDev = a
	}
	var psr4Dev map[string]any
	if p, ok := autoloadDev["psr-4"].(map[string]any); ok {
		psr4Dev = p
	}
	for k, v := range psr4Dev {
		prefix := strings.Trim(k, "\\")
		if prefix == "" {
			continue
		}
		// Don't override autoload entries
		if _, exists := out[prefix]; exists {
			continue
		}
		switch vv := v.(type) {
		case string:
			p := strings.TrimSpace(vv)
			if p != "" {
				out[prefix] = append(out[prefix], filepath.Clean(filepath.Join(fo.workspaceRoot, p)))
			}
		case []any:
			for _, item := range vv {
				s, ok := item.(string)
				if !ok {
					continue
				}
				s = strings.TrimSpace(s)
				if s != "" {
					out[prefix] = append(out[prefix], filepath.Clean(filepath.Join(fo.workspaceRoot, s)))
				}
			}
		}
	}

	if len(out) == 0 {
		logger.Debug("parsePSR4Mappings: no PSR-4 mappings found in composer.json", "path", composerPath)
		return nil
	}
	return out
}

func (fo *FileOperations) isPSR4Compliant(filePath, fullName string, mappings psr4Mappings) bool {
	fullName = strings.Trim(fullName, "\\")
	filePath = filepath.Clean(filePath)
	for prefix, dirs := range mappings {
		prefix = strings.Trim(prefix, "\\")
		if prefix == "" {
			continue
		}
		if fullName == prefix || strings.HasPrefix(fullName, prefix+"\\") {
			rel := strings.TrimPrefix(fullName, prefix)
			rel = strings.Trim(rel, "\\")
			parts := []string{}
			if rel != "" {
				parts = strings.Split(rel, "\\")
			}
			for _, dir := range dirs {
				p := append([]string{dir}, parts...)
				expected := filepath.Clean(filepath.Join(p...) + ".php")
				if expected == filePath {
					return true
				}
			}
		}
	}
	return false
}

// psr4ExpectedPath returns the expected file path for a fully-qualified class name,
// using the most specific (longest) matching PSR-4 prefix.
func (fo *FileOperations) psr4ExpectedPath(mappings psr4Mappings, fullName string) (string, bool) {
	fullName = strings.Trim(fullName, "\\")

	// Find the most specific (longest) prefix match
	bestPrefix := ""
	var bestDirs []string
	for prefix, dirs := range mappings {
		prefix = strings.Trim(prefix, "\\")
		if prefix == "" {
			continue
		}
		if fullName != prefix && !strings.HasPrefix(fullName, prefix+"\\") {
			continue
		}
		if len(prefix) > len(bestPrefix) {
			bestPrefix = prefix
			bestDirs = dirs
		}
	}

	if bestPrefix == "" || len(bestDirs) == 0 {
		return "", false
	}

	rel := strings.TrimPrefix(fullName, bestPrefix)
	rel = strings.Trim(rel, "\\")
	var parts []string
	if rel != "" {
		parts = strings.Split(rel, "\\")
	}

	// Use the first directory
	dir := bestDirs[0]
	p := append([]string{dir}, parts...)
	expected := filepath.Clean(filepath.Join(p...) + ".php")
	return expected, true
}

func (fo *FileOperations) namespaceFromPath(filePath string, mappings psr4Mappings) (string, bool) {
	filePath = filepath.Clean(filePath)
	base := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	if base == "" {
		return "", false
	}

	for prefix, dirs := range mappings {
		for _, dir := range dirs {
			dir = filepath.Clean(dir)
			rel, err := filepath.Rel(dir, filePath)
			if err != nil {
				continue
			}
			if strings.HasPrefix(rel, "..") {
				continue
			}
			rel = filepath.ToSlash(rel)
			rel = strings.TrimSuffix(rel, ".php")
			parts := strings.Split(rel, "/")
			if len(parts) == 0 {
				continue
			}
			if parts[len(parts)-1] != base {
				continue
			}
			parts = parts[:len(parts)-1]
			ns := strings.Trim(prefix, "\\")
			for _, p := range parts {
				p = strings.TrimSpace(p)
				if p == "" {
					continue
				}
				ns = joinName(ns, p)
			}
			return strings.Trim(ns, "\\"), true
		}
	}
	return "", false
}

// namespaceOf returns the namespace part of a fully-qualified name.
func namespaceOf(fullName string) string {
	fullName = strings.Trim(fullName, "\\")
	if i := strings.LastIndex(fullName, "\\"); i >= 0 {
		return fullName[:i]
	}
	return ""
}

func joinName(a, b string) string {
	a = strings.Trim(a, "\\")
	b = strings.Trim(b, "\\")
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\\" + b
}

func shortSymbolName(full string) string {
	full = strings.Trim(full, "\\")
	if full == "" {
		return ""
	}
	if idx := strings.LastIndex(full, "\\"); idx >= 0 {
		return full[idx+1:]
	}
	return full
}

func toAnySlice[T any](in []T) []any {
	out := make([]any, 0, len(in))
	for i := range in {
		out = append(out, in[i])
	}
	return out
}

func boolPtr(b bool) *bool {
	return &b
}

// ExpectedPathForClass returns the PSR-4 expected file path for a fully-qualified class name.
func (fo *FileOperations) ExpectedPathForClass(fullName string) (string, bool) {
	mappings, err := fo.parsePSR4Mappings()
	if err != nil || mappings == nil {
		return "", false
	}
	return fo.psr4ExpectedPath(mappings, fullName)
}

// ValidatePSR4Compliance checks whether filePath matches the PSR-4 expected path for fullName.
func (fo *FileOperations) ValidatePSR4Compliance(filePath, fullName string) bool {
	mappings, err := fo.parsePSR4Mappings()
	if err != nil {
		return false
	}
	return fo.isPSR4Compliant(filePath, fullName, mappings)
}

func (fo *FileOperations) collectPHPFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == ".git" || name == ".idea" || name == ".vscode" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".php") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
