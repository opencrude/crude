package workspace

import (
	"fmt"

	"crude/workspace/kernelruntime"
)

// newKernelService returns the notebook kernel service of a workspace. It
// starts no process until a notebook asks for a kernel.
func newKernelService(lg Logger) *kernelruntime.Service {
	opts := kernelruntime.Options{}
	if lg != nil {
		opts.Logf = func(format string, args ...any) {
			lg.Debug("KERNEL", "kernel_runtime", "detail", fmt.Sprintf(format, args...))
		}
	}
	return kernelruntime.New(opts)
}
