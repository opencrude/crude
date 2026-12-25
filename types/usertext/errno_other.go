//go:build !windows

package usertext

import (
	"errors"
	"syscall"
)

// IsDiskFull reports a disk space error from this host, including a wrapped one.
func IsDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
