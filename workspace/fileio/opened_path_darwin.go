package fileio

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// OpenedPath is where the object that f refers to is now, with links
// resolved.
func OpenedPath(f *os.File) (string, error) {
	var buf [unix.PathMax]byte
	if _, _, errno := unix.Syscall(unix.SYS_FCNTL, f.Fd(), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return "", &os.PathError{Op: "resolve opened path", Path: f.Name(), Err: errno}
	}
	n := bytes.IndexByte(buf[:], 0)
	if n < 0 {
		n = len(buf)
	}
	return string(buf[:n]), nil
}
