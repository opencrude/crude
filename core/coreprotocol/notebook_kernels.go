package coreprotocol

import (
	"crude/workspace/kernelruntime"
)

// Notebook kernel methods. The workspace core owns every Jupyter kernel
// process; a shell starts, drives and reads kernels only through these calls.
const (
	NotebookKernelSpecs     = "notebook.kernel_specs"
	NotebookKernelList      = "notebook.kernel_list"
	NotebookKernelStart     = "notebook.kernel_start"
	NotebookKernelExecute   = "notebook.kernel_execute"
	NotebookKernelEvents    = "notebook.kernel_events"
	NotebookKernelInput     = "notebook.kernel_input"
	NotebookKernelInterrupt = "notebook.kernel_interrupt"
	NotebookKernelRestart   = "notebook.kernel_restart"
	NotebookKernelShutdown  = "notebook.kernel_shutdown"
	NotebookKernelComplete  = "notebook.kernel_complete"
)

// NotebookKernelSpecsRequest optionally connects or forgets a kernel location.
type NotebookKernelSpecsRequest struct {
	Source kernelruntime.SourceRequest
}

// NotebookKernelSpecsResult lists the available Jupyter kernel specifications.
type NotebookKernelSpecsResult struct {
	Specs []kernelruntime.Spec
}

// NotebookKernelListResult lists the kernels that the workspace runs.
type NotebookKernelListResult struct {
	Kernels []kernelruntime.Info
}

// NotebookKernelStartRequest starts a kernel for a project notebook. Path is
// a project path; the core resolves it and uses the notebook folder as the
// kernel working folder.
type NotebookKernelStartRequest struct {
	Path     string
	Spec     string
	SourceID string
}

// NotebookKernelInfoResult is the snapshot of one kernel.
type NotebookKernelInfoResult struct {
	Info kernelruntime.Info
}

// NotebookKernelExecuteRequest runs the source of one cell.
type NotebookKernelExecuteRequest struct {
	Execute kernelruntime.ExecuteRequest
}

// NotebookKernelExecuteResult identifies the queued run.
type NotebookKernelExecuteResult struct {
	Run kernelruntime.RunInfo
}

// NotebookKernelEventsRequest reads retained kernel events. It waits up to
// Events.WaitMs for a new event.
type NotebookKernelEventsRequest struct {
	Events kernelruntime.EventsRequest
}

// NotebookKernelEventsResult is one page of kernel events.
type NotebookKernelEventsResult struct {
	Page kernelruntime.EventsPage
}

// NotebookKernelInputRequest answers a stdin prompt of a run.
type NotebookKernelInputRequest struct {
	Kernel string
	RunID  string
	Value  string
}

// NotebookKernelRequest names one kernel.
type NotebookKernelRequest struct {
	Kernel string
}

// NotebookKernelCompleteRequest asks the kernel for completions at Cursor,
// counted in Unicode code points.
type NotebookKernelCompleteRequest struct {
	Kernel string
	Code   string
	Cursor int
}

// NotebookKernelCompleteResult is the kernel completion reply.
type NotebookKernelCompleteResult struct {
	Reply kernelruntime.CompleteReply
}
