package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/backgroundjobs"
	"crude/tui/ui"
	"crude/types/command"
	"crude/types/statuscenter"
	"crude/workspace/commandrun"
)

// A workspace-wide list can show jobs from other tabs. Never retarget a
// button from a previous workspace or a replaced owner, even by handle.
func (m *App) currentJob(screen *backgroundjobs.Screen, job backgroundjobs.Job) bool {
	r := m.sessions.projections
	if r == nil || r.jobs != screen || !screen.ContainsJob(job) {
		return false
	}
	owner := m.ws.SessionForAgent(job.OwnerID)
	return owner != nil && owner.SessionID == job.SessionID
}

func (m *App) terminateBackgroundJob(request backgroundjobs.TerminateRequest) tea.Cmd {
	job := request.Job
	if !m.currentJob(request.Target, job) || job.Status != "running" {
		return nil
	}
	ref := commandrun.Ref{TaskID: job.TaskID, Handle: job.Handle, PID: job.PID, StartedAt: job.StartedAt}
	terminate, err := m.ws.PrepareAsyncCommandTermination(job.OwnerID, ref)
	if err != nil {
		m.Feedback.NotifyFailure("Could not stop the command", err)
		return nil
	}
	status := m.ws.Status()
	resource := statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: job.OwnerID, SessionID: job.SessionID}
	return func() tea.Msg {
		if err := terminate(); err != nil {
			if status != nil {
				status.Notify(statuscenter.NotificationRecord{
					Owner: resource, Severity: statuscenter.SeverityWarning,
					Source: "background-command", Summary: fmt.Sprintf("Could not stop command %q", job.Handle), Detail: err.Error(),
				})
			}
		}
		return nil
	}
}

// revealBackgroundJob shows the command's originating call in its agent's
// conversation: the call is expanded and scrolled into view near the top.
func (m *App) revealBackgroundJob(request backgroundjobs.RevealRequest) {
	job := request.Job
	if !m.currentJob(request.Target, job) {
		return
	}
	sub := m.subPaneProjections.Existing(job.OwnerID)
	if sub == nil {
		m.ensureAgentProjection(job.OwnerID)
		m.syncAgentMessages(job.OwnerID, false)
		sub = m.subPaneProjections.Existing(job.OwnerID)
	}
	if sub == nil || sub.renderer == nil {
		return
	}
	_, ok := sub.renderer.RevealCommand(command.JobID(job.TaskID, job.PID, job.StartedAt))
	if !ok {
		m.Feedback.NotifyInfo("The conversation does not show this command.")
		return
	}
	m.switchToAgentView(job.OwnerID)
	m.setSessionDeckFocused(false)
	m.ensureMainPanes().agentView(job.OwnerID).chat.ClearSelection()
	m.forceFrame()
}

func (m *App) jobsRowMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	screen, ok := m.activePanelTabContent().(*backgroundjobs.Screen)
	if !ok {
		return nil
	}
	rect, ok := m.mountedRowRect(screen)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	job, ok := screen.JobAtRow(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.jobMenu(screen, job)
}
func (m *App) jobMenu(screen *backgroundjobs.Screen, job backgroundjobs.Job) *ui.ContextMenuState {
	jobs, selection := screen.ActionJobs(job)
	if len(jobs) == 0 {
		return nil
	}
	if len(jobs) > 1 {
		var running []backgroundjobs.Job
		var commands []string
		for _, j := range jobs {
			commands = append(commands, j.Command)
			if j.Status == "running" {
				running = append(running, j)
			}
		}
		items := []ui.ContextMenuItem{{Label: "Copy commands", Action: func() { m.copyToClipboard(strings.Join(commands, "\n")) }}, {Label: "Stop running jobs…", Disabled: len(running) == 0, Action: func() {
			if m.activePanelTabContent() != screen {
				return
			}
			reviewBatch(m, "stop-selected-jobs", "Stop", "job", "Each selected command and its child processes will stop.", running, func(j backgroundjobs.Job) string { return j.Handle + "\n" + j.Command }, func(rows []backgroundjobs.Job) tea.Cmd {
				var cmds []tea.Cmd
				for _, j := range rows {
					cmds = append(cmds, m.terminateBackgroundJob(backgroundjobs.TerminateRequest{Target: screen, Job: j}))
				}
				return tea.Sequence(cmds...)
			})
		}}}
		return &ui.ContextMenuState{Title: fmt.Sprintf("%d jobs", len(jobs)), Sections: []ui.ContextMenuSection{{Items: items}, {Items: selection}}}
	}
	return &ui.ContextMenuState{Title: job.Handle, Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Open output", Action: func() {
			m.runDetachedAsyncCmd(m.openCommandOutput(backgroundjobs.OutputRequest{Target: screen, Job: job}))
		}},
		{Label: "Show in conversation", Action: func() { m.revealBackgroundJob(backgroundjobs.RevealRequest{Target: screen, Job: job}) }},
		{Label: "Stop job", Disabled: job.Status != "running", Action: func() {
			m.runDetachedAsyncCmd(m.terminateBackgroundJob(backgroundjobs.TerminateRequest{Target: screen, Job: job}))
		}},
	}}, {Items: selection}}}
}
