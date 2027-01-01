package viewmodel

import (
	"fmt"
	"strings"
	"time"

	"crude/workspace/livedoc"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/launcher"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/insight"
)

func (m *App) dispatchKeyPress(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	cmd, held := m.bufferTagKey(msg)
	if held {
		return m, cmd
	}
	tab := m.interruptEditorAutomation(msg.Code != tea.KeyEsc)
	model, next := m.routeKeyPress(msg)
	return model, tea.Batch(cmd, tab, next)
}

func (m *App) dispatchHostTabKey(msg tea.KeyPressMsg) tea.Cmd {
	m.syncRootFocus()
	if m.windowNavigationKey(msg) {
		return nil
	}
	result := m.mainHost().Handle(msg)
	settings := msg.Code == tea.KeyEsc && m.settingsWindowActive()
	if settings && result.Action != nil && result.Action.ID == "form.cancel" {
		// The form asks to go back, and its page has no level to go back to.
		return tea.Batch(result.Cmd, m.closeSettingsWindow(m.settings.window.group))
	}
	if !result.Handled {
		if m.findKey(msg) {
			return nil
		}
		if settings {
			return m.closeSettingsWindow(m.settings.window.group)
		}
		// The reader has first refusal (for example Ctrl+G opens a PDF page).
		if (m.activeImageView() != nil || m.activeSceneView() != nil || m.activePDFView() != nil) && m.editorSourceKey(msg) != "" {
			m.Feedback.NotifyInfo("This file has no source view.")
		}
	}
	return tea.Batch(result.Cmd, m.handleHostAction(result.Action))
}

func (m *App) routeKeyPress(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	// Symbol documentation under the pointer is passive: a key retires it,
	// and Escape that closes it does nothing else.
	if m.symbolHoverKey(msg) {
		return m, nil
	}
	// Passive link details do not take typing focus. Once focused, the
	// reader clears a selection before Escape dismisses the window.
	if m.connectionHover != nil && !m.readerCoveredByMenu(ui.OverlayConnectionHealth) {
		focused := m.windowManager.Focused()
		if focused == nil || focused.ID != string(ui.OverlayConnectionHealth) ||
			msg.Code == tea.KeyEsc && !m.connectionHover.body.HasActiveSelection() {
			m.clearConnectionHover()
			if msg.Code == tea.KeyEsc {
				return m, nil
			}
		}
	}
	if m.find.replaceReview != nil && m.overlayHost != nil && m.overlayHost.Window(projectReplaceOverlay) != nil {
		// Review is a modal decision, including global shortcuts. While the
		// accepted transaction runs, no second action may retarget or replay it.
		if m.find.replaceReview.busy {
			return m, nil
		}
		if fw := m.overlayHost.Window(projectReplaceOverlay); fw != nil {
			return m, m.forwardEventToWindowContent(fw, msg)
		}
	}
	// Hover is passive: typing still belongs to the composer. Explicit click
	// focuses the reading surface, while Esc dismisses it without stopping work.
	if m.plans.hover != nil && !m.readerCoveredByMenu(ui.OverlayPlanHover) &&
		(m.windowManager.Focused() == nil || m.windowManager.Focused().ID != string(ui.OverlayPlanHover)) {
		m.clearPlanHover()
		if msg.Code == tea.KeyEsc {
			return m, nil
		}
	}
	if m.tree.screen.Dragging() && msg.Code == tea.KeyEsc {
		m.tree.screen.CancelDrag()
		if m.panes.layout != nil {
			m.panes.layout.drop = nil
		}
		m.forceFrame()
		return m, nil
	}
	if m.panes.dragActive() && msg.Code == tea.KeyEsc {
		m.cancelMainPaneDrag()
		m.forceFrame()
		return m, nil
	}
	if m.settingsPromptOnTop() {
		return m, m.handleSettingsPromptKey(msg)
	}
	if msg.Code == tea.KeyF1 && msg.Mod == 0 {
		if hint := m.settingsFooterHint(); hint.Detail != "" {
			m.openSettingsFieldHelp(hint.Detail)
			return m, nil
		}
	}

	if msg.Code == tea.KeyEsc && m.voice.running() && m.focusedPopup() == nil && !m.terminalOwnsKeys() && !m.sessionDecisionPending() && !m.settingsWindowActive() && !m.sessionDeckCapturesInput() && m.focusTarget() == FocusInput {
		m.stopVoice()
		return m, nil
	}
	// Global keybindings from the action registry are checked first,
	// before focus routing. These work across shell views, while terminal
	// key ownership keeps the explicit passthrough exceptions below.
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchGlobal(msg); match != nil {
			m.logAction("key", string(match.ID))
			// The window retains page tabs for their drafts, not as shell navigation
			// targets. Do not let a global shortcut focus a pane behind the modal.
			if m.settingsWindowActive() && m.focusedPopup() == nil {
				switch match.ID {
				case "file.close", "app.quit", "settings.open", "nav.back", "nav.forward":
				default:
					return m, m.dispatchHostTabKey(msg)
				}
			}
			// Ctrl+O is also the folder picker's explicit selected-folder
			// action. A focused picker owns its keys: treating Ctrl+O as
			// global Open File, or Ctrl+P as Attach File, would replace the
			// picker underneath it.
			if m.windowManager != nil {
				if fw := m.windowManager.Focused(); fw != nil &&
					fw.ID == string(ui.OverlayFilePicker) &&
					(match.ID == "file.attach" || match.ID == "pane.open-file") {
					match = nil
				}
				// Ctrl+P visits the previous query in the focused
				// find/replace popup, not Attach File.
				if fw := m.windowManager.Focused(); fw != nil &&
					(fw.ID == string(ui.OverlayFindReplace) || fw.ID == findInFilesWindowID || fw.ID == replaceInFilesWindowID) &&
					msg.String() == "ctrl+p" {
					match = nil
				}
			}
			if m.terminalOwnsKeys() {
				switch match.ID {
				case detailsCommand, "search.file.open", "palette.open", "terminal.new", "terminal.toggle", "terminal.picker", "workspace.panel.hide":
				default:
					match = nil
				}
			}
			if match != nil {
				if m.EditorState != nil && m.EditorState.Editor != nil {
					m.EditorState.Editor.BreakUndoGroup()
				}
				if cmd, handled := m.handleMainPaneCommand(string(match.ID)); handled {
					return m, cmd
				}
				switch match.ID {
				case "palette.open":
					return m.toggleCommandPalette()
				case "search.project.open":
					return m.toggleFindInFiles()
				case "search.file.open":
					return m.toggleGoToFile()
				case "search.project.replace":
					return m.toggleReplaceInFiles()
				case actionShowPreviousAgents:
					m.showChats()
					return m, nil
				case "memory.browse":
					return m.toggleMemoryBrowser()
				case "voice.talk":
					return m, m.toggleVoiceTalk()
				case "file.attach":
					target := m.focusedDraft()
					if target.store() == nil {
						// Without a draft that can keep files, a picker would
						// drop the choice silently.
						m.Feedback.NotifyInfo("Open an agent first. Attach File adds files to its next prompt.")
						return m, nil
					}
					m.openFilePicker(target)
					return m, nil
				case "file.close":
					if page := m.activeSettingsDeck(); page != nil && m.termDockOwnsKeys() {
						return m, page.RequestClose().Cmd
					}
					if m.hostTabActive() {
						return m, m.handleAgentTabClose(m.Win.ActiveIndex())
					}
					if m.emptyPaneActive() {
						m.closeEmptyPane(m.Win.ActiveGroup())
						return m, nil
					}
					m.closeEditorTab()
					return m, nil
				case "tabs.next", "tabs.previous":
					if m.Win != nil && m.Win.IsOpen() && m.Win.TabCount() > 0 {
						if match.ID == "tabs.next" {
							m.Win.Next()
						} else {
							m.Win.Prev()
						}
						m.handleTabSwitch()
					}
					return m, nil
				case "app.quit":
					return m.handleQuit()
				case detailsCommand:
					if fw := m.focusedPopup(); fw == nil || fw == m.details.drawer {
						return m, m.toggleDetails(true)
					}
				case "view.toggle.sidebar":
					m.ToggleSidebar()
					return m, nil
				case "view.focus.sidebar":
					m.toggleFocusTree()
					return m, nil
				case "view.activity.files":
					return m, m.toggleActivity(activityFiles)
				case "settings.open":
					m.openSettingsRail()
					return m, nil
				case "view.activity.agents":
					return m, m.toggleActivity(activityAgents)
				case "terminal.picker":
					m.openTerminalPicker()
					return m, nil
				case "workspace.panel.hide":
					m.hideWorkspacePanel()
					return m, nil
				case "view.activity.git":
					return m, m.toggleGitPanel()
				case "terminal.new":
					return m, m.openNewTerminal()
				case "terminal.toggle":
					return m, m.toggleTerminalFocus()
				}
			}
		}
	}
	// Terminal ownership precedes shell/editor selections and pointer teardown.
	// A retained selection in another pane must never turn Ctrl+C into copy or
	// eat EOF, suspend, flow control, or ordinary application key bindings.
	if m.terminalOwnsKeys() {
		return m.dispatchTerminalKey(msg)
	}
	if result := m.handlePaintedSelectionKey(msg); result.Handled {
		return m, result.Cmd
	}

	if cmd, ok := m.detailsKey(msg); ok {
		return m, cmd
	}
	// Copy only from the focused reader or the one holding the pointer.
	// Selection elsewhere must not replace the editor or composer command.
	if selection := m.activeTranscriptSelection(); selection != nil {
		if msg.String() == ui.AskCrudeKey && m.focusTarget() != FocusEditor {
			return m, m.askText(textPick{text: selection.SelectedText(), name: m.agentName(m.AgentView.ActiveNode())}, askAttach)
		}
		copyKey := msg
		if m.focusTarget() == FocusEditor {
			copyKey = ui.EditorClipboardKey(msg)
		}
		if ui.IsCopyChord(copyKey) || msg.Code == tea.KeyEsc {
			host := m.hostFor(selection.ID())
			result := host.Deliver(selection.ID(), copyKey)
			if owner, _, ok := host.CapturedPointer(); ok && owner == selection.ID() {
				host.CancelPointerCapture()
			}
			return m, result.Cmd
		}
	}
	if m.rootHost != nil && m.rootHost.HasPointerCapture() {
		m.rootHost.CancelPointerCapture()
	}
	if m.sessionDeckCapturesInput() && m.focusedPopup() == nil {
		return m, m.handleSessionDeckEvent(msg)
	}
	if m.hostTabActive() && m.focusTarget() != FocusTree && m.focusTarget() != FocusTabBar && m.focusTarget() != FocusFloatingWindow && !m.termDockOwnsKeys() {
		return m, m.dispatchHostTabKey(msg)
	}
	if m.termDockOwnsKeys() && m.focusedPopup() == nil {
		return m.dispatchTermDockKey(msg)
	}
	if m.emptyPaneActive() && m.focusTarget() == FocusInput {
		m.syncRootFocus()
		host := m.mainHost()
		if picker := m.ensureMainPanes().group(m.Win.ActiveGroup()).restore; picker != nil && picker.routeKey(host, msg) {
			return m, nil
		}
		res := host.Handle(msg)
		return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
	}

	// Native controls own selection/back before the shell closes their popup.
	// An unfocused popup still dismisses before the underlying editor or draft.
	// Floating terminals are KeepRoute windows that own Esc as a PTY key;
	// close them with the window X / Close action, not Esc.
	if msg.Code == tea.KeyEsc && m.windowManager != nil {
		if topWin := m.windowManager.TopWindow(); topWin != nil && topWin.Focusable() {
			var nativeCommand tea.Cmd
			// Don't bypass the mounted native control in the shell's close ladder.
			// A menu level clears its search, then returns to the previous
			// level; its submenus stay above it without taking the keyboard.
			if focused := m.windowManager.Focused(); focused != nil && isContextMenuWindow(focused.ID) {
				return m, m.handleContextMenuKey(msg)
			}
			if focused := m.windowManager.Focused(); focused == topWin {
				switch topWin.ID {
				case string(ui.OverlayFindReplace):
					return m, m.handleFindReplaceKey(msg)
				case findInFilesWindowID, replaceInFilesWindowID:
					return m, m.forwardEventToWindowContent(topWin, msg)
				case string(ui.OverlayNavigation), string(ui.OverlayInlayHints):
					// Its shared native body owns Back from detail, then Close.
					return m, m.forwardEventToWindowContent(topWin, msg)
				}
				if widget, native := topWin.Content.(*ui.WindowFrameWidget); native {
					var handled bool
					nativeCommand, handled = m.forwardNativeWindowContent(topWin, widget, msg)
					if handled {
						return m, nativeCommand
					}
				}
			}
			_, pane := paneGroupFromOverlay(ui.OverlayID(topWin.ID))
			if !pane && !ui.IsTerminalOverlay(ui.OverlayID(topWin.ID)) && topWin.ClickOutsideBehavior() != wm.ClickOutsideIgnore {
				return m, tea.Batch(nativeCommand, m.closePopupWindowByID(topWin.ID))
			}
		}
	}

	switch m.focusTarget() {
	case FocusLauncher:
		return m.dispatchLauncherKey(msg)

	case FocusTree:
		return m.dispatchTreeKey(msg)

	case FocusEditor:
		return m.dispatchEditorKey(msg)

	case FocusFloatingWindow:
		return m.dispatchFloatingWindowKey(msg)

	case FocusTabBar:
		return m.dispatchTabBarKey(msg)

	default:
		return m.dispatchChatKey(msg, &cmds)
	}
}

// keyWithSymbolFallback keeps the logical shortcut when it is bound. Only a
// registered shell or editor action can claim the alternate symbol; it never
// changes the input to a popup, text control, or terminal application.
func (m *App) keyWithSymbolFallback(key tea.KeyPressMsg, symbol rune) tea.KeyPressMsg {
	registry := m.actionRegistry
	if symbol == 0 || registry == nil || m.focusedPopup() != nil || m.terminalOwnsKeys() {
		return key
	}
	editorFocused := m.focusTarget() == FocusEditor
	bound := func(key tea.KeyPressMsg) bool {
		return registry.MatchGlobal(key) != nil || editorFocused && registry.MatchContext("editor", key) != nil
	}
	if !bound(key) {
		alternate := key
		alternate.Code = symbol
		alternate.ShiftedCode = 0
		if bound(alternate) {
			return alternate
		}
	}
	return key
}

func (m *App) dispatchTerminalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if shellterm.IsPasteChord(msg) {
		screen := m.mainTerminalOwnsKeys()
		if m.terminalDockOwnsKeys() {
			screen = m.terminals.dock.Active()
		}
		if popup := m.focusedPopup(); popup != nil {
			if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(popup.ID)); ok {
				screen = m.terminals.screens[id]
			}
		}
		if screen != nil {
			return m, m.pasteTerminalClipboard(screen)
		}
	}
	if screen := m.mainTerminalOwnsKeys(); screen != nil {
		host := m.hostFor(screen.ID())
		host.Focus(screen.ID())
		result := host.Handle(msg)
		return m, tea.Batch(result.Cmd, m.handleHostAction(result.Action))
	}
	if m.terminalDockOwnsKeys() {
		return m.dispatchTermDockKey(msg)
	}
	return m.dispatchFloatingWindowKey(msg)
}

func (m *App) activeTranscriptSelection() *shellchat.Screen {
	if m.focusedPopup() != nil || m.sessionDeckCapturesInput() || m.termDockOwnsKeys() {
		return nil
	}
	var reader *shellchat.Screen
	switch m.focusTarget() {
	case FocusInput:
		if !m.hostTabActive() && !m.emptyPaneActive() {
			reader = m.chat.screen
		}
	case FocusEditor:
		if md := m.activeMarkdown(); md != nil && !md.PreviewRect().Empty() {
			reader = md.Preview()
		}
	}
	if reader != nil && reader.HasActiveSelection() && m.transcriptFocus(reader) {
		return reader
	}
	return nil
}

func (m *App) handlePaintedSelectionKey(msg tea.KeyPressMsg) ui.EventResult {
	if m.windowManager != nil {
		if fw := m.windowManager.Focused(); fw != nil {
			if widget, ok := fw.Content.(*ui.WindowFrameWidget); ok {
				result := widget.Host().HandlePointerTextSelectionKey(msg)
				if result.Handled {
					fw.MarkContentDirty()
				}
				return result
			}
			return ui.EventResult{}
		}
	}
	if !m.sessionDeckCapturesInput() {
		return m.rootHost.HandlePointerTextSelectionKey(msg)
	}
	return ui.EventResult{} // the deck's native dispatch owns the key
}

func (m *App) transcriptFocus(reader *shellchat.Screen) bool {
	host := m.hostFor(reader.ID())
	if host == nil {
		return false
	}
	owner, _, captured := host.CapturedPointer()
	focus := host.Focused()
	return captured && owner == reader.ID() || focus == reader.ID() || focus == reader.VirtualList().ID()
}

func (m *App) dispatchLauncherKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if !m.focusLauncherHostControl() {
		return m, nil
	}
	res := m.rootHost.Handle(msg)
	return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
}

func (m *App) focusLauncherHostControl() bool {
	if m.launcher.screen == nil || m.rootHost == nil {
		return false
	}
	if !m.launcher.screen.OwnsFocus(m.rootHost.Focused()) {
		m.rootHost.Focus(launcher.ScreenID)
	}
	return true
}

func (m *App) dispatchTreeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// In a page of the sidebar Esc goes back to its list first.
	inPage := m.rootHost != nil && activitylist.InPage(m.rootHost.Focused())
	if msg.Code == tea.KeyEsc && !m.treeFilterBlocksEscPop() && !inPage {
		if m.FocusStack.Top() == FocusTree {
			m.FocusStack.Pop()
		}
		if m.compactSettings() {
			m.layoutSettingsFocus()
		}
		return m, nil
	}
	if !m.focusTreeHostControl() {
		return m, nil
	}
	if m.activity.view == activitySettings && msg.Code == tea.KeyTab {
		stops := [...]ui.ComponentID{activitylist.FilterID, settingsScopeSwitchID, activitylist.ListID}
		for i, id := range stops {
			if id == m.rootHost.Focused() {
				delta := 1
				if msg.Mod.Contains(tea.ModShift) {
					delta = -1
				}
				m.rootHost.Focus(stops[(i+delta+len(stops))%len(stops)])
				return m, nil
			}
		}
	}
	if msg.Code == tea.KeyF10 && msg.Mod == tea.ModShift {
		if focused := m.rootHost.Focused(); focused != activitylist.ListID && focused != shelltree.TreeID && !activitylist.InPage(focused) {
			anchor, _ := m.screenRectOf(focused)
			return m, m.openMenuFor(anchor, m.sidebarCommands())
		}
	}
	res := m.rootHost.Handle(msg)
	cmd := m.handleHostAction(res.Action)
	return m, tea.Batch(res.Cmd, cmd)
}

// sidebarCommands are the commands of the open sidebar, not of one row. A
// right-click on its free part opens them, and so does the menu key on its search
// or on a start row.
func (m *App) sidebarCommands() *ui.ContextMenuState {
	switch m.activity.view {
	case activityFiles:
		return m.treeResourceMenu(nil)
	case activityAgents:
		return m.agentItemMenu(ui.ListItem{}, false)
	case activityWorkspaces:
		return &ui.ContextMenuState{Title: "Recent Workspaces", Sections: []ui.ContextMenuSection{m.workspaceNavigationActions()}}
	case activityRemotes:
		return m.remoteItemMenu(ui.ListItem{})
	}
	return nil
}

func (m *App) focusTreeHostControl() bool {
	if m.rootHost == nil {
		return false
	}
	if m.activity.view == activityFiles {
		if focused := m.rootHost.Focused(); !m.tree.screen.TakesFocus(focused) {
			m.rootHost.Focus(shelltree.TreeID)
		}
	} else if m.activity.list != nil {
		if focused := m.rootHost.Focused(); !m.activity.list.TakesFocus(focused) && !activitylist.InPage(focused) &&
			(m.activity.view != activitySettings || focused != settingsScopeSwitchID) {
			m.rootHost.Focus(activitylist.ListID)
		}
	}
	return true
}

// treeFilterBlocksEscPop reports whether Esc should clear the tree filter
// (via sidebarHost/model) instead of popping FocusTree from the stack.
func (m *App) treeFilterBlocksEscPop() bool {
	if m.activity.view != activityFiles && m.activity.list != nil {
		return m.activity.list.Query() != ""
	}
	if m.Tree.Model == nil {
		return false
	}
	return m.Tree.Model.FilterActive() || m.Tree.Model.Filter() != ""
}

// editorSourceKey resolves the registry first. A few language commands
// still have editor-local keys rather than configurable bindings.
func (m *App) editorSourceKey(msg tea.KeyPressMsg) ui.ActionID {
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil {
			if needsEditorSource(match.ID) {
				return match.ID
			}
			return ""
		}
	}
	return localLanguageKey(msg)
}

func localLanguageKey(msg tea.KeyPressMsg) ui.ActionID {
	switch msg.String() {
	case "alt+o":
		return "lsp.outline"
	case "f2":
		return "lsp.rename"
	case "ctrl+space":
		return "lsp.completion"
	case "alt+k":
		return "lsp.hover"
	case "f8":
		return "lsp.nextError"
	case "shift+f8":
		return "lsp.previousError"
	}
	return ""
}

func (m *App) dispatchEditorKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.clearDiagHoverPopup()
	nb := m.activeNotebook()
	if nb != nil || m.markdownPreviewOwnsKeys() {
		if id := m.editorSourceKey(msg); id != "" {
			// An open cell is itself a source editor. Leave its native editing
			// keys (including split cell) there, not in the file's JSON.
			_, native := ui.FindEditorAction(id)
			if nb == nil || nb.Editor() == nil || !native {
				cmd, _ := m.runEditorContextAction(id)
				return m, cmd
			}
		}
		if nb != nil {
			return m.dispatchNotebookKey(nb, msg)
		}
		return m.dispatchMarkdownPreviewKey(m.activeMarkdown(), msg)
	}
	msg = ui.EditorClipboardKey(msg)
	if cmd, handled := m.routeCompletionKey(msg); handled {
		return m, cmd
	}
	if msg.Code == tea.KeyTab && msg.Mod == 0 {
		if cmd, ok := m.requestTemplate(m.EditorState.Editor, true); ok {
			return m, cmd
		}
	}
	if cmd, handled := m.requestTagKey(msg); handled {
		return m, cmd
	}
	if ui.IsCopyChord(msg) {
		// With no selection the editor copies the caret line, as VS Code does.
		return m, m.EditorState.Editor.CopyCommand()
	}
	if ui.IsPasteChord(msg) {
		return m, m.beginEditorClipboardPaste(m.EditorState.Editor)
	}
	// Editor context actions from the registry (file.save, edit.undo,
	// edit.redo), so that the bindings of the status bar's hints are the ones
	// that run.
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil {
			if cmd, ok := m.runEditorContextAction(match.ID); ok {
				return m, cmd
			}
		}
	}
	if msg.Code == tea.KeyEsc {
		if m.lsp.signature != nil || m.lsp.signatureIntent != nil {
			m.closeSignatureHelp()
			return m, nil
		}
		if m.lsp.popup.RenameArmed {
			m.lsp.popup.RenameArmed = false
			m.Feedback.NotifyInfo("Rename cancelled")
			return m, nil
		}
		if m.lsp.completion != nil || m.lsp.completionIntent != nil {
			m.closeCompletionPopup()
			return m, nil
		}
		if m.EditorState.Editor.SnippetActive() {
			m.closeEditorSnippet()
			m.EditorState.Editor.CancelSnippet()
			m.EditorState.Editor.ClearSelection()
			return m, nil
		}
		m.noteSuggestionDismissed(m.EditorState.Editor)
		if m.EditorState.Editor.DismissGhostText() {
			m.editor.ghost = nil
			return m, nil
		}
		if m.EditorState.Editor.HasMultipleCarets() {
			return m, m.EditorState.Editor.HandleEvent(editor.ActionMsg{ID: "select.singleCaret"})
		}
		// A selection is transient editor UI: drag selections persist for
		// editing, so the first Esc only drops them.
		if m.EditorState.Editor.HasSelection() {
			m.EditorState.Editor.ClearSelection()
			return m, nil
		}
		if live := m.activeLive(); live != nil && live.EndEdit() {
			m.mainHost().MarkComponentPaint(live.ID())
			return m, nil
		}
		// Esc is contextual "back" in the editor and closes the active tab
		// after transient editor UI has been dismissed. Ctrl+W reaches this
		// same dirty-safe close path through the global action registry.
		m.closeEditorTab()
		return m, nil
	}
	// The live Markdown view moves the caret over what it shows and makes
	// the structural edits of lists, quotes and tables. Typing and the other
	// edits go to the editor, which owns the text.
	if live := m.activeLive(); live != nil {
		if handled, cmd := live.HandleKey(msg); handled {
			m.closeCompletionPopup()
			if m.rootHost != nil {
				m.rootHost.MarkComponentPaint(live.ID())
			}
			return m, cmd
		}
	}
	// Outline/completion navigation is handled when the floating window is
	// focused (dispatchFloatingWindowKey). Keep editor-path fallbacks only
	// when the popup exists but somehow did not take focus.
	if m.lsp.popup.OutlineOpen && m.windowManager != nil && m.windowManager.Window(outlinePopupID) != nil {
		return m, m.handleOutlinePopupKey(msg)
	}
	// Typing continues with the suggestions on screen; the editor's typing
	// hook decides whether they still apply. Other keys close them.
	if m.lsp.completion != nil && !editorTypingKey(msg) {
		m.closeCompletionPopup()
	}
	if m.EditorState.Editor.IsOpen() && m.ws.LSPMgr() != nil {
		if id := localLanguageKey(msg); id != "" {
			cmd, _ := m.runEditorContextAction(id)
			return m, cmd
		}
	}
	if m.findKey(msg) {
		return m, nil
	}
	if m.EditorState.Editor.IsOpen() {
		switch msg.String() {
		case "ctrl+.":
			ed := m.EditorState.Editor
			if rect, mounted := m.screenRectOf(m.editor.screen.ID()); mounted {
				if cx, cy, visible := ed.PositionScreenPosition(editor.Position{Line: ed.CursorLine(), Col: ed.CursorCol()}, rect.X, rect.Y); visible {
					m.showContextMenuAt(cx, cy)
				}
			}
			return m, nil
		case "esc":
			if m.find.replace != nil {
				m.closeFindReplace()
				return m, nil
			}
		}
	}
	cmd := m.EditorState.Editor.HandleEvent(msg)
	layout := m.computeLayout()
	m.EditorState.Editor.RefreshCursorHover(layout.SidebarW, layout.ChatAreaTop)
	m.updateDiagHoverPopupFromCursor()
	if cmd != nil {
		return m, cmd
	}
	return m, nil
}

func (m *App) dispatchFloatingWindowKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	if fw := m.windowManager.Focused(); fw != nil {
		if isContextMenuWindow(fw.ID) {
			return m, m.handleContextMenuKey(msg)
		}
		switch fw.ID {
		case string(ui.OverlaySnippetChoices):
			if msg.Code == tea.KeyEsc {
				m.overlayHost.Close(ui.OverlaySnippetChoices)
				return m, nil
			}
			if msg.Code == tea.KeyTab {
				msg = tea.KeyPressMsg{Code: tea.KeyEnter}
			}
			return m, m.forwardEventToWindowContent(fw, msg)
		case string(ui.OverlayWorkspaceDelete):
			return m, m.forwardEventToWindowContent(fw, msg)
		case "find-replace":
			return m, m.handleFindReplaceKey(msg)
		case "dirty-close-prompt":
			return m, m.handleDirtyPromptKey(msg)
		case string(ui.OverlayOperationIssue), string(stopAgentOverlay):
			return m, m.forwardEventToWindowContent(fw, msg)
		case string(navDrawerOverlay):
			return m, m.forwardEventToWindowContent(fw, msg)
		case string(ui.OverlayNavigation), string(ui.OverlayInlayHints):
			// The native body owns Escape's detail Back and list Close ladder.
			return m, m.forwardEventToWindowContent(fw, msg)
		case string(ui.OverlaySettingsPrompt):
			return m, m.handleSettingsPromptKey(msg)
		case "agent-prompt":
			return m, m.handleAgentPromptKey(msg)
		case "text-prompt":
			return m, m.handleTextPromptInput(msg)
		case "tree-delete-confirm":
			return m, m.handleTreeDeleteConfirmKey(msg)
		case string(overlayTreeMove):
			return m, m.treeMoveConfirmKey(msg)
		case completionPopupID:
			return m.handleCompletionKey(fw, msg)
		case "outline-popup":
			return m, m.handleOutlinePopupKey(msg)
		case "command-palette":
			if msg.Code == tea.KeyEsc {
				m.overlayHost.Close(ui.OverlayCommandPalette)
				return m, nil
			}
			if m.palette.model != nil {
				// Route text-editing keys to the search field; navigation/enter
				// to the list. The model handles the filter callback.
				refresh, cmd := m.handleCommandPaletteInput(msg)
				if refresh {
					m.refreshCommandPaletteFrame()
				}
				return m, cmd
			}
			return m, nil

		case "find-in-files", "replace-in-files":
			if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)

		case string(reviewedEditOverlay), string(codeActionsOverlay), string(gitLogFiltersOverlay), string(gitAmendEditorOverlay):
			return m, m.forwardEventToWindowContent(fw, msg)

		case "textoverlay":
			return m.handleTextOverlayKey(msg, &cmds)

		default:
			if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(fw.ID)); ok && msg.Code == tea.KeyEsc && !ui.IsModifiedEscape(msg) {
				if screen := m.terminals.screens[id]; screen != nil && screen.ReadOnly() && !screen.HasSelection() {
					return m, m.closePopupWindowByID(fw.ID)
				}
			}
			if ui.IsTerminalOverlay(ui.OverlayID(fw.ID)) {
				if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				fw.MarkContentDirty()
				return m, tea.Batch(cmds...)
			}
			if msg.Code == tea.KeyEsc {
				m.closePopupWindowByID(fw.ID)
				return m, nil
			}
			if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	return m, tea.Batch(cmds...)
}

func (m *App) dispatchTabBarKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.tabBarVisible() && m.panes.tabs != nil && m.rootHost != nil {
		m.syncTabBarHost()
		host := m.hostFor(m.panes.tabs.TabsControl().ID())
		host.Focus(m.panes.tabs.TabsControl().ID())
		res := host.Handle(msg)
		cmd := m.handleTabBarHostResult(res)
		if msg.Code == tea.KeyEsc && m.FocusStack.Top() == FocusTabBar {
			m.FocusStack.Pop()
			return m, cmd
		}
		if res.Handled {
			return m, cmd
		}
	}
	switch msg.Code {
	case tea.KeyLeft:
		m.Win.Prev()
		m.handleTabSwitch()
		return m, nil
	case tea.KeyRight:
		m.Win.Next()
		m.handleTabSwitch()
		return m, nil
	case tea.KeyEnter:
		if m.FocusStack.Top() == FocusTabBar {
			m.FocusStack.Pop()
		}
		m.handleTabSwitch()
		return m, nil
	case tea.KeyEsc:
		if m.FocusStack.Top() == FocusTabBar {
			m.FocusStack.Pop()
		}
		return m, nil
	default:
		if m.FocusStack.Top() == FocusTabBar {
			m.FocusStack.Pop()
		}
	}
	return m, nil
}

func (m *App) handleTextOverlayKey(msg tea.KeyPressMsg, cmds *[]tea.Cmd) (tea.Model, tea.Cmd) {
	// Copy never closes the attachment editor. Esc owns dismissal.
	overlay := m.sessionTextOverlay()
	if overlay == nil {
		return m, nil
	}
	if ui.IsCopyChord(msg) && overlay.HasActiveSelection() {
		return m, m.clipboardCopyCommand(overlay.SelectedText())
	}
	if fw := m.windowManager.Focused(); fw != nil {
		if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
			*cmds = append(*cmds, cmd)
		}
		fw.MarkContentDirty()
	}
	return m, tea.Batch(*cmds...)
}

func (m *App) dispatchChatKey(msg tea.KeyPressMsg, cmds *[]tea.Cmd) (tea.Model, tea.Cmd) {
	if m.chatFindChord(msg) {
		m.openChatFind()
		return m, nil
	}
	// Chat input copy/cut/clear chords are owned by the composer's
	// TextArea (see tui/input applyClipboardChord): Ctrl+C and Ctrl+Shift+C
	// copy a live selection, Ctrl+C with no selection clears the draft, and
	// Ctrl+X cuts. The viewmodel must not shadow them or the two layers would
	// disagree about selection state.
	if msg.Code == tea.KeyEsc {
		if m.ws.Logger() != nil {
			m.ws.Logger().Debug("CANCEL", "esc", "mode", m.OverlayState.Name())
		}
		cmd := m.handleCancel()
		// The ladder can drop the selection or clear the draft, so the
		// persisted draft is refreshed on the same keystroke.
		m.persistComposerDraftIfChanged()
		return m, cmd
	}

	// Ctrl+V / Ctrl+Shift+V read the SYSTEM clipboard (image-first) instead of
	// relying on terminal bracketed paste, which can carry text only. Terminals
	// that paste themselves (GNOME Terminal) deliver bracketed PasteMsg instead
	// and never send this keypress, so the two paths cannot double-insert.
	if ui.IsPasteChord(msg) {
		return m, m.beginInputClipboardPaste(m.sessionDraft(), clipboardAsyncPasteInputImageFirst)
	}
	if m.questionEnter(msg) {
		return m, nil
	}
	if cmd, spoken := m.voiceEnter(msg); spoken {
		return m, cmd
	}
	switch msg.String() {
	case "ctrl+alt+e":
		if ml := m.activeMessageList(); ml != nil {
			ml.ToggleLastDisclosure()
			m.presentAgentThoughts(m.AgentView.ActiveID())
		}
		return m, nil
	}

	if m.AgentView.ActiveNode() != nil {
		switch msg.Code {
		case tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
			if msg.Code == tea.KeyHome || msg.Code == tea.KeyEnd {
				// Home/End go to the chat input when the input has content
				// (the user is editing). Only route to the message list when
				// the input is empty and a conversation is shown (scroll to top/bottom).
				if m.composer.input.Value() != "" {
					break // fall through to input.Update below
				}
			}
			if m.chat.screen != nil && m.rootHost != nil {
				host := m.hostFor(m.chat.screen.ID())
				host.Focus(m.chat.screen.ID())
				res := host.Handle(msg)
				if res.Handled {
					return m, nil
				}
			}
			return m, tea.Batch(*cmds...)
		}
	}

	switch msg.String() {
	case "ctrl+]", "ctrl+[":
		if m.Win.IsOpen() {
			if msg.String() == "ctrl+]" {
				m.Win.Next()
			} else {
				m.Win.Prev()
			}
			m.handleTabSwitch()
			return m, nil
		}
	case "ctrl+t":
		if m.Win.IsOpen() && m.Win.TabCount() >= 1 {
			m.setFocusTabBar()
			return m, nil
		}
	case "ctrl+1":
		// Fallback when ActionRegistry has not registered view.focus.sidebar.
		m.toggleFocusTree()
		return m, nil
	}

	steering, blocking, parked := m.composerRunMode(m.AgentView.ActiveNode())
	if msg.Code == tea.KeyEnter && !msg.Mod.Contains(tea.ModAlt) && !m.lsp.popup.RenameArmed {
		if node := m.AgentView.ActiveNode(); node != nil && node.State != nil {
			text := strings.TrimSpace(m.composer.input.Value())
			// A new message to a main agent continues past its parked failure;
			// the session settles the exact incident at admission. A child's
			// task belongs to its parent, so refuse before the draft is consumed.
			if parked && !node.IsOrchestrator() && text != "" && !strings.HasPrefix(text, "/") {
				if m.Feedback != nil {
					m.Feedback.NotifyInfo("The agent stopped. Choose Retry now or Stop before you send another message.")
				}
				return m, nil
			}
		}
	}
	hadMentions, hadCommands := m.composer.input.MentionActive(), m.composer.input.SlashActive()
	updated, cmd, evt := m.composer.input.Update(msg, steering, blocking)
	m.composer.input = updated
	if updated.SlashActive() && !hadCommands {
		*cmds = append(*cmds, m.loadAgentCommands())
	}
	if updated.MentionActive() && !hadMentions {
		m.syncComposerMentions()
		*cmds = append(*cmds, m.launcherCapabilitiesCmd(time.Now()))
	} else if hadMentions && !updated.MentionActive() && m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	m.persistComposerDraftIfChanged()
	if cmd != nil {
		*cmds = append(*cmds, cmd)
	}
	*cmds = append(*cmds, m.handleInputEvent(evt)...)

	return m, tea.Batch(*cmds...)
}

func (m *App) handleInputEvent(evt any) []tea.Cmd {
	var cmds []tea.Cmd
	switch e := evt.(type) {
	case input.SubmitEvent:
		// Rename arming overrides the normal submit: the user typed a
		// new symbol name after F2. We consume the text and fire the
		// rename request instead of sending it as a chat message.
		if m.lsp.popup.RenameArmed {
			m.lsp.popup.RenameArmed = false
			cmds = append(cmds, m.submitRename(e.Text))
			return cmds
		}
		if agentID := m.activeAgentTabID(); agentID != "" {
			cmds = append(cmds, m.submitPreparedInput(agentID, provider.InputWithRefs(e.Text, e.ReferenceIDs), e.DraftRevision))
		} else if m.Feedback != nil {
			m.Feedback.NotifyError("Message not sent. Open a chat first.")
		}
	case input.SteeringSubmitEvent:
		if agentID := m.activeAgentTabID(); agentID != "" {
			cmds = append(cmds, m.submitSteering(agentID, e.Text, e.ReferenceIDs))
		} else if m.Feedback != nil {
			m.Feedback.NotifyError("Note not sent. Open a chat first.")
		}
	case input.SubmitHeldEvent:
		m.focusPendingDeck()
	case input.SlashCommandEvent:
		cmds = append(cmds, m.executeSlashCommandWithRefs(e.Command, e.ReferenceIDs))
	case input.MentionSelection:
		cmds = append(cmds, m.storeMention(e))
	case input.UnknownCommandEvent:
		if agentID := m.activeAgentTabID(); agentID != "" && m.sessionRunsAgentProgram() {
			// An agent program has its own commands, such as /review. Crude
			// does not know them, so the draft goes to the agent as a message.
			cmds = append(cmds, m.submitPreparedInput(agentID, provider.InputWithRefs(m.composer.input.Value(), nil), m.composer.input.DraftRevision()))
			return cmds
		}
		m.Feedback.NotifyError(fmt.Sprintf("%s is not a command. Type / to see the commands, or add text to send it as a message.", e.Name))
	case input.HistoryRecallEvent:
		cmds = append(cmds, m.recallPrompt(e))
	case input.SettingsOpenEvent:
		m.openSessionSettings()
	case input.PasteAttachmentEvent, input.PasteFragmentEvent, input.PastePendingEvent, input.AttachFilesEvent:
		cmds = append(cmds, m.handleComposerEvent(m.sessionDraft(), evt.(input.Event))...)
	}
	return cmds
}

// dispatchPasteMsg routes a tea.PasteMsg (from bracketed-paste mode or
// an explicit Ctrl+V) to the correct focus target.
//
// Before this fix, the only two cases the dispatcher knew about were
// "editor" and "everything else → chat input". That meant paste
// silently went to the chat input even when the user was in a
// settings form, a find/replace popup, a text overlay, the file
// picker, the composer, the context menu's text field, etc., which
// is why "Ctrl+V doesn't work in settings" was the user's #1 pain.
//
// The dispatch mirrors dispatchKeyPress: it asks the focus resolver
// "where am I?" and routes only to that owner. Root-host views return
// even when their focused control declines the paste; only FocusInput
// (or no explicit owner) reaches the chat input.
func (m *App) dispatchPasteMsg(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	if fw := m.focusedPopup(); fw != nil && isContextMenuWindow(fw.ID) {
		return m, m.contextMenuInput(msg)
	}
	var cmds []tea.Cmd
	if screen := m.mainTerminalOwnsKeys(); screen != nil {
		host := m.hostFor(screen.ID())
		host.Focus(screen.ID())
		result := host.Handle(msg)
		return m, tea.Batch(result.Cmd, m.handleHostAction(result.Action))
	}
	if m.sessionDeckCapturesInput() && m.focusedPopup() == nil {
		return m, m.handleSessionDeckEvent(msg)
	}
	if m.termDockOwnsKeys() && m.focusedPopup() == nil {
		return m.dispatchTermDockPaste(msg)
	}
	if large := m.activeLargeView(); large != nil && m.focusTarget() == FocusInput && m.focusedPopup() == nil {
		res := m.mainHost().Deliver(large.ID(), msg)
		return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
	}
	if m.emptyPaneActive() && m.focusTarget() == FocusInput && m.focusedPopup() == nil {
		if picker := m.ensureMainPanes().group(m.Win.ActiveGroup()).restore; picker != nil {
			host := m.mainHost()
			host.Focus(picker.filterID())
			res := host.Handle(msg)
			return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
		}
		return m, nil
	}
	if page := m.activeSettingsPage(); page != nil && m.focusTarget() == FocusInput && m.focusedPopup() == nil {
		m.syncRootFocus()
		result := m.mainHost().Handle(msg)
		if result.Handled {
			m.markSettingsChanged(page)
		}
		return m, tea.Batch(result.Cmd, m.handleHostAction(result.Action))
	}
	if (m.activeImageView() != nil || m.activeSceneView() != nil || m.activePDFView() != nil) && m.focusedPopup() == nil && m.focusTarget() == FocusInput {
		return m, nil
	}

	switch m.focusTarget() {
	case FocusDetails:
		return m, nil // Never paste into the composer behind the read-only column.
	case FocusEditor:
		if m.markdownPreviewOwnsKeys() || m.notebookOwnsKeys() {
			return m, nil // the rendered document is read-only; a notebook owns its keys
		}
		if m.EditorState.ActiveView != "" && m.EditorState.Editor.IsOpen() {
			cmd := m.EditorState.Editor.HandleEvent(msg)
			return m, cmd
		}

	case FocusLauncher:
		if !m.focusLauncherHostControl() {
			return m, nil
		}
		res := m.rootHost.Handle(msg)
		return m, res.Cmd

	case FocusTree:
		if !m.focusTreeHostControl() {
			return m, nil
		}
		res := m.rootHost.Handle(msg)
		cmd := m.handleHostAction(res.Action)
		return m, tea.Batch(res.Cmd, cmd)

	case FocusTabBar:
		if m.rootHost == nil {
			return m, nil
		}
		if m.tabBarVisible() && m.panes.tabs != nil {
			m.syncTabBarHost()
			host := m.hostFor(m.panes.tabs.TabsControl().ID())
			host.Focus(m.panes.tabs.TabsControl().ID())
			res := host.Handle(msg)
			return m, m.handleTabBarHostResult(res)
		}
		return m, nil

	case FocusFloatingWindow:
		// A popup is focused. Text overlays whose fields are bound to
		// retained state (find/replace, palette filter, text prompt) take the
		// paste through the same owner path as their keys; every other
		// window content handles it itself.
		if fw := m.windowManager.Focused(); fw != nil {
			var cmd tea.Cmd
			switch fw.ID {
			case string(ui.OverlayFindReplace):
				cmd = m.pasteFindReplace(msg)
			case string(ui.OverlayCommandPalette):
				_, cmd = m.handleCommandPaletteInput(msg)
			case string(ui.OverlayTextPrompt):
				cmd = m.handleTextPromptInput(msg)
			default:
				cmd = m.pasteToWindowContent(fw, msg)
			}
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...)
	}

	// FocusInput / FocusNone → route to chat input. Other root-host focus
	// owners return above even when they do not consume the paste, so a paste
	// can never leak into a hidden chat input.
	// Windows Terminal consumes Ctrl+V itself. With an image-only clipboard
	// it emits an empty bracketed paste instead of an application keypress.
	// Only the chat composer can attach that image; text pastes remain exact,
	// and an empty paste with no image stays a silent no-op.
	if msg.Content == "" {
		return m, m.beginInputClipboardPaste(m.sessionDraft(), clipboardAsyncPasteInputImage)
	}
	m.composer.input.SetReferenceStore(m.RefStore())
	canType := false
	if n := m.AgentView.ActiveNode(); n != nil && n.State != nil {
		canType = !n.State.Completed && n.State.IsActive()
	}
	updated, cmd, evt := m.composer.input.Update(msg, canType && !m.OverlayState.IsBlocking(), m.OverlayState.IsBlocking())
	m.composer.input = updated
	m.persistComposerDraftIfChanged()
	if cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.handleInputEvent(evt)...)
	return m, tea.Batch(cmds...)
}

// pasteToWindowContent forwards a PasteMsg to the content of a
// focused floating window. The content must implement either
// HandleEvent(tea.Msg) tea.Cmd or Update(tea.Msg), whichever
// matches its public API. Returns the resulting cmd (or nil).
func (m *App) pasteToWindowContent(fw *wm.FloatingWindow, msg tea.PasteMsg) tea.Cmd {
	if fw == nil || fw.Content == nil {
		return nil
	}
	// The paste may change the focused text control (value, cursor,
	// horizontal viewport). Mark the window dirty so the new text is
	// actually painted; without this the value sat in the model until
	// mouse motion or an arrow key forced a repaint.
	defer fw.MarkContentDirty()
	switch c := fw.Content.(type) {
	case *ui.WindowFrameWidget:
		// The same path as keys and pointer events, so a paste's resulting
		// action (an attachment request, a native paste) is never dropped.
		cmd, _ := m.forwardNativeWindowContent(fw, c, msg)
		return cmd
	case interface{ HandleEvent(tea.Msg) tea.Cmd }:
		return c.HandleEvent(msg)
	case interface{ Update(tea.Msg) tea.Cmd }:
		return c.Update(msg)
	}
	return nil
}

//  ─ LSP request commands             ──
//
// The functions below return a tea.Cmd that fires the LSP request in a
// goroutine and dispatches the result back into the app via a custom msg
// handled in update.go. Qualified location navigation lives in lsp_navigation.go.
//
// We keep these as separate Cmd-returning helpers so the key handler stays
// short and readable. Each helper returns nil (no-op) when the editor is not
// open or the LSP is not running for the active file.

// lspDocumentSymbolsResultMsg is the response to a "document symbols" request.
// symbols is empty when the file has no symbols (empty file, server unsupported).
type lspDocumentSymbolsResultMsg struct {
	owner      *editor.Editor
	revision   uint64
	generation uint64
	filePath   string
	symbols    []insight.LSPSymbol
}

// lspRenameResultMsg is the response to a "rename" request.
type lspRenameResultMsg struct {
	owner      *editor.Editor
	revision   uint64
	generation uint64
	filePath   string
	newName    string
	preview    livedoc.ReviewedEditPreview
	port       shellport.ReviewedEdits
	err        error
}

// requestDocumentSymbolsCmd refreshes the document outline for the current
// file and shows it in the outline panel.
func (m *App) requestDocumentSymbolsCmd() tea.Cmd {
	if !m.EditorState.Editor.IsOpen() || m.ws.LSPMgr() == nil {
		return nil
	}
	filePath := m.EditorState.Editor.FilePath()
	conn, status, _ := m.ws.LSPMgr().Status()
	if !conn || status != editor.LSPConnected {
		m.Feedback.NotifyInfo("The language server is not ready for this file.")
		return nil
	}
	lspMgr := m.ws.LSPMgr()
	ctx, generation := m.lspRequestContext()
	owner, revision := m.EditorState.Editor, m.EditorState.Editor.Revision()
	return tea.Cmd(func() tea.Msg {
		syms := lspMgr.RequestDocumentSymbols(ctx, filePath)
		return lspDocumentSymbolsResultMsg{owner: owner, revision: revision, generation: generation, filePath: filePath, symbols: syms}
	})
}

// startRenameCmd opens the rename input prompt, pre-filled with the symbol at
// the cursor. The actual rename request fires when the user confirms the new
// name in the input.
func (m *App) startRenameCmd() tea.Cmd {
	if !m.EditorState.Editor.IsOpen() || m.ws.LSPMgr() == nil {
		return nil
	}
	conn, status, _ := m.ws.LSPMgr().Status()
	if !conn || status != editor.LSPConnected {
		m.Feedback.NotifyInfo("The language server is not ready for this file.")
		return nil
	}
	owner, revision := m.EditorState.Editor, m.EditorState.Editor.Revision()
	if _, ok := m.ws.(shellport.ReviewedEdits); !ok {
		m.Feedback.NotifyInfo("Rename is not available in this window.")
		return nil
	}
	for _, tab := range m.EditorState.Tabs {
		if tab.Editor.Modified() {
			m.Feedback.NotifyInfo("Save modified files before a workspace rename")
			return nil
		}
	}
	anchor := m.editorPopoverAnchor(m.EditorState.Editor, textPromptWidth, textPromptHeight)
	m.openEditorTextPrompt(anchor, ui.TextPromptRename, "Rename symbol", "Enter a new name to preview the changes.", "", func(value string) error {
		if value == "" {
			return fmt.Errorf("name cannot be empty")
		}
		if owner != m.EditorState.Editor || owner.Revision() != revision {
			return fmt.Errorf("document changed; request rename again")
		}
		m.runDetachedAsyncCmd(m.submitRename(value))
		return nil
	})

	return nil
}

// submitRename fires the actual rename request once the user has typed a
// new name. Called from the input handler when renameArmed is true.
func (m *App) submitRename(newName string) tea.Cmd {
	m.lsp.popup.RenameArmed = false
	if !m.EditorState.Editor.IsOpen() || m.ws.LSPMgr() == nil || newName == "" {
		return nil
	}
	filePath := m.EditorState.Editor.FilePath()
	line, col := m.EditorState.Editor.LSPCursorPosition()
	port, ok := m.ws.(shellport.ReviewedEdits)
	source, current := m.EditorState.Editor.CurrentInsightSource()
	state := m.EditorState.Editor.DocumentState()
	if !ok || !current || source.Kind != "canonical" || state.PendingEdits != 0 || state.InFlight || state.Conflict != nil || m.EditorState.Editor.Modified() {
		m.Feedback.NotifyInfo("Save the file, then rename the symbol.")
		return nil
	}
	ctx, generation := m.lspRequestContext()
	owner, revision := m.EditorState.Editor, m.EditorState.Editor.Revision()
	return tea.Cmd(func() tea.Msg {
		preview, err := port.PrepareLSPRename(ctx, source, line, col, newName)
		return lspRenameResultMsg{owner: owner, revision: revision, generation: generation, filePath: filePath, newName: newName, preview: preview, port: port, err: err}
	})
}

//  LSP result handlers ─

// handleDocumentSymbolsResult stores the symbols for the outline panel and
// opens it. Empty result closes the outline.
func (m *App) handleDocumentSymbolsResult(msg lspDocumentSymbolsResultMsg) {
	if len(msg.symbols) == 0 {
		m.Feedback.NotifyInfo("No symbols in file")
		m.lsp.popup.OutlineOpen = false
		m.closeOutlinePopup()
		return
	}
	m.lsp.popup.OutlineOpen = true
	m.Feedback.NotifyInfo(fmt.Sprintf("Outline: %d symbols", countSymbols(msg.symbols)))
	m.showOutlinePopup(msg.symbols)
}

// The core already prepared the immutable review. No shell reads or rebuilds
// source bytes, version identities, targets or preview evidence.
func (m *App) handleRenameResult(msg lspRenameResultMsg) tea.Cmd {
	if !m.acceptsLSPDocument(msg.generation, msg.filePath, msg.owner, msg.revision) {
		return releaseReviewedEditPreview(renameReviewRequest(msg))
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not rename the symbol", msg.err)
		return releaseReviewedEditPreview(renameReviewRequest(msg))
	}
	if msg.preview.ID == "" {
		m.Feedback.NotifyInfo("Rename found nothing to change.")
		return nil
	}
	m.showRenameReview(msg)
	return nil
}

// countSymbols returns the total number of symbols in a tree, including
// nested children. Used for the outline panel header.
func countSymbols(syms []insight.LSPSymbol) int {
	n := 0
	for _, s := range syms {
		n++
		n += countSymbols(s.Children)
	}
	return n
}

// ─── Outline popup ──────────────────────────────────────────────────────────

const outlinePopupID = "outline-popup"

type outlineRow = OutlineRow

func flattenOutline(syms []insight.LSPSymbol) []outlineRow {
	// Flatten the symbol tree (preserving depth for indentation).
	var flat []outlineRow
	var walk func(syms []insight.LSPSymbol, depth int)
	walk = func(syms []insight.LSPSymbol, depth int) {
		for _, s := range syms {
			flat = append(flat, outlineRow{Sym: s, Depth: depth})
			walk(s.Children, depth+1)
		}
	}
	walk(syms, 0)

	return flat
}

func (m *App) showOutlinePopup(syms []insight.LSPSymbol) {
	if m.windowManager == nil {
		return
	}

	flat := flattenOutline(syms)

	listItems := make([]ui.ListItem, 0, len(flat))
	for i, r := range flat {
		// Indent via Icon prefix so WindowFrame+List owns row paint.
		icon := strings.Repeat("  ", r.Depth) + editor.SymbolKindIcon(r.Sym.Kind)
		listItems = append(listItems, ui.ListItem{
			ID:      fmt.Sprintf("%d", i),
			Icon:    icon,
			Label:   r.Sym.Name,
			Payload: i,
		})
	}

	const (
		minW = 28
		maxW = 50
	)
	boxW := minW
	for _, it := range listItems {
		text := it.Icon + " " + it.Label
		if w := rendering.VisibleWidth(text) + 8; w > boxW {
			boxW = w
		}
	}
	if boxW > maxW {
		boxW = maxW
	}
	if boxW > m.width-4 {
		boxW = m.width - 4
	}
	// chrome (2) + rows
	boxH := max(min(len(listItems)+2, m.height-4), 6)
	if m.lsp.popup.OutlineCursor >= len(listItems) {
		m.lsp.popup.OutlineCursor = 0
	}
	if m.lsp.popup.OutlineCursor < 0 && len(listItems) > 0 {
		m.lsp.popup.OutlineCursor = 0
	}

	title := fmt.Sprintf("Outline · %d", len(listItems))
	frame := ui.BuildListPopupFrame(m.Theme, ui.ListPopupSpec{
		ID:       outlinePopupID,
		Title:    title,
		Items:    listItems,
		Selected: m.lsp.popup.OutlineCursor,
		Width:    boxW,
		Height:   boxH,
		Closable: false,
	})

	anchor := m.editorPopoverAnchor(m.EditorState.Editor, boxW, boxH)
	if anchor == nil {
		return
	}
	bounds, visible := m.editorHelpBounds(anchor.editor, boxW, boxH)
	if !visible {
		m.closeOutlinePopup()
		return
	}
	popupX, popupY := bounds.X, bounds.Y
	boxW, boxH = bounds.W, bounds.H

	if existing := m.windowManager.Window(outlinePopupID); existing != nil {
		if cw, ok := existing.Content.(*ui.ComponentWidget); ok && cw != nil {
			if list := ui.ListPopupList(cw); list != nil {
				list.SetItems(listItems)
				list.SelectIndex(m.lsp.popup.OutlineCursor)
				existing.SetSize(boxW, boxH)
				existing.SetPosition(popupX, popupY)
				existing.MarkContentDirty()
			} else {
				existing.Content = frame
				existing.SetSize(boxW, boxH)
				existing.SetPosition(popupX, popupY)
				existing.MarkContentDirty()
			}
		} else {
			existing.Content = frame
			existing.SetSize(boxW, boxH)
			existing.SetPosition(popupX, popupY)
			existing.MarkContentDirty()
		}
	} else {
		fw := wm.NewFloatingWindow(
			outlinePopupID,
			"",
			frame,
			boxW, boxH,
			wm.WithDecoration(false),
			wm.WithMovable(false),
			wm.WithResizable(false),
			wm.WithClosable(false),
			wm.WithModal(false),
			wm.WithFocusable(true),
			wm.WithClickOutside(wm.ClickOutsideCloseRoute),
		)
		fw.SetPosition(popupX, popupY)
		m.overlayHost.Open(ui.OverlayOutline, fw, ui.PopoverPolicy(true), func() {
			m.lsp.popup.OutlineOpen = false
			m.lsp.popup.OutlineRows = nil
			m.lsp.popup.OutlineCursor = 0
			m.lsp.popup.Outline = nil
		})
	}

	m.lsp.popup.OutlineRows = flat
	m.lsp.popup.OutlineOpen = true
	m.lsp.popup.Outline = anchor
}

func (m *App) closeOutlinePopup() {
	m.overlayHost.Close(ui.OverlayOutline)
}

func (m *App) syncOutlineListCursor() {
	if m.windowManager == nil {
		return
	}
	fw := m.windowManager.Window(outlinePopupID)
	if fw == nil {
		return
	}
	if cw, ok := fw.Content.(*ui.ComponentWidget); ok && cw != nil {
		if list := ui.ListPopupList(cw); list != nil {
			list.SelectIndex(m.lsp.popup.OutlineCursor)
			fw.MarkContentDirty()
			return
		}
	}
	// Rebuild only if frame is missing list content.
	if m.ws.LSPMgr() != nil && m.EditorState.Editor != nil {
		m.showOutlinePopup(m.ws.LSPMgr().DocumentSymbols(m.EditorState.Editor.FilePath()))
	}
}

func (m *App) handleOutlinePopupKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "down":
		if m.lsp.popup.OutlineCursor < len(m.lsp.popup.OutlineRows)-1 {
			m.lsp.popup.OutlineCursor++
			m.syncOutlineListCursor()
		}
	case "up":
		if m.lsp.popup.OutlineCursor > 0 {
			m.lsp.popup.OutlineCursor--
			m.syncOutlineListCursor()
		}
	case "enter":
		if m.lsp.popup.OutlineCursor >= 0 && m.lsp.popup.OutlineCursor < len(m.lsp.popup.OutlineRows) {
			sym := m.lsp.popup.OutlineRows[m.lsp.popup.OutlineCursor].Sym
			if err := m.EditorState.Editor.SetLSPCursorPosition(sym.Line, sym.Col); err != nil {
				m.Feedback.NotifyFailure("Could not go to the symbol", err)
			}
			m.EditorState.Editor.ScrollToCursor()
			layout := m.computeLayout()
			m.EditorState.Editor.RefreshCursorHover(layout.SidebarW, layout.ChatAreaTop)
			m.closeOutlinePopup()
		}
	case "esc":
		m.closeOutlinePopup()
	}
	return nil
}

func (m *App) jumpToOutline(idx int) {
	if idx < 0 || idx >= len(m.lsp.popup.OutlineRows) {
		return
	}
	m.jumpToSymbol(m.lsp.popup.OutlineRows[idx].Sym)
}

func (m *App) jumpToSymbol(sym insight.LSPSymbol) {
	if err := m.EditorState.Editor.SetLSPCursorPosition(sym.Line, sym.Col); err != nil {
		m.Feedback.NotifyFailure("Could not go to the symbol", err)
	}
	m.EditorState.Editor.ScrollToCursor()
	layout := m.computeLayout()
	m.EditorState.Editor.RefreshCursorHover(layout.SidebarW, layout.ChatAreaTop)
}
