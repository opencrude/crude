package session

import (
	"slices"
	"testing"

	"crude/types/setting"
)

// The workspace Errand installs tools, runs their version commands, researches
// installation on the web and writes LSP settings. A shipped role default that
// narrows its tools makes every setup task fail, and once the application
// config is saved that stale narrowing is stored and outlives the code change.
// The check therefore goes through the stored settings form and the root
// session tool resolver, not only the role's agent-side default.
func TestErrandRootSessionKeepsTheMainAgentToolSet(t *testing.T) {
	stored := ConfigToSettings(&Config{Agents: DefaultAgentsConfig()}).Agents
	names := func(selected string, settings setting.Agents) []string {
		cfg := &Config{Agents: DefaultAgentsConfig(), SelectedAgent: selected}
		ApplyWorkspaceAgentDefaults(cfg, settings)
		var out []string
		for _, def := range configuredOrchestratorTools(cfg, true, nil, "test-model") {
			out = append(out, def.Function.Name)
		}
		return out
	}
	for label, settings := range map[string]setting.Agents{
		"fresh": {},
		"saved": stored,
		"reset": {Enabled: true, Categories: setting.DefaultAgentRoleCategories()},
	} {
		t.Run(label, func(t *testing.T) {
			main, errandTools := names("", settings), names(CategoryErrand, settings)
			// Web tools join later, per provider, for every root alike.
			for _, need := range []string{"execute_command", "async_execute_command", "update_plan", "question", "delete_file"} {
				if !slices.Contains(errandTools, need) {
					t.Errorf("Errand root session lacks %s", need)
				}
			}
			if !slices.Equal(main, errandTools) {
				t.Fatalf("Errand root tools differ from the Main Agent:\nmain:  %v\nerrand: %v", main, errandTools)
			}
		})
	}
}
