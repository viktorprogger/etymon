package store

/*
#include <malloc.h>

static void malloc_trim_wrap() {
    malloc_trim(0);
}
*/
import "C"

func releaseMallocArenas() {
	C.malloc_trim_wrap()
}
