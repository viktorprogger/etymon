# Task: Fix Brittle Interface Detection in BuildCodeLens

## Problem

In `internal/lsp/codelens.go:62`, the code uses a name-based heuristic to skip the "implements" lens for interface methods:

```go
if !strings.Contains(sym.ParentName, "Interface") {
```

This is incorrect in both directions:
- **False negative**: A class named `InterfaceMapper` will have the lens skipped even though it is a class, not an interface.
- **False positive**: An interface named `IFoo` or `Serializable` does not contain "Interface" in its name, so the lens will be processed even though it should be skipped.

The check must use actual type information from the indexer, not the symbol name.

## Where to look

- **Bug location**: `internal/lsp/codelens.go`, function `BuildCodeLens`, around line 60.
- **Indexer API**: `internal/indexer/indexer.go` — look for methods like `FindSymbolByName`, `FindSymbolsByFile`, or similar that return a symbol with a `Kind` field.
- **Symbol kinds**: `internal/store/storage.go` or `pkg/analysis/` — the `Kind` field values (e.g., `"interface"`, `"class"`, `"trait"`).

## Solution

Replace the `strings.Contains` check with an indexer lookup:

1. Look up the parent symbol by name using the indexer (e.g., `idx.FindSymbolByName(sym.ParentName)` or equivalent).
2. Check if the returned symbol's `Kind` is `"interface"`.
3. If the parent is an interface, skip the "implements" lens (same behavior as today, but correct).
4. If the lookup fails or returns nil, fall through — do not add the lens to be safe.

## Testing rules

- When you find a bug (or a bug was reported), first reproduce it with a test. Then fix the bug.
- Tests must always be green. Run them after finishing edits.
- Always test all available edge cases with all positive and negative scenarios.

## Fix command

```
cd /home/viktor/projects/viktorprogger/php-lsp && go test ./internal/lsp/... ./internal/server/...
```
