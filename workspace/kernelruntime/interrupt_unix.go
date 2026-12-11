//go:build !windows

package kernelruntime

import "syscall"

// signalInterruptSupported reports that interrupt_mode "signal" can be honoured.
const signalInterruptSupported = true

// interruptProcessGroup sends SIGINT to the kernel's process group, as
// jupyter_client does for a kernel started in its own group.
func interruptProcessGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGINT)
}

// terminateProcessGroup sends SIGTERM to the kernel's process group.
func terminateProcessGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGTERM)
}
