package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"crude/agent/voice"
	"time"

	"crude/tui/chatprojection"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/types/setting"
)

// chat_view.go chooses between the compact and the full view of a chat. Both
// are the same conversation (chatprojection/brief.go); this file only decides
// which one shows, and lets find reach what is folded.

// applyReadingSettings applies the saved choices about how text reads: its
// direction and the chat view.
func (m *App) applyReadingSettings(settings setting.App) {
	// Resolve against the live account projection once per settings change,
	// never on each frame. Playback itself uses the core's current route.
	_, err := voice.Choose(voice.Speech, settings.Voice.Speech, settings.Accounts, "", time.Now())
	m.chat.speechAvailable = err == nil
	_, err = voice.ChooseConversation(settings.Voice, settings.Accounts, "", time.Now())
	m.chat.talkAvailable = err == nil
	m.applyTextDirectionSettings(settings)
	m.applySidebarWidth(settings.UI.SidebarWidth)
	m.chat.view = settings.UI.ChatViewOrDefault()
}

// chatBrief reports whether chats show the compact view. The automatic choice
// is compact on a phone and full elsewhere.
func (m *App) chatBrief() bool {
	switch m.chat.view {
	case setting.ChatViewCompact:
		return true
	case setting.ChatViewFull:
		return false
	}
	return m.phoneChrome()
}

// setChatBrief saves the chat view. When the wanted view is what Automatic
// shows on this screen, it saves Automatic: a choice made on a phone then
// does not change the desktop.
func (m *App) setChatBrief(brief bool) tea.Cmd {
	view, label := setting.ChatViewFull, "Full chat view is on."
	if brief {
		view, label = setting.ChatViewCompact, "Compact chat view is on."
	}
	if brief == m.phoneChrome() {
		view = "" // Automatic
	}
	before := m.ws.AppDefaults()
	after := setting.CloneApp(before)
	after.UI.ChatView = view
	return m.saveSettingsShortcut(setting.ScopeApplication, setting.Edits(before, after), label, nil, 0)
}

// chatReadingSection are the menu rows for reading a chat: find in it and
// fold its work. icons is for a menu whose other rows have icons too: a menu
// where only some have one indents the rest.
func (m *App) chatReadingSection(icons bool) ui.ContextMenuSection {
	brief := m.chatBrief()
	find := ui.ContextMenuItem{Label: "Find in chat", Mark: ui.ActionIcon{Nerd: "\uf002"}.ForFont(icons), Disabled: m.chat.screen == nil, Action: m.openChatFind}
	if !m.phoneChrome() && m.actionRegistry != nil {
		find.Detail = ui.FormatShortcut(m.actionRegistry.HintFor("chat.find"))
	}
	return ui.ContextMenuSection{Items: []ui.ContextMenuItem{
		find,
		{Label: "Compact view", Mark: ui.ActionIcon{Nerd: "\ueaf5"}.ForFont(icons), Checked: brief, Action: func() {
			m.runDetachedAsyncCmd(m.setChatBrief(!brief))
		}},
	}}
}

// searchChatFolds gives the open search of a chat to its renderer, which opens
// the folded messages that match.
func (m *App) searchChatFolds(screen *shellchat.Screen, renderer *chatprojection.Renderer) {
	if key := screen.FindKey(); key != renderer.FoldSearchKey() {
		renderer.SearchFolds(key, screen.FindMatcher(), "")
	}
	screen.SetFindFolded(renderer.SearchingFolds())
}

// endChatFoldSearch closes what the search opened, except the message where
// the person stopped.
func (m *App) endChatFoldSearch(screen *shellchat.Screen) {
	if projection := m.subPaneProjections.Existing(screen.AgentID()); projection != nil && projection.renderer != nil {
		projection.renderer.SearchFolds("", nil, screen.FindTarget())
	}
}
