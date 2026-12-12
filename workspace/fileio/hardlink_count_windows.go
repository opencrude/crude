//go:build windows

package fileio

import (
	"os"

	"golang.org/x/sys/windows"
)

func hasMultipleHardlinks(path string, _ os.FileInfo) (bool, error) {
	file, err := OpenReadSharedDelete(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return false, err
	}
	return info.NumberOfLinks > 1, nil
}
