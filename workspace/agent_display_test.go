package workspace

import (
	"testing"

	"crude/workspace/agentstate"
)

func TestAgentDisplayLabelFallbackOrder(t *testing.T) {
	if got := AgentDisplayLabel(nil); got != "" {
		t.Fatalf("nil node: got %q", got)
	}
	if got := AgentDisplayLabel(&agentstate.Node{}); got != "" {
		t.Fatalf("empty node should omit label, got %q", got)
	}
	if got := AgentDisplayLabel(&agentstate.Node{ID: "sess_orch_1"}); got != "" {
		t.Fatalf("must never return raw id, got %q", got)
	}
	if got := AgentDisplayLabel(&agentstate.Node{Category: "default"}); got != "Main Agent" {
		t.Fatalf("category fallback: got %q", got)
	}
	if got := AgentDisplayLabel(&agentstate.Node{Label: "Research", Category: "default"}); got != "Research" {
		t.Fatalf("label wins over category: got %q", got)
	}
	if got := AgentDisplayLabel(&agentstate.Node{Category: "researcher"}); got != "Researcher" {
		t.Fatalf("researcher: got %q", got)
	}
}
