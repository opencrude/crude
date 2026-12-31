package viewmodel

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// agentHeaderMenu captures a selection, not the current composer. A delayed
// catalog, menu action or settings receipt cannot target a replacement tab.
type agentHeaderMenu struct {
	node                 *agentstate.Node
	owner                *workspace.Session
	generation, revision uint64
	access               string
	editable             bool
	identity             conversation.TurnIdentity
	anchor               ui.Rect
	menu                 *ui.ContextMenuState
	usage                *statuscenter.UsageSummary
	refresh              func() // brings an open menu of live readings up to date
}

func (m *App) agentAccess(id string) string {
	if m.ws.YoloForAgent(id) {
		return "Full Access"
	}
	mode := m.ws.ReviewOverrideForAgent(id)
	if owner := m.ws.SessionForAgent(id); mode == "" && owner != nil && owner.Settings != nil {
		mode = owner.Settings.Effective.Safety.AutoPermission.Enabled
	}
	if mode == "on" {
		return "Auto Review"
	}
	return "Manual"
}

// Keep the same shield and ink on the closed selector and the menu rows.
// A plain terminal uses the mode name without a private-use glyph.
func accessAppearance(mode string) (ui.ActionIcon, ui.SemanticColor) {
	switch mode {
	case "Manual":
		return ui.ActionIcon{Nerd: "\U000f099d"}, ui.ColorMuted // shield-lock
	case "Auto Review":
		return ui.ActionIcon{Nerd: "\U000f0565"}, ui.ColorAccent2 // shield-check
	case "Full Access":
		return ui.ActionIcon{Nerd: "\U000f099e"}, ui.ColorError // shield-off
	default:
		return ui.ActionIcon{}, ui.ColorMuted
	}
}

// Keep the producing identity for accounting, but edit the next request.
func nextConnection(node *agentstate.Node, identity conversation.TurnIdentity) conversation.TurnIdentity {
	if pending := node.PendingConnection; node.Parent != nil && pending.ModelID != "" {
		identity.AccountID, identity.ModelID, identity.ThinkingEffort = pending.AccountID, pending.ModelID, pending.ThinkingEffort
	}
	return identity
}

func canChooseConnection(node *agentstate.Node) bool {
	if node.Parent == nil || node.IsActive() && !node.IsCompleted() && !node.State.Cancelling {
		return true
	}
	_, parked := node.State.ActionableRecovery()
	return parked
}

func (m *App) agentSelectors(node *agentstate.Node, target string, identity conversation.TurnIdentity) []shellheader.Segment {
	id := node.ID
	owner := m.ws.SessionForAgent(id)
	var segments []shellheader.Segment
	// The model is the one persistent dropdown cue in the connection group.
	// Account, effort, access and usage keep their separate native buttons.
	choice := func(action, label, value string) shellheader.Segment {
		selector := shellheader.Segment{Text: value, Role: ui.ColorMuted, Tooltip: label + ": " + value, Action: action, TargetID: target, Priority: 2}
		switch action {
		case shellheader.EffortAction:
			if value == "∞ Persistent" {
				selector.Short = "∞"
				selector.Role = ui.ColorAccent
				selector.Priority = -1
			}
		case shellheader.AccountAction:
			selector.Short = label
		case shellheader.ModelAction:
			arrow := " " + ui.DropdownChevron(m.rootHost.Tokens())
			selector.Text += arrow
			selector.Short = label + arrow
		}
		return selector
	}
	if m.drivenAgent(id) {
		// The one mark of an agent that an outside app drives over MCP.
		segments = append(segments, shellheader.Segment{Text: ui.DrivenIcon.Prefix(m.rootHost.Tokens().NerdFont(), "MCP"), Role: ui.ColorAccent,
			Tooltip: "An app drives this agent over MCP", Action: "agent.details", TargetID: target, Priority: -1})
	}
	live := owner != nil && owner.Settings != nil && m.activeAgentTabID() == id
	if live {
		mode := m.agentAccess(id)
		access := choice(shellheader.AccessAction, "Session access", mode)
		icon, tone := accessAppearance(mode)
		access.Text = icon.Prefix(m.rootHost.Tokens().NerdFont(), access.Text)
		access.Role, access.Priority = tone, -2
		switch mode {
		case "Full Access":
			access.Short = "! Full"
		case "Auto Review":
			access.Short = "Auto"
		default:
			access.Short = "Ask"
		}
		segments = m.skillSegments(id, target, owner.Settings.Effective.SessionDisabledCapabilities, append(segments, access))
	}
	if !live || !canChooseConnection(node) {
		// Retained output has an author, but no next request to configure.
		return append(segments,
			shellheader.Segment{Text: m.ws.AccountName(identity.AccountID), Role: ui.ColorMuted, Action: "agent.details", TargetID: target, Priority: 4},
			shellheader.Segment{Text: modelWithEffort(identity), Role: ui.ColorMuted, Action: "agent.details", TargetID: target, Priority: 4})
	}
	identity = nextConnection(node, identity)
	effort := effortName(identity.ThinkingEffort)
	if node.Parent == nil && persistentSelected(owner, identity) {
		effort = "∞ Persistent"
	}
	name := firstNonempty(m.ws.AccountName(identity.AccountID), "Account")
	model := firstNonempty(identity.ModelID, "Model")
	if speed := m.speedForAgent(id); speed.Tier != "" && speed.State == setting.SpeedSupported {
		model += " " + speed.Tier
	}
	return append(segments,
		choice(shellheader.AccountAction, "Account", name),
		choice(shellheader.ModelAction, "Model", model),
		choice(shellheader.EffortAction, "Reasoning effort", effort))
}

func (c *agentHeaderMenu) current(m *App) bool {
	id := c.node.ID
	if c.generation != m.workspaces.switchGen.Load() || m.activeAgentTabID() != id ||
		m.ws.AgentMgr().Node(id) != c.node || m.ws.SessionForAgent(id) != c.owner {
		return false
	}
	// A menu of readings follows new requests; selection menus are bound to
	// the exact configuration the user saw when they opened the dropdown.
	return c.refresh != nil || c.owner.SettingsRevision() == c.revision && m.agentAccess(id) == c.access &&
		canChooseConnection(c.node) == c.editable &&
		nextConnection(c.node, m.ws.AgentModelIdentity(id)) == c.identity
}

func (m *App) openAgentSelector(msg shellheader.ActionMsg) tea.Cmd {
	id := m.activeAgentTabID()
	if id == "" || msg.TargetID != "agent:"+id {
		return nil
	}
	node, owner := m.ws.AgentMgr().Node(id), m.ws.SessionForAgent(id)
	if node == nil || owner == nil || owner != m.ActiveSession || owner.Settings == nil && msg.Action != shellheader.UsageAction && msg.Action != shellheader.CostAction {
		return nil
	}
	c := &agentHeaderMenu{
		node: node, owner: owner, generation: m.workspaces.switchGen.Load(), revision: owner.SettingsRevision(),
		identity: nextConnection(node, m.ws.AgentModelIdentity(id)), access: m.agentAccess(id),
		editable: canChooseConnection(node), anchor: m.headerActionRect(msg.Action),
	}
	if c.anchor.Empty() {
		c.anchor = m.headerActionRect(shellheader.AgentAction)
	}
	if c.anchor.Empty() {
		c.anchor = m.headerActionRect(shellheader.AccessAction)
	}
	return c.open(m, msg.Action, c.identity.AccountID)
}

func (c *agentHeaderMenu) open(m *App, action, account string) tea.Cmd {
	if !c.current(m) || !c.editable && (action == shellheader.AccountAction || action == shellheader.ModelAction || action == shellheader.EffortAction) {
		return nil
	}
	var menu *ui.ContextMenuState
	switch action {
	case shellheader.UsageAction:
		usage := c.readUsage(m)
		if usage.Requests == 0 && !usage.ContextUsed.Known {
			return nil
		}
		c.usage, c.refresh = &usage, func() { c.refreshUsage(m) }
		menu = &ui.ContextMenuState{Title: "Agent usage", Sections: c.usageSections(m, usage)}
	case shellheader.CostAction:
		if m.familyUsage(c.node).Requests == 0 {
			return nil
		}
		menu = c.costMenu(m)
	case persistentAction:
		return c.persistent(m, account)
	case sessionSkills:
		return m.openCapabilityPickerTab(captypes.KindSkill, "")
	case sessionServers:
		return m.openCapabilityPickerTab(captypes.KindMCP, "")
	case shellheader.AccessAction:
		menu = c.accessMenu(m)
	case shellheader.AccountAction:
		menu = c.accounts(m)
	case shellheader.ModelAction:
		if account == "" {
			return c.open(m, shellheader.AccountAction, "")
		}
		return c.models(m, account)
	case shellheader.EffortAction:
		menu = c.efforts(m)
	case shellheader.AgentAction:
		icon, _ := accessAppearance(c.access)
		nerd := m.rootHost.Tokens().NerdFont()
		access := ui.ContextMenuItem{Label: "Session access", Detail: c.access, Mark: icon.ForFont(nerd), Action: c.follow(m, shellheader.AccessAction, account)}
		if !nerd {
			access.Mark, access.Detail = "", icon.Prefix(nerd, c.access)
		}
		items := []ui.ContextMenuItem{access}
		if c.editable {
			items = append(items, c.connectionItems(m)...)
		}
		if usage := c.readUsage(m); usage.Requests > 0 || usage.ContextUsed.Known {
			items = append(items, ui.ContextMenuItem{Label: "Agent usage", Mark: c.mark(m, "\uf200"), Action: c.follow(m, shellheader.UsageAction, account)})
		}
		if usage := m.familyUsage(c.node); usage.Requests > 0 && rendering.HasUsageCost(usage.Cost) {
			items = append(items, ui.ContextMenuItem{Label: "Session cost", Mark: c.mark(m, "\uf155"), Detail: rendering.FormatUsageCost(usage.Cost), Action: c.follow(m, shellheader.CostAction, account)})
		}
		items = append(items, c.toolItems(m)...)
		menu = ui.QuickMenu("Agent", items...)
		if m.phoneChrome() {
			// The app bar has one menu for a chat; reading comes first.
			menu.Sections = append([]ui.ContextMenuSection{m.chatReadingSection(nerd)}, menu.Sections...)
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "Agent details", Mark: c.mark(m, "\uf05a"), Action: c.details(m)}}})
	default:
		return nil
	}
	return c.show(m, menu, nil)
}

func (c *agentHeaderMenu) follow(m *App, action, account string) func() {
	return func() { m.menus.command = c.open(m, action, account) }
}

func (c *agentHeaderMenu) details(m *App) func() {
	return func() {
		if c.current(m) {
			m.menus.command = m.showAgentDetails(c.node.ID)
		}
	}
}

// mark is the picture of a row in the agent's menu. Every row has one, so that
// the labels start in one column. Without the icon font none has.
func (c *agentHeaderMenu) mark(m *App, nerd string) string {
	return ui.ActionIcon{Nerd: nerd}.ForFont(m.rootHost.Tokens().NerdFont())
}

func (c *agentHeaderMenu) toolItems(m *App) []ui.ContextMenuItem {
	nerd := m.rootHost.Tokens().NerdFont()
	return []ui.ContextMenuItem{
		{Label: "Session skills", Mark: settingsui.PageSkills.Icon(nerd), Action: c.follow(m, sessionSkills, "")},
		{Label: "Session MCP servers", Mark: settingsui.PageMCP.Icon(nerd), Action: c.follow(m, sessionServers, "")},
	}
}

func (c *agentHeaderMenu) connectionItems(m *App) []ui.ContextMenuItem {
	return []ui.ContextMenuItem{
		{Label: "Account", Mark: c.mark(m, ui.PersonIcon.Nerd), Detail: m.ws.AccountName(c.identity.AccountID), Action: c.follow(m, shellheader.AccountAction, c.identity.AccountID)},
		{Label: "Model", Mark: c.mark(m, "\uf2db"), Detail: c.identity.ModelID, Action: c.follow(m, shellheader.ModelAction, c.identity.AccountID)},
		{Label: "Reasoning effort", Mark: c.mark(m, ui.ReasoningIcon.Nerd), Detail: firstNonempty(c.identity.ThinkingEffort, "Default"), Action: c.follow(m, shellheader.EffortAction, c.identity.AccountID)},
	}
}

func (c *agentHeaderMenu) show(m *App, menu *ui.ContextMenuState, cancel context.CancelFunc) tea.Cmd {
	c.menu = menu
	menu.OnClose = func() {
		if cancel != nil {
			cancel()
		}
		if m.agents.headerMenu == c && c.menu == menu {
			m.agents.headerMenu = nil
		}
	}
	cmd := m.openMenuFor(c.anchor, menu)
	if m.LastContextMenu == menu {
		m.agents.headerMenu = c
	} else if cancel != nil {
		cancel()
	}
	return cmd
}

const fullAccessOverlay ui.OverlayID = "session-full-access"

func (c *agentHeaderMenu) confirmFullAccess(m *App) {
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Session access", Question: "Enable Full Access for this session?",
		Detail:   "Allow commands and edits without asking. This includes requests waiting for approval. Hard blocks and restore safeguards still apply.",
		Severity: ui.ConfirmPromptWarning, Width: min(60, m.width-2), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Enable Full Access", ActionID: ui.ConfirmActionYes},
			{Label: "Cancel", ActionID: ui.ConfirmActionNo},
		},
	})
	m.openOneShotConfirm(fullAccessOverlay, frame, func(index int) tea.Cmd {
		if index == 0 && c.current(m) {
			m.setAgentYolo(c.node.ID, true)
		}
		return nil
	})
}

func (c *agentHeaderMenu) accessMenu(m *App) *ui.ContextMenuState {
	id := c.node.ID
	current := c.access
	choose := func(label, detail, mode string) ui.ContextMenuItem {
		icon, tone := accessAppearance(label)
		return ui.ContextMenuItem{Label: label, Detail: detail, Checked: current == label,
			Mark: icon.ForFont(m.rootHost.Tokens().NerdFont()), MarkTone: tone, Action: func() {
				if !c.current(m) {
					return
				}
				if deck := m.activeSessionDeck(); deck != nil && deck.decisionAgentID != "" {
					m.focusPendingDeck()
					return
				}
				if mode == "full" {
					if current != "Full Access" {
						c.confirmFullAccess(m)
					}
					return
				}
				m.menus.command = c.review(m, mode)
			}}
	}
	menu := ui.QuickMenu("Session access",
		choose("Manual", "Ask me", "off"),
		choose("Auto Review", "Ask reviewer", "on"),
		choose("Full Access", "YOLO", "full"))
	menu.Sections[0].SectionLabel = "Session access"
	options := c.toolItems(m)
	if m.ws.ReviewOverrideForAgent(id) != "" {
		options = append(options, choose("Use workspace setting", "", ""))
	}
	options = append(options, ui.ContextMenuItem{Label: "Auto Review settings…", Mark: c.mark(m, "\uf013"), Action: func() {
		if c.current(m) {
			m.menus.command = m.openApplicationAgent("role/auto-review")
		}
	}})
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: options})
	if c.editable && m.headerActionRect(shellheader.AgentAction).Empty() && m.headerActionRect(shellheader.ModelAction).Empty() {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: c.connectionItems(m)})
	}
	return menu
}

func (c *agentHeaderMenu) accounts(m *App) *ui.ContextMenuState {
	accounts := m.ws.AllAccounts()
	items := make([]ui.ContextMenuItem, 0, len(accounts))
	for id, a := range accounts {
		name := setting.AccountName(accounts, id)
		// The connection says more only when the account has another name.
		connection := ""
		if !strings.EqualFold(a.Connection.Name, name) {
			connection = rendering.SanitizeForTerminal(a.Connection.Name)
		}
		tokens := m.rootHost.Tokens()
		mark := tokens.AgentLogo(settingsui.AccountAgent(a))
		if mark == "" && tokens.NerdFont() {
			mark = activityAgents.Icon(true)
		}
		items = append(items, ui.ContextMenuItem{ID: id, Label: name, Mark: mark, Detail: connection, SearchText: a.ProviderID, Checked: id == c.identity.AccountID, Action: c.follow(m, shellheader.ModelAction, id)})
	}
	slices.SortFunc(items, func(a, b ui.ContextMenuItem) int {
		if order := cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No accounts", Disabled: true})
	}
	commands := []ui.ContextMenuItem{{Label: "Manage accounts…", Action: m.openApplicationAccounts}}
	if c.node.Parent == nil {
		override := c.owner.Settings.Overrides[rootChoiceKey(c.owner)]
		if override.AccountID != "" || override.Model != "" {
			commands = append([]ui.ContextMenuItem{{Label: "Use default connection", Action: func() {
				if c.current(m) {
					m.menus.command = m.editRootChoice(c.owner, func(o *setting.Category) { o.AccountID, o.Model, o.PersistentFor = "", "", "" }, nil)
				}
			}}}, commands...)
		}
	}
	return &ui.ContextMenuState{Title: "Account", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{{Searchable: true, Items: items}, {Items: commands}}}
}

// effortName is the reasoning effort as a person reads it.
func effortName(level string) string {
	switch level {
	case "", "default":
		return "Default"
	case "xhigh":
		return "Extra high"
	}
	return strings.ToUpper(level[:1]) + level[1:]
}

func (c *agentHeaderMenu) efforts(m *App) *ui.ContextMenuState {
	current := c.identity.ThinkingEffort
	if c.node.Parent == nil {
		current = c.owner.Settings.Overrides[rootChoiceKey(c.owner)].ThinkingEffort
	}
	enabled := c.node.Parent == nil && persistentSelected(c.owner, c.identity)
	items := make([]ui.ContextMenuItem, 0, len(conversation.ThinkingLevels)+2)
	if c.node.Parent == nil {
		items = append(items, ui.ContextMenuItem{Label: "Persistent", Mark: "∞", Checked: enabled, Action: c.follow(m, persistentAction, c.identity.AccountID)})
	}
	for _, level := range append([]string{""}, conversation.ThinkingLevels...) {
		label, detail := effortName(level), ""
		if level == "" && current == "" && c.identity.ThinkingEffort != "" {
			detail = effortName(c.identity.ThinkingEffort)
		}
		items = append(items, ui.ContextMenuItem{Label: label, Detail: detail, Checked: !enabled && level == current, Action: func() {
			if !c.current(m) {
				return
			}
			if c.node.Parent != nil {
				m.menus.command = c.child(m, conversation.TurnIdentity{ThinkingEffort: firstNonempty(level, "default")})
				return
			}
			m.menus.command = m.editRootChoice(c.owner, func(o *setting.Category) { o.ThinkingEffort, o.PersistentFor = level, "" }, nil)
		}})
	}
	menu := ui.QuickMenu("Reasoning effort", items...)
	menu.Sections[0].SectionLabel = "Reasoning effort"
	return menu
}

// The account and model are one route. Until the user chooses the second
// half, even a failed catalog request or Escape leaves the old route intact.
func (c *agentHeaderMenu) models(m *App, account string) tea.Cmd {
	a, ok := m.ws.AllAccounts()[account]
	if !ok {
		return c.open(m, shellheader.AccountAction, "")
	}
	name := m.ws.AccountName(account)
	menu := &ui.ContextMenuState{Title: "Model", SearchPlaceholder: "Find a model", Sections: []ui.ContextMenuSection{
		{SectionLabel: name, Searchable: true, Items: []ui.ContextMenuItem{{Label: "Loading models…", Disabled: true}}},
		{Items: []ui.ContextMenuItem{{Label: "Enter model ID…", Action: func() { c.enterModel(m, account, name) }}, {Label: "Agent details", Action: c.details(m)}}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	open := c.show(m, menu, cancel)
	fetch := m.ws.PrepareAccountModels(a.ProviderID, account, "", "")
	return tea.Batch(open, m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		models, err := fetch(ctx)
		if ctx.Err() != nil {
			return nil
		}
		return headerModelsMsg{target: c, menu: menu, account: account, models: models, err: err}
	}))
}

type headerModelsMsg struct {
	target     *agentHeaderMenu
	menu       *ui.ContextMenuState
	account    string
	models     []setting.ModelEntry
	persistent bool
	err        error
}

func (m *App) applyHeaderModels(msg headerModelsMsg) {
	c, menu := msg.target, msg.menu
	if c == nil || c != m.agents.headerMenu || menu != m.LastContextMenu || !c.current(m) {
		return
	}
	if msg.persistent {
		m.applyPersistentModels(msg)
		return
	}
	items := make([]ui.ContextMenuItem, 0, len(msg.models))
	for _, option := range ui.ModelOptions(msg.models) {
		if option.ID == "" {
			continue
		}
		model, account := option.ID, msg.account
		item := option.ModelMenuItem()
		item.Checked = account == c.identity.AccountID && model == c.identity.ModelID
		item.Action = func() { m.menus.command = c.selectModel(m, account, model) }
		items = append(items, item)
	}
	if len(items) == 0 {
		label := "No models found"
		if msg.err != nil {
			label = "Cannot load models"
		}
		items = append(items, ui.ContextMenuItem{Label: label, Disabled: true}, ui.ContextMenuItem{Label: "Try again", Action: c.follow(m, shellheader.ModelAction, msg.account)})
	}
	menu.Sections[0].Items = items
	m.refreshHeaderMenu(menu)
}

// Keep the filter, scroll position and control identity when live readings
// or a provider catalog arrive after the dropdown opens.
func (m *App) refreshHeaderMenu(menu *ui.ContextMenuState) {
	st, fw, frame := m.contextMenuLevel(0)
	if frame == nil || menu != st {
		return
	}
	ui.SyncContextMenuCursor(frame, menu)
	menu.Build()
	ui.RefreshContextMenu(frame)
	w, h := frame.Measure(m.width, m.height)
	if menu.Searchable() {
		h = ui.SearchableContextMenuHeight(frame, m.height-m.chromeBottomRows()-m.shellTopRow())
		if ui.ContextMenuQuery(frame) == "" {
			// Reveal the current model even when it is below the first page.
			// A filter entered during discovery owns its own selection instead.
			menu.Cursor = 0
			for i := range menu.FlatItems {
				section, index, _ := menu.FlatItemAt(i)
				if menu.Sections[section].Items[index].Checked {
					menu.Cursor = i
					break
				}
			}
			ui.ApplyContextMenuCursor(frame, menu)
		}
	}
	if m.placeMenuSheet(menu, fw, frame) {
		return
	}
	w, h = m.contextMenuSize(w, h)
	fw.SetSize(w, h)
	if place := m.menus.placeRoot; place != nil {
		fw.SetPosition(place(w, h))
	}
}

func (c *agentHeaderMenu) enterModel(m *App, account, name string) {
	if !c.current(m) {
		return
	}
	prompt := ui.NewTextPromptState(ui.TextPromptGeneric, "Model for "+name, "Model ID", "")
	prompt.HumanOnly, prompt.SubmitLabel = true, "Use model"
	prompt.SubmitCommand = func(value string) (tea.Cmd, error) {
		value = strings.TrimSpace(value)
		if value == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, usertext.InputError("Enter a model ID on one line.")
		}
		if !c.current(m) {
			return nil, usertext.InputError("The agent changed. Open the model menu again.")
		}
		return c.selectModel(m, account, value), nil
	}
	m.mountTextPrompt(prompt)
}

func (c *agentHeaderMenu) selectModel(m *App, account, model string) tea.Cmd {
	if !c.current(m) {
		return nil
	}
	if c.node.Parent != nil {
		return c.child(m, conversation.TurnIdentity{AccountID: account, ModelID: model})
	}
	return m.editRootChoice(c.owner, func(o *setting.Category) {
		if account != c.identity.AccountID {
			o.AccountID = account
		}
		o.Model, o.Inherit, o.PersistentFor = model, "", ""
	}, func(setting.Settings) string { return "Model: " + rendering.TruncateLine(model, 40) })
}

type agentChoiceMsg struct {
	target *agentHeaderMenu
	err    error
}

func (c *agentHeaderMenu) review(m *App, mode string) tea.Cmd {
	return c.submit(m, m.ws.PrepareAgentReview(c.node.ID, c.owner.SessionID, mode))
}

func (c *agentHeaderMenu) child(m *App, choice conversation.TurnIdentity) tea.Cmd {
	choice.Generation = c.identity.Generation
	return c.submit(m, m.ws.PrepareChildConnection(c.node.ID, c.owner.SessionID, choice))
}

func (c *agentHeaderMenu) submit(m *App, run func(context.Context) error) tea.Cmd {
	if run == nil {
		m.Feedback.NotifyError("The agent changed. Open the menu again.")
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg { return agentChoiceMsg{target: c, err: run(ctx)} })
}

func (m *App) applyAgentChoice(msg agentChoiceMsg) {
	c := msg.target
	if c.generation != m.workspaces.switchGen.Load() || m.ws.SessionForAgent(c.node.ID) != c.owner {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not change agent settings", msg.err)
		return
	}
	m.openNextAgentPrompt()
	m.forceFrame()
}
