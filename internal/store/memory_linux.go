package store

/*
#include <malloc.h>

static void malloc_trim_wrap() {
#ifdef __GLIBC__
    malloc_trim(0);
#endif
}
*/
import "C"

func releaseMallocArenas() {
	C.malloc_trim_wrap()
}
