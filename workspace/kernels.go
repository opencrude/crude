package workspace

import (
	"fmt"

	"crude/internal/network"
	"crude/workspace/kernelruntime"
)

// newKernelService returns the notebook kernel service of a workspace. It
// starts no process until a notebook asks for a kernel.
func newKernelService(lg Logger, route *network.Route) *kernelruntime.Service {
	opts := kernelruntime.Options{Route: route}
	if lg != nil {
		opts.Logf = func(format string, args ...any) {
			lg.Debug("KERNEL", "kernel_runtime", "detail", fmt.Sprintf(format, args...))
		}
	}
	return kernelruntime.New(opts)
}
