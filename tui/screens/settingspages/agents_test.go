package settingspages

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestMainAgentKeepsModelDropdownAndMultiAgentToggle(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m := New(theme.DefaultDark(), setting.App{Agents: setting.Agents{Enabled: !enabled}}, nil)
		s := NewSurface(theme.DefaultDark(), m)
		m.SelectCategory(catAgents)
		host := ui.NewHost(theme.DefaultDark(), s)
		s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
		host.Resize(130, 36)
		host.Layout()
		c := s.agents
		c.begin("role/default", false)
		host.MarkLayout()
		host.Layout()
		if field := c.form.Field(fieldModel); field == nil || field.FieldState().Type != ui.FieldSelect || field.FieldState().Label != "Model" {
			t.Fatal("Main Agent lost its existing Model dropdown")
		}
		if c.draft.Field("agent-model-browse") != nil {
			t.Fatal("unrequested model-ID/browse redesign returned")
		}
		if !c.form.FocusField(fieldMultiAgent) {
			t.Fatal("Use sub-agents toggle is missing from the visible Model page")
		}
		host.Focus(AgentSettingsFormID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
		buf := surface.NewCellBuffer(130, 36)
		host.Paint(buf)
		if !strings.Contains(bufferPlain(buf), "Use sub-agents") {
			t.Fatal("Use sub-agents toggle cannot be reached and painted")
		}
		if !c.apply() || m.AppSettings().Agents.Enabled != enabled {
			t.Fatalf("Use sub-agents toggle did not save %v", enabled)
		}
		c.begin("role/default", false)
		if ui.BoolFieldValue(c.draft.Field(fieldMultiAgent)) != enabled {
			t.Fatalf("reopened Use sub-agents toggle lost %v", enabled)
		}
	}
}

func TestAgentCatalogCreatesStructuredProfilesWithoutMutatingDefaults(t *testing.T) {
	defaults := setting.App{Agents: setting.Agents{Categories: map[string]setting.Category{"default": {Instructions: "Original instructions"}}, AgentProfiles: map[string]setting.AgentProfile{"existing": {Category: "researcher", Instructions: "Keep this"}}}}
	m := New(theme.DefaultDark(), defaults, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	c := s.agents
	c.begin("", false)
	c.draft.SetValue("agent-name", ui.StringValue("review-specialist"))
	c.draft.SetValue("agent-role", ui.StringValue("researcher"))
	c.draft.SetValue("agent-description", ui.StringValue("Review correctness and tests"))
	c.draft.SetValue("agent-instructions", ui.StringValue("Inspect failure paths.\nReport actionable findings."))
	c.draft.SetValue("agent-tool-mode", ui.StringValue("Custom selection"))
	if field := c.draft.Field("agent-tool/write_file"); !field.Disabled || field.Value.Bool() {
		t.Fatal("researcher editor offered a forbidden write tool")
	}
	c.draft.SetValue("agent-tool/web_fetch", ui.BoolValue(false))
	if !c.apply() {
		t.Fatal("valid structured agent draft did not apply")
	}
	got := m.AppSettings().Agents.AgentProfiles["review-specialist"]
	if got.Category != "researcher" || !strings.Contains(got.Instructions, "failure paths") || !slices.Contains(got.DeniedTools, "web_fetch") {
		t.Fatalf("agent controls were not persisted: %+v", got)
	}
	if _, ok := defaults.Agents.AgentProfiles["review-specialist"]; ok {
		t.Fatal("editing preferences mutated the saved defaults")
	}
	c.table.SelectIndex(len(c.table.Rows()) - 1)
	remove := settingsPrompt(t, c.HandleAction(ui.EventContext{}, ui.Action{ID: "agents.remove"}))
	if remove.ID != "review-specialist" || !s.PromptRelevant(remove) {
		t.Fatal("a newly created agent could not be removed")
	}
	c.begin("role/default", false)
	c.draft.SetValue("agent-instructions", ui.StringValue("Updated system prompt"))
	c.draft.SetValue(fieldMultiAgent, ui.StringValue("on"))
	c.apply()
	if !m.AppSettings().Agents.Enabled {
		t.Fatal("Main Agent editor dropped the multi-agent control")
	}
	if defaults.Agents.Categories["default"].Instructions != "Original instructions" {
		t.Fatal("role editor mutated defaults before Save")
	}
	if m.AppSettings().Agents.Categories["default"].Instructions != "Updated system prompt" {
		t.Fatal("built-in role prompt edit was lost")
	}
}

func TestAgentRemovalKeepsCatalogAndChecksTarget(t *testing.T) {
	cfg := accountSettingsFixture()
	cfg.Agents.AgentProfiles = map[string]setting.AgentProfile{
		"review": {Category: "crafter", AllowedTools: []string{"read_file"}},
	}
	m := newTestModel(t, cfg)
	m.SelectPage(PageAgents)
	s := NewSurface(theme.DefaultDark(), m)
	c := s.agents
	c.table.SelectIndex(len(c.table.Rows()) - 1)
	paint := func() string { return bufferPlain(paintAccountSurface(t, s, 40, 18)) }
	before := paint()
	result := c.HandleAction(ui.EventContext{}, ui.Action{ID: "agents.remove"})
	if after := paint(); before != after || strings.Contains(after, "Keep agent") {
		t.Fatalf("Remove replaced the catalog actions:\n%s", after)
	}
	msg := settingsPrompt(t, result)
	if msg.ID != "review" || !s.PromptRelevant(msg) || len(m.agents.AgentProfiles) != 1 {
		t.Fatal("removal did not request a decision for review")
	}
	c.table.SelectIndex(0)
	if s.PromptRelevant(msg) || c.HandleAction(ui.EventContext{}, ui.Action{ID: "agents.remove"}).Cmd != nil {
		t.Fatal("the removal followed the selection to a built-in role")
	}
	menu := s.RowMenu(s.rowTarget("profile/review"), func(r ui.EventResult) { result = r }, nil)
	result = ui.EventResult{}
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Remove agent…" {
				item.Action()
			}
		}
	}
	msg = settingsPrompt(t, result)
	if msg.ID != "review" || !s.PromptRelevant(msg) {
		t.Fatal("row menu did not target the clicked profile")
	}
	m.agents.AgentProfiles["review"].AllowedTools[0] = "list_directory"
	if s.PromptRelevant(msg) {
		t.Fatal("a stale prompt could remove a changed profile")
	}
}

func TestAgentCatalogDraftValidationAndDiscard(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	c := s.agents
	c.begin("", false)
	c.draft.SetValue("agent-name", ui.StringValue("bad name"))
	if c.apply() {
		t.Fatal("invalid name accepted")
	}
	// Esc is cancel: the editor closes and nothing is committed.
	s.cancelSettings()
	if c.draft != nil || len(m.AppSettings().Agents.AgentProfiles) != 0 {
		t.Fatal("Esc kept or committed the agent draft")
	}
}

func TestAgentCatalogPaintsNativeTabsAndToolControls(t *testing.T) {
	for _, width := range []int{80, 130} {
		m := New(theme.DefaultDark(), setting.App{}, nil)
		s := NewSurface(theme.DefaultDark(), m)
		m.SelectCategory(catAgents)
		if painted := bufferPlain(paintAccountSurface(t, s, width, 32)); !strings.Contains(painted, "Main Agent") {
			t.Fatal("agent catalog is not painted")
		}
		s.agents.begin("role/crafter", false)
		s.agents.setPage("tools")
		painted := bufferPlain(paintAccountSurface(t, s, width, 32))
		if !strings.Contains(painted, "Instructions") || !strings.Contains(painted, "Tool Access") || !strings.Contains(painted, "Tool access") {
			t.Fatalf("native editor missing controls at width %d:\n%s", width, painted)
		}
	}
}

func TestInactiveAgentCatalogDoesNotPaintItsActions(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	firstRow, _, _ := strings.Cut(bufferPlain(paintAccountSurface(t, s, 120, 32)), "\n")
	if strings.Contains(firstRow, "Add") || strings.Contains(firstRow, "Clone") {
		t.Fatal("hidden agent catalog painted its action bar over another settings page")
	}
}

func TestAgentCatalogEditsBuiltinsAndPreservesCompleteNamedEditors(t *testing.T) {
	defaults := setting.App{Agents: setting.Agents{Categories: setting.DefaultAgentRoleCategories(), AgentProfiles: map[string]setting.AgentProfile{
		"explorer": {Category: "researcher", Description: "Read-only codebase explorer"},
	}}}
	m := New(theme.DefaultDark(), defaults, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	c := s.agents
	c.begin("role/researcher", false)
	c.draft.SetValue("agent-instructions", ui.StringValue("Customized"))
	c.draft.SetValue("agent-enabled", ui.StringValue("off"))
	c.back()
	if role := m.AppSettings().Agents.Categories["researcher"]; role.Enabled == nil || *role.Enabled || role.Instructions != "Customized" {
		t.Fatalf("role edits lost: %+v", role)
	}
	c.begin("profile/reviewer", true)
	c.draft.SetValue("agent-name", ui.StringValue("review-copy"))
	c.draft.SetValue(fieldConnection, ui.StringValue(""))
	c.draft.SetValue(fieldThinkingEffort, ui.StringValue("high"))
	c.draft.SetValue(fieldCtxWindow, ui.StringValue("64000"))
	c.draft.SetValue(fieldMaxOutput, ui.StringValue("4096"))
	c.draft.SetValue(fieldTemperature, ui.StringValue("0.3"))
	c.draft.SetValue("agent-file-ownership", ui.StringValue("pkg/a\npkg/b"))
	if !c.apply() {
		t.Fatal("cloned agent did not apply")
	}
	clone := m.AppSettings().Agents.AgentProfiles["review-copy"]
	if clone.ThinkingEffort != "high" || clone.ModelContextWindow != 64000 || clone.ModelMaxOutput != 4096 || clone.ModelTemperature == nil || *clone.ModelTemperature != 0.3 || !slices.Equal(clone.FileOwnership, []string{"pkg/a", "pkg/b"}) {
		t.Fatalf("named editor dropped supported fields: %+v", clone)
	}
	if _, ok := defaults.Agents.AgentProfiles["review-copy"]; ok {
		t.Fatal("clone mutated saved defaults")
	}
}

func TestMemoryAgentLivesInAgentCatalog(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	c := s.agents
	c.begin("role/memory", false)
	c.draft.SetValue("agent-instructions", ui.StringValue("Summarize conservatively"))
	c.draft.SetValue("agent-enabled", ui.StringValue("off"))
	c.back()
	got := m.AppSettings().Memory.MemoryCategory
	if got.Instructions != "Summarize conservatively" || got.Enabled == nil || *got.Enabled {
		t.Fatalf("memory edits were not persisted with Memory settings: %+v", got)
	}
	if out := bufferPlain(paintAccountSurface(t, s, 130, 26)); !strings.Contains(out, "Memory Agent · Off") {
		t.Fatalf("memory agent state missing from catalog: %s", out)
	}
}

func TestAgentDiscoveryPreservesSavedAndPendingCapabilities(t *testing.T) {
	for _, pending := range []bool{false, true} {
		cfg := setting.Category{AccountID: "work", Model: "vision", ModelContextWindow: 64000, ModelModalities: []string{provider.ModalityImage}}
		if pending {
			cfg.ModelContextWindow, cfg.ModelModalities = 0, nil
		}
		m := New(theme.DefaultDark(), setting.App{
			Accounts: map[string]provider.Account{"work": {ID: "work", ProviderID: "openai", Connection: provider.DefaultTemplates()["openai"]}},
			Agents:   setting.Agents{Categories: map[string]setting.Category{"default": cfg}},
		}, nil)
		s := NewSurface(theme.DefaultDark(), m)
		m.SelectCategory(catAgents)
		c := s.agents
		c.begin("role/default", false)
		if pending {
			c.draft.SetValue(fieldCtxWindow, ui.StringValue("64000"))
			c.draft.SetValue(fieldModalityPrefix+provider.ModalityImage, ui.StringValue("yes"))
		}
		m.setModelsForAccount("openai", "work", []setting.ModelEntry{{ID: "vision", ContextWindow: 128000, Modalities: []string{provider.ModalityImage, provider.ModalityPDF}}})
		if c.draft.Field(fieldCtxWindow).Value.String() != "64000" || c.draft.Field(fieldModalityPrefix+provider.ModalityPDF).Value.String() != "no" {
			t.Fatalf("discovery overwrote %v pending capability edits", pending)
		}
		pdf := c.draft.Field(fieldModalityPrefix + provider.ModalityPDF)
		if !pdf.DescriptionImportant || !strings.Contains(pdf.Description, "Inconsistent") || len(pdf.Errors) > 0 {
			t.Fatalf("explicit override disagreement did not produce a non-blocking description: %+v", pdf)
		}
		c.draft.SetValue(fieldModalityPrefix+provider.ModalityImage, ui.StringValue("no"))
		if !c.apply() {
			t.Fatal("capability warning prevented the user from applying an override")
		}
		if modalities := m.AppSettings().Agents.Categories["default"].ModelModalities; modalities == nil || len(modalities) != 0 {
			t.Fatalf("explicit all-No modalities became inherited defaults: %#v", modalities)
		}
	}
}

// The model catalog lives in the core. A catalog update therefore refetches
// every loaded account list through the core instead of re-deriving cards in
// this catalog-less shell; arriving cards populate inherited modalities
// without dirtying unedited settings or becoming explicit overrides.
func TestAgentModalitiesTrackCatalogWithoutPersistingAutomaticOverrides(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{
		Accounts: map[string]provider.Account{"work": {ID: "work", ProviderID: "openai", Label: "Work", APIKey: "test", Connection: provider.Template{ProviderURL: "https://example.test/v1", APIStandard: "openai"}}},
		Agents:   setting.Agents{Categories: map[string]setting.Category{"default": {AccountID: "work", Model: "vision"}}},
	}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	c := s.agents
	open := c.begin("role/default", false)
	image := c.draft.Field(fieldModalityPrefix + provider.ModalityImage)
	if !strings.Contains(image.Description, "unknown") {
		t.Fatal("missing metadata was presented as a verified No")
	}
	first, ok := open().(FetchModelsMsg)
	if !ok {
		t.Fatal("editor did not prefetch its account's models")
	}
	m.Update(ModelsMsg{ProviderID: first.ProviderID, AccountID: first.AccountID, Generation: first.Generation, Models: []setting.ModelEntry{{ID: "vision"}}})
	before := m.preferenceBytes()
	_, refetch := m.Update(setting.ModelCatalogUpdatedMsg{Generation: 1})
	if refetch == nil {
		t.Fatal("catalog update did not refetch the loaded account through the core")
	}
	request, ok := refetch().(FetchModelsMsg)
	if !ok || request.AccountID != "work" {
		t.Fatalf("catalog refetch = %#v, want the work account", request)
	}
	m.Update(ModelsMsg{ProviderID: request.ProviderID, AccountID: request.AccountID, Generation: request.Generation, Models: []setting.ModelEntry{{ID: "vision", ContextWindow: 128000, MaxOutput: 8192, ModalitySupport: map[string]bool{provider.ModalityImage: true}, Modalities: []string{provider.ModalityImage}}}})
	c.syncModel()
	if c.draft.AnyDirty() || !slices.Equal(m.preferenceBytes(), before) {
		t.Fatal("background metadata made unedited settings dirty")
	}
	if image.Value.String() != "yes" || !image.Inherited {
		t.Fatal("background card arrival did not populate inherited modality")
	}
	if !c.apply() || m.AppSettings().Agents.Categories["default"].ModelModalities != nil {
		t.Fatal("automatic discovery became an explicit user override")
	}
}

func TestBuiltinInstructionsEditThroughHostAndScrollbarMatchesPopup(t *testing.T) {
	for _, role := range agentRoles {
		m := New(theme.DefaultDark(), setting.App{}, nil)
		s := NewSurface(theme.DefaultDark(), m)
		m.SelectCategory(catAgents)
		host := ui.NewHost(theme.DefaultDark(), s)
		s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
		host.Resize(130, 32)
		host.Layout()
		c := s.agents
		c.begin("role/"+role.key, false)
		c.form.ToggleSection("advanced")
		host.MarkLayout()
		buf := surface.NewCellBuffer(130, 32)
		host.Paint(buf)
		track := c.formScroll.Bounds()
		if track.Empty() && role.key != "auto-review" {
			t.Fatal("fixture did not expose the editor scrollbar")
		}
		if !track.Empty() {
			if got := buf.Get(c.Bounds().X+track.X, c.Bounds().Y+track.Y).BG; !got.Equal(s.tokens.Color(ui.ColorBg)) {
				t.Fatal("agent scrollbar gutter does not match the page background")
			}
		}
		host.Focus(c.tabs.ID())
		host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
		if c.page != "instructions" {
			t.Fatal("the native Instructions tab did not switch the editor body")
		}
		if !c.form.FocusField("agent-instructions") {
			t.Fatalf("%s instructions are not editable", role.key)
		}
		host.Focus(AgentSettingsFormID)
		host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		host.Handle(tea.PasteMsg{Content: "Edited built-in instructions\nSecond line"})
		host.Paint(buf)
		plain := bufferPlain(buf)
		if !strings.Contains(plain, "Edited built-in instructions") || !strings.Contains(plain, "Purpose") || strings.Contains(plain, "[ Back ]") || strings.Contains(plain, "Save") {
			t.Fatalf("%s: expected instructions without duplicate navigation:\n%s", role.key, plain)
		}
		if !c.bar.Bounds().Empty() || c.form.Bounds().Y+c.form.Bounds().H+c.Bounds().Y != s.Bounds().H-bottomPad {
			t.Fatal("an unused footer still occupies the editor")
		}
		host.Handle(tea.MouseClickMsg{X: s.contentRect.X + 1, Y: s.topPad(), Button: tea.MouseLeft})
		if c.draft != nil {
			t.Fatal("Back did not return to the agent list")
		}
		got := m.AppSettings().Agents.Categories[role.key]
		if role.key == "memory" {
			got = m.AppSettings().Memory.MemoryCategory
		} else if role.key == "auto-review" {
			if restrictions := m.AppSettings().Safety.AutoPermission.Instructions; restrictions != "Edited built-in instructions\nSecond line" {
				t.Fatalf("auto reviewer restrictions were lost: %q", restrictions)
			}
			continue
		}
		if got.Instructions != "Edited built-in instructions\nSecond line" {
			t.Fatalf("%s edited instructions were lost: %q", role.key, got.Instructions)
		}
	}
}

// The breadcrumb names the page and the item, never "Back". Each parent
// returns to its level like the Back button and Esc. An existing agent has
// already applied its edits; an account editor discards its uncommitted
// changes.
func TestSettingsBreadcrumbNamesItemAndGoesBack(t *testing.T) {
	sep := " " + theme.DefaultDark().Glyphs.BreadcrumbSep + " "
	for _, page := range []string{"agents", "accounts"} {
		for _, dirty := range []bool{false, true} {
			m := New(theme.DefaultDark(), accountSettingsFixture(), nil)
			s := NewSurface(theme.DefaultDark(), m)
			host := ui.NewHost(theme.DefaultDark(), s)
			s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
			host.Resize(100, 32)
			host.Layout()
			switch page {
			case "agents":
				m.SelectCategory(catAgents)
				s.agents.begin("role/default", false)
				if dirty {
					s.agents.draft.SetValue("agent-instructions", ui.StringValue("Keep this draft"))
				}
			case "accounts":
				m.SelectCategory(catAccounts)
				m.selectAccount("work")
				s.openAccountEditor(false, "")
				if dirty {
					m.currentForm().SetValue(fieldAccountLabel, ui.StringValue("Keep this draft"))
				}
			}
			host.MarkLayout()
			host.Layout()
			buf := newTestBuffer(100, 32)
			host.Paint(buf)
			title := strings.Split(bufferPlain(buf), "\n")[s.topPad()]
			want := map[string]string{"agents": "Agents" + sep + "Main Agent", "accounts": "Accounts" + sep + "Work"}[page]
			if !strings.Contains(title, want) || strings.Contains(title, "Back") {
				t.Fatalf("%s breadcrumb %q, want %q", page, strings.TrimSpace(title), want)
			}
			result := host.Handle(tea.MouseClickMsg{X: s.contentRect.X + 1, Y: s.topPad(), Button: tea.MouseLeft})
			if !result.Handled {
				t.Fatalf("%s breadcrumb did not handle its visible parent segment", page)
			}
			if s.agents.draft != nil || m.accountEditor != nil {
				t.Fatalf("%s breadcrumb did not return to the catalog (dirty=%v)", page, dirty)
			}
			if applied := m.AppSettings().Agents.Categories["default"].Instructions == "Keep this draft"; page == "agents" && applied != dirty {
				t.Fatalf("agent edit applied=%v after Back, want %v", applied, dirty)
			}
			if m.accounts["work"].Label == "Keep this draft" {
				t.Fatal("account breadcrumb applied the discarded edit")
			}
		}
	}
	// Folding options does not add another breadcrumb level.
	m := New(theme.DefaultDark(), accountSettingsFixture(), nil)
	s := NewSurface(theme.DefaultDark(), m)
	host := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(100, 32)
	m.SelectCategory(catAccounts)
	m.selectAccount("work")
	s.openAccountEditor(false, "")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: ui.ActionToggleSection, Payload: "advanced"})
	host.MarkLayout()
	host.Layout()
	buf := newTestBuffer(100, 32)
	host.Paint(buf)
	if title := strings.Split(bufferPlain(buf), "\n")[s.topPad()]; !strings.Contains(title, "Accounts"+sep+"Work") || strings.Contains(title, "Advanced") || s.form.Field(accountFieldAuthType) == nil {
		t.Fatalf("account breadcrumb %q", strings.TrimSpace(title))
	}
	host.Handle(tea.MouseClickMsg{X: s.contentRect.X + 1, Y: s.topPad(), Button: tea.MouseLeft})
	if m.accountEditor != nil {
		t.Fatal("the Accounts crumb did not leave the editor")
	}
}
