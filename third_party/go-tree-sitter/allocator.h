#include <stdint.h>
#include <stdlib.h>

// count_allocations makes the library count what it allocates.
void count_allocations(void);

// held_bytes returns the bytes that the library allocated on this thread less
// those that it freed there.
int64_t held_bytes(void);
