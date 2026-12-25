package usertext

import (
	"errors"
	"syscall"
)

// Windows error numbers for a full disk.
const (
	errorHandleDiskFull syscall.Errno = 39
	errorDiskFull       syscall.Errno = 112
)

// IsDiskFull reports a disk space error from this host, including a wrapped one.
func IsDiskFull(err error) bool {
	return errors.Is(err, errorDiskFull) || errors.Is(err, errorHandleDiskFull)
}
