package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
)

// diagnosticsReportTimeout bounds one report; reading the core is bounded
// inside it.
const diagnosticsReportTimeout = time.Minute

// diagnosticsReportSavedMsg reports a saved diagnostics report.
type diagnosticsReportSavedMsg struct {
	bug          *bugReportState
	owner        shellport.Workspace
	workspaceGen uint64
	path         string
	err          error
}

// ConfigureDiagnosticsReport installs the function that saves a report.
func (m *App) ConfigureDiagnosticsReport(save func(context.Context) (string, error)) {
	m.diagnosticsReport = save
}

// saveDiagnosticsReport writes one report off the UI goroutine.
func (m *App) saveDiagnosticsReport() tea.Cmd {
	if m.diagnosticsReport == nil {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("This window cannot save a diagnostics report. Run crude --diagnostics-report in a terminal.")
		}
		return nil
	}
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Saving a diagnostics report…")
	}
	return m.writeDiagnosticsReport(nil)
}

// writeDiagnosticsReport uses one writer and deadline for both entry points.
// A bug draft owns its result; a standalone report belongs to the workspace.
func (m *App) writeDiagnosticsReport(bug *bugReportState) tea.Cmd {
	save := m.diagnosticsReport
	owner, workspaceGen := m.ws, m.workspaces.switchGen.Load()
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, diagnosticsReportTimeout)
		defer cancel()
		path, err := save(ctx)
		return diagnosticsReportSavedMsg{bug: bug, owner: owner, workspaceGen: workspaceGen, path: path, err: err}
	})
}

// applyDiagnosticsReportSaved tells where the report is and copies its path.
func (m *App) applyDiagnosticsReportSaved(msg diagnosticsReportSavedMsg) tea.Cmd {
	if msg.bug != nil {
		return m.applyBugReportLogs(msg)
	}
	if msg.owner != m.ws || msg.workspaceGen != m.workspaces.switchGen.Load() || m.Feedback == nil {
		return nil
	}
	if msg.err != nil {
		m.shellLog("WARN", "DIAGNOSTICS", "report_failed", "error", msg.err.Error())
		m.Feedback.NotifyFailure("Could not save the diagnostics report", msg.err)
		return nil
	}
	m.shellLog("INFO", "DIAGNOSTICS", "report_saved", "path", msg.path)
	m.Feedback.NotifyInfo("Diagnostics report saved: " + msg.path + ". Read it before you share it.")
	return m.clipboardCopyCommand(msg.path)
}
