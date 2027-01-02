package settingspages

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

const (
	accountFieldEndpoint   = "account-endpoint"
	accountFieldAuthType   = "account-auth-type"
	accountFieldAuthHeader = "account-auth-header"
	accountFieldHeaders    = "account-extra-headers"
	accountFieldProtocol   = "account-wire-protocol"
	accountFieldCheck      = "account-check"
	// accountFieldAgentModels selects the account that gives an agent
	// program its models.
	accountFieldAgentModels = "account-agent-models"

	// accountConnectPrefix starts the field ID of each connection choice.
	accountConnectPrefix = "connect/"
)

// accountChoiceName names a connection choice in the wizard and breadcrumb.
func accountChoiceName(id string) string {
	switch id {
	case "chatgpt":
		return "ChatGPT"
	case "custom":
		return "Custom"
	}
	if preset := provider.LookupPreset(id); preset != nil {
		return preset.Name
	}
	return id
}

// accountKeySite is where a lab issues its API keys, for example
// "platform.openai.com/api-keys".
func accountKeySite(id string) string {
	if preset := provider.LookupPreset(id); preset != nil {
		return preset.KeySite
	}
	return ""
}

// accountChoiceForm is the first wizard step: one row for each way to
// connect, grouped by what the user has. Choosing a row opens only the
// fields that this connection needs.
func accountChoiceForm() *ui.FormModel {
	choice := func(id, detail, help string) *ui.FieldState {
		return &ui.FieldState{ID: accountConnectPrefix + id, Type: ui.FieldNav, Target: "settings.account.connect", Label: accountChoiceName(id), Columns: []string{detail}, Description: help}
	}
	fields := []*ui.FieldState{
		choice("chatgpt", "Sign in with your browser", "Use your ChatGPT plan with Codex. You do not need an API key."),
		choice("custom", "Enter your server address", "Use any compatible server, on this computer or online."),
		ui.SeparatorFieldState("connect-key", "Use an API key"),
	}
	for _, preset := range provider.PresetList() {
		if preset.KeySite == "" {
			continue
		}
		domain, _, _ := strings.Cut(preset.KeySite, "/")
		fields = append(fields, choice(preset.ID, domain, "Get an API key at "+preset.KeySite+"."))
	}
	// An agent program does its own model calls. Crude starts it and
	// controls it with the Agent Client Protocol (ACP).
	fields = append(fields, ui.SeparatorFieldState("connect-agent", "Use an agent program"))
	for _, preset := range provider.PresetList() {
		if preset.StandardID != provider.AgentProtocolID || preset.ID == provider.CustomAgentTemplateID {
			continue
		}
		fields = append(fields, choice(preset.ID, "Agent program", preset.HelpText))
	}
	fields = append(fields, choice(provider.CustomAgentTemplateID, "Enter a program", "Use any program that speaks ACP."))
	// An app on the web, such as Gemini, connects to Crude's MCP server and
	// drives a Crude agent with Crude's own tools.
	fields = append(fields, ui.SeparatorFieldState("connect-driven", "Let an app drive Crude"),
		choice(provider.DrivenTemplateID, "MCP client", "Let an app such as Gemini or ChatGPT on the web drive a Crude agent with Crude's tools."))
	return formModel(fields...)
}

// accountView shares its fields with the complete, validated account draft.
// Changing the view must not parse, save or discard any unfinished edits.
func (m *Model) accountView() *ui.FormModel {
	edit, full := m.accountEditor, m.categories[catAccounts].Form
	if edit != nil && edit.connecting {
		if edit.choose == nil {
			edit.choose = accountChoiceForm()
		}
		return edit.choose
	}
	if edit.routingOpen() {
		return m.openRouterView()
	}
	return full
}

func (m *Model) buildAccountEditorForm() *ui.FormModel {
	if m.accountEditor == nil {
		return formModel()
	}
	edit, account := m.accountEditor, provider.CloneAccount(m.accountEditor.draft)
	connection := provider.CloneTemplate(account.Connection)
	label := ui.TextFieldState(fieldAccountLabel, "Account name", account.Label, "Use this name when you choose an account.")
	label.Validator = func(value ui.FieldValue) []string {
		if strings.TrimSpace(value.String()) == "" {
			return []string{"Enter a name for this account."}
		}
		for id, current := range m.accounts {
			if id != account.ID && strings.EqualFold(strings.TrimSpace(current.Label), strings.TrimSpace(value.String())) {
				return []string{"Account names must be unique."}
			}
		}
		return nil
	}
	if edit.requested {
		label.Description, label.DescriptionImportant = "An agent filled in this form. Check each value before you save.", true
	}
	if isAgentConnection(connection) {
		return m.agentAccountForm(account, connection, label)
	}
	if isDrivenConnection(connection) {
		return m.drivenAccountForm(account, connection, label)
	}
	custom := account.ProviderID == "custom"
	endpoint := ui.TextFieldState(accountFieldEndpoint, "Server address", connection.ProviderURL, "Enter the address with http:// or https://, for example http://localhost:11434/v1.")
	// A Custom account can gain or lose routing when its address changes.
	endpoint.Live = custom
	if custom {
		endpoint.Placeholder = "http://localhost:11434/v1"
	} else if connection.AuthType != provider.AuthNone {
		endpoint.Description = "Change it only to use a proxy. To use another server, add a Custom account."
	}
	endpoint.Validator = func(value ui.FieldValue) []string {
		if err := provider.ValidateProviderURL(strings.TrimSpace(value.String())); err != nil {
			return []string{usertext.Reason(err)}
		}
		return nil
	}
	auth := ui.SelectFieldState(accountFieldAuthType, "Authentication", connection.AuthType, authTypeOptions(), "Choose how to sign in or send the API key.")
	headers := ui.KeyValuesFieldState(accountFieldHeaders, "Extra headers", formatHeaders(connection.Headers), "Sent with every request made through this account.")
	headers.Placeholder, headers.Columns = "Add header", []string{"Header", "Value"}
	// A connected shell receives header names only; values stay in the core.
	headers.StoredValue = setting.StoredSecret
	headers.Validator = func(value ui.FieldValue) []string {
		authType, authHeader := connection.AuthType, connection.AuthHeader
		if m.fieldAt(catAccounts, accountFieldAuthType) != nil {
			authType, authHeader = m.value(catAccounts, accountFieldAuthType), strings.TrimSpace(m.value(catAccounts, accountFieldAuthHeader))
		}
		return headerProblems(value.String(), authType, authHeader)
	}
	// A lab's address stays folded: changing it is how users broke
	// working accounts. Custom and keyless servers show it at once.
	fields := []*ui.FieldState{label}
	showEndpoint := custom || connection.AuthType == provider.AuthNone || edit.clone
	if showEndpoint {
		fields = append(fields, endpoint)
	}
	protocol := ui.SelectFieldState(accountFieldProtocol, "API format", providerStandard(account.ProviderID, connection), standardOptions(nil), "Choose the API that your server accepts.")
	if custom {
		fields = append(fields, protocol)
	}
	if connection.AuthType == provider.AuthCustomHeader {
		header := ui.TextFieldState(accountFieldAuthHeader, "Header for the key", connection.AuthHeader, "The HTTP header that carries the API key.")
		header.Validator = requiredHeaderNameValidator
		fields = append(fields, header)
	}
	switch connection.AuthType {
	case provider.AuthChatGPT:
		fields = append(fields, m.chatgptAuthFields(account)...)
	case provider.AuthNone:
		fields = append(fields, &ui.FieldState{ID: "account-auth-none", Label: "Credential", Type: ui.FieldText, Value: ui.StringValue("Not required"), ReadOnly: true})
	default:
		help := "Paste the key from your provider. Crude hides it after you save the account."
		site := accountKeySite(account.ProviderID)
		switch {
		case custom && connection.AuthType == provider.AuthProtocol:
			help = "Leave it empty if your server does not need a key."
		case site != "":
			help = "Get a key at " + site + "."
		}
		key := ui.PasswordFieldState(fieldAPIKey, "API key", account.APIKey, help)
		key.DescriptionImportant = site != "" && edit.isNew
		if custom && connection.AuthType == provider.AuthProtocol {
			key.Placeholder = "Optional"
		}
		fields = append(fields, key)
	}
	if connection.AuthType != provider.AuthChatGPT {
		fields = append(fields, m.accountCheckField())
		if !edit.isNew {
			fields = append(fields, m.planUsageFields(time.Now())...)
		}
	}
	if edit.routingAvailable() {
		fields = append(fields, &ui.FieldState{
			ID: openRouterNav, Type: ui.FieldNav, Target: openRouterOpen, Label: openRouterTitle,
			Description: "Set provider and price limits for this account or one model.",
		})
	}
	if m.accountError != "" {
		fields = append(fields, &ui.FieldState{ID: "account-error", Label: "Status", Type: ui.FieldText, Value: ui.StringValue(m.accountError), ReadOnly: true, Errors: []string{m.accountError}})
	}
	fields = append(fields, advancedSettings("Show server, authentication, request and retry settings."),
		ui.SeparatorFieldState("account-options", "Server and authentication"))
	if !showEndpoint {
		fields = append(fields, endpoint)
	}
	fields = append(fields, auth, headers, ui.SeparatorFieldState("account-protocol", "API requests"))
	if !custom {
		fields = append(fields, protocol)
	}
	fields = append(fields, m.protocolFieldsFor(account.ProviderID, connection, "")...)
	if !edit.isNew && m.hasCompactionCheck(account.ID) {
		fields = append(fields, ui.BoolFieldState("forget-compaction", "Check for summaries again", edit.forgetCompaction, "Crude asks the provider again at the next use. Your chats do not change."))
	}
	request := m.extraBodyField(connection)
	request.ID, request.Label, request.Description = fieldExtraBody, "Extra JSON body", "Enter a JSON object to add fields to each request."
	fields = append(fields, request)
	fields = append(fields, dialerFields(connection.Dialer)...)
	if m.accountBusy {
		for _, field := range fields {
			field.Disabled = true
		}
	}
	return formModel(fields...)
}

// accountCheckField lists the models that the draft can reach. A failed
// check shows the server's reason but never blocks Add: a server can be
// offline for a moment.
func (m *Model) accountCheckField() *ui.FieldState {
	field := ui.ActionFieldState(accountFieldCheck, "Check connection", "settings.account.check", "")
	describeAccountCheck(field, m.accountEditor.check)
	return field
}

func describeAccountCheck(field *ui.FieldState, check accountCheck) {
	field.Errors = nil
	field.Disabled = check.running
	field.Description, field.DescriptionImportant = "Check the address and key.", false
	field.Label = "Check again"
	switch {
	case check.running:
		field.Label = "Checking…"
	case check.err != "":
		field.Errors = []string{check.err}
	case check.done && len(check.entries) == 1:
		field.Description, field.DescriptionImportant = "Connected · 1 model", true
	case check.done:
		field.Description, field.DescriptionImportant = fmt.Sprintf("Connected · %d models", len(check.entries)), true
	default:
		field.Label = "Check connection"
	}
}

// syncAccountCheckField repaints the check row in place, without rebuilding
// the form or moving focus.
func (m *Model) syncAccountCheckField() {
	if m.accountEditor == nil || m.categories[catAccounts].Form == nil {
		return
	}
	if field := m.categories[catAccounts].Form.Field(accountFieldCheck); field != nil {
		describeAccountCheck(field, m.accountEditor.check)
	}
}

func (m *Model) protocolFieldsFor(providerID string, cfg provider.Template, prefix string) []*ui.FieldState {
	proto, ok := provider.ProtocolByID(providerStandard(providerID, cfg))
	if !ok {
		return nil
	}
	options, settings := proto.Info().Options, cfg.Protocol
	var fields []*ui.FieldState
	add := func(field *ui.FieldState) { field.ID = prefix + field.ID; fields = append(fields, field) }
	{
		method := "auto"
		if settings != nil && settings.Compaction != "" {
			method = settings.Compaction
		}
		hint := "A long chat gets a summary. This account can have its own choice."
		if options.NativeCompaction == "" {
			hint = "A long chat gets a summary. Here, Errand or this model writes it."
		}
		add(ui.SelectFieldState(fieldCompactionMethod, "Who writes summaries", method, []ui.FormOption{{ID: "auto", Label: "As all accounts"}, {ID: provider.CompactionProviderFirst, Label: "The provider, then Errand"}, {ID: provider.CompactionProviderOnly, Label: "The provider"}, {ID: provider.CompactionErrandOnly, Label: "Errand"}}, hint))
	}
	if options.Store {
		label := "Off (default)"
		if options.StoreDefault {
			label = "On (default)"
		}
		add(ui.TriStateFieldState(fieldProtocolStore, "Keep chats at the provider", label, protocolStoreValue(settings), "The provider keeps earlier requests, so Crude sends only what is new."))
	}
	if options.MediaReplayRecovery {
		add(ui.TriStateFieldState(fieldProtocolMediaReplay, "Send refused images again", "On (default)", protocolMediaReplayValue(settings), "If the provider refuses saved images, Crude sends the whole chat once more."))
	}
	if options.ZeroDataRetention {
		add(ui.ToggleFieldState(fieldProtocolZDR, "Zero data retention", settings != nil && settings.ZeroDataRetention, "The provider keeps nothing after it answers."))
	}
	if options.ReasoningSummaries {
		add(ui.TriStateFieldState(fieldProtocolSummaries, "Show the thinking", "On (default)", protocolSummariesValue(settings), "Get a short text about how the model thinks, when the model has one."))
	}
	if options.Truncation {
		current := "fail"
		if settings != nil && settings.Truncation != nil && *settings.Truncation {
			current = "truncate"
		}
		field := ui.CycleFieldState(fieldProtocolTruncate, "When a chat is too long", []string{"fail", "truncate"}, current, "Stop: Crude writes a summary. Drop the start: the oldest part is lost.")
		field.Options = []ui.FormOption{{ID: "fail", Label: "Stop (default)"}, {ID: "truncate", Label: "Drop the start"}}
		add(field)
	}
	if len(options.ServiceTiers) > 0 {
		current := ""
		if settings != nil {
			current = settings.ServiceTier
		}
		add(ui.SelectFieldState(fieldProtocolTier, "Speed", current, serviceTierOptions(options.ServiceTiers, current), "Fast and Ultrafast cost more. Flex is slower and cheaper."))
	}
	return fields
}

func (m *Model) storeAccountEditorForm() {
	if m.Scope() != setting.ScopeApplication || m.accountEditor == nil || len(m.categories) <= catAccounts || m.categories[catAccounts].Form == nil {
		return
	}
	draft := provider.CloneAccount(m.accountEditor.draft)
	if m.fieldAt(catAccounts, "forget-compaction") != nil {
		m.accountEditor.forgetCompaction = m.value(catAccounts, "forget-compaction") == "on"
	}
	draft.Label = strings.TrimSpace(m.value(catAccounts, fieldAccountLabel))
	connection := provider.CloneTemplate(draft.Connection)
	if isDrivenConnection(connection) {
		m.storeDrivenAccountForm(draft, connection)
		return
	}
	if isAgentConnection(connection) {
		// An agent account has only an address. The agent signs in and
		// sends its own requests.
		connection.ProviderURL = m.agentAddressFromForm()
		if before := m.accountEditor.draft; before.Connection.ProviderURL != connection.ProviderURL {
			m.accountEditor.check = accountCheck{}
			m.syncAccountCheckField()
		}
		draft.Connection, draft.APIKey, draft.OAuth = connection, "", nil
		m.accountEditor.draft = draft
		return
	}
	oldAuth, oldEndpoint := connection.AuthType, connection.ProviderURL
	connection.ProviderURL, connection.AuthType, connection.AuthHeader = strings.TrimSpace(m.value(catAccounts, accountFieldEndpoint)), m.value(catAccounts, accountFieldAuthType), strings.TrimSpace(m.value(catAccounts, accountFieldAuthHeader))
	connection.Headers, connection.APIStandard = parseHeaderLines(m.value(catAccounts, accountFieldHeaders)), m.value(catAccounts, accountFieldProtocol)
	connection.Protocol = m.protocolSettingsFromForm(catAccounts)
	connection.Dialer = dialerFromForm(m.value(catAccounts, fieldDialTimeout), m.value(catAccounts, fieldDialConnect), m.value(catAccounts, fieldDialAttempts), m.value(catAccounts, fieldDialBackoff), m.value(catAccounts, fieldDialProgressStartup), m.value(catAccounts, fieldDialProgressFloor), m.value(catAccounts, fieldDialProgressCeiling))
	connection.ExtraBody = extraBodyFromForm(m.value(catAccounts, fieldExtraBody))
	if r := m.accountEditor.routing; r != nil {
		connection.OpenRouter = r.value()
	}
	draft.Connection = connection
	before := m.accountEditor.draft
	if oldAuth != connection.AuthType || (oldAuth == provider.AuthChatGPT && oldEndpoint != connection.ProviderURL) {
		m.stopSignIn()
		m.accountEditor.disconnect = false
		m.resetPlanUsage()
		draft.APIKey = ""
		draft.OAuth = nil
	}
	switch connection.AuthType {
	case provider.AuthChatGPT:
		draft.APIKey = ""
	case provider.AuthNone:
		draft.APIKey, draft.OAuth = "", nil
	default:
		if oldAuth == connection.AuthType {
			draft.APIKey = m.value(catAccounts, fieldAPIKey)
		}
		draft.OAuth = nil
	}
	// A result describes the address and key that were checked, not new ones.
	if before.APIKey != draft.APIKey || before.Connection.ProviderURL != connection.ProviderURL || before.Connection.APIStandard != connection.APIStandard ||
		before.Connection.AuthType != connection.AuthType || before.Connection.AuthHeader != connection.AuthHeader || !maps.Equal(before.Connection.Headers, connection.Headers) {
		m.accountEditor.check = accountCheck{}
		m.CancelOpenRouter()
		m.syncAccountCheckField()
		m.accountEditor.syncOpenRouterModels()
	}
	m.accountEditor.draft = draft
}

// chooseAccountConnection finishes the first wizard step. Choosing the same
// connection again keeps the draft, including a finished sign-in.
func (m *Model) chooseAccountConnection(id string) bool {
	edit := m.accountEditor
	seed, valid := provider.DefaultTemplates()[id]
	if edit == nil || !edit.isNew || edit.clone || !edit.connecting || !valid || m.accountBusy {
		return false
	}
	edit.connecting = false
	if id == edit.seedID {
		m.rebuildAccountsForm()
		return true
	}
	m.stopSignIn()
	m.resetPlanUsage()
	m.accountError = ""
	if edit.draft.Label == edit.suggestedLabel || edit.draft.Label == "" {
		edit.suggestedLabel = m.suggestAccountName(seed.Name)
		edit.draft.Label = edit.suggestedLabel
	}
	edit.check = accountCheck{}
	m.CancelOpenRouter()
	edit.routing = nil
	for _, field := range m.categories[catAccounts].Form.Fields() {
		field.Expanded = false
	}
	edit.seedID = id
	edit.draft.ProviderID = id
	edit.draft.Connection = provider.CloneTemplate(seed)
	edit.draft.APIKey, edit.draft.OAuth = "", nil
	edit.drivenKey = ""
	edit.newDrivenKey()
	m.rebuildAccountsForm()
	return true
}

// checkAccountConnection lists the draft's models through the same request
// path that agents use.
func (m *Model) checkAccountConnection() tea.Cmd {
	edit := m.accountEditor
	if edit == nil || edit.draft.Connection.AuthType == provider.AuthChatGPT {
		return nil
	}
	return m.fetchAccountEditorModels()
}

func (m *Model) fetchAccountEditorModels() tea.Cmd {
	edit := m.accountEditor
	if edit == nil || edit.connecting || edit.check.running || m.accountBusy {
		return nil
	}
	m.storeAccountForm()
	draft := edit.draft
	cmd := m.fetchModelsForAccountCmd(draft.ProviderID, draft.ID)
	if cmd == nil {
		return nil
	}
	edit.check = accountCheck{running: true, generation: m.fetchGeneration[accountModelKey(draft.ProviderID, draft.ID)]}
	m.syncAccountCheckField()
	edit.syncOpenRouterModels()
	return cmd
}

// settleAccountCheck records a model list for the open draft. A result for
// an older address or key is dropped.
func (m *Model) settleAccountCheck(providerID, accountID string, generation uint64, models []setting.ModelEntry, failure string) {
	edit := m.accountEditor
	if edit == nil || !edit.check.running || edit.check.generation != generation || edit.draft.ID != accountID || edit.draft.ProviderID != providerID {
		return
	}
	edit.check = accountCheck{done: true, entries: models, err: failure}
	m.syncAccountCheckField()
	edit.syncOpenRouterModels()
}

func authTypeOptions() []ui.FormOption {
	return []ui.FormOption{{ID: provider.AuthProtocol, Label: "API default"}, {ID: provider.AuthBearer, Label: "Bearer token"}, {ID: provider.AuthCustomHeader, Label: "Custom header"}, {ID: provider.AuthNone, Label: "No authentication"}, {ID: provider.AuthChatGPT, Label: "ChatGPT sign-in"}}
}
func formatHeaders(headers map[string]string) string {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+": "+headers[key])
	}
	return strings.Join(lines, "\n")
}
func parseHeaderLines(value string) map[string]string {
	headers := map[string]string{}
	for line := range strings.SplitSeq(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(name) != "" {
			headers[strings.TrimSpace(name)] = strings.TrimSpace(v)
		}
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// headerProblems checks the typed header table with the same rule the
// request uses, so Save never stores a header that cannot be sent.
func headerProblems(text, authType, authHeader string) []string {
	rows := ui.ParseKeyValueLines(text)
	names, values := make([]string, len(rows)), make([]string, len(rows))
	for i, row := range rows {
		names[i], values[i] = row.Key, row.Value
	}
	if problem := provider.ExtraHeadersProblem(names, values, authType, authHeader); problem != "" {
		return []string{problem}
	}
	return nil
}

func requiredHeaderNameValidator(value ui.FieldValue) []string {
	name := strings.TrimSpace(value.String())
	if name == "" {
		return []string{"Enter the credential header name."}
	}
	if problem := provider.HeaderNameProblem(name); problem != "" {
		return []string{problem}
	}
	return nil
}

func (m *Model) hasCompactionCheck(account string) bool {
	for _, v := range m.layerBase.CompactionChecks {
		if v.AccountID == account && v.Until > time.Now().Unix() {
			return true
		}
	}
	return false
}

// compactionHint states the observed native support for the selected model.
func (m *Model) compactionHint(account, model string) string {
	a, ok := m.accounts[account]
	if !ok {
		return ""
	}
	if p, ok := provider.ProtocolByID(providerStandard(a.ProviderID, a.Connection)); !ok || p.Info().Options.NativeCompaction == "" {
		return ""
	}
	method := m.value(catCompaction, fieldCompactWriter)
	if o := a.Connection.Protocol; o != nil && o.Compaction != "" {
		method = o.Compaction
	}
	if method == provider.CompactionErrandOnly {
		return "Errand writes the summary."
	}
	for _, v := range m.layerBase.CompactionChecks {
		if v.AccountID != account || v.Model != model || v.Until <= time.Now().Unix() {
			continue
		}
		switch v.Status {
		case "verified":
			return "The provider writes the summary."
		case "unavailable":
			return "Errand or this model writes the summary."
		default:
			return "Crude checks again later if the provider writes it."
		}
	}
	return "Crude checks at first use if the provider writes it."
}

// UpdateCompactionChecks refreshes the selected model's hint without touching drafts.
func (s *WorkspaceSettingsSurface) UpdateCompactionChecks(checks []provider.CompactionObservation) bool {
	if s == nil || s.model == nil || slices.Equal(s.model.layerBase.CompactionChecks, checks) {
		return false
	}
	m := s.model
	m.layerBase.CompactionChecks = slices.Clone(checks)
	for i := range m.categories {
		if m.isAgentCategory(i) {
			m.syncCompactionHint(i)
		}
	}
	return true
}
func (m *Model) syncCompactionHint(category int) {
	form := m.categories[category].Form
	if form == nil {
		return
	}
	field := form.Field(fieldContextCompaction)
	if field == nil {
		return
	}
	a, model := m.effectiveConnection(category)
	field.Description = compactAtDescription(m.compactionHint(a, model))
}

// compactAtDescription is the one help text of "Summarize a chat at". The
// model's native compaction state comes first and the rest stays short enough
// for one hint line in a desktop-size Settings window.
func compactAtDescription(hint string) string {
	if hint == "" {
		hint = "A summary replaces old text at this size."
	}
	return hint + " Enter Auto or a percent. 0 is off."
}

// isAgentConnection reports whether a connection starts an agent program
// over ACP instead of calling a model API.
func isAgentConnection(connection provider.Template) bool {
	return strings.EqualFold(connection.APIStandard, provider.AgentProtocolID)
}

// agentAddressFromForm joins the agent's address and the account that gives
// it its models. The form shows them as two fields.
func (m *Model) agentAddressFromForm() string {
	text := strings.TrimSpace(m.value(catAccounts, accountFieldEndpoint))
	address, err := provider.ParseAgentAddress(text)
	if err != nil {
		return text
	}
	account := m.value(catAccounts, accountFieldAgentModels)
	if account == "" || account == address.Account || !provider.AgentTakesAccount(address) {
		return text
	}
	address.Account = account
	return address.String()
}

// agentModelsChanged reports whether the edited agent address needs another
// "Models from" row than the form shows: not every agent can use another
// account's models. offered reports whether the form offers them now.
func (m *Model) agentModelsChanged(offered bool) bool {
	if m.accountEditor == nil || !isAgentConnection(m.accountEditor.draft.Connection) {
		return false
	}
	address, err := provider.ParseAgentAddress(m.value(catAccounts, accountFieldEndpoint))
	return err == nil && offered != provider.AgentTakesAccount(address)
}

// agentModelsField selects where an agent program gets its models: from its
// own sign-in, or from another account of this Crude.
func (m *Model) agentModelsField(account provider.Account, address provider.AgentAddress) *ui.FieldState {
	if !provider.AgentTakesAccount(address) {
		return &ui.FieldState{ID: "account-auth-none", Label: "Sign-in", Type: ui.FieldText, Value: ui.StringValue("The agent signs in by itself"), ReadOnly: true}
	}
	options := []ui.FormOption{{ID: "", Label: "The agent's own sign-in"}}
	for id, other := range m.accounts {
		if id != account.ID && (other.LendsModels() || id == address.Account) {
			options = append(options, ui.FormOption{ID: id, Label: setting.AccountName(m.accounts, id)})
		}
	}
	slices.SortFunc(options[1:], func(a, b ui.FormOption) int {
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	if address.Account != "" && m.accounts[address.Account].ID == "" {
		options = append(options, ui.FormOption{ID: address.Account, Label: "An account that no longer exists"})
	}
	help := "The agent can use the models and the key of another account. Then it needs no sign-in of its own."
	if address.Command != "" {
		help = "The env values of the address can then hold {{.Key}}, {{.Model}} and {{.V1}}, the server address."
	}
	return ui.SelectFieldState(accountFieldAgentModels, "Models from", address.Account, options, help)
}

// agentAccountForm is the account form of an agent program. The agent calls
// its models by itself, so the form has no key, header or request settings.
func (m *Model) agentAccountForm(account provider.Account, connection provider.Template, label *ui.FieldState) *ui.FormModel {
	shown, err := provider.ParseAgentAddress(connection.ProviderURL)
	models := shown
	text := connection.ProviderURL
	if err == nil && shown.Account != "" {
		shown.Account = ""
		text = shown.String()
	}
	address := ui.TextFieldState(accountFieldEndpoint, "Agent", text, "Write acp: and an agent name, for example acp:claude-acp, or acp:command?path= and the full path of a program.")
	// Another agent can have another choice of models.
	address.Live = true
	if account.ProviderID == provider.CustomAgentTemplateID {
		address.Placeholder = "acp:command?path=/usr/local/bin/my-agent"
		address.DescriptionImportant = true
	}
	address.Validator = func(value ui.FieldValue) []string {
		if _, err := provider.ParseAgentAddress(strings.TrimSpace(value.String())); err != nil {
			return []string{usertext.Reason(err)}
		}
		return nil
	}
	fields := []*ui.FieldState{label, address, m.agentModelsField(account, models), m.accountCheckField()}
	if !m.accountEditor.isNew {
		fields = append(fields, m.planUsageFields(time.Now())...)
	}
	if m.accountError != "" {
		fields = append(fields, &ui.FieldState{ID: "account-error", Label: "Status", Type: ui.FieldText, Value: ui.StringValue(m.accountError), ReadOnly: true, Errors: []string{m.accountError}})
	}
	if m.accountBusy {
		for _, field := range fields {
			field.Disabled = true
		}
	}
	return formModel(fields...)
}
