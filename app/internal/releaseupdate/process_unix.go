//go:build !windows

package releaseupdate

import "syscall"

// hiddenProcAttr needs nothing on this system: helpers have no window.
func hiddenProcAttr() *syscall.SysProcAttr { return nil }
