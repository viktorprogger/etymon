package analysis

// NamespaceInfoSnapshot is the serializable state of one Pass 1 NamespaceInfo,
// including the unexported explicit-function-alias set that the resolution
// helpers read. It exists only so the indexer can spill a cached Pass 1 payload
// to a temporary file and restore the exact NamespaceInfo in Pass 2 without
// re-running extraction. It holds no AST or tree state and is not part of the
// semantic resolution API.
type NamespaceInfoSnapshot struct {
	Namespace               string
	Aliases                 map[string]string
	ClassAliases            map[string]string
	FunctionAliases         map[string]string
	ConstAliases            map[string]string
	ExplicitFunctionAliases map[string]bool
}

// SnapshotNamespaceInfo copies info into a serializable snapshot. A nil info
// yields a nil snapshot so a cache entry whose namespace info was never
// computed round-trips as nil instead of an empty value.
func SnapshotNamespaceInfo(info *NamespaceInfo) *NamespaceInfoSnapshot {
	if info == nil {
		return nil
	}
	return &NamespaceInfoSnapshot{
		Namespace:               info.Namespace,
		Aliases:                 cloneStringMap(info.Aliases),
		ClassAliases:            cloneStringMap(info.ClassAliases),
		FunctionAliases:         cloneStringMap(info.FunctionAliases),
		ConstAliases:            cloneStringMap(info.ConstAliases),
		ExplicitFunctionAliases: cloneBoolMap(info.explicitFunctionAliases),
	}
}

// RestoreNamespaceInfo rebuilds a NamespaceInfo from a snapshot produced by
// SnapshotNamespaceInfo. A nil snapshot yields nil.
func RestoreNamespaceInfo(snapshot *NamespaceInfoSnapshot) *NamespaceInfo {
	if snapshot == nil {
		return nil
	}
	return &NamespaceInfo{
		Namespace:               snapshot.Namespace,
		Aliases:                 cloneStringMap(snapshot.Aliases),
		ClassAliases:            cloneStringMap(snapshot.ClassAliases),
		FunctionAliases:         cloneStringMap(snapshot.FunctionAliases),
		ConstAliases:            cloneStringMap(snapshot.ConstAliases),
		explicitFunctionAliases: cloneBoolMap(snapshot.ExplicitFunctionAliases),
	}
}

// NamespaceContextSnapshot is the serializable state of one cached
// phpDocNamespaceContext: its byte range plus the NamespaceInfo snapshot that
// applies to that range.
type NamespaceContextSnapshot struct {
	Start int
	End   int
	Info  *NamespaceInfoSnapshot
}

// DocumentNamespaceStateSnapshot is the full extraction namespace state a
// document seeds during symbol extraction: the document-level NamespaceInfo
// and the per-range namespace contexts (including each context's aliases and
// explicit-function-alias set). It exists so the indexer can spill these
// extraction-seeded results and seed a freshly parsed Pass 2 document with the
// exact same namespace state without re-running extraction. It holds no AST or
// tree state and is not part of the semantic resolution API.
type DocumentNamespaceStateSnapshot struct {
	Info     *NamespaceInfoSnapshot
	Contexts []NamespaceContextSnapshot
}

// SnapshotDocumentNamespaceState copies the namespace state already cached on
// doc (doc.nsInfo and doc.nsContextsCache) without triggering a lazy scan. A
// nil document yields a nil snapshot; nil cached fields stay nil so restore
// leaves them unseeded.
func SnapshotDocumentNamespaceState(doc *Document) *DocumentNamespaceStateSnapshot {
	if doc == nil {
		return nil
	}
	snapshot := &DocumentNamespaceStateSnapshot{
		Info: SnapshotNamespaceInfo(doc.nsInfo),
	}
	if doc.nsContextsCache != nil {
		snapshot.Contexts = make([]NamespaceContextSnapshot, len(doc.nsContextsCache))
		for i, context := range doc.nsContextsCache {
			snapshot.Contexts[i] = NamespaceContextSnapshot{
				Start: context.Start,
				End:   context.End,
				Info:  SnapshotNamespaceInfo(context.Info),
			}
		}
	}
	return snapshot
}

// RestoreDocumentNamespaceState seeds a freshly parsed document with the
// extraction namespace state captured by SnapshotDocumentNamespaceState. The
// document's lazy namespace caches are marked ready with the restored values so
// Pass 2 resolution reads the exact extraction state instead of rescanning the
// tree. A nil snapshot is a no-op.
func RestoreDocumentNamespaceState(doc *Document, snapshot *DocumentNamespaceStateSnapshot) {
	if doc == nil || snapshot == nil {
		return
	}
	if snapshot.Info != nil {
		info := RestoreNamespaceInfo(snapshot.Info)
		doc.nsOnce.Do(func() {
			doc.nsInfo = info
		})
	}
	if snapshot.Contexts != nil {
		contexts := make([]phpDocNamespaceContext, len(snapshot.Contexts))
		for i, context := range snapshot.Contexts {
			contexts[i] = phpDocNamespaceContext{
				Start: context.Start,
				End:   context.End,
				Info:  RestoreNamespaceInfo(context.Info),
			}
		}
		doc.nsContextsOnce.Do(func() {
			doc.nsContextsCache = contexts
		})
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
