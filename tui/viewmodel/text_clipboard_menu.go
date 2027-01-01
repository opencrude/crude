package viewmodel

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/filepicker"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/tui/wm"
)

// textClipboardHit pairs the text control a whole-text context menu edits with
// the component that must receive the edit. Composites (form fields, overlay
// editors, question write-ins) sync their own model only when an edit flows
// through their Handle, so Cut dispatches a synthetic Ctrl+X to the owner
// instead of mutating the inner editor behind its back.
type textClipboardHit struct {
	host   *ui.Host
	id     ui.ComponentID
	owner  ui.Component
	target ui.TextClipboardTarget
}

// textClipboardHitIn resolves the component a host hit-tested at a point in
// the host's coordinate space into a clipboard hit. Composites that hide their
// children from hit-testing (forms) resolve the control themselves through
// TextControlAtProvider.
func textClipboardHitIn(host *ui.Host, id ui.ComponentID, x, y int) (textClipboardHit, bool) {
	if host == nil {
		return textClipboardHit{}, false
	}
	c := host.Component(id)
	if c == nil {
		return textClipboardHit{}, false
	}
	if provider, ok := c.(ui.TextControlAtProvider); ok {
		rect, _ := host.ScreenRect(id)
		owner := provider.TextControlAt(x-rect.X, y-rect.Y)
		if owner == nil {
			return textClipboardHit{}, false
		}
		target := ui.TextClipboardTargetIn(owner)
		if target == nil {
			return textClipboardHit{}, false
		}
		return textClipboardHit{host: host, id: id, owner: owner, target: target}, true
	}
	target := ui.TextClipboardTargetIn(c)
	if target == nil {
		return textClipboardHit{}, false
	}
	return textClipboardHit{host: host, id: id, owner: c, target: target}, true
}

// shellTextClipboardHit resolves a text control in the root host. The deck
// and floating windows are resolved in their own coordinate space.
func (m *App) shellTextClipboardHit(mouse tea.Mouse) (textClipboardHit, bool) {
	if m.rootHost == nil {
		return textClipboardHit{}, false
	}
	return textClipboardHitIn(m.rootHost, m.rootHost.HitTest(mouse.X, mouse.Y), mouse.X, mouse.Y)
}

// deckTextClipboardHit hit-tests the session deck panel, whose host works in
// deck-local coordinates.
func (m *App) deckTextClipboardHit(mouse tea.Mouse) (textClipboardHit, bool) {
	proj := m.activeSessionDeck()
	if proj == nil || proj.deckHost == nil {
		return textClipboardHit{}, false
	}
	if m.sessions.deckRect.Empty() || !m.sessions.deckRect.Contains(mouse.X, mouse.Y) {
		return textClipboardHit{}, false
	}
	x, y := mouse.X-m.sessions.deckRect.X, mouse.Y-m.sessions.deckRect.Y
	return textClipboardHitIn(proj.deckHost, proj.deckHost.HitTest(x, y), x, y)
}

// textClipboardMenuSection offers the selection explicitly and keeps the
// separate whole-value Copy action.
func (m *App) textClipboardMenuSection(hit textClipboardHit) ui.ContextMenuSection {
	secret := hit.target.TextSecret()
	editable := hit.target.TextEditable() && !secret
	var value, selected string
	if !secret {
		value = hit.target.TextValue()
		selected, _ = hit.target.TextSelection()
	}
	cut := value
	if selected != "" {
		cut = selected
	}
	section := ui.ContextMenuSection{
		SectionLabel: "Clipboard",
		Items: []ui.ContextMenuItem{
			{Label: "Cut", Mark: m.menuMark(ui.CutIcon), Detail: "Ctrl+X", Disabled: cut == "" || !editable, Action: func() {
				current, _ := hit.target.TextSelection()
				if current != selected || hit.target.TextValue() != value || hit.target.TextSecret() || !hit.target.TextEditable() {
					return
				}
				// The async request owns the clipboard write; the Ctrl+X
				// dispatch owns the edit, so the owning component updates its
				// model exactly as a key press would. Its copy command is
				// deliberately dropped so the clipboard is written once, and
				// an action it returns (form.changed) reaches the viewmodel;
				// popup-local action handlers are not re-entered from here.
				m.copyToClipboard(cut)
				res := hit.owner.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}))
				if hit.id == filepicker.FilterID {
					// The filter replaces the copy command with its search request.
					m.menus.command = res.Cmd
					m.markFilePickerDirty()
				}
				if res.Action != nil {
					m.handleHostAction(res.Action)
				}
			}},
			{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Disabled: value == "" || secret, Action: func() {
				if !hit.target.TextSecret() {
					m.copyToClipboard(value)
				}
			}},
		},
	}
	// Terminals can take Ctrl+V before Crude sees it. Route the menu
	// gesture through the pointed form, including write-only fields.
	if field, ok := hit.owner.(*ui.FormField); ok && hit.host != nil && field.Grid() == nil {
		section.Items = append(section.Items, ui.ContextMenuItem{
			Label: "Paste", Mark: m.menuMark(ui.PasteIcon), Detail: "Ctrl+V", Disabled: !hit.target.TextEditable(),
			Action: func() {
				form, ok := hit.host.Component(hit.id).(*ui.Form)
				id := field.FieldState().ID
				if !ok || form.Field(id) != field || field.TextEditor() != hit.target || !hit.target.TextEditable() ||
					!hit.host.Focus(hit.id) || !form.FocusField(id) {
					return
				}
				res := hit.host.Deliver(hit.id, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
				if res.Action == nil || res.Action.ID != ui.ActionTextPaste {
					return
				}
				m.menus.command = m.pasteInHost(res.Action, hit.host)
			},
		})
	}
	if selected != "" {
		section.Items[1].Label = "Copy all"
		copy := m.copySelectionItem(true, func() {
			current, _ := hit.target.TextSelection()
			if current != selected || hit.target.TextValue() != value || hit.target.TextSecret() {
				return
			}
			m.copyToClipboard(selected)
			hit.target.ClearTextSelection()
			if hit.host != nil {
				hit.host.MarkComponentPaint(hit.id)
			}
		})
		section.Items = slices.Insert(section.Items, 0, copy)
	}
	return section
}

func (m *App) copySelectionItem(available bool, action func()) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: "Copy selection", Mark: m.menuMark(ui.CopyIcon), Detail: "Ctrl+C", Disabled: !available, Action: action}
}

func (m *App) transcriptSelectionItem(reader *shellchat.Screen) ui.ContextMenuItem {
	if reader == nil || !reader.HasActiveSelection() {
		return m.copySelectionItem(false, nil)
	}
	host := m.hostFor(reader.ID())
	sl, sc, el, ec := reader.SelectionRange()
	return m.copySelectionItem(true, func() {
		a, b, c, d := reader.SelectionRange()
		if host == nil || host.Component(reader.ID()) != reader || !reader.HasActiveSelection() ||
			a != sl || b != sc || c != el || d != ec {
			return
		}
		cmd := reader.CopySelection()
		if cmd == nil {
			return
		}
		reader.ClearSelection()
		host.MarkComponentPaint(reader.ID())
		m.runDetachedAsyncCmd(cmd)
	})
}

func (m *App) withReaderSelection(st *ui.ContextMenuState, host *ui.Host, x, y int) *ui.ContextMenuState {
	text, clear := host.SelectionForCopyAt(x, y)
	if text == "" {
		return st
	}
	if st == nil {
		st = &ui.ContextMenuState{Title: "Text"}
	}
	copy := m.copySelectionItem(true, func() {
		if clear() {
			m.copyToClipboard(text)
		}
	})
	name, path := "", ""
	if host == m.rootHost {
		name, path = m.readerSource(x, y)
	} else if fw := m.windowOfHost(host); fw != nil {
		name = fw.Title
	}
	items := append([]ui.ContextMenuItem{copy}, m.askTextItems(textPick{text, name, path})...)
	st.Sections = append([]ui.ContextMenuSection{{Items: items}}, st.Sections...)
	return st
}

// windowOfHost is the window whose content host is, or nil.
func (m *App) windowOfHost(host *ui.Host) *wm.FloatingWindow {
	if m.windowManager != nil && host != nil {
		for _, fw := range m.windowManager.Windows() {
			if windowContentHost(fw) == host {
				return fw
			}
		}
	}
	return nil
}

func (m *App) windowPointerMenu(fw *wm.FloatingWindow, msg tea.MouseClickMsg) *ui.ContextMenuState {
	mouse := msg.Mouse()
	host := windowContentHost(fw)
	local := m.translateToLocalMouse(msg, fw).(tea.MouseClickMsg)
	var st *ui.ContextMenuState
	if dialog := m.git.merge; fw.ID == string(gitMergeOverlay) && m.liveGitMerge(dialog) {
		menu := dialog.resolver.MenuAt(host, local.X, local.Y, func() bool { return m.liveGitMerge(dialog) }, m.git.markMergeDirty)
		return m.withReaderSelection(menu, host, local.X, local.Y)
	}
	if fw.ID == string(navDrawerOverlay) {
		return m.drawerRowMenu(local.X, local.Y)
	}
	if menu, ok := m.pdfMenuAt(host, local.X, local.Y); ok {
		return menu
	}
	if menu, ok := m.notebookMenuAt(host, local.X, local.Y); ok {
		return m.withReaderSelection(menu, host, local.X, local.Y)
	}
	if group, ok := paneGroupFromOverlay(ui.OverlayID(fw.ID)); ok && m.Win.IsFloating(group) {
		st = m.paneWindowContextMenu(group, mouse)
	} else {
		st = m.searchRowMenuAt(fw, mouse)
	}
	if host != nil {
		if fw.ID == string(ui.OverlayFilePicker) && m.FilePicker != nil {
			st = m.FilePicker.FolderMenu(host, local.X, local.Y, func(cmd tea.Cmd) {
				m.menus.command = cmd
				m.markFilePickerDirty()
			}, m.clipboardCopyCommand)
		}
		if st == nil {
			st = m.settingsMenuAt(host, local.X, local.Y)
		}
		if hit, ok := textClipboardHitIn(host, host.HitTest(local.X, local.Y), local.X, local.Y); ok {
			if st == nil {
				st = m.textClipboardMenu(fw.Title, hit)
			} else {
				st.Sections = append(st.Sections, m.textClipboardMenuSection(hit))
			}
		}
	}
	return m.withReaderSelection(st, host, local.X, local.Y)
}

func (m *App) readerCoveredByMenu(id ui.OverlayID) bool {
	return m.overlayHost != nil && m.overlayHost.ReturnsFocusTo(ui.OverlayContextMenu, m.overlayHost.Window(id))
}

func (m *App) hasCopySelection() bool {
	if m.terminals.blurred || m.terminalOwnsKeys() {
		return false
	}
	if m.windowManager != nil {
		if fw := m.windowManager.Focused(); fw != nil {
			return windowContentHost(fw).HasCopySelection()
		}
	}
	if m.sessionDeckCapturesInput() {
		deck := m.activeSessionDeck()
		return deck != nil && deck.deckHost.HasCopySelection()
	}
	return m.activeTranscriptSelection() != nil || m.rootHost.HasCopySelection()
}
