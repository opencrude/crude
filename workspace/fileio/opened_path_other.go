//go:build !windows && !linux && !darwin

package fileio

import (
	"errors"
	"os"
)

// OpenedPath is not available on this system.
func OpenedPath(*os.File) (string, error) { return "", errors.ErrUnsupported }
