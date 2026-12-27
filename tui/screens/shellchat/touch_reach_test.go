package shellchat

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/statuscenter"
)

// The last reply has only the activity row below it. A finger that lands there
// still reaches Copy, and a mouse does not.
func TestFingerReachesTheLastMessageFromBelow(t *testing.T) {
	const width, height = 44, 20
	th := theme.DefaultDark()
	renderer := chatprojection.NewRenderer(th)
	renderer.SetBrief(true)
	renderer.SetSize(width, height)
	renderer.SetChatAreaBounds(0, height)
	renderer.SetMessageActions("agent", true, "", false, true)
	renderer.AppendMessage(conversation.ChatMessage{InternalID: "reply", Role: conversation.RoleAssistant, Content: "Sirius, Vega"})
	rows, _, content := renderer.ExportMessageRows(width)
	screen := New(th)
	screen.SetMessages(rows, PaintParams{SourceID: 1, Compose: ComposeParams{InnerW: width - 2*th.Spacing.PadLR, PadLR: th.Spacing.PadLR, Theme: th}})
	screen.SetActivity(statuscenter.AgentActivityView{}, 0)
	screen.PaintTestBuffer(width, content+ActivityRows(content+1))
	screen.SyncScrollMetrics(content, content)
	press := func(x, y int) string {
		ctx := ui.EventContext{LocalX: x, LocalY: y}
		screen.Handle(ctx, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
		result := screen.Handle(ctx, ui.MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
		if result.Action == nil {
			return ""
		}
		return result.Action.ID
	}
	last, at := -1, -1
	for y := range content {
		for x := range width {
			if press(x, y) == chatprojection.CopyMessageActionID {
				last, at = y, x
			}
		}
	}
	if last != content-1 {
		t.Fatalf("Copy is in row %d of %d", last, content)
	}
	if got := press(at, last+1); got != "" {
		t.Errorf("a mouse below the message runs %q", got)
	}
	screen.touch = true
	if got := press(at, last+1); got != chatprojection.CopyMessageActionID {
		t.Errorf("a finger just below Copy runs %q", got)
	}
	for _, miss := range [][2]int{{0, last + 1}, {at, last + 2}} {
		if got := press(miss[0], miss[1]); got != "" {
			t.Errorf("a finger at %v runs %q", miss, got)
		}
	}
}
