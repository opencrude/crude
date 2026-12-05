package agentstate

import (
	"testing"
)

func TestAgentManagerPreservesMultipleOrchestrators(t *testing.T) {
	mgr := NewManager()
	first := mgr.AddOrchestrator("first", &State{})
	mgr.AddSubAgent("first-child", first.ID, "child", "model", "category", &State{})
	second := mgr.AddOrchestrator("second", &State{})

	if got := mgr.Count(); got != 3 {
		t.Fatalf("Count() = %d, want 3", got)
	}
	if mgr.Node(first.ID) == nil || mgr.Node("first-child") == nil || mgr.Node(second.ID) == nil {
		t.Fatal("adding a second orchestrator orphaned an existing agent tree")
	}
	if got := len(mgr.Orchestrators()); got != 2 {
		t.Fatalf("len(Orchestrators()) = %d, want 2", got)
	}
	if got := mgr.OrchestratorFor("first-child"); got != first {
		t.Fatalf("OrchestratorFor(first-child) = %v, want first", got)
	}
}

func TestAgentManagerRemoveTreePreservesOtherOrchestrators(t *testing.T) {
	mgr := NewManager()
	mgr.AddOrchestrator("first", &State{})
	mgr.AddSubAgent("first-child", "first", "child", "model", "category", &State{})
	mgr.AddOrchestrator("second", &State{})

	mgr.Remove("first")

	if mgr.Node("first") != nil || mgr.Node("first-child") != nil {
		t.Fatal("removing an orchestrator did not remove its complete tree")
	}
	if mgr.Node("second") == nil || mgr.Count() != 1 {
		t.Fatal("removing one orchestrator removed or hid another orchestrator")
	}
}
