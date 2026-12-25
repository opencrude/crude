package tree_sitter

/*
#cgo CFLAGS: -Iinclude -Isrc -std=c11 -D_POSIX_C_SOURCE=200112L -D_DEFAULT_SOURCE
#include <tree_sitter/api.h>
// Go does not see a change in src: it does not hash nested C includes. Note the
// change here too, or builds keep the old library.
// - upstream 9ad096ef: reset cancels pending subtree balancing
// - stack__iter limits all the paths that it follows
// - a scanner state that is too large is dropped, not fatal
// - the search for a token after an error checks the deadline, with its own
//   count, so the parse loop keeps its upstream callback rhythm
// - node reuse does not repeat an empty search for a pending subtree
#include "lib.c" // <- This is needed to build the C library from the C source code, but cannot be included in files that have other declarations.
*/
import "C"
