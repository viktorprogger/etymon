package indexer

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"sort"
	"sync"

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// Pass 1 payload spill (Cycle 8).
//
// The bounded in-memory payload cache releases a full payload once
// `maxPayloads` newer payloads arrived. For an entry that stays in the larger
// metadata cache and whose Pass 1 outcome requires Pass 2 computation with
// usage symbols (needsPass2 && hasUsages), the evicted payload is appended to
// one temporary spill file so Pass 2 can reuse the Pass 1 content without
// re-reading and re-extracting the source file.
//
// Reuse must reproduce the pre-Cycle-8 evicted-entry fallback exactly, so the
// spill record carries the raw extraction symbols (before local resolution),
// the raw PHPDoc usage symbols (before FilePath assignment) and the full
// extraction namespace state (document NamespaceInfo plus per-range namespace
// contexts). On reuse Pass 2 parses a fresh document, seeds it with that
// namespace state and resolves the raw symbols with a nil namespace override,
// exactly as the old source-read/re-extract fallback did.
//
// The spill is a pure CPU optimization: every failure (create, write, read,
// truncation, corrupt or foreign record) leaves no reference behind or makes
// the read fail closed, and Pass 2 falls back to the existing source-read and
// re-extract path. Spill records never contain tree-sitter ASTs or trees, only
// serialized per-file extraction data.

const (
	// pass1SpillFilePrefix names the temporary spill file created with
	// os.CreateTemp so it honors TMPDIR and stays outside the repository.
	pass1SpillFilePrefix = "php-etymon-pass1-"
	// spillRecordMagic identifies one spill record header.
	spillRecordMagic = "P1SPILL1"
	// spillRecordHeaderSize is magic + payload length + payload checksum.
	spillRecordHeaderSize = len(spillRecordMagic) + 8 + 4
	// spillMaxTypeDepth bounds recursive Type decoding so a corrupt record can
	// never drive unbounded recursion; real PHP annotations are far shallower.
	spillMaxTypeDepth = 32
)

var (
	errSpillUnavailable = errors.New("pass1 payload spill record unavailable")
	errSpillCorrupt     = errors.New("pass1 payload spill record corrupt")
)

// spillRecordRef locates one record inside the spill file. It carries the
// generation of the spill file it was written to so a reference can never be
// resolved against a later spill file after cleanup.
type spillRecordRef struct {
	generation uint64
	offset     int64
	length     int
}

func (r spillRecordRef) valid() bool {
	return r.generation != 0 && r.offset >= 0 && r.length >= spillRecordHeaderSize
}

// spilledPass1Payload is the raw extraction payload data spilled for one
// evicted cache entry. symbols and phpdocSymbols are the pre-local-resolution
// and pre-FilePath extraction results, and namespaceState is the extraction
// namespace cache (document info + contexts) needed to mimic the old fallback.
type spilledPass1Payload struct {
	content        []byte
	symbols        []analysis.Symbol
	phpdocSymbols  []analysis.Symbol
	namespaceState *analysis.DocumentNamespaceStateSnapshot
}

// pass1SpillStore owns the single temporary spill file. It is created lazily on
// the first eligible eviction, closed and removed when initial Pass 2 reaches
// idle, and closed and removed (permanently) by Stop. Appends and reads are
// serialized so Pass 1 workers can spill concurrently while Pass 2 workers
// reuse earlier records.
type pass1SpillStore struct {
	mu         sync.Mutex
	file       *os.File
	path       string
	size       int64
	generation uint64
	disabled   bool
}

func newPass1SpillStore() *pass1SpillStore {
	return &pass1SpillStore{}
}

// append writes one complete record and returns its reference. Any failure
// (creation, short write) returns false so the caller falls back to the
// existing source-read path without failing the file index.
func (s *pass1SpillStore) append(filePath string, payload spilledPass1Payload) (spillRecordRef, bool) {
	record := encodeSpillRecord(encodeSpilledPass1Payload(filePath, payload))

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.disabled {
		return spillRecordRef{}, false
	}
	if s.file == nil {
		file, err := os.CreateTemp("", pass1SpillFilePrefix)
		if err != nil {
			logger.Debug("failed to create pass1 payload spill file", "error", err)
			return spillRecordRef{}, false
		}
		s.file = file
		s.path = file.Name()
		s.size = 0
		s.generation++
	}

	offset := s.size
	n, err := s.file.WriteAt(record, offset)
	if err == nil && n == len(record) {
		s.size = offset + int64(n)
		return spillRecordRef{generation: s.generation, offset: offset, length: len(record)}, true
	}

	// A torn append must not leave later records after a broken one: roll the
	// file back, and drop it entirely when even that fails.
	if terr := s.file.Truncate(offset); terr != nil {
		s.closeFileLocked()
	} else {
		s.size = offset
	}
	return spillRecordRef{}, false
}

// read returns the raw record bytes for ref. A closed, replaced or truncated
// spill file yields an error so the caller falls back to the source read.
func (s *pass1SpillStore) read(ref spillRecordRef) ([]byte, error) {
	if !ref.valid() {
		return nil, errSpillUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil || ref.generation != s.generation {
		return nil, errSpillUnavailable
	}
	if ref.offset > s.size || int64(ref.length) > s.size-ref.offset {
		return nil, errSpillUnavailable
	}
	buf := make([]byte, ref.length)
	if _, err := s.file.ReadAt(buf, ref.offset); err != nil {
		return nil, errSpillUnavailable
	}
	return buf, nil
}

// release closes and removes the current spill file, invalidating every
// outstanding record reference. A later spill lazily creates a fresh file.
func (s *pass1SpillStore) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeFileLocked()
}

// shutdown closes and removes the current spill file and refuses all later
// spills; Stop uses it so nothing can recreate the temp file afterwards.
func (s *pass1SpillStore) shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disabled = true
	s.closeFileLocked()
}

// closeFileLocked closes and removes the current spill file. Closing happens
// under the mutex so no read can observe a half-closed file, while the actual
// close/remove syscalls stay serialized with appends.
func (s *pass1SpillStore) closeFileLocked() {
	file, path := s.file, s.path
	s.file = nil
	s.path = ""
	s.size = 0
	// Invalidate outstanding references even though the next created file also
	// bumps the generation.
	s.generation++
	if file != nil {
		if err := file.Close(); err != nil {
			logger.Debug("failed to close pass1 payload spill file", "error", err)
		}
	}
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logger.Debug("failed to remove pass1 payload spill file", "error", err)
		}
	}
}

// encodeSpillRecord frames one payload body as magic + length + CRC32 +
// body so read/truncation/corruption is detected before any decoding.
func encodeSpillRecord(body []byte) []byte {
	record := make([]byte, spillRecordHeaderSize+len(body))
	copy(record, spillRecordMagic)
	binary.BigEndian.PutUint64(record[len(spillRecordMagic):], uint64(len(body)))
	binary.BigEndian.PutUint32(record[len(spillRecordMagic)+8:], crc32.ChecksumIEEE(body))
	copy(record[spillRecordHeaderSize:], body)
	return record
}

// decodeSpillRecord validates a raw record and returns its payload body.
func decodeSpillRecord(record []byte) ([]byte, error) {
	if len(record) < spillRecordHeaderSize {
		return nil, errSpillCorrupt
	}
	if string(record[:len(spillRecordMagic)]) != spillRecordMagic {
		return nil, errSpillCorrupt
	}
	length := binary.BigEndian.Uint64(record[len(spillRecordMagic):])
	checksum := binary.BigEndian.Uint32(record[len(spillRecordMagic)+8:])
	body := record[spillRecordHeaderSize:]
	if length != uint64(len(body)) {
		return nil, errSpillCorrupt
	}
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, errSpillCorrupt
	}
	return body, nil
}

// loadSpilledPass1Payload reads, validates and decodes the spilled payload
// referenced by entry. Every failure returns false and leaves the caller on the
// existing source-read/re-extract fallback path.
func (i *Indexer) loadSpilledPass1Payload(filePath string, entry pass1CacheEntry) (spilledPass1Payload, bool) {
	if i.pass1Cache == nil || i.pass1Cache.spill == nil {
		return spilledPass1Payload{}, false
	}
	record, err := i.pass1Cache.spill.read(entry.spill)
	if err != nil {
		return spilledPass1Payload{}, false
	}
	body, err := decodeSpillRecord(record)
	if err != nil {
		return spilledPass1Payload{}, false
	}
	decodedPath, payload, err := decodeSpilledPass1Payload(body)
	if err != nil || decodedPath != filePath || !validSpilledNamespaceState(payload.namespaceState) {
		return spilledPass1Payload{}, false
	}
	return payload, true
}

// validSpilledNamespaceState rejects a record whose extraction namespace state
// is missing or malformed so reuse can never run with partial namespace
// context; the caller then falls back to the source-read/re-extract path.
func validSpilledNamespaceState(state *analysis.DocumentNamespaceStateSnapshot) bool {
	if state == nil || state.Info == nil || len(state.Contexts) == 0 {
		return false
	}
	for i := range state.Contexts {
		context := &state.Contexts[i]
		if context.Info == nil || context.Start < 0 || context.End < context.Start {
			return false
		}
	}
	return true
}

// spillEncoder appends the payload fields in a compact binary form. Strings and
// byte slices are length-prefixed raw bytes (no UTF-8 rewriting), so the
// round-trip is byte exact for arbitrary PHP source content.
type spillEncoder struct {
	buf []byte
}

func (e *spillEncoder) bool(v bool) {
	if v {
		e.buf = append(e.buf, 1)
		return
	}
	e.buf = append(e.buf, 0)
}

func (e *spillEncoder) uvarint(v uint64) {
	e.buf = binary.AppendUvarint(e.buf, v)
}

func (e *spillEncoder) varint(v int64) {
	e.buf = binary.AppendVarint(e.buf, v)
}

func (e *spillEncoder) str(s string) {
	e.uvarint(uint64(len(s)))
	e.buf = append(e.buf, s...)
}

// byteSlice encodes nil as 0 and a non-nil slice as len+1 followed by bytes, so
// nil and empty slices round-trip distinctly.
func (e *spillEncoder) byteSlice(b []byte) {
	if b == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(b)) + 1)
	e.buf = append(e.buf, b...)
}

func (e *spillEncoder) namespaceInfoSnapshot(snapshot *analysis.NamespaceInfoSnapshot) {
	if snapshot == nil {
		e.bool(false)
		return
	}
	e.bool(true)
	e.str(snapshot.Namespace)
	e.stringMap(snapshot.Aliases)
	e.stringMap(snapshot.ClassAliases)
	e.stringMap(snapshot.FunctionAliases)
	e.stringMap(snapshot.ConstAliases)
	e.boolMap(snapshot.ExplicitFunctionAliases)
}

func (e *spillEncoder) namespaceState(state *analysis.DocumentNamespaceStateSnapshot) {
	if state == nil {
		e.bool(false)
		return
	}
	e.bool(true)
	e.namespaceInfoSnapshot(state.Info)
	if state.Contexts == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(state.Contexts)) + 1)
	for _, context := range state.Contexts {
		e.varint(int64(context.Start))
		e.varint(int64(context.End))
		e.namespaceInfoSnapshot(context.Info)
	}
}

func (e *spillEncoder) stringSlice(items []string) {
	if items == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(items)) + 1)
	for _, item := range items {
		e.str(item)
	}
}

func (e *spillEncoder) stringMap(m map[string]string) {
	if m == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(m)) + 1)
	for _, k := range sortedStringKeys(m) {
		e.str(k)
		e.str(m[k])
	}
}

func (e *spillEncoder) boolMap(m map[string]bool) {
	if m == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(m)) + 1)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e.str(k)
		e.bool(m[k])
	}
}

func (e *spillEncoder) typ(t analysis.Type) {
	if t.Union == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(t.Union)) + 1)
	for _, conjunct := range t.Union {
		if conjunct.Members == nil {
			e.uvarint(0)
			continue
		}
		e.uvarint(uint64(len(conjunct.Members)) + 1)
		for _, member := range conjunct.Members {
			e.str(member.Name)
			e.typeSlice(member.Args)
			e.bool(member.Builtin)
		}
	}
}

func (e *spillEncoder) typeSlice(items []analysis.Type) {
	if items == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(items)) + 1)
	for _, item := range items {
		e.typ(item)
	}
}

func (e *spillEncoder) templateParams(params analysis.TemplateParams) {
	if params == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(params)) + 1)
	for _, param := range params {
		e.str(param.Name)
		e.typ(param.Bound)
	}
}

func (e *spillEncoder) symbol(s analysis.Symbol) {
	e.str(s.Name)
	e.str(string(s.Kind))
	e.str(s.ParentName)
	e.stringSlice(s.Interfaces)
	e.uvarint(uint64(s.Range.StartByte))
	e.uvarint(uint64(s.Range.EndByte))
	e.varint(int64(s.Range.StartPoint.Row))
	e.varint(int64(s.Range.StartPoint.Column))
	e.varint(int64(s.Range.EndPoint.Row))
	e.varint(int64(s.Range.EndPoint.Column))
	e.str(s.FilePath)
	e.typ(s.ReturnType)
	e.typ(s.DeclaredType)
	e.stringSlice(s.FunctionCandidates)
	e.templateParams(s.TemplateParams)
	e.str(s.TemplateArgs)
	e.str(s.ParamTypes)
	e.str(s.MethodName)
	e.str(s.AliasName)
	e.str(s.Visibility)
	e.bool(s.Excluded)
}

func (e *spillEncoder) symbols(items []analysis.Symbol) {
	if items == nil {
		e.uvarint(0)
		return
	}
	e.uvarint(uint64(len(items)) + 1)
	for _, item := range items {
		e.symbol(item)
	}
}

func encodeSpilledPass1Payload(filePath string, payload spilledPass1Payload) []byte {
	enc := spillEncoder{}
	enc.str(filePath)
	enc.byteSlice(payload.content)
	enc.symbols(payload.symbols)
	enc.symbols(payload.phpdocSymbols)
	enc.namespaceState(payload.namespaceState)
	return enc.buf
}

// spillDecoder reads the payload fields with hard bounds checks against the
// record body, so corrupt or truncated input can never allocate out of bounds,
// recurse without limit or return a partially decoded payload.
type spillDecoder struct {
	buf []byte
	pos int
	err error
}

func (d *spillDecoder) remaining() int {
	return len(d.buf) - d.pos
}

func (d *spillDecoder) bool() bool {
	if d.err != nil {
		return false
	}
	if d.pos >= len(d.buf) {
		d.err = errSpillCorrupt
		return false
	}
	switch d.buf[d.pos] {
	case 0:
		d.pos++
		return false
	case 1:
		d.pos++
		return true
	default:
		d.err = errSpillCorrupt
		return false
	}
}

func (d *spillDecoder) uvarint() uint64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Uvarint(d.buf[d.pos:])
	if n <= 0 {
		d.err = errSpillCorrupt
		return 0
	}
	d.pos += n
	return v
}

func (d *spillDecoder) varint() int64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Varint(d.buf[d.pos:])
	if n <= 0 {
		d.err = errSpillCorrupt
		return 0
	}
	d.pos += n
	return v
}

func (d *spillDecoder) uint32() uint32 {
	v := d.uvarint()
	if d.err != nil {
		return 0
	}
	if v > uint64(^uint32(0)) {
		d.err = errSpillCorrupt
		return 0
	}
	return uint32(v)
}

func (d *spillDecoder) str() string {
	n := d.uvarint()
	if d.err != nil {
		return ""
	}
	if n > uint64(d.remaining()) {
		d.err = errSpillCorrupt
		return ""
	}
	s := string(d.buf[d.pos : d.pos+int(n)])
	d.pos += int(n)
	return s
}

// optCount decodes a nil-aware element count: 0 means nil, otherwise n+1 means
// n elements. The count is rejected when it exceeds the remaining bytes, which
// bounds every following allocation by the record size.
func (d *spillDecoder) optCount() (int, bool) {
	raw := d.uvarint()
	if d.err != nil {
		return 0, false
	}
	if raw == 0 {
		return 0, false
	}
	n := raw - 1
	if n > uint64(d.remaining()) {
		d.err = errSpillCorrupt
		return 0, false
	}
	return int(n), true
}

func (d *spillDecoder) byteSlice() []byte {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make([]byte, n)
	copy(out, d.buf[d.pos:d.pos+n])
	d.pos += n
	return out
}

func (d *spillDecoder) namespaceInfoSnapshot() *analysis.NamespaceInfoSnapshot {
	if !d.bool() {
		return nil
	}
	namespace := d.str()
	aliases := d.stringMap()
	classAliases := d.stringMap()
	functionAliases := d.stringMap()
	constAliases := d.stringMap()
	explicitFunctionAliases := d.boolMap()
	if d.err != nil {
		return nil
	}
	return &analysis.NamespaceInfoSnapshot{
		Namespace:               namespace,
		Aliases:                 aliases,
		ClassAliases:            classAliases,
		FunctionAliases:         functionAliases,
		ConstAliases:            constAliases,
		ExplicitFunctionAliases: explicitFunctionAliases,
	}
}

func (d *spillDecoder) namespaceState() *analysis.DocumentNamespaceStateSnapshot {
	if !d.bool() {
		return nil
	}
	state := &analysis.DocumentNamespaceStateSnapshot{}
	state.Info = d.namespaceInfoSnapshot()
	n, present := d.optCount()
	if d.err != nil {
		return nil
	}
	if !present {
		return state
	}
	state.Contexts = make([]analysis.NamespaceContextSnapshot, 0, n)
	for i := 0; i < n; i++ {
		start := d.varint()
		end := d.varint()
		info := d.namespaceInfoSnapshot()
		if d.err != nil {
			return nil
		}
		if start < 0 || end < start {
			d.err = errSpillCorrupt
			return nil
		}
		state.Contexts = append(state.Contexts, analysis.NamespaceContextSnapshot{
			Start: int(start),
			End:   int(end),
			Info:  info,
		})
	}
	return state
}

func (d *spillDecoder) stringSlice() []string {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, d.str())
		if d.err != nil {
			return nil
		}
	}
	return out
}

func (d *spillDecoder) stringMap() map[string]string {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make(map[string]string, n)
	for i := 0; i < n; i++ {
		key := d.str()
		value := d.str()
		if d.err != nil {
			return nil
		}
		out[key] = value
	}
	return out
}

func (d *spillDecoder) boolMap() map[string]bool {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		key := d.str()
		value := d.bool()
		if d.err != nil {
			return nil
		}
		out[key] = value
	}
	return out
}

func (d *spillDecoder) typ(depth int) analysis.Type {
	if depth > spillMaxTypeDepth {
		d.err = errSpillCorrupt
		return analysis.Type{}
	}
	n, present := d.optCount()
	if d.err != nil || !present {
		return analysis.Type{}
	}
	union := make([]analysis.Conjunct, 0, n)
	for i := 0; i < n; i++ {
		union = append(union, analysis.Conjunct{Members: d.namedTypes(depth + 1)})
		if d.err != nil {
			return analysis.Type{}
		}
	}
	return analysis.Type{Union: union}
}

func (d *spillDecoder) typeSlice(depth int) []analysis.Type {
	if depth > spillMaxTypeDepth {
		d.err = errSpillCorrupt
		return nil
	}
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make([]analysis.Type, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, d.typ(depth+1))
		if d.err != nil {
			return nil
		}
	}
	return out
}

func (d *spillDecoder) namedTypes(depth int) []analysis.NamedType {
	if depth > spillMaxTypeDepth {
		d.err = errSpillCorrupt
		return nil
	}
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make([]analysis.NamedType, 0, n)
	for i := 0; i < n; i++ {
		member := analysis.NamedType{Name: d.str()}
		member.Args = d.typeSlice(depth + 1)
		member.Builtin = d.bool()
		if d.err != nil {
			return nil
		}
		out = append(out, member)
	}
	return out
}

func (d *spillDecoder) templateParams() analysis.TemplateParams {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make(analysis.TemplateParams, 0, n)
	for i := 0; i < n; i++ {
		param := analysis.TemplateParam{Name: d.str()}
		param.Bound = d.typ(0)
		if d.err != nil {
			return nil
		}
		out = append(out, param)
	}
	return out
}

func (d *spillDecoder) symbol() analysis.Symbol {
	var s analysis.Symbol
	s.Name = d.str()
	s.Kind = analysis.SymbolKind(d.str())
	s.ParentName = d.str()
	s.Interfaces = d.stringSlice()
	s.Range.StartByte = d.uint32()
	s.Range.EndByte = d.uint32()
	s.Range.StartPoint.Row = int(d.varint())
	s.Range.StartPoint.Column = int(d.varint())
	s.Range.EndPoint.Row = int(d.varint())
	s.Range.EndPoint.Column = int(d.varint())
	s.FilePath = d.str()
	s.ReturnType = d.typ(0)
	s.DeclaredType = d.typ(0)
	s.FunctionCandidates = d.stringSlice()
	s.TemplateParams = d.templateParams()
	s.TemplateArgs = d.str()
	s.ParamTypes = d.str()
	s.MethodName = d.str()
	s.AliasName = d.str()
	s.Visibility = d.str()
	s.Excluded = d.bool()
	return s
}

func (d *spillDecoder) symbols() []analysis.Symbol {
	n, present := d.optCount()
	if d.err != nil || !present {
		return nil
	}
	out := make([]analysis.Symbol, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, d.symbol())
		if d.err != nil {
			return nil
		}
	}
	return out
}

func decodeSpilledPass1Payload(data []byte) (string, spilledPass1Payload, error) {
	d := spillDecoder{buf: data}
	filePath := d.str()
	var payload spilledPass1Payload
	payload.content = d.byteSlice()
	payload.symbols = d.symbols()
	payload.phpdocSymbols = d.symbols()
	payload.namespaceState = d.namespaceState()
	if d.err == nil && d.pos != len(d.buf) {
		d.err = errSpillCorrupt
	}
	if d.err != nil {
		return "", spilledPass1Payload{}, d.err
	}
	return filePath, payload, nil
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
