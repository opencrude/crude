package remote

import (
	"context"
	"time"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/kernelruntime"
)

var _ shellport.NotebookKernels = (*Workspace)(nil)

// kernelStartTimeout covers a slow kernel start, which can take longer than
// the generic call cap on a cold Python environment.
const kernelStartTimeout = 2 * time.Minute

// KernelSpecs lists the installed Jupyter kernel specifications.
func (w *Workspace) KernelSpecs(ctx context.Context, source kernelruntime.SourceRequest) ([]kernelruntime.Spec, error) {
	var out coreprotocol.NotebookKernelSpecsResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelSpecs, &coreprotocol.NotebookKernelSpecsRequest{Source: source}, &out)
	return out.Specs, err
}

// ListKernels lists the running kernels.
func (w *Workspace) ListKernels(ctx context.Context) ([]kernelruntime.Info, error) {
	var out coreprotocol.NotebookKernelListResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelList, &coreprotocol.Empty{}, &out)
	return out.Kernels, err
}

// StartKernel starts a kernel for the project notebook at path.
func (w *Workspace) StartKernel(ctx context.Context, path, sourceID, spec string) (kernelruntime.Info, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, kernelStartTimeout)
		defer cancel()
	}
	var out coreprotocol.NotebookKernelInfoResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelStart, &coreprotocol.NotebookKernelStartRequest{Path: path, Spec: spec, SourceID: sourceID}, &out)
	return out.Info, err
}

// ExecuteCell queues the source of one cell.
func (w *Workspace) ExecuteCell(ctx context.Context, req kernelruntime.ExecuteRequest) (kernelruntime.RunInfo, error) {
	var out coreprotocol.NotebookKernelExecuteResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelExecute, &coreprotocol.NotebookKernelExecuteRequest{Execute: req}, &out)
	return out.Run, err
}

// KernelEvents reads retained kernel events and waits for a new one.
func (w *Workspace) KernelEvents(ctx context.Context, req kernelruntime.EventsRequest) (kernelruntime.EventsPage, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.WaitMs)*time.Millisecond+callTimeout)
		defer cancel()
	}
	var out coreprotocol.NotebookKernelEventsResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelEvents, &coreprotocol.NotebookKernelEventsRequest{Events: req}, &out)
	return out.Page, err
}

// AnswerKernelInput answers the stdin prompt of a run.
func (w *Workspace) AnswerKernelInput(ctx context.Context, kernel, runID, value string) error {
	var out coreprotocol.Empty
	return w.callCancellable(ctx, coreprotocol.NotebookKernelInput, &coreprotocol.NotebookKernelInputRequest{Kernel: kernel, RunID: runID, Value: value}, &out)
}

// InterruptKernel interrupts the running cell.
func (w *Workspace) InterruptKernel(ctx context.Context, kernel string) error {
	var out coreprotocol.Empty
	return w.callCancellable(ctx, coreprotocol.NotebookKernelInterrupt, &coreprotocol.NotebookKernelRequest{Kernel: kernel}, &out)
}

// RestartKernel restarts the kernel.
func (w *Workspace) RestartKernel(ctx context.Context, kernel string) (kernelruntime.Info, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, kernelStartTimeout)
		defer cancel()
	}
	var out coreprotocol.NotebookKernelInfoResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelRestart, &coreprotocol.NotebookKernelRequest{Kernel: kernel}, &out)
	return out.Info, err
}

// ShutdownKernel stops the kernel.
func (w *Workspace) ShutdownKernel(ctx context.Context, kernel string) error {
	var out coreprotocol.Empty
	return w.callCancellable(ctx, coreprotocol.NotebookKernelShutdown, &coreprotocol.NotebookKernelRequest{Kernel: kernel}, &out)
}

// CompleteCode asks the kernel for completions.
func (w *Workspace) CompleteCode(ctx context.Context, kernel, code string, cursor int) (kernelruntime.CompleteReply, error) {
	var out coreprotocol.NotebookKernelCompleteResult
	err := w.callCancellable(ctx, coreprotocol.NotebookKernelComplete, &coreprotocol.NotebookKernelCompleteRequest{Kernel: kernel, Code: code, Cursor: cursor}, &out)
	return out.Reply, err
}
