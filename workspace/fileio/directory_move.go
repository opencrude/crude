package fileio

import (
	"fmt"
	"path/filepath"
)

// RenameNoReplace publishes a file, link or directory with the platform's
// exclusive rename primitive. The caller owns identity checks, the mutation
// lease and any durability requirement. Unsupported systems return an error.
func RenameNoReplace(from, to string) error { return moveDirectoryNoReplace(from, to) }

// MoveDirectoryNoReplace atomically moves a directory without ever replacing
// an existing destination. Callers own identity checks and the mutation lease.
// WriteCommitted distinguishes a completed move followed by a durability error.
func MoveDirectoryNoReplace(from, to string) error {
	if err := RenameNoReplace(from, to); err != nil {
		return err
	}
	for _, parent := range []string{filepath.Dir(to), filepath.Dir(from)} {
		if err := syncParentDirectory(parent); err != nil {
			return committedWriteError{err: fmt.Errorf("directory moved; sync %s: %w", parent, err)}
		}
	}
	return nil
}
