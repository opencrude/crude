package viewmodel

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"crude/tui/viewstate"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
)

// viewMemoryMarks are the cheap observations that decide whether a choice
// changed this update. Comparing them once per Update is the single save
// trigger for every choice below; no mutation site tracks versions itself.
type viewMemoryMarks struct {
	agents             uint64
	selected           string
	folds              uint64
	showHidden         int8
	sidebar            bool
	activity           activitybar.View
	panes              uint64
	gitBranchFavorites uint64
}

func (m *App) viewMemoryMarks() viewMemoryMarks {
	marks := viewMemoryMarks{agents: m.AgentView.Revision(), selected: m.AgentView.ActiveID(), folds: m.agentFoldRevision, activity: m.activityView, panes: m.paneMemoryMark()}
	marks.gitBranchFavorites = m.gitBranchFavorites.revision
	if m.treeHiddenChoice != nil {
		marks.showHidden = 1
		if *m.treeHiddenChoice {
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
	m.gitBranchFavorites.install(memory.GitBranchFavorites)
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
	m.toolLayout = layout
	m.workspacePanelHeights = maps.Clone(layout.PanelHeights)
	if m.activityBar != nil {
		m.activityBar.SetOrder(layout.Rail)
	}
	m.AgentView.Remember(memory.MinimizedAgents, memory.OpenedAgents, memory.MinimizedAgentTabs)
	m.rememberedAgent = memory.SelectedAgent
	m.agentFolded = make(map[string]bool, len(memory.FoldedAgents))
	for _, id := range memory.FoldedAgents {
		m.agentFolded[id] = true
	}
	m.treeHiddenChoice = memory.ShowHiddenFiles
	if m.Tree != nil {
		m.rememberedSidebarHidden = nil
		m.Tree.Visible = !memory.SidebarHidden
		if m.launchFile != "" {
			m.rememberedSidebarHidden = &memory.SidebarHidden
			m.Tree.Visible = false
		}
		if m.sidebarScreen != nil {
			// No search is active in a freshly built view, so no command.
			_ = m.sidebarScreen.SetShowHidden(m.treeShowHidden())
		} else if m.Tree.Model != nil {
			m.Tree.Model.SetShowHidden(m.treeShowHidden())
		}
	}
	view, ok := activitybar.ViewFromID(memory.Activity)
	if !ok {
		view = m.activityView
	}
	// Select the view first so setActivity does not capture the previous
	// view's geometry into the layout just installed.
	m.activityView = view
	m.setActivity(view, false)
	if m.launchFile != "" {
		if memory.PaneLayout == nil || len(memory.Panes) == 0 {
			memory.Panes = []viewstate.Pane{{}}
			memory.PaneLayout = &viewstate.PaneNode{}
			memory.ActivePane = 0
		}
		if memory.ActivePane < 0 || memory.ActivePane >= len(memory.Panes) {
			memory.ActivePane = 0
		}
	}
	m.restoreViewPanes(memory)
	m.viewMemoryVersion, m.viewMemorySavedVersion = 0, 0
	m.viewMemorySaveQueued, m.viewMemorySaving = false, false
	m.viewMemoryMarked = m.viewMemoryMarks()
}

// loadViewMemoryNow binds and installs memory before the first frame. Call
// off Update. A failed read shows the default view and is reported once the
// program runs; it never blocks startup.
func (m *App) loadViewMemoryNow() {
	if client := m.composerDraftClient; client != nil {
		m.viewMemory = viewstate.NewStore(client.store, client.attachment, client.workspaceID)
	} else {
		m.viewMemory = nil
	}
	memory, err := m.viewMemory.Load()
	m.viewMemoryLoadErr = err
	m.installViewMemory(memory)
}

// viewMemoryArrival is the destination workspace's memory, read off Update
// while the attachment was prepared.
type viewMemoryArrival struct {
	store  *viewstate.Store
	memory viewstate.Memory
	err    error
}

func (m *App) reportViewMemoryLoadError() {
	if err := m.viewMemoryLoadErr; err != nil && m.Feedback != nil {
		m.viewMemoryLoadErr = nil
		m.Feedback.NotifyError("Your layout and view choices could not be loaded. Crude shows the default view: " + err.Error())
	}
}

// treeShowHidden is this client's explicit choice, else the setting.
func (m *App) treeShowHidden() bool {
	if m.treeHiddenChoice != nil {
		return *m.treeHiddenChoice
	}
	return m.treeHiddenSetting
}

func (m *App) captureViewMemory() viewstate.Memory {
	m.captureToolView()
	layout := m.toolLayout
	if layout.Rail == nil {
		layout.Rail = viewstate.DefaultToolLayout().Rail
	}
	layout.PanelHeights, layout.Views = maps.Clone(m.workspacePanelHeights), maps.Clone(layout.Views)
	layout.Rail = slices.Clone(layout.Rail)
	memory := viewstate.Memory{Version: viewstate.Format, Layout: layout, Activity: m.activityView.ID()}
	memory.GitBranchFavorites = m.gitBranchFavorites.capture()
	memory.MinimizedAgents, memory.OpenedAgents, memory.MinimizedAgentTabs = m.AgentView.Choices()
	memory.SelectedAgent = m.AgentView.ActiveID()
	if memory.SelectedAgent == "" {
		memory.SelectedAgent = m.rememberedAgent
	}
	for id := range m.agentFolded {
		memory.FoldedAgents = append(memory.FoldedAgents, id)
	}
	slices.Sort(memory.FoldedAgents)
	if m.treeHiddenChoice != nil {
		show := *m.treeHiddenChoice
		memory.ShowHiddenFiles = &show
	}
	memory.SidebarHidden = m.Tree != nil && !m.Tree.Visible
	if m.rememberedSidebarHidden != nil && memory.SidebarHidden {
		memory.SidebarHidden = *m.rememberedSidebarHidden
	}
	memory.Panes, memory.PaneLayout, memory.ActivePane, _ = m.captureViewPanes()
	m.captureEditorFolds(memory.Panes)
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
		if show := m.Tree.Model.ShowHidden(); show != m.treeShowHidden() {
			m.treeHiddenChoice = &show
		}
	}
	if m.Tree != nil && m.Tree.Visible {
		m.rememberedSidebarHidden = nil
	}
	if marks := m.viewMemoryMarks(); marks != m.viewMemoryMarked {
		m.viewMemoryMarked = marks
		m.viewMemoryVersion++
	}
	// A shell without a client profile has nowhere to store choices.
	if m.viewMemory != nil && m.viewMemoryVersion > m.viewMemorySavedVersion && !m.viewMemorySaving {
		return m.queueViewMemorySave()
	}
	return nil
}

func (m *App) queueViewMemorySave() tea.Cmd {
	if m.viewMemorySaveQueued {
		return nil
	}
	m.viewMemorySaveQueued = true
	generation := m.workspaceSwitchGen.Load()
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return viewMemorySaveMsg{generation: generation} })
}

func (m *App) saveViewMemoryCmd() tea.Cmd {
	write := m.viewMemoryWrite()
	generation, version := m.workspaceSwitchGen.Load(), m.viewMemoryVersion
	m.viewMemorySaving = true
	return func() tea.Msg { return viewMemorySavedMsg{generation, version, write()} }
}

// viewMemoryWrite captures the snapshot on Update; the returned write runs
// off Update and is safe to call after the App moved to another workspace.
func (m *App) viewMemoryWrite() func() error {
	store, version := m.viewMemory, m.viewMemoryVersion
	if store == nil || version <= m.viewMemorySavedVersion {
		return func() error { return nil }
	}
	raw, err := json.Marshal(m.captureViewMemory())
	return func() error {
		if err != nil {
			return err
		}
		return store.Save(version, raw)
	}
}

// flushViewMemory is the teardown barrier: it stores the latest choices
// before the profile is released.
func (m *App) flushViewMemory() {
	if err := m.viewMemoryWrite()(); err == nil {
		m.viewMemorySavedVersion = m.viewMemoryVersion
	}
}
