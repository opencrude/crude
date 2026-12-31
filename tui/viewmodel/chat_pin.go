package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/usertext"
)

type chatPinnedMsg struct {
	owner      shellport.Workspace
	generation uint64
	pinned     bool
	err        error
}

// canPinChat reports a chat that the workspace keeps. Nothing saves an
// incognito chat, so it has no place to stay.
func (m *App) canPinChat(session string) bool {
	if _, ok := m.ws.(shellport.SessionPinner); !ok {
		return false
	}
	_, saved := m.savedSession(session)
	live := m.ws.SessionsByID()[session]
	return saved && (live == nil || !live.Incognito)
}

func (m *App) chatPinned(session string) bool {
	meta, ok := m.savedSession(session)
	return ok && meta.Pinned
}

// pinChatItems hold the menu row that keeps a chat at the top of the list, or
// nothing for a chat that cannot stay there.
func (m *App) pinChatItems(session string) []ui.ContextMenuItem {
	if !m.canPinChat(session) {
		return nil
	}
	label, icon, pin := "Pin chat", ui.PinIcon, true
	if m.chatPinned(session) {
		label, icon, pin = "Unpin chat", ui.PinnedIcon, false
	}
	return []ui.ContextMenuItem{{Label: label, Mark: m.menuMark(icon), Action: func() { m.runDetachedAsyncCmd(m.pinChats(pin, session)) }}}
}

// splitPinned divides chats into those to pin and those to unpin.
func (m *App) splitPinned(sessions []string) (pin, unpin []string) {
	for _, session := range sessions {
		switch {
		case !m.canPinChat(session):
		case m.chatPinned(session):
			unpin = append(unpin, session)
		default:
			pin = append(pin, session)
		}
	}
	return pin, unpin
}

// pinChats asks the workspace to keep chats at the top of the list, or to let
// them go. The registry that comes back moves the rows.
func (m *App) pinChats(pinned bool, sessions ...string) tea.Cmd {
	service, ok := m.ws.(shellport.SessionPinner)
	if !ok {
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		msg := chatPinnedMsg{owner: owner, generation: generation, pinned: pinned}
		for _, session := range sessions {
			if msg.err = service.PinSession(ctx, session, pinned); msg.err != nil {
				break
			}
		}
		return msg
	})
}

func (m *App) applyChatPinned(msg chatPinnedMsg) {
	if m.ws != msg.owner || m.workspaces.switchGen.Load() != msg.generation || msg.err == nil {
		return
	}
	what := "Could not pin the chat."
	if !msg.pinned {
		what = "Could not unpin the chat."
	}
	m.Feedback.NotifyErrorDetail(usertext.ReasonOr(msg.err, what), usertext.Detail(msg.err))
}
