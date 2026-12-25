package provider

import (
	"strings"
	"testing"
)

func TestAgentAddressIDHoldsNoArgumentOrEnvValue(t *testing.T) {
	a := AgentAddress{Command: "/opt/bin/Claude-Agent", Args: []string{"--token=secret-a"}, Env: map[string]string{"B": "secret-b", "A": "secret-c"}}
	id := a.ID()
	for _, secret := range []string{"secret-a", "secret-b", "secret-c", "/opt/bin"} {
		if strings.Contains(id, secret) {
			t.Fatalf("ID %q holds %q", id, secret)
		}
	}
	if !strings.HasPrefix(id, "acp:command:claude-agent:") {
		t.Fatalf("ID %q", id)
	}
	b := AgentAddress{Command: a.Command, Args: a.Args, Env: map[string]string{"A": "other", "B": "other"}}
	if b.ID() != id {
		t.Fatal("a changed env value changed the ID")
	}
	c := AgentAddress{Command: a.Command, Args: []string{"--token=other"}, Env: a.Env}
	if c.ID() == id {
		t.Fatal("other arguments gave the same ID")
	}
	if (AgentAddress{Registry: "claude-acp"}).ID() != "acp:claude-acp" {
		t.Fatal("registry ID")
	}
}
