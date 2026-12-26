package viewmodel

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
)

// The core owns updates: it checks, installs and restarts. This shell shows
// the core's update state in the Connection popover and the footer, sends
// the user's choice, and closes and reopens itself when the core restarts.

// updateFooterAction is the footer segment that runs the update's next step.
const updateFooterAction = "update"

// updateUIState is this shell's part of an update restart.
type updateUIState struct {
	// relaunch allows this window to reopen the installed program itself:
	// it runs on the core's computer and was not opened over SSH.
	relaunch bool
	// handled is the restart this window already closed for or left.
	handled string
	// Keep the window's blocker visible after its notification fades.
	noticed, blocker string
	// A manual check is tied to its request and originating workspace.
	checking        bool
	checkID         uint64
	checkAction     uint64
	checkOwner      shellport.Workspace
	checkOwnerGen   uint64
	checkEpoch      string
	checkPriorEpoch string
	// restart is the restart this window asked for and its list of work.
	restart updateRestartState
	// program and sessions are what the application reopens after exit:
	// every session with an agent tab, the selected one last.
	program  string
	sessions []string
	root     string
}

// updateActionMsg is the core's answer to an update request.
type updateActionMsg struct {
	owner       shellport.Workspace
	generation  uint64
	method      string
	checkAction uint64
	status      coreprotocol.UpdateStatus
	err         error
}

// updateRestartRecheckMsg retries an update restart that waited for this
// window's own work, such as a modified editor.
type updateRestartRecheckMsg struct{ id string }

// ConfigureUpdateRelaunch lets this window reopen the installed program when
// the core restarts into an update.
func (m *App) ConfigureUpdateRelaunch(enabled bool) { m.updateUI.relaunch = enabled }

// UpdateRelaunch is the program and the sessions to open after this window
// closed for an update restart, the selected session last.
func (m *App) UpdateRelaunch() (program string, sessions []string, root string, ok bool) {
	return m.updateUI.program, m.updateUI.sessions, m.updateUI.root, m.updateUI.program != ""
}

// openTabSessions lists the sessions that have an agent tab in this window,
// in tab order with the selected one last. An update restart stops the core,
// so it reopens them all; with only the selected one, the others moved to a
// folded Previous agents and looked lost. Incognito sessions keep nothing to
// reopen, and minimized agents stay closed.
func (m *App) openTabSessions() []string {
	var sessions []string
	seen := map[string]bool{}
	selected := ""
	if id := m.activeAgentTabID(); id != "" {
		if owner := m.ws.SessionForAgent(id); owner != nil && !owner.Incognito && !m.AgentView.IsHidden(owner.AgentID) {
			selected = owner.SessionID
		}
	}
	for _, tab := range m.AgentTabViews() {
		owner := m.ws.SessionForAgent(tab.ID)
		if owner == nil || owner.Incognito || owner.SessionID == "" || owner.SessionID == selected || seen[owner.SessionID] || m.AgentView.IsHidden(owner.AgentID) {
			continue
		}
		seen[owner.SessionID] = true
		sessions = append(sessions, owner.SessionID)
	}
	if selected != "" {
		sessions = append(sessions, selected)
	}
	return sessions
}

func (m *App) updateStatus() (coreprotocol.UpdateStatus, bool) {
	if updates, ok := m.ws.(shellport.Updates); ok {
		status, observed := updates.UpdateStatus()
		if status.Restart == coreprotocol.UpdateRestartNow && status.RestartID == m.updateUI.noticed && m.updateUI.blocker != "" {
			status.Waiting = m.updateUI.blocker
		}
		return status, observed
	}
	return coreprotocol.UpdateStatus{}, false
}

// updateView is how one update state reads in this shell.
type updateView struct {
	// Row is optional update detail. Hint is the noninteractive footer label.
	Row  string
	Hint string
	// Button and Action are the popover's update button; "" hides it.
	Button  string
	Action  string
	Enabled bool
	// Footer is the status bar text; "" shows nothing there.
	Footer     string
	FooterRole ui.SemanticColor
}

func describeUpdate(s coreprotocol.UpdateStatus, now time.Time) updateView {
	checked := ""
	if !s.CheckedAt.IsZero() {
		checked = " Checked " + formatUptime(now.Sub(s.CheckedAt)) + " ago."
	}
	switch s.Restart {
	case coreprotocol.UpdateRestartNow:
		if s.Waiting != "" {
			return updateView{Row: s.Waiting, Footer: s.Waiting, FooterRole: ui.ColorAccent}
		}
		return updateView{Row: "Crude is restarting to use " + s.Latest + ".", Footer: "Restarting to update…", FooterRole: ui.ColorAccent}
	case coreprotocol.UpdateRestartWaiting:
		waiting := firstNonempty(s.Waiting, "Checking for running work.")
		footer := "Update waits for running work: show"
		if n := len(s.Blockers); n > 0 {
			footer = "Update waits for " + countNoun(n, "item") + ": show"
		}
		if s.Forced {
			footer = "Stopping work to update…"
		}
		return updateView{Row: s.Latest + " is installed. " + waiting + " Then Crude restarts.",
			Button: "Show running work", Action: updateReviewAction, Enabled: true,
			Footer: footer, FooterRole: ui.ColorAccent}
	}
	switch s.State {
	case coreprotocol.UpdateDevelopment:
		return updateView{Hint: "Dev build"}
	case coreprotocol.UpdateReady:
		row := s.Latest + " is installed. Restart Crude to use it."
		if s.Message != "" {
			row += " " + s.Message
		}
		return updateView{Row: row, Button: "Restart to update", Action: coreprotocol.UpdateRestartMethod, Enabled: true,
			Footer: "Update ready: restart to use " + s.Latest, FooterRole: ui.ColorAccent}
	case coreprotocol.UpdateAvailable:
		view := updateView{Row: s.Latest + " is available." + checked, Button: "Install " + s.Latest, Action: coreprotocol.UpdateInstallMethod, Enabled: true}
		// Automatic mode installs it now; the footer stays quiet meanwhile.
		if s.Mode != "automatic" {
			view.Footer, view.FooterRole = s.Latest+" is available: install", ui.ColorAccent
		}
		return view
	case coreprotocol.UpdateDownloading:
		return updateView{Row: "Downloading " + s.Latest + "…", Button: "Downloading…"}
	case coreprotocol.UpdateInstalling:
		return updateView{Row: "Installing " + s.Latest + "…", Button: "Installing…"}
	case coreprotocol.UpdateChecking:
		return updateView{Row: "Checking for updates…", Button: "Checking…"}
	case coreprotocol.UpdateFailed:
		view := updateView{Row: s.Message, Button: "Try again", Action: coreprotocol.UpdateCheckMethod, Enabled: true}
		if s.Latest != "" {
			view.Footer, view.FooterRole = "Update "+s.Latest+" failed: try again", ui.ColorWarning
		}
		return view
	case coreprotocol.UpdateUnmanaged:
		return updateView{Row: s.Message + checked, Button: "Check for updates", Action: coreprotocol.UpdateCheckMethod, Enabled: true}
	}
	if s.Mode == "off" {
		return updateView{Row: "Automatic updates are off." + checked, Button: "Check for updates", Action: coreprotocol.UpdateCheckMethod, Enabled: true}
	}
	if checked == "" {
		return updateView{Row: "Crude checks for updates in the background.", Button: "Check for updates", Action: coreprotocol.UpdateCheckMethod, Enabled: true}
	}
	return updateView{Row: "Crude " + s.Current + " is up to date." + checked, Button: "Check for updates", Action: coreprotocol.UpdateCheckMethod, Enabled: true}
}

// updateFooterSegment is the footer's update notice, when there is one.
func (m *App) updateFooterSegment() (shellfooter.Segment, bool) {
	status, ok := m.updateStatus()
	if !ok {
		return shellfooter.Segment{}, false
	}
	view := describeUpdate(status, time.Now())
	if view.Footer == "" {
		return shellfooter.Segment{}, false
	}
	return shellfooter.Segment{Text: view.Footer, Role: view.FooterRole, Action: updateFooterAction, TargetID: view.Action, Priority: 0}, true
}

func restartBlockMessage(reason string) string {
	return "Crude cannot restart yet: " + reason + "."
}

// runUpdateAction runs one update step the person chose. Restart to update
// lists the running work that blocks it; the list's own buttons send their
// requests with sendUpdateAction.
func (m *App) runUpdateAction(method string) tea.Cmd {
	switch method {
	case coreprotocol.UpdateRestartMethod:
		return m.startUpdateRestart()
	case updateReviewAction:
		return m.showUpdateWork()
	}
	return m.sendUpdateAction(method)
}

// sendUpdateAction sends one update request to the core off the UI goroutine.
func (m *App) sendUpdateAction(method string) tea.Cmd {
	updates, ok := m.ws.(shellport.Updates)
	if !ok || method == "" {
		return nil
	}
	status, observed := updates.UpdateStatus()
	if observed && status.State == coreprotocol.UpdateDevelopment {
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	var checkAction uint64
	if method == coreprotocol.UpdateCheckMethod {
		m.updateUI.checkAction++
		checkAction = m.updateUI.checkAction
		m.updateUI.checking, m.updateUI.checkID = true, 0
		m.updateUI.checkOwner, m.updateUI.checkOwnerGen = owner, generation
		m.updateUI.checkEpoch, m.updateUI.checkPriorEpoch = "", status.CheckEpoch
	}
	m.shellLog("INFO", "UPDATE", "request", "method", method)
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		status, err := updates.UpdateAction(ctx, method)
		return updateActionMsg{owner: owner, generation: generation, method: method, checkAction: checkAction, status: status, err: err}
	})
}

func (m *App) clearUpdateCheck() {
	m.updateUI.checking, m.updateUI.checkID, m.updateUI.checkOwner = false, 0, nil
	m.updateUI.checkEpoch, m.updateUI.checkPriorEpoch = "", ""
}

func (m *App) applyUpdateAction(msg updateActionMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if msg.method == coreprotocol.UpdateCheckMethod && (!m.updateUI.checking || msg.checkAction != m.updateUI.checkAction) {
		return nil
	}
	if msg.err != nil {
		if msg.method == coreprotocol.UpdateCheckMethod {
			m.clearUpdateCheck()
		}
		m.shellLog("WARN", "UPDATE", "request_failed", "method", msg.method, "error", msg.err.Error())
		title := "Could not check for updates"
		switch msg.method {
		case coreprotocol.UpdateInstallMethod:
			title = "Could not install the update"
		case coreprotocol.UpdateRestartMethod, coreprotocol.UpdateRestartForceMethod:
			title = "Could not restart Crude"
			r := &m.updateUI.restart
			r.wanted, r.requested, r.forced = false, false, false
			m.closeUpdateWork()
		case coreprotocol.UpdateRestartCancelMethod:
			title = "Could not cancel the restart"
		}
		if m.Feedback != nil {
			m.Feedback.NotifyFailure(title, msg.err)
		}
		return nil
	}
	if msg.method == coreprotocol.UpdateCheckMethod {
		if msg.status.CheckRequest == 0 || msg.status.CheckEpoch == "" {
			m.clearUpdateCheck()
			if m.Feedback != nil {
				m.Feedback.NotifyError("Crude could not start the update check. Try again.")
			}
			return nil
		}
		m.updateUI.checkID, m.updateUI.checkEpoch = msg.status.CheckRequest, msg.status.CheckEpoch
		return m.syncUpdate()
	}
	return nil
}

// syncUpdate follows the core's update status: it tells the result of a
// check the user asked for, and closes this window for an update restart.
func (m *App) syncUpdate() tea.Cmd {
	if m.updateUI.checking && (m.updateUI.checkOwner != m.ws || m.updateUI.checkOwnerGen != m.workspaces.switchGen.Load()) {
		m.clearUpdateCheck()
	}
	status, ok := m.updateStatus()
	if !ok {
		return nil
	}
	if m.updateUI.checking && m.updateUI.checkID != 0 && status.CheckEpoch != "" && status.CheckEpoch != m.updateUI.checkEpoch {
		// The action may reach a new core before its replica replaces the old
		// one. Ignore that known old replica; any other owner is a restart.
		if status.CheckEpoch != m.updateUI.checkPriorEpoch || m.updateUI.checkPriorEpoch == m.updateUI.checkEpoch {
			m.clearUpdateCheck()
			if m.Feedback != nil {
				m.Feedback.NotifyError("Crude restarted before the update check finished. Check again.")
			}
		}
	}
	if m.updateUI.checking && m.updateUI.checkID != 0 && status.CheckEpoch == m.updateUI.checkEpoch && !status.Checking && status.CheckSequence >= m.updateUI.checkID {
		m.clearUpdateCheck()
		if m.Feedback != nil {
			if status.CheckError != "" {
				m.Feedback.NotifyError(status.CheckError)
			} else {
				switch status.State {
				case coreprotocol.UpdateCurrent:
					m.Feedback.NotifyInfo(fmt.Sprintf("Crude %s is up to date.", status.Current))
				case coreprotocol.UpdateFailed, coreprotocol.UpdateUnmanaged:
					m.Feedback.NotifyInfo(status.Message)
				}
			}
		}
	}
	m.syncUpdateWork(status)
	if status.Restart != coreprotocol.UpdateRestartNow || status.RestartID == "" || status.RestartID == m.updateUI.handled {
		return nil
	}
	if !m.updateUI.relaunch || status.Program == "" {
		m.updateUI.handled = status.RestartID
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Crude restarts on its computer to use " + status.Latest + ". This window reconnects when Crude is back.")
		}
		return nil
	}
	if reason := m.coreRestartBlocked(); reason != "" {
		m.updateUI.blocker = restartBlockMessage(reason)
		if m.updateUI.noticed != status.RestartID {
			m.updateUI.noticed = status.RestartID
			m.shellLog("INFO", "UPDATE", "restart_waits_for_window", "reason", reason)
			if m.Feedback != nil {
				m.Feedback.NotifyInfo(m.updateUI.blocker)
			}
		}
		id := status.RestartID
		return tea.Tick(time.Second, func(time.Time) tea.Msg { return updateRestartRecheckMsg{id: id} })
	}
	m.updateUI.blocker = ""
	m.updateUI.handled = status.RestartID
	m.updateUI.program = status.Program
	m.updateUI.root = m.ws.RootPath()
	// ActiveSession can still own the last composer's draft after its tab
	// closed. A relaunch is an explicit open of tabs, not a draft restore.
	m.updateUI.sessions = m.openTabSessions()
	m.shellLog("INFO", "UPDATE", "window_closes_for_restart", "version", status.Latest, "sessions", len(m.updateUI.sessions))
	m.Quit = true
	return tea.Quit
}
