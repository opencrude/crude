//go:build !windows

package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func walkCoreWatch(root string, visit fs.WalkDirFunc) error {
	return filepath.WalkDir(root, visit)
}

// A denial alone is not evidence that a branch disappeared.
func watchEntryError(path string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		if _, now := os.Lstat(path); errors.Is(now, fs.ErrNotExist) {
			return now
		}
	}
	return err
}
