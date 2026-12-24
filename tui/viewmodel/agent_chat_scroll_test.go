package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/turnloop"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace/transcript"
)

func setupAgentChatScrollTest(t *testing.T) *App {
	t.Helper()
	app := newFullTestApp(t)
	app.width = 80
	app.height = 24
	return app
}

func TestChatTurnSettlementKeepsTheReadersPlace(t *testing.T) {
	for _, terminal := range []string{"error", "done"} {
		t.Run(terminal, func(t *testing.T) {
			app := newFullTestApp(t)
			app.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
			app.AddOrchestrator("root")
			fillAgentChat(app, "root", 30, "Report")
			emit := func(name string, data any) {
				app.Update(turnloop.AgentEvent{AgentID: "root", Type: name, Data: data})
				app.presentImmediateFrame()
				app.View()
			}
			emit("turn_started", conversation.TurnIdentity{Generation: 5, ModelID: "simulator"})
			emit("stream_token", "Latest answer")
			r := app.chat.rect
			scroll := app.chat.screen.ScrollModel()
			if !strings.Contains(chatAreaText(app), "Latest answer") {
				t.Fatal("the live answer must be visible before scrolling")
			}
			for range 12 {
				app.Update(tea.MouseWheelMsg{X: r.X + r.W/2, Y: r.Y + 2, Button: tea.MouseWheelUp})
				app.presentImmediateFrame()
				app.View()
			}
			at := scroll.Offset()
			reading := func() string {
				var rows strings.Builder
				for y := r.Y; y < r.Y+r.H-3; y++ {
					rows.WriteString(rowTextFrom(app, y, r.X))
				}
				return rows.String()
			}
			before := reading()
			if scroll.AutoScroll() || !strings.Contains(before, "Report-") || strings.Contains(before, "Latest answer") {
				t.Fatalf("the wheel did not reach history: %+v", scroll)
			}
			if terminal == "done" {
				emit("done", map[string]any{"content": "Latest answer", "reason": "completed"})
			} else {
				emit("error", "The request failed.")
			}
			emit("turn_started", conversation.TurnIdentity{Generation: 6, ModelID: "simulator"})
			emit("stream_token", "Follow-up reply")
			if scroll.AutoScroll() || scroll.Offset() != at || reading() != before {
				t.Fatalf("the visible history changed at offset %d: %+v", at, scroll)
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
			app.presentImmediateFrame()
			app.View()
			if !scroll.AutoScroll() || !strings.Contains(chatAreaText(app), "Follow-up reply") {
				t.Fatal("End did not restore following the live answer")
			}
		})
	}
}

func addOrchestrator(app *App, id string) {
	app.AddOrchestrator(
		id)

}

func fillAgentChat(app *App, agentID string, count int, prefix string) {
	node := app.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil || node.State.Messages == nil {
		panic("agent missing for fillAgentChat")
	}
	for i := range count {
		node.State.Messages.AppendMessage(conversation.Message{
			Role:    conversation.RoleAssistant,
			Content: fmt.Sprintf("%s-%d\n%s", prefix, i, strings.Repeat("body line\n", 8)),
			Time:    time.Now(),
		})
	}
	app.syncAgentMessages(agentID, false)
}

func switchToAgentTab(app *App, agentID string) {
	title := app.agentTabTitle(agentID)
	if app.Win.TabByTitle(title) == nil {
		app.Win.OpenTab(title, "", true)
	}
	if tab := app.Win.TabByTitle(title); tab != nil {
		app.Win.SwitchTo(app.Win.IndexOf(tab.ID))
	}
	app.handleTabSwitch()
}

func renderAgentChat(app *App) {
	if app.chat.areaHeight == 0 {
		app.chat.areaHeight = app.height - 8
	}
	app.chat.rect = ui.Rect{X: 0, Y: 2, W: app.width, H: app.chat.areaHeight}
	app.configureChatScreen()
}

func TestAgentChatScrollSwitchSaveRestore(t *testing.T) {
	app := setupAgentChatScrollTest(t)
	addOrchestrator(app, "agent-a")
	addOrchestrator(app, "agent-b")
	fillAgentChat(app, "agent-a", 12, "A")
	fillAgentChat(app, "agent-b", 12, "B")

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll := app.chat.screen.ScrollModel()
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(4)
	wantAOff := scroll.Offset()
	wantAAuto := scroll.AutoScroll()

	switchToAgentTab(app, "agent-b")
	renderAgentChat(app)
	scroll = app.chat.screen.ScrollModel()
	if !scroll.AutoScroll() {
		t.Fatal("new agent B should default to armed auto-scroll")
	}
	if scroll.Offset() != scroll.MaxOffset() {
		t.Fatalf("new agent B should land at bottom: offset=%d max=%d", scroll.Offset(), scroll.MaxOffset())
	}

	scroll.SetAutoScroll(false)
	scroll.ScrollTo(2)
	wantBOff := scroll.Offset()

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll = app.chat.screen.ScrollModel()
	if scroll.AutoScroll() != wantAAuto {
		t.Fatalf("restored A auto=%v want %v", scroll.AutoScroll(), wantAAuto)
	}
	if scroll.Offset() != wantAOff {
		t.Fatalf("restored A offset=%d want %d", scroll.Offset(), wantAOff)
	}

	switchToAgentTab(app, "agent-b")
	renderAgentChat(app)
	scroll = app.chat.screen.ScrollModel()
	if scroll.Offset() != wantBOff {
		t.Fatalf("restored B offset=%d want %d", scroll.Offset(), wantBOff)
	}
}

func TestAgentChatScrollStreamingDoesNotAlterSavedSnapshot(t *testing.T) {
	app := setupAgentChatScrollTest(t)
	addOrchestrator(app, "agent-a")
	addOrchestrator(app, "agent-b")
	fillAgentChat(app, "agent-a", 10, "A")
	fillAgentChat(app, "agent-b", 6, "B")

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll := app.chat.screen.ScrollModel()
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(3)

	switchToAgentTab(app, "agent-b")
	renderAgentChat(app)

	nodeB := app.ws.AgentMgr().Node("agent-b")
	nodeB.State.Streaming = true
	projB := app.subPaneProjections.Existing("agent-b")
	projB.renderer.SetStreaming(true)
	for i := range 5 {
		nodeB.State.Messages.AppendMessage(conversation.Message{
			Role:    conversation.RoleAssistant,
			Content: fmt.Sprintf("stream chunk %d\n", i),
			Time:    time.Now(),
		})
		app.syncAgentMessages("agent-b", true)
		renderAgentChat(app)
	}

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll = app.chat.screen.ScrollModel()
	if scroll.AutoScroll() || scroll.Offset() != 3 {
		t.Fatalf("streaming B changed A scroll: auto=%v offset=%d", scroll.AutoScroll(), scroll.Offset())
	}

}

func TestAgentChatScrollCloseClearsSnapshot(t *testing.T) {
	app := setupAgentChatScrollTest(t)
	addOrchestrator(app, "agent-a")
	fillAgentChat(app, "agent-a", 8, "A")
	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	app.chat.screen.ScrollModel().SetAutoScroll(false)
	app.chat.screen.ScrollModel().ScrollTo(2)

	addOrchestrator(app, "agent-b")
	switchToAgentTab(app, "agent-b")
	renderAgentChat(app)

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	if scroll := app.chat.screen.ScrollModel(); scroll.AutoScroll() || scroll.Offset() != 2 {
		t.Fatal("agent A lost retained scroll before close")
	}
	app.cleanupAgent("agent-a")
	app.AddOrchestrator("agent-a")
	renderAgentChat(app)
	if scroll := app.chat.screen.ScrollModel(); !scroll.AutoScroll() || scroll.Offset() != 0 {
		t.Fatal("replacement agent inherited closed agent's scroll")
	}
	app.cleanupAgent("agent-a")
	if app.subPaneProjections.Has("agent-a") {
		t.Fatal("subPane projection should be removed when agent closes")
	}
}

func TestAgentChatScrollZeroMessageNewAgentDefaults(t *testing.T) {
	app := setupAgentChatScrollTest(t)
	addOrchestrator(app, "agent-a")
	fillAgentChat(app, "agent-a", 8, "A")
	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	app.chat.screen.ScrollModel().SetAutoScroll(false)
	app.chat.screen.ScrollModel().ScrollTo(2)

	addOrchestrator(app, "agent-empty")
	switchToAgentTab(app, "agent-empty")
	renderAgentChat(app)

	scroll := app.chat.screen.ScrollModel()
	if !scroll.AutoScroll() {
		t.Fatal("zero-message new agent should default to armed auto-scroll")
	}
	if scroll.Offset() != scroll.MaxOffset() {
		t.Fatalf("zero-message new agent should land at bottom: offset=%d max=%d", scroll.Offset(), scroll.MaxOffset())
	}
}

func TestAgentChatScrollContentShrinkClampsRestore(t *testing.T) {
	app := setupAgentChatScrollTest(t)
	addOrchestrator(app, "agent-a")
	fillAgentChat(app, "agent-a", 20, "A")

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll := app.chat.screen.ScrollModel()
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(50)
	addOrchestrator(app, "agent-b")
	switchToAgentTab(app, "agent-b")
	renderAgentChat(app)

	node := app.ws.AgentMgr().Node("agent-a")
	node.State.Messages = transcript.New()
	node.State.Messages.AppendMessage(conversation.Message{
		Role:    conversation.RoleAssistant,
		Content: "tiny",
		Time:    time.Now(),
	})
	app.syncAgentMessages("agent-a", false)

	switchToAgentTab(app, "agent-a")
	renderAgentChat(app)
	scroll = app.chat.screen.ScrollModel()

	if scroll.Offset() > scroll.MaxOffset() {
		t.Fatalf("restored offset %d exceeds max %d after shrink", scroll.Offset(), scroll.MaxOffset())
	}
}
