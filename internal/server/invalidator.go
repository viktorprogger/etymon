package server

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/viktorprogger/php-etymon/internal/indexer"
	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/internal/store"
	"github.com/viktorprogger/php-etymon/internal/util"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// invalidationReader is the narrow read surface the invalidator needs from an
// indexer. *indexer.Indexer implements it; tests inject failing implementations.
type invalidationReader interface {
	FindSymbolsByFile(filePath string) ([]store.SymbolInfo, error)
	FileRelationFingerprint(filePath string) (string, error)
	FilesDependingOnAny(fqcns []string) ([]string, error)
}

var _ invalidationReader = (*indexer.Indexer)(nil)

// invalidator coalesces reindex work per file and fans a declaration change out
// to the files that depend on it. Generation numbers make a stale queued run a
// no-op; the reindex queue already bounds each file to one active run plus one
// rerun.
type invalidator struct {
	server *Server
	// enabled is the rollout switch PHP_LSP_INCREMENTAL_INVALIDATION=0.
	enabled bool

	mu         sync.Mutex
	generation map[string]uint64
	lastRun    map[string]uint64
	priority   map[string]struct{}
	// activeDeps retains a running invalidation's pre-change dependency names
	// so requests can recognize in-flight pre-change reverse edges even after
	// reconciliation removed them from the index.
	activeDeps map[string]map[string]struct{}
	// activeDeclared retains pre-change declaration names for a running
	// invalidation so consumers depending on a removed/renamed declaration
	// still wait through the post-reconcile cascade window.
	activeDeclared map[string]map[string]struct{}

	// readerFor resolves the read surface for a file. Production returns the
	// server's indexer; tests replace it with a failing fake.
	readerFor func(filePath string) invalidationReader
	// reconcile applies a changed file to the index. Production delegates to
	// the server; tests replace it to observe whether an aborted run got here.
	reconcile func(filePath string)
}

func newInvalidator(server *Server) *invalidator {
	inv := &invalidator{
		server:         server,
		enabled:        os.Getenv("PHP_LSP_INCREMENTAL_INVALIDATION") != "0",
		generation:     make(map[string]uint64),
		lastRun:        make(map[string]uint64),
		priority:       make(map[string]struct{}),
		activeDeps:     make(map[string]map[string]struct{}),
		activeDeclared: make(map[string]map[string]struct{}),
	}
	inv.readerFor = func(filePath string) invalidationReader {
		idx := inv.indexerForFile(filePath)
		if idx == nil {
			return nil
		}
		return idx
	}
	inv.reconcile = func(filePath string) {
		idx := inv.indexerForFile(filePath)
		if idx == nil {
			return
		}
		inv.reconcileFile(idx, filePath)
	}
	return inv
}

// reconcileFile applies one invalidated file to idx. The indexer's single-file
// operations wait for a started initial scan themselves; an unstarted indexer
// has no initial scan to wait for, so invalidation must not block in
// WaitForReady.
func (inv *invalidator) reconcileFile(idx *indexer.Indexer, filePath string) {
	s := inv.server
	if s == nil || idx == nil || s.isStubPath(filePath) || s.isStopped() {
		return
	}

	preChange := s.collectDependentCodeLensCachePaths(idx, filePath)
	s.invalidateCodeLensCachePaths(preChange)

	info, statErr := os.Stat(filePath)
	switch {
	case statErr == nil && info.IsDir():
		return
	case statErr == nil:
		if err := idx.ReindexFile(filePath); err != nil {
			logger.Error("failed to reindex changed file", "path", filePath, "error", err)
		}
	case os.IsNotExist(statErr):
		if s.docMgr != nil {
			if content, ok := s.docMgr.Get(util.PathToURI(filePath)); ok {
				if err := idx.ReindexFileContent(filePath, content); err != nil {
					logger.Error("failed to reindex open document with missing backing file", "path", filePath, "error", err)
				}
				break
			}
		}
		if err := idx.RemoveFile(filePath); err != nil {
			logger.Error("failed to remove deleted file from index", "path", filePath, "error", err)
		}
	default:
		logger.Error("failed to stat changed file", "path", filePath, "error", statErr)
	}

	postChange := s.collectDependentCodeLensCachePaths(idx, filePath)
	s.invalidateCodeLensCachePaths(preChange)
	s.invalidateCodeLensCachePaths(postChange)
}

// indexerForFile resolves one indexer deterministically for filePath. When
// workspace roots overlap (a root nested inside another), the most specific
// matching root wins; Manager.GetIndexerForFile iterates a map and can return
// either indexer for the same path.
func (inv *invalidator) indexerForFile(filePath string) *indexer.Indexer {
	srv := inv.server
	if srv == nil {
		return nil
	}
	srv.mu.RLock()
	mgr := srv.indexerManager
	srv.mu.RUnlock()
	if mgr == nil {
		return nil
	}

	bestLen := -1
	var best *indexer.Indexer
	for _, root := range mgr.GetRoots() {
		if !fileWithinRoot(root, filePath) {
			continue
		}
		cleaned := filepath.Clean(root)
		if len(cleaned) <= bestLen {
			continue
		}
		idx := mgr.GetIndexerForRoot(root)
		if idx == nil {
			continue
		}
		best = idx
		bestLen = len(cleaned)
	}
	if best != nil {
		return best
	}
	return mgr.GetIndexerForFile(filePath)
}

func fileWithinRoot(root, filePath string) bool {
	if root == "" || filePath == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(filePath))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Schedule requests a reindex of filePath. Repeated requests coalesce: the
// queued run always processes the latest generation.
func (inv *invalidator) Schedule(filePath string, priority bool) {
	if filePath == "" || inv.server.reindexQueue == nil || !inv.server.originForPath(filePath).IsUserFacing() {
		return
	}
	inv.mu.Lock()
	inv.generation[filePath]++
	if priority {
		inv.priority[filePath] = struct{}{}
	}
	inv.mu.Unlock()

	inv.server.reindexQueue.Submit(filePath, func() {
		inv.run(filePath)
	})
}

// Prioritize marks paths requested on demand so a flushed batch can order them
// before background cascades.
func (inv *invalidator) Prioritize(paths ...string) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	// Priority is per-batch state: replacing the set bounds it to the latest
	// batch instead of accumulating paths that never schedule a reindex run.
	next := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if path != "" {
			next[path] = struct{}{}
		}
	}
	inv.priority = next
}

// Prioritized returns paths with priority paths first, preserving relative
// order inside each group.
func (inv *invalidator) Prioritized(paths []string) []string {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	out := append([]string(nil), paths...)
	sort.SliceStable(out, func(a, b int) bool {
		_, ap := inv.priority[out[a]]
		_, bp := inv.priority[out[b]]
		return ap && !bp
	})
	return out
}

type fileDependencyReader interface {
	FileDependencies(filePath string) ([]string, error)
}

// activePathsDependingOn returns active invalidation paths whose pre-change or
// current pending content references any of owners. Unrelated invalidations
// are excluded so requests do not block on them.
func (inv *invalidator) activePathsDependingOn(owners []string) []string {
	if len(owners) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(owners))
	for _, owner := range owners {
		owner = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(owner), "\\"))
		if owner != "" {
			wanted[owner] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	inv.mu.Lock()
	paths := make([]string, 0, len(inv.generation))
	oldDeps := make(map[string]map[string]struct{}, len(inv.activeDeps))
	for path := range inv.generation {
		paths = append(paths, path)
		if deps := inv.activeDeps[path]; len(deps) > 0 {
			copied := make(map[string]struct{}, len(deps))
			for dep := range deps {
				copied[dep] = struct{}{}
			}
			oldDeps[path] = copied
		}
	}
	inv.mu.Unlock()

	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if depsMatchOwners(oldDeps[path], wanted) || inv.pendingContentMatchesOwners(path, wanted) {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// activePathsDeclaringAny returns active invalidation paths whose indexed or
// pending declared names intersect wanted. It preserves barriers for an
// in-flight dependency edit even when the requested file is a consumer.
func (inv *invalidator) activePathsDeclaringAny(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(names))
	for _, name := range names {
		normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "\\"))
		if normalized != "" {
			wanted[normalized] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	inv.mu.Lock()
	paths := make([]string, 0, len(inv.generation))
	for path := range inv.generation {
		paths = append(paths, path)
	}
	inv.mu.Unlock()

	out := make([]string, 0, len(paths))
	for _, path := range paths {
		declared := inv.activeDeclaredNames(path)
		if len(declared) > 0 && depsMatchOwners(declared, wanted) {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

func (inv *invalidator) activeDeclaredNames(filePath string) map[string]struct{} {
	declared := make(map[string]struct{})
	add := func(names []string) {
		for _, name := range names {
			normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "\\"))
			if normalized != "" {
				declared[normalized] = struct{}{}
			}
		}
	}
	inv.mu.Lock()
	if saved := inv.activeDeclared[filePath]; len(saved) > 0 {
		for name := range saved {
			declared[name] = struct{}{}
		}
	}
	inv.mu.Unlock()
	if idx := inv.indexerForFile(filePath); idx != nil {
		if symbols, err := idx.FindSymbolsByFile(filePath); err == nil {
			for _, sym := range symbols {
				add([]string{sym.Name})
			}
		}
	}
	if content := inv.pendingContent(filePath); content != nil {
		if doc, err := analysis.Parse(context.Background(), content, filePath); err == nil {
			if doc.Tree != nil {
				defer doc.Tree.Close()
			}
			if symbols, err := analysis.ExtractSymbols(doc); err == nil {
				add(analysis.DeclaredDependencyNames(symbols))
				for _, sym := range symbols {
					add([]string{sym.Name})
				}
			}
		}
	}
	return declared
}

func (inv *invalidator) pendingContent(filePath string) []byte {
	if inv.server != nil && inv.server.docMgr != nil {
		if text, ok := inv.server.docMgr.Get(util.PathToURI(filePath)); ok {
			return []byte(text)
		}
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	return data
}

func depsMatchOwners(deps map[string]struct{}, wanted map[string]struct{}) bool {
	for dep := range deps {
		if _, ok := wanted[dep]; ok {
			return true
		}
	}
	return false
}

func (inv *invalidator) pendingContentMatchesOwners(filePath string, wanted map[string]struct{}) bool {
	content := inv.pendingContent(filePath)
	if content == nil {
		return false
	}
	doc, err := analysis.Parse(context.Background(), content, filePath)
	if err != nil {
		return false
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		return false
	}
	_, deps := analysis.ResolveLocalUsageTypesWithDeps(doc, symbols)
	depSet := make(map[string]struct{}, len(deps))
	for _, dep := range deps {
		normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(dep), "\\"))
		if normalized != "" {
			depSet[normalized] = struct{}{}
		}
	}
	return depsMatchOwners(depSet, wanted)
}

func (inv *invalidator) run(filePath string) {
	inv.mu.Lock()
	gen := inv.generation[filePath]
	if inv.lastRun[filePath] == gen {
		inv.mu.Unlock()
		return
	}
	inv.lastRun[filePath] = gen
	inv.mu.Unlock()
	defer inv.finish(filePath, gen)

	if !inv.enabled {
		inv.reconcile(filePath)
		return
	}

	reader := inv.readerFor(filePath)
	if reader == nil {
		return
	}
	if dr, ok := reader.(fileDependencyReader); ok {
		if deps, err := dr.FileDependencies(filePath); err == nil {
			depSet := make(map[string]struct{}, len(deps))
			for _, dep := range deps {
				normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(dep), "\\"))
				if normalized != "" {
					depSet[normalized] = struct{}{}
				}
			}
			inv.mu.Lock()
			inv.activeDeps[filePath] = depSet
			inv.mu.Unlock()
		}
	}

	// A read error aborts this invalidation run. Treating it as "no old/new
	// symbols" would miss dependents and leave a silently stale cascade.
	oldSymbols, err := reader.FindSymbolsByFile(filePath)
	if err != nil {
		logger.Error("invalidation aborted: failed to read old symbols", "path", filePath, "error", err)
		return
	}
	oldRelations, err := reader.FileRelationFingerprint(filePath)
	if err != nil {
		logger.Error("invalidation aborted: failed to read old relation fingerprint", "path", filePath, "error", err)
		return
	}
	// The relation fingerprint includes every declaration signature in the
	// file (functions, methods, properties), so it supplies the complete owner
	// set even when FindSymbolsByFile only carries class-like declarations.
	oldDeclOwners := declarationOwnersFromFingerprint(oldRelations)
	preDeclared := make(map[string]struct{})
	for _, sym := range oldSymbols {
		normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sym.Name), "\\"))
		if normalized != "" {
			preDeclared[normalized] = struct{}{}
		}
	}
	for _, name := range oldDeclOwners {
		normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "\\"))
		if normalized != "" {
			preDeclared[normalized] = struct{}{}
		}
	}
	inv.mu.Lock()
	inv.activeDeclared[filePath] = preDeclared
	inv.mu.Unlock()
	oldOwners := dedupeStrings(append(symbolOwnerClasses(oldSymbols), oldDeclOwners...))

	// Dependents are captured before the file's rows are replaced: a deleted
	// class can otherwise lose its reverse edges mid-cascade.
	beforeByOwner := make(map[string][]string)
	for _, owner := range oldOwners {
		deps, err := reader.FilesDependingOnAny([]string{owner})
		if err != nil {
			logger.Error("invalidation aborted: failed to read dependents before reindex", "path", filePath, "owner", owner, "error", err)
			return
		}
		beforeByOwner[strings.ToLower(owner)] = deps
	}

	inv.reconcile(filePath)

	newSymbols, err := reader.FindSymbolsByFile(filePath)
	if err != nil {
		logger.Error("invalidation aborted: failed to read new symbols", "path", filePath, "error", err)
		return
	}
	newRelations, err := reader.FileRelationFingerprint(filePath)
	if err != nil {
		logger.Error("invalidation aborted: failed to read new relation fingerprint", "path", filePath, "error", err)
		return
	}
	owners := changedOwnerClasses(oldSymbols, newSymbols)
	owners = append(owners, changedFingerprintOwners(oldRelations, newRelations)...)
	if oldRelations != newRelations {
		// Hierarchy, interface, trait use, or trait adaptation changes do not
		// necessarily change declaration rows, yet dependents must re-resolve.
		owners = append(owners, oldOwners...)
		owners = append(owners, declarationOwnersFromFingerprint(newRelations)...)
		owners = append(owners, symbolOwnerClasses(newSymbols)...)
	}
	owners = dedupeStrings(owners)
	if len(owners) == 0 {
		return
	}

	targets := make(map[string]struct{})
	for _, owner := range owners {
		for _, path := range beforeByOwner[strings.ToLower(owner)] {
			targets[path] = struct{}{}
		}
		after, err := reader.FilesDependingOnAny([]string{owner})
		if err != nil {
			logger.Error("invalidation aborted: failed to read dependents after reindex", "path", filePath, "owner", owner, "error", err)
			return
		}
		for _, path := range after {
			targets[path] = struct{}{}
		}
	}
	delete(targets, filePath)
	for target := range targets {
		inv.Schedule(target, false)
	}
}

// finish drops bookkeeping for a completed generation unless a newer one
// arrived while it ran.
func (inv *invalidator) finish(filePath string, gen uint64) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if inv.lastRun[filePath] == gen && inv.generation[filePath] == gen {
		delete(inv.generation, filePath)
		delete(inv.lastRun, filePath)
		delete(inv.priority, filePath)
		delete(inv.activeDeps, filePath)
		delete(inv.activeDeclared, filePath)
	}
}

type fingerprintDeclaration struct {
	kind      string
	name      string
	parent    string
	signature string
}

// fingerprintDeclarations parses the declaration rows of a relation
// fingerprint. The writer emits kind, name, and parent before any type text;
// PHP symbol names cannot contain '|', so the first fields split reliably even
// when a canonical union type later contains '|'.
func fingerprintDeclarations(fingerprint string) map[string]fingerprintDeclaration {
	decls := make(map[string]fingerprintDeclaration)
	for _, line := range strings.Split(fingerprint, "\n") {
		if !strings.HasPrefix(line, "decl|") {
			continue
		}
		parts := strings.SplitN(line, "|", 5)
		if len(parts) < 4 {
			continue
		}
		decl := fingerprintDeclaration{
			kind:      parts[1],
			name:      parts[2],
			parent:    parts[3],
			signature: line,
		}
		decls[decl.kind+"\x00"+decl.name] = decl
	}
	return decls
}

// declarationOwnersFromFingerprint returns the owners of every declaration in
// the fingerprint (functions own themselves; methods/properties belong to their
// parent type).
func declarationOwnersFromFingerprint(fingerprint string) []string {
	decls := fingerprintDeclarations(fingerprint)
	seen := make(map[string]struct{}, len(decls))
	owners := make([]string, 0, len(decls))
	for _, decl := range decls {
		owner := symbolOwner(store.SymbolInfo{Name: decl.name, Kind: decl.kind, ParentName: decl.parent})
		if owner == "" {
			continue
		}
		key := strings.ToLower(owner)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	return owners
}

// changedFingerprintOwners returns owners whose declaration rows were added,
// removed, or changed between two fingerprints.
func changedFingerprintOwners(oldFingerprint, newFingerprint string) []string {
	oldDecls := fingerprintDeclarations(oldFingerprint)
	newDecls := fingerprintDeclarations(newFingerprint)
	seen := make(map[string]struct{})
	owners := make([]string, 0)
	add := func(decl fingerprintDeclaration) {
		owner := symbolOwner(store.SymbolInfo{Name: decl.name, Kind: decl.kind, ParentName: decl.parent})
		if owner == "" {
			return
		}
		key := strings.ToLower(owner)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		owners = append(owners, owner)
	}
	for key, oldDecl := range oldDecls {
		newDecl, ok := newDecls[key]
		if !ok || newDecl.signature != oldDecl.signature {
			add(oldDecl)
		}
	}
	for key, newDecl := range newDecls {
		if _, ok := oldDecls[key]; !ok {
			add(newDecl)
		}
	}
	sort.Strings(owners)
	return owners
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

func symbolOwner(sym store.SymbolInfo) string {
	switch sym.Kind {
	case "method", "property":
		return sym.ParentName
	case "class", "interface", "trait", "enum", "function":
		return sym.Name
	}
	return ""
}

func symbolOwnerClasses(symbols []store.SymbolInfo) []string {
	seen := make(map[string]struct{}, len(symbols))
	out := make([]string, 0, len(symbols))
	for _, sym := range symbols {
		owner := symbolOwner(sym)
		if owner == "" {
			continue
		}
		key := strings.ToLower(owner)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, owner)
	}
	return out
}

// changedOwnerClasses returns the classes owning declarations that were added,
// removed, or changed in type shape.
func changedOwnerClasses(oldSyms, newSyms []store.SymbolInfo) []string {
	oldMap := make(map[string]store.Signature, len(oldSyms))
	newMap := make(map[string]store.Signature, len(newSyms))
	oldOwner := make(map[string]string, len(oldSyms))
	newOwner := make(map[string]string, len(newSyms))

	for _, sym := range oldSyms {
		key := sym.Name + "\x00" + sym.Kind
		oldMap[key] = store.SignatureFromSymbolInfo(sym)
		oldOwner[key] = symbolOwner(sym)
	}
	for _, sym := range newSyms {
		key := sym.Name + "\x00" + sym.Kind
		newMap[key] = store.SignatureFromSymbolInfo(sym)
		newOwner[key] = symbolOwner(sym)
	}

	seen := make(map[string]struct{})
	var out []string
	add := func(owner string) {
		if owner == "" {
			return
		}
		key := strings.ToLower(owner)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, owner)
	}

	for key, oldSig := range oldMap {
		newSig, ok := newMap[key]
		if !ok || newSig != oldSig {
			add(oldOwner[key])
		}
	}
	for key := range newMap {
		if _, ok := oldMap[key]; !ok {
			add(newOwner[key])
		}
	}
	return out
}
