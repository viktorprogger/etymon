// Package analysis provides PHP source analysis built on tree-sitter:
// symbol extraction, namespace/use resolution, PHPDoc references, and
// type inference.
//
// # Process-wide tree-sitter allocator
//
// Importing this package reconfigures tree-sitter's process-global
// allocator. go-tree-sitter installs C shims that call back into Go for
// every tree-sitter allocation; this package's init resets tree-sitter to
// its libc allocator so those C->Go->C transitions are avoided. The reset
// happens once, at package initialization, and affects every tree-sitter
// object in the process, not just the ones created here.
//
// Because the allocator is process-global, this package must not be used
// in a process that already created tree-sitter objects (parsers, trees,
// queries, languages, ...) before this package initialized: those objects
// were allocated with the previous allocator, and tree-sitter requires the
// same allocator for an object's whole lifetime. Mixing the two is
// undefined behavior.
//
// Embedders that use tree-sitter of their own must therefore ensure this
// package is imported (and thus initialized) before they create any
// tree-sitter object - typically by importing it from main or from the
// package that owns the tree-sitter setup, and by not creating tree-sitter
// objects in an earlier-initialized package. If an embedder cannot
// guarantee that ordering, it must not import this package into that
// process.
package analysis
