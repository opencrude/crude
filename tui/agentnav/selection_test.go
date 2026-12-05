package agentnav

import (
	"testing"

	"crude/workspace"
)

func TestAgentViewReplacementDoesNotInheritSelectionOrVisibility(t *testing.T) {
	manager := workspace.NewAgentManager()
	manager.AddOrchestrator("root", &workspace.AgentState{})
	view := New(manager)
	view.SetActive("root")
	manager.AddOrchestrator("root", &workspace.AgentState{})
	if view.ActiveID() != "" {
		t.Fatal("replacement inherited prior exact-node selection")
	}
	view.SetHidden("root", true)
	manager.AddOrchestrator("root", &workspace.AgentState{})
	if view.IsHidden("root") || view.VisibleCount() != 1 {
		t.Fatal("replacement inherited prior exact-node visibility")
	}
	view.SetActive("root")
	manager.Remove("root")
	if view.ActiveNode() != nil || view.ActiveID() != "" || view.VisibleCount() != 0 {
		t.Fatal("removed inventory retained a selected or visible node")
	}
}
