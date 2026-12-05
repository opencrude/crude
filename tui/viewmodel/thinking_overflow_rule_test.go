package viewmodel

import (
	"strings"
	"testing"

	"crude/types/conversation"
	"crude/types/reasoning"
)

// TestThinkingOverflowPromotionIsSharedByMainAndSubAgents pins the single
// presentation rule: a block that outgrows the preview opens a pane, and an
// identical block opens the same way for the main agent and for a sub-agent.
// There is no per-role classifier.
func TestThinkingOverflowPromotionIsSharedByMainAndSubAgents(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 100, 40
	app.AddOrchestrator("main")
	app.handleAgentEvent(AgentEventMsg{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{
		"agent_id": "child", "agent_name": "Researcher", "category": "researcher", "parent_id": "main", "model": "child-model",
	}})
	app.handleAgentEvent(AgentEventMsg{AgentID: "main", Type: "turn_started", Data: conversation.TurnIdentity{
		Generation: 1, ProviderID: "gateway", AccountID: "main-account", ModelID: "main-model"}})
	app.handleAgentEvent(AgentEventMsg{AgentID: "child", Type: "turn_started", Data: conversation.TurnIdentity{
		Generation: 1, ProviderID: "gateway", AccountID: "child-account", ModelID: "child-model"}})
	trace := strings.Repeat("a line of reasoning about the task\n", 20)

	app.handleAgentEvent(AgentEventMsg{AgentID: "main", Type: "thinking", Data: reasoning.Delta{Text: trace, Kind: reasoning.Summary}})
	app.handleAgentEvent(AgentEventMsg{AgentID: "child", Type: "thinking", Data: reasoning.Delta{Text: trace, Kind: reasoning.Summary}})

	main := app.ws.AgentMgr().Node("main").State
	child := app.ws.AgentMgr().Node("child").State
	if app.thinkingPaneID(main) == "" || app.thinkingPaneID(child) == "" {
		t.Fatalf("overflow did not promote both owners: main=%q child=%q", app.thinkingPaneID(main), app.thinkingPaneID(child))
	}
	for _, tc := range []struct{ id, paneID string }{{"main", app.thinkingPaneID(main)}, {"child", app.thinkingPaneID(child)}} {
		pane := app.Get(tc.paneID)
		if pane == nil {
			t.Fatalf("%s pane missing", tc.id)
		}
		thought, active := pane.Messages.ActiveThinking()
		if !active || !strings.Contains(thought.Content, "a line of reasoning") {
			t.Fatalf("%s pane lost the promoted body", tc.id)
		}
	}

	// Later short thoughts do not inherit another thought's presentation.
	app.handleAgentEvent(AgentEventMsg{AgentID: "main", Type: "done", Data: map[string]any{"reason": "completed"}})
	app.handleAgentEvent(AgentEventMsg{AgentID: "main", Type: "turn_started", Data: conversation.TurnIdentity{Generation: 2, ModelID: "main-model"}})
	app.handleAgentEvent(AgentEventMsg{AgentID: "main", Type: "thinking", Data: reasoning.Delta{Text: "Short next thought", Kind: reasoning.Summary}})
	if app.thinkingPaneID(main) != "" {
		t.Fatal("short new thought inherited an earlier pane")
	}
}
