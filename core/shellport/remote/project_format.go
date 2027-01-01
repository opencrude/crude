package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

// FormatSelectedFiles passes a nonempty workspace-relative selection to the formatter.
func (w *Workspace) FormatSelectedFiles(ctx context.Context, paths []string) (workspace.FormatProjectResult, error) {
	var out workspace.FormatProjectResult
	err := w.callCancellable(ctx, coreprotocol.ProjectFormat, &coreprotocol.ProjectFormatRequest{Selected: true, Paths: paths}, &out)
	return out, err
}

// FormatProject runs the core-owned catalog formatters and transactional file
// owner. The shell never reads or writes project files for this command.
func (w *Workspace) FormatProject(ctx context.Context) (workspace.FormatProjectResult, error) {
	var out workspace.FormatProjectResult
	err := w.callCancellable(ctx, coreprotocol.ProjectFormat, &coreprotocol.ProjectFormatRequest{}, &out)
	return out, err
}
