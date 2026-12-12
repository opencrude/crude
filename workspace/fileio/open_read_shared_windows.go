package fileio

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// OpenReadSharedDelete permits a concurrent rename or deletion during a read.
// Callers that need a stable source must verify its identity after reading.
func OpenReadSharedDelete(path string) (*os.File, error) {
	return openSharedDelete(path, windows.GENERIC_READ, windows.FILE_ATTRIBUTE_NORMAL)
}

// ReadFileSharedDelete reads a whole file without blocking a concurrent
// rename or deletion. Background readers (search, the text index) use it so
// compatible atomic saves can replace a file while Crude reads its old image.
func ReadFileSharedDelete(path string) ([]byte, error) {
	f, err := OpenReadSharedDelete(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	// Size the buffer from the file, as os.ReadFile does, so a dense
	// search does not grow it step by step.
	size := 512
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil {
		if length := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow); length > 0 && length < 1<<30 {
			size = int(length) + 1
		}
	}
	data := make([]byte, 0, size)
	for {
		n, err := f.Read(data[len(data):cap(data)])
		data = data[:len(data)+n]
		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return data, err
		}
		if len(data) == cap(data) {
			data = append(data, 0)[:len(data)]
		}
	}
}

// OpenDirectorySharedDelete permits a directory scan to coexist with renames
// and deletion. Windows requires backup semantics to open a directory.
func OpenDirectorySharedDelete(path string) (*os.File, error) {
	return openSharedDelete(path, windows.GENERIC_READ, windows.FILE_FLAG_BACKUP_SEMANTICS)
}

func openSharedDelete(path string, access, flags uint32) (*os.File, error) {
	handle, err := openSharedDeleteHandle(path, access, flags)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func openSharedDeleteHandle(path string, access, flags uint32) (windows.Handle, error) {
	full := path
	if len(path) >= 248 {
		var err error
		full, err = windowsFullPath(path)
		if err != nil {
			return 0, &os.PathError{Op: "open", Path: path, Err: err}
		}
	}
	name, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return handle, nil
}

// ReadPrefixSharedDelete fills buf up to EOF without blocking a rename. A
// bounded sequential scan does not need an os.File or a runtime poller.
func ReadPrefixSharedDelete(path string, buf []byte) (n int, err error) {
	h, err := openSharedDeleteHandle(path, windows.GENERIC_READ, windows.FILE_ATTRIBUTE_NORMAL)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := windows.CloseHandle(h); closeErr != nil && err == nil {
			err = &os.PathError{Op: "close", Path: path, Err: closeErr}
		}
	}()
	for n < len(buf) {
		var read uint32
		err := windows.ReadFile(h, buf[n:], &read, nil)
		n += int(read)
		if err != nil && err != windows.ERROR_HANDLE_EOF {
			return n, &os.PathError{Op: "read", Path: path, Err: err}
		}
		if read == 0 {
			break
		}
	}
	return n, nil
}
