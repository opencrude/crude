package viewmodel

import (
	"strings"
	"testing"
	"time"

	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/workspace"
	"crude/workspace/subpane"
)

func TestThinkingTwoReadersShareOnlyCanonicalState(t *testing.T) {
	narrow, wide := newFullTestApp(t), newFullTestApp(t)
	state := workspace.NewAgentState("shared", nil, nil)
	for _, app := range []*App{narrow, wide} {
		app.ws.AgentMgr().AddOrchestrator(state.ID, state)
		app.ws.PaneMgr().Ensure(state.ID, subpane.PaneAgent, "Shared").Messages = state.Messages
		app.subPaneProjections.Get(state.ID, subpane.PaneAgent)
	}
	state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "prior history", Time: time.Now()})
	state.ApplyEvent(workspace.AgentEvent{AgentID: state.ID, Type: "thinking", Data: reasoning.Delta{Text: "First update", Kind: reasoning.Summary}})
	thought, _ := state.Messages.ActiveThinking()
	version := state.Messages.Version()
	for _, app := range []*App{narrow, wide} {
		app.syncAgentMessages(state.ID, false)
	}
	narrow.subPaneProjections.Existing(state.ID).renderer.ToggleLastDisclosure()
	narrow.presentAgentThoughts(state.ID)
	paneID := narrow.thinkingPaneID(state)
	if paneID == "" || narrow.Get(paneID).Messages != state.Messages || wide.thinkingPaneID(state) != "" || wide.Get(paneID) != nil {
		t.Fatal("opening a thought in one reader changed the other reader")
	}
	if state.Messages.Version() != version || state.Messages.Messages()[1].Content != thought.Content || state.Messages.Messages()[1].SubPaneID != "" {
		t.Fatal("disclosure mutated canonical evidence")
	}
	state.ApplyEvent(workspace.AgentEvent{AgentID: state.ID, Type: "thinking", Data: reasoning.Delta{Text: " LATEST-EVIDENCE", Kind: reasoning.Summary}})
	for _, app := range []*App{narrow, wide} {
		app.syncAgentMessages(state.ID, false)
	}
	if !subPanePlainContains(narrow.subPaneContentForRegistry(narrow.subPaneProjections.ForOwner(state.ID))(paneID, 80, 5, 0, true), "LATEST-EVIDENCE") {
		t.Fatal("stream continuation did not reach the open pane")
	}
	narrow.subPaneProjections.Existing(state.ID).renderer.ToggleLastDisclosure()
	narrow.presentAgentThoughts(state.ID)
	if narrow.thinkingPaneID(state) != "" || narrow.Get(paneID) != nil {
		t.Fatal("closing a thought retained a live pane")
	}
	if got := narrow.subPaneProjections.Existing(state.ID).renderer.Messages()[1]; got.Role != conversation.RoleThinking || !strings.Contains(got.Content, "LATEST-EVIDENCE") {
		t.Fatal("close did not restore the latest canonical thought")
	}
}

func TestThinkingGeometryUsesExactOwnerAndRetainsHiddenWidth(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("background")
	app.AddOrchestrator("selected")
	panes := app.ensureMainPanes()
	background, selected := &mainPaneView{}, &mainPaneView{}
	panes.agentViews["background"], panes.agentViews["selected"] = background, selected
	panes.groups = map[window.GroupID]*mainPaneGroup{1: {view: background, chat: ui.Rect{W: 40}}, 2: {view: selected, chat: ui.Rect{W: 180}}}
	_, expected := ui.ContentInset(40, app.Theme.Spacing.PadLR)
	if app.thinkingPreviewWidth("background") != expected {
		t.Fatal("background owner borrowed selected split width")
	}
	background.reflowInnerW = expected
	panes.groups[1].view = nil
	if app.thinkingPreviewWidth("background") != expected {
		t.Fatal("hidden owner lost last-known width")
	}
	child := workspace.NewAgentState("nested", nil, nil)
	app.ws.AgentMgr().AddSubAgent("nested", "background", "Child", "", "researcher", child)
	if app.thinkingPreviewWidth("nested") != expected {
		t.Fatal("nested owner did not use parent embedding geometry")
	}
}

func TestThinkingCompletedSyntheticPanePreservesSummary(t *testing.T) {
	app := newFullTestApp(t)
	pane := app.ws.PaneMgr().Ensure("synthetic", subpane.PaneThinking, "Thinking")
	pane.TokenCount = 5200
	pane.Collapse()
	lines := app.subPaneProjections.Render(pane.ID, pane, 80, 5, 0, false)
	if len(lines) != 1 || !subPanePlainContains(lines, "Thought") || !subPanePlainContains(lines, "5.2K") {
		t.Fatal("completed synthetic thinking lost existing summary output")
	}
}
