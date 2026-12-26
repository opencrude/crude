package fileio

import (
	"os"
	"strconv"
)

// OpenedPath is where the object that f refers to is now, with links
// resolved. It needs /proc.
func OpenedPath(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
}
