//go:build !linux && !darwin && !windows

package fileio

import "errors"

func moveDirectoryNoReplace(string, string) error {
	return errors.ErrUnsupported
}
