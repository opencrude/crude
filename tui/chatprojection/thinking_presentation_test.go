package chatprojection

import (
	"testing"
	"time"

	"crude/tui/theme"
	"crude/types/conversation"
)

func TestThinkingPresentationRestoresWithoutSourceChange(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(80, 12)
	r.SetChatAreaBounds(0, 12)
	message := conversation.ChatMessage{InternalID: "thought", Role: conversation.RoleThinking, Content: "retained evidence", Time: time.Now(), ThinkingActive: true}
	r.SyncMessages([]conversation.ChatMessage{message}, 1, 0)
	r.SetThinkingPanes(map[string]string{"thought": "local-pane"})
	if r.Messages()[0].SubPaneID != "local-pane" || message.SubPaneID != "" {
		t.Fatal("override did not remain renderer-local")
	}
	r.SetThinkingPanes(nil)
	if got := r.Messages()[0]; got.Role != conversation.RoleThinking || got.Content != message.Content || got.SubPaneID != "" || r.SourceVersion() != 1 {
		t.Fatalf("same-version removal did not restore source row: %+v", got)
	}
	if rows := r.ExportMessageRowsSnapshot(80).Rows; len(rows) != 0 {
		t.Fatalf("live thinking painted outside its pane: %+v", rows)
	}
}

func TestThinkingPresentationStreamingKeepsLatestSourceForRestore(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	message := conversation.ChatMessage{InternalID: "thought", Role: conversation.RoleThinking, Content: "first", ThinkingActive: true}
	r.SyncMessages([]conversation.ChatMessage{message}, 1, 0)
	r.PresentThinkingPane("thought", "pane")
	message.Content += " and continuation"
	r.SyncMessages([]conversation.ChatMessage{message}, 2, 0)
	if r.Messages()[0].SubPaneID != "pane" {
		t.Fatal("stream sync lost local override")
	}
	r.RemoveThinkingPane("pane")
	if r.Messages()[0].Content != message.Content || r.SourceVersion() != 2 {
		t.Fatal("removal restored an obsolete stream prefix")
	}
}
