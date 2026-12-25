package viewmodel

import (
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace/agentstate"
)

// An agent that an app drives over MCP is an ordinary agent with one more
// mark, like Incognito.
func TestDrivenAgentShowsTheMCPMark(t *testing.T) {
	app := newTestApp(t)
	ws := wsOf(app)
	ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{
		"web":  {ID: "web", Label: "Web apps", ProviderID: provider.DrivenTemplateID, Connection: provider.DefaultTemplates()[provider.DrivenTemplateID]},
		"home": {ID: "home", Label: "Home", ProviderID: "openrouter", Connection: provider.DefaultTemplates()["openrouter"]},
	}})
	driven := ws.AgentMgr.AddOrchestrator("driven", &agentstate.State{TurnIdentity: conversation.TurnIdentity{AccountID: "web", ModelID: "gemini"}})
	native := ws.AgentMgr.AddOrchestrator("native", &agentstate.State{TurnIdentity: conversation.TurnIdentity{AccountID: "home", ModelID: "home-model"}})
	if !app.drivenAgent(driven.ID) || app.drivenAgent(native.ID) || app.drivenAgent("missing") {
		t.Fatalf("driven marks: driven=%v native=%v", app.drivenAgent(driven.ID), app.drivenAgent(native.ID))
	}
	label := app.agentLabel(driven)
	if !strings.Contains(label, ui.DrivenIcon.Text) && !strings.Contains(label, ui.DrivenIcon.Nerd) {
		t.Fatalf("driven label = %q", label)
	}
	if label := app.agentLabel(native); strings.Contains(label, ui.DrivenIcon.Text) || strings.Contains(label, ui.DrivenIcon.Nerd) {
		t.Fatalf("native label has the MCP mark: %q", label)
	}
}
