package viewmodel

import (
	"strings"
	"testing"
	"time"

	"crude/tui/screens/shellchat"
	"crude/types/conversation"
)

func TestComputeContentLayout_AgentChatReservesPlaceholders(t *testing.T) {
	app := newFullTestApp(t)
	app.width = 80
	app.height = 24
	app.AddOrchestrator(
		"agent")

	app.appendActiveMessage(conversation.ChatMessage{
		Role:    conversation.RoleAssistant,
		Content: "UNIQUE_CHAT_MARKER_xyz",
		Time:    time.Unix(1, 0),
	})

	_ = app.computeContentLayout()
	if app.chat.rect.Empty() {
		t.Fatal("expected chatRect to be set for agent chat")
	}
	if app.chat.areaHeight < 1 {
		t.Fatal("expected ChatAreaHeight > 0")
	}
	if app.chat.rect.H != app.chat.areaHeight {
		t.Fatalf("chatRect.H=%d ChatAreaHeight=%d", app.chat.rect.H, app.chat.areaHeight)
	}
}

func TestRenderShell_PaintsNonEmptyMessages(t *testing.T) {
	app := newFullTestApp(t)
	app.width = 80
	app.height = 24

	app.AddOrchestrator(
		"agent")

	app.appendActiveMessage(conversation.ChatMessage{
		Role:    conversation.RoleAssistant,
		Content: "surface paint hello",
		Time:    time.Unix(1, 0),
	})

	app.paintShellFrame()

	if !app.chatHostVisible() {
		t.Fatal("expected chat slot active for agent chat")
	}
	buf := app.mainSurf.Buffer()
	if shellchat.NonEmptyCellCount(buf) == 0 {
		t.Fatal("expected non-empty message content on the shell surface")
	}
	found := false
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H && y < buf.Height(); y++ {
		row := shellchat.PlainRow(buf, y, buf.Width())
		if strings.Contains(row, "surface paint hello") || strings.Contains(row, "hello") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected message content painted on the shell surface")
	}
}
