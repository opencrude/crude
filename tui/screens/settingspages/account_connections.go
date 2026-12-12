package settingspages

import (
	"slices"
	"sort"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

const (
	accountFieldSeed       = "account-seed"
	accountFieldEndpoint   = "account-endpoint"
	accountFieldAuthType   = "account-auth-type"
	accountFieldAuthHeader = "account-auth-header"
	accountFieldHeaders    = "account-extra-headers"
	accountFieldProtocol   = "account-wire-protocol"
)

// accountChoices separates subscription sign-in from API keys. Custom
// opens the actual connection fields, not another list of providers.
func accountChoices() []ui.FormOption {
	choices := []ui.FormOption{{ID: "chatgpt", Label: "ChatGPT (Codex)", Detail: "Browser sign-in"}}
	for _, id := range []string{"openrouter", "openai", "anthropic", "google", "deepseek", "mistral", "alibaba"} {
		choices = append(choices, ui.FormOption{ID: id, Label: provider.LookupPreset(id).Name + " API key"})
	}
	return append(choices, ui.FormOption{ID: "custom", Label: "Custom"})
}

// accountView shares its fields with the complete, validated account draft.
// Changing the view must not parse, save or discard any unfinished edits.
func (m *Model) accountView() *ui.FormModel {
	edit, full := m.accountEditor, m.categories[catAccounts].Form
	if edit == nil || edit.advanced {
		return full
	}
	if edit.basic != nil {
		return edit.basic
	}
	var fields []*ui.FieldState
	for _, f := range full.Fields() {
		if f.ID == "account-advanced" {
			break
		}
		fields = append(fields, f)
	}
	fields = append(fields, &ui.FieldState{ID: "account-options", Type: ui.FieldNav, Target: "settings.account.advanced", Label: "Advanced", Columns: []string{"Connection options"}, Description: "Change the address, authentication, headers, protocol and timeouts."})
	edit.basic = full.View(fields...)
	return edit.basic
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
	endpoint := ui.TextFieldState(accountFieldEndpoint, "Endpoint", connection.ProviderURL, "Enter the server address, including https:// or http://.")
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
	var fields []*ui.FieldState
	if edit.isNew && !edit.clone {
		fields = append(fields, ui.SelectFieldState(accountFieldSeed, "Connect with", edit.seedID, accountChoices(), "Choose ChatGPT to sign in without an API key."))
	}
	fields = append(fields, label)
	custom := account.ProviderID == "custom"
	showEndpoint := custom || connection.AuthType == provider.AuthNone || edit.original != nil && connection.AuthType != provider.AuthChatGPT || edit.clone
	if showEndpoint {
		fields = append(fields, endpoint)
	}
	protocol := ui.SelectFieldState(accountFieldProtocol, "Protocol", providerStandard(account.ProviderID, connection), standardOptions(nil), "Choose the format that your server accepts.")
	if custom {
		fields = append(fields, protocol, auth)
	}
	if connection.AuthType == provider.AuthCustomHeader {
		header := ui.TextFieldState(accountFieldAuthHeader, "Credential header", connection.AuthHeader, "Header populated from this account's API key.")
		header.Validator = requiredHeaderNameValidator
		fields = append(fields, header)
	}
	switch connection.AuthType {
	case provider.AuthChatGPT:
		fields = append(fields, m.chatgptAuthFields(account)...)
	case provider.AuthNone:
		fields = append(fields, &ui.FieldState{ID: "account-auth-none", Label: "Credential", Type: ui.FieldText, Value: ui.StringValue("Not required"), ReadOnly: true})
	default:
		fields = append(fields, ui.PasswordFieldState(fieldAPIKey, "API key", account.APIKey, "Paste the key from your provider. Crude hides it after you save the account."))
	}
	fields = append(fields, ui.SeparatorFieldState("account-advanced", "Advanced connection"))
	if !showEndpoint {
		fields = append(fields, endpoint)
	}
	if !custom {
		fields = append(fields, auth)
	}
	fields = append(fields, headers, ui.SeparatorFieldState("account-protocol", "Request settings"))
	if !custom {
		fields = append(fields, protocol)
	}
	fields = append(fields, m.protocolFieldsFor(account.ProviderID, connection, "")...)
	if !edit.isNew && m.hasCompactionCheck(account.ID) {
		fields = append(fields, ui.BoolFieldState("forget-compaction", "Forget compaction checks", edit.forgetCompaction, "Save to check again at next use. Conversations stay unchanged."))
	}
	fields = append(fields, dialerFields(connection.Dialer)...)
	fields = append(fields, ui.SeparatorFieldState("account-request-options", "Request options"))
	request := m.extraBodyField(connection)
	request.ID, request.Label, request.Description = fieldExtraBody, "Extra JSON body", "Enter a JSON object to add fields to each request."
	fields = append(fields, request)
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
		hint := "Auto tries the provider first. /compact and model changes use Errand."
		if options.NativeCompaction == "" {
			hint = "No native compaction here. Auto uses Errand or this model."
		}
		add(ui.SelectFieldState(fieldCompactionMethod, "Compaction", method, []ui.FormOption{{ID: "auto", Label: "Auto"}, {ID: provider.CompactionProviderOnly, Label: "Provider only"}, {ID: provider.CompactionErrandOnly, Label: "Errand only"}}, hint))
	}
	if options.Store {
		label := "Off (default)"
		if options.StoreDefault {
			label = "On (default)"
		}
		add(ui.TriStateFieldState(fieldProtocolStore, "Server storage", label, protocolStoreValue(settings), "Let the provider keep earlier requests, so Crude sends only new context."))
	}
	if options.MediaReplayRecovery {
		add(ui.TriStateFieldState(fieldProtocolMediaReplay, "Retry rejected images", "On (default)", protocolMediaReplayValue(settings), "If the provider rejects saved images, retry once with the full local context."))
	}
	if options.ZeroDataRetention {
		add(ui.ToggleFieldState(fieldProtocolZDR, "Zero data retention", settings != nil && settings.ZeroDataRetention, "Do not retain conversation data after a response."))
	}
	if options.ReasoningSummaries {
		add(ui.TriStateFieldState(fieldProtocolSummaries, "Reasoning summaries", "On (default)", protocolSummariesValue(settings), "Include summarized reasoning when supported."))
	}
	if options.Truncation {
		current := "fail"
		if settings != nil && settings.Truncation != nil && *settings.Truncation {
			current = "truncate"
		}
		field := ui.CycleFieldState(fieldProtocolTruncate, "Context overflow", []string{"fail", "truncate"}, current, "Truncate overflowing context rather than failing.")
		field.Options = []ui.FormOption{{ID: "fail", Label: "Fail (default)"}, {ID: "truncate", Label: "Truncate"}}
		add(field)
	}
	if len(options.ServiceTiers) > 0 {
		current := ""
		if settings != nil {
			current = settings.ServiceTier
		}
		add(ui.SelectFieldState(fieldProtocolTier, "Service tier", current, serviceTierOptions(options.ServiceTiers, current), "Processing tier for requests."))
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
	oldAuth, oldEndpoint := connection.AuthType, connection.ProviderURL
	connection.ProviderURL, connection.AuthType, connection.AuthHeader = strings.TrimSpace(m.value(catAccounts, accountFieldEndpoint)), m.value(catAccounts, accountFieldAuthType), strings.TrimSpace(m.value(catAccounts, accountFieldAuthHeader))
	connection.Headers, connection.APIStandard = parseHeaderLines(m.value(catAccounts, accountFieldHeaders)), m.value(catAccounts, accountFieldProtocol)
	connection.Protocol = m.protocolSettingsFromForm(catAccounts)
	connection.Dialer = dialerFromForm(m.value(catAccounts, fieldDialTimeout), m.value(catAccounts, fieldDialConnect), m.value(catAccounts, fieldDialAttempts), m.value(catAccounts, fieldDialBackoff), m.value(catAccounts, fieldDialProgressStartup), m.value(catAccounts, fieldDialProgressFloor), m.value(catAccounts, fieldDialProgressCeiling))
	connection.ExtraBody = extraBodyFromForm(m.value(catAccounts, fieldExtraBody))
	draft.Connection = connection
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
	m.accountEditor.draft = draft
}

func authTypeOptions() []ui.FormOption {
	return []ui.FormOption{{ID: provider.AuthProtocol, Label: "Protocol default"}, {ID: provider.AuthBearer, Label: "Bearer token"}, {ID: provider.AuthCustomHeader, Label: "Custom header"}, {ID: provider.AuthNone, Label: "No authentication"}, {ID: provider.AuthChatGPT, Label: "ChatGPT sign-in"}}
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
	if o := a.Connection.Protocol; o != nil && o.Compaction == provider.CompactionErrandOnly {
		return "Errand compacts for this account."
	}
	for _, v := range m.layerBase.CompactionChecks {
		if v.AccountID != account || v.Model != model || v.Until <= time.Now().Unix() {
			continue
		}
		switch v.Status {
		case "verified":
			return "Native compaction verified."
		case "unavailable":
			return "No native compaction; Auto uses Errand or this model."
		default:
			return "Native check failed; retrying later."
		}
	}
	return "Native compaction checked at first use."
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

// compactAtDescription is the one help text of "Compact context at". The
// model's native compaction state comes first and the rest stays short enough
// for one hint line in a desktop-size Settings window.
func compactAtDescription(hint string) string {
	if hint == "" {
		return "Clear to inherit. Enter Auto or a percent. 0 is off."
	}
	return hint + " Enter Auto or a percent. 0 is off."
}
