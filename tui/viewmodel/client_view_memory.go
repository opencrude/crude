package viewmodel

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"crude/tui/viewstate"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/activitybar"
	"crude/types/usertext"
)

// viewMemoryMarks are the cheap observations that decide whether a choice
// changed this update. Comparing them once per Update is the single save
// trigger for every choice below; no mutation site tracks versions itself.
type viewMemoryMarks struct {
	agents             uint64
	selected           string
	shown              bool
	folds              uint64
	showHidden         int8
	sidebar            bool
	detailsOpen        bool
	detailsWidth       int
	activity           activitybar.View
	panes              uint64
	openFiles          uint64 // also in floating windows
	settings           uint64
	gitBranchFavorites uint64
	// fileSort is the saved order; empty while the default applies.
	fileSort viewstate.FileSort
}

func (m *App) viewMemoryMarks() viewMemoryMarks {
	marks := viewMemoryMarks{agents: m.AgentView.Revision(), selected: m.AgentView.ActiveID(), shown: m.activeAgentTabID() != "", folds: m.agents.foldRevision, activity: m.activity.view, panes: m.paneMemoryMark()}
	marks.detailsOpen, marks.detailsWidth = m.details.open, m.details.width
	marks.openFiles = m.openFilesMark()
	marks.settings = m.settingsPlacementMark()
	marks.gitBranchFavorites = m.git.branchFavorites.revision
	if order := fileSortMemory(m.panes.filePickerSort); order != nil {
		marks.fileSort = *order
	}
	if m.tree.hiddenChoice != nil {
		marks.showHidden = 1
		if *m.tree.hiddenChoice {
			marks.showHidden = 2
		}
	}
	if m.Tree != nil {
		marks.sidebar = m.Tree.Visible
	}
	return marks
}

// installViewMemory applies remembered choices to a freshly built workspace
// view. It runs before inventory arrives, so agents adopt their choice the
// first time they appear instead of flashing open and closing again.
func (m *App) installViewMemory(memory viewstate.Memory) {
	m.git.branchFavorites.install(memory.GitBranchFavorites)
	layout := memory.Layout
	if layout.Rail == nil {
		layout.Rail = viewstate.DefaultToolLayout().Rail
	}
	if layout.Views == nil {
		layout.Views = make(map[string]viewstate.ToolViewState)
	}
	if layout.PanelHeights == nil {
		layout.PanelHeights = make(map[string]int)
	}
	m.details.restore(m, layout.DetailsOpen, layout.DetailsWidth)
	m.activity.toolLayout = layout
	m.hub.heights = maps.Clone(layout.PanelHeights)
	if m.activity.bar != nil {
		m.activity.bar.SetOrder(layout.Rail)
	}
	// A selected agent is also an open tab. Explicit close choices win over
	// selection, including in records written while an editor had focus.
	opened := memory.OpenedAgents
	if memory.SelectedAgent != "" {
		opened = append(opened, memory.SelectedAgent)
	}
	if m.Win != nil {
		// A profile can bind after startup. Do not lose tabs already mounted.
		for _, tab := range m.Win.Tabs() {
			if id := m.agentIDFromTabTitle(tab.Title); id != "" {
				opened = append(opened, id)
			}
		}
	}
	m.AgentView.Remember(memory.MinimizedAgents, opened, memory.MinimizedAgentTabs)
	m.savedViews.agent, m.savedViews.agentShown = memory.SelectedAgent, memory.AgentShown
	m.agents.folded = make(map[string]bool, len(memory.FoldedAgents)+len(memory.UnfoldedAgents))
	for _, id := range memory.UnfoldedAgents {
		m.agents.folded[id] = false
	}
	for _, id := range memory.FoldedAgents {
		m.agents.folded[id] = true
	}
	m.tree.hiddenChoice = memory.ShowHiddenFiles
	m.panes.filePickerSort = fileSortFromMemory(memory.FileSort)
	if m.Tree != nil {
		m.savedViews.sidebarHidden = nil
		m.Tree.Visible = !memory.SidebarHidden
		if m.savedViews.launchFile != "" {
			m.savedViews.sidebarHidden = &memory.SidebarHidden
			m.Tree.Visible = false
		}
		if m.tree.screen != nil {
			// No search is active in a freshly built view, so no command.
			_ = m.tree.screen.SetShowHidden(m.tree.showHidden())
		} else if m.Tree.Model != nil {
			m.Tree.Model.SetShowHidden(m.tree.showHidden())
		}
	}
	view, ok := activitybar.ViewFromID(memory.Activity)
	if !ok {
		view = m.activity.view
	}
	// Select the view first so setActivity does not capture the previous
	// view's geometry into the layout just installed.
	m.settings.priorView, m.settings.priorHidden = activityFiles, false
	if prior, ok := activitybar.ViewFromID(memory.BeforeSettings); ok && prior != activitySettings && view == activitySettings {
		m.settings.priorView, m.settings.priorHidden = prior, memory.BeforeSettingsHidden
	}
	m.activity.view = view
	m.setActivity(view, false)
	if m.savedViews.launchFile != "" {
		if memory.PaneLayout == nil || len(memory.Panes) == 0 {
			memory.Panes = []viewstate.Pane{{}}
			memory.PaneLayout = &viewstate.PaneNode{}
			memory.ActivePane = 0
		}
		if memory.ActivePane < 0 || memory.ActivePane >= len(memory.Panes) {
			memory.ActivePane = 0
		}
	}
	m.restoreSettingsScope(memory.SettingsScope)
	m.restoreViewPanes(memory)
	if m.settings.last == nil || m.isSettingsWindow(m.settings.window.group) {
		m.restoreSettingsSidebar()
	}
	m.savedViews.version, m.savedViews.savedVersion, m.savedViews.failedVersion = 0, 0, 0
	m.savedViews.saveQueued, m.savedViews.saving = false, false
	m.savedViews.marked, m.savedViews.opened = m.viewMemoryMarks(), make(map[string]bool)
}

// loadViewMemoryNow binds and installs memory before the first frame. Call
// off Update. A failed read shows the default view and is reported once the
// program runs; it never blocks startup.
func (m *App) loadViewMemoryNow() {
	if client := m.composer.draftClient; client != nil {
		m.savedViews.store = viewstate.NewStore(client.store, client.attachment, client.workspaceID, sharedOpenWork(m.ws))
	} else {
		m.savedViews.store = nil
	}
	memory, err := m.savedViews.store.Load()
	m.savedViews.loadErr = err
	m.installViewMemory(memory)
}

// openWorkRefused separates a failed write in the core from a lost link or a
// busy core. Those end by themselves, and the report is sent again.
func openWorkRefused(err error) bool {
	fault, ok := errors.AsType[*coreprotocol.Fault](err)
	return ok && fault.Code == coreprotocol.FaultOpenWork
}

// sharedOpenWork is the project's record of what is open, when a core has it.
func sharedOpenWork(ws shellport.Workspace) viewstate.Shared {
	if shared, ok := ws.(shellport.OpenWork); ok {
		return shared
	}
	return nil
}

// viewMemoryArrival is the destination workspace's memory, read off Update
// while the attachment was prepared.
type viewMemoryArrival struct {
	store  *viewstate.Store
	memory viewstate.Memory
	err    error
}

func (m *App) reportViewMemoryLoadError() {
	if err := m.savedViews.loadErr; err != nil && m.Feedback != nil {
		m.savedViews.loadErr = nil
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not load your layout and view choices", usertext.Reason(err), "Crude shows the default layout"), usertext.Detail(err))
	}
}

// showHidden is this client's explicit choice, else the setting.
func (t *treeFeature) showHidden() bool {
	if t.hiddenChoice != nil {
		return *t.hiddenChoice
	}
	return t.hiddenSetting
}

func (m *App) captureViewMemory() viewstate.Memory {
	m.captureToolView()
	layout := m.activity.toolLayout
	layout.DetailsOpen, layout.DetailsWidth = m.details.open, m.details.width
	if layout.Rail == nil {
		layout.Rail = viewstate.DefaultToolLayout().Rail
	}
	layout.PanelHeights, layout.Views = maps.Clone(m.hub.heights), maps.Clone(layout.Views)
	layout.Rail = slices.Clone(layout.Rail)
	memory := viewstate.Memory{Version: viewstate.Format, Layout: layout, Activity: m.activity.view.ID()}
	if m.activity.view == activitySettings {
		memory.BeforeSettings = m.settings.priorView.ID()
		memory.BeforeSettingsHidden = m.settings.priorHidden
	}
	memory.GitBranchFavorites = m.git.branchFavorites.capture()
	memory.MinimizedAgents, memory.OpenedAgents, memory.MinimizedAgentTabs = m.AgentView.Choices()
	memory.SelectedAgent, memory.AgentShown = m.AgentView.ActiveID(), m.activeAgentTabID() != ""
	if memory.SelectedAgent == "" && slices.Contains(memory.OpenedAgents, m.savedViews.agent) && !m.AgentView.IsHidden(m.savedViews.agent) {
		memory.SelectedAgent = m.savedViews.agent
	}
	memory.MinimizedAgents = slices.DeleteFunc(memory.MinimizedAgents, m.incognitoAgent)
	memory.MinimizedAgentTabs = slices.DeleteFunc(memory.MinimizedAgentTabs, m.incognitoAgent)
	memory.OpenedAgents = slices.DeleteFunc(memory.OpenedAgents, m.incognitoAgent)
	if m.incognitoAgent(memory.SelectedAgent) {
		memory.SelectedAgent, memory.AgentShown = "", false
	}
	for id, folded := range m.agents.folded {
		switch {
		case m.incognitoAgent(id):
		case folded:
			memory.FoldedAgents = append(memory.FoldedAgents, id)
		default:
			memory.UnfoldedAgents = append(memory.UnfoldedAgents, id)
		}
	}
	slices.Sort(memory.FoldedAgents)
	slices.Sort(memory.UnfoldedAgents)
	if m.tree.hiddenChoice != nil {
		show := *m.tree.hiddenChoice
		memory.ShowHiddenFiles = &show
	}
	memory.SidebarHidden = m.Tree != nil && !m.Tree.Visible
	if m.savedViews.sidebarHidden != nil && memory.SidebarHidden {
		memory.SidebarHidden = *m.savedViews.sidebarHidden
	}
	memory.Panes, memory.PaneLayout, memory.ActivePane, _ = m.captureViewPanes()
	m.captureEditorFolds(memory.Panes)
	memory.Settings, memory.SettingsScope = m.captureSettingsPlacement(), m.capturedSettingsScope()
	memory.FileSort = fileSortMemory(m.panes.filePickerSort)
	return memory
}

type viewMemorySaveMsg struct{ generation uint64 }
type viewMemorySavedMsg struct {
	generation, version uint64
	err                 error
}

// noteViewMemoryChange is the single save trigger, run at the end of Update.
func (m *App) noteViewMemoryChange() tea.Cmd {
	// The tree owns its toggle (Ctrl+., its menu); a value that differs from
	// the setting is this client's choice.
	if m.Tree != nil && m.Tree.Model != nil {
		if show := m.Tree.Model.ShowHidden(); show != m.tree.showHidden() {
			m.tree.hiddenChoice = &show
		}
	}
	if m.Tree != nil && m.Tree.Visible {
		m.savedViews.sidebarHidden = nil
	}
	m.observeViewMemory()
	if m.savedViews.unreported && !m.savedViews.saving && m.connectionHealth().status.State == "connected" {
		// The link is back: report what the user opened and closed meanwhile.
		m.savedViews.unreported, m.savedViews.failedVersion = false, 0
	}
	// A shell without a client profile has nowhere to store choices.
	if m.savedViews.store != nil && m.savedViews.version > max(m.savedViews.savedVersion, m.savedViews.failedVersion) && !m.savedViews.saving {
		return m.queueViewMemorySave()
	}
	return nil
}

// A switch can capture the departing view before the end of Update, and
// shutdown need not receive another Update after a close.
func (m *App) observeViewMemory() {
	if marks := m.viewMemoryMarks(); marks != m.savedViews.marked {
		if marks.openFiles != m.savedViews.marked.openFiles && m.savedViews.opened != nil {
			for _, path := range m.openFiles() {
				m.savedViews.opened[path] = true
			}
		}
		m.savedViews.marked = marks
		m.savedViews.version++
	}
}

func (m *App) queueViewMemorySave() tea.Cmd {
	if m.savedViews.saveQueued {
		return nil
	}
	m.savedViews.saveQueued = true
	generation := m.workspaces.switchGen.Load()
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return viewMemorySaveMsg{generation: generation} })
}

func (m *App) saveViewMemoryCmd() tea.Cmd {
	write := m.viewMemoryWrite()
	generation, version := m.workspaces.switchGen.Load(), m.savedViews.version
	m.savedViews.saving = true
	return func() tea.Msg { return viewMemorySavedMsg{generation, version, write()} }
}

// viewMemoryWrite captures the snapshot on Update; the returned write runs
// off Update and is safe to call after the App moved to another workspace.
func (m *App) viewMemoryWrite() func() error {
	if m.savedViews.store != nil {
		m.observeViewMemory()
	}
	store, version := m.savedViews.store, m.savedViews.version
	if store == nil || version <= m.savedViews.savedVersion {
		return func() error { return nil }
	}
	raw, err := json.Marshal(m.captureViewMemory())
	shown := viewstate.Shown{Files: m.openFiles(), Opened: slices.Collect(maps.Keys(m.savedViews.opened)), Starting: m.panes.restoring > 0, Phone: m.compactShell()}
	return func() error {
		if err != nil {
			return err
		}
		return store.Save(version, raw, shown)
	}
}

// flushViewMemory is the teardown barrier: it stores the latest choices
// before the profile is released.
func (m *App) flushViewMemory() {
	if err := m.viewMemoryWrite()(); err == nil {
		m.savedViews.savedVersion = m.savedViews.version
	}
}
