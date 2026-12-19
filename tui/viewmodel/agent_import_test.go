package viewmodel

import (
	"testing"

	"crude/agent/provider"
)

func TestAgentAccountsListsOnlyAgentProgramsByName(t *testing.T) {
	all := map[string]provider.Account{
		"a": {ID: "a", Connection: provider.Template{Name: "Codex CLI", APIStandard: provider.AgentProtocolID}},
		"b": {ID: "b", Label: "Work Claude", Connection: provider.Template{Name: "Claude Agent", APIStandard: provider.AgentProtocolID}},
		"c": {ID: "c", Connection: provider.Template{Name: "OpenAI", APIStandard: "openai"}},
		"d": {ID: "d", Connection: provider.Template{APIStandard: "ACP"}},
	}
	got := agentAccounts(all)
	var names []string
	for _, account := range got {
		names = append(names, agentAccountName(account))
	}
	want := []string{"Codex CLI", "d", "Work Claude"}
	if len(names) != len(want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names = %q, want %q", names, want)
		}
	}
}
