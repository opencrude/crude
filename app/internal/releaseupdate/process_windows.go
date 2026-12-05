//go:build windows

package releaseupdate

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// hiddenProcAttr runs a helper, such as the update installer, without a
// console window of its own.
func hiddenProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
}
