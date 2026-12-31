package viewmodel

import (
	"testing"

	"crude/core/shellport"
	"crude/tui/agentnav"
	"crude/workspace"
	"crude/workspace/agentstate"
)

func TestAgentTabViewsNeverExposeRawIDAsDisplayTitle(t *testing.T) {
	manager := agentstate.NewManager()
	app := &App{ws: shellport.Local(&workspace.Workspace{AgentMgr: manager}), AgentView: agentnav.New(manager)}
	node := manager.AddOrchestrator("2026_orch_1", agentstate.New("2026_orch_1", nil, nil))
	node.Category = "default"

	views := app.AgentTabViews()
	if len(views) != 1 {
		t.Fatalf("expected 1 view, got %d", len(views))
	}
	if views[0].DisplayTitle != newChatTitle {
		t.Fatalf("DisplayTitle=%q want %q", views[0].DisplayTitle, newChatTitle)
	}
	if views[0].ID != "2026_orch_1" {
		t.Fatalf("ID should remain internal key, got %q", views[0].ID)
	}
}
