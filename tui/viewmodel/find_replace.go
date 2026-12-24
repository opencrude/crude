package viewmodel

import (
	"fmt"
	"image"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/notebookview"
	"crude/tui/ui"
	"crude/tui/ui/popup"
	"crude/tui/wm"
)

// openFindReplace opens the Find window over the document that has the focus,
// or changes the open window between Find and Replace.
func (m *App) openFindReplace(replaceMode bool) {
	if target, rect := m.activeFindTarget(); target != nil {
		m.openFind(target, rect, replaceMode)
	}
}

// openFind shows the Find window at the top right corner of rect, the place of
// the document that it searches.
func (m *App) openFind(target ui.FindTarget, rect ui.Rect, replaceMode bool) {
	if m.windowManager == nil || m.overlayHost == nil {
		return
	}
	if m.find.target != nil && m.find.target != target {
		m.closeFindReplace()
	}
	wasOpen := m.find.replace != nil
	inside := m.focusedPopup() != nil && m.focusedPopup().ID == string(ui.OverlayFindReplace)
	if !wasOpen {
		m.find.replace = &popup.FindReplaceState{CurrentIdx: -1}
		m.find.placed, m.find.dragged = false, image.Point{}
		m.find.replace.SetFind(target.FindQuery())
	}
	m.find.target, m.find.rect = target, rect
	fr := m.find.replace
	previousMode := fr.ReplaceMode
	replacer, canReplace := target.(ui.FindReplacer)
	fr.ReplaceMode = replaceMode && canReplace
	fr.FocusedField = 0
	if selected, ok := target.(interface{ SelectedText() string }); ok && !inside {
		if text := selected.SelectedText(); text != "" {
			query, regex := selectedSearchQuery(text, fr.Regex)
			fr.SetQuery(query)
			fr.Regex = regex
		}
	}
	if !wasOpen || !inside || previousMode == replaceMode {
		fr.FindEdit().SelectAll()
	}

	valid := func() bool { return m.find.replace == fr && m.find.target == target }
	fr.OnChange = func() {
		if valid() {
			target.SetFind(fr.Find())
			m.markFindTarget(target)
			m.refreshFindReplacePopup()
		}
	}
	step := func(forward bool) func() {
		return func() {
			if valid() {
				target.StepFind(forward)
				m.markFindTarget(target)
				m.refreshFindReplacePopup()
			}
		}
	}
	fr.OnNext, fr.OnPrev = step(true), step(false)
	fr.OnReplace, fr.OnReplaceAll = nil, nil
	if canReplace {
		fr.OnReplace = func() {
			if valid() {
				replacer.ReplaceFind(false)
				m.refreshFindReplacePopup()
			}
		}
		fr.OnReplaceAll = func() {
			if !valid() {
				return
			}
			if count := replacer.ReplaceFind(true); count > 0 {
				m.Feedback.NotifyInfo(fmt.Sprintf("Replaced %d %s.", count, plural(count, "occurrence")))
			}
			m.refreshFindReplacePopup()
		}
	}
	fr.OnClose = m.closeFindReplace

	fr.OnChange()
	if fw := m.windowManager.Window(string(ui.OverlayFindReplace)); fw != nil {
		m.windowManager.FocusWindow(fw.ID)
	}
}

// findKey runs the keys of Find in every document that has them: Ctrl+F,
// Ctrl+H, F3 and Shift+F3. A step without the window opens it with the last
// search.
func (m *App) findKey(msg tea.KeyPressMsg) bool {
	if target, _ := m.activeFindTarget(); target == nil {
		return false
	}
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil && (match.ID == "edit.find" || match.ID == "edit.replace") {
			m.openFindReplace(match.ID == "edit.replace")
			return true
		}
	}
	key := msg.String()
	if key != "f3" && key != "shift+f3" {
		return false
	}
	switch {
	case m.find.replace == nil:
		m.openFindReplace(false)
	case key == "f3":
		m.activateFind("find.next")
	default:
		m.activateFind("find.prev")
	}
	return true
}

// markFindTarget repaints the document after a change of its search.
func (m *App) markFindTarget(target ui.FindTarget) {
	if nb, ok := target.(*notebookview.Screen); ok {
		m.markNotebookChanged(nb)
	} else if c, ok := target.(ui.Component); ok && m.rootHost != nil {
		m.rootHost.MarkComponentPaint(c.ID())
	}
}

// Selected source is always literal, even while the retained search is in
// regex mode. Multiline/tab selections are represented losslessly in one field.
func selectedSearchQuery(text string, regex bool) (string, bool) {
	if strings.ContainsAny(text, "\r\n\t") {
		regex = true
	}
	if regex {
		text = regexp.QuoteMeta(text)
		text = strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`).Replace(text)
	}
	return text, regex
}

// closeFindReplaceForTab closes the find/replace popover when the active
// editor view actually moved away from its owner. The popover is bound to
// the editor tab that summoned it: its OnChange/OnNext/OnReplace closures
// capture that tab's Editor at open time, so leaving it mounted across a
// switch would keep mutating the old tab's buffer (and drop its highlights)
// while the user looks at the new one. Query and filter options live in
// each editor's own SearchState and are restored on re-open, so closing
// here loses no state.
//
// No-op unless the view genuinely changed (prev != next): steady-state
// re-derivations (tick/agent syncs, same-tab opens) must never disturb an
// open popup. Callers pass prev as the ActiveView before re-derivation and
// next as the re-derived view ("" when no editor tab is active).
func (m *App) closeFindReplaceForTab(prev, next string) {
	if _, buffer := m.find.target.(bufferTarget); !buffer {
		return
	}
	if prev != "" && prev == next {
		return
	}
	m.closeFindReplace()
}

// closeFindReplace closes the find/replace popup. The editor's
// search state is preserved (so re-opening shows the same query),
// but highlights stop rendering because Open is set to false on the
// editor's SearchState.
func (m *App) closeFindReplace() {
	if m.overlayHost == nil {
		return
	}
	m.overlayHost.Close(ui.OverlayFindReplace)
}

// findReplaceSpec is the window for the state of the search.
func (m *App) findReplaceSpec(fr *popup.FindReplaceState, state ui.FindState, w int) ui.FindReplaceFrameSpec {
	_, canReplace := m.find.target.(ui.FindReplacer)
	return ui.FindReplaceFrameSpec{
		Title:         m.find.target.FindTitle(),
		FindValue:     fr.Query(),
		ReplaceValue:  fr.Replace(),
		ReplaceMode:   fr.ReplaceMode,
		CanReplace:    canReplace,
		Plain:         state.Plain,
		FocusedField:  fr.FocusedField,
		Width:         w,
		Phone:         m.phoneChrome(),
		MaxWidth:      m.width,
		CaseSensitive: fr.CaseSensitive,
		WholeWord:     fr.WholeWord,
		Regex:         fr.Regex,
		MatchCount:    state.Count,
		CurrentIdx:    state.Current,
		StatusText:    state.Status,
		Error:         state.Error,
	}
}

// refreshFindReplacePopup builds the window from the state of the search, or
// opens it. The window takes the size of its new content and keeps its place.
func (m *App) refreshFindReplacePopup() {
	fr := m.find.replace
	if m.windowManager == nil || fr == nil || m.find.target == nil {
		return
	}
	state := m.find.target.FindState()
	m.find.shown = state
	fr.MatchCount, fr.CurrentIdx, fr.Error = state.Count, state.Current, state.Error
	w := m.findWindowWidth(fr)
	frame := ui.BuildFindReplaceFrame(m.Theme, m.findReplaceSpec(fr, state, w))
	m.syncNewFindReplaceFrame(frame, fr)
	w, h := frame.Measure(w, 24)
	if fw := m.windowManager.Window(string(ui.OverlayFindReplace)); fw != nil {
		fw.SetContent(frame)
		fw.SetSize(w, h)
		m.placeFind(fw)
		fw.MarkContentDirty()
		// A press between now and the next paint must meet the new controls.
		if host := frame.Host(); host != nil {
			host.Resize(w, h)
			host.Layout()
		}
		return
	}
	fw := wm.NewFloatingWindow(string(ui.OverlayFindReplace), "", frame, w, h,
		wm.WithDecoration(false),
		wm.WithMovable(true),
		wm.WithResizable(false),
		wm.WithClosable(true),
		wm.WithModal(false),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	m.placeFind(fw)
	target := m.find.target
	m.overlayHost.Open(ui.OverlayFindReplace, fw, ui.DefaultOverlayPolicy(), func() {
		if m.find.replace == fr {
			m.find.replace, m.find.target = nil, nil
		}
		target.CloseFind()
		m.markFindTarget(target)
	})
}

// findWindowWidth is the width of the find window: enough for its text within
// the document, or the whole width of a phone, where it is a bar below the app
// bar.
func (m *App) findWindowWidth(fr *popup.FindReplaceState) int {
	if m.phoneChrome() {
		return m.width - m.activityChromeWidth()
	}
	text := rendering.VisibleWidth(fr.Query())
	if fr.ReplaceMode {
		text = max(text, rendering.VisibleWidth(fr.Replace()))
	}
	limit := m.width
	if m.find.rect.W > 0 {
		limit = min(limit, m.find.rect.W-2)
	}
	return ui.FindWindowWidth(text, limit)
}

// phoneFindRows is the height of the find bar that a phone shows between the
// app bar and the content, or 0 without one.
func (m *App) phoneFindRows() int {
	if !m.phoneChrome() || m.windowManager == nil {
		return 0
	}
	fw := m.windowManager.Window(string(ui.OverlayFindReplace))
	if fw == nil {
		return 0
	}
	_, h := fw.Size()
	return h
}

// syncFind keeps the open window true before a frame: it closes with its
// document, shows a count that grew in the background, and changes between the
// window and the phone's bar when the screen does.
func (m *App) syncFind() {
	if m.find.replace == nil || m.windowManager == nil {
		return
	}
	fw := m.windowManager.Window(string(ui.OverlayFindReplace))
	if fw == nil {
		return
	}
	if m.findTargetGone() {
		m.closeFindReplace()
		return
	}
	phone := m.phoneChrome()
	w, _ := fw.Size()
	if phone != m.find.phone || w != m.findWindowWidth(m.find.replace) || m.find.target.FindState() != m.find.shown {
		m.refreshFindReplacePopup()
	} else if phone {
		m.placeFind(fw)
	}
}

// placeFind puts the window at the top right corner of its document, or as far
// from there as the person dragged it, and always inside the terminal.
func (m *App) placeFind(fw *wm.FloatingWindow) {
	if fw == nil || m.width <= 0 {
		return
	}
	f := &m.find
	f.phone = m.phoneChrome()
	if f.phone {
		// A phone docks Find under the app bar; the content starts below it
		// (mainPaneBounds), so no match hides behind the bar.
		fw.SetPosition(m.frameLeftCol()+m.activityChromeWidth(), m.shellTopRow())
		return
	}
	if x, y := fw.Position(); f.placed && (x != f.at.X || y != f.at.Y) {
		f.dragged = image.Pt(x, y).Sub(f.corner)
	}
	w, h := fw.Size()
	f.corner = image.Point{X: max(f.rect.X, f.rect.X+f.rect.W-w-2), Y: f.rect.Y + 1}
	f.at = image.Point{X: max(0, min(f.corner.X+f.dragged.X, m.width-w)), Y: max(0, min(f.corner.Y+f.dragged.Y, m.height-h))}
	f.placed = true
	fw.SetPosition(f.at.X, f.at.Y)
}

// followFind moves the open window with its document, after the layout of a
// frame gave the document another place or size.
func (m *App) followFind() {
	if m.find.replace == nil || m.find.phone || m.windowManager == nil || m.windowManager.Window(string(ui.OverlayFindReplace)) == nil {
		return
	}
	rect := m.find.rect
	if chat, ok := m.find.target.(transcriptTarget); ok && chat.title == "" {
		rect = m.chat.rect
	} else if target, at := m.activeFindTarget(); target == m.find.target {
		rect = at
	}
	if rect != m.find.rect && !rect.Empty() {
		m.find.rect = rect
		m.refreshFindReplacePopup()
	}
}

// syncNewFindReplaceFrame binds a freshly built frame's TextFields to the
// popup state's TextEdits, so the painted fields ARE the find/replace text
// (value, cursor, selection, undo) rather than a mirrored copy.
func (m *App) syncNewFindReplaceFrame(frame *ui.ComponentWidget, fr *popup.FindReplaceState) {
	if find := ui.FindReplaceFrameFindField(frame); find != nil {
		find.BindEdit(fr.FindEdit())
	}
	if fr.ReplaceMode {
		if replace := ui.FindReplaceFrameReplaceField(frame); replace != nil {
			replace.BindEdit(fr.ReplaceEdit())
		}
	}
}

// findReplaceField returns the live frame's TextField bound to the focused
// field's TextEdit, or nil when the popup is not mounted.
func (m *App) findReplaceField(fr *popup.FindReplaceState, edit *ui.TextEdit) (*wm.FloatingWindow, *ui.TextField) {
	if m.windowManager == nil || fr == nil || edit == nil {
		return nil, nil
	}
	fw := m.windowManager.Window(string(ui.OverlayFindReplace))
	if fw == nil {
		return nil, nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok || cw == nil {
		return nil, nil
	}
	for _, field := range []*ui.TextField{ui.FindReplaceFrameFindField(cw), ui.FindReplaceFrameReplaceField(cw)} {
		if field != nil && field.Edit() == edit {
			return fw, field
		}
	}
	return nil, nil
}

// findReplaceText applies a key or paste to one find/replace field through
// the shared TextField contract (editing, selection, undo/redo, Ctrl+C/X/V,
// bracketed paste) and re-derives matches when the text changed. Ctrl+V's
// clipboard text re-enters here for the initiating field even if focus has
// moved to the other field, and is dropped once that popup closed.
func (m *App) findReplaceText(fr *popup.FindReplaceState, edit *ui.TextEdit, msg tea.Msg) tea.Cmd {
	fw, field := m.findReplaceField(fr, edit)
	if field == nil || m.find.replace != fr {
		return nil
	}
	deliver := func(content string) tea.Cmd {
		return m.findReplaceText(fr, edit, tea.PasteMsg{Content: content})
	}
	changed, cmd := m.routeOverlayText(fw, field, msg, deliver)
	if changed && fr.OnChange != nil {
		fr.OnChange()
	}
	return cmd
}

// setFindMode shows or hides Replace in the open window.
func (m *App) setFindMode(replace bool) {
	if m.find.target != nil {
		m.openFind(m.find.target, m.find.rect, replace)
	}
}

// pasteFindReplace routes a bracketed paste to the focused find/replace field.
func (m *App) pasteFindReplace(msg tea.PasteMsg) tea.Cmd {
	if m.find.replace == nil {
		return nil
	}
	return m.findReplaceText(m.find.replace, m.find.replace.ActiveEdit(), msg)
}

// handleFindReplaceKey routes keypresses when the find/replace popup is
// focused. Popup-level keys (Esc, Tab, Enter, F3, the previous-match and
// replace-all chords, Alt+C/W/R, Ctrl+F/H) are handled here; everything else
// edits the focused field through the shared TextField contract.
func (m *App) handleFindReplaceKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.find.replace == nil {
		return nil
	}
	fr := m.find.replace

	// Modified Enter chords first: the plain-Enter case below would swallow
	// Shift+Enter and Ctrl+Alt+Enter otherwise.
	if ui.IsReplaceAllChord(msg) {
		if fr.ReplaceMode {
			m.activateFind("find.replace.all")
		}
		return nil
	}
	if ui.IsPreviousMatchChord(msg) {
		m.activateFind("find.prev")
		return nil
	}
	switch msg.String() {
	case "f3":
		m.activateFind("find.next")
		return nil
	case "alt+c":
		m.activateFind("find.toggle-case")
		return nil
	case "alt+w":
		m.activateFind("find.toggle-word")
		return nil
	case "alt+r":
		m.activateFind("find.toggle-regex")
		return nil
	case "ctrl+f":
		// Mode transform while the popup owns focus: Ctrl+F morphs an open
		// Replace form back to Find and Ctrl+H morphs Find into Replace, rebuilt
		// in place in the same window (no close/reopen flicker).
		m.setFindMode(false)
		return nil
	case "ctrl+h":
		m.setFindMode(true)
		return nil
	}

	switch msg.Code {
	case tea.KeyEsc:
		// In a buffer the field drops its selection first. Elsewhere Find has
		// one level.
		if _, buffer := m.find.target.(bufferTarget); buffer && fr.ActiveEdit().HasSelection() {
			return m.findReplaceText(fr, fr.ActiveEdit(), msg)
		}
		m.closeFindReplace()
		return nil
	case tea.KeyTab:
		if !fr.ReplaceMode {
			fr.FocusedField = 0
			return nil
		}
		if msg.Mod.Contains(tea.ModShift) {
			fr.FocusedField = 0
		} else {
			fr.FocusedField = 1 - fr.FocusedField
		}
		m.refreshFindReplacePopup()
		return nil
	case tea.KeyEnter:
		if fr.FocusedField == 1 && fr.ReplaceMode {
			m.activateFind("find.replace.one")
			return nil
		}
		m.activateFind("find.next")
		return nil
	}
	return m.findReplaceText(fr, fr.ActiveEdit(), msg)
}
