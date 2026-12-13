// Package winaccess handles interactive, local access failures before a shell
// attaches. Windows, not Crude, owns permission changes and any UAC prompt.
package winaccess

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Retry offers the Windows Security page for the exact failed local resource.
// A positive result authorizes only another attempt at the original operation.
func Retry(root string, err error) bool {
	if err == nil {
		return false
	}
	var mode uint32
	if windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) != nil {
		return false
	}
	return review(root, err, ask, properties)
}

func review(root string, err error, prompt func(string, uint32) int32, open func(string) bool) bool {
	if !errors.Is(err, os.ErrPermission) || !filepath.IsAbs(root) || strings.HasPrefix(root, `\\`) {
		return false
	}
	path := root
	if pe, ok := errors.AsType[*os.PathError](err); ok {
		relative, e := filepath.Rel(root, pe.Path)
		if e != nil || !filepath.IsLocal(relative) {
			return false
		}
		path = filepath.Clean(pe.Path)
	}
	// A failed create names a file that does not exist. Show its nearest
	// existing parent, never a broader folder outside this profile.
	for !strings.EqualFold(path, root) {
		if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
			break
		}
		path = filepath.Dir(path)
	}
	const yes, retry = 6, 4
	if prompt("Crude cannot access:\n\n"+path+"\n\nOpen Windows Security settings for this item?", windows.MB_YESNO) != yes {
		return false
	}
	detail := "In Properties, check that your account owns this item and can read and write it."
	if !open(path) {
		detail = "Open Properties > Security in File Explorer. Check that your account can read and write this item."
	}
	return prompt(path+"\n\n"+detail+"\nSelect Retry after you check access.", windows.MB_RETRYCANCEL) == retry
}

func ask(text string, buttons uint32) int32 {
	msg, e := windows.UTF16PtrFromString(text)
	if e != nil {
		return 0
	}
	title, _ := windows.UTF16PtrFromString("Crude needs access")
	choice, _ := windows.MessageBox(0, msg, title, buttons|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2)
	return choice
}

func properties(path string) bool {
	proc := windows.NewLazySystemDLL("shell32.dll").NewProc("SHObjectProperties")
	name, e := windows.UTF16PtrFromString(path)
	if e != nil || proc.Find() != nil {
		return false
	}
	page, _ := windows.UTF16PtrFromString("Security")
	const shopFilePath = 2
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(1)) {
		return false
	}
	defer windows.CoUninitialize()
	ok, _, _ := proc.Call(0, shopFilePath, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(page)))
	return ok != 0
}
