package workspace

import (
	"crude/types/statuscenter"
	"crude/types/usertext"
)

// QueueStartupIssue retains recovery context until the frontend has a usable
// terminal size. It performs no I/O and never prevents the shell from opening.
func (w *Workspace) QueueStartupIssue(issue statuscenter.OperationIssue) {
	w.startupIssues = append(w.startupIssues, issue)
}

// TakeStartupIssues transfers pending presentation-neutral diagnostics once.
func (w *Workspace) TakeStartupIssues() []statuscenter.OperationIssue {
	issues := w.startupIssues
	w.startupIssues = nil
	return issues
}

func (w *Workspace) queuePersistenceStartupIssues() {
	if w.workspaceDBErr != nil {
		w.QueueStartupIssue(statuscenter.OperationIssue{
			Title:    "Could not open the saved workspace data",
			Summary:  "Saved sessions and settings are unavailable in this workspace.",
			Guidance: usertext.Reason(w.workspaceDBErr),
			Detail:   w.workspaceDBErr.Error(),
			Path:     w.WorkspaceDir,
		})
	}
	if w.collaborationErr != nil {
		w.QueueStartupIssue(statuscenter.OperationIssue{
			Title:    "Could not start the agent service",
			Summary:  "You cannot start agents in this workspace.",
			Guidance: usertext.Reason(w.collaborationErr),
			Detail:   w.collaborationErr.Error(),
			Path:     w.WorkspaceDir,
		})
	}
	if w.localHistoryErr != nil {
		if w.Logger != nil {
			w.Logger.Warn("WORKSPACE", "local_history_open_failed", "error", w.localHistoryErr.Error())
		}
		w.QueueStartupIssue(statuscenter.OperationIssue{
			Title:    "Local History could not start",
			Summary:  "Crude cannot record file changes in this workspace.",
			Guidance: usertext.Reason(w.localHistoryErr),
			Detail:   w.localHistoryErr.Error(),
			Path:     w.WorkspaceDir,
		})
	}
}
