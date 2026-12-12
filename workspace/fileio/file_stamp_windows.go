package fileio

import (
	"os"

	"golang.org/x/sys/windows"
)

func statFileChangeTime(path string) (os.FileInfo, int64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, 0, err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	changed, err := fileChangeTime(file)
	// Match Unix stamp units. FILETIME counts 100 ns ticks since 1601.
	ft := windows.Filetime{LowDateTime: uint32(changed), HighDateTime: uint32(changed >> 32)}
	return info, ft.Nanoseconds(), err
}
