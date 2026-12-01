//go:build !windows

package fileio

import "os"

func replaceFile(from, to string, _ func() error) error { return os.Rename(from, to) }

func syncParentDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
