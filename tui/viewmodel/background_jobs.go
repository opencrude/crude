package viewmodel

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/command"
	"crude/types/statuscenter"
	"crude/workspace/commandrun"
)

func (m *App) workspaceCounts() (unread, running int) {
	if center := m.ws.Status(); center != nil {
		unread = center.UnreadCount()
	}
	if r := m.sessions.projections; r != nil {
		running = r.jobs.RunningCount()
	}
	return unread, running
}

func (m *App) jobsChanged() {
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	if m.workspaceHubShown() {
		m.hub.screen.SetCounts(m.workspaceCounts())
	}
}

// A workspace-wide list can show jobs from other tabs. Never retarget a
// button from a previous workspace or a replaced owner, even by handle.
func (m *App) currentJob(screen *backgroundjobs.Screen, job backgroundjobs.Job) bool {
	r := m.sessions.projections
	if r == nil || screen == nil || !screen.ContainsJob(job) {
		return false
	}
	owner := m.ws.SessionForAgent(job.OwnerID)
	p := r.items[owner]
	return owner != nil && owner.SessionID == job.SessionID && p != nil && (p.backgroundJobs == screen || r.jobs == screen)
}

func (m *App) terminateBackgroundJob(request backgroundjobs.TerminateRequest) tea.Cmd {
	job := request.Job
	if !m.currentJob(request.Target, job) || job.Status != "running" || job.Stopping {
		return nil
	}
	ref := commandrun.Ref{TaskID: job.TaskID, Handle: job.Handle, PID: job.PID, StartedAt: job.StartedAt}
	terminate, err := m.ws.PrepareAsyncCommandTermination(job.OwnerID, ref)
	if err != nil {
		m.Feedback.NotifyFailure("Could not stop the command", err)
		return nil
	}
	m.showJobStopping(job)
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

// showJobStopping marks the row in every table that shows the job.
func (m *App) showJobStopping(job backgroundjobs.Job) {
	r, now := m.sessions.projections, time.Now()
	r.jobs.MarkStopping(job, now)
	if p := r.items[m.ws.SessionForAgent(job.OwnerID)]; p != nil && p.backgroundJobs != nil {
		p.backgroundJobs.MarkStopping(job, now)
		p.deckHost.MarkLayout()
	}
	m.jobsChanged()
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

// The session deck paints through a nested Host. The Workspace page uses
// the Host of its dock, tab or pane window directly.
func (m *App) jobsRect(screen *backgroundjobs.Screen) (ui.Rect, bool) {
	if screen == nil || m.sessions.projections == nil {
		return ui.Rect{}, false
	}
	if screen == m.sessions.projections.jobs && m.workspacePageShown(workspacehub.TabJobs) {
		return m.mountedRowRect(screen)
	}
	p := m.activeSessionDeck()
	if p == nil || p.backgroundJobs != screen || p.deck.Active() == nil || p.deck.Active().Content != screen {
		return ui.Rect{}, false
	}
	r, ok := p.deckHost.ScreenRect(screen.ID())
	r.X += m.sessions.deckRect.X
	r.Y += m.sessions.deckRect.Y
	return r, ok && !m.sessions.deckRect.Empty()
}

func (m *App) jobsRowMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if m.sessions.projections == nil {
		return nil
	}
	screen := m.sessions.projections.jobs
	if m.sessions.deckRect.Contains(mouse.X, mouse.Y) {
		if p := m.activeSessionDeck(); p != nil {
			screen = p.backgroundJobs
		}
	}
	rect, ok := m.jobsRect(screen)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	job, ok := screen.JobAtRow(mouse.Y - rect.Y)
	if !ok || !m.currentJob(screen, job) {
		return nil
	}
	return m.jobMenu(screen, job)
}

func (m *App) jobMenu(screen *backgroundjobs.Screen, job backgroundjobs.Job) *ui.ContextMenuState {
	title := func(j backgroundjobs.Job) string {
		if screen == m.sessions.projections.jobs && j.OwnerName != "" {
			return j.Handle + " · " + j.OwnerName
		}
		return j.Handle
	}
	jobs, selection := screen.ActionJobs(job)
	if len(jobs) == 0 {
		return nil
	}
	if len(jobs) > 1 {
		var running []backgroundjobs.Job
		var commands []string
		for _, j := range jobs {
			commands = append(commands, j.Command)
			if j.Status == "running" && !j.Stopping {
				running = append(running, j)
			}
		}
		var items []ui.ContextMenuItem
		if len(running) > 0 {
			items = append(items, ui.ContextMenuItem{Label: "Stop " + countNoun(len(running), "job") + "…", Mark: m.menuMark(ui.StopIcon), Action: func() {
				if _, mounted := m.jobsRect(screen); !mounted {
					return
				}
				reviewBatch(m, "stop-selected-jobs", "Stop", "job", "Each selected command and its child processes will stop.", running, func(j backgroundjobs.Job) string { return title(j) + "\n" + j.Command }, func(rows []backgroundjobs.Job) tea.Cmd {
					var cmds []tea.Cmd
					for _, j := range rows {
						cmds = append(cmds, m.terminateBackgroundJob(backgroundjobs.TerminateRequest{Target: screen, Job: j}))
					}
					return tea.Sequence(cmds...)
				})
			}})
		}
		items = append(items, ui.ContextMenuItem{Label: "Copy commands", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(strings.Join(commands, "\n")) }})
		return &ui.ContextMenuState{Title: fmt.Sprintf("%d jobs", len(jobs)), Sections: []ui.ContextMenuSection{{Items: items}, {Items: selection}}}
	}
	return &ui.ContextMenuState{Title: title(job), Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Open output", Mark: m.menuMark(ui.TerminalIcon), Action: func() {
			m.runDetachedAsyncCmd(m.openCommandOutput(backgroundjobs.OutputRequest{Target: screen, Job: job}))
		}},
		{Label: "Show in conversation", Mark: m.menuMark(ui.MessagesIcon), Action: func() { m.revealBackgroundJob(backgroundjobs.RevealRequest{Target: screen, Job: job}) }},
		{Label: "Stop job", Mark: m.menuMark(ui.StopIcon), Disabled: job.Status != "running" || job.Stopping, Action: func() {
			m.runDetachedAsyncCmd(m.terminateBackgroundJob(backgroundjobs.TerminateRequest{Target: screen, Job: job}))
		}},
	}}, {Items: selection}}}
}
