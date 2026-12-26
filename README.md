# PHP Etymon LSP Server

A production-ready Language Server Protocol (LSP) implementation for PHP written in Go, providing comprehensive code navigation and refactoring features.

## Features

### Code Navigation
- ✅ **Go to Definition** - Navigate to class, interface, trait, and method definitions
- ✅ **Find References** - Locate all usages of symbols across the codebase
- ✅ **Find Implementations** - Find classes that implement interfaces
- ✅ **Code Lens** - Usage and inheritance lenses (usages, extends, implements)

### Refactoring
- ✅ **Symbol Rename** - Rename classes, interfaces, traits, enums, methods, properties, functions, and scoped variables with automatic reference updates
- ✅ **PHPDoc Updates** - Automatic PHPDoc reference updates during refactoring

### Infrastructure
- ✅ **Tree-sitter Parsing** - AST-based PHP parsing
- ✅ **Background Indexing** - Concurrent indexing with progress reporting
- ✅ **SQLite Storage** - Persistent symbol database for fast queries
- ✅ **Structured Logging** - Configurable logging with contextual fields
- ✅ **PSR-4 Support** - Psr-4-related indexing and refactoring utilities

## Architecture

The server follows a clean, modular architecture with clear separation of concerns:

```
php-etymon/
├── cmd/php-etymon/       # Main entry point
├── internal/             # Private application code
│   ├── config/           # Configuration management
│   ├── errors/           # Typed error handling
│   ├── logger/           # Structured logging
│   ├── server/           # LSP server implementation
│   └── util/             # Utility functions
└── pkg/                  # Public packages
    ├── analysis/         # PHP code analysis (tree-sitter)
    ├── indexer/          # Background file indexing
    ├── lsp/              # LSP-specific utilities
    └── store/            # SQLite storage layer
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for detailed documentation.

## Implementation Status

### Production Ready ✅
- Tree-sitter based PHP parsing with AST analysis
- LSP handlers for definition, references, implementations, rename, and code lens
- Symbol renaming (classes/interfaces/traits/enums) with reference updates
- Structured logging and error handling


### In Progress 🚧
- Code actions and quick fixes
- Execute command handlers
- Additional refactoring operations
- File operations (move/rename) with namespace refactoring
- Namespace rename

### Planned 📋
- Auto-completion for classes and methods
- Hover information
- Diagnostics and error detection
- Workspace symbols search
- Call hierarchy
- Type hierarchy

## Building

```bash
# Clone the repository
git clone https://github.com/viktorprogger/php-etymon.git
cd php-etymon

# Install dependencies
go mod download

# Build the server
make build
# or
go build -o bin/php-etymon ./cmd/php-etymon

# Install to GOPATH/bin
make install
```

## Testing

Run the basic functionality test:

```bash
go run test_basic.go
```

Expected output:
```
Using simple regex-based symbol extraction (tree-sitter disabled)
Testing PHP LSP basic functionality...
✓ Parsing successful
✓ Extracted 2 symbols
  - App\Models\User (class)
  - App\Models\User::getName (method)
✓ Symbol indexing successful
✓ Found definition: App\Models\User at test_temp.php:1
✓ Found 1 children of Model
All tests passed! PHP LSP server is working correctly.
```

## Usage with Editors

### VS Code
1. Install a generic LSP client extension
2. Configure the server path in your settings:
```json
{
  "php-etymon.server.path": "/path/to/php-etymon"
}
```

### Other Editors
The server communicates via stdio and follows the LSP 3.16 specification, making it compatible with any LSP-capable editor.

## Configuration

### Database

The server automatically creates a SQLite database in your system's cache directory:
- Linux: `~/.cache/php-etymon/PROJECT_ID/php-etymon.db`
- macOS: `~/Library/Caches/php-etymon/PROJECT_ID/php-etymon.db`
- Windows: `%LocalAppData%\php-etymon\PROJECT_ID\php-etymon.db`

You can override this via LSP initialization options:
```json
{
  "initializationOptions": {
    "dbPath": "/custom/path/to/php-etymon.db"
  }
}
```

### Environment Variables

**Logging:**
- `PHP_LSP_LOG_LEVEL` - Set log level: `debug`, `info`, `warn`, `error` (default: `info`)
- `PHP_LSP_LOG_FORMAT` - Set output format: `json`, `text` (default: `text`)

**Indexer:**
- `PHP_LSP_WORKERS` - Number of indexer workers (default: `4`)
- `PHP_LSP_BATCH_SIZE` - Batch size for indexing (default: `100`)
- `PHP_LSP_MAX_FILE_SIZE` - Max file size to index in bytes (default: unlimited)
- `PHP_LSP_SKIP_PATH_SUBSTRINGS` - Comma-separated paths to skip (e.g., `vendor,node_modules`)
- `PHP_LSP_STUB_PATHS` - Comma-separated read-only stub roots for stdlib/extension/package types (e.g., php-stubs directories); also settable as `stubPaths` initialization option
- `PHP_LSP_PROFILE` - Enable profiling (default: `false`)
- `PHP_LSP_INDEX_LOG` - Enable per-file index logging (default: `false`)

Example:
```bash
export PHP_LSP_LOG_LEVEL=debug
export PHP_LSP_WORKERS=8
php-etymon
```

## Development

### Quick Start

```bash
# Run tests
make test

# Run linters
make lint

# Generate coverage report
make coverage

# Clean build artifacts
make clean
```

### Project Structure

See [ARCHITECTURE.md](ARCHITECTURE.md) for detailed architecture documentation.

### Adding New Features

1. **New LSP Handlers**: Add handler methods to `Server` struct in `internal/server/`
2. **Analysis Features**: Add tree-sitter queries to `pkg/analysis/queries/`
3. **Storage Queries**: Add methods to `pkg/store/storage.go`

See [CONTRIBUTING.md](CONTRIBUTING.md) for detailed contribution guidelines.

## Dependencies

### Core
- `github.com/tliron/glsp` - LSP protocol implementation
- `github.com/tree-sitter/go-tree-sitter` - PHP parsing with tree-sitter
- `github.com/mattn/go-sqlite3` - SQLite database driver

### Standard Library
- `log/slog` - Structured logging
- `context` - Cancellation and timeouts
- `sync` - Concurrency primitives

## Contributing

Contributions are welcome! Please read [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

Main areas for contribution:
1. Additional LSP features (completion, hover, diagnostics)
2. Performance optimizations
3. Enhanced refactoring operations
4. Documentation improvements

## Documentation

- [ARCHITECTURE.md](ARCHITECTURE.md) - Detailed architecture documentation
- [CONTRIBUTING.md](CONTRIBUTING.md) - Contribution guidelines
- [REFACTORING_PROGRESS.md](REFACTORING_PROGRESS.md) - Refactoring progress tracking

## License

[Add your license here]

## Acknowledgments

Built with modern Go practices following clean architecture principles. Special thanks to the tree-sitter and glsp communities.
