package agentnav

import (
	"testing"

	"crude/workspace/agentstate"
)

func TestAgentViewReplacementDoesNotInheritSelectionOrVisibility(t *testing.T) {
	manager := agentstate.NewManager()
	manager.AddOrchestrator("root", &agentstate.State{})
	view := New(manager)
	view.SetActive("root")
	manager.AddOrchestrator("root", &agentstate.State{})
	if view.ActiveID() != "" {
		t.Fatal("replacement inherited prior exact-node selection")
	}
	view.SetHidden("root", true)
	manager.AddOrchestrator("root", &agentstate.State{})
	if view.IsHidden("root") || view.VisibleCount() != 1 {
		t.Fatal("replacement inherited prior exact-node visibility")
	}
	view.SetActive("root")
	manager.Remove("root")
	if view.ActiveNode() != nil || view.ActiveID() != "" || view.VisibleCount() != 0 {
		t.Fatal("removed inventory retained a selected or visible node")
	}
}
