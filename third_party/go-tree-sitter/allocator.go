package tree_sitter

/*
#cgo CFLAGS: -Iinclude -Isrc -std=c11 -D_POSIX_C_SOURCE=200112L -D_DEFAULT_SOURCE
#include <tree_sitter/api.h>
#include "allocator.h"
*/
import "C"

import "unsafe"

func init() { C.count_allocations() }

// HeldBytes is what the library allocated on the current thread, less what it
// freed there. The difference between two calls is the memory that a parse
// takes: call it before the parse and from its progress callback, on a
// goroutine that is locked to its thread.
func HeldBytes() int64 { return int64(C.held_bytes()) }

// go_free frees what the library returned to a caller, or what this package
// allocated for it.
func go_free(ptr unsafe.Pointer) { C.free(ptr) }
