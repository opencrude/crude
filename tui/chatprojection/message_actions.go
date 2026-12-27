package chatprojection

import (
	"strings"

	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/conversation"
)

// The actions beside the time of a message. The payload names the agent and
// the message.
const (
	CopyMessageActionID = "chat.copy-message"
	// ReadAloudActionID reads a reply and those after it, or stops.
	ReadAloudActionID = "chat.read-aloud"
)

type messageActions struct {
	owner    string // the agent whose messages offer actions, or empty
	readable bool   // an account can speak
	reading  string // the reply that is read now, or was read last
	waiting  bool   // the reading waits for the next reply
	touch    bool   // a finger presses the actions
}

// SetMessageActions offers Copy on each message of owner, and Read aloud on
// each reply when readable. reading is the reply that is read now; when waiting
// it was read, and the next reply will be. For a finger the actions are wide and
// stand at the end of the row, at the same place in every message.
func (r *Renderer) SetMessageActions(owner string, readable bool, reading string, waiting, touch bool) {
	next := messageActions{owner: owner, readable: readable, reading: reading, waiting: waiting && reading != "", touch: touch}
	if r.actions == next {
		return
	}
	if r.actions.owner != owner || r.actions.readable != readable || r.actions.touch != touch {
		r.InvalidateAllMessages()
	} else {
		r.InvalidateItem(r.actions.reading)
		r.InvalidateItem(reading)
	}
	r.actions = next
	r.sync.BumpVersion()
}

// replyReadable reports whether Read aloud can read a message.
func replyReadable(msg *conversation.ChatMessage) bool {
	return msg.Role == conversation.RoleAssistant && !msg.Incomplete && strings.TrimSpace(msg.Content) != ""
}

// fingerCells is the least width of an action for a finger. With the free row
// around a message it makes a target of about nine millimeters.
const fingerCells = 6

// messageActions are quiet, so they do not compete with the text. The icon of
// the reply that is read stands out: it stops the voice.
func (c renderContext) messageActions(msg conversation.ChatMessage) []RowSpan {
	a := c.actions
	if a.owner == "" || msg.InternalID == "" || strings.TrimSpace(msg.Content) == "" || c.streaming && c.isLastMsg {
		return nil
	}
	nerd := c.tokens.NerdFont()
	span := func(id string, icon ui.ActionIcon, role ui.SemanticColor) RowSpan {
		label := "  " + icon.ForFont(nerd) + " "
		if a.touch {
			room := max(2, fingerCells-rendering.VisibleWidth(icon.ForFont(nerd)))
			label = strings.Repeat(" ", room-room/2) + icon.ForFont(nerd) + strings.Repeat(" ", room/2)
		}
		return RowSpan{Text: label, Role: role, Action: &ui.Action{ID: id, Payload: a.owner + "\x00" + msg.InternalID}}
	}
	actions := []RowSpan{span(CopyMessageActionID, ui.ActionIcon{Nerd: "\uf0c5", Text: "Copy"}, ui.ColorMuted)}
	switch {
	case !a.readable:
	case !replyReadable(&msg) && c.brief && !a.touch:
	case !replyReadable(&msg):
		// The place stays empty, so the times and Copy make one column.
		blank := span(ReadAloudActionID, ui.ActionIcon{Nerd: "\uf028", Text: "Read"}, ui.ColorMuted)
		actions = append(actions, RowSpan{Text: strings.Repeat(" ", rendering.VisibleWidth(blank.Text)), Role: ui.ColorMuted})
	default:
		if a.reading == msg.InternalID && a.waiting {
			actions = append(actions, span(ReadAloudActionID, ui.ActionIcon{Nerd: "\uf017", Text: "Wait"}, ui.ColorMuted))
		} else if a.reading == msg.InternalID {
			actions = append(actions, span(ReadAloudActionID, ui.ActionIcon{Nerd: "\uf04d", Text: "Stop"}, ui.ColorAccent2))
		} else {
			actions = append(actions, span(ReadAloudActionID, ui.ActionIcon{Nerd: "\uf028", Text: "Read"}, ui.ColorMuted))
		}
	}
	return actions
}
