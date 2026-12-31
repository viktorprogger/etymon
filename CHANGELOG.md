# Changelog

## 0.4.0

### Added

- Added an end-to-end PHP type-inference pipeline with normalized types, expression and
  member resolution, generic/template propagation, PHPDoc signature extraction,
  cross-file index resolution, and bounded DNF/intersection/substitution analysis.
  Overflowing type expressions degrade conservatively to `unknown`.
- Added open-document warnings for overflowing PHPDoc type expressions, resolved in the
  namespace block containing each type span and refreshed when documents are saved.
- Added recovery for PHPStorm stub declarations whose names are PHP reserved keywords
  (for example `class object`, `function clone`, and `interface iterable`).
- Added canonical PHP name resolution, declaration-existence function lookup, persisted
  enum interface implementations, and shared resolution behavior across analysis,
  storage, references, and rename.
- Added rename support for global variables and references for promoted by-reference
  properties.
- Added AGPL-3.0-or-later licensing artifacts and aligned build and release documentation
  with the current repository layout.

### Changed

- Updated the persisted index format to version 37. Existing indexes are recreated
  automatically when the format changes.
- Removed the unsupported `initializationOptions.workspaceRoots` option. Workspace
  roots come from the standard LSP `workspaceFolders` parameter and default to the root
  path.

### Fixed

- Fixed live-synchronization and indexing lifecycle races: scoped dependency
  invalidation, scheduler close and shutdown handling, stale Pass 2 task rejection,
  pre-change declaration retention across sync barriers, and queue target recomputation
  after pending edits.
- Fixed file-watcher setup so directory watches are installed before scanning entries,
  preventing files created or moved into a new directory from being missed.
- Fixed name resolution across namespaces, `use const` aliases, declaration names
  hidden by use aliases, qualified names, template and ancestor method ownership,
  recovered method scopes and `$this` owners, and deterministic nested workspace root
  selection.
- Fixed PHPDoc parsing and references: unified parsing, restored legacy parameter and
  shape usages, restricted scanning to real PHP comments, rejected variable PHPDoc
  types, and preserved by-reference parameter key normalization.
- Fixed parser recovery for flexible heredoc continuations and persisted enum interface
  implementations.
- Fixed diagnostics recomputation on save and per-span namespace context so stale
  complexity warnings are cleared and aliases do not leak across namespaces.
- Fixed rename cancellation and dismissed rename dialogs leaving files unchanged, and
  preserved promoted by-reference property references and rename edits.
- Fixed initial and `ReindexAll` semantic parity, shared-root removal during an initial
  scan, per-folder manager use of a configured `dbPath`, and URI handling for reserved
  characters, `file://` authorities, and Windows paths.

### Performance

- Reduced initial indexing and analysis cost with retained and spilled Pass 1 metadata,
  batched and overlapped Pass 2 commits, skipped safe or zero-usage Pass 2 work,
  parallel SQLite index builds, faster snapshot member lookups, fused dependency and
  function-call scans, cached namespace contexts, numeric tree-sitter node IDs, and
  reduced traversal, extraction, and type-inference CPU.

### Tooling

- Added changed-code linting, cleared baseline `staticcheck` findings, stabilized tests
  for Windows and Go 1.26 formatting, and authenticated llvm-mingw lookups in test and
  release workflows.
