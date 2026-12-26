package analysis

/*
#include <stddef.h>

typedef void *(*etymon_malloc_fn)(size_t);
typedef void *(*etymon_calloc_fn)(size_t, size_t);
typedef void *(*etymon_realloc_fn)(void *, size_t);
typedef void (*etymon_free_fn)(void *);

extern void ts_set_allocator(
	etymon_malloc_fn new_malloc,
	etymon_calloc_fn new_calloc,
	etymon_realloc_fn new_realloc,
	etymon_free_fn new_free);

static void etymon_reset_tree_sitter_allocator(void) {
	ts_set_allocator(NULL, NULL, NULL, NULL);
}
*/
import "C"

// init reconfigures tree-sitter's PROCESS-GLOBAL allocator.
//
// go-tree-sitter installs C shims that call back into Go for every
// tree-sitter allocation. tree-sitter's own default (libc) allocator avoids
// those C->Go->C transitions. Package initialization runs after the imported
// go-tree-sitter init and before any parser, tree or query exists, so every
// object created through this package uses the same allocator for its whole
// life.
//
// This is not scoped to this package: it changes the allocator for every
// tree-sitter object in the process. Do not use pkg/analysis in a process
// that already created tree-sitter objects before this package initialized -
// tree-sitter requires one allocator per object for its whole lifetime.
// Embedders must import pkg/analysis (directly or transitively) before
// creating any tree-sitter object, or not import it at all. See the package
// documentation in doc.go.
func init() {
	C.etymon_reset_tree_sitter_allocator()
}
