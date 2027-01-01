package viewmodel

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/input"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/confirmation"
	"crude/tui/screens/imageviewer"
	"crude/tui/screens/largeview"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/pdfview"
	"crude/tui/screens/question"
	"crude/tui/screens/sceneview"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shelltree"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace/agentstate"
)

const (
	activityFiles      = activitybar.ViewFiles
	activityAgents     = activitybar.ViewAgents
	activityWorkspaces = activitybar.ViewWorkspaces
	activityRemotes    = activitybar.ViewRemotes
	activitySettings   = activitybar.ViewSettings
)

// compactShell selects one surface at a time without rewriting the desktop layout.
func (m *App) compactShell() bool {
	return m.width > 0 && (m.phoneChrome() || ui.CompactWidth(m.usableWidth()))
}

// phoneRailWidth is the navigation rail of a phone on its side: a touch
// target around each icon.
const phoneRailWidth = 8

// activityChromeWidth is the width of the navigation at the left edge: the
// activity bar of a desktop or the rail of a phone on its side. The rail
// gives way to the on-screen keyboard, as the tab bar does.
func (m *App) activityChromeWidth() int {
	if m == nil || m.width <= 0 {
		return 0
	}
	if m.phoneSideways() {
		if m.viewer.keyboard.Shown() {
			return 0
		}
		return phoneRailWidth
	}
	if m.activity.bar == nil || m.compactShell() {
		return 0
	}
	return activitybar.Width
}

func (m *App) sidebarHitWidth() int {
	w := m.frameLeftCol() + m.activityChromeWidth()
	if m.sidebarHostVisible() && m.Tree != nil {
		w += m.sidebarPanelWidth() + 1
	}
	return w
}

func (m *App) sidebarPanelWidth() int {
	if m == nil || m.Tree == nil {
		return 0
	}
	if m.compactShell() {
		frame := m.frameInsets()
		return max(0, m.width-frame.Left-frame.Right-m.activityChromeWidth()-1)
	}
	width := m.Tree.Width
	if m.width > 0 {
		width = min(width, m.sidebarWidthLimit())
	}
	return max(0, width)
}

// compactSettings lets the shared Settings navigator or its selected page
// use the content column, instead of squeezing both into a phone-size grid.
func (m *App) compactSettings() bool {
	return m.activity.view == activitySettings && m.compactShell()
}

func (m *App) usableWidth() int {
	frame := m.frameInsets()
	return max(1, m.width-frame.Left-frame.Right)
}

func (m *App) sidebarWidthLimit() int {
	limit := max(12, m.width/2)
	if m.activity.view == activitySettings {
		// Reserve space for the scope strip and form controls on resize.
		frame := m.frameInsets()
		limit = min(limit, max(18, m.width-frame.Left-frame.Right-m.activityChromeWidth()-1-49))
	}
	return limit
}

func (m *App) setActivity(view activitybar.View, showContent bool) {
	if view != m.activity.view {
		if view == activitySettings {
			m.settings.priorView = m.activity.view
			m.settings.priorHidden = m.Tree != nil && !m.Tree.Visible
		}
		m.captureToolView()
	}
	if m.activity.bar != nil {
		m.activity.bar.SetActive(view)
	}
	m.activity.view = view
	if m.Tree != nil {
		if showContent {
			m.Tree.Visible = true
		}
	}
	m.refreshActivityList()
	if m.Tree != nil && m.activity.width > 0 && view != activitySettings {
		m.Tree.Width = m.activity.width
	}
	if state, exists := m.activity.toolLayout.Views[view.ID()]; exists {
		if state.Width > 0 {
			m.Tree.Width = max(state.Width, minSidebarWidth)
		}
		if m.activity.list != nil && view != activityFiles {
			m.activity.list.RestoreViewState(activitylist.ViewState{Filter: state.Filter, Selection: state.Selection, Offset: state.Offset})
		}
	} else if m.activity.list != nil && view != activityFiles {
		if view == activitySettings && m.Tree != nil && m.width > 0 {
			m.Tree.Width = min(max(minSidebarWidth, m.width*11/40), 28)
		}
		m.activity.list.RestoreViewState(activitylist.ViewState{})
	}
}

func (m *App) toggleActivity(view activitybar.View) tea.Cmd {
	if view == activitySettings && m.windowedSettings() {
		m.openSettingsRail()
		return nil
	}
	if m.activity.view == view && m.Tree != nil && m.Tree.Visible && m.focusTarget() == FocusTree {
		if !m.compactShell() {
			m.Tree.Visible = false
		}
		if m.FocusStack != nil && m.FocusStack.Top() == FocusTree {
			m.FocusStack.Pop()
		}
		return nil
	}
	if m.phoneChrome() {
		m.closePhonePanel() // the list takes the phone's screen
	}
	m.setActivity(view, true)
	if m.FocusStack != nil {
		m.FocusStack.Clear()
		m.FocusStack.Push(FocusTree)
	}
	if view == activitySettings {
		m.openSettingsRail()
		return nil
	}
	if view == activityWorkspaces && !m.workspaces.listLoading {
		m.refreshLauncherAsync(m.ws.RootPath())
	}
	if view == activityRemotes {
		return m.refreshRemotes()
	}
	return nil
}

func (m *App) activityListLoading() bool {
	switch m.activity.view {
	case activityWorkspaces:
		return m.workspaces.listLoading
	case activityRemotes:
		return m.remotes != nil && m.remotes.loading
	}
	return false
}

func (m *App) refreshActivityList() {
	if m.activity.bar != nil {
		// The rail's accent marker tracks whether the panel is actually
		// mounted, so a collapsed sidebar reads as collapsed.
		m.activity.bar.SetPanelOpen(m.sidebarContentVisible())
		m.reconcileErrandMenu()
		errand, _ := m.errandState()
		if m.activity.bar.SetErrand(errand) || m.activity.bar.NeedsAnimation() {
			m.rootHost.MarkComponentPaint(m.activity.bar.ID())
		}
	}
	if m.activity.list == nil {
		return
	}
	if m.activity.bar != nil {
		if m.ws.AgentMgr() != nil {
			// Counts every agent the panel lists, minimized included:
			// that badge is how a backgrounded agent stays discoverable.
			count := m.ws.AgentMgr().Count()
			if errand := m.ws.AgentMgr().Node(m.workspaceErrandAgent()); errand != nil {
				descendants, _ := agentSubtreeSummary(errand)
				count -= 1 + descendants
			}
			m.activity.bar.SetBadge(activityAgents, count)
		}
	}
	m.followUnreadChats()
	list := m.activity.list
	list.SetIcon(m.activity.view.Icon(m.rootHost.Tokens()))
	list.SetLoading(m.activityListLoading())
	list.SetFilterControl("Search "+strings.ToLower(m.activity.view.Label()), m.activity.view == activitySettings)
	// Every sidebar opens its resource on one click.
	list.SetActivateOnClick(m.activity.view != activityFiles)
	list.EnableRowActions(m.activity.view == activityAgents || m.activity.view == activityRemotes || m.activity.view == activityWorkspaces)
	list.SetKeepGroupSpacing(m.activity.view == activityAgents)
	list.SetToolbar(nil)
	changed := list.SetPage(m.remotePage())
	var starts []activitylist.Start
	var hint ui.EmptyState
	switch m.activity.view {
	case activitySettings:
		list.SetToolbar(m.settingsScopeSwitch())
		list.SetHeading("Settings")
		changed = list.SetItems(m.settingsSidebarItems()) || changed
	case activityRemotes:
		list.SetHeading("Computers")
		list.SetEmpty(ui.EmptyState{Icon: ui.ComputerIcon, Title: "Not in a browser", Hint: "Open Crude on your computer."})
		starts = m.remoteStarts()
		hint = m.remoteHint()
		changed = list.SetItems(m.remoteConnectionItems()) || changed
	case activityWorkspaces:
		list.SetHeading("Workspaces")
		starts = []activitylist.Start{{Icon: ui.AddIcon, Label: "New workspace", Quiet: true}}
		list.SetEmpty(ui.EmptyState{Icon: ui.FolderIcon, Title: "No workspaces yet", Hint: "Open a project folder to add one."})
		changed = list.SetItems(m.workspaceSidebarItems()) || changed
	case activityAgents:
		list.SetHeading("Chats")
		starts = []activitylist.Start{{Icon: ui.AddIcon, Label: newChatTitle, More: "Other ways to start a chat"}}
		list.SetEmpty(m.noChats())
		changed = list.SetItems(m.sidebarChats()) || changed
	default:
		list.SetHeading("Files")
	}
	list.SetStarts(starts...)
	list.SetHint(hint)
	// The projection owns its damage, as the header does: a row that changes
	// repaints the panel in the same frame, and so does a mark that turns.
	if (changed || list.Animated()) && m.rootHost != nil {
		m.rootHost.MarkComponentPaint(list.ID())
	}
}

func (a *activityFeature) searchingAgents() bool {
	return a.view == activityAgents && a.list != nil && a.list.Filtering()
}

// sidebarChats are the rows of Chats. A closed sidebar keeps the ones it had.
func (m *App) sidebarChats() []ui.ListItem {
	if !m.sidebarContentVisible() && m.agents.chats.items != nil {
		return m.agents.chats.items
	}
	return m.chatRows(&m.agents.chats, m.activity.searchingAgents())
}

// noChats is what Chats says while it is empty.
func (m *App) noChats() ui.EmptyState {
	if m.workspaces.sessions.err != nil {
		return ui.EmptyState{Icon: ui.WarningIcon, Title: "Could not load the chats", Hint: "Open the workspace again."}
	}
	return ui.EmptyState{Icon: m.rootHost.Tokens().ChatIcon(), Title: "No chats yet", Hint: "Start one with New chat."}
}

// byUrgency orders sibling agents by the most urgent state in each branch.
// The sort is stable, so agents in the same state keep their order.
func (m *App) byUrgency(nodes []*agentstate.Node) []*agentstate.Node {
	ranked := make([]*agentstate.Node, 0, len(nodes))
	ranks := make(map[*agentstate.Node]int, len(nodes))
	for _, node := range nodes {
		if node == nil {
			continue
		}
		rank := m.liveAgentState(node).rank
		if below, ok := m.urgentDescendantState(node); ok && below.rank < rank {
			rank = below.rank
		}
		ranks[node] = rank
		ranked = append(ranked, node)
	}
	slices.SortStableFunc(ranked, func(a, b *agentstate.Node) int { return ranks[a] - ranks[b] })
	return ranked
}

// urgentDescendantState is the most urgent live state below n.
func (m *App) urgentDescendantState(n *agentstate.Node) (agentState, bool) {
	var best agentState
	found := false
	for _, child := range n.Children {
		if child == nil {
			continue
		}
		if state := m.liveAgentState(child); !state.idle && (!found || state.rank < best.rank) {
			best, found = state, true
		}
		if state, ok := m.urgentDescendantState(child); ok && (!found || state.rank < best.rank) {
			best, found = state, true
		}
	}
	return best, found
}

// agentSubtreeSummary counts the agents below n and reports whether any of
// them is still working.
func agentSubtreeSummary(n *agentstate.Node) (count int, working bool) {
	for _, child := range n.Children {
		if child == nil {
			continue
		}
		count++
		working = working || child.IsActive()
		c, w := agentSubtreeSummary(child)
		count += c
		working = working || w
	}
	return count, working
}

// toggleAgentFold hides or shows the subtree below an agent row. The fold
// belongs to the shell, keyed by agent ID, so it survives list rebuilds.
func (m *App) toggleAgentFold(itemID string) {
	if strings.HasPrefix(itemID, sidebarItemPreviousPrefix) || strings.HasPrefix(itemID, sidebarItemSavedChildPrefix) || strings.HasPrefix(itemID, sidebarItemForeignPrefix) {
		m.agents.toggleFamily(itemID)
		return
	}
	id, ok := strings.CutPrefix(itemID, "agent:")
	if !ok || id == "" || m.ws.AgentMgr() == nil {
		return
	}
	node := m.ws.AgentMgr().Node(id)
	if node == nil || len(node.Children) == 0 {
		return
	}
	if m.agents.folded == nil {
		m.agents.folded = map[string]bool{}
	}
	m.agents.foldRevision++
	_, working := agentSubtreeSummary(node)
	m.agents.folded[id] = !m.agents.branchFolded(id, working)
}

func (a *agentsFeature) branchFolded(id string, working bool) bool {
	if folded, set := a.folded[id]; set {
		return folded
	}
	return !working
}

// startFromSidebar runs a start row of the sidebar, or opens its menu of the
// other ways to start.
func (m *App) startFromSidebar(row ui.ComponentID, menu bool) tea.Cmd {
	if menu {
		anchor, _ := m.screenRectOf(row)
		chevron := m.activity.list.StartMenuRect(row)
		anchor.X, anchor.W = anchor.X+chevron.X, chevron.W
		return m.openMenuFor(anchor, m.newChatMenu())
	}
	switch m.activity.view {
	case activityAgents:
		return m.launcherNewSession()
	case activityWorkspaces:
		m.openFolderPicker()
	case activityRemotes:
		if row == m.activity.list.StartID(0) {
			m.openRemotePage(remotePageAdd)
		} else {
			m.openRemotePage(remotePagePair)
		}
	}
	return nil
}

// newChatMenu has the ways to start a chat other than a plain click on New chat.
func (m *App) newChatMenu() *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "Chats", Sections: []ui.ContextMenuSection{{Items: append(m.newAgentItems(0)[1:], m.programSessionItems(m.agentMenuFence(0))...)}}}
}

func (m *App) handleSidebarActivate(item ui.ListItem) tea.Cmd {
	if m.activity.view == activitySettings || m.settingsWindowActive() {
		return m.activateSettingsCategory(item)
	}
	if m.activity.view == activityRemotes {
		return m.handleRemoteSidebar(item)
	}
	switch {
	case strings.HasPrefix(item.ID, sidebarItemWorkspacePrefix):
		if path, ok := m.workspaceSidebarPath(item.ID); ok {
			return m.launcherOpenFolder(path)
		}
		return nil
	case strings.HasPrefix(item.ID, "agent:") || m.activity.view == activityAgents:
		return m.activateChatRow(item, m.openPreviousAgent)
	}
	return nil
}

func (m *App) handleHostAction(action *ui.Action) tea.Cmd {
	if action == nil {
		return nil
	}
	m.logAction("view", action.ID)
	if cmd, handled := m.detailsAction(action); handled {
		return cmd
	}
	if cmd, handled := m.handleCompletionAction(action); handled {
		return cmd
	}
	if cmd, handled := m.handleWorkspaceHubAction(action); handled {
		return cmd
	}
	if cmd, handled := m.handleMainPaneAction(action); handled {
		return cmd
	}
	if cmd, handled := m.handleTreeAction(action); handled {
		return cmd
	}
	if m.handleTerminalAction(*action) {
		return nil
	}
	if cmd, handled := m.handleGitPanelAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handleLocalDiffAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handleEditorDiskAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handlePlanReviewAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handleBoardAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handlePerfAction(*action); handled {
		return cmd
	}
	if cmd, handled := m.handleCapabilityPickerAction(*action); handled {
		return cmd
	}
	switch action.ID {
	case actionGitFormSubmit, actionGitFormCancel:
		return m.handleGitForm(action.ID)
	case actionBugReportOpen, actionBugReportCancel, actionBugReportAttach:
		return m.handleBugReportAction(action.ID)
	case question.InspectAgentAction, confirmation.InspectAgentAction:
		m.inspectPromptAgent(m.agents.promptForScreen(action.Payload))
		return nil
	case question.ComposerAction:
		if request, ok := action.Payload.(question.ComposerRequest); ok {
			return m.questionComposerAction(request)
		}
		return nil
	case chatprojection.ChatWebSearchMethodsActionID:
		return m.openSearchMethodsSettings()
	case ui.ImageLinkActionID:
		if image, ok := action.Payload.(ui.ImageLink); ok {
			return m.openRenderedImage(image)
		}
		return nil
	case ui.FileLinkActionID:
		if ref, ok := action.Payload.(chatprojection.FileReference); ok {
			return m.openExecutionChatFile(ref)
		}
		if target, ok := action.Payload.(string); ok {
			return m.openChatFile(target)
		}
		return nil
	case ui.WebLinkActionID:
		if target, ok := action.Payload.(string); ok {
			return m.openWebLink(target)
		}
		return nil
	case markdownview.ActionMode:
		m.markdownModeChanged()
		return nil
	case largeview.CompareAction:
		if s := m.activeLargeView(); s != nil && action.Payload == s.ID() {
			return m.compareLargeSection(s)
		}
		return nil
	case largeview.GoToAction:
		if s := m.activeLargeView(); s != nil && action.Payload == s.ID() {
			m.openGoToLine()
		}
		return nil
	case imageviewer.CloseAction:
		if m.activeImageView() != nil {
			return m.handleAgentTabClose(m.Win.ActiveIndex())
		}
		return nil
	case sceneview.CloseAction:
		if m.activeSceneView() != nil {
			return m.handleAgentTabClose(m.Win.ActiveIndex())
		}
		return nil
	case ui.ActionOpenFind:
		m.openFindReplace(false)
		return nil
	case pdfview.NotesAction:
		if request, ok := action.Payload.(pdfview.NotesMenu); ok {
			return m.openPDFNotes(request)
		}
		return nil
	case notebookview.MenuAction:
		if nb, ok := action.Payload.(*notebookview.Screen); ok {
			return m.openNotebookMenu(nb)
		}
		return nil
	case notebookview.OpenOutputAction:
		if output, ok := action.Payload.(notebookview.OutputRequest); ok && output.Owner != nil && output.Owner == m.activeNotebook() {
			return m.createPaneText(m.Win.ActiveGroup(), &output)
		}
		return nil
	case pdfview.CopyAction:
		if text, ok := action.Payload.(string); ok {
			m.copyToClipboard(text)
		}
		return nil
	case pdfview.AskAction:
		if part, ok := action.Payload.(pdfview.AskRequest); ok {
			return m.askPDF(part)
		}
		return nil
	case readerGuestAction:
		return m.visitGuest(action.Payload)
	case pdfview.CloseAction:
		if m.activePDFView() != nil {
			return m.handleAgentTabClose(m.Win.ActiveIndex())
		}
		return nil
	case chatprojection.ChatAttachmentOpenActionID:
		if payload, ok := action.Payload.(chatprojection.ChatAttachmentOpenPayload); ok {
			return m.openChatAttachment(payload)
		}
		return nil
	case input.ActionSlashCommand:
		if event, ok := action.Payload.(input.Event); ok {
			m.persistComposerDraftIfChanged()
			return tea.Batch(m.handleInputEvent(event)...)
		}
		return nil
	case input.ActionMention:
		if selection, ok := action.Payload.(input.MentionSelection); ok {
			return m.storeMention(selection)
		}
		return nil
	case "agent-prompt.close":
		id, _ := action.Payload.(string)
		m.closeAgentPromptTab(id)
		return nil
	case "chat.access":
		key, _ := action.Payload.(string)
		id, _, _ := strings.Cut(key, "\x00")
		target, _ := shellAccessTarget(id, m.ws.ShellRights(id))
		if key != "" && key == target {
			return m.toggleAgentAccess(id)
		}
		return nil
	case chatprojection.CopyMessageActionID:
		key, _ := action.Payload.(string)
		agent, id, _ := strings.Cut(key, "\x00")
		m.copyMessage(agent, id)
		return nil
	case chatprojection.ReadAloudActionID:
		key, _ := action.Payload.(string)
		agent, id, _ := strings.Cut(key, "\x00")
		return m.toggleReadMessage(agent, id)
	case "chat.stop":
		target := m.currentStopTarget(m.activeAgentTabID())
		if key, ok := action.Payload.(string); ok && key != "" && key == target.key() {
			m.requestStopAgent(target.agent)
		}
		return nil
	case shellchat.QuestionsAction:
		if target, ok := action.Payload.(string); ok {
			m.toggleQuestion(target)
		}
		return nil
	case shellchat.JobsAction:
		if target, ok := action.Payload.(string); ok {
			m.toggleJobs(target)
		}
		return nil
	case backgroundjobs.ActionBlur:
		if p := m.activeSessionDeck(); p != nil && p.backgroundJobs == action.Payload {
			m.setSessionDeckFocused(false)
			m.forceFrame()
		}
		return nil
	case backgroundjobs.ActionRowMenu:
		if request, ok := action.Payload.(backgroundjobs.MenuRequest); ok {
			screen, job := request.Target, request.Job
			rect, visible := m.jobsRect(screen)
			if visible && m.currentJob(screen, job) {
				anchor := screen.MenuAnchor(job)
				if !anchor.Empty() {
					anchor.X += rect.X
					anchor.Y += rect.Y
					return m.openMenuFor(anchor, m.jobMenu(screen, job))
				}
			}
		}
		return nil
	case backgroundjobs.ActionTerminate:
		request, ok := action.Payload.(backgroundjobs.TerminateRequest)
		if ok {
			return m.terminateBackgroundJob(request)
		}
		return nil
	case backgroundjobs.ActionOutput:
		if request, ok := action.Payload.(backgroundjobs.OutputRequest); ok {
			return m.openCommandOutput(request)
		}
		return nil
	case backgroundjobs.ActionReveal:
		if request, ok := action.Payload.(backgroundjobs.RevealRequest); ok {
			m.revealBackgroundJob(request)
		}
		return nil
	case "skills.manage":
		return m.openCapabilityManager(captypes.KindSkill, "", "")
	case "capabilities.pick":
		return m.openCapabilityPicker()
	case "capabilities.pick.mcp":
		return m.openCapabilityPickerTab(captypes.KindMCP, "")
	case "mcp.manage":
		return m.openCapabilityManager(captypes.KindMCP, "", "")
	case "workspace.panel.hide":
		m.hideWorkspacePanel()
		return nil
	case termdock.ActionOpenAsTab:
		if id, ok := action.Payload.(string); ok {
			if id == termdock.PanelTerminal {
				m.openTerminalAsTab(m.terminals.dock.ActiveID())
			} else {
				m.openPanelAsTab(id)
			}
		}
		return nil
	case termdock.ActionOpenAsWindow:
		if id, ok := action.Payload.(string); ok {
			m.openPanelAsWindow(id)
		}
		return nil
	case "terminal.picker":
		m.openTerminalPicker()
		return nil
	case "phone.send", "phone.stop", voiceTalkAction, voiceTurnAction, voiceFooterAction, voiceTurnsAction:
		target, _ := action.Payload.(string)
		return m.runCompactAction(action.ID, target)
	case "phone.attach":
		composer, _ := action.Payload.(string)
		m.pickDeviceFiles(ui.ComponentID(composer))
		return nil
	case "input.attachment.open":
		id, _ := action.Payload.(string)
		return m.openAttachment(id, false)
	case "input.attachment.remove":
		id, _ := action.Payload.(string)
		for _, rr := range m.composer.input.RefRanges() {
			if rr.ID == id {
				m.removeAttachment(rr)
				break
			}
		}
		m.persistComposerDraftIfChanged()
		return nil
	case historyscreen.ActionPreview:
		request, _ := action.Payload.(historyscreen.PreviewRequest)
		return m.historyPreviewCmd(request)
	case historyscreen.ActionApply:
		request, _ := action.Payload.(historyscreen.ApplyRequest)
		return m.historyApplyCmd(request)
	case historyscreen.ActionCheck:
		id, _ := action.Payload.(string)
		return m.historyCheckCmd(id)
	case historyscreen.ActionSafetyOpen, historyscreen.ActionSafetyInspect, historyscreen.ActionSafetyNext,
		historyscreen.ActionSafetyRefresh, historyscreen.ActionSafetyBack, historyscreen.ActionSafetyRelease,
		historyscreen.ActionSafetyReprotect, historyscreen.ActionSafetyRestore, historyscreen.ActionSafetyCheck:
		return m.handleHistorySafetyAction(action)
	case ui.ActionTextPaste:
		return m.pasteInHost(action, m.rootHost, m.mainHost())
	case termdock.ActionNew:
		return m.openNewTerminal()
	case activitybar.ActionSelect:
		view, ok := action.Payload.(activitybar.View)
		if ok {
			return m.toggleActivity(view)
		}
		return nil
	case agentrail.ActionStart:
		account, _ := action.Payload.(string)
		return m.startNewAgent(newAgentRequest{lead: sessionLead{account: account}})
	case agentrail.ActionOpen:
		account, _ := action.Payload.(string)
		return m.openRailMenu(account)
	case agentrail.ActionPlace:
		id, _ := action.Payload.(string)
		tab := workspacehub.Tab(id)
		// Only the rail toggles. A link to a page must always reveal it.
		if m.workspacePageShown(tab) {
			m.releasePlacement(termdock.PanelWorkspace)
			m.syncWorkspacePanels()
			m.forceFrame()
			return nil
		}
		return m.showWorkspacePage(tab)
	case agentrail.ActionMore:
		anchor, _ := m.screenRectOf(ui.NewID(agentrail.ScreenID, "more"))
		return m.openMenuFor(anchor, m.moreAgentsMenu())
	case activitybar.ActionErrand:
		return m.openErrandMenu()
	case activitybar.ActionOverflow:
		m.openNavigationMenu()
		return nil
	case activitylist.ActionRowMenu:
		if item, ok := action.Payload.(ui.ListItem); ok {
			if m.activity.list == nil {
				return nil
			}
			rect, _ := m.mountedRowRect(m.activity.list)
			return m.openRowMenu(rect, func(y int) bool { row, ok := m.activity.list.ItemAtLocalY(y); return ok && row.ID == item.ID }, m.sidebarItemMenu(item))
		}
		return nil
	case activitylist.ActionActivate:
		item, ok := action.Payload.(ui.ListItem)
		if ok {
			return m.handleSidebarActivate(item)
		}
	case settingsui.ActionScope:
		if scope, ok := action.Payload.(setting.Scope); ok {
			m.changeSettingsScope(scope, true)
		}
		return nil
	case activitylist.ActionToggleFold:
		if item, ok := action.Payload.(ui.ListItem); ok && item.Foldable {
			m.toggleAgentFold(item.ID)
		}
		return nil
	case activitylist.ActionStart, activitylist.ActionStartMenu:
		id, _ := action.Payload.(ui.ComponentID)
		return m.startFromSidebar(id, action.ID == activitylist.ActionStartMenu)
	case shelltree.ActionNewFile:
		dir := m.tree.screen.SearchFolder()
		if dir == "" {
			dir = m.ws.RootPath()
		}
		m.startNewFileInTree(dir)
		return nil
	case shelltree.ActionMore:
		anchor, _ := m.screenRectOf(shelltree.MoreID)
		return m.openMenuFor(anchor, m.treeResourceMenu(nil))
	case activitylist.ActionBack:
		m.closeRemotePage()
		return nil
	case chatprojection.ChatAgentOpenActionID:
		payload, ok := action.Payload.(chatprojection.ChatAgentOpenPayload)
		if !ok || m.ws.AgentMgr() == nil || m.ws.AgentMgr().Node(payload.AgentID) == nil {
			return nil
		}
		if payload.Window {
			m.openAgentInWindow(payload.AgentID)
			return nil
		}
		m.restoreAgent(payload.AgentID)
		return nil
	case chatprojection.ChatRecoveryRetryActionID:
		payload, ok := action.Payload.(chatprojection.ChatRecoveryRetryPayload)
		if !ok || m.ws.AgentMgr() == nil {
			return nil
		}
		node := m.ws.AgentMgr().Node(payload.AgentID)
		if node == nil || node.State == nil {
			return nil
		}
		status := node.State.RecoveryStatus()
		if status.ID != payload.IncidentID || status.Generation != payload.Generation {
			return nil
		}
		return m.retryAgentRecovery(payload.AgentID)
	case shellchat.ReviewAction:
		if review, ok := action.Payload.(shellchat.TurnReview); ok {
			return m.openTurnReview(review)
		}
		return nil
	case shellchat.IncognitoAction:
		id, _ := action.Payload.(string)
		return m.toggleIncognito(id)
	case chatprojection.ChatToggleActionID:
		payload, ok := action.Payload.(chatprojection.ChatTogglePayload)
		if !ok {
			return nil
		}
		if projection := m.subPaneProjections.Existing(payload.AgentID); projection != nil {
			projection.renderer.ToggleDisclosure(payload.MessageID)
			// An expanded thought opens in its pane before the next frame.
			m.presentAgentThoughts(payload.AgentID)
		}
		return nil
	case ui.ActionSplitResize:
		payload, ok := action.Payload.(ui.SplitResize)
		if !ok {
			return nil
		}
		if payload.ID == windowNavID+"/divider" && m.settingsWindowActive() {
			m.settings.window.width = max(18, payload.First)
		}
		if payload.ID == activitylist.DividerID || payload.ID == shelltree.DividerID {
			m.setSidebarWidth(payload.First)
			m.captureToolView()
			m.savedViews.version++
		}
		if payload.ID == termdock.DividerID {
			m.setTermDockHeight((m.height - m.chromeBottomRows()) - payload.First)
		}
	}
	return nil
}
