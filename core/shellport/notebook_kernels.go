package shellport

import (
	"context"

	"crude/workspace/kernelruntime"
)

// NotebookKernels is the optional, blocking Jupyter kernel service of the
// workspace core. Kernels belong to the core: closing a notebook tab leaves
// its kernel running, and a shell finds it again with ListKernels. Call every
// method from a worker, never from the UI update or paint path.
type NotebookKernels interface {
	// KernelSpecs lists available specifications after an optional source change.
	KernelSpecs(ctx context.Context, source kernelruntime.SourceRequest) ([]kernelruntime.Spec, error)
	// ListKernels lists the running kernels, oldest first.
	ListKernels(ctx context.Context) ([]kernelruntime.Info, error)
	// StartKernel starts the kernel spec for the project notebook at path.
	StartKernel(ctx context.Context, path, sourceID, spec string) (kernelruntime.Info, error)
	// ExecuteCell queues the source of one cell.
	ExecuteCell(ctx context.Context, req kernelruntime.ExecuteRequest) (kernelruntime.RunInfo, error)
	// KernelEvents reads retained events after req.After and waits up to
	// req.WaitMs for a new one.
	KernelEvents(ctx context.Context, req kernelruntime.EventsRequest) (kernelruntime.EventsPage, error)
	// AnswerKernelInput answers the stdin prompt of a run.
	AnswerKernelInput(ctx context.Context, kernel, runID, value string) error
	// InterruptKernel interrupts the running cell.
	InterruptKernel(ctx context.Context, kernel string) error
	// RestartKernel restarts the kernel and clears its state.
	RestartKernel(ctx context.Context, kernel string) (kernelruntime.Info, error)
	// ShutdownKernel stops the kernel.
	ShutdownKernel(ctx context.Context, kernel string) error
	// CompleteCode asks the kernel for completions at cursor.
	CompleteCode(ctx context.Context, kernel, code string, cursor int) (kernelruntime.CompleteReply, error)
}
