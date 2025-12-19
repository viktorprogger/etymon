# PHP LSP Server

A Language Server Protocol (LSP) implementation for PHP written in Go, providing code navigation features for PHP development.

## Features

- ✅ **Go to Definition** - Navigate to class, interface, and method definitions
- ✅ **Find References** - Locate all usages of symbols across the codebase
- ✅ **Find Implementations** - Find classes that implement interfaces
- ✅ **Background Indexing** - Concurrent indexing of PHP files
- ✅ **SQLite Storage** - Persistent symbol database for fast queries
- ✅ **Namespace Resolution** - Proper handling of PHP namespaces and use statements

## Architecture

The server is built with the following components:

- **Parser Layer** (`pkg/analysis/`) - Symbol extraction and parsing
- **Storage Layer** (`pkg/store/`) - SQLite database for symbol persistence
- **Indexer** (`pkg/indexer/`) - Background file processing and indexing
- **LSP Server** (`main.go`) - Protocol handlers and server implementation

## Current Implementation Status

### Working Features
- Full LSP server infrastructure using glsp library
- Regex-based symbol extraction (classes, methods, properties)
- SQLite storage with proper schema for symbols and relationships
- Concurrent background indexing with configurable workers
- LSP protocol handlers: definition, references, implementation
- Basic namespace and use statement resolution

### Known Limitations
- **Symbol Extraction**: Currently uses regex-based parsing instead of tree-sitter due to library compatibility issues. This works well for basic PHP syntax but may not handle complex edge cases.
- **Position Accuracy**: Symbol positions are approximate (line-based) rather than precise character ranges.
- **Advanced Features**: No support for completion, hover, or diagnostics yet.

### Future Enhancements
- Fix tree-sitter integration for accurate AST-based parsing
- Add completion and hover support
- Implement diagnostics and error checking
- Support for PHP 8+ features and syntax
- Performance optimizations for large codebases

## Building

```bash
# Clone the repository
git clone <repository-url>
cd php-lsp

# Install dependencies
go mod tidy

# Build the server
go build -o php-lsp-server .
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
  "php-lsp.server.path": "/path/to/php-lsp-server"
}
```

### Other Editors
The server communicates via stdio and follows the LSP 3.16 specification, making it compatible with any LSP-capable editor.

## Configuration

The server creates a `.php-lsp.db` file in the workspace root for symbol storage. This database is automatically updated when files are saved.

## Development

### Project Structure
```
php-lsp/
├── main.go                    # LSP server entry point
├── pkg/
│   ├── analysis/             # Symbol extraction and parsing
│   │   ├── parser.go         # Document parsing
│   │   ├── extractor.go      # Symbol extraction logic
│   │   └── simple_extractor.go # Regex-based fallback
│   ├── store/                # SQLite storage layer
│   │   ├── storage.go        # Database operations
│   │   └── schema.sql        # Database schema
│   └── indexer/              # Background indexing
│       └── indexer.go        # File processing and indexing
├── queries/                  # Tree-sitter queries (future use)
└── test/                     # Test files and samples
```

### Adding New Features

1. **New LSP Handlers**: Add handler functions to `main.go` and register them in the protocol handler
2. **Symbol Types**: Extend the regex patterns in `simple_extractor.go` or implement tree-sitter queries
3. **Storage Queries**: Add new methods to `pkg/store/storage.go` for database operations

## Dependencies

- `github.com/tliron/glsp` - LSP protocol implementation
- `github.com/mattn/go-sqlite3` - SQLite database driver
- `github.com/smacker/go-tree-sitter` - Tree-sitter bindings (future use)
- `github.com/tree-sitter/tree-sitter-php` - PHP grammar (future use)

## License

[Add your license here]

## Contributing

Contributions are welcome! The main areas for improvement are:

1. Fixing tree-sitter integration for accurate parsing
2. Adding more LSP features (completion, hover, diagnostics)
3. Performance optimizations
4. Support for more PHP language features

## Acknowledgments

This implementation follows the architecture outlined in the project instructions and demonstrates a working LSP server for PHP with modern Go practices.
