# Contributing to PHP Etymon

Thank you for your interest in contributing to php-etymon! This document provides guidelines and instructions for contributing to the project.

## Table of Contents

- [Code of Conduct](#code-of-conduct)
- [Getting Started](#getting-started)
- [Development Setup](#development-setup)
- [Project Structure](#project-structure)
- [Making Changes](#making-changes)
- [Testing](#testing)
- [Code Style](#code-style)
- [Submitting Changes](#submitting-changes)
- [Reporting Issues](#reporting-issues)

## Code of Conduct

This project adheres to a code of conduct that all contributors are expected to follow. Please be respectful and constructive in all interactions.

## Getting Started

### Prerequisites

- Go 1.26 or later
- Git
- A PHP project for testing (optional)

### Fork and Clone

1. Fork the repository on GitHub
2. Clone your fork locally:
   ```bash
   git clone https://github.com/YOUR_USERNAME/etymon.git
   cd etymon
   ```
3. Add the upstream repository:
   ```bash
   git remote add upstream https://github.com/viktorprogger/etymon.git
   ```

## Development Setup

### Install Dependencies

```bash
go mod download
```

### Build the Project

```bash
make build
# or
go build -o bin/php-etymon ./cmd/php-etymon
```

### Run Tests

```bash
make test
# or
go test -v ./...
```

### Run Linters

```bash
make lint
# or
golangci-lint run
```

## Project Structure

```
php-etymon/
├── cmd/php-etymon/       # Main entry point
├── internal/             # Private packages
│   ├── config/           # Configuration management
│   ├── errors/           # Error types
│   ├── indexer/          # File indexing
│   ├── logger/           # Structured logging
│   ├── lsp/              # LSP utilities
│   ├── server/           # LSP server implementation
│   ├── store/            # Storage layer
│   └── util/             # Utilities
├── pkg/                  # Public packages
│   └── analysis/         # PHP code analysis
└── test/                 # Integration tests
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for detailed architecture documentation.

## Making Changes

### Branch Naming

Create a descriptive branch for your changes:

- `feature/add-completion` - New features
- `fix/rename-bug` - Bug fixes
- `refactor/extract-fileops` - Refactoring
- `docs/update-readme` - Documentation
- `test/add-rename-tests` - Tests

### Commit Messages

Write clear, descriptive commit messages:

```
Short summary (50 chars or less)

More detailed explanation if needed. Wrap at 72 characters.

- Bullet points are okay
- Use present tense ("Add feature" not "Added feature")
- Reference issues: Fixes #123
```

### Code Organization

#### Adding New LSP Features

1. Add handler method to `Server` struct in `internal/server/`
2. Implement handler in appropriate file:
   - `textdocument.go` - Text document operations
   - `workspace.go` - Workspace operations
   - `rename.go` - Rename operations
3. Register handler in `CreateHandler()` method
4. Add tests

Example:
```go
// In internal/server/textdocument.go
func (s *Server) HandleCompletion(ctx *glsp.Context, params *protocol.CompletionParams) (any, error) {
    // Implementation
}

// In internal/server/handlers.go
func (s *Server) CreateHandler() protocol.Handler {
    return protocol.Handler{
        // ...
        TextDocumentCompletion: s.HandleCompletion,
    }
}
```

#### Adding Analysis Features

1. Add tree-sitter query to `pkg/analysis/queries/`
2. Implement extraction in `pkg/analysis/extractor.go`
3. Update storage schema if needed in `internal/store/storage.go`
4. Add tests with fixtures in `pkg/analysis/*_test.go`

### Environment Variables

When adding configuration options:

1. Add to `Config` struct in `internal/config/config.go`
2. Add parsing function (e.g., `parseNewOption()`)
3. Document in `ARCHITECTURE.md` and `README.md`
4. Use prefix `PHP_LSP_` for all environment variables

## Testing

### Writing Tests

- Use table-driven tests for multiple scenarios
- Place tests in `*_test.go` files next to the code
- Use `testdata/` directories for fixtures
- Test both success and error cases

Example:
```go
func TestSymbolExtraction(t *testing.T) {
    tests := []struct {
        name     string
        input    string
        expected []Symbol
    }{
        {
            name:     "simple class",
            input:    "<?php class Foo {}",
            expected: []Symbol{{Name: "Foo", Kind: "class"}},
        },
        // More test cases...
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            result := ExtractSymbols([]byte(tt.input))
            if !reflect.DeepEqual(result, tt.expected) {
                t.Errorf("got %v, want %v", result, tt.expected)
            }
        })
    }
}
```

### Running Tests

```bash
# Run all tests
make test

# Run specific package tests
go test -v ./pkg/analysis/...

# Run with coverage
make coverage

# Run specific test
go test -v -run TestSymbolExtraction ./pkg/analysis/
```

### Integration Tests

Integration tests should:
- Test end-to-end LSP protocol flows
- Use real PHP files in `testdata/`
- Clean up resources (temp files, DB connections)

## Code Style

### Go Style Guide

Follow the [Effective Go](https://golang.org/doc/effective_go.html) guidelines and:

- Use `gofmt` for formatting (automatic with most editors)
- Use meaningful variable names
- Keep functions focused and small
- Add comments for exported functions and types
- Use structured logging with contextual fields

### Documentation

- Add godoc comments for all exported types and functions
- Include usage examples in package documentation
- Update ARCHITECTURE.md for significant changes
- Update README.md for user-facing changes

Example godoc:
```go
// ExtractSymbols parses PHP source code and extracts all symbol definitions.
// It returns a slice of Symbol structs containing name, kind, and position.
//
// Example:
//
//	symbols, err := ExtractSymbols([]byte("<?php class Foo {}"))
//	if err != nil {
//	    return err
//	}
//	fmt.Println(symbols[0].Name) // "Foo"
func ExtractSymbols(content []byte) ([]Symbol, error) {
    // Implementation
}
```

### Error Handling

- Use typed errors from `internal/errors/` package
- Wrap errors with operation context
- Log errors with structured fields
- Return errors, don't just log them

Example:
```go
func processFile(path string) error {
    content, err := os.ReadFile(path)
    if err != nil {
        return errors.Wrap("processFile", fmt.Errorf("%w: %v", errors.ErrFileRead, err))
    }
    
    logger.Debug("processing file", "path", path, "size", len(content))
    // Process...
    
    return nil
}
```

### Logging

Use structured logging with appropriate levels:

```go
logger.Debug("detailed info for debugging", "key", value)
logger.Info("important events", "operation", "indexing")
logger.Warn("recoverable issues", "file", path, "error", err)
logger.Error("serious errors", "operation", "failed", "error", err)
```

## Submitting Changes

### Before Submitting

1. **Run tests**: `make test`
2. **Run linters**: `make lint`
3. **Update documentation**: Update relevant docs
4. **Test manually**: Test with a real PHP project
5. **Commit changes**: Follow commit message guidelines

### Pull Request Process

1. **Update your branch**:
   ```bash
   git fetch upstream
   git rebase upstream/main
   ```

2. **Push to your fork**:
   ```bash
   git push origin your-branch-name
   ```

3. **Create Pull Request**:
   - Go to GitHub and create a PR
   - Fill out the PR template
   - Link related issues
   - Add screenshots/examples if applicable

4. **Code Review**:
   - Address review comments
   - Push additional commits
   - Keep discussion focused and constructive

5. **Merge**:
   - Maintainer will merge when approved
   - Delete your branch after merge

### Pull Request Template

```markdown
## Description
Brief description of changes

## Related Issues
Fixes #123

## Changes Made
- Added feature X
- Fixed bug Y
- Updated documentation

## Testing
- [ ] Unit tests added/updated
- [ ] Integration tests added/updated
- [ ] Manually tested with PHP project

## Checklist
- [ ] Tests pass locally
- [ ] Linters pass
- [ ] Documentation updated
- [ ] CHANGELOG.md updated (if applicable)
```

## Reporting Issues

### Bug Reports

Include:
- PHP Etymon version
- Go version
- Operating system
- Steps to reproduce
- Expected vs actual behavior
- Relevant logs (with `PHP_LSP_LOG_LEVEL=debug`)

### Feature Requests

Include:
- Use case description
- Proposed solution
- Alternative solutions considered
- Impact on existing functionality

### Questions

For questions:
- Check existing documentation
- Search existing issues
- Provide context about what you're trying to achieve

## Development Tips

### Debugging

1. **Enable debug logging**:
   ```bash
   export PHP_LSP_LOG_LEVEL=debug
   export PHP_LSP_LOG_FORMAT=text
   ```

2. **Use VS Code debugging**:
   - Set breakpoints in Go code
   - Launch with debugger attached
   - Step through LSP requests

3. **Test with minimal PHP project**:
   - Create small test case
   - Reproduce issue in isolation
   - Add as test case

### Performance Profiling

The standalone profiling command writes CPU and heap profiles for a complete index run:

```bash
go run ./cmd/profile-index --root /path/to/php-project --cpu cpu.prof --mem mem.prof
go tool pprof cpu.prof
```

### Database Inspection

```bash
sqlite3 ~/.cache/php-etymon/PROJECT_ID/php-etymon.db
.tables
.schema symbols
SELECT * FROM symbols LIMIT 10;
```

## Getting Help

- **Documentation**: Read [ARCHITECTURE.md](ARCHITECTURE.md) and [README.md](README.md)
- **Issues**: Search existing issues on GitHub
- **Discussions**: Start a discussion for questions
- **Code**: Read the code - it's well-documented!

## License

By contributing, you agree that your contributions will be licensed under the [GNU Affero General Public License, version 3 or any later version](LICENSE).

## Recognition

Contributors will be recognized in:
- CHANGELOG.md for significant contributions
- GitHub contributors page
- Release notes

Thank you for contributing to php-etymon! 🎉
