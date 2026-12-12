package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/workspace/agentstate"
)

func thinkingMessageCount(state *agentstate.State) int {
	n := 0
	for _, message := range state.Messages.Messages() {
		if message.Role == conversation.RoleThinking {
			n++
		}
	}
	return n
}

// A human Stop while a long raw reasoning stream is promoted to a pane must
// stop the turn, and reasoning deltas still queued behind the stop must neither
// create a new thinking message/pane per delta nor reactivate the turn.
func TestStopWithPromotedRawThinkingKeepsOneThoughtAndNoNewPanes(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 100, 40
	app.AddOrchestrator("agent")
	agent := app.ws.AgentMgr().Node("agent").State
	app.paintShellFrame()
	app.handleAgentEvent(AgentEventMsg{Type: "turn_started", AgentID: "agent", Data: conversation.TurnIdentity{Generation: 1, ModelID: "example-model"}})
	for range 40 {
		app.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: "agent", Data: reasoning.Delta{Text: strings.Repeat("reasoning word ", 12), Kind: reasoning.Raw}})
	}
	paneID := app.thinkingPaneID(agent)
	if paneID == "" {
		t.Fatal("fixture did not promote the raw thinking pane")
	}
	if got := thinkingMessageCount(agent); got != 1 {
		t.Fatalf("thinking messages before stop = %d", got)
	}
	sequence := app.thinking.paneSequence

	_, _ = app.dispatchChatKey(tea.KeyPressMsg{Code: tea.KeyEsc}, new([]tea.Cmd))
	confirmStop(t, app, agent)
	if !agent.Cancelling || agent.IsActive() {
		t.Fatalf("Esc did not begin cancellation: cancelling=%v active=%v", agent.Cancelling, agent.IsActive())
	}
	if app.thinkingPaneID(agent) != "" {
		t.Fatal("stop left the thinking pane promoted")
	}
	stopped := thinkingMessageCount(agent)
	for i := range 50 {
		app.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: "agent", Data: reasoning.Delta{Text: "late", Kind: reasoning.Raw}})
		app.paintShellFrame()
		if id := app.thinkingPaneID(agent); id != "" {
			t.Fatalf("late delta %d promoted pane %q after stop", i, id)
		}
	}
	if got := thinkingMessageCount(agent); got != stopped {
		t.Fatalf("late deltas created thinking messages: %d -> %d", stopped, got)
	}
	if app.thinking.paneSequence != sequence {
		t.Fatalf("late deltas allocated %d new pane ids", app.thinking.paneSequence-sequence)
	}
	if agent.IsActive() || len(app.thinking.presentations) != 0 {
		t.Fatalf("late deltas reactivated the stopped turn: active=%v panes=%d", agent.IsActive(), len(app.thinking.presentations))
	}
}
