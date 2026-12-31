package viewmodel

import (
	"testing"

	"crude/core/shellport"
	"crude/tui/agentnav"
	"crude/workspace"
	"crude/workspace/agentstate"
)

func TestAgentTabViewsExposeDomainStateWithoutTUIObjects(t *testing.T) {
	manager := agentstate.NewManager()
	app := &App{ws: shellport.Local(&workspace.Workspace{AgentMgr: manager}), AgentView: agentnav.New(manager)}
	root := manager.AddOrchestrator("root", agentstate.New("root", nil, nil))
	root.Category = "default"
	manager.AddSubAgent("child", "root", "Research", "model", "researcher", agentstate.New("child", nil, nil))
	app.AgentView.SetHidden("child", false) // opened by the user
	app.AgentView.SetActive("child")

	views := app.AgentTabViews()
	if len(views) != 2 {
		t.Fatalf("expected two tab views, got %d", len(views))
	}
	if views[0].Kind != "orchestrator" || views[1].Kind != "sub-agent" {
		t.Fatalf("unexpected tab kinds: %#v", views)
	}
	if views[0].DisplayTitle != newChatTitle {
		t.Fatalf("orchestrator display title=%q want %q", views[0].DisplayTitle, newChatTitle)
	}
	if !views[1].Active || views[1].DisplayTitle != "Research" {
		t.Fatalf("active child view lost domain tab data: %#v", views[1])
	}
}
