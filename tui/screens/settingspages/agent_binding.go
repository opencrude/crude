package settingspages

import (
	"slices"
	"strconv"
	"strings"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
)

// Agent editors whose empty Account and Model use another agent's choice.
// The kind is fixed by the editor, never guessed from its fields.
const (
	parentNone        = ""             // Main Agent; Memory ranking has its own account
	parentMain        = "main"         // Researcher and Crafter follow Main Agent
	parentMainErrand  = "main-errand"  // Errand follows Main Agent, with the ChatGPT default
	parentRole        = "role"         // a named agent follows its role
	parentErrand      = "errand"       // Memory Agent follows Errand as Errand runs
	parentErrandSaved = "errand-saved" // Auto Review uses only Errand's own saved choice
)

// agentParent is the agent whose account and model an editor uses while its
// own Account and Model are empty.
type agentParent struct {
	name, account, model string
	// sameAccount is true for background jobs: the parent's model follows
	// only while the job uses the parent's account (types.InheritAgentModel).
	sameAccount bool
	// codexRole is the background role of the edited agent. While it has no
	// model, it uses its ChatGPT default (setting.CodexRoleModel) on a
	// ChatGPT account: its own, else the parent's, else mainAccount. With
	// codexFirst the default comes before the parent's model (Errand, Auto
	// Review); otherwise only when the parent supplies no model (Memory Agent
	// follows Errand, which already has its default).
	codexRole   string
	codexFirst  bool
	mainAccount string
	accounts    map[string]provider.Account
}

// modelFor is the model the edited agent uses on account while it has no
// model of its own, and the source that the editor names for it.
func (p *agentParent) modelFor(account string) (string, string) {
	if p == nil {
		return "", ""
	}
	if p.codexFirst {
		if model := p.codexModel(account); model != "" {
			return model, setting.CodexRoleDefaultName
		}
	}
	if p.model != "" && (!p.sameAccount || account == p.account) {
		return p.model, p.name
	}
	if model := p.codexModel(account); model != "" {
		return model, setting.CodexRoleDefaultName
	}
	return "", ""
}

// codexModel is the ChatGPT default of the edited agent on account.
func (p *agentParent) codexModel(account string) string {
	if p == nil || p.codexRole == "" {
		return ""
	}
	if account == "" {
		account = p.mainAccount
	}
	return setting.CodexRoleModel(p.codexRole, p.accounts[account])
}

func (m *Model) agentParent(kind string, form *ui.FormModel) *agentParent {
	role := "crafter"
	if kind == parentRole {
		if field := form.Field("agent-role"); field != nil && field.Value.String() != "" {
			role = field.Value.String()
		}
	}
	return m.parentFor(kind, role)
}

// parentFor is the parent of an agent of kind; role is a named agent's role.
func (m *Model) parentFor(kind, role string) *agentParent {
	if m.agents == nil || kind == parentNone {
		return nil
	}
	main := m.agents.Categories["default"]
	errand := m.agents.Categories[setting.ErrandRoleID]
	switch kind {
	case parentMain:
		return &agentParent{name: setting.AgentRoleName("default"), account: main.AccountID, model: main.Model}
	case parentMainErrand:
		return &agentParent{name: setting.AgentRoleName("default"), account: main.AccountID, model: main.Model,
			codexRole: setting.ErrandRoleID, codexFirst: true, mainAccount: main.AccountID, accounts: m.accounts}
	case parentRole:
		category := m.agents.Categories[role]
		account, model := setting.InheritRoleModel(category.AccountID, category.Model, main.AccountID, main.Model)
		return &agentParent{name: setting.AgentRoleName(role), account: account, model: model}
	case parentErrand:
		model := errand.Model
		if errand.Inherit == setting.AgentInheritMain {
			model = ""
		} else if model == "" {
			// Errand runs its ChatGPT default, and the Memory Agent follows it.
			model = (&agentParent{codexRole: setting.ErrandRoleID, mainAccount: main.AccountID, accounts: m.accounts}).codexModel(errand.AccountID)
		}
		account, model := setting.InheritRoleModel(errand.AccountID, model, main.AccountID, main.Model)
		return &agentParent{name: setting.ErrandName, account: account, model: model, sameAccount: true,
			codexRole: setting.MemoryRoleID, mainAccount: account, accounts: m.accounts}
	case parentErrandSaved:
		mainAccount := errand.AccountID
		if mainAccount == "" {
			mainAccount = main.AccountID
		}
		return &agentParent{name: setting.ErrandName, account: errand.AccountID, model: errand.Model, sameAccount: true,
			codexRole: setting.AutoReviewRoleID, codexFirst: true, mainAccount: mainAccount, accounts: m.accounts}
	}
	return nil
}

// parentOf is the parent of the agent edited in a settings category. The
// Agents page records its open editor's kind in draftParent.
func (m *Model) parentOf(category int) *agentParent {
	switch category {
	case catResearcher, catCrafter:
		return m.agentParent(parentMain, nil)
	case catErrand:
		return m.agentParent(parentMainErrand, nil)
	case catAgents:
		return m.agentParent(m.draftParent, m.categories[catAgents].Form)
	}
	return nil
}

// effectiveConnection is the account and model the edited agent uses: its
// own choices, else its parent's.
func (m *Model) effectiveConnection(category int) (string, string) {
	c := resolveAgentConnection(m.value(category, fieldConnection), m.value(category, fieldModel), m.parentOf(category))
	return c.account, c.model
}

// agentConnection is the account and model an agent runs on, with the agent
// each one comes from when the agent inherits it.
type agentConnection struct {
	account, model         string
	accountFrom, modelFrom string
}

// resolveAgentConnection is the one inheritance rule of the agent editors and
// of the Agents and Accounts lists.
func resolveAgentConnection(account, model string, parent *agentParent) agentConnection {
	c := agentConnection{account: account, model: model}
	switch {
	case parent == nil:
		return c
	case parent.sameAccount:
		c.account, c.model = setting.InheritAgentModel(account, model, parent.account, parent.model)
	default:
		c.account, c.model = setting.InheritRoleModel(account, model, parent.account, parent.model)
	}
	if account == "" && c.account != "" {
		c.accountFrom = parent.name
	}
	if model == "" && c.model != "" {
		c.modelFrom = parent.name
	}
	if model == "" && (parent.codexFirst || c.model == "") {
		if codex := parent.codexModel(c.account); codex != "" {
			if c.account == "" {
				c.account, c.accountFrom = parent.mainAccount, setting.AgentRoleName("default")
			}
			c.model, c.modelFrom = codex, setting.CodexRoleDefaultName
		}
	}
	return c
}

// agentEntry is one row of the Agents list: a built-in agent or a named
// agent, and the connection it runs on.
type agentEntry struct {
	id, name, role, description string
	enabled                     bool
	conn                        agentConnection
}

// agentEntries lists every agent with the account and model it runs on. The
// Agents list shows them; the Accounts list counts which agents use each
// account. Both read the same entries.
func (m *Model) agentEntries() []agentEntry {
	agents := m.agents
	if agents == nil {
		return nil
	}
	var out []agentEntry
	add := func(id, name, role, description string, enabled bool, account, model, kind, parentRole string) {
		out = append(out, agentEntry{id: id, name: name, role: role, description: description, enabled: enabled,
			conn: resolveAgentConnection(account, model, m.parentFor(kind, parentRole))})
	}
	for _, role := range agentRoles {
		cfg := agents.Categories[role.key]
		switch role.key {
		case "default":
			add("role/default", role.label, "", cfg.Description, cfg.Enabled == nil || *cfg.Enabled, cfg.AccountID, cfg.Model, parentNone, "")
		case "memory":
			cfg = m.memoryAgent
			add("role/memory", role.label, "", cfg.Description, cfg.Enabled == nil || *cfg.Enabled, cfg.AccountID, cfg.Model, parentErrand, "")
		case "auto-review":
			auto := m.autoReviewer
			add("role/auto-review", role.label, "", "Reviews eligible root and child permission requests", auto.Enabled == "on", auto.AccountID, auto.Model, parentErrandSaved, "")
		default:
			model, kind := cfg.Model, parentMain
			if role.key == setting.ErrandRoleID {
				kind = parentMainErrand
				if cfg.Inherit == setting.AgentInheritMain {
					model, kind = "", parentMain // Errand follows Main Agent's model
				}
			}
			add("role/"+role.key, role.label, "", cfg.Description, cfg.Enabled == nil || *cfg.Enabled, cfg.AccountID, model, kind, "")
		}
	}
	keys := make([]string, 0, len(agents.AgentProfiles))
	for key := range agents.AgentProfiles {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		p := agents.AgentProfiles[key]
		add("profile/"+key, key, setting.AgentRoleName(p.Category), p.Description, p.Enabled == nil || *p.Enabled, p.AccountID, p.Model, parentRole, p.Category)
	}
	return out
}

// accountText names the account an agent runs on, and the agent it follows.
func (m *Model) accountText(c agentConnection) string {
	name := setting.AccountName(m.accounts, c.account)
	if name == "" {
		return "Not chosen"
	}
	if c.accountFrom != "" {
		name += " · " + c.accountFrom
	}
	return name
}

// modelText names the model an agent runs, and the agent it follows.
func modelText(c agentConnection) string {
	if c.model == "" {
		return "Not chosen"
	}
	if c.modelFrom != "" {
		return c.model + " · " + c.modelFrom
	}
	return c.model
}

// accountUsers names the agents that run on each account.
func (m *Model) accountUsers() map[string][]string {
	users := make(map[string][]string)
	for _, entry := range m.agentEntries() {
		if entry.enabled && entry.conn.account != "" {
			users[entry.conn.account] = append(users[entry.conn.account], entry.name)
		}
	}
	return users
}

// usedByText is the full list of agents on an account, matched by the
// Accounts search.
func usedByText(names []string) string {
	if len(names) == 0 {
		return "No agent"
	}
	return strings.Join(names, ", ")
}

// usedByCell is the Accounts list's Used by cell: how many agents run on the
// account. The names read in the cell's hover list.
func usedByCell(names []string) string {
	switch len(names) {
	case 0:
		return "No agent"
	case 1:
		return "1 Agent"
	default:
		return strconv.Itoa(len(names)) + " Agents"
	}
}

// accountOptions lists the saved accounts. A selected account that was
// removed stays visible by name, never by ID, and cannot be chosen again.
func (m *Model) accountOptions(selected string) []ui.FormOption {
	options := m.connectionOptions(false)
	if _, ok := m.accounts[selected]; selected != "" && !ok {
		options = append(options, ui.FormOption{ID: selected, Label: setting.RemovedAccountName, Disabled: true})
	}
	return options
}

// syncConnection puts the working account name and model first, so narrow
// terminals keep the value before clipping its source.
func (m *Model) syncConnection(form *ui.FormModel, accountField, modelField string, parent *agentParent) {
	account, model := form.Field(accountField), form.Field(modelField)
	if account == nil || model == nil {
		return
	}
	selected := account.Value.String()
	account.Options, account.Placeholder = m.accountOptions(selected), "Choose an account"
	effective := selected
	if parent != nil {
		label, name := parent.name+"'s account", setting.AccountName(m.accounts, parent.account)
		account.Options = append([]ui.FormOption{{ID: "", Label: label, Detail: name}}, account.Options...)
		if name != "" {
			account.Placeholder = name + " · " + parent.name
		}
		if effective == "" {
			effective = parent.account
		}
	}
	model.Placeholder = "Choose or enter a model ID"
	if inherited, from := parent.modelFor(effective); inherited != "" {
		model.Placeholder = inherited + " · " + from
	}
	model.Options = m.parentModelOptions(effective, parent)
	// Speed follows the same effective account: offer only what it can send.
	if speed := form.Field(fieldServiceTier); speed != nil && accountField == fieldConnection && len(speed.Options) > 0 {
		speed.Options = m.speedOptions(speed.Options[0], effective, resolveAgentConnection(selected, model.Value.String(), parent).model, speed.Value.String())
	}
}

// parentModelOptions lists the account's models, after the parent's model
// when the editor can use it. An empty list means the models are not loaded.
func (m *Model) parentModelOptions(accountID string, parent *agentParent) []ui.FormOption {
	options := ui.ModelOptions(m.models[accountModelKey(m.accounts[accountID].ProviderID, accountID)])
	if inherited, from := parent.modelFor(accountID); inherited != "" && len(options) != 0 {
		options = append([]ui.FormOption{{ID: "", Label: inheritedModelLabel(from), Detail: inherited}}, options...)
	}
	return options
}

// syncAgentConnection refreshes the Account and Model rows of the agent edited
// in a category.
func (m *Model) syncAgentConnection(category int) {
	if form := m.categories[category].Form; form != nil {
		m.syncConnection(form, fieldConnection, fieldModel, m.parentOf(category))
		m.syncCompactionHint(category)
	}
}

// errandConnection is Errand's effective connection: its saved account and
// model, following Main Agent and the ChatGPT background default exactly as
// the Agents list resolves them.
func (m *Model) errandConnection() agentConnection {
	if m.agents == nil {
		return agentConnection{}
	}
	cfg := m.agents.Categories[setting.ErrandRoleID]
	model, kind := cfg.Model, parentMainErrand
	if cfg.Inherit == setting.AgentInheritMain {
		model, kind = "", parentMain
	}
	return resolveAgentConnection(cfg.AccountID, model, m.parentFor(kind, ""))
}

// memoryRankerParent is Errand as memory ranking inherits it. Ranking is a
// background job: a different account must choose its own model.
func (m *Model) memoryRankerParent() *agentParent {
	conn := m.errandConnection()
	return &agentParent{name: setting.ErrandName, account: conn.account, model: conn.model, sameAccount: true}
}

// syncRankerForm refreshes the Memory ranking account and model rows against
// Errand's effective connection and the selected ranking account's catalog.
func (m *Model) syncRankerForm(form *ui.FormModel) {
	if form == nil || form.Field(fieldRankerAccount) == nil || form.Field(fieldRankerModel) == nil {
		return
	}
	m.syncConnection(form, fieldRankerAccount, fieldRankerModel, m.memoryRankerParent())
}

// suggestionParent is Errand as its open editor would run: the Model tab's
// choices, else Main Agent's. Suggestions use the same account and model.
func (m *Model) suggestionParent() *agentParent {
	account, model := m.effectiveConnection(catAgents)
	return &agentParent{name: setting.ErrandName, account: account, model: model, sameAccount: true}
}

// inheritedModelLabel names the empty model option: the agent the model
// comes from, or the ChatGPT default.
func inheritedModelLabel(from string) string {
	if from == setting.CodexRoleDefaultName {
		return from
	}
	return from + "'s model"
}
