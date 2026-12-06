package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/tui/ui/popup"
	"crude/tui/wm"
)

// Ctrl+F has one window design: the frame the editor's find uses, with the
// same filter pills, counter and Up/Down buttons. A chat is another search
// domain, not another kind of find bar.

// findDomain names the surface the open find window searches.
type findDomain uint8

const (
	findInEditor findDomain = iota
	findInChat
)

// chatFindChord reports whether msg opens find in the active chat.
func (m *App) chatFindChord(msg tea.KeyPressMsg) bool {
	if m.actionRegistry == nil || m.chat.screen == nil || m.rootHost == nil || m.chat.rect.Empty() || m.AgentView.ActiveNode() == nil {
		return false
	}
	match := m.actionRegistry.MatchContext("chat", msg)
	return match != nil && match.ID == "chat.find"
}

// openChatFind shows the find window over the active chat's transcript, at the
// same top-right anchor the editor's window uses over its buffer.
func (m *App) openChatFind() {
	m.openTranscriptFind(m.chat.screen, m.chat.rect, "")
	m.runDetachedAsyncCmd(m.readEarlierChat(m.chat.screen, true))
	m.syncChatFindCounter()
}

// openTranscriptFind searches any row screen: a conversation, or a rendered
// document (title names it; an empty title names the chat's agent). rect is
// the screen's area, which anchors the window.
func (m *App) openTranscriptFind(screen *shellchat.Screen, rect ui.Rect, title string) {
	if screen == nil || m.rootHost == nil || rect.Empty() || m.windowManager == nil {
		return
	}
	if m.find.chat != nil && m.find.chat != screen {
		m.closeChatFind()
	}
	m.find.chatRect, m.find.chatTitle = rect, title
	inside := m.find.domain == findInChat && m.find.chat == screen &&
		m.focusedPopup() != nil && m.focusedPopup().ID == string(ui.OverlayFindReplace)
	fr := m.find.replace
	if !inside {
		if fr == nil || m.find.domain != findInChat {
			fr = &popup.FindReplaceState{CurrentIdx: -1}
			m.find.replace = fr
		}
		m.find.domain, m.find.chat = findInChat, screen
		screen.OpenFind()
		screen.SetFindChanged(func() { m.syncChatFindCounter() })
	}
	fr.ReplaceMode, fr.FocusedField = false, 0
	fr.OnChange = func() {
		if m.find.replace != fr || m.find.chat != screen {
			return
		}
		m.applyChatFindQuery(fr)
	}
	fr.OnNext = func() {
		if m.find.replace != fr || m.find.chat != screen {
			return
		}
		screen.StepFind(1)
		m.syncChatFindCounter()
	}
	fr.OnPrev = func() {
		if m.find.replace != fr || m.find.chat != screen {
			return
		}
		screen.StepFind(-1)
		m.syncChatFindCounter()
	}
	fr.OnReplace, fr.OnReplaceAll = nil, nil
	fr.OnClose = func() { m.closeFindReplace() }
	if !inside {
		fr.FindEdit().SelectAll()
	}
	m.applyChatFindQuery(fr)
	if fw := m.windowManager.Window(string(ui.OverlayFindReplace)); fw != nil {
		m.windowManager.FocusWindow(fw.ID)
	}
}

// applyChatFindQuery pushes the window's query and filters into the chat and
// lets the window show the resulting count.
func (m *App) applyChatFindQuery(fr *popup.FindReplaceState) {
	if m.find.chat == nil || m.find.replace != fr {
		return
	}
	m.find.chat.SetFindQuery(fr.Query(), shellchat.FindOptions{
		CaseSensitive: fr.CaseSensitive,
		WholeWord:     fr.WholeWord,
		Regex:         fr.Regex,
	})
	m.refreshChatFindPopup()
}

// syncChatFindCounter keeps the window's counter current when the count or the
// selected match changes without the query changing.
func (m *App) syncChatFindCounter() {
	if m.find.replace == nil || m.find.domain != findInChat || m.find.chat == nil {
		return
	}
	m.refreshChatFindPopup()
}

// chatFindSpec is the window's state: the searched surface's name as the title,
// the chat's live count and filters, and its own counter text while a pass is
// still running.
func (m *App) chatFindSpec(fr *popup.FindReplaceState, w int) ui.FindReplaceFrameSpec {
	count, current := m.find.chat.FindCounts()
	status := m.find.chat.FindStatusText()
	if p := m.subPaneProjections.Existing(m.find.chat.AgentID()); p != nil && p.history.loading {
		status = "Reading earlier messages."
	}
	title := "Chat"
	if m.find.chatTitle != "" {
		title = m.find.chatTitle
	} else if node := m.ws.AgentMgr().Node(m.find.chat.AgentID()); node != nil {
		if label := m.agentLabel(node); label != "" {
			title = label
		}
	}
	return ui.FindReplaceFrameSpec{
		Title:         title,
		FindValue:     fr.Query(),
		Width:         w,
		FocusedField:  0,
		CaseSensitive: fr.CaseSensitive,
		WholeWord:     fr.WholeWord,
		Regex:         fr.Regex,
		MatchCount:    count,
		CurrentIdx:    current,
		Error:         m.find.chat.FindError(),
		StatusText:    status,
	}
}

// refreshChatFindPopup rebuilds (or creates) the find window for the chat. The
// frame is rebuilt from live state on every change, exactly as the editor's
// window is, so the pills, counter and title can never drift.
func (m *App) refreshChatFindPopup() {
	fr := m.find.replace
	if fr == nil || m.find.chat == nil || m.windowManager == nil || !m.find.chat.FindOpen() {
		return
	}
	w := popup.FindReplacePopupWidth(fr)
	frame := ui.BuildFindReplaceFrame(m.Theme, m.chatFindSpec(fr, w))
	m.syncNewFindReplaceFrame(frame, fr)
	if mw, mh := frame.Measure(w, 24); mh > 0 {
		w = max(w, mw)
	}
	if fw := m.windowManager.Window(string(ui.OverlayFindReplace)); fw != nil {
		h := popup.FindReplacePopupHeight(fr)
		fw.SetContent(frame)
		fw.SetSize(w, h)
		m.clampFindReplaceOnScreen(fw)
		fw.MarkContentDirty()
		if host := frame.Host(); host != nil {
			host.Resize(w, h)
			host.Layout()
		}
		return
	}
	h := popup.FindReplacePopupHeight(fr)
	fw := wm.NewFloatingWindow(string(ui.OverlayFindReplace), "", frame, w, h,
		wm.WithDecoration(false),
		wm.WithMovable(true),
		wm.WithResizable(false),
		wm.WithClosable(true),
		wm.WithModal(false),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	// Top-right of the transcript, one row below its first line: the editor's
	// window sits in the same place over the buffer it searches.
	x := m.find.chatRect.X + m.find.chatRect.W - w - 2
	y := m.find.chatRect.Y + 1
	fw.SetPosition(x, y)
	m.clampFindReplaceOnScreen(fw)
	screen := m.find.chat
	m.overlayHost.Open(ui.OverlayFindReplace, fw, ui.DefaultOverlayPolicy(), func() {
		// Detach first: closing the search must not look like new results to
		// the owner and mount the window it is being closed with.
		screen.SetFindChanged(nil)
		screen.CloseFind()
		if m.find.chat == screen {
			m.find.chat = nil
			m.find.chatRect, m.find.chatTitle = ui.Rect{}, ""
		}
		if m.find.replace == fr {
			m.find.replace = nil
		}
		if m.find.domain == findInChat {
			m.find.domain = findInEditor
		}
	})
}

// reconcileTranscriptFind retires the find window when its Markdown preview
// no longer owns the active document view.
func (m *App) reconcileTranscriptFind() {
	if m.find.chat == nil || m.find.chatTitle == "" {
		return
	}
	md := m.activeMarkdown()
	if md == nil || !md.PreviewOwnsKeys() || m.find.chat != md.Preview() {
		m.closeChatFind()
	}
}

// closeChatFind drops the chat search. Closing the window runs the same cleanup
// through its dispose callback, so both paths end in one place.
func (m *App) closeChatFind() {
	if m.find.domain != findInChat {
		return
	}
	m.closeFindReplace()
}

// chatFindPending reports whether a visible chat still counts matches, so the
// shell keeps frames coming until the count is final.
func (f *findFeature) chatFindPending() bool {
	return f.chat != nil && f.chat.FindPending()
}
