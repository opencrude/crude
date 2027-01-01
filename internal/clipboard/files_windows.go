//go:build windows

package clipboard

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CF_HDROP is the native shell file list. Its DROPFILES header has the same
// size on Win32 and Win64. Let the shell read both ANSI and Unicode lists.
const fileListFormat = uintptr(15)

var queryFile = windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryFileW")
var clipboardSequence = user32.MustFindProc("GetClipboardSequenceNumber")

// ReadFiles reads file references only. The sequence identifies this exact
// copy, so re-copying the same paths in Explorer cannot revive a Crude cut.
func ReadFiles() ([]string, uint32, error) {
	lock.Lock()
	defer lock.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := openClipboardWithRetry(0); err != nil {
		return nil, 0, err
	}
	defer func() { _, _, _ = closeClipboard.Call() }()
	h, _, _ := getClipboardData.Call(fileListFormat)
	if h == 0 {
		return nil, 0, nil
	}
	paths, err := fileListPaths(h)
	seq, _, _ := clipboardSequence.Call()
	return paths, uint32(seq), err
}

func fileListPaths(h uintptr) ([]string, error) {
	n, _, _ := queryFile.Call(h, 0xffffffff, 0, 0)
	if n == 0 || n > 128 {
		return nil, errors.New("copy between 1 and 128 files")
	}
	var paths []string
	size := 0
	for i := range n {
		count, _, _ := queryFile.Call(h, i, 0, 0)
		if count == 0 || count > 32767 {
			return nil, errUnavailable
		}
		buf := make([]uint16, count+1)
		read, _, _ := queryFile.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), count+1)
		if read != count {
			return nil, errUnavailable
		}
		path := syscall.UTF16ToString(buf)
		size += len(path)
		if size > 128<<10 || !filepath.IsAbs(path) {
			return nil, errUnavailable
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func fileListHandle(paths []string) (uintptr, error) {
	if len(paths) == 0 || len(paths) > 128 {
		return 0, errors.New("copy between 1 and 128 files")
	}
	data := make([]uint16, 10)
	data[0], data[8] = 20, 1 // offset to the array and fWide
	total := 0
	for _, path := range paths {
		total += len(path)
		if total > 128<<10 || !filepath.IsAbs(path) || !utf8.ValidString(path) {
			return 0, errUnsupported
		}
		name, err := syscall.UTF16FromString(path)
		if err != nil || len(name) > 32768 {
			return 0, errUnsupported
		}
		data = append(data, name...)
	}
	data = append(data, 0)
	size := uintptr(2 * len(data))
	h, _, err := gAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return 0, err
	}
	dest, _, err := gLock.Call(h)
	if dest == 0 {
		_, _, _ = gFree.Call(h)
		return 0, err
	}
	_, _, _ = memMove.Call(dest, uintptr(unsafe.Pointer(&data[0])), size)
	_, _, _ = gUnlock.Call(h)
	return h, nil
}

// WriteFiles publishes a copy for desktop file managers. Crude's own Cut
// stays a reviewed workspace move, never a request for outside deletion.
func WriteFiles(paths []string) (uint32, error) {
	lock.Lock()
	defer lock.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	h, err := fileListHandle(paths)
	if err != nil {
		return 0, err
	}
	defer func() {
		if h != 0 {
			_, _, _ = gFree.Call(h)
		}
	}()
	closeWriter, err := openClipboardWriter()
	if err != nil {
		return 0, err
	}
	defer closeWriter()
	if ok, _, err := emptyClipboard.Call(); ok == 0 {
		return 0, fmt.Errorf("could not clear the clipboard: %w", err)
	}
	if ok, _, err := setClipboardData.Call(fileListFormat, h); ok == 0 {
		return 0, fmt.Errorf("could not copy the files: %w", err)
	}
	h = 0 // Windows owns the handle now.
	seq, _, _ := clipboardSequence.Call()
	return uint32(seq), nil
}
