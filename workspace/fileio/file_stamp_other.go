//go:build !linux && !darwin && !windows

package fileio

import "os"

func statFileChangeTime(path string) (os.FileInfo, int64, error) {
	info, err := os.Stat(path)
	return info, 0, err
}
