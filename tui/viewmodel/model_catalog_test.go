package viewmodel

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/setting"
)

// The model catalog lives in the core, so a catalog update refetches the
// draft's account models through the workspace port: no visible operation, no
// persistence, the unsaved draft kept, and capabilities refreshed from the
// enriched entries when they arrive.
func TestCatalogUpdateIsSilentAndRefreshesExistingAgentDraft(t *testing.T) {
	app := newTestApp(t)
	wsOf(app).Logger = noopLogger{}
	modelID := "catalog-ui-" + t.TempDir()
	wsOf(app).SetAppDefaults(setting.App{
		Accounts: map[string]provider.Account{"work": {ID: "work", ProviderID: "openai", Label: "Work", APIKey: "test", Connection: provider.Template{ProviderURL: "https://example.test/v1", APIStandard: "openai"}}},
		Agents:   setting.Agents{Categories: map[string]setting.Category{"default": {AccountID: "work", Model: modelID}}},
	})
	widget, _ := app.openSettingsAt(setting.ScopeApplication, settingsui.PageAgents, "")
	if widget == nil {
		t.Fatal("Agents Settings did not open")
	}
	cmd := widget.ShowMainAgent()
	if cmd == nil {
		t.Fatal("the Main Agent settings did not request models")
	}
	open, ok := cmd().(settingsui.FetchModelsMsg)
	if !ok {
		t.Fatal("opening the agent editor did not prefetch its models")
	}
	model := widget.Model()
	if open.Target != model {
		t.Fatal("initial model read is not bound to the mounted draft")
	}
	_, _ = app.Update(settingsui.ModelsMsg{Target: open.Target, ProviderID: open.ProviderID, AccountID: open.AccountID, Generation: open.Generation, Models: []setting.ModelEntry{{ID: modelID}}})
	category := model.SelectedCategory()
	model.SetValueForTest(category, "agent-instructions", "Keep this unsaved draft")
	before := app.ws.LoadAppSettings()
	_, command := app.Update(setting.ModelCatalogUpdatedMsg{Generation: 1})
	if command == nil {
		t.Fatal("catalog update did not refetch the loaded account through the core")
	}
	var requests []settingsui.FetchModelsMsg
	var inspect func(tea.Cmd)
	inspect = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, child := range msg {
				inspect(child)
			}
		case settingsui.FetchModelsMsg:
			requests = append(requests, msg)
		}
	}
	inspect(command)
	if len(requests) != 1 {
		t.Fatalf("catalog update produced %d model refetches, want one", len(requests))
	}
	refetch := requests[0]
	if refetch.Target != model || refetch.AccountID != "work" || refetch.Generation <= open.Generation {
		t.Fatalf("catalog update did not refetch the draft's account: account=%q generation=%d", refetch.AccountID, refetch.Generation)
	}
	_, _ = app.Update(settingsui.ModelsMsg{Target: refetch.Target, ProviderID: refetch.ProviderID, AccountID: refetch.AccountID, Generation: refetch.Generation, Models: []setting.ModelEntry{
		{ID: modelID, ContextWindow: 128000, Modalities: []string{provider.ModalityImage}, ModalitySupport: map[string]bool{provider.ModalityImage: true}},
	}})
	if widget.Model() != model || model.ValueForTest(category, "agent-instructions") != "Keep this unsaved draft" || model.ValueForTest(category, "modality-image") != "yes" {
		t.Fatal("metadata update rebuilt/lost the draft or failed to refresh its capabilities")
	}
	if !reflect.DeepEqual(before, app.ws.LoadAppSettings()) {
		t.Fatal("metadata maintenance silently saved user preferences")
	}
}
