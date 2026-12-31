package viewmodel

import (
	"path/filepath"
	"strconv"
	"strings"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/tui/screens/panelchrome"
	"crude/types/conversation"
	"crude/types/setting"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/input"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/diffview"
	"crude/tui/screens/launcher"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
)

// Bind the copy action to the commit displayed when the menu opened.
func (m *App) copyBlameCommitItem(hash string) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: "Copy blame commit", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(hash) }}
}

func (m *App) buildEditorContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if m.activeNotebook() != nil {
		// The notebook shows cells; the editor's text menu would change the
		// hidden JSON source.
		return nil
	}
	if md := m.activeMarkdown(); md != nil && md.Preview() != nil {
		preview := md.Preview()
		if rect, ok := m.screenRectOf(preview.ID()); ok && rect.Contains(mouse.X, mouse.Y) {
			if item := m.transcriptSelectionItem(preview); !item.Disabled {
				name, path := m.readerSource(mouse.X, mouse.Y)
				return &ui.ContextMenuState{Title: "Preview", Sections: []ui.ContextMenuSection{
					{Items: append([]ui.ContextMenuItem{item}, m.askTextItems(textPick{preview.SelectedText(), name, path})...)},
				}}
			}
			return nil
		}
	}
	if m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		return nil
	}
	ed := m.EditorState.Editor
	diagnosticPosition := editor.Position{Line: ed.CursorLine(), Col: ed.CursorCol()}
	if m.rootHost != nil {
		if md := m.activeMarkdown(); md != nil && md.Live() != nil {
			live := md.Live()
			if rect, ok := m.screenRectOf(live.ID()); ok && rect.Contains(mouse.X, mouse.Y) && !ed.HasSelection() {
				if off, valid := live.SourceOffsetAt(mouse.X-rect.X, mouse.Y-rect.Y); valid {
					ed.PlaceCaret(off, false)
					diagnosticPosition = editor.Position{Line: ed.CursorLine(), Col: ed.CursorCol()}
				}
			}
		}
		if rect, ok := m.screenRectOf(m.editor.screen.ID()); ok && rect.Contains(mouse.X, mouse.Y) {
			x, y := mouse.X-rect.X-ed.PadL, mouse.Y-rect.Y
			if hit, ok := ed.BlameAtPoint(x, y); ok {
				return m.blameMenu(hit)
			}
			if pos, valid := ed.PositionAt(x, y); valid {
				diagnosticPosition = pos
				if !ed.HasSelection() {
					ed.SetCursorPosition(pos.Line, pos.Col)
				}
			}
		}
	}
	st := &ui.ContextMenuState{Title: "Editor"}
	token := ed.ActionToken()
	command := func(id ui.ActionID) func() { return m.editorMenuCommand(ed, token, id) }

	ask := ui.ContextMenuItem{Label: "Ask Crude", Detail: ui.FormatShortcut(ui.AskCrudeKey), Action: func() { m.runAskCrude(askAttach, false, "") }}
	crude := []ui.ContextMenuItem{
		{Label: "Ask in a new chat", Action: func() { m.runAskCrude(askAttach, true, "") }},
		{Label: "Explain this code", Action: func() { m.runAskCrude(askExplain, false, "") }},
	}
	if problem := askProblem(ed.DiagnosticsAt(diagnosticPosition.Line, diagnosticPosition.Col)); problem != "" {
		crude = append(crude, ui.ContextMenuItem{Label: "Fix this problem", Action: func() { m.runAskCrude(askFix, false, problem) }})
	}
	if ed.Primary().HasLocalEdits() { // views of one file share its edits
		crude = append(crude, ui.ContextMenuItem{Label: "Finish this change", Action: m.runFinishChange})
	}

	// Keep clipboard and the frequent editor actions above the groups.
	nerd := panelchrome.NerdFont(m.Theme)
	copyItem := m.copySelectionItem(ed.HasSelection(), func() {
		if m.ownsClipboardTargetEditor(ed) && ed.IsOpen() && ed.ActionToken() == token {
			cmd := ed.CopyCommand()
			ed.CollapseSelection()
			if host := m.hostFor(m.editor.screen.ID()); host != nil {
				host.MarkComponentPaint(m.editor.screen.ID())
			}
			m.runDetachedAsyncCmd(cmd)
		}
	})
	// Every row of the first level has an icon, so the labels stand in one
	// column. The levels below are plain.
	group := func(icon ui.ActionIcon, label string, items []ui.ContextMenuItem) ui.ContextMenuItem {
		return m.withMenuIcon(icon, ui.MenuGroup(label, items...))
	}
	find := ui.ContextMenuItem{Label: "Find", Mark: ui.FindIcon.ForFont(nerd), Detail: "Ctrl+F", Action: func() { m.openFindReplace(false) }}
	clipboard := ui.ContextMenuSection{
		Items: []ui.ContextMenuItem{
			copyItem,
			{Label: "Cut", Mark: ui.CutIcon.ForFont(nerd), Detail: "Ctrl+X", Disabled: !ed.HasSelection() || ed.ReadOnly(), Action: func() {
				if m.ownsClipboardTargetEditor(ed) && ed.IsOpen() {
					m.runDetachedAsyncCmd(ed.HandleEvent(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}))
				}
			}},
			{Label: "Paste", Mark: ui.PasteIcon.ForFont(nerd), Detail: "Ctrl+V", Disabled: ed.ReadOnly(), Action: func() {
				if m.ownsClipboardTargetEditor(ed) && ed.IsOpen() {
					m.runDetachedAsyncCmd(m.beginEditorClipboardPaste(ed))
				}
			}},
		},
	}

	// Each section is one topic: its everyday commands, then the group with
	// the others.
	var fix []ui.ContextMenuItem // what to do about the code at the pointer
	goTo := []ui.ContextMenuItem{
		find,
		{Label: "Find and replace", Mark: ui.ReplaceIcon.ForFont(nerd), Detail: "Ctrl+H", Action: func() { m.openFindReplace(true) }},
		{Label: "Go to line", Mark: ui.LinesIcon.ForFont(nerd), Detail: "Ctrl+G", Action: command("edit.gotoLine")},
	}
	var change []ui.ContextMenuItem
	document := []ui.ContextMenuItem{
		{Label: "File encoding", Disabled: ed.ReadOnly(), Action: func() {
			m.runDetachedAsyncCmd(m.openEncodingMenu(ed))
		}},
		{Label: "Format project", Disabled: ed.ReadOnly(), Action: func() {
			m.runDetachedAsyncCmd(m.requestProjectFormat())
		}},
		{Label: "Discard unsaved changes", Danger: true, Disabled: ed.ReadOnly() || !ed.Modified(), Action: func() {
			m.runDetachedAsyncCmd(m.discardEditorChanges(ed))
		}},
	}
	change = append(change, ui.ContextMenuItem{Label: "Format document", Mark: ui.FormatIcon.ForFont(nerd), Detail: "Shift+Alt+F", Disabled: ed.ReadOnly(), Action: command("edit.format")})
	selectionFormat := ui.ContextMenuItem{Label: "Format selection", Mark: ui.FormatIcon.ForFont(nerd), Detail: m.menuShortcut("edit.formatSelection"), Disabled: ed.ReadOnly() || !ed.HasSelection(), Action: command("edit.formatSelection")}
	if !selectionFormat.Disabled {
		change = append(change, selectionFormat)
	}

	var editing []ui.ContextMenuItem
	for _, id := range []ui.ActionID{"edit.duplicateLine", "edit.joinLines", "edit.deleteLine", "edit.toggleComment", "select.expand", "select.shrink"} {
		action, _ := ui.FindEditorAction(id)
		item := ui.ContextMenuItem{Label: action.Label, Disabled: ed.ReadOnly() && action.MutatesText}
		if m.actionRegistry != nil {
			item.Detail = ui.FormatShortcut(m.actionRegistry.HintFor(id))
		}
		item.Action = command(id)
		if id == "edit.toggleComment" {
			item.Mark = ui.CommentIcon.ForFont(nerd)
			change = append(change, item)
		} else {
			editing = append(editing, item)
		}
	}
	editing = append(editing, ui.ContextMenuItem{Label: "More editor actions", Detail: "Alt+/", Action: func() {
		if m.EditorState.Editor == ed && ed.IsOpen() {
			m.runDetachedAsyncCmd(m.openEditorActions())
		}
	}})
	// Inspect the clicked source point even when a private selection retains
	// the caret elsewhere. A stale menu cannot inspect a newer publication.
	pos := diagnosticPosition
	factID, _ := ed.DiagnosticCursor()
	diags := m.EditorState.Editor.DiagnosticsAt(pos.Line, pos.Col)
	hasLSP := m.ws.LSPMgr() != nil && m.ws.LSPMgr().ServerReady()
	canRequest := hasLSP || m.manualLSPAvailable()

	var code []ui.ContextMenuItem
	if canRequest {
		goTo = append(goTo, ui.ContextMenuItem{
			Label: "Go to definition", Mark: ui.GoToIcon.ForFont(nerd), Detail: "Alt+.", Action: command("lsp.definition"),
		})
		code = append(code, ui.ContextMenuItem{
			Label: "Find references", Detail: "Alt+;", Action: command("lsp.references"),
		})
		code = append(code, ui.ContextMenuItem{
			Label: "Go to type definition", Detail: "Alt+T", Action: command("lsp.typeDefinition"),
		}, ui.ContextMenuItem{
			Label: "Go to implementation", Detail: "Alt+M", Action: command("lsp.implementation"),
		})
		if hasLSP {
			change = append([]ui.ContextMenuItem{{Label: "Rename symbol", Mark: ui.RenameIcon.ForFont(nerd), Detail: "F2", Action: command("lsp.rename")}}, change...)
		}
		code = append(code, ui.ContextMenuItem{
			Label: "Parameter information", Detail: "Alt+I", Disabled: !hasLSP, Action: command("lsp.signature"),
		})
		fix = append(fix, ui.ContextMenuItem{
			Label: "Code actions", Mark: ui.LightbulbIcon.ForFont(nerd), Detail: ui.FormatShortcut(ui.CodeActionsChord), Action: command("lsp.codeActions"),
		})
	}
	if len(diags) > 0 {
		fix = append(fix, ui.ContextMenuItem{
			Label: "Show diagnostics", Mark: ui.ProblemsIcon.ForFont(nerd), Action: m.editorSourceMenu(ed, token, "editor.diagnostics", func() { m.showDiagnosticAt(ed, factID, pos.Line, pos.Col) }),
		})
	}
	document = append(document, m.fileLanguageItem(ed))
	compare := []ui.ContextMenuItem{
		{Label: "Compare with disk", Action: func() { m.startSourceControlMutation(m.compareEditorWithDisk(ed)) }},
		{Label: "Compare with saved version", Action: func() { m.runDetachedAsyncCmd(m.openLocalDiff(ed, localDiffSaved)) }},
	}
	liveConflict := m.editor.liveEditorNeedsDecision(ed)
	if liveConflict {
		compare = append(compare, ui.ContextMenuItem{Label: "Show changes not applied", Action: func() {
			m.startSourceControlMutation(m.OpenLiveEditorConflict(ed))
		}})
	}
	if hasLSP {
		code = append(code, ui.ContextMenuItem{Label: "Show document outline", Detail: "Alt+O", Action: command("lsp.outline")}, ui.ContextMenuItem{Label: "Show inlay hints", Detail: "Alt+J", Action: command("lsp.inlayInspect")})
	}
	if view := m.lsp.inlays[ed]; view != nil && view.hidden {
		code = append(code, ui.ContextMenuItem{Label: "Enable inlay hints", Action: command("lsp.inlayShow")})
	} else if view != nil {
		code = append(code, ui.ContextMenuItem{Label: "Hide inlay hints", Action: func() {
			m.setInlayViewHidden(true)
		}})
	}
	clipboard.Items = append(clipboard.Items, group(ui.SelectionIcon, "Lines and selection", editing))
	if len(code) > 0 {
		goTo = append(goTo, group(ui.CodeIcon, "Code", code))
	}
	change = append(change, group(ui.FileIcon, "Document", document))
	ask.Mark = ui.AskIcon.ForFont(nerd)
	ask.Submenu = ui.MenuGroup("Ask Crude", crude...).Submenu
	help := []ui.ContextMenuItem{ask}
	if doc, ok := m.planDocumentOf(ed); ok {
		section := m.planReviewMenuSection(ed, doc)
		help = append(help, group(ui.PlanIcon, section.SectionLabel, section.Items))
	}
	if len(fix) > 0 {
		st.Sections = append(st.Sections, ui.ContextMenuSection{Items: fix})
	}
	st.Sections = append(st.Sections, clipboard, ui.ContextMenuSection{Items: goTo}, ui.ContextMenuSection{Items: change}, ui.ContextMenuSection{Items: help})
	var history []ui.ContextMenuItem
	if ed.FilePath() != "" {
		filename := ed.FilePath()
		history = append(history, ui.ContextMenuItem{Label: "Local History", Mark: ui.HistoryIcon.ForFont(nerd), Disabled: m.history.panel == nil, Action: func() {
			if m.EditorState.Editor == ed && ed.IsOpen() && ed.FilePath() == filename {
				m.runDetachedAsyncCmd(m.openLocalHistoryForPath(filename))
			}
		}})
		if git := m.editorGitMenu(ed, token, diagnosticPosition.Line); git != nil {
			history = append(history, ui.ContextMenuItem{Label: "Git", Mark: ui.BranchIcon.ForFont(nerd), Submenu: git})
		}
	}
	history = append(history, group(ui.CompareIcon, "Compare", compare))
	st.Sections = append(st.Sections, ui.ContextMenuSection{Items: history})
	return st
}

// buildActivityRegionContextMenu dispatches the left rail and sidebar body to
// the destination that actually owns the clicked cells. The activity region
// is not synonymous with the file tree: Agents and Terminals
// each expose their own item-aware actions.
func (m *App) buildActivityRegionContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if m.rootHost == nil {
		return nil
	}
	if rect, ok := m.rootHost.ScreenRect(activitybar.ScreenID); ok && rect.Contains(mouse.X, mouse.Y) {
		if activitybar.SettingsAt(mouse.Y-rect.Y, rect.H) {
			return m.buildActivitySettingsContextMenu()
		}
		view := m.activity.view
		if hit, hitOK := m.activity.bar.ViewAt(mouse.Y - rect.Y); hitOK {
			view = hit
		}
		return m.buildActivityRailContextMenu(view)
	}
	switch m.activity.view {
	case activityAgents:
		return m.buildAgentSidebarContextMenu(mouse)
	case activityWorkspaces:
		return m.buildWorkspaceSidebarContextMenu(mouse)
	case activityRemotes:
		return m.buildRemoteSidebarContextMenu(mouse)
	case activitySettings:
		return nil
	default:
		return m.buildSidebarContextMenu(mouse)
	}
}

func (m *App) buildActivityRailContextMenu(view activitybar.View) *ui.ContextMenuState {
	title := view.Title(view.Label(), m.rootHost.Tokens().NerdFont())
	visible := m.Tree != nil && m.Tree.Visible
	active := m.activity.view == view
	showLabel := "Show " + view.Label()
	if active && visible {
		showLabel = "Hide " + view.Label()
	}
	st := &ui.ContextMenuState{
		Title: title,
		Sections: []ui.ContextMenuSection{{
			SectionLabel: "View",
			Items: []ui.ContextMenuItem{{
				Label:  showLabel,
				Detail: activityShortcut(view),
				Action: func() {
					m.startSourceControlMutation(m.toggleActivity(view))
				},
			}},
		}},
	}

	switch view {
	case activitybar.ViewFiles:
		st.Sections = append(st.Sections, ui.ContextMenuSection{
			SectionLabel: "Explorer",
			Items: []ui.ContextMenuItem{
				{Label: "Focus search", Mark: m.menuMark(ui.FindIcon), Detail: "/", Action: func() {
					m.setActivity(activityFiles, true)
					m.setFocusTree()
					if m.rootHost != nil {
						m.rootHost.Focus(shelltree.FilterID)
					}
				}},
				{Label: "New file", Mark: m.menuMark(ui.FileIcon), Action: func() {
					if m.Tree != nil && m.Tree.Model != nil {
						m.startNewFileInTree(m.ws.RootPath())
					}
				}},
				{Label: "New folder", Mark: m.menuMark(ui.NewFolderIcon), Action: func() {
					if m.Tree != nil && m.Tree.Model != nil {
						m.startNewFolderInTree(m.ws.RootPath())
					}
				}},
				{Label: "Refresh", Mark: m.menuMark(ui.RefreshIcon), Detail: "Ctrl+R", Action: func() {
					if m.Tree != nil && m.Tree.Model != nil {
						m.startSourceControlMutation(m.Tree.Model.RefreshFromDisk())
					}
				}},
			},
		})
	case activitybar.ViewAgents:
		activeNode := m.AgentView.ActiveNode()
		actions := m.agentViewActions()
		actions.Items = append(actions.Items, m.withMenuIcon(ui.StopIcon, ui.ContextMenuItem{Label: "Stop current run", Disabled: activeNode == nil || !m.canCancelAgent(activeNode.ID), Action: func() {
			if node := m.AgentView.ActiveNode(); node != nil {
				m.requestStopAgent(node.ID)
			}
		}}))
		st.Sections = append(st.Sections, actions)
	case activitybar.ViewWorkspaces:
		st.Sections = append(st.Sections, m.workspaceNavigationActions())
	case activitybar.ViewRemotes:
		st.Sections = append(st.Sections, m.remoteNavigationActions())
	}
	st.Sections = append(st.Sections, m.navigationActions(view))
	return st
}

func (m *App) buildActivitySettingsContextMenu() *ui.ContextMenuState {
	return &ui.ContextMenuState{
		Title: activitybar.ViewSettings.Title("Settings", m.rootHost.Tokens().NerdFont()),
		Sections: []ui.ContextMenuSection{{
			SectionLabel: "Settings",
			Items: []ui.ContextMenuItem{
				{Label: "Application settings", Mark: m.menuMark(ui.SettingsIcon), Action: m.openApplicationSettings},
				{Label: "Workspace settings", Mark: m.menuMark(ui.SettingsIcon), Action: m.openWorkspaceSettings},
			},
		}},
	}
}

func activityShortcut(view activitybar.View) string {
	switch view {
	case activitybar.ViewAgents:
		return "Ctrl+Shift+A"
	case activitybar.ViewFiles:
		return "Ctrl+Shift+E"
	}
	return ""
}

func (m *App) activityItemAtMouse(mouse tea.Mouse) (ui.ListItem, bool) {
	if m.activity.list == nil || m.rootHost == nil {
		return ui.ListItem{}, false
	}
	rect, ok := m.rootHost.ScreenRect(activitylist.ListID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return ui.ListItem{}, false
	}
	pane, ok := m.rootHost.ScreenRect(activitylist.ScreenID)
	if !ok {
		return ui.ListItem{}, false
	}
	return m.activity.list.ItemAtLocalY(mouse.Y - pane.Y)
}

// buildLauncherContextMenu creates the menu for a right-click on a launcher
// workspace row. The launcher region is only reachable when no editor or
// agents are showing; a right-click anywhere that is not a workspace row
// (hero cards, empty pane, search row) yields no menu.
func (m *App) buildLauncherContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if m.launcher.screen == nil || m.rootHost == nil {
		return nil
	}
	rect, ok := m.rootHost.ScreenRect(launcher.WorkspaceListID)
	if !ok || rect.Empty() || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	ws := m.launcher.screen.WorkspaceItemAt(mouse.X-rect.X, mouse.Y-rect.Y)
	if ws == nil {
		return nil
	}
	// Capture by value: the screen rebuilds its item slice freely, so the
	// closures below must not alias the live list.
	return m.launcherWorkspaceMenu(ws.Path)
}

// Home and the sidebar expose the same resource operations and lifetime fence.
// Neither list owns deletion; both enter the one core-owned review/Undo flow.
func (m *App) workspaceResourceMenu(entry launcher.WorkspaceEntry) *ui.ContextMenuState {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool { return m.ws == owner && generation == m.workspaces.switchGen.Load() }
	st := ui.QuickMenu("",
		ui.ContextMenuItem{Label: "Open", Mark: m.menuMark(ui.WorkspaceIcon), Disabled: m.workspaceRootMatches(entry.Path) && !m.fileOnly(), Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(m.launcherOpenFolder(entry.Path))
			}
		}},
		ui.ContextMenuItem{Label: "Copy path", Mark: m.menuMark(ui.CopyIcon), Action: func() {
			if valid() {
				m.copyToClipboard(entry.Path)
			}
		}},
	)
	st.Title = entry.Name
	m.addWorkspaceResources(st, entry)
	st.Sections = append(st.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
		{Label: "Delete workspace…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Disabled: m.workspaceRootMatches(entry.Path), Action: func() {
			if valid() {
				m.openWorkspaceDelete(entry)
			}
		}},
	}})
	return st
}

func (m *App) buildAgentSidebarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	item, hit := m.activityItemAtMouse(mouse)
	if hit {
		return m.sidebarItemMenu(item)
	}
	return m.agentItemMenu(item, false)
}
func (m *App) agentItemMenu(item ui.ListItem, hit bool) *ui.ContextMenuState {
	if target, ok := item.Payload.(previousChildTarget); hit && ok {
		return m.previousChildMenu(item, target)
	}
	if hit && strings.HasPrefix(item.ID, sidebarItemPreviousPrefix) {
		return m.previousAgentMenu(item)
	}
	agentID := ""
	if hit && strings.HasPrefix(item.ID, "agent:") {
		agentID = strings.TrimPrefix(item.ID, "agent:")
	}
	node := m.ws.AgentMgr().Node(agentID)
	title := activitybar.ViewAgents.Title("Agents", m.rootHost.Tokens().NerdFont())
	if node != nil {
		label := m.agentLabel(node)
		if label == "" {
			label = item.Label
		}
		title = activitybar.ViewAgents.Title(label, m.rootHost.Tokens().NerdFont())
	}
	st := &ui.ContextMenuState{Title: title}
	if node != nil {
		// Errand opens like any agent but is permanent: it has no Terminate.
		errand := workspace.SessionIsErrand(m.ws.SessionsByAgent()[node.ID])
		items := []ui.ContextMenuItem{
			{Label: "Open agent", Mark: m.menuMark(ui.AgentIcon), Action: func() { m.restoreAgent(node.ID) }},
			{Label: "Open in window", Mark: m.menuMark(ui.WindowIcon), Action: func() {
				m.openAgentInWindow(node.ID)
			}},
		}
		if rename := m.liveRenameItem(node.ID); rename.Action != nil {
			items = append(items, rename)
		}
		items = append(items,
			ui.ContextMenuItem{Label: "Continue run", Mark: m.menuMark(ui.RunIcon), Disabled: !m.canRetryAgentRecovery(node.ID), Action: func() {
				m.runDetachedAsyncCmd(m.retryAgentRecovery(node.ID))
			}},
			ui.ContextMenuItem{Label: "Minimize agent", Mark: m.menuMark(ui.MinimizedIcon), Disabled: m.AgentView.IsHidden(node.ID), Action: func() {
				m.minimizeAgent(node.ID)
			}},
			ui.ContextMenuItem{Label: "Stop current run", Mark: m.menuMark(ui.StopIcon), Disabled: !m.canCancelAgent(node.ID), Action: func() {
				m.requestStopAgent(node.ID)
			}},
		)
		if !errand {
			items = append(items,
				ui.ContextMenuItem{Label: "Terminate agent", Mark: m.menuMark(ui.PowerIcon), Action: func() {
					m.terminateAgent(node.ID)
				}},
			)
		}
		// Delete removes the main agent's whole conversation after a review.
		if session := m.agentDeleteSession(item); session != "" {
			owner, generation := m.ws, m.workspaces.switchGen.Load()
			items = append(items, ui.ContextMenuItem{Label: "Delete agent…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Action: func() {
				if m.ws == owner && generation == m.workspaces.switchGen.Load() {
					m.runDetachedAsyncCmd(m.previewSessionClear(session))
				}
			}})
		}
		items = append(items,
			ui.ContextMenuItem{Label: "Copy agent name", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(item.Label) }},
			ui.ContextMenuItem{Label: "Copy model", Mark: m.menuMark(ui.CopyIcon), Disabled: node.Model == "", Action: func() { m.copyToClipboard(node.Model) }},
		)
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Agent", Items: items})
		// A minimized agent has no tab or pane to target. Open agent remains
		// available; never substitute the currently focused pane.
		if m.Win != nil {
			if tab := m.Win.TabByTitle(m.agentTabTitle(node.ID)); tab != nil {
				st.Sections = append(st.Sections, m.paneTabCloseSection(m.paneOwner(tab.ID, tab.Group)))
			}
		}
		return st
	}
	st.Sections = append(st.Sections, m.agentViewActions())
	return st
}

// buildSidebarContextMenu offers row actions on the clicked path and panel
// actions on the Files background.
func (m *App) buildSidebarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if m.Tree == nil || m.Tree.Model == nil {
		return nil
	}

	return m.treeResourceMenu(m.treeNodeUnderMouse(mouse))
}
func (m *App) treeResourceMenu(node *filetree.TreeNode) *ui.ContextMenuState {
	path := ""
	isDir := node != nil && node.IsDir
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	current := func() bool { return m.ws == owner && generation == m.workspaces.switchGen.Load() }
	guard := func(action func()) func() {
		return func() {
			if current() {
				action()
			}
		}
	}
	st := &ui.ContextMenuState{Title: "Files"}
	if node != nil {
		path = node.Path
		st.Title = node.Name
	}
	var selection []ui.ContextMenuItem
	if path != "" && m.tree.screen != nil {
		paths, commands := m.tree.screen.ActionPaths(path)
		selection = commands
		if len(paths) > 1 {
			return m.treeGroupMenu(paths, selection, guard)
		}
	}
	add := func(label string, items ...ui.ContextMenuItem) {
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: label, Items: items})
	}
	if path != "" {
		var actions []ui.ContextMenuItem
		if isDir {
			label, icon := "Expand folder", ui.OpenFolderIcon
			if node.IsExpanded {
				label, icon = "Collapse folder", ui.FolderIcon
			}
			actions = append(actions, ui.ContextMenuItem{Label: label, Mark: m.menuMark(icon), Action: guard(func() {
				m.runDetachedAsyncCmd(m.tree.screen.ToggleFolder(path))
			})})
		} else {
			open := func() { m.runDetachedAsyncCmd(m.openPaneFiles([]string{path}, m.Win.ActiveGroup())) }
			actions = append(actions,
				ui.ContextMenuItem{Label: "Open", Mark: m.menuMark(ui.OpenFileIcon), Action: guard(open)},
				m.withMenuIcon(ui.WindowIcon, ui.MenuGroup("Open in",
					ui.ContextMenuItem{Label: "Open to the side", Mark: m.menuMark(ui.SplitIcon), Action: guard(func() {
						m.focusMainGroup(m.Win.SplitGroup(m.Win.ActiveGroup(), ui.Horizontal, false))
						open()
					})},
					ui.ContextMenuItem{Label: "Open in window", Mark: m.menuMark(ui.WindowIcon), Action: guard(func() { m.runDetachedAsyncCmd(m.openFileInWindow(path)) })},
				)),
			)
			if !viewerFilePath(path) {
				actions = append(actions, m.treeFileLanguageItem(path, current))
			}
		}
		actions = append(actions, ui.ContextMenuItem{Label: desktopRevealLabel(), Mark: m.menuMark(ui.FolderIcon), Action: guard(func() {
			m.runDetachedAsyncCmd(m.revealTreePath(path, isDir))
		})})
		add("", actions...)
	}

	// New items go inside a folder, or beside a file, as in established IDEs.
	createDir := m.ws.RootPath()
	switch {
	case isDir:
		createDir = path
	case path != "":
		createDir = m.Tree.Model.ParentDir(path)
	}
	create := []ui.ContextMenuItem{
		{Label: "New file", Mark: m.menuMark(ui.FileIcon), Action: guard(func() { m.startNewFileInTree(createDir) })},
		{Label: "New folder", Mark: m.menuMark(ui.NewFolderIcon), Action: guard(func() { m.startNewFolderInTree(createDir) })},
	}
	if path == "" || isDir {
		add("Create", create...)
	}
	if isDir {
		add("", ui.ContextMenuItem{Label: "Find in this folder…", Mark: m.menuMark(ui.FindIcon), Action: guard(func() { m.runDetachedAsyncCmd(m.findInFolder(path)) })})
	}

	// Each item runs the same tree action as its key, so menu, keyboard and
	// drag and drop share one path.
	treeAction := func(id string) func() {
		return guard(func() {
			cmd, _ := m.handleTreeAction(&ui.Action{ID: id, Payload: path})
			m.runDetachedAsyncCmd(cmd)
		})
	}
	pasteDetail := "Ctrl+V"
	if m.treeClipboardReady() {
		pasteDetail = filepath.Base(m.tree.clip.path) + " · Ctrl+V"
	}
	editItems := []ui.ContextMenuItem{}
	if path != "" {
		editItems = append(editItems,
			ui.ContextMenuItem{Label: "Cut", Mark: m.menuMark(ui.CutIcon), Detail: "Ctrl+X", Action: treeAction(shelltree.ActionCut)},
			ui.ContextMenuItem{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Detail: "Ctrl+C", Action: treeAction(shelltree.ActionCopy)},
		)
	}
	editItems = append(editItems, ui.ContextMenuItem{Label: "Paste", Mark: m.menuMark(ui.PasteIcon), Detail: pasteDetail, Disabled: !m.treeClipboardReady(), Action: treeAction(shelltree.ActionPaste)})
	if path != "" {
		editItems = append(editItems,
			ui.ContextMenuItem{Label: "Duplicate", Mark: m.menuMark(ui.DuplicateIcon), Detail: "Ctrl+D", Action: treeAction(shelltree.ActionDuplicate)},
			ui.ContextMenuItem{Label: "Rename", Mark: m.menuMark(ui.RenameIcon), Detail: "F2", Action: treeAction(shelltree.ActionRename)},
			ui.ContextMenuItem{Label: "Delete", Mark: m.menuMark(ui.TrashIcon), Danger: true, Detail: "Delete", Action: treeAction(shelltree.ActionDelete)},
			ui.ContextMenuItem{Label: "Copy path", Mark: m.menuMark(ui.CopyIcon), Action: guard(func() { m.copyToClipboard(path) })},
			ui.ContextMenuItem{Label: "Copy relative path", Mark: m.menuMark(ui.CopyIcon), Action: guard(func() { m.copyToClipboard(m.treeRel(path)) })},
		)
	}
	if m.tree.lastMove != nil && m.tree.lastMove.owner == m.ws {
		editItems = append(editItems, ui.ContextMenuItem{Label: "Undo move", Mark: m.menuMark(ui.DiscardIcon), Detail: "Ctrl+Z", Action: treeAction(shelltree.ActionUndo)})
	}
	add("Edit", editItems...)
	if path != "" && !isDir {
		add("", m.withMenuIcon(ui.FileIcon, ui.MenuGroup("New beside this file", create...)))
	}
	if section, ok := m.explorerGitSection(path, isDir); ok {
		st.Sections = append(st.Sections, section)
	}
	if m.ws.HistoryService() != nil {
		if path != "" {
			add("", ui.ContextMenuItem{Label: "Show Local History of this item", Mark: m.menuMark(ui.HistoryIcon), Action: guard(func() {
				m.runDetachedAsyncCmd(m.openLocalHistoryForPath(path))
			})})
		} else {
			add("", ui.ContextMenuItem{Label: "Open Local History", Mark: m.menuMark(ui.HistoryIcon), Action: guard(func() {
				m.runDetachedAsyncCmd(m.openLocalHistory())
			})})
		}
	}
	if path != "" {
		if len(selection) > 0 {
			st.Sections = append(st.Sections, m.selectionSection(selection))
		}
		return st
	}

	hiddenLabel, hiddenIcon := "Show hidden files", ui.ShowIcon
	if m.Tree.Model.ShowHidden() {
		hiddenLabel, hiddenIcon = "Hide hidden files", ui.HideIcon
	}
	add("View",
		ui.ContextMenuItem{Label: "Focus search", Mark: m.menuMark(ui.FindIcon), Detail: "/", Action: guard(func() {
			m.setFocusTree()
			if m.rootHost != nil {
				m.rootHost.Focus(shelltree.FilterID)
			}
		})},
		ui.ContextMenuItem{Label: "Refresh", Mark: m.menuMark(ui.RefreshIcon), Detail: "Ctrl+R", Action: guard(func() {
			m.startSourceControlMutation(m.Tree.Model.RefreshFromDisk())
		})},
		ui.ContextMenuItem{Label: "Collapse folders", Mark: m.menuMark(ui.FoldIcon), Action: guard(m.Tree.Model.CollapseAll)},
		ui.ContextMenuItem{Label: hiddenLabel, Mark: m.menuMark(hiddenIcon), Detail: "Ctrl+.", Action: guard(func() {
			m.runDetachedAsyncCmd(m.tree.screen.SetShowHidden(!m.Tree.Model.ShowHidden()))
		})},
	)

	return st
}

// paneTabCloseSection operates on the pane that contains the named tab,
// whether invoked on the tab strip or on that agent in the Agents list.
func (m *App) paneTabCloseSection(owner paneMenuOwner) ui.ContextMenuSection {
	tab := m.Win.TabByID(owner.tab)
	shortcut := m.menuShortcut("file.close")
	if tab.Resource.Kind == window.ResourceDocument {
		shortcut = m.menuShortcut("file.close", "editor.close")
	}
	return ui.ContextMenuSection{SectionLabel: "Tabs", Items: []ui.ContextMenuItem{
		{Label: "Close this tab", Mark: m.menuMark(ui.CloseIcon), Detail: shortcut, Disabled: !tab.Closable,
			Action: owner.action(m, func() { m.runDetachedAsyncCmd(m.handleAgentTabClose(m.Win.IndexOf(owner.tab))) })},
		{Label: "Close other tabs", Action: func() { m.closePaneTabs(owner, paneCloseOthers) }},
		{Label: "Close all tabs", Action: func() { m.closePaneTabs(owner, paneCloseAll) }},
		{Label: "Close tabs to the left", Action: func() { m.closePaneTabs(owner, paneCloseLeft) }},
		{Label: "Close tabs to the right", Action: func() { m.closePaneTabs(owner, paneCloseRight) }},
	}}
}

// fileLocationItems copy or reveal the file of a document or image tab.
func (m *App) fileLocationItems(path string, owner paneMenuOwner, tab window.Tab) []ui.ContextMenuItem {
	return []ui.ContextMenuItem{
		{Label: "Copy path", Mark: m.menuMark(ui.CopyIcon), Action: owner.action(m, func() { m.copyToClipboard(path) })},
		{Label: "Reveal in tree", Mark: m.menuMark(ui.FolderIcon), Action: func() { m.runDetachedAsyncCmd(m.beginUserTreeReveal(path, owner)) }},
		{Label: desktopRevealLabel(), Mark: m.menuMark(ui.FolderIcon), Action: func() {
			current := m.Win.TabByID(tab.ID)
			if current == nil || current.Title != tab.Title || current.Resource != tab.Resource {
				return
			}
			m.runDetachedAsyncCmd(m.revealTreePath(path, false))
		}},
	}
}

// paneAgentSection starts or restores an agent in the pane that was
// right-clicked: the tab rail and an empty pane show the same rows.
func (m *App) paneAgentSection(group window.GroupID) ui.ContextMenuSection {
	return ui.ContextMenuSection{SectionLabel: "Agents", Items: append(m.newAgentItems(group), m.restoreAgentItem(group))}
}

func (m *App) paneFileItems(owner paneMenuOwner) []ui.ContextMenuItem {
	return []ui.ContextMenuItem{
		{Label: "Open file", Mark: m.menuMark(ui.OpenFileIcon), Detail: m.menuShortcut("pane.open-file"), Action: owner.action(m, func() { m.openPaneFilePicker(owner.group) })},
		{Label: "New unnamed file", Mark: m.menuMark(ui.FileIcon), Detail: m.menuShortcut("file.newBuffer"), Action: owner.action(m, func() { m.runDetachedAsyncCmd(m.createPaneUntitled(owner.group)) })},
	}
}

// paneContextMenu targets the clicked group even when a sibling owns focus.
func (m *App) paneContextMenu(group window.GroupID) *ui.ContextMenuState {
	owner := m.paneOwner(0, group)
	menu := &ui.ContextMenuState{Title: "Pane", Sections: []ui.ContextMenuSection{
		{SectionLabel: "File", Items: m.paneFileItems(owner)}, m.paneAgentSection(group),
	}}
	if tab := m.Win.GroupActiveTab(group); tab != nil {
		owner.tab = tab.ID
	}
	menu.Sections = append(menu.Sections, m.panePlacementSections(owner)...)
	return menu
}

// buildTabBarContextMenu creates the menu for right-click on a tab.
func (m *App) buildTabBarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if m.Win == nil {
		return nil
	}
	group, hitIndex := m.paneRailAt(mouse.X, mouse.Y)
	if !m.Win.HasGroup(group) {
		return nil
	}
	if hitIndex < 0 || hitIndex >= m.Win.TabCount() {
		if g := m.ensureMainPanes().groups[group]; g != nil {
			bar, ok := m.screenRectOf(g.tabs.ID())
			at := ui.Rect{X: mouse.X - bar.X, Y: mouse.Y - bar.Y}
			if ok && (g.tabs.NewButtonBounds().Contains(at.X, at.Y) || g.tabs.NewMenuBounds().Contains(at.X, at.Y)) {
				return m.newTabMenu(group) // the menu of + and of its arrow
			}
		}
		return m.paneContextMenu(group)
	}
	return m.tabContextMenu(m.Win.Tabs()[hitIndex])
}

// tabContextMenu is the menu of one tab, on the tab strip or in the phone
// drawer.
func (m *App) tabContextMenu(tab window.Tab) *ui.ContextMenuState {
	owner, group := m.paneOwner(tab.ID, tab.Group), tab.Group

	st := &ui.ContextMenuState{Title: "Tab"}
	st.Sections = append(st.Sections, m.paneTabCloseSection(owner))
	files := m.paneFileItems(owner)
	document := (m.isEditorTabTitle(tab.Title) || isViewerTab(&tab)) && !isAttachmentWindowPath(tab.Resource.ID)
	if !document {
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "File", Items: files})
	}
	// Get tab-specific info.
	if document {
		path := tab.Resource.ID
		if path == "" {
			path = m.editorPathFromTabTitle(tab.Title)
		}
		items := append(files, ui.ContextMenuItem{Label: "Close saved files", Action: func() { m.closePaneTabs(owner, paneCloseSaved) }})
		var ed *editor.Editor
		if view := m.editorView(tab.ID); view != nil {
			ed = view.Editor
		}
		if ed != nil {
			items = append(items, m.fileLanguageItem(ed))
		}
		// A document without a path has nothing to copy or reveal.
		if ed == nil || ed.FilePath() != "" {
			items = append(items, m.fileLocationItems(path, owner, tab)...)
		}
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "File", Items: items})
	} else if m.isAgentTabTitle(tab.Title) {
		agentID := m.agentIDFromTabTitle(tab.Title)
		errand := workspace.SessionIsErrand(m.ws.SessionsByAgent()[agentID])
		items := []ui.ContextMenuItem{
			{Label: "Continue run", Mark: m.menuMark(ui.RunIcon), Disabled: !m.canRetryAgentRecovery(agentID), Action: func() {
				m.runDetachedAsyncCmd(m.retryAgentRecovery(agentID))
			}},
			{Label: "Stop current run", Mark: m.menuMark(ui.StopIcon), Disabled: !m.canCancelAgent(agentID), Action: func() {
				m.requestStopAgent(agentID)
			}},
		}
		if rename := m.liveRenameItem(agentID); rename.Action != nil {
			items = append([]ui.ContextMenuItem{rename}, items...)
		}
		if !errand {
			items = append(items, ui.ContextMenuItem{Label: "Terminate agent", Mark: m.menuMark(ui.PowerIcon), Action: func() {
				m.terminateAgent(agentID)
			}})
		}
		st.Sections = append(st.Sections, ui.ContextMenuSection{
			SectionLabel: "Agent",
			Items:        items,
		})
	}
	st.Sections = append(st.Sections, m.paneAgentSection(group))
	if tab.Resource.Kind == window.ResourcePanel {
		id := tab.Resource.ID
		if terminal, ok := terminalIDFromPanel(id); ok {
			if menu := m.terminalContextMenu(terminal); menu != nil {
				st.Sections = append(st.Sections, menu.Sections...)
			}
		} else {
			st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Panel", Items: []ui.ContextMenuItem{
				{Label: "Move to panel", Mark: m.menuMark(ui.PanelIcon), Action: owner.action(m, func() { m.dockPanel(id) })},
			}})
		}
	}
	if view := m.comparison.localDiffs[tab.ID]; view != nil && tab.Resource.Kind == window.ResourceLocalDiff {
		// The comparison's rare choices live here, not in its content: the
		// page keeps only the versions and the decisions between them.
		presentation := "Show unified"
		if view.screen.ComparisonReader().PreferredPresentation() != diffview.SideBySide {
			presentation = "Show side by side"
		}
		path := view.screen.Comparison().Path
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Comparison", Items: []ui.ContextMenuItem{
			{Label: "Find in comparison", Mark: m.menuMark(ui.FindIcon), Detail: "Ctrl+F", Action: func() {
				if index := m.Win.IndexOf(tab.ID); index >= 0 {
					m.Win.SwitchTo(index)
					m.handleTabSwitch()
				}
				m.openFindReplace(false)
			}},
			{Label: presentation, Action: func() { view.screen.TogglePresentation(); m.forceFrame() }},
			{Label: "Open the file", Mark: m.menuMark(ui.OpenFileIcon), Disabled: !m.localDiffSourceLive(view), Action: func() {
				if m.localDiffSourceLive(view) {
					m.returnToEditor(view.source)
				}
			}},
			{Label: "Copy path", Mark: m.menuMark(ui.CopyIcon), Disabled: path == "", Action: func() { m.copyToClipboard(path) }},
		}})
	}
	// Resource callbacks use the same exact owner fence as pane operations.
	for si := range st.Sections {
		for ii := range st.Sections[si].Items {
			item := &st.Sections[si].Items[ii]
			if item.Action != nil {
				item.Action = owner.action(m, item.Action)
			}
		}
	}
	st.Sections = append(st.Sections, m.paneMenuSections(tab.ID)...)
	return st
}

// buildInputContextMenu creates the menu for the chat input.
func (m *App) buildInputContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	draft := m.sessionDraft()
	var selection *ui.ContextMenuItem
	if start, end := draft.model.InputSelectionRange(); start != end {
		text := draft.model.SelectedText()
		item := m.copySelectionItem(text != "", func() {
			if a, b := draft.model.InputSelectionRange(); m.composerCurrent(draft) && a == start && b == end && draft.model.SelectedText() == text {
				draft.model.RememberFragment(start, end)
				m.runDetachedAsyncCmd(m.composerCopyCommand(text))
				draft.model.ClearInputSelection()
				if host := m.hostFor(m.composer.screen.ID()); host != nil {
					host.MarkComponentPaint(m.composer.screen.ID())
				}
			}
		})
		selection = &item
	}
	// Right-click on an attached reference chip gets attachment management
	// plus Copy selection when the draft has a selected range.
	if rr, ok := m.refRangeAtMouse(mouse); ok {
		if st := m.buildAttachmentContextMenu(rr); st != nil {
			if selection != nil {
				st.Sections = append([]ui.ContextMenuSection{{Items: []ui.ContextMenuItem{*selection}}}, st.Sections...)
			}
			return st
		}
	}
	st := &ui.ContextMenuState{Title: "Input"}
	empty := m.composer.input.Value() == ""
	attachments := m.composerAttachments()
	clearAttachments := ui.ContextMenuItem{Label: "Clear attachments", Mark: m.menuMark(ui.BroomIcon), Disabled: len(attachments) == 0, Action: func() {
		m.clearComposerAttachments()
	}}
	if len(attachments) > 0 {
		clearAttachments.Detail = strconv.Itoa(len(attachments))
	}
	st.Sections = append(st.Sections, ui.ContextMenuSection{
		SectionLabel: "Clipboard",
		Items: []ui.ContextMenuItem{
			// Copy/Cut act on the whole draft, matching every other text
			// control's menu. The Ctrl+C/Ctrl+X chords keep their selection
			// semantics (copy a selection, or clear the draft).
			// Both keep the draft's attachments for a later paste.
			{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Disabled: empty, Action: func() {
				m.composer.input.RememberFragment(0, len([]rune(m.composer.input.Value())))
				m.runDetachedAsyncCmd(m.composerCopyCommand(m.composer.input.Value()))
			}},
			{Label: "Cut", Mark: m.menuMark(ui.CutIcon), Disabled: empty, Action: func() {
				m.composer.input.RememberFragment(0, len([]rune(m.composer.input.Value())))
				m.runDetachedAsyncCmd(m.composerCopyCommand(m.composer.input.Value()))
				m.composer.input.ClearDraft()
			}},
			{Label: "Paste", Mark: m.menuMark(ui.PasteIcon), Detail: "Ctrl+V", Action: func() {
				m.pasteIntoInput()
			}},
			{Label: "Select all", Mark: m.menuMark(ui.SelectionIcon), Disabled: empty, Action: func() {
				m.composer.input.SetSelection(0, len([]rune(m.composer.input.Value())))
			}},
		},
	}, ui.ContextMenuSection{
		SectionLabel: "Attachments",
		Items: []ui.ContextMenuItem{
			{Label: "Attach file", Mark: m.menuMark(ui.AttachIcon), Detail: m.menuShortcut("file.attach"), Action: func() {
				m.openFilePicker(draft)
			}},
			clearAttachments,
		},
	}, ui.ContextMenuSection{
		SectionLabel: "Prompt",
		Items: []ui.ContextMenuItem{
			{Label: "Prompt history", Mark: m.menuMark(ui.HistoryIcon), Action: func() {
				m.runDetachedAsyncCmd(m.openPromptHistory())
			}},
			{Label: "Clear input", Mark: m.menuMark(ui.BroomIcon), Disabled: empty && len(attachments) == 0, Action: func() {
				m.composer.input.ClearDraft()
			}},
		},
	})
	if selection != nil {
		st.Sections[0].Items = append([]ui.ContextMenuItem{*selection}, st.Sections[0].Items...)
	}
	return st
}

// composerAttachments are the draft's file, image and paste chips. Skill and
// MCP mentions are part of the prompt text, not attachments.
func (m *App) composerAttachments() []input.RefRange {
	var out []input.RefRange
	store := m.RefStore()
	for _, rr := range m.composer.input.RefRanges() {
		if store == nil {
			out = append(out, rr)
			continue
		}
		if ref, ok := store.Reference(rr.ID); !ok || !ref.Kind.IsCapabilityMention() {
			out = append(out, rr)
		}
	}
	return out
}

// clearComposerAttachments removes every attachment chip from the draft.
// References kept by sent messages stay.
func (m *App) clearComposerAttachments() {
	attachments := m.composerAttachments()
	if len(attachments) == 0 {
		return
	}
	m.composer.replaceRefSpans(attachments, "")
	m.persistComposerDraftIfChanged()
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Attachments removed")
	}
}

// refRangeAtMouse maps a screen-space mouse point into the composer's flat
// rune coordinates and reports the reference-chip range under it, if any.
func (m *App) refRangeAtMouse(mouse tea.Mouse) (input.RefRange, bool) {
	if m.composer.rect.Empty() || m.ActiveSession == nil {
		return input.RefRange{}, false
	}
	localX := mouse.X - m.composer.rect.X
	localY := mouse.Y - m.composer.rect.Y
	for _, chip := range m.composer.input.ReferenceChips(m.composer.rect.W) {
		if chip.ID != "" && (chip.Body.Contains(localX, localY) || chip.Remove.Contains(localX, localY)) {
			for _, rr := range m.composer.input.RefRanges() {
				if rr.ID == chip.ID {
					return rr, true
				}
			}
		}
	}
	pos, ok := m.composer.input.MouseToInputPos(localX, localY)
	if !ok {
		return input.RefRange{}, false
	}
	for _, rr := range m.composer.input.RefRanges() {
		if pos >= rr.Start && pos < rr.End {
			return rr, true
		}
	}
	return input.RefRange{}, false
}

// buildAttachmentContextMenu is the per-chip menu behind right-click on a
// pill: open using the preference or an explicit destination, relabel it,
// remove it from the draft, or open file-backed attachments in the editor.
func (m *App) buildAttachmentContextMenu(rr input.RefRange) *ui.ContextMenuState {
	if m.RefStore() == nil {
		return nil
	}
	ref, ok := m.RefStore().Reference(rr.ID)
	if !ok || !ref.Active() {
		return nil
	}
	title := strings.TrimSuffix(strings.TrimPrefix(ref.DisplayName(), "["), "]")
	st := &ui.ContextMenuState{Title: title}
	paste := ref.Kind == sessiondb.KindPastedText || ref.Kind == sessiondb.KindPastedTextFile
	native := "Preview in Crude"
	if paste || ref.SourcePath != "" {
		native = "Open in editor"
		if ref.Kind == sessiondb.KindPastedImage {
			native = "Open in image viewer"
		}
	}
	items := []ui.ContextMenuItem{
		{Label: "Open", Mark: m.menuMark(ui.OpenFileIcon), Detail: "Space", Action: func() {
			m.runDetachedAsyncCmd(m.openAttachment(rr.ID, false))
		}},
		{Label: "Rename", Mark: m.menuMark(ui.RenameIcon), Action: func() {
			m.startAttachmentRename(rr.ID, title)
		}},
		{Label: "Remove", Mark: m.menuMark(ui.CloseIcon), Action: func() {
			m.removeAttachment(rr)
		}},
	}
	if !ref.Kind.IsCapabilityMention() {
		items = append(items, m.withMenuIcon(ui.WindowIcon, ui.MenuGroup("Open in",
			ui.ContextMenuItem{Label: native, Action: func() {
				m.runDetachedAsyncCmd(m.openAttachmentIn(rr.ID, setting.AttachmentOpenCrude))
			}},
			ui.ContextMenuItem{Label: "Open with default app", Action: func() { m.runDetachedAsyncCmd(m.openAttachmentIn(ref.ID, setting.AttachmentOpenSystem)) }},
			ui.ContextMenuItem{Label: "Show in file manager", Action: func() { m.runDetachedAsyncCmd(m.openAttachmentIn(ref.ID, setting.AttachmentOpenFileManager)) }},
		)))
	}
	st.Sections = append(st.Sections, ui.ContextMenuSection{Items: items})
	return st
}

// Removal detaches the draft, not references retained by sent messages.
func (m *App) removeAttachment(rr input.RefRange) {
	m.composer.replaceRefSpans(m.composer.refRangesFor(rr.ID), "")
	m.persistComposerDraftIfChanged()
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Attachment removed")
	}
}

func (c *composerFeature) refRangesFor(refID string) []input.RefRange {
	return c.input.ReferenceSpans(refID)
}

// replaceRefSpans swaps every captured chip span of the session composer for
// newLabel through the composer's own span editor.
func (c *composerFeature) replaceRefSpans(spans []input.RefRange, newLabel string) {
	c.input.ReplaceReferenceSpans(spans, newLabel)
}

// readAloudAt reads the reply under the pointer. It is nil where there is none.
func (m *App) readAloudAt(mouse tea.Mouse) func() {
	n := m.AgentView.ActiveNode()
	if n == nil || !m.chat.speechAvailable || m.chat.screen == nil || m.voice.activity != "" {
		return nil
	}
	rect, ok := m.screenRectOf(m.chat.screen.VirtualList().ID())
	if !ok {
		return nil
	}
	row, ok := m.chat.screen.MessageAtLocalY(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	reply, ok := m.chatCanonicalMessage(n.State, row.ID)
	if !ok || reply.Role != conversation.RoleAssistant || reply.Content == "" {
		return nil
	}
	return func() {
		if m.AgentView.ActiveNode() == n && m.voice.activity == "" {
			m.runDetachedAsyncCmd(m.readAloud(reply.Content))
		}
	}
}

// buildChatContextMenu creates the menu for right-click in the
// message list. (For now: clipboard + a copy-all option.)
func (m *App) buildChatContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	st := &ui.ContextMenuState{Title: "Chat"}
	agentID := m.AgentView.ActiveID()
	// Copy is first: a hand goes there without reading.
	if m.chat.screen != nil && m.chat.screen.HasActiveSelection() {
		pick := textPick{text: m.chat.screen.SelectedText(), name: m.agentName(m.AgentView.ActiveNode())}
		st.Sections = append(st.Sections, ui.ContextMenuSection{Items: append([]ui.ContextMenuItem{m.transcriptSelectionItem(m.chat.screen)}, m.askTextItems(pick)...)})
	}
	last := []ui.ContextMenuItem{
		{Label: "Copy last response", Mark: m.menuMark(ui.CopyIcon), Action: func() {
			m.runDetachedAsyncCmd(m.copyLastChatText(false))
		}},
		{Label: "Copy last code block", Mark: m.menuMark(ui.CopyIcon), Action: func() {
			m.runDetachedAsyncCmd(m.copyLastChatText(true))
		}},
	}
	if read := m.readAloudAt(mouse); read != nil {
		last = append(last, ui.ContextMenuItem{Label: "Read aloud", Mark: m.menuMark(ui.SpeakIcon), Action: read})
	}
	st.Sections = append(st.Sections, ui.ContextMenuSection{Items: last})
	if m.canRetryAgentRecovery(agentID) {
		status := m.ws.AgentMgr().Node(agentID).State.RecoveryStatus()
		st.Sections = append(st.Sections, ui.ContextMenuSection{
			SectionLabel: "Run recovery",
			Items: []ui.ContextMenuItem{
				{Label: "Continue run", Mark: m.menuMark(ui.RunIcon), Action: func() { m.runDetachedAsyncCmd(m.retryAgentRecovery(agentID)) }},
				{Label: "Copy diagnostic", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(status.Detail) }},
				{Label: "Network settings", Mark: m.menuMark(ui.SettingsIcon), Action: m.openNetworkSettings},
			},
		})
	}
	st.Sections = append(st.Sections, m.chatReadingSection())
	if m.chat.screen != nil && m.rootHost != nil && m.ActiveSession != nil && m.ws.HistoryService() != nil {
		if rect, ok := m.screenRectOf(m.chat.screen.VirtualList().ID()); ok {
			if row, ok := m.chat.screen.MessageAtLocalY(mouse.Y - rect.Y); ok {
				var canonical conversation.Message
				if node := m.AgentView.ActiveNode(); node != nil {
					canonical, _ = m.chatCanonicalMessage(node.State, row.ID)
				}
				if canonical.Role == conversation.RoleStatus && canonical.HistorySafetySnapshot != "" {
					snapshotID := canonical.HistorySafetySnapshot
					st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Local history", Items: []ui.ContextMenuItem{
						{Label: "Undo this restore", Mark: m.menuMark(ui.DiscardIcon), Action: func() { m.runDetachedAsyncCmd(m.openLocalHistoryForSnapshot(snapshotID)) }},
						{Label: "Open Local History", Mark: m.menuMark(ui.HistoryIcon), Action: func() { m.runDetachedAsyncCmd(m.openLocalHistory()) }},
					}})
				}
				if canonical.Role == conversation.RoleUser {
					sessionID, messageID := m.ActiveSession.SessionID, row.ID
					agentID := m.AgentView.ActiveID()
					active := agentID != "" && m.ws.AgentTurnActive(agentID)
					prompt := canonical.Origin == "" || canonical.Origin == provider.OriginHuman
					previewLabel, revertLabel := "Preview file edits", "Revert files…"
					if name := m.agentLabel(m.ws.AgentMgr().Node(agentID)); name != "" {
						previewLabel = "Preview " + name + "'s changes"
						revertLabel = "Revert " + name + "'s files…"
					}
					open := func() { cmd := m.openLocalHistoryForMessage(sessionID, messageID, agentID); m.runDetachedAsyncCmd(cmd) }
					st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Local history", Items: []ui.ContextMenuItem{
						{Label: "Review this turn", Mark: m.menuMark(ui.CompareIcon), Disabled: !prompt || canonical.PendingSteering || canonical.LifecyclePhase == conversation.InputCancelled, Action: func() { m.runDetachedAsyncCmd(m.openPromptEdits(sessionID, agentID, messageID)) }},
						{Label: previewLabel, Mark: m.menuMark(ui.CompareIcon), Action: func() { m.runDetachedAsyncCmd(m.openAgentReceipts(sessionID, agentID)) }},
						{Label: revertLabel, Mark: m.menuMark(ui.DiscardIcon), Disabled: active, Action: open},
						{Label: "Open Local History", Mark: m.menuMark(ui.HistoryIcon), Action: func() { m.runDetachedAsyncCmd(m.openLocalHistory()) }},
					}})
				}
			}
		}
	}
	return st
}

func (m *App) showContextMenuAt(x, y int) {
	_, press := m.dispatchMouseRightClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	_, release := m.dispatchMouseRelease(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
	m.runDetachedAsyncCmd(tea.Batch(press, release))
}
