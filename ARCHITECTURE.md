# PHP Etymon Architecture

## Overview

PHP Etymon is a Language Server Protocol (LSP) implementation for PHP written in Go. It provides code navigation features including go-to-definition, find references, symbol renaming, and automatic refactoring for file operations.

## Design Principles

1. **Separation of Concerns**: Clear boundaries between LSP protocol handling, business logic, and data storage
2. **Dependency Injection**: Components receive dependencies explicitly rather than using globals
3. **Thread Safety**: Concurrent operations handled safely with proper synchronization
4. **Testability**: Components designed to be easily testable in isolation
5. **Standard Go Layout**: Follows community conventions for Go project structure

## Project Structure

```
php-etymon/
├── cmd/
│   └── php-etymon/       # Main entry point
│       └── main.go       # Minimal bootstrap (30 lines)
├── internal/             # Private application code
│   ├── config/           # Configuration management
│   ├── errors/           # Error types and handling
│   ├── indexer/          # Background file indexing
│   ├── logger/           # Structured logging
│   ├── lsp/              # LSP-specific utilities
│   ├── server/           # LSP server implementation
│   │   ├── server.go     # Server lifecycle and state
│   │   ├── document.go   # Document state management
│   │   ├── handlers.go   # Handler registration
│   │   ├── textdocument.go  # Text document handlers
│   │   ├── rename.go     # Rename operations
│   │   └── workspace.go  # Workspace operations
│   ├── store/            # SQLite storage layer
│   └── util/             # Utility functions
├── pkg/                  # Public packages
│   └── analysis/         # PHP code analysis (tree-sitter)
└── test/                 # Integration tests
```

## Core Components

### 1. Server (`internal/server/`)

The server package implements the LSP protocol handlers and manages the server lifecycle.

**Key Types**:
- `Server`: Main server structure holding configuration, indexer, and document manager
- `DocumentManager`: Thread-safe management of open document state

**Responsibilities**:
- LSP protocol request/response handling
- Coordination between indexer and storage
- Document synchronization (didOpen, didChange, didSave, didClose)
- Code navigation (definition, references, implementation)
- Refactoring operations (rename, file operations)

**Design Decisions**:
- Server struct encapsulates all state (no globals)
- Handlers are methods on Server for easy testing
- DocumentManager uses RWMutex for concurrent access
- Graceful degradation when indexer not ready

### 2. Indexer (`internal/indexer/`)

Background indexer that parses PHP files and stores symbols in SQLite.

**Features**:
- Concurrent file processing with worker pool
- Incremental updates on file changes
- Progress reporting during initial indexing
- Configurable batch size and worker count

**Design Decisions**:
- Uses tree-sitter for accurate PHP parsing
- SQLite for fast symbol lookups
- Batched writes to reduce I/O
- Skips vendor directories and large files

### 3. Analysis (`pkg/analysis/`)

PHP code analysis using tree-sitter for AST-based parsing.

**Capabilities**:
- Symbol extraction (classes, methods, properties, functions)
- Namespace and use statement resolution
- PSR-4 autoloading validation
- PHPDoc reference tracking

**Design Decisions**:
- Tree-sitter provides accurate, incremental parsing
- Embedded query files for symbol extraction
- Handles nested namespaces and complex use statements

**Process-wide tree-sitter allocator (important)**: importing `pkg/analysis`
reconfigures tree-sitter's process-global allocator in its `init`
(`pkg/analysis/tsallocator.go`): it resets it to the libc allocator to avoid the
C->Go->C transitions of go-tree-sitter's shims. This affects every tree-sitter
object in the process, and tree-sitter requires one allocator per object for its
whole lifetime. `pkg/analysis` therefore must not be used in a process that
already created tree-sitter objects (parsers, trees, queries, languages, ...)
before the package initialized. An embedder that uses tree-sitter itself must
import `pkg/analysis` (directly or transitively) before creating any tree-sitter
object - typically from `main` or the package that owns the tree-sitter setup -
or must not import it into that process at all. See the package documentation in
`pkg/analysis/doc.go`.

### 4. Storage (`internal/store/`)

SQLite-based persistent storage for symbols and relationships.

**Schema**:
- `symbols`: Symbol definitions with positions, return types, and declared property types
- `usages`: Symbol references (bare names or validated `FQCN::member` names), guarded by a unique positional index `(file_path, line, col, end_line, end_col, symbol_name)`
- `inheritance`: Class inheritance relationships
- `implementations`: Interface implementations
- `trait_uses`: Class/trait membership created by trait use declarations
- `trait_aliases`: Trait method adaptations (`as` aliases, visibility changes, `insteadof` exclusions)
- `file_deps`: File-to-FQCN dependency edges for two-pass scheduling
- `file_state`: file mtime/size plus `origin` (`workspace` or internal `stub`) and `origin_root`; stub handling is internal preparation, not a supported user-facing configuration in this release

**Type resolution**:
- Pass 1 parses, extracts, and stores declarations and usages, records the
  names the file depends on (`file_deps`), and registers completion with the
  two-pass scheduler.
- Pass 2 runs only after every direct and transitive dependency finished Pass 1;
  the scheduler tolerates dependency cycles and releases dependencies that can
  never complete (vendor or missing classes) once Pass 1 is sealed. Pass 2
  re-extracts the file, resolves receivers first from local scope and then
  through the index (ancestors over inheritance, implementations, and trait
  use), and replaces the file's usage rows in one transaction.
- Navigation reads the same `usages` index: position lookup uses the indexed file/line
  range and picks the smallest enclosing range; `FindAllReferences` expands a member
  across ancestors and descendants; member usages resolve to their declaration through
  `FindMemberDefinition`.
- A usage becomes `FQCN::member` only when the receiver resolves to exactly one
  candidate class and the member exists there. Ambiguous or unknown receivers
  keep the bare name, so no usage is bound to an unrelated symbol.
- Template declarations from `@template` (and the phpstan/psalm/covariant forms) are stored
  canonically in `symbols.template_params` (`T;U=array<int,Foo>`). Substitution replaces
  template references with concrete arguments, drops unbound or recursive references to
  unknown, and is bounded by a depth limit so a template name is never returned.
- Receiver generic arguments bind a class's template parameters before a member return type
  is substituted (`Collection<Foo>` makes `first(): T` return `Foo`). `@extends`/`@implements`
  arguments are stored in `symbols.template_args` and propagated through the ancestor graph,
  so `class IntCollection extends Collection<Foo>` gives `first(): Foo` too. Constructor and
  call argument shapes are matched against `symbols.param_types` to bind method and function
  templates. `class-string<T>`
  receivers resolve `new $cls()` and `$cls::member()` to exactly `T`, never its descendants.
- Generic arguments are interpreted for containers: `array`, `list`, `iterable`, and
  `class-string` expose element and key types; `foreach` targets and array access bind
  through them. A single-argument class generic yields an element only when the class
  reaches `Traversable`, `Iterator`, or `IteratorAggregate` in the ancestor graph.
- Trait method lookup applies adaptations: an alias name resolves to the
  aliased trait method, `insteadof` excludes the losing trait for the original
  name, and a private alias is not visible from a descendant. Alias chains are
  followed with a visited set. Properties and constants are not aliased.
- `ReindexFile` runs Pass 1 synchronously, flushes the batch, registers with the
  scheduler, and waits for its Pass 2 generation. A file that changed between
  passes is rerun through Pass 1 a bounded number of times; a failing Pass 2 is
  retried a bounded number of times and then keeps its previous usage rows.

**Design Decisions**:
- Single SQLite connection (no connection pool)
- Indexed queries for fast lookups
- Schema versioning for migrations (`IndexFormatVersion`); a version change recreates the index
- Transactional batch inserts

### 5. Configuration (`internal/config/`)

Centralized configuration management with environment variable support.

**Configuration Sources**:
1. LSP initialization options (dbPath)
2. Environment variables (log level, indexer settings)
3. Sensible defaults

**Design Decisions**:
- Single Config struct passed to components
- Environment variables for runtime configuration
- Automatic DB path generation based on workspace

### 6. Logging (`internal/logger/`)

Structured logging using Go's standard `log/slog` package.

**Features**:
- Log levels: DEBUG, INFO, WARN, ERROR
- Contextual fields for better debugging
- JSON or text output format
- Source location tracking

**Design Decisions**:
- Uses standard library (no external dependencies)
- Configured once at startup
- Global logger for convenience
- Environment variable configuration

### 7. Error Handling (`internal/errors/`)

Typed errors with operation context.

**Error Types**:
- `ErrNotFound`: Resource not found
- `ErrInvalidInput`: Invalid parameters
- `ErrInternal`: Internal errors
- `ErrPSR4Violation`: PSR-4 violations
- `ErrIndexerNotReady`: Indexer not initialized

**Design Decisions**:
- Sentinel errors for common cases
- Error wrapping preserves stack trace
- Compatible with errors.Is() and errors.As()

## Data Flow

### 1. Initialization

```
Client → Initialize Request
  ↓
Server.HandleInitialize
  ↓
Config.New (parse env vars)
  ↓
Indexer.New (create indexer)
  ↓
Indexer.Start (background indexing)
  ↓
Server → Initialize Response (capabilities)
```

### Incremental invalidation

- The server's invalidator coalesces reindex requests per file with generation
  counters, so a stale queued run is a no-op and a newer run always processes the
  latest generation.
- For one file it performs a read-diff-read around the reconcile: it reads the
  file's symbols and relation fingerprint, captures the current dependents of each
  owner class, calls `reconcileChangedFile`, then reads symbols and relations
  again. Dependents are captured before replacement because a removed class loses
  its reverse edges mid-cascade.
- Declaration identity is the `store.Signature` built from each symbol (name, kind,
  and the type-bearing fields: return/declared type, template params/args, parameter
  types). Diffs are per owner class: an added, removed or type-shape-changed
  declaration invalidates its owner, while a body-only change leaves every
  signature equal and schedules nothing further. Cascades therefore terminate.
- If the relation fingerprint changed (hierarchy, interface, trait use or trait
  adaptation), all old and new owner classes are invalidated even when no
  declaration row changed, since dependents must still re-resolve.
- `file_deps` doubles as a reverse index: `FilesDependingOnAny` finds the files that
  must be re-resolved for an invalidated owner, both before and after the reconcile.
- With `PHP_LSP_INCREMENTAL_INVALIDATION=0` the invalidator only reconciles the file
  and performs no fan-out.
- On-demand handlers flush the change throttle and wait only for the request's
  paths (`reindexQueue.WaitFor`) instead of the whole workspace. Priority marking
  orders the flushed batch, but the existing goroutine-per-file queue gives
  best-effort, not strict, execution order.
- Workspace-root removal and shutdown drain queued reindex and Pass 2 work before
  an indexer and its database are closed.

### 2. Document Synchronization

```
Client → didOpen
  ↓
DocumentManager.Set (store content)
  ↓
Indexer.ReindexFile (background)
```

```
Client → didChange
  ↓
DocumentManager.ApplyChanges (incremental update)
```

```
Client → didSave
  ↓
Indexer.ReindexFile (update symbols)
  ↓
Indexer.Flush (persist to DB)
```

### 3. Go to Definition

```
Client → textDocument/definition
  ↓
Indexer.GetSymbolAtPosition (find symbol under cursor)
  ↓
Storage.FindSymbol (query DB)
  ↓
Server → Location (file + position)
```

### 4. Rename Symbol

```
Client → textDocument/rename
  ↓
Indexer.GetSymbolAtPosition (identify symbol)
  ↓
Indexer.FindReferences (find all usages)
  ↓
Analysis.FindPhpDocEditsForSymbol (PHPDoc refs)
  ↓
Server.buildRenameWorkspaceEdit (create edits)
  ↓
Server → WorkspaceEdit (text changes)
```

### 5. File Rename

```
Client → workspace/willRenameFiles
  ↓
Server.HandleWillRenameFiles
  ↓
FileOps.HandleFileRename (calculate namespace changes)
  ↓
Analysis.FindNamespaceBaseReplacements
  ↓
Server → WorkspaceEdit (namespace updates)
  ↓
Client applies edits
  ↓
Client → workspace/didRenameFiles
  ↓
Indexer.ReindexFile (update index)
```

## Concurrency Model

### Thread Safety

1. **DocumentManager**: Uses RWMutex for concurrent reads, exclusive writes
2. **Server**: RWMutex protects indexer and context access
3. **Indexer**: Worker pool with channel-based task distribution
4. **Storage**: Single SQLite connection (SQLite handles locking)

### Goroutines

- **Indexer workers**: Configurable number of workers (default: 4); they run Pass 1
- **Pass 2 executors**: One per worker, fed by the dependency scheduler
- **File reindexing**: Spawned on didOpen and didSave
- **Initial indexing**: Background goroutine with progress reporting; `indexingReady` closes when Pass 1 finishes, the scheduler idle channel when Pass 2 finishes

## Performance Considerations

### Indexing

- **Batch writes**: Groups file symbols to reduce DB transactions
- **Skip patterns**: Avoids vendor, node_modules, .git
- **File size limit**: Configurable max file size
- **Incremental updates**: Only reindex changed files

### Queries

- **Indexed lookups**: DB indexes on symbol names and file paths
- **Prepared statements**: Reused for common queries
- **Lazy loading**: Documents loaded on demand

### Memory

- **Document cache**: Only open documents kept in memory
- **Streaming**: Large files processed in chunks
- **Connection pooling**: Single DB connection (SQLite limitation)

## Testing Strategy

### Unit Tests

- Package-level tests in `*_test.go` files
- Table-driven tests for multiple scenarios
- Mock interfaces for dependencies

### Integration Tests

- End-to-end LSP protocol tests
- Real PHP file parsing tests
- Database integration tests

### Test Organization

```
pkg/analysis/
  ├── extractor_test.go      # Symbol extraction tests
  ├── phpdoc_test.go         # PHPDoc parsing tests
  └── testdata/              # Test fixtures

internal/store/
  ├── storage_test.go        # Database tests
  └── testdata/

internal/server/
  ├── rename_test.go         # Rename operation tests
  └── testdata/
```

## Configuration

### Environment Variables

**Logging**:
- `PHP_LSP_LOG_LEVEL`: debug, info, warn, error (default: info)
- `PHP_LSP_LOG_FORMAT`: json, text (default: text)

**Indexer**:
- `PHP_LSP_WORKERS`: Number of workers (default: 4)
- `PHP_LSP_BATCH_SIZE`: Batch size (default: 100)
- `PHP_LSP_MAX_FILE_SIZE`: Max file size in bytes (default: unlimited)
- `PHP_LSP_SKIP_PATH_SUBSTRINGS`: Comma-separated skip patterns
- `PHP_LSP_PROFILE`: Enable profiling (default: false)
- `PHP_LSP_INDEX_LOG`: Per-file logging (default: false)

### LSP Initialization Options

```json
{
  "initializationOptions": {
    "dbPath": "/custom/path/to/php-etymon.db"
  }
}
```

## Extension Points

### Adding New LSP Features

1. Add handler method to Server struct
2. Implement handler in appropriate file (textdocument.go, workspace.go, etc.)
3. Register handler in CreateHandler()
4. Add tests

### Adding New Analysis Features

1. Add tree-sitter query to `pkg/analysis/queries/`
2. Implement extraction logic in `pkg/analysis/extractor.go`
3. Update storage schema if needed
4. Add tests with fixtures

## Dependencies

### Core

- `github.com/tliron/glsp`: LSP protocol implementation
- `github.com/tree-sitter/go-tree-sitter`: PHP parsing
- `github.com/mattn/go-sqlite3`: Database storage

### Standard Library

- `log/slog`: Structured logging
- `context`: Cancellation and timeouts
- `sync`: Concurrency primitives

## Future Improvements

### Planned

1. **File operations refactoring**: Move to `internal/fileops/` package
2. **Code actions**: Implement quick fixes and refactorings
3. **Commands**: Expose custom commands to clients
4. **Test organization**: Move tests to package directories

### Potential

1. **Completion**: Auto-completion for classes, methods, properties
2. **Hover**: Show symbol information on hover
3. **Diagnostics**: Real-time error detection
4. **Workspace symbols**: Global symbol search
5. **Call hierarchy**: Show call relationships
6. **Type hierarchy**: Show inheritance tree

## Backward Compatibility

### Maintained

- LSP protocol interface (no breaking changes)
- Database schema (versioned migrations)
- Configuration (additive only)
- VS Code extension compatibility

### Internal Changes

- Package structure (internal packages)
- Error handling (typed errors)
- Logging (structured logging)
- Configuration (environment variables)

These internal changes do not affect external APIs or client compatibility.
