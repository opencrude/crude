package fileio

import "golang.org/x/sys/windows"

func moveDirectoryNoReplace(from, to string) error {
	sourcePath, err := windowsFullPath(from)
	if err != nil {
		return err
	}
	targetPath, err := windowsFullPath(to)
	if err != nil {
		return err
	}
	source, err := windows.UTF16PtrFromString(sourcePath)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_WRITE_THROUGH)
}
