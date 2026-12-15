package settingspages

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestAgentModelAdvancedSectionsStartCollapsedAndSummarize(t *testing.T) {
	compaction, retention := 80, 4096
	temperature, topP := 0.4, 0.9
	cfg := agentBindingFixture()
	cfg.Agents.Categories["default"] = setting.Category{
		AccountID: "example-account", Model: "example-main-model",
		ModelContextWindow: 128000, ModelMaxOutput: 8192,
		ModelModalities:          []string{provider.ModalityImage, provider.ModalityPDF},
		ContextCompactionPercent: &compaction, ContextRetentionTokens: &retention,
		ModelTemperature: &temperature, ModelTopP: &topP,
	}
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAgent(s, "role/default")
	c := s.agents
	if c.form.Field(fieldCtxWindow) != nil || c.form.Field(fieldContextCompaction) != nil || c.form.Field(fieldTemperature) != nil {
		t.Fatal("optional sections are visible before opening Advanced")
	}
	for section, want := range map[string]string{
		agentSectionCapabilities: "Context 128,000 · Output 8,192 · Images, PDF",
		agentSectionContext:      "Compact at 80% · Keep older 4,096",
		agentSectionSampling:     "Temperature 0.4 · Top P 0.9",
	} {
		row := c.form.Field(agentAdvancedPrefix + section)
		if row == nil || row.FieldState().Type != ui.FieldNav || row.FieldState().Expanded {
			t.Fatalf("%s Advanced row = %+v", section, row)
		}
		if got := row.FieldState().Columns; !slices.Equal(got, []string{want}) {
			t.Fatalf("%s summary = %q, want %q", section, got, want)
		}
	}
	frame := bufferPlain(paintAccountSurface(t, s, 140, 60))
	if !strings.Contains(frame, "Context 128,000 · Output 8,192 · Images, PDF") || !strings.Contains(frame, "Compact at 80% · Keep older 4,096") ||
		!strings.Contains(frame, "Temperature 0.4 · Top P 0.9") || strings.Contains(frame, "Context window") {
		t.Fatalf("collapsed Advanced rows were not painted as summaries:\n%s", frame)
	}
	open := ui.Action{ID: actionAgentAdvanced, Payload: agentAdvancedPrefix + agentSectionCapabilities}
	c.HandleAction(ui.EventContext{}, open)
	if !c.advanced[agentSectionCapabilities] || c.form.Field(fieldCtxWindow) == nil || c.form.Field(fieldMaxOutput) == nil {
		t.Fatal("opening Advanced did not show the capability fields")
	}
	if row := c.form.Field(agentAdvancedPrefix + agentSectionCapabilities); row == nil || !row.FieldState().Expanded {
		t.Fatal("opened Advanced row is not marked expanded")
	}
	c.draft.SetValue(fieldCtxWindow, ui.StringValue("256000"))
	c.draft.SetValue(fieldMaxOutput, ui.StringValue("16384"))
	if got := c.form.Field(agentAdvancedPrefix + agentSectionCapabilities).FieldState().Columns; !slices.Equal(got, []string{"Context 256,000 · Output 16,384 · Images, PDF"}) {
		t.Fatalf("live capability summary = %q", got)
	}
	c.HandleAction(ui.EventContext{}, open)
	if c.form.Field(fieldCtxWindow) != nil || c.advanced[agentSectionCapabilities] {
		t.Fatal("closing Advanced left capability fields visible")
	}
	if got := c.form.Field(agentAdvancedPrefix + agentSectionCapabilities).FieldState().Columns; !slices.Equal(got, []string{"Context 256,000 · Output 16,384 · Images, PDF"}) {
		t.Fatalf("collapsed capability summary = %q", got)
	}
}

func TestRankingSwitchErrorRevealsHiddenConnection(t *testing.T) {
	cfg := setting.App{Accounts: map[string]provider.Account{"chosen": {ID: "chosen", ProviderID: "openai", Label: "Decision service"}}}
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAgent(s, "role/memory")
	c := s.agents
	if c.form.Field(fieldRankerAccount) != nil {
		t.Fatal("ranking details started visible")
	}
	c.draft.SetValue("ranker-enabled", ui.StringValue("on"))
	c.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed", Payload: "ranker-enabled"})
	if !c.advanced[agentSectionRanking] || c.form.Field(fieldRankerAccount) == nil {
		t.Fatal("failed ranking switch left the missing connection hidden")
	}
	if !c.draft.Field(fieldRankerAccount).HasErrors() {
		t.Fatal("missing ranking connection has no field error")
	}
}

func TestAgentFindFindsCollapsedAdvancedSetting(t *testing.T) {
	cfg := agentBindingFixture()
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAgent(s, "role/crafter")
	c := s.agents
	if c.form.Field(fieldCtxWindow) != nil {
		t.Fatal("context window started visible")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.find"})
	if s.finder == nil {
		t.Fatal("Find did not open")
	}
	for _, r := range "context window" {
		s.finder.query.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: r, Text: string(r)}))
	}
	selected, ok := s.finder.list.Selected()
	if !ok || selected.ID != fieldCtxWindow {
		t.Fatalf("Find did not match the collapsed setting: selected=%+v items=%+v", selected, s.finder.list.Items())
	}
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.find.jump"})
	if !result.Handled || s.finder != nil {
		t.Fatalf("Find jump did not close Find: %+v", result)
	}
	if !c.advanced[agentSectionCapabilities] || c.form.Field(fieldCtxWindow) == nil {
		t.Fatal("Find jump did not open the advanced section that owns the field")
	}
	if result.Action == nil || result.Action.ID != "ui.focus" || result.Action.Payload != c.form.ID() {
		t.Fatalf("Find jump did not focus the form: %+v", result.Action)
	}
}
