package viewmodel

import (
	"context"
	"path/filepath"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

// launcherHelpSegments is rendered in the bottom-right status region while the
// launcher is open.
func (m *App) launcherHelpSegments() []ui.HintSegment {
	if m.launcher.screen == nil {
		return nil
	}
	if m.launcher.screen.FilterActive() {
		return []ui.HintSegment{
			ui.TextSeg("type search"),
			ui.ActionSeg("list.navigate"),
			ui.ActionSeg("list.open"),
			ui.ActionSeg("launcher.filter.clear"),
		}
	}
	segs := []ui.HintSegment{
		ui.ActionSeg("list.navigate"),
		ui.ActionSeg("list.open"),
		ui.ActionSeg("launcher.filter"),
		ui.ActionSeg("view.focus.sidebar"),
	}
	if m.actionRegistry != nil && m.actionRegistry.HintFor("palette.open") != "" {
		segs = append(segs, ui.ActionSeg("palette.open"))
	}
	return segs
}

// handleLauncherActivate handles ActivateMsg from the launcher screen.
func (m *App) handleLauncherActivate(msg launcher.ActivateMsg) tea.Cmd {
	if m.launcher.screen != msg.Screen {
		return nil
	}
	switch msg.Kind {
	case launcher.ItemOpenFolder:
		m.openFolderPicker()
		return nil
	case launcher.ItemNewSession:
		return m.launcherNewSession()
	case launcher.ItemWorkspace:
		return m.launcherOpenFolder(msg.WorkspacePath)
	}
	return nil
}

// handleLauncherCommand accepts only deliberate, owner-tagged home actions.
func (m *App) handleLauncherCommand(msg launcher.CommandMsg) tea.Cmd {
	if m.launcher.screen != msg.Screen {
		return nil
	}
	switch msg.Action {
	case "launcher.row-menu":
		rect, _ := m.screenRectOf(launcher.WorkspaceListID)
		return m.openRowMenu(rect, func(y int) bool {
			entry := msg.Screen.WorkspaceItemAt(0, y)
			return entry != nil && entry.Path == msg.TargetID
		}, m.launcherWorkspaceMenu(msg.TargetID))
	case "launcher.retry":
		m.refreshLauncherAsync(m.ws.RootPath())
	case "skills.manage":
		return m.openCapabilityManager(captypes.KindSkill, "", msg.TargetID)
	case "mcp.manage":
		return m.openCapabilityManager(captypes.KindMCP, "", msg.TargetID)
	}
	return nil
}

// launcherNewSession creates a new session from the launcher.
func (m *App) launcherNewSession() tea.Cmd {
	if _, connected := m.ws.(shellport.Replica); connected {
		return m.remoteSessionCommand("")
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("SESSION", "new_session_from_launcher")
	}
	result := m.ws.NewAgentSession()
	if result != nil && result.Error != "" {
		if result.NeedsAccount {
			return m.openAISetup()
		}
		if result.NeedsModel {
			return m.openApplicationMainAgent()
		}
		m.showOperationFailure("Session could not be created", result.Error)
		return nil
	}
	if result != nil {
		m.AddOrchestrator(result.OrchID)
	}
	if err := m.ws.LastRegistryError(); err != nil && m.Feedback != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("The session is open. Crude could not add it to the session list", usertext.Reason(err)), usertext.Detail(err))
	}
	return nil
}

// launcherOpenFolder switches to a workspace and refreshes the launcher.
func (m *App) launcherOpenFolder(projectDir string) tea.Cmd {
	return m.requestWorkspaceOpen(projectDir, "")
}

// openWorkspaceConfirmed is reached only after an exact shell-owned navigation
// decision; the connected lifecycle retains all existing dirty/draft checks.
func (m *App) openWorkspaceConfirmed(projectDir, resumeID string) tea.Cmd {
	if _, connected := m.ws.(shellport.Connection); connected {
		return m.attachRemoteWorkspace(projectDir, resumeID)
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("WORKSPACE", "open_from_launcher", "path", projectDir)
	}
	if err := m.SwitchProject(projectDir); err != nil {
		m.showWorkspaceSwitchError(err)
		return nil
	}
	// SwitchProject already starts the generation-owned async listing. Never
	// run a second synchronous scan on the UI goroutine here.
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Opened " + filepath.Base(projectDir))
	}
	if resumeID != "" {
		return m.launcherResumeSession(resumeID, nil)
	}
	return nil
}

// launcherResumeSession resumes an existing session from the launcher.
func (m *App) launcherResumeSession(sessionID string, sessionMeta *sessiondb.SessionMeta) tea.Cmd {
	if sessionID == "" {
		return nil
	}
	if sessionMeta != nil && sessionMeta.ProjectPath != "" && !sameWorkspaceRoot(m.ws.RootPath(), sessionMeta.ProjectPath) {
		return m.requestWorkspaceOpen(sessionMeta.ProjectPath, sessionID)
	}
	if _, connected := m.ws.(shellport.Connection); connected {
		return m.remoteSessionCommand(sessionID)
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("SESSION", "resume_selected", "id", sessionID)
	}
	result := m.ws.OpenAgentSession(sessionID)
	if result == nil || result.Error != "" {
		if result != nil && result.NeedsAccount {
			m.showAccountRecovery(sessionID, result.Error)
			return nil
		}
		issue := statuscenter.OperationIssue{Title: "Session could not be resumed"}
		if result != nil {
			issue.Detail = result.Error
		}
		m.presentOperationIssue(issue)
		return nil
	}
	m.AddOrchestrator(result.OrchID)
	if err := m.ws.LastRegistryError(); err != nil && m.Feedback != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("The session is open. Crude could not update the session list", usertext.Reason(err)), usertext.Detail(err))
	}
	if err := m.ActiveSessionConnectionIssue(); err != nil {
		m.showAccountRecovery(sessionID, err.Error())
	}
	return nil
}

// openLauncher shows the workspace-centric welcome / start screen.
//
// The workspace listing is loaded ASYNCHRONOUSLY (see refreshLauncherAsync):
// the launcher paints immediately with the last-known data (or fixed actions
// only on first open) and the workspace rows arrive in a later
// launcherWorkspacesMsg. The ~200ms DB scan must never block the update
// goroutine; every back-to-launcher (last tab close, editor close, quit)
// used to stall input and rendering for its full duration.
func (m *App) openLauncher() {
	cwd := m.ws.RootPath()
	if cwd == "" {
		cwd = "."
	}
	if m.launcher.screen == nil {
		m.launcher.screen = launcher.New(m.Theme)
		m.launcher.screen.SetFocusHandler(m.rootHost.Focus)
		m.launcher.screen.SetData(cwd, m.workspaces.infos)
		m.launcher.screen.SetWorkspaceActivity(m.workspaces.activity.counts)
	}
	m.refreshLauncherAsync(cwd)
	if m.capabilities.snapshot.Generation != 0 || m.capabilities.snapshot.Error != "" {
		m.projectLauncherCapabilities(m.capabilities.snapshot)
	}
	m.launcher.capabilityAt = time.Time{}
	m.runDetachedAsyncCmd(m.launcherCapabilitiesCmd(time.Now()))
	m.LastInteractionTime = time.Now()
}

// launcherWorkspacesMsg carries an asynchronously-loaded workspace listing to
// the update goroutine. Gen matches the launcherLoadGen that started the
// load; stale generations are dropped by the handler.
type launcherWorkspacesMsg struct {
	Cwd    string
	Infos  []projectstore.Info
	Gen    uint64
	Screen *launcher.Screen
	Err    error
}

// refreshLauncherAsync loads the workspace list OFF the tea update goroutine
// and delivers the result through the event bus (thread-safe Send; dropped
// gracefully when no program is attached). Generation dedupe: only the
// latest kick may apply, so rapid open/close/open cycles never apply a stale
// listing for a previous directory.
func (m *App) refreshLauncherAsync(cwd string) {
	m.bindWorkspaceCatalogOwner()
	if m.workspaces.listCancel != nil {
		m.workspaces.listCancel()
	}
	gen := m.launcher.loadGen.Add(1)
	screen := m.launcher.screen
	m.workspaces.listLoading, m.workspaces.listError = true, ""
	if screen != nil {
		screen.BeginLoad(cwd)
	}
	if m.activity.view == activityWorkspaces {
		m.refreshActivityList()
	}
	if m.eventBus == nil {
		return
	}
	files, remote := m.ws.(shellport.ClientFiles)
	// The first inventory can include thousands of saved folders. Give it
	// the same budget as the detached startup chooser, not every refresh.
	budget := 10 * time.Second
	if len(m.workspaces.infos) == 0 {
		budget = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	m.workspaces.listCancel = cancel
	m.runDetachedAsyncCmd(func() tea.Msg {
		defer cancel()
		var infos []projectstore.Info
		var err error
		if remote {
			infos, err = files.ListSavedWorkspaces(ctx)
		} else {
			infos, err = projectstore.List(ctx)
		}
		if m.launcher.loadGen.Load() != gen {
			return nil
		}
		return launcherWorkspacesMsg{Cwd: cwd, Infos: infos, Gen: gen, Screen: screen, Err: err}
	})
}

// openFolderPicker opens the existing file-picker UI in folder-select mode.
func (m *App) openFolderPicker() {
	start := m.ws.RootPath()
	if start == "" {
		start = "."
	}
	m.openPicker(start, filepickerscreen.ModeFolder)
	// agent_tabs / setMode opens the filepicker floating window.
}
