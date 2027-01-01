//go:build windows

package clipboard

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"crude/internal/logger"
)

var (
	user32   = syscall.MustLoadDLL("user32")
	kernel32 = syscall.MustLoadDLL("kernel32")

	openClipboard    = user32.MustFindProc("OpenClipboard")
	closeClipboard   = user32.MustFindProc("CloseClipboard")
	emptyClipboard   = user32.MustFindProc("EmptyClipboard")
	getClipboardData = user32.MustFindProc("GetClipboardData")
	setClipboardData = user32.MustFindProc("SetClipboardData")

	gLock   = kernel32.MustFindProc("GlobalLock")
	gUnlock = kernel32.MustFindProc("GlobalUnlock")
	gAlloc  = kernel32.MustFindProc("GlobalAlloc")
	gFree   = kernel32.MustFindProc("GlobalFree")
	memMove = kernel32.MustFindProc("RtlMoveMemory")
)

const (
	cFmtUnicodeText = uintptr(13)
	gmemMoveable    = uintptr(0x0002)
)

// SetClipboardData needs a non-null window owner after EmptyClipboard.
// A message-only window stays on the worker thread and cannot take focus.
func openClipboardWriter() (func(), error) {
	class, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		return nil, err
	}
	const messageOnly = ^uintptr(2) // HWND_MESSAGE (-3)
	window, _, err := user32.MustFindProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, messageOnly, 0, 0, 0)
	if window == 0 {
		return nil, fmt.Errorf("could not create the clipboard owner: %w", err)
	}
	destroy := user32.MustFindProc("DestroyWindow")
	if err := openClipboardWithRetry(window); err != nil {
		_, _, _ = destroy.Call(window)
		return nil, err
	}
	return func() { _, _, _ = closeClipboard.Call(); _, _, _ = destroy.Call(window) }, nil
}

func openClipboardWithRetry(owner uintptr) error {
	const maxRetries = 10
	for range maxRetries {
		r, _, _ := openClipboard.Call(owner)
		if r != 0 {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	logIf(func(lg *logger.Logger) { lg.Warn("CLIPBOARD", "open_retry_exhausted", "retries", maxRetries) })
	return fmt.Errorf("failed to open clipboard after retries")
}

func read(t Format) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_read", "format", t) })

	if t == FmtImage {
		return readImage()
	}
	if t != FmtText {
		logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_read_unsupported", "format", t) })
		return nil, errUnsupported
	}

	if err := openClipboardWithRetry(0); err != nil {
		return nil, err
	}
	defer func() { _, _, _ = closeClipboard.Call() }()

	return readText()
}

func readText() ([]byte, error) {
	hMem, _, _ := getClipboardData.Call(cFmtUnicodeText)
	if hMem == 0 {
		logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_read_no_data") })
		return nil, errUnavailable
	}

	p, _, _ := gLock.Call(hMem)
	if p == 0 {
		logIf(func(lg *logger.Logger) { lg.Warn("CLIPBOARD", "win_read_lock_failed") })
		return nil, errUnavailable
	}
	defer func() { _, _, _ = gUnlock.Call(hMem) }()

	const maxChars = 1 << 20
	var ptr *uint16
	*(*uintptr)(unsafe.Pointer(&ptr)) = p
	buf := unsafe.Slice(ptr, maxChars)

	n := 0
	for buf[n] != 0 {
		n++
	}

	result := []byte(string(utf16.Decode(buf[:n])))
	logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_read_ok", "chars", n, "bytes", len(result)) })
	return result, nil
}

func write(t Format, buf []byte) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if t != FmtText {
		logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_write_unsupported", "format", t) })
		return false, errUnsupported
	}

	closeWriter, err := openClipboardWriter()
	if err != nil {
		return false, err
	}
	defer closeWriter()

	r, _, err := emptyClipboard.Call()
	if r == 0 {
		logIf(func(lg *logger.Logger) { lg.Error("CLIPBOARD", "win_clear_failed", "error", err.Error()) })
		return false, fmt.Errorf("failed to clear clipboard: %w", err)
	}

	if len(buf) == 0 {
		logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_write_empty") })
		return true, nil
	}

	s, err := syscall.UTF16FromString(string(buf))
	if err != nil {
		logIf(func(lg *logger.Logger) { lg.Error("CLIPBOARD", "win_write_utf16_failed", "error", err.Error()) })
		return false, fmt.Errorf("failed to convert string: %w", err)
	}

	hMem, _, err := gAlloc.Call(gmemMoveable, uintptr(len(s)*2))
	if hMem == 0 {
		logIf(func(lg *logger.Logger) { lg.Error("CLIPBOARD", "win_write_alloc_failed", "error", err.Error()) })
		return false, fmt.Errorf("failed to alloc memory: %w", err)
	}

	p, _, err := gLock.Call(hMem)
	if p == 0 {
		_, _, _ = gFree.Call(hMem)
		logIf(func(lg *logger.Logger) { lg.Error("CLIPBOARD", "win_write_lock_failed", "error", err.Error()) })
		return false, fmt.Errorf("failed to lock memory: %w", err)
	}

	_, _, _ = memMove.Call(p, uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)*2))

	_, _, _ = gUnlock.Call(hMem)

	v, _, err := setClipboardData.Call(cFmtUnicodeText, hMem)
	if v == 0 {
		_, _, _ = gFree.Call(hMem)
		logIf(func(lg *logger.Logger) { lg.Error("CLIPBOARD", "win_write_set_failed", "error", err.Error()) })
		return false, fmt.Errorf("failed to set clipboard data: %w", err)
	}

	logIf(func(lg *logger.Logger) { lg.Debug("CLIPBOARD", "win_write_ok", "bytes", len(buf)) })
	return true, nil
}

// MissingTool returns "": Windows reads its clipboard without a helper tool.
func MissingTool() string { return "" }
