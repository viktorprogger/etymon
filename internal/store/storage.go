package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	_ "github.com/mattn/go-sqlite3" // register sqlite3 driver

	"github.com/viktorprogger/php-etymon/internal/logger"
	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

const IndexFormatVersion = 37

//go:embed schema.sql
var schemaSQL string

type Storage struct {
	db *sql.DB
	// threadsMu serializes scoped PRAGMA threads bracketing around index
	// creation so a concurrent index builder cannot observe another call's
	// saved/restored value on the single SQLite connection.
	threadsMu sync.Mutex
}

// Origin is the provenance of an indexed file. It is persisted as TEXT in
// file_state.origin; DB values are converted at the storage boundary.
type Origin string

const (
	// OriginWorkspace marks a file from a writable workspace root.
	OriginWorkspace Origin = "workspace"
	// OriginStub marks a read-only dependency root (stdlib, extension, or
	// installed package). Stubs exist only so workspace code can resolve
	// against them; their own positions are never user-facing.
	OriginStub Origin = "stub"
)

// ParseOrigin normalizes a persisted origin value. The empty string is the
// historical default and means workspace.
func ParseOrigin(origin string) Origin {
	if origin == "" {
		return OriginWorkspace
	}
	return Origin(origin)
}

func (o Origin) String() string { return string(o) }

// IsStub reports whether the file is a read-only stub.
func (o Origin) IsStub() bool { return o == OriginStub }

// IsUserFacing reports whether positions from the file may be surfaced to the
// user. Stubs are indexed for resolution only, so they are not user-facing.
func (o Origin) IsUserFacing() bool { return !o.IsStub() }

// StubFilePredicate returns a SQL predicate that is true when filePathColumn
// belongs to a stub-origin file. It is the single source of the stub boundary
// in SQL; callers must not write the literal origin value themselves.
func StubFilePredicate(filePathColumn string) string {
	return filePathColumn + " IN (SELECT file_path FROM file_state WHERE " + OriginPredicate("origin", OriginStub) + ")"
}

// UserFacingFilePredicate returns a SQL predicate that is true when
// filePathColumn belongs to a user-facing (non-stub) file. Files without a
// file_state row are treated as user-facing.
func UserFacingFilePredicate(filePathColumn string) string {
	return filePathColumn + " NOT IN (SELECT file_path FROM file_state WHERE " + OriginPredicate("origin", OriginStub) + ")"
}

// OriginPredicate returns a SQL predicate comparing an origin column with o.
// column must be an internal column name, never user input.
func OriginPredicate(column string, o Origin) string {
	return column + " = '" + o.String() + "'"
}

// FileStateInfo is the typed in-memory form of a file_state row.
type FileStateInfo struct {
	FilePath   string
	MtimeNs    int64
	Size       int64
	Origin     Origin
	OriginRoot string
}

type FileSymbols struct {
	FilePath string
	MtimeNs  int64
	Size     int64
	Symbols  []analysis.Symbol
	// Deps are the names whose declarations can influence Pass 2 for this file.
	Deps []string
	// Origin is the persisted TEXT origin (see Origin/ParseOrigin); OriginRoot
	// is the stub root. It stays a string at this boundary because the indexer
	// assigns its own origin strings to it.
	Origin     string
	OriginRoot string
}

type FileUsages struct {
	FilePath string
	Symbols  []analysis.Symbol
}

type FileCheckInfo struct {
	FilePath string
	MtimeNs  int64
	Size     int64
	// Origin is the persisted TEXT origin (see Origin/ParseOrigin).
	Origin     string
	OriginRoot string
}

// DB returns the underlying database connection
func (s *Storage) DB() *sql.DB {
	return s.db
}

type SymbolInfo struct {
	ID             int
	Name           string
	Kind           string
	FilePath       string
	Line           int
	Col            int
	EndLine        int
	EndCol         int
	ParentName     string
	ReturnType     string
	DeclaredType   string
	TemplateParams string
	TemplateArgs   string
	ParamTypes     string
}

type InheritanceInfo struct {
	ChildName  string
	ParentName string
}

type ImplementationInfo struct {
	ClassName     string
	InterfaceName string
}

type UsageInfo struct {
	SymbolName string
	FilePath   string
	Line       int
	Col        int
	EndLine    int
	EndCol     int
}

// symbolColumnList is the single source of truth for symbol column order. Every
// SELECT and scan uses it through symbolColumns and scanSymbol so a schema change
// cannot drift across queries.
const symbolColumnList = "id, name, kind, file_path, line, col, end_line, end_col, parent_name, return_type, declared_type, template_params, template_args, param_types"

func symbolColumns(prefix string) string {
	if prefix == "" {
		return symbolColumnList
	}
	parts := strings.Split(symbolColumnList, ", ")
	for i := range parts {
		parts[i] = prefix + parts[i]
	}
	return strings.Join(parts, ", ")
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSymbol(sc rowScanner) (SymbolInfo, error) {
	var info SymbolInfo
	err := sc.Scan(
		&info.ID, &info.Name, &info.Kind, &info.FilePath,
		&info.Line, &info.Col, &info.EndLine, &info.EndCol, &info.ParentName,
		&info.ReturnType, &info.DeclaredType, &info.TemplateParams, &info.TemplateArgs, &info.ParamTypes,
	)
	return info, err
}

func NewStorage(dbPath string) (*Storage, error) {
	// Ensure parent directory exists
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create database directory: %w", err)
	}

	_, statErr := os.Stat(dbPath)
	fileExisted := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("failed to stat database file: %w", statErr)
	}

	db, err := sql.Open("sqlite3", dbPath+"?cache=shared&mode=rwc")
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	// Ensure PRAGMA settings apply consistently: mattn/go-sqlite3 uses per-connection PRAGMA,
	// so multiple pooled connections can lead to missing busy_timeout / journal settings.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	storage := &Storage{db: db}

	// The on-disk format version is checked before any schema DDL runs: initSchema
	// executes CREATE INDEX statements against existing tables, so an old database
	// must be recreated first instead of being upgraded in place.
	version, err := storage.getUserVersion()
	if err != nil {
		return nil, fmt.Errorf("failed to read database user_version: %w", err)
	}
	if version != IndexFormatVersion && (fileExisted || version != 0) {
		if err := storage.recreateDatabase(dbPath); err != nil {
			return nil, err
		}
	}

	if err := storage.initSchema(); err != nil {
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}
	if version != IndexFormatVersion {
		if err := storage.setUserVersion(IndexFormatVersion); err != nil {
			return nil, fmt.Errorf("failed to set database user_version: %w", err)
		}
	}

	return storage, nil
}

// recreateDatabase closes the current handle, removes the on-disk database
// (including WAL/SHM files), and opens a fresh empty one.
func (s *Storage) recreateDatabase(dbPath string) error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("failed to close database: %w", err)
	}
	if err := removeSQLiteFiles(dbPath); err != nil {
		return fmt.Errorf("failed to remove database: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return fmt.Errorf("failed to recreate db directory: %w", err)
	}

	db, err := sql.Open("sqlite3", dbPath+"?cache=shared&mode=rwc")
	if err != nil {
		return fmt.Errorf("failed to open database after recreation: %w", err)
	}
	// Keep single connection for consistent PRAGMA behavior
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		return fmt.Errorf("failed to ping database after recreation: %w", err)
	}

	s.db = db
	return nil
}

func (s *Storage) BatchCheckFilesUpToDate(files []FileCheckInfo) (map[string]bool, error) {
	result := make(map[string]bool, len(files))
	if len(files) == 0 {
		return result, nil
	}

	// Pre-fill all as not up-to-date; we'll flip to true where we can match DB state.
	for _, f := range files {
		result[f.FilePath] = false
	}

	const sqliteMaxVariables = 999
	// Each file consumes 1 variable in the IN clause.
	maxPathsPerQuery := sqliteMaxVariables
	if maxPathsPerQuery < 1 {
		maxPathsPerQuery = 1
	}

	stored := make(map[string]FileStateInfo, len(files))

	for start := 0; start < len(files); start += maxPathsPerQuery {
		end := start + maxPathsPerQuery
		if end > len(files) {
			end = len(files)
		}

		chunk := files[start:end]
		placeholders := strings.Repeat("?,", len(chunk)-1) + "?"
		query := "SELECT file_path, mtime_ns, size, origin, origin_root FROM file_state WHERE file_path IN (" + placeholders + ")" //nolint:gosec // SQL uses internal constants, not user input

		args := make([]any, 0, len(chunk))
		for _, f := range chunk {
			args = append(args, f.FilePath)
		}

		rows, err := s.db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var filePath string
			var origin string
			var st FileStateInfo
			if err := rows.Scan(&filePath, &st.MtimeNs, &st.Size, &origin, &st.OriginRoot); err != nil {
				_ = rows.Close()
				return nil, err
			}
			st.FilePath = filePath
			st.Origin = ParseOrigin(origin)
			stored[filePath] = st
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}

	for _, f := range files {
		st, ok := stored[f.FilePath]
		if !ok {
			continue
		}
		if st.MtimeNs == f.MtimeNs && st.Size == f.Size &&
			st.Origin == ParseOrigin(f.Origin) && st.OriginRoot == f.OriginRoot {
			result[f.FilePath] = true
		}
	}

	return result, nil
}

func (s *Storage) getUserVersion() (int, error) {
	row := s.db.QueryRow("PRAGMA user_version")
	var v int
	if err := row.Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func (s *Storage) setUserVersion(v int) error {
	_, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", v))
	return err
}

func removeSQLiteFiles(dbPath string) error {
	if dbPath == ":memory:" {
		return fmt.Errorf("cannot remove in-memory database")
	}

	paths := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *Storage) DropIndexes() error {
	indexes := []string{
		"idx_symbols_name", "idx_symbols_kind", "idx_symbols_file",
		"idx_parent", "idx_child", "idx_implementations_interface", "idx_implementations_class",
		"idx_usages_symbol", "idx_usages_file", "idx_usages_position", "idx_file_state_path",
		"idx_file_state_origin", "idx_file_deps_fqcn", "idx_trait_uses_trait", "idx_trait_aliases_method",
		"idx_symbols_kind_parent_lower", "idx_symbols_kind_name_lower", "idx_usages_symbol_lower",
		"idx_inheritance_child_lower", "idx_inheritance_parent_lower",
		"idx_implementations_class_lower", "idx_implementations_interface_lower",
		"idx_trait_uses_class_lower", "idx_trait_uses_trait_lower",
		"idx_trait_aliases_class_lower", "idx_file_deps_fqcn_lower",
		"idx_symbols_name_lower", "idx_symbols_property_lookup",
	}
	for _, idx := range indexes {
		if _, err := s.db.Exec("DROP INDEX IF EXISTS " + idx); err != nil {
			return fmt.Errorf("failed to drop index %s: %w", idx, err)
		}
	}
	// Force WAL checkpoint after dropping indexes to prevent WAL growth
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		logger.Warn("failed to checkpoint WAL after dropping indexes", "error", err)
	}
	return nil
}

// Signature is one declaration's identity and type shape, used to classify
// what changed when a file is reindexed.
type Signature struct {
	Name           string
	Kind           string
	ReturnType     string
	DeclaredType   string
	TemplateParams string
	TemplateArgs   string
	ParamTypes     string
}

// newSignature is the single field-level constructor for a declaration
// signature. Every builder of Signature goes through it so a new type-bearing
// field is added in exactly one place.
func newSignature(name, kind, returnType, declaredType, templateParams, templateArgs, paramTypes string) Signature {
	return Signature{
		Name:           name,
		Kind:           kind,
		ReturnType:     returnType,
		DeclaredType:   declaredType,
		TemplateParams: templateParams,
		TemplateArgs:   templateArgs,
		ParamTypes:     paramTypes,
	}
}

// SignatureFromSymbolInfo builds the declaration signature of a stored symbol.
// It is the identity used to decide whether a reindexed file's owner classes
// changed, so a type-bearing column only needs to be added here and in
// newSignature.
func SignatureFromSymbolInfo(sym SymbolInfo) Signature {
	return newSignature(sym.Name, sym.Kind, sym.ReturnType, sym.DeclaredType, sym.TemplateParams, sym.TemplateArgs, sym.ParamTypes)
}

// ReindexFiles replaces the stored state of the given files.
func (s *Storage) ReindexFiles(files []FileSymbols) error {
	return s.reindexFiles(files)
}

// reindexFiles replaces the stored state of files in one transaction. Old rows
// are deleted only for paths that already have a file_state row: the
// transactional invariant is that no other rows exist for a path without
// file_state.
func (s *Storage) reindexFiles(files []FileSymbols) error {
	if len(files) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback on commit is a no-op; error ignored intentionally

	totalSymbols := 0
	for i := range files {
		totalSymbols += len(files[i].Symbols)
	}
	allSymbols := make([]analysis.Symbol, 0, totalSymbols)
	existed := make(map[string]bool, len(files))
	if len(files) > 0 {
		filePaths := make([]string, len(files))
		for i, f := range files {
			filePaths[i] = f.FilePath
			allSymbols = append(allSymbols, f.Symbols...)
		}

		args := make([]any, len(filePaths))
		for i, path := range filePaths {
			args[i] = path
		}
		placeholders := strings.Repeat("?,", len(filePaths)-1) + "?"

		// Determine which input paths already have stored state. Everything
		// below that touches old rows is restricted to those paths.
		stateRows, err := tx.Query(
			"SELECT file_path FROM file_state WHERE file_path IN ("+placeholders+")", //nolint:gosec // SQL uses internal constants, not user input
			args...)
		if err != nil {
			return fmt.Errorf("failed to query old file state: %w", err)
		}
		for stateRows.Next() {
			var path string
			if err := stateRows.Scan(&path); err != nil {
				stateRows.Close()
				return fmt.Errorf("failed to scan old file state: %w", err)
			}
			existed[path] = true
		}
		stateRows.Close()
		if err := stateRows.Err(); err != nil {
			return fmt.Errorf("error iterating old file state: %w", err)
		}

		existingPaths := make([]string, 0, len(existed))
		seenPaths := make(map[string]struct{}, len(existed))
		for _, path := range filePaths {
			if !existed[path] {
				continue
			}
			if _, ok := seenPaths[path]; ok {
				continue
			}
			seenPaths[path] = struct{}{}
			existingPaths = append(existingPaths, path)
		}
		existingArgs := make([]any, len(existingPaths))
		for i, path := range existingPaths {
			existingArgs[i] = path
		}
		existingPlaceholders := ""
		if len(existingPaths) > 0 {
			existingPlaceholders = strings.Repeat("?,", len(existingPaths)-1) + "?"
		}

		if len(existingPaths) > 0 {
			// Query class/interface names before deleting symbols, so we can clean
			// inheritance and implementations tables (which have no file_path column).
			classRows, err := tx.Query(
				"SELECT name FROM symbols WHERE file_path IN ("+existingPlaceholders+") AND kind IN ('class', 'interface', 'trait', 'enum')", //nolint:gosec // SQL uses internal constants, not user input
				existingArgs...)
			if err != nil {
				return fmt.Errorf("failed to query class names for reindex: %w", err)
			}
			var classNames []any
			for classRows.Next() {
				var name string
				if err := classRows.Scan(&name); err != nil {
					classRows.Close()
					return fmt.Errorf("failed to scan class name: %w", err)
				}
				classNames = append(classNames, name)
			}
			classRows.Close()
			if err := classRows.Err(); err != nil {
				return fmt.Errorf("error iterating class names: %w", err)
			}

			if len(classNames) > 0 {
				if _, err := tx.Exec(
					"DELETE FROM inheritance WHERE child_name IN ("+strings.Repeat("?,", len(classNames)-1)+"?)", //nolint:gosec // SQL uses internal constants, not user input
					classNames...); err != nil {
					return fmt.Errorf("failed to delete from inheritance: %w", err)
				}
				if _, err := tx.Exec(
					"DELETE FROM implementations WHERE class_name IN ("+strings.Repeat("?,", len(classNames)-1)+"?)", //nolint:gosec // SQL uses internal constants, not user input
					classNames...); err != nil {
					return fmt.Errorf("failed to delete from implementations: %w", err)
				}
				if _, err := tx.Exec(
					"DELETE FROM trait_uses WHERE class_name IN ("+strings.Repeat("?,", len(classNames)-1)+"?)", //nolint:gosec // SQL uses internal constants, not user input
					classNames...); err != nil {
					return fmt.Errorf("failed to delete from trait_uses: %w", err)
				}
				if _, err := tx.Exec(
					"DELETE FROM trait_aliases WHERE class_name IN ("+strings.Repeat("?,", len(classNames)-1)+"?)", //nolint:gosec // SQL uses internal constants, not user input
					classNames...); err != nil {
					return fmt.Errorf("failed to delete from trait_aliases: %w", err)
				}
			}

			if _, err := tx.Exec("DELETE FROM symbols WHERE file_path IN ("+existingPlaceholders+")", existingArgs...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
				return err
			}
			if _, err := tx.Exec("DELETE FROM usages WHERE file_path IN ("+existingPlaceholders+")", existingArgs...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
				return err
			}
			if _, err := tx.Exec("DELETE FROM file_deps WHERE file_path IN ("+existingPlaceholders+")", existingArgs...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
				return err
			}
		}
	}

	if err := indexSymbolsTx(tx, allSymbols); err != nil {
		return err
	}

	if len(files) > 0 {
		valueArgs := make([]any, 0, len(files)*5)
		depArgs := make([]any, 0, len(files)*2)
		seenDeps := make(map[string]bool)
		for _, f := range files {
			valueArgs = append(valueArgs, f.FilePath, f.MtimeNs, f.Size, ParseOrigin(f.Origin).String(), f.OriginRoot)
			for _, dep := range f.Deps {
				dep = normalizeFileDependency(dep)
				if dep == "" {
					continue
				}
				key := f.FilePath + "\x00" + dep
				if seenDeps[key] {
					continue
				}
				seenDeps[key] = true
				depArgs = append(depArgs, f.FilePath, dep)
			}
		}

		if err := execBatchedInsert(tx, `INSERT OR REPLACE INTO file_state (file_path, mtime_ns, size, origin, origin_root) VALUES `, 5, valueArgs); err != nil {
			return err
		}
		if len(depArgs) > 0 {
			if err := execBatchedInsert(tx, `INSERT OR REPLACE INTO file_deps (file_path, dep_fqcn) VALUES `, 2, depArgs); err != nil {
				return err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func (s *Storage) CreateIndexes() error {
	indexes := []string{
		"CREATE INDEX IF NOT EXISTS idx_symbols_name ON symbols(name)",
		"CREATE INDEX IF NOT EXISTS idx_symbols_kind ON symbols(kind)",
		"CREATE INDEX IF NOT EXISTS idx_symbols_file ON symbols(file_path)",
		"CREATE INDEX IF NOT EXISTS idx_parent ON inheritance(parent_name)",
		"CREATE INDEX IF NOT EXISTS idx_child ON inheritance(child_name)",
		"CREATE INDEX IF NOT EXISTS idx_implementations_interface ON implementations(interface_name)",
		"CREATE INDEX IF NOT EXISTS idx_implementations_class ON implementations(class_name)",
		"CREATE INDEX IF NOT EXISTS idx_usages_symbol ON usages(symbol_name)",
		"CREATE INDEX IF NOT EXISTS idx_usages_file ON usages(file_path)",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_usages_position ON usages(file_path, line, col, end_line, end_col, symbol_name)",
		"CREATE INDEX IF NOT EXISTS idx_file_state_path ON file_state(file_path)",
		"CREATE INDEX IF NOT EXISTS idx_file_state_origin ON file_state(origin, origin_root)",
		"CREATE INDEX IF NOT EXISTS idx_file_deps_fqcn ON file_deps(dep_fqcn)",
		"CREATE INDEX IF NOT EXISTS idx_trait_uses_trait ON trait_uses(trait_name)",
		"CREATE INDEX IF NOT EXISTS idx_trait_aliases_method ON trait_aliases(class_name, alias_name)",
		"CREATE INDEX IF NOT EXISTS idx_symbols_kind_parent_lower ON symbols(kind, lower(parent_name))",
		"CREATE INDEX IF NOT EXISTS idx_symbols_kind_name_lower ON symbols(kind, lower(name))",
		"CREATE INDEX IF NOT EXISTS idx_symbols_name_lower ON symbols(lower(name))",
		"CREATE INDEX IF NOT EXISTS idx_symbols_property_lookup ON symbols(lower(substr(name, 1, instr(name, '::') - 1)), substr(name, instr(name, '::') + 2))",
		"CREATE INDEX IF NOT EXISTS idx_usages_symbol_lower ON usages(lower(symbol_name))",
		"CREATE INDEX IF NOT EXISTS idx_inheritance_child_lower ON inheritance(lower(child_name))",
		"CREATE INDEX IF NOT EXISTS idx_inheritance_parent_lower ON inheritance(lower(parent_name))",
		"CREATE INDEX IF NOT EXISTS idx_implementations_class_lower ON implementations(lower(class_name))",
		"CREATE INDEX IF NOT EXISTS idx_implementations_interface_lower ON implementations(lower(interface_name))",
		"CREATE INDEX IF NOT EXISTS idx_trait_uses_class_lower ON trait_uses(lower(class_name))",
		"CREATE INDEX IF NOT EXISTS idx_trait_uses_trait_lower ON trait_uses(lower(trait_name))",
		"CREATE INDEX IF NOT EXISTS idx_trait_aliases_class_lower ON trait_aliases(lower(class_name))",
		"CREATE INDEX IF NOT EXISTS idx_file_deps_fqcn_lower ON file_deps(lower(dep_fqcn))",
	}
	if err := s.withIndexBuildThreads(func() error {
		for _, stmt := range indexes {
			if _, err := s.db.Exec(stmt); err != nil {
				return fmt.Errorf("failed to create index: %w", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Force WAL checkpoint after creating indexes to prevent WAL growth
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		logger.Warn("failed to checkpoint WAL after creating indexes", "error", err)
	}
	return nil
}

// sqliteMaxWorkerThreads is the MAX_WORKER_THREADS the bundled go-sqlite3
// SQLite build is compiled with; larger PRAGMA threads values have no effect.
const sqliteMaxWorkerThreads = 8

// desiredIndexBuildThreads is the worker thread count used for scoped index
// building: GOMAXPROCS capped at the bundled SQLite maximum. A value below 2
// leaves index creation single-threaded, so the pragma is not touched.
func desiredIndexBuildThreads() int {
	threads := runtime.GOMAXPROCS(0)
	if threads > sqliteMaxWorkerThreads {
		return sqliteMaxWorkerThreads
	}
	return threads
}

// withIndexBuildThreads brackets fn with a scoped per-connection
// `PRAGMA threads = <desired>` setting and restores the previous value
// afterwards on both success and error. The pragma value is derived internally
// (never from user input). Pragma read, set, and restore failures are
// warning-only: index creation always proceeds and fn's result is never
// replaced by a pragma failure. The scope lives on the storage's single SQLite
// connection, so invocations are serialized to keep save/restore isolated.
func (s *Storage) withIndexBuildThreads(fn func() error) error {
	desired := desiredIndexBuildThreads()
	if desired < 2 {
		return fn()
	}

	s.threadsMu.Lock()
	defer s.threadsMu.Unlock()

	var previous int
	if err := s.db.QueryRow("PRAGMA threads").Scan(&previous); err != nil {
		logger.Warn("failed to read PRAGMA threads for index build", "error", err)
		return fn()
	}
	if previous == desired {
		return fn()
	}
	if _, err := s.db.Exec(fmt.Sprintf("PRAGMA threads = %d", desired)); err != nil {
		logger.Warn("failed to set PRAGMA threads for index build", "error", err, "threads", desired)
		return fn()
	}

	result := fn()

	if _, err := s.db.Exec(fmt.Sprintf("PRAGMA threads = %d", previous)); err != nil {
		logger.Warn("failed to restore PRAGMA threads after index build", "error", err, "threads", previous)
	}
	return result
}

// CreateUsageFileIndex creates the usage-file lookup index required during the
// initial bulk Pass 2. It creates only that index and is idempotent. Any storage
// error is returned.
func (s *Storage) CreateUsageFileIndex() error {
	return s.withIndexBuildThreads(func() error {
		if _, err := s.db.Exec("CREATE INDEX IF NOT EXISTS idx_usages_file ON usages(file_path)"); err != nil {
			return fmt.Errorf("failed to create idx_usages_file: %w", err)
		}
		return nil
	})
}

func (s *Storage) initSchema() error {
	// Configure SQLite for better concurrency and performance
	pragmas := []string{
		"PRAGMA busy_timeout = 300000", // 5 minutes
		"PRAGMA synchronous = NORMAL",
	}
	for _, pragma := range pragmas {
		if _, err := s.db.Exec(pragma); err != nil {
			return fmt.Errorf("failed to execute pragma %q: %w", pragma, err)
		}
	}

	// Try to set WAL mode, with fallback if database is locked
	if _, err := s.db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		logger.Warn("failed to set WAL mode, trying checkpoint", "error", err)
		// Try to checkpoint and reset WAL
		if _, err2 := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err2 != nil {
			logger.Warn("failed to checkpoint WAL", "error", err2)
		}
		// Try WAL mode again
		if _, err3 := s.db.Exec("PRAGMA journal_mode = WAL"); err3 != nil {
			logger.Warn("failed to set WAL mode after checkpoint, continuing without WAL", "error", err3)
		}
	}

	statements := strings.Split(schemaSQL, ";")
	for _, stmt := range statements {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to execute schema statement: %w", err)
		}
	}

	return nil
}

const sqliteInsertBatchSize = 1000

func valuesPlaceholders(rows, cols int) string {
	if rows <= 0 || cols <= 0 {
		return ""
	}

	var b strings.Builder
	for r := 0; r < rows; r++ {
		if r > 0 {
			b.WriteString(",")
		}
		b.WriteString("(")
		for c := 0; c < cols; c++ {
			if c > 0 {
				b.WriteString(",")
			}
			b.WriteString("?")
		}
		b.WriteString(")")
	}
	return b.String()
}

func execBatchedInsert(tx *sql.Tx, prefix string, cols int, args []any) error {
	if len(args) == 0 {
		return nil
	}
	if len(args)%cols != 0 {
		return fmt.Errorf("invalid batched insert args length: %d (cols=%d)", len(args), cols)
	}

	const sqliteMaxVariables = 999
	maxRows := sqliteMaxVariables / cols
	if maxRows <= 0 {
		return fmt.Errorf("invalid batched insert cols: %d", cols)
	}

	rows := len(args) / cols
	for startRow := 0; startRow < rows; {
		chunkRows := rows - startRow
		if chunkRows > maxRows {
			chunkRows = maxRows
		}

		start := startRow * cols
		end := (startRow + chunkRows) * cols
		query := prefix + valuesPlaceholders(chunkRows, cols)
		if _, err := tx.Exec(query, args[start:end]...); err != nil {
			return err
		}
		startRow += chunkRows
	}

	return nil
}

func indexSymbolsTx(tx *sql.Tx, symbols []analysis.Symbol) error {
	const (
		symbolCols      = 13
		usageCols       = 6
		inheritanceCols = 2
		implCols        = 2
		traitUseCols    = 2
		traitAliasCols  = 6
		fileDepCols     = 2
	)

	symbolInsertPrefix := "INSERT OR REPLACE INTO symbols (name, kind, file_path, line, col, end_line, end_col, parent_name, return_type, declared_type, template_params, template_args, param_types) VALUES "
	usageInsertPrefix := "INSERT OR REPLACE INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES "
	inheritanceInsertPrefix := "INSERT OR REPLACE INTO inheritance (child_name, parent_name) VALUES "
	implementationInsertPrefix := "INSERT OR REPLACE INTO implementations (class_name, interface_name) VALUES "
	traitUseInsertPrefix := "INSERT OR REPLACE INTO trait_uses (class_name, trait_name) VALUES "
	traitAliasInsertPrefix := "INSERT OR REPLACE INTO trait_aliases (class_name, trait_name, method_name, alias_name, visibility, excluded) VALUES "
	fileDepInsertPrefix := "INSERT OR REPLACE INTO file_deps (file_path, dep_fqcn) VALUES "

	var symbolArgs []any
	var usageArgs []any
	var inheritanceArgs []any
	var implementationArgs []any
	var traitUseArgs []any
	var traitAliasArgs []any
	var fileDepArgs []any

	// Use a map for usage deduplication
	usageKeySet := make(map[string]bool)
	fileDepKeySet := make(map[string]bool)

	addFileDep := func(filePath, dep string) {
		dep = normalizeFileDependency(dep)
		if filePath == "" || dep == "" {
			return
		}
		key := strings.ToLower(filePath) + "\x00" + strings.ToLower(dep)
		if fileDepKeySet[key] {
			return
		}
		fileDepKeySet[key] = true
		fileDepArgs = append(fileDepArgs, filePath, dep)
	}

	flush := func() error {
		if err := execBatchedInsert(tx, symbolInsertPrefix, symbolCols, symbolArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, usageInsertPrefix, usageCols, usageArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, inheritanceInsertPrefix, inheritanceCols, inheritanceArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, implementationInsertPrefix, implCols, implementationArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, traitUseInsertPrefix, traitUseCols, traitUseArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, traitAliasInsertPrefix, traitAliasCols, traitAliasArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, fileDepInsertPrefix, fileDepCols, fileDepArgs); err != nil {
			return err
		}

		symbolArgs = symbolArgs[:0]
		usageArgs = usageArgs[:0]
		inheritanceArgs = inheritanceArgs[:0]
		implementationArgs = implementationArgs[:0]
		traitUseArgs = traitUseArgs[:0]
		traitAliasArgs = traitAliasArgs[:0]
		fileDepArgs = fileDepArgs[:0]
		// file_deps deduplication is per-batch safe because the table has a
		// unique (file_path, dep_fqcn) constraint. Usage deduplication must stay
		// effective for the whole call: the unique idx_usages_position index may
		// not exist yet during bulk indexing, so duplicates across chunks would
		// accumulate and break CreateIndexes.
		for k := range fileDepKeySet {
			delete(fileDepKeySet, k)
		}
		return nil
	}

	for _, symbol := range symbols {
		switch symbol.Kind {
		case analysis.SymbolKindClass, analysis.SymbolKindInterface, analysis.SymbolKindTrait, analysis.SymbolKindEnum, analysis.SymbolKindFunction, analysis.SymbolKindMethod, analysis.SymbolKindProperty:
			// Leading-backslash references name the same declaration as the
			// canonical form. Store declarations and relation keys without the
			// leading separator so every relation edge joins on one spelling.
			name := normalizeSymbolReference(symbol.Name)
			parentName := normalizeSymbolReference(symbol.ParentName)
			symbolArgs = append(symbolArgs,
				name,
				string(symbol.Kind),
				symbol.FilePath,
				symbol.Range.StartPoint.Row+1,
				symbol.Range.StartPoint.Column,
				symbol.Range.EndPoint.Row+1,
				symbol.Range.EndPoint.Column,
				parentName,
				symbol.ReturnType.String(),
				symbol.DeclaredType.String(),
				symbol.TemplateParams.String(),
				symbol.TemplateArgs,
				symbol.ParamTypes,
			)

			// Traits are not implementors: only classes, interfaces and enums
			// contribute extends/implements relation edges.
			if symbol.Kind == analysis.SymbolKindClass || symbol.Kind == analysis.SymbolKindInterface || symbol.Kind == analysis.SymbolKindEnum {
				if parentName != "" {
					inheritanceArgs = append(inheritanceArgs, name, parentName)
					addFileDep(symbol.FilePath, parentName)
				}
				for _, iface := range symbol.Interfaces {
					iface = normalizeSymbolReference(iface)
					implementationArgs = append(implementationArgs, name, iface)
					addFileDep(symbol.FilePath, iface)
				}
			}
			for _, name := range symbol.ReturnType.TopLevelClassNames() {
				addFileDep(symbol.FilePath, name)
			}
			for _, name := range symbol.DeclaredType.TopLevelClassNames() {
				addFileDep(symbol.FilePath, name)
			}

		case analysis.SymbolKindTraitUse:
			if symbol.Name != "" && symbol.ParentName != "" {
				traitName := normalizeSymbolReference(symbol.ParentName)
				traitUseArgs = append(traitUseArgs, normalizeSymbolReference(symbol.Name), traitName)
				addFileDep(symbol.FilePath, traitName)
			}

		case analysis.SymbolKindTraitAlias:
			if symbol.Name != "" && symbol.MethodName != "" {
				excluded := 0
				if symbol.Excluded {
					excluded = 1
				}
				traitName := normalizeSymbolReference(symbol.ParentName)
				traitAliasArgs = append(traitAliasArgs,
					normalizeSymbolReference(symbol.Name), traitName, symbol.MethodName,
					symbol.AliasName, symbol.Visibility, excluded)
				addFileDep(symbol.FilePath, traitName)
			}

		case analysis.SymbolKindUsage:
			// Create unique key matching the idx_usages_position invariant:
			// (file_path, line, col, end_line, end_col, symbol_name).
			usageKey := fmt.Sprintf("%s:%s:%d:%d:%d:%d",
				symbol.Name,
				symbol.FilePath,
				symbol.Range.StartPoint.Row+1,
				symbol.Range.StartPoint.Column,
				symbol.Range.EndPoint.Row+1,
				symbol.Range.EndPoint.Column)

			if !usageKeySet[usageKey] {
				usageKeySet[usageKey] = true
				usageArgs = append(usageArgs,
					symbol.Name,
					symbol.FilePath,
					symbol.Range.StartPoint.Row+1,
					symbol.Range.StartPoint.Column,
					symbol.Range.EndPoint.Row+1,
					symbol.Range.EndPoint.Column,
				)
			}
			if idx := strings.Index(symbol.Name, "::"); idx > 0 {
				addFileDep(symbol.FilePath, symbol.Name[:idx])
			}
		}

		if len(symbolArgs)/symbolCols >= sqliteInsertBatchSize ||
			len(usageArgs)/usageCols >= sqliteInsertBatchSize ||
			len(inheritanceArgs)/inheritanceCols >= sqliteInsertBatchSize ||
			len(implementationArgs)/implCols >= sqliteInsertBatchSize ||
			len(traitUseArgs)/traitUseCols >= sqliteInsertBatchSize ||
			len(fileDepArgs)/fileDepCols >= sqliteInsertBatchSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}

	return flush()
}

func (s *Storage) IndexSymbols(symbols []analysis.Symbol) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback on commit is a no-op; error ignored intentionally

	if err := indexSymbolsTx(tx, symbols); err != nil {
		return err
	}

	return tx.Commit()
}

// normalizeSymbolReference strips the single leading global namespace
// separator from a reference-site name. Declarations are stored without it
// while persisted usage symbols keep the source spelling verbatim.
func normalizeSymbolReference(name string) string {
	return strings.TrimPrefix(name, "\\")
}

// normalizeFileDependency canonicalizes one file_deps entry: surrounding
// whitespace is trimmed and the single leading global namespace separator is
// stripped, matching declaration/relation normalization.
func normalizeFileDependency(dep string) string {
	return normalizeSymbolReference(strings.TrimSpace(dep))
}

// FindDefinition resolves a class-like declaration by name. Stubs stay in the
// result set because workspace code must be able to resolve against external
// declarations; they are only ordered after workspace definitions. This is a
// resolution path, not a user-facing position query.
//
// PHP class-like names are case-insensitive, so the lookup matches through the
// lowercase index.
func (s *Storage) FindDefinition(symbolName string) (*SymbolInfo, error) {
	normalized := normalizeSymbolReference(symbolName)
	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols 
		WHERE lower(name) = lower(?) AND kind IN ('class', 'interface', 'trait', 'enum')
		ORDER BY CASE WHEN ` + StubFilePredicate("file_path") + ` THEN 1 ELSE 0 END, line, col
		LIMIT 1
	`

	info, err := scanSymbol(s.db.QueryRow(query, normalized))

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("definition not found for %s", symbolName)
		}
		return nil, err
	}

	return &info, nil
}

// FindSymbolByName is the same resolution path as FindDefinition for any
// symbol kind: stubs are valid fallbacks and are only ordered last.
//
// Class-like, method, and function segments match case-insensitively; the
// property segment (a member starting with "$") stays case-sensitive.
func (s *Storage) FindSymbolByName(symbolName string) (*SymbolInfo, error) {
	normalized := normalizeSymbolReference(symbolName)
	where := "lower(name) = lower(?)"
	args := []any{normalized}
	if classPart, member, ok := splitSymbolMemberName(normalized); ok && strings.HasPrefix(member, "$") {
		// Property names are case-sensitive while the owning class segment is
		// not: compare the class prefix lowercased and the member segment
		// exactly.
		where = "lower(substr(name, 1, instr(name, '::') - 1)) = lower(?) AND substr(name, instr(name, '::') + 2) = ?"
		args = []any{classPart, member}
	}
	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols 
		WHERE ` + where + `
		ORDER BY CASE WHEN ` + StubFilePredicate("file_path") + ` THEN 1 ELSE 0 END, line, col
		LIMIT 1
	`

	info, err := scanSymbol(s.db.QueryRow(query, args...))

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("symbol not found: %s", symbolName)
		}
		return nil, err
	}

	return &info, nil
}

// splitSymbolMemberName splits a canonical class::member name at the member
// separator.
func splitSymbolMemberName(name string) (class, member string, ok bool) {
	idx := strings.Index(name, "::")
	if idx < 0 {
		return "", "", false
	}
	return name[:idx], name[idx+2:], true
}

func (s *Storage) FindReferences(symbolName string) ([]UsageInfo, error) {
	normalized := strings.TrimPrefix(strings.TrimSpace(symbolName), "\\")
	if normalized == "" {
		return nil, nil
	}
	withLeading := "\\" + normalized

	if strings.Contains(normalized, "::") {
		// Member references never fall back to a short name: that could bind a
		// bare usage in an unrelated class (FR-E7). A member segment starting
		// with "$" is a case-sensitive property; otherwise it is a
		// case-insensitive method. This keeps same-named members apart.
		_, member := splitMemberName(normalized)
		if strings.HasPrefix(member, "$") {
			// PHP class names are case-insensitive, property names are not: the
			// class segment matches through the lowercase index and the member
			// segment is compared exactly.
			return s.queryReferences(
				"lower(symbol_name) IN (lower(?), lower(?)) AND "+memberSegmentExpr+" = ?",
				normalized, withLeading, member)
		}
		return s.queryReferences(
			"lower(symbol_name) IN (lower(?), lower(?))",
			normalized, withLeading)
	}

	// Class-like references keep the historical exact + leading-backslash +
	// short-name behavior, compared case-insensitively.
	shortName := normalized
	if lastBackslash := strings.LastIndex(normalized, "\\"); lastBackslash >= 0 {
		shortName = normalized[lastBackslash+1:]
	}
	return s.queryReferences(
		"lower(symbol_name) IN (lower(?), lower(?), lower(?))",
		normalized, withLeading, shortName)
}

func (s *Storage) queryReferences(where string, args ...any) ([]UsageInfo, error) {
	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages
		WHERE (` + where + `)
		  AND ` + UserFacingFilePredicate("file_path") + `
	`
	rows, err := s.db.Query(query, args...) //nolint:gosec // where is an internal constant
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var references []UsageInfo
	for rows.Next() {
		var info UsageInfo
		if err := rows.Scan(&info.SymbolName, &info.FilePath, &info.Line, &info.Col, &info.EndLine, &info.EndCol); err != nil {
			return nil, err
		}
		references = append(references, info)
	}
	return references, rows.Err()
}

// FindUsageAtPosition finds the usage record at the given position: 1-based line,
// 0-based column (the same coordinates stored for usages).
// Returns nil, nil if no usage is found at the position.
//
// This is a user-facing position query, so usages located in stub files are
// excluded: stub positions must never surface in navigation. Resolution code
// that needs stub declarations uses FindDefinition/FindSymbolByName instead.
func (s *Storage) FindUsageAtPosition(filePath string, line, col int) (*UsageInfo, error) {
	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages
		WHERE file_path = ? AND line <= ? AND end_line >= ?
		  AND ` + UserFacingFilePredicate("file_path") + `
		ORDER BY (end_line - line) ASC, (end_col - col) ASC, symbol_name ASC
	`
	rows, err := s.db.Query(query, filePath, line, line)
	if err != nil {
		return nil, fmt.Errorf("failed to query usages: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var u UsageInfo
		if err := rows.Scan(&u.SymbolName, &u.FilePath, &u.Line, &u.Col, &u.EndLine, &u.EndCol); err != nil {
			return nil, fmt.Errorf("failed to scan usage: %w", err)
		}
		if line >= u.Line && line <= u.EndLine {
			match := false
			switch {
			case u.Line == u.EndLine:
				match = col >= u.Col && col <= u.EndCol
			case line == u.Line:
				match = col >= u.Col
			case line == u.EndLine:
				match = col <= u.EndCol
			default:
				match = true
			}
			if match {
				return &u, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating usages: %w", err)
	}
	return nil, nil
}

// FindUsagesByFile returns the usage rows of one file. It is a user-facing
// read (navigation and code-lens invalidation), so stub-origin rows are
// excluded; stub internals are inspected through the indexer's own paths.
func (s *Storage) FindUsagesByFile(filePath string) ([]UsageInfo, error) {
	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages
		WHERE file_path = ?
		  AND ` + UserFacingFilePredicate("file_path") + `
	`

	rows, err := s.db.Query(query, filePath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var usages []UsageInfo
	for rows.Next() {
		var info UsageInfo
		err := rows.Scan(&info.SymbolName, &info.FilePath, &info.Line, &info.Col, &info.EndLine, &info.EndCol)
		if err != nil {
			return nil, err
		}
		usages = append(usages, info)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating file usages: %w", err)
	}

	return usages, nil
}

// FindImplementations resolves the classes and enums implementing an
// interface. Interfaces themselves are excluded because they extend rather
// than implement. Like FindDefinition it is a resolution path: stub
// declarations are valid answers, so no user-facing filter is applied here.
func (s *Storage) FindImplementations(interfaceName string) ([]SymbolInfo, error) {
	interfaceName = normalizeSymbolReference(interfaceName)
	query := `
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		JOIN implementations i ON lower(s.name) = lower(i.class_name)
		WHERE lower(i.interface_name) = lower(?) AND s.kind IN ('class', 'enum')
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, interfaceName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var implementations []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		implementations = append(implementations, info)
	}

	return implementations, nil
}

// FindChildren returns direct subclasses. Stubs stay visible because they can
// be part of a workspace type's hierarchy; these are declarations, not usage
// positions from stub files.
func (s *Storage) FindChildren(parentName string) ([]SymbolInfo, error) {
	parentName = normalizeSymbolReference(parentName)
	query := `
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		JOIN inheritance i ON lower(s.name) = lower(i.child_name)
		WHERE lower(i.parent_name) = lower(?) AND s.kind = 'class'
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, parentName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var children []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		children = append(children, info)
	}

	return children, nil
}

// FindParents returns direct supertypes. Stubs stay visible for the same
// resolution reason as FindChildren.
func (s *Storage) FindParents(childName string) ([]SymbolInfo, error) {
	childName = normalizeSymbolReference(childName)
	query := `
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		JOIN inheritance i ON lower(s.name) = lower(i.parent_name)
		WHERE lower(i.child_name) = lower(?)
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, childName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var parents []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		parents = append(parents, info)
	}

	return parents, nil
}

// FindMethodInterfaceImplementation resolves an interface method for a class.
// It is a resolution path and intentionally includes stub declarations.
func (s *Storage) FindMethodInterfaceImplementation(methodName, className string) ([]SymbolInfo, error) {
	methodName = normalizeSymbolReference(methodName)
	className = normalizeSymbolReference(className)
	query := `
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		JOIN implementations i ON lower(s.parent_name) = lower(i.interface_name)
		WHERE lower(s.name) = lower(?) AND lower(i.class_name) = lower(?) AND s.kind IN ('method', 'property')
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, methodName, className)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var implementations []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		implementations = append(implementations, info)
	}

	return implementations, nil
}

// FindInterfacesImplementedByClass resolves a class hierarchy. It is a
// resolution path and intentionally includes stub declarations.
func (s *Storage) FindInterfacesImplementedByClass(className string) ([]SymbolInfo, error) {
	className = normalizeSymbolReference(className)
	query := `
		SELECT ` + symbolColumns("s.") + `
		FROM symbols s
		JOIN implementations i ON lower(s.name) = lower(i.interface_name)
		WHERE lower(i.class_name) = lower(?) AND s.kind = 'interface'
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, className)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var interfaces []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		interfaces = append(interfaces, info)
	}

	return interfaces, nil
}

func (s *Storage) IsFileUpToDate(filePath string, mtimeNs, size int64) (bool, error) {
	const query = `SELECT mtime_ns, size FROM file_state WHERE file_path = ? LIMIT 1`

	var storedMtimeNs int64
	var storedSize int64
	err := s.db.QueryRow(query, filePath).Scan(&storedMtimeNs, &storedSize)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}

	return storedMtimeNs == mtimeNs && storedSize == size, nil
}

func (s *Storage) ReindexFileSymbols(filePath string, mtimeNs, size int64, symbols []analysis.Symbol) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback on commit is a no-op; error ignored intentionally

	if _, err := tx.Exec("DELETE FROM symbols WHERE file_path = ?", filePath); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM usages WHERE file_path = ?", filePath); err != nil {
		return err
	}

	if err := indexSymbolsTx(tx, symbols); err != nil {
		return err
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO file_state (file_path, mtime_ns, size) VALUES (?, ?, ?)`,
		filePath,
		mtimeNs,
		size,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// ReplaceFileUsages atomically replaces all usage rows of filePath with the
// usage symbols in symbols. On any error the previous rows survive.
// ReplaceFileDeps atomically replaces the dependency edges of one file.
func (s *Storage) ReplaceFileDeps(filePath string, deps []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin dependency transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	if _, err := tx.Exec("DELETE FROM file_deps WHERE file_path = ?", filePath); err != nil {
		return fmt.Errorf("failed to delete file dependencies: %w", err)
	}
	if len(deps) > 0 {
		args := make([]any, 0, len(deps)*2)
		seen := make(map[string]bool, len(deps))
		for _, dep := range deps {
			dep = normalizeFileDependency(dep)
			if dep == "" || seen[dep] {
				continue
			}
			seen[dep] = true
			args = append(args, filePath, dep)
		}
		if err := execBatchedInsert(tx, `INSERT OR REPLACE INTO file_deps (file_path, dep_fqcn) VALUES `, 2, args); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FileDependencies returns the stored dependency names for a file. Write
// paths normalize leading global namespace separators, so reads use the
// canonical stored form directly.
func (s *Storage) FileDependencies(filePath string) ([]string, error) {
	query := `SELECT DISTINCT dep_fqcn AS dep FROM file_deps WHERE file_path = ? ORDER BY dep`
	rows, err := s.db.Query(query, filePath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var deps []string
	for rows.Next() {
		var dep string
		if err := rows.Scan(&dep); err != nil {
			return nil, err
		}
		deps = append(deps, dep)
	}
	return deps, rows.Err()
}

// FileRelationFingerprint returns a canonical fingerprint of the hierarchy,
// implementation, trait use, and trait adaptation rows owned by classes
// declared in filePath, together with every declaration signature in filePath.
// It lets invalidation detect structural and member changes that do not alter
// the file's top-level class-like symbols.
func (s *Storage) FileRelationFingerprint(filePath string) (string, error) {
	ownerNames := `(SELECT lower(name) FROM symbols WHERE file_path = ? AND kind IN ('class','interface','trait','enum'))`
	query := `
SELECT 'inh|' || child_name || '|' || parent_name FROM inheritance
WHERE lower(child_name) IN ` + ownerNames + `
UNION ALL
SELECT 'impl|' || class_name || '|' || interface_name FROM implementations
WHERE lower(class_name) IN ` + ownerNames + `
UNION ALL
SELECT 'trait|' || class_name || '|' || trait_name FROM trait_uses
WHERE lower(class_name) IN ` + ownerNames + `
UNION ALL
SELECT 'alias|' || class_name || '|' || trait_name || '|' || method_name || '|' || alias_name || '|' || visibility || '|' || excluded FROM trait_aliases
WHERE lower(class_name) IN ` + ownerNames + `
UNION ALL
SELECT 'decl|' || kind || '|' || name || '|' || COALESCE(parent_name, '') || '|' || return_type || '|' || declared_type || '|' || template_params || '|' || template_args || '|' || param_types FROM symbols
WHERE file_path = ?
ORDER BY 1`
	rows, err := s.db.Query(query, filePath, filePath, filePath, filePath, filePath)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var part string
		if err := rows.Scan(&part); err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.Join(parts, "\n"), nil
}

// FilesDependingOn returns the files whose dependency set contains fqcn.
// Class-like names compare case-insensitively.
func (s *Storage) FilesDependingOn(fqcn string) ([]string, error) {
	return s.FilesDependingOnAny([]string{fqcn})
}

// FilesDependingOnAny returns the union of files depending on any of fqcns.
// Besides direct file_deps dependents, it includes files depending on any
// transitive inheritance or trait-use descendant of the changed types, because
// a change in an ancestor or trait is visible to consumers of its descendants.
// It also includes files declaring traits used by the changed types or any of
// their descendants (and transitively by those traits), because trait bodies
// can access properties of their consumers and ancestors that are invisible to
// Pass 1 file dependencies.
func (s *Storage) FilesDependingOnAny(fqcns []string) ([]string, error) {
	unique := make([]string, 0, len(fqcns))
	seen := make(map[string]bool, len(fqcns))
	for _, fqcn := range fqcns {
		fqcn = strings.TrimPrefix(strings.TrimSpace(fqcn), "\\")
		if fqcn == "" {
			continue
		}
		key := strings.ToLower(fqcn)
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, fqcn)
	}
	if len(unique) == 0 {
		return nil, nil
	}

	// Every file that mentions an owner, or any transitive descendant of an
	// owner, must re-resolve. The closure is computed once for all owners so a
	// change in an ancestor reaches consumers of its descendants.
	closure, err := s.descendantClosure(unique)
	if err != nil {
		return nil, err
	}

	result := make(map[string]struct{})
	depFiles, err := s.filesDependingOnNames(closure)
	if err != nil {
		return nil, err
	}
	for _, path := range depFiles {
		result[path] = struct{}{}
	}

	traitFiles, err := s.traitFilesUsedByTypes(closure)
	if err != nil {
		return nil, err
	}
	for _, path := range traitFiles {
		result[path] = struct{}{}
	}

	if len(result) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(result))
	for path := range result {
		out = append(out, path)
	}
	sort.Strings(out)
	return out, nil
}

// descendantClosure returns the lowercased owner names together with every
// transitive inheritance, implementation, and trait consumer descendant
// reachable downward. Cycles terminate through the visited set, and the
// result is sorted for deterministic callers.
func (s *Storage) descendantClosure(owners []string) ([]string, error) {
	visited := make(map[string]struct{}, len(owners))
	frontier := make([]string, 0, len(owners))
	for _, owner := range owners {
		key := strings.ToLower(owner)
		if _, ok := visited[key]; ok {
			continue
		}
		visited[key] = struct{}{}
		frontier = append(frontier, key)
	}
	for len(frontier) > 0 {
		children, err := s.childTypeNames(frontier)
		if err != nil {
			return nil, err
		}
		next := make([]string, 0, len(children))
		for _, child := range children {
			if _, ok := visited[child]; ok {
				continue
			}
			visited[child] = struct{}{}
			next = append(next, child)
		}
		sort.Strings(next)
		frontier = next
	}
	out := make([]string, 0, len(visited))
	for name := range visited {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// childTypeNames returns the lowercased direct children of names in the
// inheritance, implementations, and trait_uses relations.
func (s *Storage) childTypeNames(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("lower(?),", len(names)), ",")
	args := make([]any, 3*len(names))
	for i, name := range names {
		args[i] = name
		args[len(names)+i] = name
		args[2*len(names)+i] = name
	}
	query := `
SELECT DISTINCT lower(child_name) FROM inheritance WHERE lower(parent_name) IN (` + placeholders + `)
UNION
SELECT DISTINCT lower(class_name) FROM implementations WHERE lower(interface_name) IN (` + placeholders + `)
UNION
SELECT DISTINCT lower(class_name) FROM trait_uses WHERE lower(trait_name) IN (` + placeholders + `)` //nolint:gosec // placeholders are generated internally
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// filesDependingOnNames returns the files whose file_deps reference any name.
func (s *Storage) filesDependingOnNames(names []string) ([]string, error) {
	args := make([]any, 0, len(names)*2)
	placeholders := make([]string, 0, len(names)*2)
	for _, name := range names {
		name = normalizeSymbolReference(name)
		if name == "" {
			continue
		}
		placeholders = append(placeholders, "lower(?)", "lower(?)")
		args = append(args, name, "\\"+name)
	}
	if len(args) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(
		"SELECT DISTINCT file_path FROM file_deps WHERE lower(dep_fqcn) IN ("+strings.Join(placeholders, ",")+") ORDER BY file_path", //nolint:gosec // placeholders are generated internally
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out = append(out, path)
	}
	return out, rows.Err()
}

// traitFilesUsedByTypes resolves the files declaring traits used by any of
// names and the transitive trait-use closure of those traits. Cycles terminate
// through UNION deduplication.
func (s *Storage) traitFilesUsedByTypes(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("lower(?),", len(names)), ",")
	args := make([]any, len(names))
	for i, name := range names {
		args[i] = name
	}
	query := `
WITH RECURSIVE
used_traits(name) AS (
    SELECT lower(tu.trait_name)
    FROM trait_uses tu
    WHERE lower(tu.class_name) IN (` + placeholders + `)
    UNION
    SELECT lower(tu.trait_name)
    FROM trait_uses tu
    JOIN used_traits u ON lower(tu.class_name) = u.name
)
SELECT DISTINCT s.file_path
FROM symbols s
JOIN used_traits u ON lower(s.name) = u.name
WHERE s.kind = 'trait'
ORDER BY s.file_path` //nolint:gosec // placeholders are generated internally
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out = append(out, path)
	}
	return out, rows.Err()
}

const (
	usageInsertCols   = 6
	usageInsertPrefix = "INSERT OR REPLACE INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES "
)

// appendUsageArgs appends the insert arguments for the usage symbols of one
// file to args. seen carries the per-file dedup state: a symbol is kept only if
// its name and start/end row/column combination has not been seen yet.
func appendUsageArgs(args []any, filePath string, symbols []analysis.Symbol, seen map[string]bool) []any {
	for _, symbol := range symbols {
		if symbol.Kind != analysis.SymbolKindUsage {
			continue
		}
		key := fmt.Sprintf("%s:%d:%d:%d:%d",
			symbol.Name,
			symbol.Range.StartPoint.Row, symbol.Range.StartPoint.Column,
			symbol.Range.EndPoint.Row, symbol.Range.EndPoint.Column)
		if seen[key] {
			continue
		}
		seen[key] = true
		args = append(args,
			symbol.Name,
			filePath,
			symbol.Range.StartPoint.Row+1,
			symbol.Range.StartPoint.Column,
			symbol.Range.EndPoint.Row+1,
			symbol.Range.EndPoint.Column,
		)
	}
	return args
}

func (s *Storage) ReplaceFileUsages(filePath string, symbols []analysis.Symbol) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin usage transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	if _, err := tx.Exec("DELETE FROM usages WHERE file_path = ?", filePath); err != nil {
		return fmt.Errorf("failed to delete usages: %w", err)
	}

	usageArgs := appendUsageArgs(nil, filePath, symbols, make(map[string]bool))

	if err := execBatchedInsert(tx, usageInsertPrefix, usageInsertCols, usageArgs); err != nil {
		return fmt.Errorf("failed to insert usages: %w", err)
	}

	return tx.Commit()
}

// usageRowKey identifies a stored usage row by its full column content. SQL
// nullable integers keep the key comparable even for rows written outside the
// usage insert path.
type usageRowKey struct {
	symbolName string
	line       sql.NullInt64
	col        sql.NullInt64
	endLine    sql.NullInt64
	endCol     sql.NullInt64
}

// usageFinalRow is one deduplicated usage row required by the final state of a
// file, together with the key used to match it against existing rows.
type usageFinalRow struct {
	key  usageRowKey
	args []any
}

// usageStoredRow is one existing usage row read back from the database.
type usageStoredRow struct {
	rowID int64
	key   usageRowKey
}

// buildFinalUsageRows converts the usage symbols of one file into the exact row
// set that ReplaceFileUsages would store, reusing appendUsageArgs so duplicate
// handling stays identical. Keys are extracted from the produced insert args so
// the matched and inserted rows can never diverge from the inserted values.
func buildFinalUsageRows(file FileUsages) []usageFinalRow {
	if len(file.Symbols) == 0 {
		return nil
	}
	args := appendUsageArgs(nil, file.FilePath, file.Symbols, make(map[string]bool))
	rows := make([]usageFinalRow, 0, len(args)/usageInsertCols)
	for start := 0; start+usageInsertCols <= len(args); start += usageInsertCols {
		chunk := args[start : start+usageInsertCols]
		symbolName, _ := chunk[0].(string)
		line, _ := chunk[2].(int)
		col, _ := chunk[3].(int)
		endLine, _ := chunk[4].(int)
		endCol, _ := chunk[5].(int)
		rows = append(rows, usageFinalRow{
			key: usageRowKey{
				symbolName: symbolName,
				line:       sql.NullInt64{Int64: int64(line), Valid: true},
				col:        sql.NullInt64{Int64: int64(col), Valid: true},
				endLine:    sql.NullInt64{Int64: int64(endLine), Valid: true},
				endCol:     sql.NullInt64{Int64: int64(endCol), Valid: true},
			},
			args: chunk,
		})
	}
	return rows
}

// ReplaceFilesUsages atomically replaces the usage rows of multiple files in a
// single transaction. Duplicate file paths are collapsed so that the last
// occurrence wins, matching sequential ReplaceFileUsages calls. Rows that are
// already identical to the final state are kept as-is: only unmatched existing
// rows are deleted and only unmatched final rows are inserted. On any error all
// changes are rolled back.
func (s *Storage) ReplaceFilesUsages(files []FileUsages) error {
	if len(files) == 0 {
		return nil
	}

	// Winning entry per path: the last occurrence in input order.
	lastIndex := make(map[string]int, len(files))
	for i, file := range files {
		lastIndex[file.FilePath] = i
	}
	winners := make([]FileUsages, 0, len(lastIndex))
	for i, file := range files {
		if lastIndex[file.FilePath] == i {
			winners = append(winners, file)
		}
	}

	finalRows := make([][]usageFinalRow, len(winners))
	for i, file := range winners {
		finalRows[i] = buildFinalUsageRows(file)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin usage transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	// Existing rows of the winning paths, ordered by rowid so duplicate
	// existing rows (possible while idx_usages_position is absent) are matched
	// deterministically and the earliest rowid is the one retained.
	existingByFile := make(map[string][]usageStoredRow, len(winners))
	const sqliteMaxVariables = 999
	for start := 0; start < len(winners); start += sqliteMaxVariables {
		end := start + sqliteMaxVariables
		if end > len(winners) {
			end = len(winners)
		}
		query := "SELECT rowid, file_path, symbol_name, line, col, end_line, end_col FROM usages WHERE file_path IN (" +
			valuesPlaceholders(end-start, 1) + ") ORDER BY rowid"
		args := make([]any, 0, end-start)
		for _, file := range winners[start:end] {
			args = append(args, file.FilePath)
		}
		rows, err := tx.Query(query, args...)
		if err != nil {
			return fmt.Errorf("failed to query usages: %w", err)
		}
		for rows.Next() {
			var (
				rowID                   int64
				filePath, symbolName    string
				line, col, endL, endCol sql.NullInt64
			)
			if err := rows.Scan(&rowID, &filePath, &symbolName, &line, &col, &endL, &endCol); err != nil {
				rows.Close()
				return fmt.Errorf("failed to scan usages: %w", err)
			}
			existingByFile[filePath] = append(existingByFile[filePath], usageStoredRow{
				rowID: rowID,
				key: usageRowKey{
					symbolName: symbolName,
					line:       line,
					col:        col,
					endLine:    endL,
					endCol:     endCol,
				},
			})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("failed to iterate usages: %w", err)
		}
	}

	// Row-level diff: keep the first existing row matching each final key,
	// delete every remaining existing row, and insert only the missing rows.
	var deleteIDs []int64
	var insertArgs []any
	for i, file := range winners {
		final := finalRows[i]
		desired := make(map[usageRowKey]int, len(final))
		for idx, row := range final {
			desired[row.key] = idx
		}
		matched := make([]bool, len(final))
		for _, existing := range existingByFile[file.FilePath] {
			if idx, ok := desired[existing.key]; ok && !matched[idx] {
				matched[idx] = true
				continue
			}
			deleteIDs = append(deleteIDs, existing.rowID)
		}
		for idx, row := range final {
			if !matched[idx] {
				insertArgs = append(insertArgs, row.args...)
			}
		}
	}

	for start := 0; start < len(deleteIDs); start += sqliteMaxVariables {
		end := start + sqliteMaxVariables
		if end > len(deleteIDs) {
			end = len(deleteIDs)
		}
		query := "DELETE FROM usages WHERE rowid IN (" + valuesPlaceholders(end-start, 1) + ")"
		args := make([]any, 0, end-start)
		for _, rowID := range deleteIDs[start:end] {
			args = append(args, rowID)
		}
		if _, err := tx.Exec(query, args...); err != nil {
			return fmt.Errorf("failed to delete usages: %w", err)
		}
	}

	if err := execBatchedInsert(tx, usageInsertPrefix, usageInsertCols, insertArgs); err != nil {
		return fmt.Errorf("failed to insert usages: %w", err)
	}

	return tx.Commit()
}

func (s *Storage) ClearFile(filePath string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback on commit is a no-op; error ignored intentionally

	// Capture class/interface names defined in this file before deleting symbols so
	// inheritance and implementations rows (which have no file_path column) are cleaned.
	classRows, err := tx.Query(
		"SELECT name FROM symbols WHERE file_path = ? AND kind IN ('class', 'interface', 'trait', 'enum')",
		filePath,
	)
	if err != nil {
		return err
	}
	var classNames []any
	for classRows.Next() {
		var name string
		if err := classRows.Scan(&name); err != nil {
			classRows.Close()
			return err
		}
		classNames = append(classNames, name)
	}
	classRows.Close()
	if err := classRows.Err(); err != nil {
		return err
	}

	if len(classNames) > 0 {
		placeholders := strings.Repeat("?, ", len(classNames)-1) + "?"
		if _, err := tx.Exec("DELETE FROM inheritance WHERE child_name IN ("+placeholders+")", classNames...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
			return err
		}
		if _, err := tx.Exec("DELETE FROM implementations WHERE class_name IN ("+placeholders+")", classNames...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
			return err
		}
		if _, err := tx.Exec("DELETE FROM trait_uses WHERE class_name IN ("+placeholders+")", classNames...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
			return err
		}
		if _, err := tx.Exec("DELETE FROM trait_aliases WHERE class_name IN ("+placeholders+")", classNames...); err != nil { //nolint:gosec // SQL uses internal constants, not user input
			return err
		}
	}

	queries := []string{
		"DELETE FROM symbols WHERE file_path = ?",
		"DELETE FROM usages WHERE file_path = ?",
		"DELETE FROM file_state WHERE file_path = ?",
		"DELETE FROM file_deps WHERE file_path = ?",
	}

	for _, query := range queries {
		if _, err := tx.Exec(query, filePath); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// ClearWorkspaceRoot removes workspace-origin files under root that are not
// covered by a remaining workspace root. It uses persisted paths so files
// deleted from disk are removed as well.
func (s *Storage) ClearWorkspaceRoot(root string, remainingRoots []string) error {
	root = filepath.Clean(root)
	remaining := make([]string, 0, len(remainingRoots))
	for _, candidate := range remainingRoots {
		remaining = append(remaining, filepath.Clean(candidate))
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	rows, err := tx.Query("SELECT file_path, origin FROM file_state")
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var path, origin string
		if err := rows.Scan(&path, &origin); err != nil {
			rows.Close()
			return err
		}
		if ParseOrigin(origin) == OriginStub || !pathUnderRoot(path, root) {
			continue
		}
		covered := false
		for _, candidate := range remaining {
			if pathUnderRoot(path, candidate) {
				covered = true
				break
			}
		}
		if !covered {
			paths = append(paths, path)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := deleteFilesTx(tx, paths); err != nil {
		return err
	}
	return tx.Commit()
}

func pathUnderRoot(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ClearStubsNotUnder removes stub-origin files whose root is no longer
// configured, together with every row derived from them.
func (s *Storage) ClearStubsNotUnder(roots []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	query := "SELECT file_path FROM file_state WHERE " + OriginPredicate("origin", OriginStub)
	args := make([]any, 0, len(roots))
	if len(roots) > 0 {
		query += " AND origin_root NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(roots)), ",") + ")"
		for _, root := range roots {
			args = append(args, root)
		}
	}
	rows, err := tx.Query(query, args...) //nolint:gosec // placeholders are generated internally
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, path)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := deleteFilesTx(tx, paths); err != nil {
		return err
	}
	return tx.Commit()
}

const deleteChunk = 500

// deleteFilesTx removes symbols, usages, file state, dependencies, and
// class-owned graph rows for the given file paths.
func deleteFilesTx(tx *sql.Tx, paths []string) error {
	for start := 0; start < len(paths); start += deleteChunk {
		end := start + deleteChunk
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[start:end]
		if len(chunk) == 0 {
			continue
		}
		args := make([]any, len(chunk))
		for i, path := range chunk {
			args[i] = path
		}
		placeholders := strings.Repeat("?,", len(chunk)-1) + "?"

		classRows, err := tx.Query(
			"SELECT name FROM symbols WHERE file_path IN ("+placeholders+") AND kind IN ('class', 'interface', 'trait', 'enum')", //nolint:gosec // placeholders are generated internally
			args...)
		if err != nil {
			return err
		}
		var classNames []any
		for classRows.Next() {
			var name string
			if err := classRows.Scan(&name); err != nil {
				classRows.Close()
				return err
			}
			classNames = append(classNames, name)
		}
		classRows.Close()
		if err := classRows.Err(); err != nil {
			return err
		}

		for startClass := 0; startClass < len(classNames); startClass += deleteChunk {
			endClass := startClass + deleteChunk
			if endClass > len(classNames) {
				endClass = len(classNames)
			}
			classChunk := classNames[startClass:endClass]
			classPlaceholders := strings.Repeat("?,", len(classChunk)-1) + "?"
			for _, stmt := range []string{
				"DELETE FROM inheritance WHERE child_name IN (" + classPlaceholders + ")",
				"DELETE FROM implementations WHERE class_name IN (" + classPlaceholders + ")",
				"DELETE FROM trait_uses WHERE class_name IN (" + classPlaceholders + ")",
				"DELETE FROM trait_aliases WHERE class_name IN (" + classPlaceholders + ")",
			} {
				if _, err := tx.Exec(stmt, classChunk...); err != nil { //nolint:gosec // placeholders are generated internally
					return err
				}
			}
		}

		for _, stmt := range []string{
			"DELETE FROM symbols WHERE file_path IN (" + placeholders + ")",
			"DELETE FROM usages WHERE file_path IN (" + placeholders + ")",
			"DELETE FROM file_state WHERE file_path IN (" + placeholders + ")",
			"DELETE FROM file_deps WHERE file_path IN (" + placeholders + ")",
		} {
			if _, err := tx.Exec(stmt, args...); err != nil { //nolint:gosec // placeholders are generated internally
				return err
			}
		}
	}
	return nil
}

func (s *Storage) ClearAll() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback on commit is a no-op; error ignored intentionally

	queries := []string{
		"DELETE FROM symbols",
		"DELETE FROM usages",
		"DELETE FROM inheritance",
		"DELETE FROM implementations",
		"DELETE FROM file_state",
		"DELETE FROM file_deps",
		"DELETE FROM trait_uses",
		"DELETE FROM trait_aliases",
	}

	for _, query := range queries {
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Storage) Close() error {
	return s.db.Close()
}

// FindSymbolsByFile returns class-like declarations of one file. It is used by
// invalidation and code-lens bookkeeping, so it must include stub declarations
// when the queried file is a stub; it returns declarations, not stub usage
// positions.
func (s *Storage) FindSymbolsByFile(filePath string) ([]SymbolInfo, error) {
	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols
		WHERE file_path = ? AND kind IN ('class', 'interface', 'trait', 'enum')
		ORDER BY line
	`

	rows, err := s.db.Query(query, filePath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var symbols []SymbolInfo
	for rows.Next() {
		info, err := scanSymbol(rows)
		if err != nil {
			return nil, err
		}
		symbols = append(symbols, info)
	}

	return symbols, nil
}

// GetSymbolsByFile returns all symbols (any kind) defined in the given file.
// It backs the position fallback in GetSymbolAtPosition and must stay
// consistent with FindSymbolsByFile, including for stub files.
func (s *Storage) GetSymbolsByFile(filePath string) ([]SymbolInfo, error) {
	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols
		WHERE file_path = ?
		ORDER BY line
	`

	rows, err := s.db.Query(query, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to query symbols by file: %w", err)
	}
	defer rows.Close()

	var symbols []SymbolInfo
	for rows.Next() {
		symbol, err := scanSymbol(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan symbol: %w", err)
		}
		symbols = append(symbols, symbol)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating symbols: %w", err)
	}

	return symbols, nil
}

// GetAllSymbols materializes the whole symbol table for internal consumers.
// It intentionally includes stubs; callers that present results to users must
// filter by Origin themselves.
func (s *Storage) GetAllSymbols() ([]SymbolInfo, error) {
	query := `
		SELECT ` + symbolColumns("") + `
		FROM symbols
		ORDER BY file_path, line
	`

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to query all symbols: %w", err)
	}
	defer rows.Close()

	var symbols []SymbolInfo
	for rows.Next() {
		symbol, err := scanSymbol(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan symbol: %w", err)
		}
		symbols = append(symbols, symbol)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating symbols: %w", err)
	}

	return symbols, nil
}
