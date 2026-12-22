package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/shellport"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/toolresult"
)

func TestWebSearchAccountPickerFollowsSettingsPublication(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	ws := wsOf(app)
	settings := ws.AppDefaults()
	settings.Capabilities = captypes.WithDefaults(settings.Capabilities)
	settings.Accounts = map[string]provider.Account{
		"old": {ID: "old", Label: "Old account", ProviderID: "ollama-cloud", Connection: provider.Template{APIStandard: "ollama"}},
	}
	ws.SetAppDefaults(settings)
	app.capabilities.snapshot = captypes.Snapshot{Settings: settings.Capabilities}
	runAppCommand(t, app, app.openSearchMethodsSettings())
	x, y := settingsTextCell(t, app, app.activeSettingsPage(), "Add method ]")
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := paintCapabilitySettings(t, app); !strings.Contains(got, "Old account") {
		t.Fatalf("picker not open:\n%s", got)
	}
	settings.Accounts = map[string]provider.Account{
		"new": {ID: "new", Label: "New gateway", ProviderID: "openrouter", Connection: provider.DefaultTemplates()["openrouter"]},
	}
	ws.SetAppDefaults(settings)
	app.Update(shellport.SettingsChangedMsg{})
	if got := paintCapabilitySettings(t, app); strings.Contains(got, "Old account") || !strings.Contains(got, "New gateway") {
		t.Fatalf("the open picker ignored another shell's account change:\n%s", got)
	}
}

func TestWebSearchOutageHintOpensSearchMethods(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	app.capabilities.snapshot = captypes.Snapshot{Settings: captypes.WithDefaults(captypes.Settings{})}
	const label = "Set up search methods"
	failed := conversation.ChatMessage{InternalID: "offline-search", Role: conversation.RoleTool, ToolName: "web_search", ToolStatus: conversation.ToolStatusError,
		Content: "Search providers did not respond."}
	app.hydrateActiveMessages([]conversation.ChatMessage{failed})
	if strings.Contains(app.View().RenderContent(), label) {
		t.Fatal("an ordinary tool error made an unverified setup suggestion")
	}
	failed.ToolOutcome = toolresult.Outcome{State: toolresult.Failed, Code: captypes.WebSearchOutage}
	app.hydrateActiveMessages([]conversation.ChatMessage{failed})
	clickTranscriptAttachment(t, app, label)
	if app.activeSettingsPage() == nil {
		t.Fatal("click did not open Settings")
	}
	if got := paintCapabilitySettings(t, app); !strings.Contains(got, "Web search and fetch") || !strings.Contains(got, "There are no account methods") ||
		!strings.Contains(got, "[ Add method ]") || strings.Contains(got, "fallback") {
		t.Fatalf("opened the wrong Settings page:\n%s", got)
	}
	if app.composer.input.Value() != "KEEP MY COMPOSER DRAFT" {
		t.Fatal("opening search methods changed the user's draft")
	}
}
