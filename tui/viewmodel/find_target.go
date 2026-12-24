package viewmodel

import (
	"crude/tui/editor"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
)

// Ctrl+F has one window (ui.BuildFindReplaceFrame). A document that it can
// search is a ui.FindTarget: a PDF, a Git review, a comparison and a notebook
// are their own; the two adapters here stand for a text buffer and for rows of
// rendered text.

// bufferTarget searches a text buffer, and replaces in it.
type bufferTarget struct{ ed *editor.Editor }

func (t bufferTarget) FindTitle() string { return t.ed.BaseTitle() }

func (t bufferTarget) FindQuery() ui.FindQuery {
	s := t.ed.Search()
	return ui.FindQuery{Text: s.Query, Replace: s.Replace, CaseSensitive: s.Options.CaseSensitive, WholeWord: s.Options.WholeWord, Regex: s.Options.Regex}
}

func (t bufferTarget) SetFind(q ui.FindQuery) {
	t.ed.ConfigureSearch(q.Text, q.Replace, editor.SearchOptions{CaseSensitive: q.CaseSensitive, WholeWord: q.WholeWord, Regex: q.Regex})
}

func (t bufferTarget) StepFind(forward bool) {
	if forward {
		t.ed.NextMatch()
	} else {
		t.ed.PrevMatch()
	}
}

func (t bufferTarget) FindState() ui.FindState {
	s := t.ed.Search()
	return ui.FindState{Count: s.MatchCount(), Current: s.CurrentIdx, Error: s.Error, Status: s.Status}
}

// SelectedText starts a search with what the person selected.
func (t bufferTarget) SelectedText() string {
	if !t.ed.HasSelection() {
		return ""
	}
	return t.ed.SelectedText()
}

func (t bufferTarget) CloseFind() { t.ed.SetSearchOpen(false) }

func (t bufferTarget) ReplaceFind(all bool) int {
	if all {
		return t.ed.ReplaceAll()
	}
	if t.ed.ReplaceCurrent() < 0 {
		return 0
	}
	return 1
}

// transcriptTarget searches rows of rendered text: a conversation, or with a
// title the preview of a document.
type transcriptTarget struct {
	app    *App
	screen *shellchat.Screen
	title  string
}

func (t transcriptTarget) FindTitle() string {
	if t.title != "" {
		return t.title
	}
	if node := t.app.ws.AgentMgr().Node(t.screen.AgentID()); node != nil {
		if label := t.app.agentLabel(node); label != "" {
			return label
		}
	}
	return "Chat"
}

// FindQuery is empty: a chat goes on while it is closed, so each search of it
// starts anew.
func (t transcriptTarget) FindQuery() ui.FindQuery { return ui.FindQuery{} }

func (t transcriptTarget) SetFind(q ui.FindQuery) {
	if !t.screen.FindOpen() {
		t.screen.OpenFind()
		// A long chat counts over several frames.
		t.screen.SetFindChanged(t.app.refreshFindReplacePopup)
	}
	t.screen.SetFindQuery(q.Text, shellchat.FindOptions{CaseSensitive: q.CaseSensitive, WholeWord: q.WholeWord, Regex: q.Regex})
}

func (t transcriptTarget) StepFind(forward bool) {
	if forward {
		t.screen.StepFind(1)
	} else {
		t.screen.StepFind(-1)
	}
}

func (t transcriptTarget) FindState() ui.FindState {
	count, current := t.screen.FindCounts()
	state := ui.FindState{Count: count, Current: current, Status: t.screen.FindStatusText(), Error: t.screen.FindError()}
	if p := t.app.subPaneProjections.Existing(t.screen.AgentID()); t.title == "" && p != nil && p.history.loading {
		state.Status = "Reading earlier messages."
	}
	return state
}

func (t transcriptTarget) CloseFind() {
	// Detach first: closing the search must not look like new results and
	// mount the window that it is being closed with.
	t.screen.SetFindChanged(nil)
	t.app.endChatFoldSearch(t.screen)
	t.screen.CloseFind()
}

// activeFindTarget is the document that has the focus and its place on the
// screen, or nil when it has no text to search.
func (m *App) activeFindTarget() (ui.FindTarget, ui.Rect) {
	at := func(id ui.ComponentID) ui.Rect {
		if r, ok := m.screenRectOf(id); ok {
			return r
		}
		return m.mainPaneBounds()
	}
	if v := m.activePDFView(); v != nil {
		return v, at(v.ID())
	}
	if v := m.activeGitReview(); v != nil {
		return v.screen, at(v.screen.ID())
	}
	if v := m.activeLocalDiff(); v != nil {
		return v.screen, at(v.screen.ID())
	}
	if v := m.activeNotebook(); v != nil {
		return v, at(v.ID())
	}
	if v := m.activeLargeView(); v != nil {
		return v, at(v.ID())
	}
	if m.markdownPreviewOwnsKeys() {
		md := m.activeMarkdown()
		return transcriptTarget{m, md.Preview(), m.EditorState.Editor.BaseTitle()}, m.mainScreenRect(md.PreviewRect())
	}
	if ed := m.EditorState.Editor; ed != nil && ed.IsOpen() {
		return bufferTarget{ed}, at(m.editor.screen.ID())
	}
	return nil, ui.Rect{}
}

// findTargetGone reports that the open Find window has lost its document: the
// person went to another tab or another view of the same file. A buffer and a
// chat close it where their view changes (closeFindReplaceForTab).
func (m *App) findTargetGone() bool {
	switch target := m.find.target.(type) {
	case nil, bufferTarget:
		return false
	case transcriptTarget:
		if target.title == "" {
			return false
		}
	}
	active, _ := m.activeFindTarget()
	return active != m.find.target
}

// transcript is the chat or preview that the open Find window searches.
func (f *findFeature) transcript() *shellchat.Screen {
	if t, ok := f.target.(transcriptTarget); ok {
		return t.screen
	}
	return nil
}

// inChat reports a search of a conversation.
func (f *findFeature) inChat() bool {
	t, ok := f.target.(transcriptTarget)
	return ok && t.title == ""
}
