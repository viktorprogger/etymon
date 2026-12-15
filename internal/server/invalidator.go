package server

import (
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/viktorprogger/php-etymon/internal/store"
)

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
}

func newInvalidator(server *Server) *invalidator {
	return &invalidator{
		server:     server,
		enabled:    os.Getenv("PHP_LSP_INCREMENTAL_INVALIDATION") != "0",
		generation: make(map[string]uint64),
		lastRun:    make(map[string]uint64),
		priority:   make(map[string]struct{}),
	}
}

// Schedule requests a reindex of filePath. Repeated requests coalesce: the
// queued run always processes the latest generation.
func (inv *invalidator) Schedule(filePath string, priority bool) {
	if filePath == "" || inv.server.reindexQueue == nil || inv.server.isStubPath(filePath) {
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
	for _, path := range paths {
		if path != "" {
			inv.priority[path] = struct{}{}
		}
	}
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

	idx := inv.server.GetIndexerForFile(filePath)
	if idx == nil {
		return
	}
	if !inv.enabled {
		inv.server.reconcileChangedFile(idx, filePath)
		return
	}

	oldSymbols, _ := idx.FindSymbolsByFile(filePath)
	oldRelations, _ := idx.FileRelationFingerprint(filePath)
	// Dependents are captured before the file's rows are replaced: a deleted
	// class can otherwise lose its reverse edges mid-cascade.
	beforeByOwner := make(map[string][]string)
	for _, owner := range symbolOwnerClasses(oldSymbols) {
		deps, _ := idx.FilesDependingOnAny([]string{owner})
		beforeByOwner[strings.ToLower(owner)] = deps
	}

	inv.server.reconcileChangedFile(idx, filePath)

	newSymbols, _ := idx.FindSymbolsByFile(filePath)
	newRelations, _ := idx.FileRelationFingerprint(filePath)
	owners := changedOwnerClasses(oldSymbols, newSymbols)
	if oldRelations != newRelations {
		// Hierarchy, interface, trait use, or trait adaptation changes do not
		// necessarily change declaration rows, yet dependents must re-resolve.
		owners = append(owners, symbolOwnerClasses(oldSymbols)...)
		owners = append(owners, symbolOwnerClasses(newSymbols)...)
		owners = dedupeStrings(owners)
	}
	if len(owners) == 0 {
		return
	}

	targets := make(map[string]struct{})
	for _, owner := range owners {
		for _, path := range beforeByOwner[strings.ToLower(owner)] {
			targets[path] = struct{}{}
		}
		after, _ := idx.FilesDependingOnAny([]string{owner})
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
		delete(inv.lastRun, filePath)
		delete(inv.priority, filePath)
	}
}

func symbolSignature(sym store.SymbolInfo) string {
	return sym.Kind + "\x00" + sym.ReturnType + "\x00" + sym.DeclaredType + "\x00" + sym.ParentName +
		"\x00" + sym.TemplateParams + "\x00" + sym.TemplateArgs + "\x00" + sym.ParamTypes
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
	oldMap := make(map[string]string, len(oldSyms))
	newMap := make(map[string]string, len(newSyms))
	oldOwner := make(map[string]string, len(oldSyms))
	newOwner := make(map[string]string, len(newSyms))

	for _, sym := range oldSyms {
		key := sym.Name + "\x00" + sym.Kind
		oldMap[key] = symbolSignature(sym)
		oldOwner[key] = symbolOwner(sym)
	}
	for _, sym := range newSyms {
		key := sym.Name + "\x00" + sym.Kind
		newMap[key] = symbolSignature(sym)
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
