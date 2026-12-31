package viewmodel

import (
	"context"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/agent/sessiondb"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/tui/window"
)

// Text that a person selects in a reader has the same commands everywhere: a
// PDF page, a rendered document, a chat, a diff or a window. Ask Crude gives
// the chat exactly the selected text, and its chip quotes it. An editor asks
// about the lines of its file instead (askCrude), which an agent can edit.

// textPick is selected text and where it is from.
type textPick struct {
	text string
	name string // of the file, chat or window
	path string // of the file, or empty
}

// quoteCols is the most of a selection that a chip quotes.
const quoteCols = 28

// quoted names a chip after its source and the first words of the text.
func quoted(name, text string) string {
	words := rendering.TruncateVisual(strings.Join(strings.Fields(rendering.SanitizeForTerminal(text)), " "), quoteCols, "…")
	return strings.TrimSpace(name + " “" + words + "”")
}

// askText gives the selected text to the chat beside it, or to a new one.
func (m *App) askText(pick textPick, kind askKind) tea.Cmd {
	if strings.TrimSpace(pick.text) == "" || m.Win == nil {
		return nil
	}
	title, from := quoted(pick.name, pick.text), pick.path
	if from == "" {
		from = pick.name
	}
	create := sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Mime: "text/plain",
		Label: sessiondb.NamedReferenceLabel(title), Title: title, Content: prompt.AskSelectedText(from, pick.text)}
	return m.askChat(&askRequest{generation: m.workspaces.switchGen.Load(), group: m.Win.ActiveGroup(), path: pick.path, name: title, kind: kind,
		create: func(context.Context) (sessiondb.CreateRequest, error) { return create, nil }})
}

// askTextItems are the menu commands that ask about selected text.
func (m *App) askTextItems(pick textPick) []ui.ContextMenuItem {
	ask := func(kind askKind) func() { return func() { m.runDetachedAsyncCmd(m.askText(pick, kind)) } }
	return []ui.ContextMenuItem{{Label: "Ask Crude", Mark: m.menuMark(ui.AskIcon), Action: ask(askAttach)}, {Label: "Explain", Mark: m.menuMark(ui.LightbulbIcon), Action: ask(askExplain)}}
}

// readerSource names what a person reads at a cell of the shell: the file or
// the chat of the pane there, else the active one.
func (m *App) readerSource(x, y int) (name, path string) {
	if m.Win == nil {
		return "", ""
	}
	tab := m.Win.ActiveTab()
	if g := m.panes.paneAt(x, y); g != nil {
		tab = m.Win.GroupActiveTab(g.id)
	}
	return m.tabSource(tab)
}

func (m *App) tabSource(tab *window.Tab) (name, path string) {
	switch {
	case tab == nil:
		return "", ""
	case m.isAgentTabTitle(tab.Title):
		return m.agentName(m.ws.AgentMgr().Node(m.agentIDFromTabTitle(tab.Title))), ""
	case tab.Resource.Kind == window.ResourceDocument && !isAttachmentWindowPath(tab.Resource.ID):
		return filepath.Base(tab.Resource.ID), tab.Resource.ID
	}
	return tab.DisplayTitle, ""
}
