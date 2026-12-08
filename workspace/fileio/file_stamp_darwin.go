package fileio

import (
	"os"
	"syscall"
)

func statFileChangeTime(path string) (os.FileInfo, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	return info, info.Sys().(*syscall.Stat_t).Ctimespec.Nano(), nil
}
