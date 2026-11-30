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
	save := m.diagnosticsReport
	if save == nil {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("This window cannot save a diagnostics report. Run crude --diagnostics-report in a terminal.")
		}
		return nil
	}
	owner, workspaceGen := m.ws, m.workspaceSwitchGen.Load()
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Saving a diagnostics report…")
	}
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, diagnosticsReportTimeout)
		defer cancel()
		path, err := save(ctx)
		return diagnosticsReportSavedMsg{owner: owner, workspaceGen: workspaceGen, path: path, err: err}
	})
}

// applyDiagnosticsReportSaved tells where the report is and copies its path.
func (m *App) applyDiagnosticsReportSaved(msg diagnosticsReportSavedMsg) tea.Cmd {
	if msg.owner != m.ws || msg.workspaceGen != m.workspaceSwitchGen.Load() || m.Feedback == nil {
		return nil
	}
	if msg.err != nil {
		m.shellLog("WARN", "DIAGNOSTICS", "report_failed", "error", msg.err.Error())
		m.Feedback.NotifyError("Could not save the diagnostics report: " + msg.err.Error())
		return nil
	}
	m.shellLog("INFO", "DIAGNOSTICS", "report_saved", "path", msg.path)
	m.Feedback.NotifyInfo("Diagnostics report saved and its path copied: " + msg.path + ". Read it before you share it.")
	return m.clipboardCopyCommand(msg.path)
}
