package viewmodel

import (
	"time"

	"crude/workspace/docsave"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
)

// showDirtyClosePrompt opens the one unsaved-changes modal: Save, Discard,
// Cancel. Default focus is Cancel so an accidental Enter keeps the work safe.
func (m *App) showDirtyClosePrompt(path string) {
	if m.windowManager == nil {
		return
	}
	tab, ok := m.EditorState.Tabs[path]
	if !ok {
		return
	}
	// BaseTitle: the tab's ● dirty marker must not leak into dialog text;
	// the dialog itself communicates state.
	filename := tab.Editor.BaseTitle()
	if m.ws.Documents() != nil {
		m.ws.Documents().Cancel(tab.Editor.BufferID())
	}
	m.editor.dirtyPromptChoice = ui.DirtyCloseCancel
	frame := ui.BuildDirtyCloseFrame(m.Theme, filename, m.editor.dirtyPromptChoice)
	if intent := m.workspaces.switchIntent; intent != nil && intent.owner == m.ws && intent.prompt == tab.Editor {
		// Switching keeps this workspace running, so unsaved text can stay
		// in it: the middle choice keeps it instead of discarding it.
		frame = ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
			Title: "Switch workspace", Question: "Save the changes to " + filename + "?",
			Detail:   "Keep unsaved leaves the changes in this workspace. They are there when you come back.",
			Severity: ui.ConfirmPromptWarning, Width: 66, FocusedIndex: m.editor.dirtyPromptChoice,
			Buttons: []ui.ConfirmButtonSpec{{Label: "Save", ActionID: ui.ConfirmActionSave}, {Label: "Keep unsaved", ActionID: ui.ConfirmActionNo}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
		})
	}
	w, h := frame.Measure(80, 40)

	fw := wm.NewFloatingWindow(string(ui.OverlayDirtyClose), "", frame, w, h,
		wm.WithDecoration(false),
		wm.WithMovable(true), // drag by frame title row
		wm.WithResizable(false),
		wm.WithClosable(false),
		wm.WithModal(true),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(ui.OverlayDirtyClose, fw, ui.ModalDialogPolicy(), func() {
		m.editor.dirtyPromptPath = ""
	})
	m.editor.dirtyPromptPath = path
}

// dirtyPromptSave is called when the user picks "Save" in the
// dirty-close prompt. Saves the file (if it has a path) and then
// closes the tab. If the file changed on disk, the disk conflict dialog
// asks which version to keep.
func (m *App) dirtyPromptSave() tea.Cmd {
	path := m.editor.dirtyPromptPath
	if path == "" {
		return nil
	}
	tab, ok := m.EditorState.Tabs[path]
	if !ok {
		// Tab was already closed somehow; just dismiss.
		m.overlayHost.Close(ui.OverlayDirtyClose)
		return nil
	}
	if intent, ed := m.workspaceSwitchPrompt(); intent != nil {
		intent.saving = true
		// This is a switch decision, not a request to destroy this tab. A
		// failed/cancelled destination must leave the old view intact.
		return m.requestEditorSave(ed, docsave.Manual, false)
	}
	return m.requestEditorSave(tab.Editor, docsave.Manual, true)
}

// dirtyPromptDiscard is called when the user picks "Discard" in the
// dirty-close prompt. The document returns to the saved file, then the view
// closes. A workspace switch keeps the unsaved text instead.
func (m *App) dirtyPromptDiscard() {
	if intent, ed := m.workspaceSwitchPrompt(); intent != nil {
		intent.keepShared[ed] = switchEditorSeal(ed)
		intent.prompt, intent.saving = nil, false
		m.overlayHost.Close(ui.OverlayDirtyClose)
		// Existing void entry points enqueue continuation; Update drains it.
		m.editor.commands = append(m.editor.commands, m.continueRemoteWorkspaceSwitch())
		return
	}
	path := m.editor.dirtyPromptPath
	m.overlayHost.Close(ui.OverlayDirtyClose)
	m.openNextAgentPrompt()
	if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil {
		if m.discardLiveEditor(tab.Editor, true) {
			return
		}
	}
	if path != "" {
		m.closeEditorTabForce(path)
		// The user resolved this buffer's close decision, so a bulk close
		// waiting on it may proceed. A deferred close (writer still in flight)
		// resumes the walk from the save acknowledgement instead.
		if _, open := m.EditorState.Tabs[path]; !open {
			m.continuePendingTabClose()
		}
	}
}

// dirtyPromptCancel is called when the user picks "Cancel" in
// the dirty-close prompt. Dismisses the popup and keeps the tab open.
func (m *App) dirtyPromptCancel() {
	if intent, _ := m.workspaceSwitchPrompt(); intent != nil {
		m.cancelRemoteWorkspaceSwitch(true)
		m.openNextAgentPrompt()
		return
	}
	path := m.editor.dirtyPromptPath
	if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil {
		if state := m.editor.live[tab.Editor.Primary()]; state != nil {
			state.closeAfter, state.closeView = false, false
		}
		if state := m.editor.saves[tab.Editor.BufferID()]; state != nil {
			state.closeAfter = false
		}
	}
	m.overlayHost.Close(ui.OverlayDirtyClose)
	m.openNextAgentPrompt()
	// Cancelling a close preserves the document, so the deadline the prompt
	// suspended has to come back: otherwise a dirty buffer would sit with no
	// scheduled save until the next keystroke.
	m.rearmAfterDelayAutosave(path)
	m.panes.abortTabClose()
}

// rearmAfterDelayAutosave restores the After Delay deadline for one dirty
// buffer after a close decision stopped suppressing scheduling.
func (m *App) rearmAfterDelayAutosave(path string) {
	if m.editor.settings.AutoSave != setting.AutoSaveAfterDelay || m.ws.Documents() == nil || path == "" {
		return
	}
	tab := m.EditorState.Tabs[path]
	if tab == nil || tab.Editor == nil || tab.Editor.FilePath() == "" || !tab.Editor.Modified() {
		return
	}
	if m.editor.dirtyPromptPath == path {
		return
	}
	id := tab.Editor.BufferID()
	if state := m.editor.saves[id]; state != nil && (state.err != nil || state.discard || state.closeAfter) {
		return
	}
	m.ws.Documents().Schedule(id, path, tab.Editor.Revision(), time.Duration(m.editor.settings.AutoSaveDelay)*time.Millisecond)
}

// dirtyPromptCount is the number of buttons in the dirty-close dialog.
const dirtyPromptCount = 3

// handleDirtyPromptKey routes keypresses when the dirty-close dialog
// is open. Arrows/Tab move button focus in place (no tree rebuild);
// Enter activates the focused button; S/D/C are direct shortcuts;
// Esc cancels.
func (m *App) handleDirtyPromptKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.editor.dirtyPromptPath == "" {
		return nil
	}
	fw := m.windowManager.Window("dirty-close-prompt")
	if fw == nil {
		return nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok {
		return nil
	}
	switch msg.Code {
	case tea.KeyLeft, tea.KeyUp:
		if n := ui.MoveConfirmFocus(cw, -1, dirtyPromptCount); n >= 0 {
			m.editor.dirtyPromptChoice = n
		}
		return nil
	case tea.KeyRight, tea.KeyDown, tea.KeyTab:
		delta := 1
		if msg.Code == tea.KeyTab && msg.Mod.Contains(tea.ModShift) {
			delta = -1
		}
		if n := ui.MoveConfirmFocus(cw, delta, dirtyPromptCount); n >= 0 {
			m.editor.dirtyPromptChoice = n
		}
		return nil
	case tea.KeyEnter:
		return m.activateDirtyPromptButton(m.editor.dirtyPromptChoice)
	case tea.KeyEsc:
		m.dirtyPromptCancel()
		return nil
	}
	switch msg.String() {
	case "s", "S":
		m.editor.dirtyPromptChoice = ui.DirtyCloseSave
		return m.dirtyPromptSave()
	case "d", "D":
		m.editor.dirtyPromptChoice = ui.DirtyCloseDiscard
		m.dirtyPromptDiscard()
		return nil
	case "c", "C":
		m.editor.dirtyPromptChoice = ui.DirtyCloseCancel
		m.dirtyPromptCancel()
		return nil
	}
	return nil
}

// confirmFrameButtonAt maps content-local mouse coords to a confirm button index
// using the Host hit tree (WindowFrame product path).
func confirmFrameButtonAt(fw *wm.FloatingWindow, localX, localY int) int {
	if fw == nil {
		return -1
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok || cw == nil || cw.Host() == nil {
		return -1
	}
	// Ensure layout matches painted size.
	ww, hh := fw.Size()
	// Undecorated WindowFrame is painted into the full floating window size.
	cw.Host().Resize(ww, hh)
	cw.Host().Layout()
	id := cw.Host().HitTest(localX, localY)
	return ui.ConfirmButtonIndexFromID(id)
}
