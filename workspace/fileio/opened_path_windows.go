package fileio

import (
	"os"

	"golang.org/x/sys/windows"
)

// OpenedPath is where the object that f refers to is now, with links,
// junctions and short names resolved.
func OpenedPath(f *os.File) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", &os.PathError{Op: "resolve opened path", Path: f.Name(), Err: err}
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}
