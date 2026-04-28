package store

/*
#include <sqlite3.h>
*/
import "C"

// ReleaseMemory asks SQLite to release its page cache and (on Linux) tells
// glibc to return unused heap arena pages to the OS. Call this after large
// batch operations (full reindex, startup scan) to avoid multi-GB RSS sitting
// idle in swap.
func ReleaseMemory() {
	C.sqlite3_release_memory(-1)
	releaseMallocArenas()
}
