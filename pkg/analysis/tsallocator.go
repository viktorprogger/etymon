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

func init() {
	// go-tree-sitter installs C shims that call back into Go for every
	// tree-sitter allocation. tree-sitter's own default (libc) allocator
	// avoids those C->Go->C transitions. Package initialization runs after
	// the imported go-tree-sitter init and before any parser, tree or query
	// exists, so every object uses the same allocator for its whole life.
	C.etymon_reset_tree_sitter_allocator()
}
