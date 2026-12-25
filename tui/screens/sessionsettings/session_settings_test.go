package sessionsettings

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestScreenUsesNativeNestedRoleForm(t *testing.T) {
	base := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main", ThinkingEffort: "low"},
	}}}
	effective := cloneSettings(base)
	setCategory(&effective, "default", setting.Category{Provider: "openai", Model: "session-main", ThinkingEffort: "high"})
	screen := New(theme.DefaultDark(), effective, base, map[string]setting.Category{
		"default": {Provider: "openai", Model: "session-main", ThinkingEffort: "high"},
	})
	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", APIKey: "secret", Connection: provider.DefaultTemplates()["openrouter"]}})

	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(theme.DefaultDark()))
	deck.Open(ui.PanelEntry{ID: "settings", Title: "Session Settings", Content: screen, Closable: true, Policy: ui.PanelInteractive, PreferredHeight: 12})
	host := ui.NewHost(theme.DefaultDark(), deck)
	host.Resize(80, 13)
	host.Layout()
	host.Focus(FormID)

	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action != nil || screen.page != rolePage || screen.role != "default" {
		t.Fatalf("role open result=%#v page=%d role=%q", result, screen.page, screen.role)
	}
	if screen.formModel.FieldCount() != 6 {
		t.Fatalf("role form fields=%d, want account/model/thinking/speed/compaction/retention", screen.formModel.FieldCount())
	}

	buf := surface.NewCellBuffer(80, 13)
	host.Paint(buf)
	if !bufferContains(buf, "Main Agent") {
		t.Fatal("native role form did not paint expected content")
	}
	if bufferContains(buf, "Protocol") {
		t.Fatal("role form should not expose a communication-protocol field")
	}
}

func TestRoleFormPersistsExplicitCompactionDisable(t *testing.T) {
	base := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", Model: "model"},
	}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, map[string]setting.Category{})
	screen.openRole("default")
	screen.formModel.SetValue(fieldContextCompaction, ui.StringValue("0"))
	screen.applyRoleForm()
	settings := screen.ToSettings()
	category := settings.SessionOverrides["default"]
	if category.ContextCompactionPercent == nil || *category.ContextCompactionPercent != 0 {
		t.Fatalf("session compaction override = %#v", category.ContextCompactionPercent)
	}
}

func TestSessionCompactionAutoAndInheritAreDistinctAndSaveCapturesTheChoice(t *testing.T) {
	percent := 80
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Model: "model", ContextCompactionPercent: &percent},
	}}}
	s := New(theme.DefaultDark(), cloneSettings(base), base, nil)
	open := func() *ui.FieldState {
		s.openRole("default")
		return s.formModel.Field(fieldContextCompaction)
	}
	apply := func(text string) {
		s.formModel.SetValue(fieldContextCompaction, ui.StringValue(text))
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.role.apply"})
		if s.page != rootPage {
			t.Fatalf("the form rejected %q", text)
		}
	}
	if field := open(); field.Placeholder != "Inherit (80)" || field.Value.String() != "" {
		t.Fatal("an inherited percentage was presented as a local override")
	}
	apply("Auto")
	save := s.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.save"})
	if save.Cmd == nil {
		t.Fatal("settings did not offer to save the Auto choice")
	}
	if field := open(); field.Value.String() != "Auto" {
		t.Fatal("the Auto choice was lost when reopening the role")
	}
	apply("45")
	got := save.Cmd().(SaveMsg).Settings.SessionOverrides["default"].ContextCompactionPercent
	if got == nil || *got != setting.AutomaticCompaction {
		t.Fatalf("a later edit changed the submitted choice: %v", got)
	}
	open()
	apply("")
	if got := s.ToSettings().SessionOverrides["default"].ContextCompactionPercent; got != nil {
		t.Fatal("clearing the field did not remove the override")
	}
	if field := open(); field.Placeholder != "Inherit (80)" {
		t.Fatalf("cleared choice did not show the inherited value: %q", field.Placeholder)
	}
}

// The Skills and MCP views own per-session capability control, so Session
// Settings must expose no Capabilities row or page of its own.
func TestSessionSettingsHasNoCapabilitiesRow(t *testing.T) {
	base := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, nil)
	if field := screen.formModel.Field("capabilities"); field != nil {
		t.Fatalf("root form still offers a capabilities row: %#v", field)
	}

	screen.openRole("default")
	if field := screen.formModel.Field("capabilities"); field != nil {
		t.Fatalf("role form still offers a capabilities row: %#v", field)
	}

	screen.openRoot()
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(90, 17)
	host.Layout()
	buf := surface.NewCellBuffer(90, 17)
	host.Paint(buf)
	if bufferContains(buf, "Capabilities") {
		t.Fatal("session settings painted a Capabilities row")
	}

	// The removed entry points must not open a page any more.
	for _, action := range []string{
		"session-settings.capabilities.open",
		"session-settings.capabilities.apply",
		"session-settings.capabilities.reset",
	} {
		page := screen.page
		screen.HandleAction(ui.EventContext{}, ui.Action{ID: action})
		if screen.page != page {
			t.Fatalf("%s changed the page from %d to %d", action, page, screen.page)
		}
	}
}

func TestRootActionOrderPutsSaveAsWorkspaceLast(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, nil)
	labels := screen.actions.ButtonLabelsForTest()
	want := []string{"Save", "Cancel", "Reset", "Save as workspace"}
	if len(labels) != len(want) {
		t.Fatalf("labels = %v, want %v", labels, want)
	}
	for i, w := range want {
		if labels[i] != w {
			t.Errorf("label[%d] = %q, want %q", i, labels[i], w)
		}
	}
}

func TestRootIncludesMultiAgentToggle(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{
		Enabled: false,
		Categories: map[string]setting.Category{
			"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
		},
	}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	if field := screen.formModel.Field(fieldMultiAgent); field == nil || ui.BoolFieldValue(field) {
		t.Fatalf("root form missing inherited multi-agent toggle: %#v", field)
	}
	if field := screen.formModel.Field(fieldMultiAgent); !field.Inherited || field.InheritedFrom != "workspace" {
		t.Fatalf("multi-agent should show workspace inheritance: %#v", field)
	}
	screen.formModel.SetValue(fieldMultiAgent, ui.StringValue("on"))
	got := screen.ToSettings()
	if !got.Agents.Enabled || got.SessionMultiAgent == nil || !*got.SessionMultiAgent {
		t.Fatalf("saving multi-agent on did not persist: %#v", got.Agents)
	}
}

func TestSessionDefaultAgentSwitchKeepsOtherRolesAndAccountPin(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default":    {AccountID: "home", Model: "main-model"},
		"researcher": {AccountID: "work", Model: "research-model"},
	}, AgentProfiles: map[string]setting.AgentProfile{
		"reviewer": {Category: "researcher", Model: "review-model", AccountID: "work"},
	}}}
	s := New(theme.DefaultDark(), base, base, map[string]setting.Category{"default": {AccountID: "home"}})
	s.ConfigureAccounts(map[string]provider.Account{"home": {ID: "home", Label: "Home"}, "work": {ID: "work", Label: "Work"}})
	s.formModel.SetValue(fieldMainAgent, ui.StringValue("profile/reviewer"))
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed"})
	if row := s.formModel.Field("default"); row.Columns[0] != "review-model" || row.Columns[1] != "Work" {
		t.Fatalf("root row did not react to selection: %+v", row)
	}
	settings := s.ToSettings()
	if settings.SessionMainAgent != "profile/reviewer" || settings.Model != "review-model" || settings.AccountID != "work" || settings.SessionOverrides["root/profile/reviewer"].AccountID != "" || settings.SessionOverrides["default"].AccountID != "home" {
		t.Fatalf("selected root rewrote another role or failed to pin account: %+v", settings)
	}
	s.formModel.SetValue(fieldMainAgent, ui.StringValue(""))
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed"})
	if got := s.ToSettings(); got.Model != "main-model" || got.AccountID != "home" {
		t.Fatalf("returning to Main Agent lost its session settings: %+v", got)
	}
}

func TestDefaultAgentUsesTheExistingNavigationPicker(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{
		Categories: map[string]setting.Category{"default": {Model: "main-model"}, "researcher": {AccountID: "work"}},
		AgentProfiles: map[string]setting.AgentProfile{
			"reviewer":          {Category: "researcher", Model: "review-model", Description: "Review changes"},
			"background-memory": {Category: memoryRole},
		},
	}}
	s := New(theme.DefaultDark(), base, base, nil)
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(90, 17)
	host.Layout()
	if row := s.formModel.Field(fieldMainAgent); row.Type != ui.FieldNav || row.Target != "session-settings.agent.open" {
		t.Fatal("Default agent is not the same navigation-row control as Account and Model")
	}
	buf := surface.NewCellBuffer(90, 17)
	host.Paint(buf)
	row := rowContaining(buf, "Default agent")
	if !strings.HasSuffix(strings.TrimSpace(row), s.tokens.Glyphs().TreeCollapsed) || strings.Contains(row, "▾") {
		t.Fatalf("Default agent did not use the shared navigation chevron: %q", row)
	}
	s.form.FocusField(fieldMainAgent)
	host.Focus(FormID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if s.page != agentPage || !s.pickerPage() {
		t.Fatal("Default agent opened an inline dropdown instead of the existing picker page")
	}
	host.Paint(buf)
	if !bufferContains(buf, "Session Settings · Default agent") || !bufferContains(buf, "Search agents") {
		t.Fatal("Default agent picker lost the shared breadcrumb/filter presentation")
	}
	for _, item := range s.modelList.Items() {
		if strings.Contains(item.ID, "memory") {
			t.Fatal("background-only Memory Agent appeared in the root picker")
		}
	}
	for _, letter := range "review" {
		host.Handle(tea.KeyPressMsg{Code: letter, Text: string(letter)})
	}
	if items := s.modelList.Items(); len(items) != 1 || items[0].ID != "profile/reviewer" {
		t.Fatalf("agent picker filtering did not use the existing list path: %+v", items)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if s.page != rootPage || s.ToSettings().SessionMainAgent != "profile/reviewer" || s.ToSettings().Model != "review-model" {
		t.Fatal("picker selection did not update the session agent and return to its parent")
	}
	host.Paint(buf)
	if row := rowContaining(buf, "Default agent"); !strings.Contains(row, "reviewer") {
		t.Fatalf("parent row did not repaint the selected agent: %q", row)
	}
	s.form.FocusField(fieldMainAgent)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if s.page != agentPage {
		t.Fatalf("reopening the default agent picker stayed on page %d", s.page)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if s.page != rootPage || s.effective.SessionMainAgent != "profile/reviewer" {
		t.Fatalf("picker Back changed the selection or closed the entire settings deck: page=%d agent=%q", s.page, s.effective.SessionMainAgent)
	}
	s.form.FocusField(fieldMainAgent)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Handle(tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
	if s.page != rootPage {
		t.Fatal("agent-picker root breadcrumb did not navigate back")
	}
}

func TestRoleResetRestoresInheritanceAndRemovesOverride(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	effective := cloneSettings(base)
	setCategory(&effective, "crafter", setting.Category{Provider: "openai", Model: "session-crafter", ThinkingEffort: "high"})
	screen := New(theme.DefaultDark(), effective, base, map[string]setting.Category{
		"crafter": {Provider: "openai", Model: "session-crafter", ThinkingEffort: "high"},
	})

	screen.resetRole("crafter")
	settings := screen.ToSettings()
	if _, ok := settings.SessionOverrides["crafter"]; ok {
		t.Fatal("reset role still has an explicit session override")
	}
	// A sub-agent reset returns to inheriting the session main agent live:
	// no stale copy, no explicit provider/model.
	got := settings.Agents.Categories["crafter"]
	if got.Model != "workspace-main" || len(settings.SessionOverrides) != 0 {
		t.Fatalf("crafter reset must show its parent without storing a copy: %+v", got)
	}
}

func TestInheritMainIsLiveReference(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openai", Model: "gpt-5.6", ThinkingEffort: "high"},
		"crafter": {Provider: "openrouter", Model: "workspace-crafter"},
	}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, nil)

	screen.inheritMain("crafter")
	settings := screen.ToSettings()
	got := settings.Agents.Categories["crafter"]
	// A live reference carries the marker and no copied values.
	if got.Inherit != "main" {
		t.Fatalf("crafter inherit marker = %q, want main", got.Inherit)
	}
	if got.Model != "" || got.Provider != "" {
		t.Fatalf("crafter should not copy main's values, got %+v", got)
	}
	over, ok := settings.SessionOverrides["crafter"]
	if !ok || over.Inherit != "main" {
		t.Fatalf("inherit main should record a live main-agent override, got %+v", over)
	}
}

func TestInheritWorkspaceIsLiveReference(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openai", Model: "gpt-5.6"},
	}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, nil)
	screen.inheritWorkspace("default")
	settings := screen.ToSettings()
	if got := settings.Agents.Categories["default"].Model; got != "gpt-5.6" || len(settings.SessionOverrides) != 0 {
		t.Fatalf("workspace inheritance stored a copied override: %q", got)
	}
}

func TestInheritMainNoopForDefaultRole(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openai", Model: "gpt-5.6"},
	}}}
	screen := New(theme.DefaultDark(), cloneSettings(base), base, nil)
	screen.inheritMain("default")
	if _, ok := screen.overrides["default"]; ok {
		t.Fatal("default role should not get an inherit-main override")
	}
}

func TestRoleResetPointsAtWorkspace(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	effective := cloneSettings(base)
	setCategory(&effective, "default", setting.Category{Provider: "openai", Model: "session-main"})
	screen := New(theme.DefaultDark(), effective, base, map[string]setting.Category{
		"default": {Provider: "openai", Model: "session-main"},
	})

	screen.resetRole("default")
	settings := screen.ToSettings()
	if _, ok := settings.SessionOverrides["default"]; ok {
		t.Fatal("reset main should remove the session override")
	}
	// The main agent's reset points back at the live workspace main.
	if got := settings.Agents.Categories["default"].Model; got != "workspace-main" || len(settings.SessionOverrides) != 0 {
		t.Fatalf("reset must follow workspace without a stored copy: %q", got)
	}
}

func TestModelSelectEmitsFetchAndAppliesAsyncResult(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", APIKey: "secret", Connection: provider.DefaultTemplates()["openrouter"]}})

	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.model.open"})
	if result.Cmd == nil {
		t.Fatal("model picker did not request models")
	}
	request, ok := result.Cmd().(FetchModelsMsg)
	if !ok || request.ProviderID != "openrouter" || request.AccountID != "router" || request.Target != screen {
		t.Fatalf("fetch request=%#v", request)
	}
	if screen.page != modelPage {
		t.Fatalf("page=%d, want model picker", screen.page)
	}
	screen.ApplyModelsForAccount("openrouter", "router", screen.fetchGeneration[sessionModelKey("openrouter", "router")], []setting.ModelEntry{{ID: "model-a", Name: "Model A"}})
	if item, ok := screen.modelList.Selected(); !ok || item.ID != "model-a" {
		t.Fatalf("picker after result=%#v ok=%v", item, ok)
	}
}

func TestModelPickerQueryStartsAtFirstResultAndRefreshKeepsPosition(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "model-z"},
	}}}
	s := New(theme.DefaultDark(), settings, settings, nil)
	s.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Connection: provider.DefaultTemplates()["openrouter"]}})
	s.OpenModelPicker("default")
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(64, 13)
	host.Layout()
	var models []setting.ModelEntry
	for c := 'a'; c <= 'z'; c++ {
		models = append(models, setting.ModelEntry{ID: "model-" + string(c)})
	}
	refresh := func() {
		s.ApplyModelsForAccount("openrouter", "router", s.fetchGeneration[sessionModelKey("openrouter", "router")], models)
	}
	key := func(code rune, text string) {
		s.Handle(ui.EventContext{Focused: true}, ui.NormalizeEvent(tea.KeyPressMsg{Code: code, Text: text}))
	}
	refresh()
	key(tea.KeyEnd, "")
	if s.modelList.Scroll().Offset() == 0 {
		t.Fatal("expected to scroll through the model list")
	}
	key('m', "m")
	if item, _ := s.modelList.Selected(); item.ID != "model-a" || s.modelList.Scroll().Offset() != 0 {
		t.Fatalf("new query retained %q at offset %d", item.ID, s.modelList.Scroll().Offset())
	}
	key(tea.KeyEnd, "")
	key(tea.KeyUp, "")
	offset := s.modelList.Scroll().Offset()
	refresh()
	if item, _ := s.modelList.Selected(); item.ID != "model-y" || s.modelList.Scroll().Offset() != offset {
		t.Fatalf("refresh changed selection to %q at offset %d", item.ID, s.modelList.Scroll().Offset())
	}
	key('o', "o")
	if item, _ := s.modelList.Selected(); item.ID != "model-a" || s.modelList.Scroll().Offset() != 0 || s.formModel.Field(fieldModel).Value.String() != "model-z" {
		t.Fatal("editing the query must reset the view without changing the saved model")
	}
}

func TestModelPickerTallPaneKeepsGeometryAcrossFiltering(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "chatgpt", AccountID: "one", Model: "model-a"},
	}}}
	s := New(theme.DefaultDark(), st, st, nil)
	s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
	req := s.OpenModelPicker("default")().(FetchModelsMsg)
	var models []setting.ModelEntry
	for c := 'a'; c <= 'z'; c++ {
		models = append(models, setting.ModelEntry{ID: "model-" + string(c), Name: "Model " + string(c), InputPrice: 1e-6})
	}
	models[0].Name = "First choice with an unusually long name in the catalog"
	s.ApplyModelsForAccount("chatgpt", "one", req.Generation, models)
	layout := func() ui.Rect {
		s.Layout(ui.LayoutContext{}, ui.Rect{W: 160, H: s.PreferredHeight(160, 64)})
		return s.modelList.Bounds()
	}
	before := layout()
	if s.modelList.Scroll().Viewport() <= 4 || before.W >= 158 {
		t.Fatalf("long catalog did not fit its data in a tall pane: %+v", before)
	}
	s.Handle(ui.EventContext{Focused: true}, ui.NormalizeEvent(tea.KeyPressMsg{Code: 'z', Text: "z"}))
	if after := layout(); after != before || len(s.modelList.Items()) != 1 {
		t.Fatalf("filter moved the table: %+v -> %+v", before, after)
	}
}

func TestModelPickerEnterCommitsToRolePage(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", APIKey: "secret", Connection: provider.DefaultTemplates()["openrouter"]}})

	screen.openRole("default")
	screen.OpenModelPicker("default")
	screen.ApplyModelsForAccount("openrouter", "router", screen.fetchGeneration[sessionModelKey("openrouter", "router")], []setting.ModelEntry{{ID: "model-b", Name: "Model B"}})

	// Enter on the selected model row commits the pick.
	res := screen.Handle(ui.EventContext{}, ui.NormalizeEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if res.Action != nil && res.Action.ID == "session-settings.model.select" {
		t.Fatalf("Enter leaked the select action: %#v", res.Action)
	}
	if screen.page != rolePage {
		t.Fatalf("page=%d, want role page after Enter commit", screen.page)
	}
	field := screen.formModel.Field(fieldModel)
	if field == nil || field.Value.String() != "model-b" {
		t.Fatalf("role page model=%#v, want model-b", field)
	}
	if cfg := categoryFor(screen.effective, screen.base, "default"); cfg.Model != "model-b" {
		t.Fatalf("effective model=%q, want model-b", cfg.Model)
	}
}

func TestModelPickerPaddingDuringFetchAndOverflow(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
			"default": {Provider: "chatgpt", AccountID: "one", Model: "model-a"},
		}}}
		s := New(th, st, st, nil)
		s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
		req := s.OpenModelPicker("default")().(FetchModelsMsg)
		host := ui.NewHost(th, s)
		host.Resize(104, 14)
		paint := func() *surface.CellBuffer {
			host.MarkLayout()
			buf := surface.NewCellBuffer(104, 14)
			host.Paint(buf)
			return buf
		}
		loading := paint()
		first := s.modelFilter.Bounds()
		checkFirst := func(buf *surface.CellBuffer, text string) {
			t.Helper()
			row := strings.Split(bufferString(buf), "\n")[first.Y+first.H]
			if colOf(row, text) != first.X {
				t.Errorf("want %q right below the filter at column %d: %q", text, first.X, row)
			}
		}
		checkFirst(loading, "Fetching models")
		var models []setting.ModelEntry
		for c := 'a'; c <= 'z'; c++ {
			models = append(models, setting.ModelEntry{ID: "model-" + string(c), SupportsTools: true, ContextWindow: 128000})
		}
		s.ApplyModelsForAccount("chatgpt", "one", req.Generation, models)
		buf := paint()
		checkFirst(buf, "Model")
		bar := s.scrollbar.Bounds()
		if bar.Empty() {
			t.Fatal("expected scrollbar on the long list")
		}
		last, inkRoom := "Tools", 0
		if nerd {
			last, inkRoom = "\uf0ad", 1
		}
		row := rowContaining(buf, "model-a")
		end := colOf(row, last) + rendering.VisibleWidth(last) + inkRoom
		if colOf(row, "model-a") != first.X || colOf(row, last) < 0 || end != bar.X-1 {
			t.Fatalf("want room for the entire glyph and a blank column before scrollbar at %d: %q", bar.X, row)
		}
		selected := buf.Get(first.X, bar.Y).BG
		if !buf.Get(end-1, bar.Y).BG.Equal(selected) || buf.Get(end, bar.Y).BG.Equal(selected) {
			t.Fatalf("selection must cover the icon's ink but not the scrollbar gap: %q", row)
		}
		host.Handle(tea.MouseClickMsg{X: bar.X - 1, Y: bar.Y + 1, Button: tea.MouseLeft})
		if s.page != modelPage {
			t.Fatal("click in the scrollbar gap selected a model")
		}
		host.Focus(ScreenID)
		host.Handle(tea.KeyPressMsg{Code: 'z', Text: "z"})
		if filtered := rowContaining(paint(), "model-z"); colOf(filtered, last) != colOf(row, last) || !s.scrollbar.Bounds().Empty() {
			t.Errorf("columns moved when filtering hid the scrollbar: %q", filtered)
		}
		host.Handle(tea.KeyPressMsg{Code: '!', Text: "!"})
		checkFirst(paint(), "No matching models")
		if !s.scrollbar.Bounds().Empty() {
			t.Fatal("empty results kept a scrollbar")
		}
	}
}

func TestModelPickerAlignedCapabilities(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
			"default": {Provider: "chatgpt", AccountID: "one", Model: "gpt-6.3-astra"},
		}}}
		s := New(th, st, st, nil)
		s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
		request := s.OpenModelPicker("default")().(FetchModelsMsg)
		s.ApplyModelsForAccount("chatgpt", "one", request.Generation, []setting.ModelEntry{
			{ID: "gpt-6.2-astra", ContextWindow: 1100000, InputPrice: 2e-6, OutputPrice: 10e-6, Modalities: []string{"image", "pdf"}, SupportsTools: true},
			{ID: "gpt-6.3-astra", ContextWindow: 1000000, InputPrice: 8e-6, OutputPrice: 40e-6, Modalities: []string{"image", "audio", "video"}, SupportsTools: true},
			{ID: "image-only", InputPrice: 5e-6, OutputPrice: 10e-6, Modalities: []string{"image"}},
			{ID: "unknown"},
		})
		host := ui.NewHost(th, s)
		host.Resize(112, 14)
		buf := surface.NewCellBuffer(112, 14)
		host.Paint(buf)
		a, b, c := rowContaining(buf, "gpt-6.2"), rowContaining(buf, "gpt-6.3"), rowContaining(buf, "image-only")
		image, pdf, video, audio, tools := "Image", "PDF", "Video", "Audio", "Tools"
		if nerd {
			image, pdf, video, audio, tools = "\uf03e", "\uf1c1", "\uf03d", "\uf001", "\uf0ad"
		}
		if a == "" || b == "" || c == "" || colOf(a, image) < 0 || colOf(a, image) != colOf(b, image) ||
			colOf(a, image) != colOf(c, image) || colOf(a, tools) != colOf(b, tools) || colOf(a, tools) < 0 ||
			!strings.Contains(a, pdf) || !strings.Contains(b, video) || !strings.Contains(b, audio) || strings.Contains(a, audio) ||
			colOf(a, "$2.00") != colOf(b, "$8.00") || colOf(a, "$2.00") != colOf(c, "$5.00") ||
			!strings.Contains(bufferString(buf), "Context") || strings.Contains(a, "|") {
			t.Fatalf("misaligned model rows (nerd=%t):\n%s", nerd, bufferString(buf))
		}
		s.modelFilter.SetValue("audio")
		s.modelQuery = "audio"
		s.syncModelList()
		if items := s.modelList.Items(); len(items) != 1 || items[0].ID != "gpt-6.3-astra" {
			t.Fatal("filter must still use words in icon mode")
		}
		host.Resize(38, 9)
		buf = surface.NewCellBuffer(38, 9)
		host.Paint(buf)
		rows := strings.Split(bufferString(buf), "\n")
		start := s.modelList.Bounds().Y
		if !strings.Contains(rows[start], "gpt-6.3-astra") || !strings.Contains(rows[start], "$40") ||
			!strings.Contains(rows[start+1], map[bool]string{true: audio, false: "Aud"}[nerd]) {
			t.Fatalf("missing price or audio on a narrow grid:\n%s", bufferString(buf))
		}
	}
}

func TestModelPickerClickCommitsToRolePage(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", APIKey: "secret", Connection: provider.DefaultTemplates()["openrouter"]}})

	screen.openRole("default")
	screen.OpenModelPicker("default")
	screen.ApplyModelsForAccount("openrouter", "router", screen.fetchGeneration[sessionModelKey("openrouter", "router")], []setting.ModelEntry{{ID: "model-c", Name: "Model C"}})
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 72, H: 16})
	screen.modelList.SelectIndex(0)

	// Click on the selected row commits the pick and returns to the role page.
	lr := screen.modelList.Bounds()
	res := screen.Handle(ui.EventContext{LocalX: lr.X + 2, LocalY: lr.Y}, ui.NormalizeEvent(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft}))
	if res.Action != nil && res.Action.ID == "session-settings.model.select" {
		t.Fatalf("click leaked the select action: %#v", res.Action)
	}
	if screen.page != rolePage {
		t.Fatalf("page=%d, want role page after click commit", screen.page)
	}
	if cfg := categoryFor(screen.effective, screen.base, "default"); cfg.Model != "model-c" {
		t.Fatalf("effective model=%q, want model-c", cfg.Model)
	}
}

func TestShortDeckModelPickerKeepsSelectionFilterAndBack(t *testing.T) {
	st := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "chatgpt", AccountID: "one", Model: "gpt-6.3-astra"},
	}}}
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th, st, st, nil)
	s.ConfigureAccounts(map[string]provider.Account{"one": {ID: "one", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}})
	req := s.OpenModelPicker("default")().(FetchModelsMsg)
	s.ApplyModelsForAccount("chatgpt", "one", req.Generation, []setting.ModelEntry{
		{ID: "first", Decision: true}, {ID: "gpt-6.2-astra"},
		{ID: "gpt-6.3-astra", Modalities: []string{"image", "pdf", "audio"}, SupportsTools: true},
		{ID: "all-media", Modalities: []string{"image", "pdf", "audio", "video"}, SupportsTools: true},
	})
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(th))
	deck.Open(ui.PanelEntry{ID: "settings", Content: s, Closable: true, Policy: ui.PanelInteractive})
	host := ui.NewHost(th, deck)
	for _, h := range []int{14, 3, 5, 14} {
		host.Resize(37, h)
		buf := surface.NewCellBuffer(37, h)
		host.Paint(buf)
		if !bufferContains(buf, "gpt-6.3-astra") || !bufferContains(buf, "Aud") || !bufferContains(buf, "Back") || !bufferContains(buf, "Search models") {
			t.Fatalf("deck height %d lost controls or selection:\n%s", h, bufferString(buf))
		}
	}
}

func TestRootArrowsDoNotCloseOrTrap(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(theme.DefaultDark()))
	deck.Open(ui.PanelEntry{ID: "settings", Title: "Session Settings", Content: screen, Closable: true, Policy: ui.PanelInteractive, PreferredHeight: 16})
	host := ui.NewHost(theme.DefaultDark(), deck)
	host.Resize(80, 18)
	host.Layout()
	host.Focus(FormID)

	screen.form.FocusFirst()
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
	if !deck.IsOpen() {
		t.Fatal("Up on the first agent row closed the dock")
	}
	if result.Action != nil && (result.Action.ID == "panel.close" || result.Action.ID == "paneldeck.empty") {
		t.Fatalf("Up on the first agent row emitted %s", result.Action.ID)
	}
	if host.Focused() != ActionsID {
		t.Fatalf("Up on the first agent row should cycle to buttons, focused=%q", host.Focused())
	}

	host.Focus(FormID)
	screen.form.FocusLast()
	_ = host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if host.Focused() != ActionsID {
		t.Fatalf("Down past the last field should reach buttons, focused=%q", host.Focused())
	}
	if !deck.IsOpen() {
		t.Fatal("Down onto buttons closed the dock")
	}
	_ = host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
	if host.Focused() != FormID {
		t.Fatalf("Up from buttons should return to the form, focused=%q", host.Focused())
	}
	result = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action != nil && result.Action.ID == "panel.close" {
		t.Fatal("Enter on multi-agent closed the dock")
	}
}

func TestNavRowsPaintChevronNotPrompt(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router", Model: "workspace-main"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", Connection: provider.DefaultTemplates()["openrouter"]}})
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 72, H: 16})
	buf := surface.NewCellBuffer(72, 16)
	screen.form.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	plain := bufferString(buf)
	if strings.Contains(plain, "❯") {
		t.Fatalf("session settings must not paint the chat prompt glyph:\n%s", plain)
	}
	if strings.Contains(plain, ") )") || strings.Contains(plain, "(inherited") {
		t.Fatalf("inherited detail must not use wrapping parentheses:\n%s", plain)
	}
	if !strings.Contains(plain, theme.DefaultDark().Glyphs.TreeCollapsed) {
		t.Fatalf("nav rows missing TreeCollapsed chevron:\n%s", plain)
	}
	if !strings.Contains(plain, "inherited from") {
		t.Fatalf("nav rows missing inherited detail:\n%s", plain)
	}
}

func TestRootPaintsAlignedModelThenProvider(t *testing.T) {
	settings := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default":    {Provider: "deepseek", AccountID: "work", Model: "deepseek-v4-flash"},
		"researcher": {Provider: "deepseek", AccountID: "work", Model: "deepseek-v4-flash"},
		"crafter":    {Provider: "mistral", AccountID: "craft", Model: "glm-5.1-precision"},
		"errand":     {Provider: "deepseek", AccountID: "work", Model: "deepseek-v4-flash"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.ConfigureAccounts(map[string]provider.Account{"work": {ID: "work", ProviderID: "deepseek", Label: "Work", Connection: provider.DefaultTemplates()["deepseek"]}, "craft": {ID: "craft", ProviderID: "mistral", Label: "Craft"}})
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 14})
	buf := surface.NewCellBuffer(80, 14)
	screen.form.Paint(buf, 0, 0, ui.PaintContext{})
	plain := bufferString(buf)
	if strings.Contains(plain, "Agents ─") || strings.Contains(plain, "Agents─") {
		t.Fatalf("root must not paint an Agents rule title:\n%s", plain)
	}
	if !strings.Contains(plain, "Session Settings") || strings.Contains(plain, "Session AI Settings") {
		t.Fatalf("root title must be Session Settings:\n%s", plain)
	}
	main := rowContaining(buf, "Main Agent")
	craft := rowContaining(buf, "Crafter")
	multi := rowContaining(buf, "Use sub-agents")
	if main == "" || craft == "" || multi == "" {
		t.Fatalf("missing rows:\n%s", plain)
	}
	if strings.Contains(plain, "Multi-agent") {
		t.Fatalf("label must be Use sub-agents, not hyphenated:\n%s", plain)
	}
	if strings.Index(plain, "Crafter") > strings.Index(plain, "Use sub-agents") {
		t.Fatalf("multi agent must follow the agent list:\n%s", plain)
	}
	if colOf(main, "Main Agent") != colOf(multi, "Use sub-agents") {
		t.Fatalf("multi agent label col=%d, main agent col=%d\n%s", colOf(multi, "Use sub-agents"), colOf(main, "Main Agent"), plain)
	}
	if colOf(main, "deepseek-v4-flash") != colOf(craft, "glm-5.1-precision") {
		t.Fatalf("model columns misaligned: main=%d crafter=%d\n%s\n%s", colOf(main, "deepseek-v4-flash"), colOf(craft, "glm-5.1-precision"), main, craft)
	}
	if colOf(main, "deepseek-v4-flash") > colOf(main, "Work") {
		t.Fatalf("model should precede account: %q", main)
	}
	if colOf(main, "·") != colOf(craft, "·") {
		t.Fatalf("first table dots misaligned: main=%d crafter=%d\n%s\n%s", colOf(main, "·"), colOf(craft, "·"), main, craft)
	}
	if lastColOf(main, "·") != lastColOf(multi, "·") {
		t.Fatalf("inherited dots misaligned: main=%d multi=%d\n%s\n%s", lastColOf(main, "·"), lastColOf(multi, "·"), main, multi)
	}
}

func TestRolePageUsesBreadcrumbAndAlignedValues(t *testing.T) {
	settings := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "deepseek", AccountID: "work", Model: "deepseek-v4-flash"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)

	screen.ConfigureAccounts(map[string]provider.Account{"work": {ID: "work", ProviderID: "deepseek", Label: "Work", Connection: provider.DefaultTemplates()["deepseek"]}})
	screen.openRole("default")
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(72, 12)
	buf := surface.NewCellBuffer(72, 12)
	host.Paint(buf)
	plain := bufferString(buf)
	if !strings.Contains(plain, "Session Settings · Main Agent") {
		t.Fatalf("role title must be a breadcrumb:\n%s", plain)
	}
	provider := rowContaining(buf, "Account")
	model := rowContaining(buf, "Model")
	if provider == "" || model == "" {
		t.Fatalf("missing role rows:\n%s", plain)
	}
	if colOf(provider, "Work") != colOf(model, "deepseek-v4-flash") {
		t.Fatalf("role values misaligned:\n%s\n%s", provider, model)
	}
}

func TestSessionBreadcrumbSegmentsNavigateThroughHost(t *testing.T) {
	for _, width := range []int{28, 90} {
		base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{"default": {Model: "model"}}}}
		s := New(theme.DefaultDark(), base, base, nil)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 16)
		for _, picker := range []page{modelPage, providerPage} {
			s.openRole("default")
			if picker == modelPage {
				s.openModelPicker()
			} else {
				s.openProviderPicker()
			}
			host.MarkLayout()
			host.Layout()
			host.Handle(tea.MouseClickMsg{X: rendering.VisibleWidth("Session Settings"), Y: 0, Button: tea.MouseLeft})
			if s.page != picker {
				t.Fatal("breadcrumb separator navigated as if it were a label")
			}
			parentX := rendering.VisibleWidth("Session Settings"+ui.TitleBreadcrumbSeparator) + 1
			host.Handle(tea.MouseClickMsg{X: parentX, Y: 0, Button: tea.MouseLeft})
			if s.page != rolePage || s.role != "default" {
				t.Fatalf("intermediate breadcrumb did not return to Main Agent at width %d", width)
			}
			s.formModel.SetValue(fieldContextCompaction, ui.StringValue("42"))
			hit := host.HitTest(1, 0)
			result := host.Handle(tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
			if s.page != rootPage {
				t.Fatalf("form-owned root breadcrumb did not return to session settings: hit=%s result=%+v", hit, result)
			}
			if value := s.ToSettings().SessionOverrides["default"].ContextCompactionPercent; value == nil || *value != 42 {
				t.Fatal("breadcrumb navigation dropped the staged role edit")
			}
		}
	}
}

func TestRolePageTextEditorJoinsValueColumn(t *testing.T) {
	settings := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "deepseek", AccountID: "work", Model: "deepseek-v4-flash"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)

	screen.ConfigureAccounts(map[string]provider.Account{"work": {ID: "work", ProviderID: "deepseek", Label: "Work", Connection: provider.DefaultTemplates()["deepseek"]}})
	screen.openRole("default")
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 72, H: 12})
	buf := surface.NewCellBuffer(72, 12)
	screen.form.Paint(buf, 0, 0, ui.PaintContext{})
	plain := bufferString(buf)
	// The default compaction percent renders as the value of the compact
	// single-line editor row.
	compaction := rowContaining(buf, "Summarize a chat at")
	provider := rowContaining(buf, "Account")
	if compaction == "" || provider == "" {
		t.Fatalf("missing role rows:\n%s", plain)
	}
	value := "Inherit (Auto)"
	if !strings.Contains(compaction, value) {
		t.Fatalf("compaction row missing %q:\n%s", value, compaction)
	}
	// The inheritance label starts in the same column as the Account value.
	if colOf(compaction, value) != colOf(provider, "Work") {
		t.Fatalf("compaction editor at col %d, want shared value column %d\n%s\n%s",
			colOf(compaction, value), colOf(provider, "Work"), provider, compaction)
	}
}

func TestProviderPickerHasOwnPage(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "openrouter", AccountID: "router"},
	}}}
	screen := New(theme.DefaultDark(), settings, settings, nil)

	screen.ConfigureAccounts(map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", Connection: provider.DefaultTemplates()["openrouter"]}, "openai-account": {ID: "openai-account", ProviderID: "openai", Label: "Work", Connection: provider.DefaultTemplates()["openai"]}})
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.provider.open"})
	if screen.page != providerPage {
		t.Fatalf("page=%d, want provider picker", screen.page)
	}
	if result.Cmd != nil {
		t.Fatal("provider picker should not fetch models")
	}
	if item, ok := screen.modelList.Selected(); !ok || item.ID != "router" {
		t.Fatalf("provider picker selection=%#v ok=%v", item, ok)
	}
}

func TestInheritedAccountChangeRefreshesModelPicker(t *testing.T) {
	base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {Provider: "custom", AccountID: "old", Model: "old-model"},
	}}}
	effective := cloneSettings(base)
	setCategory(&effective, "default", setting.Category{Inherit: InheritWorkspaceMarker})
	screen := New(theme.DefaultDark(), effective, base, nil)
	screen.ConfigureAccounts(map[string]provider.Account{
		"old": {ID: "old", ProviderID: "custom", Label: "Personal"},
		"new": {ID: "new", ProviderID: "custom", Label: "Work"},
	})
	screen.OpenAccountPicker("default")
	for i, item := range screen.modelList.Items() {
		if item.ID == "new" {
			screen.modelList.SelectIndex(i)
		}
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.provider.select"})
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.model.open"})
	if result.Cmd == nil {
		t.Fatal("account change did not request models")
	}
	request := result.Cmd().(FetchModelsMsg)
	if request.AccountID != "new" {
		t.Fatalf("model discovery still targets inherited account: %+v", request)
	}
	screen.ApplyModelsForAccount("custom", "new", request.Generation, []setting.ModelEntry{{ID: "work-model"}})
	if rows := screen.modelList.Items(); len(rows) != 1 || rows[0].ID != "work-model" {
		t.Fatalf("new account models not displayed: %+v", rows)
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.model.select"})
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.role.apply"})
	got := screen.ToSettings()
	if got.AccountID != "new" || got.Model != "work-model" {
		t.Fatalf("new selection not saved: account=%q model=%q", got.AccountID, got.Model)
	}
}

func TestAccountPickerHasNoTemplateRows(t *testing.T) {
	screen := New(theme.DefaultDark(), setting.Settings{}, setting.Settings{}, nil)

	screen.ConfigureAccounts(map[string]provider.Account{"work": {ID: "work", ProviderID: "custom", Label: "Work"}})
	screen.OpenAccountPicker("default")
	rows := screen.modelList.Items()
	if len(rows) != 1 || rows[0].Header || rows[0].Label != "Work" || screen.accountLabel("work") != "Work" {
		t.Fatalf("session account picker exposes templates: %+v label=%q", rows, screen.accountLabel("work"))
	}
}

func rowContaining(buf *surface.CellBuffer, want string) string {
	for y := 0; y < buf.Height(); y++ {
		var b strings.Builder
		for x := 0; x < buf.Width(); x++ {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			} else {
				b.WriteByte(' ')
			}
		}
		row := b.String()
		if strings.Contains(row, want) {
			return row
		}
	}
	return ""
}

func colOf(row, needle string) int {
	before, _, ok := strings.Cut(row, needle)
	if !ok {
		return -1
	}
	return len([]rune(before))
}

func lastColOf(row, needle string) int {
	before, _, ok := strings.CutLast(row, needle)
	if !ok {
		return -1
	}
	return len([]rune(before))
}

func bufferString(buf *surface.CellBuffer) string {
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func bufferContains(buf *surface.CellBuffer, want string) bool {
	runes := []rune(want)
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x <= buf.Width()-len(runes); x++ {
			matched := true
			for i, r := range runes {
				if buf.Get(x+i, y).Char != r {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}

// colOfPos finds the x of needle on a buffer row y using rune columns.
func colOfPos(buf *surface.CellBuffer, y int, needle string) int {
	if y < 0 || y >= buf.Height() {
		return -1
	}
	row := bufferString(buf)
	lines := strings.Split(row, "\n")
	if y >= len(lines) {
		return -1
	}
	return colOf(lines[y], needle)
}

func TestMultiAgentControlAlignsUnderModelColumn(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{
		Categories: map[string]setting.Category{
			"default": {Provider: "openrouter", Model: "stealth/ox-alpha"},
		},
	}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(theme.DefaultDark()))
	deck.Open(ui.PanelEntry{ID: "settings", Title: "Session Settings", Content: screen, Closable: true, Policy: ui.PanelInteractive, PreferredHeight: 12})
	host := ui.NewHost(theme.DefaultDark(), deck)
	host.Resize(80, 13)
	host.Layout()

	buf := surface.NewCellBuffer(80, 13)
	host.Paint(buf)

	mainY, multiY := -1, -1
	for y := 0; y < buf.Height(); y++ {
		if colOfPos(buf, y, "Main Agent") >= 0 && mainY < 0 {
			mainY = y
		}
		if colOfPos(buf, y, "Use sub-agents") >= 0 && multiY < 0 {
			multiY = y
		}
	}
	if mainY < 0 || multiY < 0 {
		t.Fatalf("missing rows: mainY=%d multiY=%d", mainY, multiY)
	}
	modelCol := colOfPos(buf, mainY, "stealth/ox-alpha")
	ctrlCol := colOfPos(buf, multiY, "‹")
	if modelCol < 0 || ctrlCol < 0 {
		t.Fatalf("model col=%d ctrl col=%d", modelCol, ctrlCol)
	}
	if modelCol != ctrlCol {
		t.Fatalf("Use sub-agents control col=%d, want model col=%d", ctrlCol, modelCol)
	}
	// The inherit text must stay in the last column (right of the control).
	inh := colOfPos(buf, multiY, "inherited from workspace")
	if inh >= 0 && inh <= modelCol {
		t.Fatalf("inherit text must be right of the model column: inh=%d model=%d", inh, modelCol)
	}
}

// The row shows the workspace LSP switch until the user changes it; an
// untouched row never pins an override on save.
func TestCodeIntelligenceRowInheritsUntilChanged(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{
		Categories: map[string]setting.Category{"default": {Provider: "openrouter", AccountID: "router", Model: "m"}},
	}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	screen.SetWorkspaceCodeIntelligence(true)
	field := screen.formModel.Field(fieldCodeIntelligence)
	if field == nil || !ui.BoolFieldValue(field) || !field.Inherited || field.InheritedFrom != "workspace" {
		t.Fatalf("code intelligence row = %#v", field)
	}
	if got := screen.ToSettings(); got.SessionCodeIntelligence != nil {
		t.Fatalf("untouched row pinned %v", *got.SessionCodeIntelligence)
	}
	screen.formModel.SetValue(fieldCodeIntelligence, ui.StringValue("off"))
	got := screen.ToSettings()
	if got.SessionCodeIntelligence == nil || *got.SessionCodeIntelligence {
		t.Fatalf("turning code intelligence off did not pin it: %v", got.SessionCodeIntelligence)
	}
	screen.ResetToWorkspace(settings)
	if got := screen.ToSettings(); got.SessionCodeIntelligence != nil {
		t.Fatal("reset kept the session override")
	}
}

// The sub-agent limit shows the workspace value until changed, then pins it.
func TestSessionSubAgentLimitInheritsUntilChanged(t *testing.T) {
	settings := setting.Settings{ProviderID: "openrouter", Agents: setting.Agents{MaxConcurrent: 6,
		Categories: map[string]setting.Category{"default": {Provider: "openrouter", AccountID: "router", Model: "m"}},
	}}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	field := screen.formModel.Field(fieldMaxSubAgents)
	if field == nil || field.Value.String() != "6" || !field.Inherited || field.Unit != "" {
		t.Fatalf("limit row = %#v", field)
	}
	if got := screen.ToSettings(); got.SessionMaxSubAgents != nil {
		t.Fatal("untouched limit pinned")
	}
	screen.formModel.SetValue(fieldMaxSubAgents, ui.StringValue("2"))
	if got := screen.ToSettings(); got.SessionMaxSubAgents == nil || *got.SessionMaxSubAgents != 2 {
		t.Fatalf("changed limit = %v", got.SessionMaxSubAgents)
	}
}

func TestSessionMemorySettingUsesSharedFormAndSavesOnlyItsOwnEdit(t *testing.T) {
	settings := setting.Settings{}
	screen := New(theme.DefaultDark(), settings, settings, nil)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(80, 18)
	host.Layout()
	if screen.ToSettings().SessionMemoryEnabled != nil {
		t.Fatal("an untouched Memory switch pinned the default")
	}
	field := screen.formModel.Field(fieldMemory)
	if field == nil || field.Label != "Memory" || !ui.BoolFieldValue(field) {
		t.Fatalf("missing default-on Memory switch: %+v", field)
	}
	screen.form.FocusField(fieldMemory)
	host.Focus(screen.form.ID())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	draft := screen.ToSettings()
	if draft.SessionMemoryEnabled == nil || *draft.SessionMemoryEnabled {
		t.Fatal("keyboard did not turn Memory off")
	}
	if len(draft.SessionEdits) != 1 || strings.Join(draft.SessionEdits[0].Path, ".") != "memory_enabled" {
		t.Fatalf("Memory save captured unrelated settings: %+v", draft.SessionEdits)
	}
	screen.SetInheritance(draft, settings, nil)
	if ui.BoolFieldValue(screen.formModel.Field(fieldMemory)) {
		t.Fatal("reopened form did not show the stored Off state")
	}
}
