//go:build windows

package kernelruntime

import "errors"

// signalInterruptSupported is false: Windows has no SIGINT for a process
// group. jupyter_client passes a shared interrupt event handle to the kernel
// instead; this package uses interrupt_request on the control channel for
// every kernel, which ipykernel and most kernels with protocol 5.3 or later
// support. A kernel that only accepts the event handle cannot be interrupted.
const signalInterruptSupported = false

func interruptProcessGroup(int) error {
	return errors.New("signal interrupts are not available on Windows")
}

// terminateProcessGroup is not available on Windows; a kernel that ignores
// shutdown_request is ended with its job.
func terminateProcessGroup(int) error {
	return errors.New("SIGTERM is not available on Windows")
}
