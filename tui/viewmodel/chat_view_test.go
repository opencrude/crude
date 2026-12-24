package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
)

// workChatApp shows a chat with finished work: a note, two reads and an edit
// between the prompt and the answer of each of its turns.
func workChatApp(t *testing.T) (*App, *shellchat.Screen) {
	t.Helper()
	app, screen := findChatApp(t)
	at := time.Unix(200, 0)
	add := func(msg conversation.ChatMessage) {
		at = at.Add(time.Second)
		msg.Time = at
		app.appendActiveMessage(msg)
	}
	for i := range 6 {
		tool := func(name, args, content string) {
			add(conversation.ChatMessage{InternalID: fmt.Sprint(name, args, i), Role: conversation.RoleTool, ToolName: name, ToolArgs: args, Content: content,
				ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone})
		}
		add(conversation.ChatMessage{Role: conversation.RoleUser, Content: fmt.Sprintf("Prompt %d", i)})
		add(conversation.ChatMessage{Role: conversation.RoleAssistant, Content: fmt.Sprintf("I look for cause %d first.", i)})
		tool("read_file", fmt.Sprintf("cache%d.go", i), "package cache")
		tool("read_file", fmt.Sprintf("store%d.go", i), "package store")
		tool("edit_file", fmt.Sprintf("server%d.go", i), "```diff\n--- a/server.go\n+++ b/server.go\n@@ -1 +1 @@\n-old\n+new\n```")
		add(conversation.ChatMessage{Role: conversation.RoleAssistant, Content: fmt.Sprintf("Answer %d.", i)})
	}
	app.paintShellFrame()
	return app, screen
}

// The compact view folds finished work, and find still reaches it: the match
// opens, and its line closes again with the search.
func TestCompactChatFindReachesFoldedWork(t *testing.T) {
	app, screen := workChatApp(t)
	app.chat.view = setting.ChatViewCompact
	app.paintShellFrame()
	app.paintShellFrame()
	text := shellText(app)
	if !strings.Contains(text, "Answer 5.") || !strings.Contains(text, "Worked for") || strings.Contains(text, "I look for cause 5") {
		t.Fatalf("the compact view does not fold the finished turn:\n%s", text)
	}

	pressKey(app, 'f', "", tea.ModCtrl)
	typeText(app, "cause 1")
	settleChatFind(t, app)
	if got := ui.FindReplaceFrameStatus(chatFindFrameOrFail(t, app)); got != "1 of 1" {
		t.Fatalf("the counter says %q for a folded match", got)
	}
	if text := shellText(app); !strings.Contains(text, "I look for cause 1") || strings.Contains(text, "I look for cause 2") {
		t.Fatalf("find did not show the folded match alone:\n%s", text)
	}

	// The person stopped here: it stays when the search closes.
	pressKey(app, tea.KeyEsc, "", 0)
	app.paintShellFrame()
	if text := shellText(app); screen.FindOpen() || !strings.Contains(text, "I look for cause 1") {
		t.Fatalf("closing find took the match away:\n%s", text)
	}

	// The next search closes it, and leaves nothing open without a match.
	pressKey(app, 'f', "", tea.ModCtrl)
	typeText(app, "store4")
	settleChatFind(t, app)
	if text := shellText(app); !strings.Contains(text, "store4.go") || strings.Contains(text, "cause 1") || strings.Contains(text, "cache4") {
		t.Fatalf("find did not open the one matching call:\n%s", text)
	}
}

// A choice that equals what Automatic shows on this screen is saved as
// Automatic, so a phone and a desktop keep their own views.
func TestChatViewChoiceKeepsAutomaticWherePossible(t *testing.T) {
	app, _ := workChatApp(t)
	saved := func() string { return app.ws.LoadAppSettings().UI.ChatView }
	choose := func(id string) {
		t.Helper()
		if !app.paletteCommandAvailable(id) {
			t.Fatalf("%s is not offered", id)
		}
		runAppCommand(t, app, app.executePaletteCommand(id))
		app.paintShellFrame()
	}
	if app.chatBrief() || app.paletteCommandAvailable("chat.full") {
		t.Fatal("a desktop starts in the compact view")
	}
	choose("chat.compact")
	if !app.chatBrief() || saved() != setting.ChatViewCompact || !app.activeMessageList().Brief() {
		t.Fatalf("the compact view is not on: saved %q", saved())
	}
	choose("chat.full")
	if app.chatBrief() || saved() != "" || app.activeMessageList().Brief() {
		t.Fatalf("the desktop's own view is saved as %q, want Automatic", saved())
	}
}
