// The binding sets _POSIX_C_SOURCE. Request Darwin's malloc types before
// allocator.h includes the first system header.
#if defined(__APPLE__) && !defined(_DARWIN_C_SOURCE)
#define _DARWIN_C_SOURCE 1
#endif

#include "allocator.h"
#include "tree_sitter/api.h"

#include <stdio.h>

#if defined(__APPLE__)
#include <malloc/malloc.h>
#define block_size(ptr) malloc_size(ptr)
#elif defined(_WIN32)
#include <malloc.h>
#define block_size(ptr) _msize(ptr)
#elif defined(__FreeBSD__)
#include <malloc_np.h>
#define block_size(ptr) malloc_usable_size(ptr)
#else
#include <malloc.h>
#define block_size(ptr) malloc_usable_size(ptr)
#endif

// The bytes that this thread allocated less those that it freed.
static _Thread_local int64_t held;

static void *counted(void *ptr, size_t size) {
  if (ptr == NULL) {
    if (size == 0) return NULL;
    fprintf(stderr, "tree-sitter failed to allocate %zu bytes", size);
    abort();
  }
  held += (int64_t)block_size(ptr);
  return ptr;
}

static void *counted_malloc(size_t size) { return counted(malloc(size), size); }

static void *counted_calloc(size_t num, size_t size) { return counted(calloc(num, size), num * size); }

static void *counted_realloc(void *ptr, size_t size) {
  if (ptr != NULL) held -= (int64_t)block_size(ptr);
  return counted(realloc(ptr, size), size);
}

static void counted_free(void *ptr) {
  if (ptr != NULL) held -= (int64_t)block_size(ptr);
  free(ptr);
}

void count_allocations(void) { ts_set_allocator(counted_malloc, counted_calloc, counted_realloc, counted_free); }

int64_t held_bytes(void) { return held; }
