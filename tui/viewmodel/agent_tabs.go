package viewmodel

import (
	"context"
	"slices"
	"time"

	"crude/tui/agentnav"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/statuscenter"
	"crude/workspace"
)

func (m *App) AddOrchestrator(orchID string) {
	m.receiveOrchestrator(orchID, paneMenuOwner{})
}

func (m *App) receiveOrchestrator(orchID string, destination paneMenuOwner) {
	if m.agents.closing[orchID] != nil {
		return
	}
	if _, remote := m.ws.(shellport.Replica); remote && m.ws.AgentMgr().Node(orchID) == nil {
		if m.agents.pendingOrchestrators == nil {
			m.agents.pendingOrchestrators = make(map[string]paneMenuOwner)
		}
		m.agents.pendingOrchestrators[orchID] = destination
		return
	}
	delete(m.agents.pendingOrchestrators, orchID)
	if destination.win != nil {
		if !destination.valid(m) {
			m.addOrchestrator(orchID, false)
			return
		}
		active := m.Win.ActiveGroup()
		// Inventory may have reached the shell before the receipt.
		if tab := m.Win.TabByTitle(m.agentTabTitle(orchID)); tab != nil && tab.Group != destination.group {
			m.Win.MoveTabToGroup(tab.ID, destination.group, 0)
		}
		m.Win.FocusGroup(destination.group)
		if active != destination.group {
			defer m.focusMainGroup(active)
		}
	}
	m.addOrchestrator(orchID, true)
}

// addOrchestrator surfaces inventory without allowing peer-created roots to
// steal this shell's selection or editor focus.
func (m *App) addOrchestrator(orchID string, activate bool) {
	if workspace.SessionIsErrand(m.ws.SessionsByAgent()[orchID]) {
		// Errand arrives minimized unless the user asked to open it; then it
		// opens as a normal agent tab.
		activate = activate || m.errand.openRequested
		m.errand.openRequested = false
		m.prepareErrandAgent(orchID, activate)
	}
	if !activate {
		m.ensureAgentProjection(orchID)
		for _, childID := range agentnav.SubtreeIDs(m.ws.AgentMgr().Node(orchID)) {
			if childID == orchID {
				continue
			}
			m.ensureAgentProjection(childID)
			m.syncAgentMessages(childID, false)
		}
		m.syncAgentMessages(orchID, false)
		m.syncAgentWindowTabs()
		return
	}
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	m.launcher.screen = nil
	m.ActivateSessionByAgent(orchID)
	m.ws.RegisterAgentRoot(orchID)
	m.ensureAgentProjection(orchID)
	m.ws.HydrateSubAgents(orchID)
	// Cold lifecycle preparation may have installed child inventory before the
	// shell sees it. Sync its transcript without creating a tab choice.
	for _, childID := range agentnav.SubtreeIDs(m.ws.AgentMgr().Node(orchID)) {
		if childID == orchID {
			continue
		}
		m.ensureAgentProjection(childID)
		m.syncAgentMessages(childID, false)
	}
	m.syncAgentMessages(orchID, false)
	m.syncAgentStatusInventory()
	m.RestoreAgent(orchID)
	m.syncAgentWindowTabs()
	m.activateAgentWindowTab(orchID)
	m.finishWorkspaceResume()
	m.offerGoalResume(orchID)
	m.runDetachedAsyncCmd(m.finishAskChat(orchID))
}

// ensureAgentProjection binds a local renderer to existing canonical inventory.
// It never constructs another AgentState or replaces a live conversation.
func (m *App) ensureAgentProjection(id string) {
	node := m.ws.AgentMgr().Node(id)
	if node == nil || node.State == nil || m.subPaneProjections == nil {
		return
	}
	projection := m.subPaneProjections.Existing(id)
	if projection == nil {
		projection = m.subPaneProjections.Get(id, subpane.PaneAgent)
		// Body rows, scrollbar state, and copy must come from the same
		// embedding, even if a tab already exists for this inventory entry.
		embedded := m.subPaneProjections.ForOwner(id)
		projection.renderer.SetSubPaneContentFn(m.subPaneContentForRegistry(embedded))
	}
	projection.renderer.SetUsername(m.ws.Username())
}

func (m *App) RemoveOrchestrator(orchID string) {
	m.cleanupAgent(orchID)
}

// minimizeAgent hides an agent's tab while every piece of its state stays
// alive: the orchestrator keeps running, the conversation, panes, scroll
// offsets, and session deck are retained, and the agent is listed in the
// Agents panel so one click brings it back. Closing a tab must never kill
// work in flight; terminating is the explicit cleanupAgent path.
func (m *App) minimizeAgent(agentID string) {
	m.minimizeAgentView(agentID, true)
}

func (m *App) minimizeAgentView(agentID string, family bool) {
	ids := m.AgentView.Minimize(agentID, family)
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if m.Win == nil {
			break
		}
		if tab := m.Win.TabByTitle(m.agentTabTitle(id)); tab != nil {
			m.Win.CloseTabByID(tab.ID)
		}
	}
	m.refreshActivityList()
}

type unusedAgentClose struct {
	node    *agentstate.Node
	session *workspace.Session
	apply   func() bool
}

type unusedAgentClosedMsg struct {
	request *unusedAgentClose
	closed  bool
}

// closeAgentTab always hides the tab immediately. Only the creating window
// can also offer an unused root for retirement. No draft crosses the wire.
func (m *App) closeAgentTab(id string, family bool) tea.Cmd {
	defer m.minimizeAgentView(id, family)
	node := m.ws.AgentMgr().Node(id)
	owner := m.ws.SessionsByAgent()[id]
	if !owner.UnusedRoot(node) ||
		m.agents.closing[id] != nil || m.agents.privacyPending == id ||
		m.composer.inputAdmissionPending(id) || len(m.composer.firstInputs[id]) != 0 {
		return nil
	}
	draft := m.draftModel(owner.SessionID)
	if draft == nil || draft.HasDraftText() || draft.HasPendingPastes() || len(draft.SnapshotReferenceIDs()) != 0 {
		return nil
	}
	run, apply := m.ws.PrepareUnusedAgentClose(id)
	if run == nil {
		return nil
	}
	request := &unusedAgentClose{node: node, session: owner, apply: apply}
	if m.agents.closing == nil {
		m.agents.closing = make(map[string]*unusedAgentClose)
	}
	m.agents.closing[id] = request
	client := m.composer.draftClient
	var pending *composerDraftRecord
	if state := m.composer.draftOwners[owner.SessionID]; state != nil && state.loading {
		pending = state.record
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		msg := unusedAgentClosedMsg{request: request}
		if pending != nil {
			// A just-opened tab can close before its private draft arrives.
			// A blank placeholder is not proof of an empty composer.
			if !pending.empty(ctx, client) {
				return msg
			}
		}
		msg.closed = run(ctx)
		return msg
	})
}

func (m *App) applyUnusedAgentClose(msg unusedAgentClosedMsg) {
	r := msg.request
	id := r.node.ID
	if m.agents.closing[id] != r {
		return
	}
	if !msg.closed || r.apply != nil && !r.apply() {
		delete(m.agents.closing, id)
		return
	}
	m.finishUnusedAgentCloses()
}

// The receipt and the replica removal may arrive in either order. Never
// unhide a retiring tab in the interval, or touch a replacement session.
func (m *App) finishUnusedAgentCloses() {
	for id, r := range m.agents.closing {
		if m.ws.AgentMgr().Node(id) == r.node {
			continue
		}
		delete(m.agents.closing, id)
		m.AgentView.ForgetSubtree(r.node)
		if m.ws.AgentMgr().Node(id) != nil || m.ws.SessionsByID()[r.session.SessionID] != nil {
			continue
		}
		if m.ActiveSession == r.session {
			m.ActiveSession = nil
		}
		if m.composer.hydratedFor == r.session {
			m.composer.hydratedFor = nil
			m.composer.draftEpoch++
			m.composer.input = m.composer.input.NewDraft()
		}
		delete(m.composer.draftOwners, r.session.SessionID)
		m.sessions.projections.Remove(r.session)
		m.releaseAgentViews(id)
		m.refreshActivityList()
	}
}

// terminateAgent stops the runtime and releases its live views. The core
// keeps the saved conversation.
func (m *App) terminateAgent(agentID string) tea.Cmd {
	if agentID == "" || m.ws.AgentMgr() == nil || m.ws.AgentMgr().Node(agentID) == nil {
		return nil
	}
	defer m.releaseTabBarFocus()
	m.cleanupAgent(agentID)
	m.handleTabSwitch()
	m.refreshActivityList()
	m.showLauncherIfEmpty()
	return nil
}

// showLauncherIfEmpty returns the docked main area to the workspace launcher
// when no tab remains there. Tabs in windows do not hide it. This reads local
// tab state, not the connected replica's inventory: the core removes a
// terminated agent asynchronously after the shell has already closed its tab.
func (m *App) showLauncherIfEmpty() {
	if m == nil || m.Win == nil || m.launcher.screen != nil || !m.mainAreaEmpty() {
		return
	}
	m.openLauncher()
	m.LastInteractionTime = time.Now()
}

// restoreAgent re-surfaces a minimized agent and focuses its tab.
func (m *App) restoreAgent(agentID string) {
	if agentID == "" || m.agents.closing[agentID] != nil || m.ws.AgentMgr() == nil || m.ws.AgentMgr().Node(agentID) == nil {
		return
	}
	// The launcher only exists while nothing is surfaced; a restored agent
	// takes the main content area back.
	m.launcher.screen = nil
	if m.phoneChrome() {
		m.showPhoneMain() // the chat takes the phone's screen
	}
	m.switchToAgentView(agentID)
	m.refreshActivityList()
}

// cleanupAgent removes all state for a given agent orchestrator or sub-agent.
// Removing an orchestrator is a subtree operation: every descendant tab,
// pane, projection, scroll snapshot, and status entry must disappear in the
// same update as the AgentManager tree. Otherwise the status bar can report a
// sleeping child after the Agents panel has already lost its parent tree.
func (m *App) cleanupAgent(agentID string) {
	ids := []string{agentID}
	if m.ws.AgentMgr() != nil {
		if node := m.ws.AgentMgr().Node(agentID); node != nil {
			ids = agentnav.SubtreeIDs(node)
		}
	}
	for intent := range m.composer.admissions {
		if slices.Contains(ids, intent.AgentID) {
			delete(m.composer.admissions, intent)
		}
	}

	// Workspace.CloseAgent needs the tree and session ownership maps intact
	// to route backend cancellation and persist a recoverable session row.
	for _, state := range append([]*agentPromptState(nil), m.agents.prompts...) {
		if slices.Contains(ids, state.request.agentID) {
			m.removeAgentPrompt(state)
		}
	}
	for _, id := range ids {
		if node := m.ws.AgentMgr().Node(id); node != nil && node.State != nil {
			m.clearThinkingPresentationOwner(node.State)
		}
	}
	owner := m.ws.SessionsByAgent()[agentID]
	m.ws.CloseAgent(agentID)
	if _, remote := m.ws.(shellport.Replica); !remote && owner != nil {
		m.sessions.projections.Remove(owner)
		m.jobsChanged()
	}
	if m.ws.AgentMgr() != nil {
		if _, remote := m.ws.(shellport.Replica); remote {
			// A connected shell keeps the replica node until the core publishes
			// its removal. Hide it now so default visibility cannot reopen a tab
			// or keep mainAreaEmpty looking occupied in the meantime.
			m.AgentView.SetHidden(agentID, true)
		} else {
			m.AgentView.ForgetSubtree(m.ws.AgentMgr().Node(agentID))
		}
		m.ws.ForgetAgentInventory(agentID)
	}

	for _, id := range ids {
		m.releaseAgentViews(id)
	}
}

func (m *App) releaseAgentViews(id string) {
	if m.panes.layout != nil {
		if view := m.panes.layout.agentViews[id]; view != nil {
			for tabID, candidate := range m.panes.layout.views {
				if candidate == view {
					delete(m.panes.layout.views, tabID)
				}
			}
			delete(m.panes.layout.agentViews, id)
		}
	}
	if m.subPaneProjections != nil {
		m.subPaneProjections.Remove(id)
	}
	if m.Win != nil {
		if tab := m.Win.TabByTitle(m.agentTabTitle(id)); tab != nil {
			m.Win.CloseTabByID(tab.ID)
		}
	}
}

func (m *App) activeMsgList() *chatprojection.Renderer {
	n := m.AgentView.ActiveNode()
	if n == nil {
		return nil
	}
	if p := m.subPaneProjections.Existing(n.ID); p != nil {
		return p.renderer
	}
	return nil
}

// archiveSubAgentTab is this shell's completion policy, not runtime settlement.
func (m *App) archiveSubAgentTab(agentID string) {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil {
		return
	}
	for _, id := range agentnav.SubtreeIDs(node) {
		m.dismissAgentPromptFor(id)
	}
	if tab := m.Win.TabByTitle(m.agentTabTitle(agentID)); tab != nil {
		m.Win.CloseTabByID(tab.ID)
	}
	m.AgentView.Archive(node)
	if node.Parent != nil {
		m.subPaneProjections.InvalidateSubPane(node.Parent.ID, agentID)
	}
	if !m.Win.IsOpen() {
		m.setMode(ModeChat)
	}
	m.handleTabSwitch()
}

// anyAgentAnimating adds turns that are stopping, whose live status still moves.
func (m *App) anyAgentAnimating() bool {
	for _, node := range m.ws.AgentMgr().AllNodes() {
		if node != nil && node.State != nil && (node.State.IsActive() || node.State.Cancelling) {
			return true
		}
	}
	return false
}

func (m *App) setMode(newMode workspace.Mode) {
	oldMode := m.OverlayState.Current()
	if m.ws.Logger() != nil {
		m.ws.Logger().Debug("UI", "mode_switch", "from", modeName(oldMode), "to", modeName(newMode))
	}
	m.OverlayState.Set(newMode)
	if ml := m.activeMsgList(); ml != nil {
		ml.InvalidateAllMessages()
	}
	m.clearChatPointerState()
	switch newMode {
	case ModeTextOverlay:
		m.openTextOverlayWindow()
	case ModeFilePicker:
		m.openFilePickerWindow()
	case ModeChat:
		m.overlayHost.Close(ui.OverlayTextOverlay)
		m.overlayHost.Close(ui.OverlayFilePicker)
	}
}

func (m *App) activeMessageList() *chatprojection.Renderer {
	activeML := m.activeMsgList()
	if activeML != nil {
		return activeML
	}
	// Fallback: use any available agent's projection MessageList
	for _, n := range m.ws.AgentMgr().AllNodes() {
		if p := m.subPaneProjections.Existing(n.ID); p != nil {
			return p.renderer
		}
	}
	return nil
}

func (m *App) switchToAgentView(agentID string) {
	if m.agents.closing[agentID] != nil {
		return
	}
	if agentID == "" {
		m.AgentView.ClearActive()
	} else if n := m.ws.AgentMgr().Node(agentID); n != nil && n.State != nil {
		// Selecting a minimized agent is how the user brings it back.
		if m.AgentView.IsHidden(n.ID) {
			m.RestoreAgent(agentID)
		} else {
			m.AgentView.SetActive(agentID)
		}
		m.ActivateSessionByAgent(agentID)
	}

	curr := m.AgentView.ActiveID()
	m.syncAgentWindowTabs()
	if curr != "" {
		m.activateAgentWindowTab(curr)
	}
}

// agentTabTitle returns the window tab title for an agent.
// Uses the full agentID to guarantee uniqueness (no truncation).
// Human-readable display names are set via DisplayTitle on the tab.
func (m *App) agentTabTitle(agentID string) string {
	if agentID == "" {
		return "agent:main"
	}
	return "agent:" + agentID
}

// isAgentTabTitle checks if a window tab title is an agent tab.
func (m *App) isAgentTabTitle(title string) bool {
	return len(title) > 6 && title[:6] == "agent:"
}

// agentIDFromTabTitle extracts the agent ID from a window tab title.
// Since tab titles now use the full agentID, parsing is direct.
func (m *App) agentIDFromTabTitle(title string) string {
	if !m.isAgentTabTitle(title) {
		return ""
	}
	return title[6:]
}

// activateAgentWindowTab makes agentID the selected window tab and the
// painted main view. Explicit user actions (New Agent, restore, existing
// orchestrator re-entry) must call this even when an editor tab is open;
// otherwise the session exists only in AgentMgr until every editor tab is
// closed. Background syncAgentWindowTabs must not call it.
func (m *App) activateAgentWindowTab(agentID string) {
	if agentID == "" || m.Win == nil {
		return
	}
	title := m.agentTabTitle(agentID)
	tab := m.Win.TabByTitle(title)
	if tab == nil {
		return
	}
	m.launcher.screen = nil
	if m.FocusStack != nil {
		m.FocusStack.Clear()
	}
	idx := m.Win.IndexOf(tab.ID)
	if m.Win.ActiveIndex() != idx {
		m.Win.SwitchTo(idx)
	}
	m.handleTabSwitch()
}

func (m *App) keepWindowTab(id window.TabID) {
	if id == 0 || m.Win == nil {
		return
	}
	idx := m.Win.IndexOf(id)
	if idx >= 0 && m.Win.ActiveIndex() != idx {
		m.Win.SwitchTo(idx)
	}
}

// syncAgentWindowTabs creates/removes window tabs to match the current agent set.
// Every visible agent gets its own tab, including while an editor is the
// painted view; skipping creation there was the New Agent-while-editing bug.
//
// This function is structural only: it never chooses a tab. The Window's
// selected tab is preserved, then handleTabSwitch derives every active view
// and prompt target from that one authority. Explicit user actions call
// activateAgentWindowTab separately.
func (m *App) syncAgentWindowTabs() {
	preserveGroup := m.Win.ActiveGroup()
	var added []window.TabID
	var preserveTab window.TabID
	if active := m.Win.ActiveTab(); active != nil {
		preserveTab = active.ID
	}

	// If no surfaced agents exist, purge agent tabs and return. Minimized
	// agents are still in the manager but own no tab.
	if m.AgentView.VisibleCount() == 0 {
		m.purgeAgentTabs()
		m.EditorState.TabSnapshotCache = ""
		m.keepWindowTab(preserveTab)
		m.handleTabSwitch()
		m.showLauncherIfEmpty()
		return
	}

	tabViews := m.AgentTabViews()
	viewByID := make(map[string]workspace.TabView, len(tabViews))
	for _, view := range tabViews {
		viewByID[view.ID] = view
	}

	// Every visible agent in the canonical manager order owns one tab. Pane
	// creation and tab creation must not be separate authorities: that split
	// previously left selectable agents without tabs and stale tabs without a
	// prompt target.
	for _, id := range m.AgentView.TabOrder() {
		n := m.ws.AgentMgr().Node(id)
		if n == nil || m.AgentView.IsHidden(n.ID) {
			continue
		}
		view, ok := viewByID[id]
		if !ok {
			continue
		}
		title := m.agentTabTitle(id)
		if m.Win.TabByTitle(title) == nil {
			// New background children follow their parent's group, not an
			// unrelated editor or deliberately empty pane the user is using.
			if n.Parent != nil {
				if parent := m.Win.TabByTitle(m.agentTabTitle(n.Parent.ID)); parent != nil {
					m.Win.FocusGroup(parent.Group)
				}
			}
			added = append(added, m.Win.OpenTabInactive(title, "", true).ID)
			m.Win.FocusGroup(preserveGroup)
		}
		if tab := m.Win.TabByTitle(title); tab != nil {
			displayLabel := view.DisplayTitle
			if tab.DisplayTitle != displayLabel {
				m.Win.SetTabDisplayTitleByIndex(m.Win.IndexOf(tab.ID), displayLabel)
			}
		}
	}

	m.purgeStaleAgentTabs()
	// Position newly discovered agents next to their family, without sorting
	// existing tabs back over a deliberate user reorder.
	order := m.AgentView.TabOrder()
	ids := make([]window.TabID, 0, len(order))
	for _, id := range order {
		if tab := m.Win.TabByTitle(m.agentTabTitle(id)); tab != nil {
			ids = append(ids, tab.ID)
		}
	}
	if len(added) > 0 {
		freshSet := make(map[window.TabID]bool, len(added))
		for _, id := range added {
			freshSet[id] = true
		}
		stable := make([]window.TabID, 0, len(ids))
		for _, tab := range m.Win.Tabs() {
			if m.isAgentTabTitle(tab.Title) && !freshSet[tab.ID] {
				stable = append(stable, tab.ID)
			}
		}
		for _, fresh := range added {
			insert := len(stable)
			for position, id := range ids {
				if id != fresh {
					continue
				}
				for previous := position - 1; previous >= 0; previous-- {
					found := false
					for index, old := range stable {
						if old == ids[previous] {
							insert = index + 1
							found = true
							break
						}
					}
					if found {
						break
					}
				}
				break
			}
			stable = append(stable, 0)
			copy(stable[insert+1:], stable[insert:])
			stable[insert] = fresh
		}
		m.Win.OrderTabsSubset(stable)
	}
	m.keepWindowTab(preserveTab)
	m.handleTabSwitch()
}

func (m *App) activeAgentTabID() string {
	if m == nil || m.Win == nil {
		return ""
	}
	tab := m.Win.ActiveTab()
	if tab == nil || !m.isAgentTabTitle(tab.Title) {
		return ""
	}
	id := m.agentIDFromTabTitle(tab.Title)
	if node := m.ws.AgentMgr().Node(id); node != nil && !m.AgentView.IsHidden(node.ID) {
		return id
	}
	return ""
}

// Resolve status at projection time, not when the agent tab was opened.
func (m *App) tabStatus(tab window.Tab) ui.TabStatus {
	id := m.agentIDFromTabTitle(tab.Title)
	if id == "" {
		return ui.TabStatus{}
	}
	node := m.ws.AgentMgr().Node(id)
	icon := ""
	if node != nil && m.rootHost.Tokens().NerdFont() {
		icon = m.chatIcon(node)
	}
	status := m.liveAgentState(node).tabStatus(icon)
	if kind := m.chatKindIcon(id); icon != "" && kind.Nerd != "" {
		status.Mark, status.MarkColor = kind.Nerd, agentQuietTone
	}
	return status
}

// agentTabStatus is the tab decoration of one phase, shared with prompt tabs.
func agentTabStatus(phase statuscenter.AgentPhase) ui.TabStatus {
	return stateOfAgentPhase(statuscenter.AgentStatusSnapshot{Phase: phase}).tabStatus("")
}

// The old root can disappear from the replica before the clear receipt.
// Keep its destination pane even when this was its last tab.
func (m *App) retireAgentTab(id window.TabID) {
	if m.sessions.replacingTab == id {
		m.sessions.replacingTab = 0
		m.Win.CloseTabForReplacement(id)
		return
	}
	m.Win.CloseTabByID(id)
}

// purgeAgentTabs closes all agent window tabs in a single pass.
func (m *App) purgeAgentTabs() {
	for i := m.Win.TabCount() - 1; i >= 0; i-- {
		tabs := m.Win.Tabs()
		if i >= len(tabs) {
			continue
		}
		if m.isAgentTabTitle(tabs[i].Title) {
			m.retireAgentTab(tabs[i].ID)
		}
	}
}

// purgeStaleAgentTabs closes agent tabs for agents that no longer exist or
// were minimized. Completed agents remain valid review surfaces when reopened.
func (m *App) purgeStaleAgentTabs() {
	for i := m.Win.TabCount() - 1; i >= 0; i-- {
		tabs := m.Win.Tabs()
		if i >= len(tabs) {
			continue
		}
		if m.isAgentTabTitle(tabs[i].Title) {
			agentID := m.agentIDFromTabTitle(tabs[i].Title)
			n := m.ws.AgentMgr().Node(agentID)
			if n == nil || m.AgentView.IsHidden(n.ID) {
				m.retireAgentTab(tabs[i].ID)
			}
		}
	}
}
