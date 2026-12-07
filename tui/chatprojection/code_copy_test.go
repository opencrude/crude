package chatprojection

import (
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

func TestCodeBlockSelectionKeepsFollowingProse(t *testing.T) {
	th := theme.DefaultDark()
	ctx := renderContext{th: th, tokens: ui.NewTokenSet(th), contentWidth: 76, innerW: 80, width: 80, mdRenderer: rendering.MakeMdRenderer(80, th)}
	msg := conversation.ChatMessage{InternalID: "a1", Role: conversation.RoleAssistant, Content: "```go\nx := 1\n```\nAfter the block."}
	ml := renderAssistantMessage(msg, ctx, true)
	paint := strings.Join(ml.lines, "\n")
	if !strings.Contains(paint, "After the block.") || strings.Contains(paint, "Copy code") {
		t.Fatalf("unexpected rendered block:\n%s", paint)
	}
}

func TestStreamingCopySourceSurvivesRewriteCompletionAndReflow(t *testing.T) {
	th := theme.DefaultDark()
	r := NewRenderer(th)
	r.SetSize(80, 40)
	r.SetChatAreaBounds(0, 40)
	source := "```text\nfirst\n```\n"
	message := conversation.ChatMessage{InternalID: "stream", Role: conversation.RoleAssistant, Content: source}
	r.AppendMessage(message)
	r.SetStreaming(true)
	check := func(want string) {
		t.Helper()
		rows, _, _ := r.ExportMessageRows(r.width)
		global := 0
		for _, row := range rows {
			for _, line := range row.Native {
				if strings.Contains(line.PlainText(), strings.TrimSpace(want)) {
					if got := CopySelection(rows, global, 0, global, 1<<20); got != strings.TrimSuffix(want, "\n") {
						t.Fatalf("stream copy=%q want=%q", got, want)
					}
					return
				}
				global++
			}
		}
		t.Fatal("code row not painted")
	}
	check("first\n")
	// Same-length replacement must not qualify a completed-prefix cache.
	message.Content = strings.Replace(source, "first", "other", 1)
	r.SyncMessages([]conversation.ChatMessage{message}, 2, 0)
	check("other\n")
	r.SetSize(40, 40)
	check("other\n")
	r.SetStreaming(false)
	check("other\n")
}

func TestStreamingTailSelectionKeepsSourceTab(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(80, 40)
	r.SetChatAreaBounds(0, 40)
	r.AppendMessage(conversation.ChatMessage{InternalID: "tail", Role: conversation.RoleAssistant, Content: "```text\n\talpha"})
	r.SetStreaming(true)
	rows, _, _ := r.ExportMessageRows(80)
	global := 0
	for _, row := range rows {
		for _, line := range row.Lines {
			if strings.Contains(line, "alpha") {
				if got := CopySelection(rows, global, 0, global, 1<<20); got != "\talpha" {
					t.Fatalf("live source copy=%q", got)
				}
				return
			}
			global++
		}
	}
	t.Fatal("streaming tail not painted")
}
