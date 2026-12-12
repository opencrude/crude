//go:build !windows

package fileio

import "os"

func removeAtomicStage(path string, _ os.FileInfo) error { return os.Remove(path) }

func replaceFile(from, to string, recheck func() error) error {
	if err := checkAtomicPrecondition(recheck); err != nil {
		return err
	}
	return os.Rename(from, to)
}

func syncParentDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
