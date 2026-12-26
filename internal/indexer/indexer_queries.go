package indexer

import (
	"fmt"
	"strings"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
)

// QueryIndex is the read-only query surface of the index. It intentionally
// contains only methods that answer questions about indexed state; lifecycle,
// indexing, and maintenance operations stay on *Indexer.
type QueryIndex interface {
	FindDefinition(symbolName string) (*store.SymbolInfo, error)
	FindReferences(symbolName string) ([]store.UsageInfo, error)
	FindAllReferences(symbolName string) ([]store.UsageInfo, error)
	FindMemberDefinition(class, member string) (*store.SymbolInfo, error)
	MemberFamily(class, member string) ([]store.SymbolInfo, error)
	FindImplementations(interfaceName string) ([]store.SymbolInfo, error)
	FindChildren(parentName string) ([]store.SymbolInfo, error)
	FindParents(childName string) ([]store.SymbolInfo, error)
	FindMethodInterfaceImplementation(methodName, className string) ([]store.SymbolInfo, error)
	FindInterfacesImplementedByClass(className string) ([]store.SymbolInfo, error)
	FindSymbolsByFile(filePath string) ([]store.SymbolInfo, error)
	FindUsagesByFile(filePath string) ([]store.UsageInfo, error)
	FileDependencies(filePath string) ([]string, error)
	FilesDependingOnAny(fqcns []string) ([]string, error)
	FileRelationFingerprint(filePath string) (string, error)
	FindSymbolByName(symbolName string) (*store.SymbolInfo, error)
	GetSymbolAtPosition(filePath string, line, column int) (*store.SymbolInfo, error)
	GetSymbolAtExactPosition(filePath string, line, column int) (*store.SymbolInfo, error)
}

var _ QueryIndex = (*Indexer)(nil)

func (i *Indexer) FindDefinition(symbolName string) (*store.SymbolInfo, error) {
	return i.storage.FindDefinition(symbolName)
}

func (i *Indexer) FindReferences(symbolName string) ([]store.UsageInfo, error) {
	return i.storage.FindReferences(symbolName)
}

// FindAllReferences expands member references across ancestors and descendants.
func (i *Indexer) FindAllReferences(symbolName string) ([]store.UsageInfo, error) {
	return i.storage.FindAllReferences(symbolName)
}

// FindMemberDefinition returns the declaration a member usage points at.
func (i *Indexer) FindMemberDefinition(class, member string) (*store.SymbolInfo, error) {
	return i.storage.FindMemberDefinition(class, member)
}

// MemberFamily returns declarations of a member across the type family.
func (i *Indexer) MemberFamily(class, member string) ([]store.SymbolInfo, error) {
	return i.storage.MemberFamily(class, member)
}

func (i *Indexer) FindImplementations(interfaceName string) ([]store.SymbolInfo, error) {
	return i.storage.FindImplementations(interfaceName)
}

func (i *Indexer) FindChildren(parentName string) ([]store.SymbolInfo, error) {
	return i.storage.FindChildren(parentName)
}

func (i *Indexer) FindParents(childName string) ([]store.SymbolInfo, error) {
	return i.storage.FindParents(childName)
}

func (i *Indexer) FindMethodInterfaceImplementation(methodName, className string) ([]store.SymbolInfo, error) {
	return i.storage.FindMethodInterfaceImplementation(methodName, className)
}

func (i *Indexer) FindInterfacesImplementedByClass(className string) ([]store.SymbolInfo, error) {
	return i.storage.FindInterfacesImplementedByClass(className)
}

func (i *Indexer) FindSymbolsByFile(filePath string) ([]store.SymbolInfo, error) {
	return i.storage.FindSymbolsByFile(filePath)
}

func (i *Indexer) FindUsagesByFile(filePath string) ([]store.UsageInfo, error) {
	return i.storage.FindUsagesByFile(filePath)
}

// FileDependencies returns the FQCNs the file's declarations depend on.
func (i *Indexer) FileDependencies(filePath string) ([]string, error) {
	return i.storage.FileDependencies(filePath)
}

// FilesDependingOnAny returns files whose dependency set contains any FQCN.
func (i *Indexer) FilesDependingOnAny(fqcns []string) ([]string, error) {
	return i.storage.FilesDependingOnAny(fqcns)
}

// ClearStubsNotUnder drops stub-origin files from removed stub roots. It is a
// maintenance operation, not a read query, so it is not part of QueryIndex.
func (i *Indexer) ClearStubsNotUnder(roots []string) error {
	return i.storage.ClearStubsNotUnder(roots)
}

// FileRelationFingerprint returns a canonical fingerprint of the hierarchy and
// trait relationship rows owned by classes declared in filePath.
func (i *Indexer) FileRelationFingerprint(filePath string) (string, error) {
	return i.storage.FileRelationFingerprint(filePath)
}

func (i *Indexer) FindSymbolByName(symbolName string) (*store.SymbolInfo, error) {
	return i.storage.FindSymbolByName(symbolName)
}

// FunctionExists reports whether a function declaration is indexed, regardless
// of whether it has an explicit return type.
func (i *Indexer) FunctionExists(function string) bool {
	ok, err := i.storage.FunctionExists(function)
	return err == nil && ok
}

func (i *Indexer) GetSymbolAtPosition(filePath string, line, column int) (*store.SymbolInfo, error) {
	symbol, err := i.GetSymbolAtExactPosition(filePath, line, column)
	if err == nil {
		return symbol, nil
	}

	// Refactoring entry points (code actions, move class) are often invoked
	// with the cursor anywhere in a declaration, so keep a coarse line-based
	// fallback here. Navigation handlers use GetSymbolAtExactPosition instead.
	symbols, err := i.storage.GetSymbolsByFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to get symbols for file: %w", err)
	}
	if len(symbols) == 0 {
		return nil, fmt.Errorf("no symbol found near position %d:%d", line, column)
	}

	var closestSymbol *store.SymbolInfo
	minDistance := 1000000
	targetLine := line + 1 // DB lines are 1-based, LSP lines are 0-based
	for idx := range symbols {
		distance := abs(symbols[idx].Line - targetLine)
		if distance < minDistance {
			minDistance = distance
			closestSymbol = &symbols[idx]
		}
	}

	logger.Debug("found closest symbol", "symbolName", closestSymbol.Name, "distance", minDistance)
	return closestSymbol, nil
}

// GetSymbolAtExactPosition resolves the usage or declaration under the
// position and returns an error when nothing covers it. It never guesses:
// returning a nearby declaration would make go-to-definition jump to an
// unrelated symbol.
func (i *Indexer) GetSymbolAtExactPosition(filePath string, line, column int) (*store.SymbolInfo, error) {
	logger.Debug("GetSymbolAtExactPosition called", "filePath", filePath, "line", line, "column", column)

	// First check if we're on a usage - if so, find the definition
	usageSymbol, err := i.getUsageAtPosition(filePath, line, column)
	if err == nil && usageSymbol != nil {
		logger.Debug("found usage symbol", "symbolName", usageSymbol.SymbolName)
		// Member usages point at a method or property declaration, which is
		// not a class-like symbol and needs the member-aware lookup.
		if class, member, ok := splitMemberName(usageSymbol.SymbolName); ok {
			def, err := i.storage.FindMemberDefinition(class, member)
			if err == nil && def != nil {
				return def, nil
			}
		}
		def, err := i.storage.FindDefinition(usageSymbol.SymbolName)
		if err == nil && def != nil {
			return def, nil
		}
		return nil, fmt.Errorf("usage %s has no definition", usageSymbol.SymbolName)
	}

	// Not on a usage: accept only a declaration whose name range covers the
	// position.
	symbols, err := i.storage.GetSymbolsByFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to get symbols for file: %w", err)
	}
	dbLine := line + 1 // DB lines are 1-based, LSP lines are 0-based
	for idx := range symbols {
		s := &symbols[idx]
		if dbLine < s.Line || dbLine > s.EndLine {
			continue
		}
		if dbLine == s.Line && column < s.Col {
			continue
		}
		if dbLine == s.EndLine && column > s.EndCol {
			continue
		}
		return s, nil
	}
	return nil, fmt.Errorf("no symbol at position %d:%d", line, column)
}

func (i *Indexer) getUsageAtPosition(filePath string, line, column int) (*store.UsageInfo, error) {
	// LSP coordinates are 0-based. The DB stores 1-based lines but 0-based columns.
	return i.storage.FindUsageAtPosition(filePath, line+1, column)
}

func splitMemberName(name string) (string, string, bool) {
	if idx := strings.Index(name, "::"); idx >= 0 {
		return name[:idx], name[idx+2:], true
	}
	return "", name, false
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
