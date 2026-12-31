package viewmodel

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/screens/agentrail"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/launcher"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	captypes "crude/types/capability"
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
		ui.ChordSeg("Enter", "start"),
		ui.ActionSeg("list.navigate"),
		ui.ActionSeg("launcher.filter"),
		ui.ActionSeg("view.focus.sidebar"),
	}
	if m.actionRegistry != nil && m.actionRegistry.HintFor("palette.open") != "" {
		segs = append(segs, ui.ActionSeg("palette.open"))
	}
	return segs
}

// launcherActionNames are the start page's rows as the log names them.
var launcherActionNames = map[launcher.ItemKind]string{launcher.ItemOpenFolder: "open-folder", launcher.ItemNewSession: "new-session",
	launcher.ItemContinue: "continue", launcher.ItemWorkspace: "workspace"}

// handleLauncherActivate handles ActivateMsg from the launcher screen.
func (m *App) handleLauncherActivate(msg launcher.ActivateMsg) tea.Cmd {
	if m.launcher.screen != msg.Screen {
		return nil
	}
	m.logAction("start-page", launcherActionNames[msg.Kind])
	switch msg.Kind {
	case launcher.ItemOpenFolder:
		m.openFolderPicker()
		return nil
	case launcher.ItemNewSession:
		return m.startNewAgent(newAgentRequest{role: msg.Role, account: msg.Account, first: msg.Prompt})
	case launcher.ItemContinue:
		return m.activateAgentRow(msg.Chat, m.openPreviousAgent)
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
	m.logAction("start-page", msg.Action)
	switch msg.Action {
	case "launcher.row-menu":
		rect, _ := m.screenRectOf(launcher.WorkspaceListID)
		return m.openRowMenu(rect, func(y int) bool {
			entry := msg.Screen.WorkspaceItemAt(0, y)
			return entry != nil && entry.Path == msg.TargetID
		}, m.launcherWorkspaceMenu(msg.TargetID))
	case launcher.LeadAction:
		rect, _ := m.screenRectOf(launcher.LeadID)
		return m.openMenuFor(rect, m.launcherLeadMenu())
	case launcher.TerminalAction:
		return m.openNewTerminal()
	case launcher.GitAction:
		return m.openGitPanel(gitpanel.ModeChanges)
	case "launcher.retry":
		m.refreshLauncherAsync(m.ws.RootPath())
	case "skills.manage":
		return m.openCapabilityManager(captypes.KindSkill, "", msg.TargetID)
	case "mcp.manage":
		return m.openCapabilityManager(captypes.KindMCP, "", msg.TargetID)
	}
	return nil
}

// launcherLeadMenu lists the agents that can lead a session from the start page.
func (m *App) launcherLeadMenu() *ui.ContextMenuState {
	screen := m.launcher.screen
	return &ui.ContextMenuState{Title: "Who leads", SearchPlaceholder: "Find an agent or an account", Prepare: func(menu *ui.ContextMenuState) {
		menu.Sections = m.leadSections(func(lead sessionLead) func() {
			return func() {
				if m.launcher.screen == screen {
					m.launcher.lead = lead
					m.rootHost.MarkLayout()
				}
			}
		})
		current := "agent-role/" + firstNonempty(m.launcher.lead.role, "default")
		if m.launcher.lead.account != "" {
			current = "agent-account/" + m.launcher.lead.account
		}
		for _, section := range menu.Sections {
			for i := range section.Items {
				section.Items[i].Checked = section.Items[i].ID == current
			}
		}
	}}
}

// launcherPlace is what the prompt of the start page says about the workspace
// and the agent that leads the session.
func (m *App) launcherPlace() launcher.Place {
	m.syncAgentRail()
	lead, agents := &m.launcher.lead, m.activity.agents
	account := slices.IndexFunc(agents.accounts, func(agent agentrail.Agent) bool { return agent.ID == lead.account })
	if lead.account != "" && account < 0 {
		*lead = sessionLead{} // the account is gone
	}
	place := launcher.Place{Role: lead.role, Account: lead.account, Lead: lead.name}
	if lead.account != "" {
		place.Model = agents.accounts[account].Model
	} else {
		place.Model = roleFacts(agents.agents, nil, firstNonempty(lead.role, "default"))
	}
	if m.git.panel != nil {
		snapshot := m.git.panel.Snapshot()
		place.Branch = snapshot.Branch
		place.Changes, _ = gitChanges(panelchrome.NerdFont(m.Theme), snapshot)
	}
	return place
}

// launcherNewSession creates a new session from the launcher.
func (m *App) launcherNewSession() tea.Cmd { return m.startNewAgent(newAgentRequest{}) }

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
	return m.remoteSessionCommand(sessionID)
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
		m.launcher.screen.SetFocusHost(m.rootHost)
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
