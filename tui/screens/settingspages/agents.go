package settingspages

import (
	"crude/text/textsearch"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

const agentCatalogID ui.ComponentID = "settings/agents"
const AgentSettingsFormID ui.ComponentID = "settings/agents/form"

// ShowMainAgentForAccount offers a newly saved account in the Main Agent draft.
// Neither opening this editor nor fetching its models applies or saves a role.
func (s *WorkspaceSettingsSurface) ShowMainAgentForAccount(accountID string) tea.Cmd {
	if _, exists := s.model.accounts[accountID]; !exists || s.agents.dirty() {
		return nil
	}
	cmd := s.ShowMainAgent()
	c := s.agents
	if c.draft == nil || c.draft.Field(fieldConnection).Value.String() == accountID {
		return cmd
	}
	c.seeding = true
	c.draft.SetValue(fieldConnection, ui.StringValue(accountID))
	c.seeding = false
	c.syncModel()
	return c.model.prefetchModels(catAgents)
}

// ShowErrandSetup continues first AI setup from Main Agent to Errand's model.
// Like ShowMainAgentForAccount, it opens the editor without applying or
// saving a role, and it never replaces an agent draft with unsaved edits.
func (s *WorkspaceSettingsSurface) ShowErrandSetup() tea.Cmd {
	if s.agents.dirty() {
		return nil
	}
	return s.ShowAgentPage("role/"+setting.ErrandRoleID, "model")
}

// errandModelHelp explains the Errand model choice where the user makes it.
const errandModelHelp = "Errand does background work. A fast, low-cost model is a good choice. Enter fetches the list."

var agentIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

type agentCatalog struct {
	ui.Base
	owner                  *WorkspaceSettingsSurface
	model                  *Model
	filter                 *agentCatalogFilter
	searchRule             *ui.ProgressRule
	toolFilter             *ui.FilterField
	capabilitySeen         uint64
	table                  *ui.Table
	tabs                   *ui.Tabs
	form                   *ui.Form
	bar                    *ui.ActionBar
	more                   *ui.ActionBar
	stackActions           bool
	listScroll, formScroll *ui.ScrollbarControl
	draft                  *ui.FormModel
	seeding, changing      bool
	toolPage               *ui.FormModel
	base                   setting.Category
	profile                setting.AgentProfile
	roleIndex              int
	id, page, notice       string
	record                 string        // stable collection key while editing
	modelsPending          bool          // fetch only when a model tab is shown
	pageShown              *ui.FormModel // the page's own form while its tab is open
}

func newAgentCatalog(owner *WorkspaceSettingsSurface) *agentCatalog {
	t := owner.tokens
	c := &agentCatalog{Base: ui.NewBase(owner.controlID(agentCatalogID)), owner: owner, model: owner.model, roleIndex: -1, page: "model"}
	c.filter = &agentCatalogFilter{FilterField: ui.NewFilterField(owner.controlID("settings/agents/search"), t), owner: c}
	c.filter.SetPlaceholder("Search agents and roles")
	c.filter.SetPrompt(ui.SearchGlyphEnd(t))
	c.filter.SetPromptPlacement(ui.PromptEnd)
	c.searchRule = ui.NewProgressRule(owner.controlID("settings/agents/search-rule"), t)
	c.searchRule.SetSurfaceBackground(pageSurface)
	c.toolFilter = ui.NewFilterField(owner.controlID("settings/agents/tool-search"), t)
	c.toolFilter.SetPlaceholder("Search built-in tools, MCP and skills")
	c.toolFilter.SetPrompt(ui.SearchGlyphEnd(t))
	c.toolFilter.SetPromptPlacement(ui.PromptEnd)
	c.toolFilter.SetSubmitAction("agents.tool-search.enter")
	c.toolFilter.OnChanged(func(string) {
		if c.draft != nil && c.page == "tools" {
			c.setPage("tools")
		}
	})
	c.table = ui.NewTable(owner.controlID("settings/agents/table"), t)
	c.table.SetActivateAction("agents.edit")
	c.table.SetShowHeader(true)
	c.table.SetRowActions(rowMenuAction)
	c.table.SetColumnGap(2)
	c.tabs = ui.NewTabs(owner.controlID("settings/agents/tabs"), t)
	c.tabs.SetItems([]ui.TabItem{{ID: "model", Label: "Model"}, {ID: "instructions", Label: "Instructions"}, {ID: "tools", Label: "Tool Access"}}, "model")
	c.form = newSettingsForm(owner.controlID(AgentSettingsFormID), t)
	c.bar = ui.NewActionBar(owner.controlID("settings/agents/actions"), t)
	c.bar.SetAlignEnd(false)
	c.more = ui.NewActionBar(owner.controlID("settings/agents/more-actions"), t)
	c.more.SetAlignEnd(false)
	c.more.SetExitActions("agents.more.forward", "agents.more.backward")
	c.listScroll = ui.NewScrollbarControl(owner.controlID("settings/agents/scroll"), c.table.Scroll(), t)
	c.formScroll = ui.NewScrollbarControl(owner.controlID("settings/agents/form-scroll"), c.form.Scroll(), t)
	onPage(c.table, c.tabs, c.bar, c.more, c.listScroll, c.formScroll)
	c.refreshRows()
	return c
}

func (c *agentCatalog) syncModel() {
	if c.model != c.owner.model {
		c.model = c.owner.model
		c.draft = nil
		c.toolPage = nil
		c.refreshRows()
	}
	c.openPinned()
	if c.page == rolePageTab && c.pageShown != nil && c.pageShown != c.pageForm() {
		c.setPage(rolePageTab)
	}
	if c.draft != nil {
		if c.capabilitySeen != c.model.capabilityRevision {
			c.syncCapabilityFields()
			c.refreshToolLimits()
			if c.page == "tools" {
				c.syncToolPage()
			}
			c.capabilitySeen = c.model.capabilityRevision
		}
		// Refresh model results in place without closing an open picker.
		for _, field := range c.draft.Fields() {
			if control := c.form.Field(field.ID); control != nil {
				control.Sync()
			}
		}
		c.form.Layout(ui.LayoutContext{}, c.form.Bounds())
	}
}

// refreshRows lists every agent with the account and model it runs on: the
// question people ask the Agents list. A choice an agent inherits names the
// agent it follows; a named agent shows its role.
func (c *agentCatalog) refreshRows() {
	if c.model == nil {
		return
	}
	var rows []ui.TableRow
	query := c.filter.Value()
	match := textsearch.CompileFilter(query)
	for _, entry := range c.model.agentEntries() {
		if roleHasPage(entry.id) {
			continue
		}
		name := entry.name
		if entry.role != "" {
			name += " · " + entry.role
		}
		account, model := c.model.accountText(entry.conn), modelText(entry.conn)
		if !match.MatchRow(name, account, model, entry.description) {
			continue
		}
		// A narrow list drops the agent that a choice comes from.
		shortAccount, shortModel := setting.AccountName(c.model.accounts, entry.conn.account), entry.conn.model
		if from := entry.conn.accountFrom; from != "" && from == entry.conn.modelFrom {
			// The row names the agent it follows once.
			if c.owner.finger {
				account, model = "Same as "+from, entry.conn.model
			} else {
				account = shortAccount
			}
		}
		nameRole := ui.ColorFg
		if !entry.enabled {
			name += " · Off"
			nameRole = ui.ColorMuted
		}
		rows = append(rows, ui.TableRow{ID: entry.id, Cells: []ui.TableCell{{Text: name, Role: nameRole}, {Text: account, Short: shortAccount, Role: ui.ColorMuted}, {Text: model, Short: shortModel, Role: ui.ColorMuted}}})
	}
	c.table.SetRows(rows)
	c.rebuildBar()
}

func (c *agentCatalog) rebuildBar() {
	var buttons []ui.ActionBarButton
	if c.draft != nil && c.autoApply() {
		// Existing agents save in place. Navigation belongs to the header.
		c.bar.SetBounds(ui.Rect{})
	} else if c.draft != nil {
		buttons = []ui.ActionBarButton{{Label: "Add agent", Action: "agents.add.confirm", Variant: ui.VariantPrimary, Enabled: true}, {Label: "Cancel", Action: "agents.back", Enabled: true}}
	} else {
		row, ok := c.table.Selected()
		ok = ok && c.table.Marks().Count() == 0
		buttons = []ui.ActionBarButton{{Label: "Add", Action: "agents.add", Variant: ui.VariantPrimary, Enabled: true}, {Label: "Edit", Action: "agents.edit", Enabled: ok}, {Label: "Clone", Action: "agents.duplicate", Enabled: ok}, {Label: "Remove", Action: "agents.remove", Variant: ui.VariantDanger, Enabled: ok && strings.HasPrefix(row.ID, "profile/") || c.markedProfiles()}}
	}
	if c.owner.finger && c.draft == nil {
		// The others act on a row; its menu has them.
		buttons = buttons[:1]
		buttons[0].Label = "Add agent"
	}
	c.stackActions = c.draft == nil && c.Bounds().W > 0 && c.barWidth(buttons) > c.Bounds().W
	if c.stackActions {
		c.bar.SetButtons(buttons[:3]...)
		c.more.SetButtons(buttons[3:]...)
	} else {
		c.bar.SetButtons(buttons...)
		c.more.SetButtons()
	}
}

// markedProfiles reports a selection that includes a reusable agent.
// Built-in roles cannot be removed and stay as they are.
func (c *agentCatalog) markedProfiles() bool {
	for _, row := range c.table.MarkedRows() {
		if strings.HasPrefix(row.ID, "profile/") {
			return true
		}
	}
	return false
}

func (c *agentCatalog) barWidth(buttons []ui.ActionBarButton) int {
	width := 0
	for i, button := range buttons {
		if i > 0 {
			width += c.owner.tokens.ButtonGap()
		}
		width += rendering.VisibleWidth(button.Label) + 4
	}
	return width
}

// begin opens the editor for one agent and returns the model prefetch that
// fills its capability rows.
func (c *agentCatalog) begin(key string, duplicate bool) tea.Cmd {
	if c.draft != nil && key != "" && key == c.owner.Record() && !duplicate {
		return nil
	}
	c.open(key, duplicate)
	c.owner.focusID(c.form.ID())
	c.form.FocusFirst()
	return c.loadModels()
}

// open fills the editor without the focus.
func (c *agentCatalog) open(key string, duplicate bool) {
	c.toolPage = nil
	c.roleIndex = -1
	c.record = key
	c.id = ""
	c.base = setting.Category{}
	c.profile = setting.AgentProfile{Category: "crafter"}
	settings := c.model.AppSettings().Agents
	for _, role := range agentRoles {
		if key == "role/"+role.key {
			c.roleIndex = role.index
			c.id = role.key
			c.base = settings.Categories[role.key]
			switch role.key {
			case "memory":
				c.base = c.model.memoryAgent
			case "auto-review":
				auto := c.model.autoReviewer
				enabled := auto.Enabled == "on"
				c.base = setting.Category{Enabled: &enabled, AccountID: auto.AccountID, Provider: auto.Provider, Model: auto.Model,
					Description: "Reviews eligible root and child permission requests", Instructions: auto.Instructions}
			}
			c.profile.Category = role.key
		}
	}
	if after, ok := strings.CutPrefix(key, "profile/"); ok {
		c.id = after
		c.profile = settings.AgentProfiles[c.id]
		p := c.profile
		c.base = setting.Category{
			Enabled: p.Enabled, AccountID: p.AccountID, Model: p.Model, Description: p.Description, Instructions: p.Instructions,
			ThinkingEffort: p.ThinkingEffort, ModelContextWindow: p.ModelContextWindow, ModelMaxOutput: p.ModelMaxOutput,
			ModelModalities: p.ModelModalities, ModelTemperature: p.ModelTemperature, ModelTopP: p.ModelTopP,
			AllowedTools: p.AllowedTools, DeniedTools: p.DeniedTools, SkillModes: p.SkillModes,
			ContextCompactionPercent: p.ContextCompactionPercent, ContextRetentionTokens: p.ContextRetentionTokens, ServiceTier: p.ServiceTier,
		}
	}
	if duplicate {
		c.record = ""
		c.id = ""
		c.roleIndex = -1
		if c.profile.Category == "default" {
			c.profile.Category = "crafter"
		}
	}
	if c.roleIndex == catAutoReviewPolicy {
		c.model.autoReviewer = autoPermissionFromForm(c.model.autoReviewer, c.model.categories[catAutoReviewPolicy].Form)
	}
	c.draft = c.model.roleForm(c.roleIndex, c.base)
	if c.roleIndex < 0 {
		c.draft.Field(fieldServiceTier).Options[0].Label = "Role"
		name := ui.TextFieldState("agent-name", "Name", c.id, "Stable name used when delegating to this agent.")
		name.Disabled = c.id != ""
		name.Validator = func(value ui.FieldValue) []string {
			id := strings.TrimSpace(value.String())
			if !agentIDPattern.MatchString(id) {
				return []string{"Use 1-48 lowercase letters, digits, dashes or underscores; start with a letter."}
			}
			if _, exists := c.model.agents.AgentProfiles[id]; exists && id != c.id {
				return []string{"An agent already uses this name."}
			}
			return nil
		}
		fields := []*ui.FieldState{name, ui.SelectFieldState("agent-role", "Role", c.profile.Category, []ui.FormOption{{ID: "researcher", Label: "Researcher", Detail: "Read and investigate"}, {ID: "crafter", Label: "Crafter", Detail: "Implement and test"}, {ID: "errand", Label: "Errand", Detail: "Focused mechanical work"}}, "Role rules remain a hard limit on tool access.")}
		for _, field := range c.draft.Fields() {
			fields = append(fields, field)
			if field.ID == fieldMaxOutput {
				fields = append(fields, ui.BoolFieldState("agent-inherit-modalities", "Use role attachments", c.profile.ModelModalities == nil, "Use the file types that the role accepts."))
			}
		}
		ownership := ui.TextAreaFieldState("agent-file-ownership", "File ownership", strings.Join(c.profile.FileOwnership, "\n"), "Exclusive paths, one per line.")
		ownership.Rows = 3
		fields = append(fields, ownership)
		c.draft = formModel(fields...)
	}
	// The on/off switch is the first row: it decides whether the rest matters.
	if c.roleIndex != catMain {
		enabled := c.base.Enabled == nil || *c.base.Enabled
		help := "Allow new runs of this agent."
		switch c.roleIndex {
		case catMemory:
			help = "Off stops recall, learning and tidying. Saved memories stay."
		case catAutoReviewPolicy:
			help = "Review permission requests with this agent. When it is off, Crude asks you."
		}
		c.draft = formModel(append([]*ui.FieldState{ui.BoolFieldState("agent-enabled", "Enabled", enabled, help)}, c.draft.Fields()...)...)
	}
	mode := "Role defaults"
	if len(c.base.AllowedTools) > 0 || len(c.base.DeniedTools) > 0 {
		mode = "Custom selection"
	}
	if c.roleIndex != catAutoReviewPolicy {
		c.draft.AddField(ui.SelectFieldState("agent-tool-mode", "Tool access", mode, []ui.FormOption{{ID: "Role defaults", Label: "Inherit role"}, {ID: "Custom selection", Label: "Custom"}}, "Choose the available tools."))
		c.syncCapabilityFields()
	}
	c.model.categories[catAgents].Form = c.draft
	c.model.draftParent = c.parentKind()
	c.model.syncAgentConnection(catAgents)
	c.model.syncSuggestionConnection()
	c.model.syncRecallConnection()
	c.draft.OnChanged(c.fieldChanged)
	if c.roleIndex != catAutoReviewPolicy {
		c.model.autofillCapabilities(catAgents)
	}
	c.notice = ""
	c.toolFilter.SetValue("")
	c.refreshToolLimits()
	c.setPage("model")
	c.rebuildBar()
	c.modelsPending = true
}

func (c *agentCatalog) loadModels() tea.Cmd {
	if !c.modelsPending || c.draft == nil || (c.page != "model" && c.page != "suggestions") {
		return nil
	}
	c.modelsPending = false
	if c.roleIndex == catErrand || c.roleIndex == catMemory {
		return tea.Batch(c.model.prefetchModels(catAgents), c.model.syncSecondaryAccount())
	}
	return c.model.prefetchModels(catAgents)
}

// parentKind names whose account and model the open agent uses while its
// own are empty.
func (c *agentCatalog) parentKind() string {
	switch {
	case c.roleIndex < 0:
		return parentRole
	case c.roleIndex == catMemory:
		return parentErrand
	case c.roleIndex == catAutoReviewPolicy:
		return parentErrandSaved
	case c.roleIndex == catMain:
		return parentNone
	case c.roleIndex == catErrand:
		return parentMainErrand
	}
	return parentMain
}

func (c *agentCatalog) fieldChanged(id string) {
	nested := c.changing
	c.changing = true
	defer func() { c.changing = nested }()
	if id == "agent-role" {
		c.model.syncAgentConnection(catAgents)
	}
	if id == fieldConnection || id == fieldModel || id == fieldSuggestAccount {
		defer c.model.syncSuggestionConnection()
	}
	if id == fieldRecallAccount {
		c.draft.SetValue(fieldRecallModel, ui.StringValue(""))
	}
	if id == fieldConnection || id == fieldModel || id == fieldRecallAccount {
		defer c.model.syncRecallConnection()
	}
	if strings.HasPrefix(id, fieldModalityPrefix) {
		c.draft.SetValue("agent-inherit-modalities", ui.StringValue("off"))
	}
	if id == "agent-inherit-modalities" {
		inherit := ui.BoolFieldValue(c.draft.Field(id))
		for _, modality := range provider.KnownModalities() {
			if field := c.draft.Field(fieldModalityPrefix + modality); field != nil {
				field.Inherited = inherit
			}
		}
		c.model.autofillCapabilities(catAgents)
	}
	c.model.handleFieldChanged(catAgents, id)
	if c.roleIndex == catAutoReviewPolicy {
		validateAutoReviewPolicyForm(c.draft)
	}
	if id == "agent-tool-mode" || id == "agent-role" {
		c.refreshToolLimits()
	}
	// An existing agent applies each valid change at once; the page saves it.
	if !nested && !c.seeding && c.autoApply() && c.commit(false) {
		c.draft.Commit()
		c.model.changed(typedField(c.draft.Field(id)))
	}
}

// autoApply reports an editor for an existing agent or role. A new or cloned
// agent waits for Add agent, because it needs a valid name first.
func (c *agentCatalog) autoApply() bool { return c.draft != nil && c.id != "" }

func (c *agentCatalog) refreshToolLimits() {
	if c.roleIndex == catMemory || c.roleIndex == catAutoReviewPolicy {
		return // Neither background agent has a tool execution path.
	}
	c.refreshCapabilityLimits()
}

func (c *agentCatalog) setPage(page string) {
	thirdLabel := "Tool Access"
	if c.roleIndex == catAutoReviewPolicy {
		thirdLabel = "Review"
	}
	items := []ui.TabItem{{ID: "model", Label: "Model"}, {ID: "instructions", Label: "Instructions"}, {ID: "tools", Label: thirdLabel}}
	if c.roleIndex == catErrand {
		items = append(items, ui.TabItem{ID: "suggestions", Label: "Suggestions"})
	}
	if c.roleIndex == catMemory {
		items = items[:2] // it has no tools
	}
	if own, ok := c.pinned(); ok && own.tab != "" {
		items = append([]ui.TabItem{{ID: rolePageTab, Label: own.tab}}, items...)
	}
	c.tabs.SetItems(items, page)
	page = c.tabs.ActiveID()
	c.page, c.pageShown = page, nil
	if page == rolePageTab {
		c.pageShown = c.pageForm()
		c.form.SetForm(c.pageShown, "", "")
		c.form.Scroll().ScrollTo(0)
		return
	}
	if page == "tools" && c.roleIndex != catAutoReviewPolicy {
		c.syncToolPage()
		c.form.Scroll().ScrollTo(0)
		return
	}
	var fields []*ui.FieldState
	for _, field := range c.draft.Fields() {
		id := field.ID
		owner := "model"
		switch {
		case id == "agent-instructions" || id == "agent-description":
			owner = "instructions"
		case c.roleIndex == catAutoReviewPolicy && strings.HasPrefix(id, "auto-permission-"),
			strings.HasPrefix(id, "agent-tool"), strings.HasPrefix(id, "agent-skill"),
			strings.HasPrefix(id, "agent-access"), id == "agent-file-ownership":
			owner = "tools"
		case suggestionField(id):
			owner = "suggestions"
		case id == "agent" && c.roleIndex != catMemory:
			continue // The Model tab already names these fields.
		}
		if page == owner {
			fields = append(fields, field)
		}
	}
	c.form.SetForm(c.draft.View(fields...), "", "")
	c.form.Scroll().ScrollTo(0)
}

func (c *agentCatalog) dirty() bool {
	if c.draft == nil {
		return false
	}
	for _, field := range c.draft.Fields() {
		if !field.Disabled && !field.Value.Equal(field.Initial) {
			return true
		}
	}
	return false
}

// back is the editor's Back and Esc. An existing agent has already applied
// its valid changes; a new agent is discarded.
func (c *agentCatalog) back() ui.EventResult {
	if _, ok := c.pinned(); ok {
		return ui.EventResult{} // the page is the editor: Back leaves the page
	}
	c.closeDraft()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

func (c *agentCatalog) clearDraft() {
	c.draft, c.toolPage, c.pageShown = nil, nil, nil
	c.record, c.notice = "", ""
	c.modelsPending = false
	c.form.SetForm(nil, "", "")
	c.model.categories[catAgents].Form = formModel()
	c.refreshRows()
}

func (c *agentCatalog) closeDraft() {
	record := c.record
	c.clearDraft()
	// A history or setup link can open a different agent than the selected row.
	for i, row := range c.table.Rows() {
		if row.ID == record {
			c.table.SelectIndex(i)
			break
		}
	}
	c.owner.focusID(c.table.ID())
}

// apply adds a new agent: it applies the draft, closes the editor and saves.
func (c *agentCatalog) apply() bool {
	if !c.commit(true) {
		return false
	}
	c.closeDraft()
	c.model.changed(false)
	return true
}

// commit writes a valid draft into the page's settings. reveal moves focus to
// the first invalid value; automatic commits leave focus where it is and let
// the field show its own error.
func (c *agentCatalog) commit(reveal bool) bool {
	c.draft.ValidateAll()
	if c.roleIndex == catAutoReviewPolicy {
		validateAutoReviewPolicyForm(c.draft)
	}
	for _, field := range c.draft.Fields() {
		if field.HasErrors() {
			page := "model"
			if field.ID == "agent-instructions" || field.ID == "agent-description" {
				page = "instructions"
			} else if c.roleIndex == catAutoReviewPolicy && strings.HasPrefix(field.ID, "auto-permission-") {
				page = "tools"
			} else if suggestionField(field.ID) {
				page = "suggestions"
			}
			c.revealInvalid(reveal, page, field.ID)
			return false
		}
	}
	if c.roleIndex == catAutoReviewPolicy {
		enabled := ui.BoolFieldValue(c.draft.Field("agent-enabled"))
		accountID := c.draft.Field(fieldConnection).Value.String()
		model := c.draft.Field(fieldModel).Value.String()
		resolvedAccount, resolvedModel := c.model.effectiveConnection(catAgents)
		if enabled && (resolvedAccount == "" || resolvedModel == "" || c.model.accounts[resolvedAccount].ID == "") {
			fieldID := fieldConnection
			if c.model.accounts[resolvedAccount].ID != "" {
				fieldID = fieldModel
			}
			c.draft.Field(fieldID).Errors = []string{"Set up Errand or choose a connection for Auto Review."}
			c.revealInvalid(reveal, "model", fieldID)
			return false
		}
		c.model.validateAutoReviewFormat(c.draft, resolvedAccount)
		if c.draft.Field(fieldAutoPermFormat).HasErrors() {
			c.revealInvalid(reveal, "tools", fieldAutoPermFormat)
			return false
		}
		auto := c.model.autoReviewer
		auto.Enabled = onOff(enabled)
		auto.AccountID = accountID
		auto.Provider = c.model.accounts[accountID].ProviderID
		auto.Model = model
		auto.Instructions = strings.TrimSpace(c.draft.Field("agent-instructions").Value.String())
		auto = autoPermissionFromForm(auto, c.draft)
		c.model.autoReviewer = auto
		c.model.categories[catAutoReviewPolicy].Form = c.model.buildAutoReviewPolicyForm(auto)
		c.model.bindForm(catAutoReviewPolicy)
		return true
	}
	if c.roleIndex == catErrand {
		if id, problem := validateSuggestionsForm(c.draft); id != "" {
			c.draft.Field(id).Errors = []string{problem}
			c.revealInvalid(reveal, "suggestions", id)
			return false
		}
		c.model.agents.Suggestions = suggestionsFromForm(c.draft, c.model.agents.Suggestions)
	}
	cfg := c.prospectiveCategory()
	if c.roleIndex >= 0 {
		if c.roleIndex == catMemory {
			if id, problem := c.model.validateRecall(c.draft); id != "" {
				c.draft.Field(id).Errors = []string{problem}
				c.revealInvalid(reveal, "model", id)
				return false
			}
			c.model.memoryRecall = recallFromForm(c.draft, c.model.memoryRecall)
			c.model.memoryAgent = cfg
			c.base = cfg
			return true
		}
		if c.roleIndex == catMain {
			c.model.agents.Enabled = ui.BoolFieldValue(c.draft.Field(fieldMultiAgent))
			if field := c.draft.Field(fieldMaxSubAgents); field != nil {
				c.model.agents.MaxConcurrent = optionalIntValue(field)
			}
			if shell, ok := agentShellChoice(c.draft); ok {
				c.model.agents.Shell = shell
			}
			if field := c.draft.Field(fieldMaxWait); field != nil {
				c.model.agents.MaxWaitMinutes = optionalIntValue(field)
			}
			if choice, ok := workMessagesChoice(c.draft); ok {
				c.model.agents.WorkMessages = choice
			}
		}
		if c.model.agents.Categories == nil {
			c.model.agents.Categories = map[string]setting.Category{}
		}
		c.model.agents.Categories[c.id] = cfg
		c.model.categories[c.roleIndex].Form = c.model.buildAgentForm(cfg, c.roleIndex == catMain)
		c.model.bindForm(c.roleIndex)
	} else {
		p := c.prospectiveProfile(cfg)
		if c.model.agents.AgentProfiles == nil {
			c.model.agents.AgentProfiles = map[string]setting.AgentProfile{}
		}
		c.model.agents.AgentProfiles[strings.TrimSpace(c.draft.Field("agent-name").Value.String())] = p
		c.profile = p
	}
	c.base = cfg
	return true
}

// revealInvalid shows an explicit commit's first invalid value.
func (c *agentCatalog) revealInvalid(reveal bool, page, fieldID string) {
	if !reveal {
		return
	}
	c.setPage(page)
	c.form.FocusField(fieldID)
	c.owner.focusID(c.form.ID())
}

// prospectiveCategory is the pure collector shared by Apply and control admission.
// It includes every page, not just the currently mounted fields.
func (c *agentCatalog) toolsDirty() bool {
	for _, field := range c.draft.Fields() {
		if (field.ID == "agent-tool-mode" || strings.HasPrefix(field.ID, "agent-tool/")) && !field.Value.Equal(field.Initial) {
			return true
		}
	}
	return false
}

func (c *agentCatalog) prospectiveCategory() setting.Category {
	cfg := c.model.agentCategoryFromForm(c.draft, c.base)
	cfg.Inherit = ""
	if c.roleIndex == catMain {
		cfg.Enabled = nil
	} else {
		field := c.draft.Field("agent-enabled")
		if !field.Value.Equal(field.Initial) {
			enabled := ui.BoolFieldValue(field)
			cfg.Enabled = &enabled
		}
	}
	if field := c.draft.Field("agent-tool-mode"); field.Value.String() == "Role defaults" {
		if !field.Value.Equal(field.Initial) {
			cfg.AllowedTools = nil
			cfg.DeniedTools = nil
		}
	} else if c.toolsDirty() {
		cfg.AllowedTools = nil
		cfg.DeniedTools = nil
		for _, field := range c.draft.Fields() {
			if !strings.HasPrefix(field.ID, "agent-tool/") {
				continue
			}
			name := strings.TrimPrefix(field.ID, "agent-tool/")
			if field.Value.Bool() {
				cfg.AllowedTools = append(cfg.AllowedTools, name)
			} else {
				cfg.DeniedTools = append(cfg.DeniedTools, name)
			}
		}
	}
	cfg.SkillModes = c.selectedSkillModes()
	if len(cfg.SkillModes) == 0 {
		cfg.SkillModes = nil
	}
	return cfg
}

func (c *agentCatalog) prospectiveProfile(cfg setting.Category) setting.AgentProfile {
	p := c.profile
	p.Category = c.draft.Field("agent-role").Value.String()
	p.Enabled = cfg.Enabled
	p.AccountID = cfg.AccountID
	p.Model = cfg.Model
	p.Description = cfg.Description
	p.Instructions = cfg.Instructions
	p.AllowedTools = cfg.AllowedTools
	p.DeniedTools = cfg.DeniedTools
	p.SkillModes = cfg.SkillModes
	p.ContextCompactionPercent = cfg.ContextCompactionPercent
	p.ContextRetentionTokens = cfg.ContextRetentionTokens
	p.ThinkingEffort = cfg.ThinkingEffort
	p.ServiceTier = cfg.ServiceTier
	p.ModelContextWindow = cfg.ModelContextWindow
	p.ModelMaxOutput = cfg.ModelMaxOutput
	if ui.BoolFieldValue(c.draft.Field("agent-inherit-modalities")) {
		p.ModelModalities = nil
	} else {
		p.ModelModalities = append(make([]string, 0, len(cfg.ModelModalities)), cfg.ModelModalities...)
	}
	p.ModelTemperature = cfg.ModelTemperature
	p.ModelTopP = cfg.ModelTopP
	p.FileOwnership = strings.Fields(c.draft.Field("agent-file-ownership").Value.String())
	return p
}

func (c *agentCatalog) Children() []ui.Component {
	children := []ui.Component{c.filter, c.searchRule, c.toolFilter, c.table, c.tabs, c.form}
	if !c.Bounds().Empty() {
		children = append(children, c.bar)
		if c.stackActions {
			children = append(children, c.more)
		}
		if c.draft != nil && c.formScroll.Needed() {
			children = append(children, c.formScroll)
		} else if c.draft == nil && c.listScroll.Needed() {
			children = append(children, c.listScroll)
		}
	}
	return children
}
func (c *agentCatalog) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}
func (c *agentCatalog) Layout(ctx ui.LayoutContext, r ui.Rect) {
	c.SetBounds(r)
	w, h := r.W, r.H
	c.rebuildBar()
	if r.Empty() {
		for _, child := range c.Children() {
			child.Layout(ctx, ui.Rect{})
		}
		c.more.Layout(ctx, ui.Rect{})
		return
	}
	if c.owner.finger {
		c.layoutPhone(ctx, r)
		return
	}
	if c.draft != nil {
		c.filter.Layout(ctx, ui.Rect{})
		c.searchRule.Layout(ctx, ui.Rect{})
		c.table.Layout(ctx, ui.Rect{})
		c.listScroll.Layout(ctx, ui.Rect{})
		c.tabs.Layout(ctx, ui.Rect{Y: 0, W: w, H: ui.StripHeight})
		c.toolFilter.Layout(ctx, ui.Rect{})
		formY := ui.StripHeight + 1
		if c.page == "tools" && c.roleIndex != catMemory && c.roleIndex != catAutoReviewPolicy {
			c.toolFilter.Layout(ctx, ui.Rect{Y: ui.StripHeight, W: w, H: 1})
			formY = ui.StripHeight + 2
		}
		// The decision bar, notices and field help live in the shared
		// settings footer; the form owns the whole body below the tabs.
		formH := max(1, h-formY)
		c.form.Layout(ctx, ui.Rect{Y: formY, W: max(1, w-2), H: formH})
		// Register only the painted stroke so the reserved gutter column
		// between the form and the bar stays inert for pointer input.
		c.formScroll.Layout(ctx, ui.Rect{X: w - ui.ScrollbarWidth, Y: formY, W: ui.ScrollbarWidth, H: formH})
		if !c.formScroll.Needed() {
			c.formScroll.Layout(ctx, ui.Rect{})
		}
		c.more.Layout(ctx, ui.Rect{})
	} else {
		c.toolFilter.Layout(ctx, ui.Rect{})
		c.tabs.Layout(ctx, ui.Rect{})
		c.form.Layout(ctx, ui.Rect{})
		c.formScroll.Layout(ctx, ui.Rect{})
		c.filter.Layout(ctx, ui.Rect{Y: 0, W: w, H: 1})
		c.searchRule.Layout(ctx, ui.Rect{Y: 1, W: w, H: 1})
		// Keep names intact on phones. The focused agent's account and
		// model stay available below the list and in the editor.
		cols := []ui.TableColumn{{ID: "name", Label: "Agent"}}
		if w >= 52 {
			cols = []ui.TableColumn{{ID: "name", Label: "Agent"}, {ID: "account", Label: "Account"}, {ID: "model", Label: "Model"}}
		}
		if len(c.table.Columns()) != len(cols) {
			c.table.SetColumns(cols)
		}
		firstAction := h - 1
		if c.stackActions {
			firstAction--
		}
		roomy := firstAction >= leastListRows
		if !roomy { // a low page keeps its rows; their menu has the actions
			firstAction = h + footerGap
		}
		tableBottom := firstAction - footerGap
		if c.collectionSummary() != "" {
			tableBottom--
		}
		// The table spans the search width unless it needs the scrollbar,
		// like every other Settings collection.
		tableH := max(0, tableBottom-2)
		tableW := w
		if c.listScroll.NeededForViewport(tableH - 1) {
			tableW = max(1, w-2)
		}
		c.table.Layout(ctx, ui.Rect{Y: 2, W: tableW, H: tableH})
		c.listScroll.Layout(ctx, ui.Rect{X: w - ui.ScrollbarWidth, Y: 3, W: ui.ScrollbarWidth, H: max(0, tableH-1)})
		if !c.listScroll.Needed() {
			c.listScroll.Layout(ctx, ui.Rect{})
		}
		if !roomy {
			c.bar.Layout(ctx, ui.Rect{})
			c.more.Layout(ctx, ui.Rect{})
			return
		}
		c.bar.Layout(ctx, ui.Rect{Y: firstAction, W: w, H: 1})
		if c.stackActions {
			c.more.Layout(ctx, ui.Rect{Y: h - 1, W: w, H: 1})
		} else {
			c.more.Layout(ctx, ui.Rect{})
		}
	}
}
func (c *agentCatalog) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := c.Bounds()
	if r.Empty() || c.draft != nil {
		return
	}
	if text, y := c.collectionSummary(), c.bar.Bounds().Y-footerGap-1; text != "" && y >= c.table.Bounds().Y {
		buf.WriteString(ox+r.X, oy+r.Y+y, rendering.TruncateVisual(text, r.W, "…"), c.owner.tokens.Color(ui.ColorMuted), c.owner.tokens.Color(pageSurface), 0)
	}
}

func (c *agentCatalog) collectionSummary() string {
	if c.notice != "" {
		return c.notice
	}
	if len(c.table.Columns()) == 1 {
		if row, ok := c.table.Selected(); ok && len(row.Cells) >= 3 {
			if row.Cells[1].Text == "Not chosen" {
				return "Choose an account in Edit."
			}
			return row.Cells[1].Text + " · " + row.Cells[2].Text
		}
	}
	return ""
}
func (c *agentCatalog) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if c.owner != nil && c.owner.model != nil && c.owner.model.locked() {
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && c.draft != nil {
		return c.back()
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		c.focusAfterForm()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
	}
	return ui.EventResult{}
}
func (c *agentCatalog) focusAfterForm() {
	if c.bar.Empty() {
		c.owner.focusID(c.tabs.ID())
		return
	}
	c.owner.focusID(c.bar.ID())
}

func (c *agentCatalog) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if c.owner != nil && c.owner.model != nil && c.owner.model.locked() {
		return ui.EventResult{Handled: true}
	}
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	row, _ := c.table.Selected()
	switch action.ID {
	case rowMenuAction:
		if row, ok := action.Payload.(ui.TableRow); ok {
			return c.owner.requestRowMenu(row.ID)
		}
		return ui.EventResult{Handled: true}
	case "agents.tool-search.enter":
		c.owner.focusID(c.form.ID())
		c.form.FocusFirst()
	case "form.changed":
		if c.draft != nil {
			switch action.Payload {
			case fieldConnection:
				result.Cmd = c.model.prefetchModels(catAgents)
				if c.roleIndex == catErrand {
					result.Cmd = tea.Batch(result.Cmd, c.model.syncSecondaryAccount())
				}
			case fieldSuggestAccount, fieldRecallAccount:
				result.Cmd = c.model.syncSecondaryAccount()
			}
			c.form.RevealHiddenError()
		}
	case "agents.add":
		result.Cmd = c.begin("", false)
	case "agents.edit":
		if row.ID != "" {
			result.Cmd = c.begin(row.ID, false)
		}
	case "agents.duplicate":
		if row.ID != "" {
			result.Cmd = c.begin(row.ID, true)
		}
	case "agents.back":
		return c.back()
	case "form.cancel":
		return c.back()
	case "agents.add.confirm":
		// Add agent applies the new agent; the page saves it at once.
		if c.draft != nil && !c.autoApply() {
			c.apply()
		}
	case "agents.remove":
		if c.draft == nil && c.markedProfiles() {
			return c.owner.reviewAgentRows(c.table.MarkedRows())
		}
		if id, ok := strings.CutPrefix(row.ID, "profile/"); ok && c.draft == nil && c.table.Marks().Count() == 0 {
			return c.owner.requestPrompt(PromptMsg{Kind: PromptRemoveAgent, ID: id})
		}
	case "tabs.activate", "tabs.enter":
		if c.draft != nil {
			page, _ := action.Payload.(string)
			c.setPage(page)
			result.Cmd = c.loadModels()
			// Enter and a click both hand the keyboard to the page itself.
			if action.ID == "tabs.enter" || c.tabs.ActivatedByPointer() {
				c.form.FocusFirst()
				c.owner.focusID(c.form.ID())
			}
		}
	case "form.select.open":
		id, _ := action.Payload.(string)
		if id == fieldSuggestModel || id == fieldRecallModel {
			if f := c.draft.Field(id); f != nil && !f.Loading {
				result.Cmd = c.model.syncSecondaryAccount()
			}
		} else {
			result.Cmd = c.model.OpenSelect(id)
		}
	case "form.exit.forward":
		c.focusAfterForm()
	case "form.exit.backward":
		c.owner.focusID(c.tabs.ID())
	case "actionbar.exit.forward", "actionbar.exit.backward":
		if c.draft != nil && action.ID == "actionbar.exit.forward" {
			c.owner.focusAfterDetail()
		} else if c.draft != nil {
			c.owner.focusID(c.tabs.ID())
		} else if c.stackActions && action.ID == "actionbar.exit.forward" {
			c.owner.focusID(c.more.ID())
		} else {
			c.owner.FocusActions()
		}
	case "agents.more.backward":
		c.owner.focusID(c.bar.ID())
	case "agents.more.forward":
		c.owner.FocusActions()
	default:
		return ui.EventResult{}
	}
	return result
}
func (c *agentCatalog) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Agents"}
}

func (c *agentCatalog) SetTokens(tokens *ui.TokenSet) {
	c.filter.SetTokens(tokens)
	c.searchRule.SetTokens(tokens)
	c.toolFilter.SetTokens(tokens)
	c.table.SetTokens(tokens)
	c.tabs.SetTokens(tokens)
	c.form.SetTokens(tokens)
	c.bar.SetTokens(tokens)
	c.more.SetTokens(tokens)
	c.listScroll.SetTokens(tokens)
	c.formScroll.SetTokens(tokens)
}

type agentCatalogFilter struct {
	*ui.FilterField
	owner *agentCatalog
}

func (f *agentCatalogFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && (evt.Key.Code == tea.KeyDown || evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeyTab) {
		f.owner.owner.focusID(f.owner.table.ID())
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus}
	}
	before := f.Value()
	result := f.FilterField.Handle(ctx, evt)
	if before != f.Value() {
		f.owner.refreshRows()
		f.owner.table.ResetResults()
		f.owner.rebuildBar()
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return result
}
